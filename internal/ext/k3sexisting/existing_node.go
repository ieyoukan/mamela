package k3sexisting

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ieyoukan/mamela/internal/ext/k3s"
	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/provider/spec"
	"github.com/ieyoukan/mamela/internal/state"
	"github.com/ieyoukan/mamela/internal/store"
)

// OpUpgradeExisting upgrades a member of an existing cluster: it replaces its k3s binary with the
// pinned release and restarts its unit (a server takes an etcd snapshot first).
const OpUpgradeExisting policy.Op = "k3s.upgrade-existing"

// CapUpgradeExisting is the capability of the operation: what mamelet does with the grant.
const CapUpgradeExisting = "k3s.upgrade-existing"

func init() {
	policy.RegisterOp(ExistingName, OpUpgradeExisting, policy.Decision{Verdict: policy.ApprovalRequired, Code: "MAM-POL-0216",
		Message: "replaces the k3s binary of a member of an existing cluster with the release pinned by sha256 (keeping the one it replaces) and restarts its k3s unit: " +
			"pods keep running, the node is not Ready for a while, and a server's API server and etcd member restart (a server takes an etcd snapshot first); " +
			"the token, config.yaml and the unit are not touched, and if the node is not Ready in time mamelet puts the previous binary back and the cluster's upgrade stops",
		Hint: "read the release notes of the new release (one minor release at a time); the plan checked every member Ready and, for a server, etcd healthy at full membership, and mamelet checks again before it starts"})

	policy.RegisterOp(ExistingName, OpLinksExisting, policy.Decision{Verdict: policy.ApprovalRequired, Code: "MAM-POL-0217",
		Message: "points the CLI links of k3s on a member of an existing cluster (/usr/local/bin/kubectl, crictl, ctr) at /usr/local/bin/k3s, as the install script makes them: " +
			"from then on they run the release Mamela keeps k3s at, not the one they pointed at; a link is made only where nothing is, or replaces a symbolic link that points elsewhere, " +
			"never a regular file or a directory; the file a link pointed at is kept, and nothing restarts",
		Hint: "read which programs the links pointed at (the plan's diffs): scripts and people on the node run the k3s release from then on; the file they pointed at stays until a person removes it"})

	noderev.RegisterPart(ExistingName, noderev.Part{Version: ExistingWire, Grants: existingGrants, ForMamelet: existingForMamelet})

	target := spec.Target{Type: node.TargetNode, Ref: "{node}"}
	node.Register(node.Extension{
		Name: ExistingName,
		Wire: ExistingWire,
		Kinds: []spec.Kind{{Kind: KindExistingLinks, Operations: []spec.Operation{{
			Op: OpLinksExisting, Support: spec.Supported, Needs: []spec.Need{{
				Capability: CapLinksExisting, Target: target, Object: "the CLI links of k3s ({links}) of cluster {cluster}", Always: true,
				Conditions: node.GrantConditions(),
				Note: "mamelet checks that each link's path is still what the plan saw (nothing there, or a symbolic link to the same target), and none is a regular file, a directory or shadows the command elsewhere on PATH; " +
					"it makes a missing link with symlink (which replaces nothing) and repoints one with a new symbolic link renamed over it, in /usr/local/bin only; it removes nothing and restarts nothing",
				Reasons: []string{"mamelet writes symbolic links in /usr/local/bin as root"},
			}},
		}}}, {Kind: KindExisting, Operations: []spec.Operation{{
			Op: OpUpgradeExisting, Support: spec.Supported, Needs: []spec.Need{{
				Capability: CapUpgradeExisting, Target: target, Object: "k3s {version} of cluster {cluster}", Always: true,
				Conditions: append(node.GrantConditions(),
					spec.Condition{Key: k3s.KeySHA256, Test: spec.Equals, Values: []string{"{sha256}"}}),
				Note: "mamelet checks the node again (the binary the plan saw, the unit, its node Ready, a server's etcd healthy at full membership), downloads the release and installs it only if its sha256 is the declared one, " +
					"takes an etcd snapshot on a server, keeps the binary it replaces, restarts the unit, and puts the previous binary back if the node is not Ready in time; it never writes the token, config.yaml or the unit",
				Reasons: []string{"mamelet replaces /usr/local/bin/k3s once and restarts the k3s unit"},
			}},
		}}}},
		Publish: publishExisting,
		Protect: protectExisting,
		Prune:   pruneExisting,
		Grants:  map[policy.Op]node.GrantFunc{OpUpgradeExisting: grantUpgradeExisting, OpLinksExisting: grantLinksExisting},
	})
}

// pruneExisting takes out of a node's part what g no longer declares: the part of a node that is no
// member, an upgrade to another release, the CLI links it no longer declares (and their grant).
func pruneExisting(g *graph.Graph, name string, r *noderev.Revision) {
	if _, ok := r.Ext[ExistingName]; !ok {
		return
	}
	want := existingOn(g, name)
	if want == nil {
		setExistingPart(r, ExistingPart{})
		return
	}
	p := existingPartOf(r)
	m := Member{Role: string(want.Role)}
	if p.Member != nil && p.Member.Upgrade != nil && p.Member.Role == m.Role &&
		p.Member.Upgrade.Version == want.Version && p.Member.Upgrade.SHA256 == want.SHA256 {
		m.Upgrade = p.Member.Upgrade
	}
	if links := linksOn(g, name); links != nil && p.Member != nil && slices.Equal(p.Member.Links, links.Links) {
		m.Links, m.Relink = p.Member.Links, p.Member.Relink
	}
	setExistingPart(r, ExistingPart{Member: &m})
}

// publishExisting gives a member's revision its part (its role, and the CLI links it declares when
// its mamelet reads them), and takes away a held mark the part has: Protect, which comes after it,
// puts it back while the node is held. It takes away nothing else the declaration in force allows.
func publishExisting(ctx context.Context, st *store.Store, g *graph.Graph, name string) (func(r *noderev.Revision), error) {
	want := existingOn(g, name)
	var links []string
	if l := linksOn(g, name); want != nil && l != nil {
		reads, err := takesLinks(ctx, st, name)
		if err != nil {
			return nil, err
		}
		if reads {
			links = l.Links
		}
	}
	return func(r *noderev.Revision) {
		if want == nil {
			return
		}
		p := existingPartOf(r)
		changed := false
		if p.Member == nil {
			p.Member, changed = &Member{Role: string(want.Role)}, true
		}
		m := *p.Member
		if m.Held {
			// Protect, which comes after, marks a node that is still held.
			m.Held, changed = false, true
		}
		if links != nil && !slices.Equal(m.Links, links) {
			// What mamelet observes: a grant for other links (Relink) is the declaration in force's
			// until Prune takes it away; mamelet checks each link of it against what it finds.
			m.Links, changed = slices.Clone(links), true
			if m.Relink != nil && slices.ContainsFunc(m.Relink.Links, func(f LinkFrom) bool { return !slices.Contains(links, f.Name) }) {
				m.Relink = nil
			}
		}
		if !changed {
			return
		}
		p.Member = &m
		setExistingPart(r, p)
	}, nil
}

// protectExisting takes the upgrade and the change of CLI links out of the part of a protected (or observe-only) node, and marks
// it held: mamelet still observes the member, changes nothing, and its Recover restarts nothing.
func protectExisting(r *noderev.Revision) {
	if _, ok := r.Ext[ExistingName]; !ok {
		return
	}
	p := existingPartOf(r)
	if p.Member != nil {
		m := *p.Member
		m.Upgrade, m.Relink, m.Held = nil, nil, true
		p.Member = &m
	}
	setExistingPart(r, p)
}

// existingOn is the existing-cluster member g declares on node (nil: none).
func existingOn(g *graph.Graph, name string) *ExistingSpec {
	for _, r := range g.Resources {
		if s := ExistingOf(r); s != nil && s.Node == name {
			return s
		}
	}
	return nil
}

// observedExistingAt is what the observation the approved plan was made of has of the member.
func observedExistingAt(s state.Snapshot, name string) (ExistingObserved, error) {
	e, ok := s.Ext[name][ExistingName]
	if !ok || len(e.Payload) == 0 {
		return ExistingObserved{}, fmt.Errorf("the approved plan was made without a report of k3s from %s", name)
	}
	o, readable := decodeObserved(e)
	if !readable {
		return ExistingObserved{}, fmt.Errorf("the report of k3s from %s the approved plan was made of cannot be read", name)
	}
	return o, nil
}

// grantUpgradeExisting grants the upgrade the approved plan showed, and no other: the release and its
// sha256, the binary it replaces and the unit it restarts as the plan's observation found them, and
// for a server the snapshot and etcd's membership.
func grantUpgradeExisting(_ context.Context, q node.GrantRequest) (node.Grant, bool, error) {
	want := ExistingOf(q.Step.Resource)
	if want == nil {
		return node.Grant{}, false, nil
	}
	s := *want
	o, err := observedExistingAt(q.Observed, s.Node)
	if err != nil {
		return node.Grant{}, true, fmt.Errorf("the upgrade of k3s on %s: %w (plan again)", s.Node, err)
	}
	up := ExistingUpgrade{Version: s.Version, SHA256: s.SHA256, Replaces: o.Binary.SHA256, Unit: o.Unit.Name}
	if s.Role == RoleServer {
		up.Snapshot, up.Servers = SnapshotName(s.Version), serverNames(q.Declaration.Resources, s.Cluster)
	}
	mismatch := func(field, approved, now string) error {
		return fmt.Errorf("the upgrade of k3s on %s: the approved plan's %s is %q, the grant's would be %q (plan again)", s.Node, field, approved, now)
	}
	switch {
	case q.Approved("sha256") != up.SHA256:
		return node.Grant{}, true, mismatch("sha256", q.Approved("sha256"), up.SHA256)
	case q.Approved("replaces") != up.Replaces || up.Replaces == "" || up.Replaces == up.SHA256:
		return node.Grant{}, true, mismatch("replaced binary", q.Approved("replaces"), up.Replaces)
	case q.Approved("unit") != up.Unit:
		return node.Grant{}, true, mismatch("unit", q.Approved("unit"), up.Unit)
	case s.Role == RoleServer && q.Approved("etcd members") != strings.Join(up.Servers, ", "):
		return node.Grant{}, true, mismatch("etcd members", q.Approved("etcd members"), strings.Join(up.Servers, ", "))
	}
	g := node.Grant{Node: s.Node, What: "upgrade k3s on " + s.Node + " to " + s.Version, Wait: UpgradeWait}
	g.Put = func(rev *noderev.Revision, once func(string) noderev.Once) error {
		u := up
		u.Grant = once(ActionUpgradeExisting)
		setExistingPart(rev, ExistingPart{Member: &Member{Role: string(s.Role), Upgrade: &u}})
		return nil
	}
	return g, true, nil
}
