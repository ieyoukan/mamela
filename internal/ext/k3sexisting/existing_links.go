package k3sexisting

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/store"
)

// The CLI links of an existing cluster's member (ADR 0019, addendum): /usr/local/bin/kubectl, crictl
// and ctr, which the upstream install script makes symbolic links to k3s. Another installer may have
// pointed them at a versioned copy of k3s (k3s-v1.33.6+k3s1), so that after Mamela upgrades
// /usr/local/bin/k3s they still run the old release. A declaration that says the links are Mamela's
// (NodeK3sExistingLinks, K3s.existing_links) has mamelet observe them, and the plan point at k3s the
// ones that are absent or point elsewhere (k3s.links-existing): never a regular file, a directory or
// anything else at the path, never a link that would shadow the command elsewhere on PATH, never
// the file a link pointed at. It restarts nothing.

// KindExistingLinks says the CLI links of k3s on a member of an existing cluster are Mamela's.
const KindExistingLinks graph.Kind = "NodeK3sExistingLinks"

// OpLinksExisting points the CLI links of a member at k3s.
const OpLinksExisting policy.Op = "k3s.links-existing"

// CapLinksExisting is the capability of the operation: what mamelet does with the grant.
const CapLinksExisting = "k3s.links-existing"

// LinksSpec says the CLI links Links (some of CLILinks, sorted) of k3s on Node, a member of the
// existing cluster Cluster, are Mamela's: symbolic links to /usr/local/bin/k3s.
type LinksSpec struct {
	Node    string
	Cluster string
	Links   []string
}

// LinksOf is the CLI links a resource declares (nil for a resource of another kind).
func LinksOf(r graph.Resource) *LinksSpec { s, _ := r.Ext.(*LinksSpec); return s }

type wireNodeK3sExistingLinks struct {
	Node    *string   `json:"node"`
	Cluster *string   `json:"cluster"`
	Links   *[]string `json:"links"`
}

type canonNodeK3sExistingLinks struct {
	Cluster string   `json:"cluster"`
	Links   []string `json:"links"`
	Node    string   `json:"node"`
}

// linksKind is the kind's definition (registered with the extension's, existing.go).
var linksKind = graph.KindDef{
	Kind: KindExistingLinks, Order: 12,
	New:      func() any { return &LinksSpec{} },
	Decode:   decodeLinks,
	Validate: validateLinks,
	Canonical: func(spec any) any {
		s := spec.(*LinksSpec)
		return canonNodeK3sExistingLinks{Cluster: s.Cluster, Links: s.Links, Node: s.Node}
	},
	Node: func(spec any) string { return spec.(*LinksSpec).Node },
	Fields: func(spec any) map[string]string {
		s := spec.(*LinksSpec)
		return map[string]string{"cluster": s.Cluster, "links": strings.Join(s.Links, ", ")}
	},
	Describe: func(spec any) string {
		s := spec.(*LinksSpec)
		return fmt.Sprintf("the CLI links %s of k3s in /usr/local/bin on %s (cluster %s): symbolic links to k3s, made only where nothing is or a symbolic link points elsewhere; nothing else is replaced or removed",
			strings.Join(s.Links, ", "), s.Node, s.Cluster)
	},
}

func decodeLinks(d *graph.SpecDecoder) any {
	var s wireNodeK3sExistingLinks
	if !d.Strict(&s) {
		return nil
	}
	d.Need(s.Node != nil, "node")
	d.Need(s.Cluster != nil, "cluster")
	d.Need(s.Links != nil, "links")
	if !d.OK() {
		return nil
	}
	links := slices.Clone(*s.Links)
	slices.Sort(links)
	return &LinksSpec{Node: *s.Node, Cluster: *s.Cluster, Links: links}
}

func validateLinks(v *graph.Validator, r graph.Resource) {
	s := LinksOf(r)
	v.NodeRef(r, s.Node)
	if !clusterRe.MatchString(s.Cluster) {
		v.Problem(r, graph.CodeInvalidValue, "spec.cluster", fmt.Sprintf("%q is not a cluster's name", s.Cluster), "")
	}
	if !validLinks(s.Links) {
		v.Problem(r, graph.CodeInvalidValue, "spec.links", fmt.Sprintf("%q are not CLI links of k3s", s.Links),
			"name 1 to 3 of "+strings.Join(CLILinks, ", ")+", each once (K3s.cli_links() are all three)")
	}
	if want := s.Node + "/k3s-links"; r.Name != want {
		v.Problem(r, graph.CodeNameMismatch, "name", fmt.Sprintf("the name should be %q (node/k3s-links)", want), "")
	}
}

// checkLinks refuses CLI links on a node that is not a member of their cluster in the declaration.
func checkLinks(g *graph.Graph, v *graph.Validator) {
	member := map[string]string{}
	for _, r := range g.Resources {
		if s := ExistingOf(r); s != nil {
			member[s.Node] = s.Cluster
		}
	}
	for _, r := range g.Sorted() {
		s := LinksOf(r)
		if s == nil {
			continue
		}
		if c, ok := member[s.Node]; !ok || c != s.Cluster {
			v.Problem(r, graph.CodeConflict, "spec.node", fmt.Sprintf("%s declares the CLI links of k3s on %s, which the declaration has as no member of the existing cluster %s", r.ID(), s.Node, s.Cluster),
				"declare the cluster (K3s.existing) and its links (K3s.existing_links) with the same K3s.Existing: Mamela points the links at the k3s it upgrades, and only on a member")
		}
	}
}

// linksOn are the CLI links g declares on node (nil: none).
func linksOn(g *graph.Graph, name string) *LinksSpec {
	for _, r := range g.Resources {
		if s := LinksOf(r); s != nil && s.Node == name {
			return s
		}
	}
	return nil
}

// takesLinks is whether the node's current report says its mamelet reads the CLI links (LinksWire).
func takesLinks(ctx context.Context, st *store.Store, name string) (bool, error) {
	if st == nil {
		return false, nil
	}
	nr, ok, err := st.CurrentNodeReport(ctx, name)
	if err != nil || !ok {
		return false, err
	}
	return nr.Report.Extensions[ExistingName] >= LinksWire, nil
}

// replaceable is whether mamelet makes the link at its path: nothing is there (and the command is
// nowhere else on PATH), or a symbolic link whose target it reports.
func replaceable(l LinkState) bool {
	switch {
	case l.Error != "":
		return false
	case l.Type == LinkAbsent:
		return l.Elsewhere == ""
	case l.Type == LinkSymlink:
		return linkTargetRe.MatchString(l.Target)
	}
	return false
}

// linkFrom is what a change of CLI links shows was at the path (and its grant matches): the plan's
// diff "from" of a link.
func linkFrom(l LinkState) string {
	switch {
	case l.Type == LinkAbsent:
		return "nothing"
	case l.Type == LinkSymlink:
		return "symbolic link to " + l.Target
	}
	return l.Type
}

// linkTo is what a change of CLI links makes of each.
const linkTo = "symbolic link to k3s (" + k3sBinary + ")"

// linkField is the diff of a link in the plan.
func linkField(name string) string { return binDir + "/" + name }

// toChange are the links of the observation to point at k3s: the declared ones that are absent or
// symbolic links elsewhere (nil when any is something mamelet does not replace: the plan blocks).
func toChange(o ExistingObserved, want *LinksSpec) []LinkState {
	var out []LinkState
	for _, l := range observedLinks(o, want) {
		if !l.LinkOK() {
			out = append(out, l)
		}
	}
	return out
}

// observedLinks are the declared links as mamelet reported them, in the declaration's order (a link
// it did not report is missing).
func observedLinks(o ExistingObserved, want *LinksSpec) []LinkState {
	var out []LinkState
	for _, name := range want.Links {
		if i := slices.IndexFunc(o.Links, func(l LinkState) bool { return l.Name == name }); i >= 0 {
			out = append(out, o.Links[i])
		}
	}
	return out
}

// grantLinksExisting grants the change of CLI links the approved plan showed, and no other: each link
// as the plan's observation found it (nothing there, or a symbolic link to the same target).
func grantLinksExisting(ctx context.Context, q node.GrantRequest) (node.Grant, bool, error) {
	want := LinksOf(q.Step.Resource)
	if want == nil {
		return node.Grant{}, false, nil
	}
	s := *want
	o, err := observedExistingAt(q.Observed, s.Node)
	if err != nil {
		return node.Grant{}, true, fmt.Errorf("the CLI links of k3s on %s: %w (plan again)", s.Node, err)
	}
	reads := q.Observed.Ext[s.Node][ExistingName].Accepts >= LinksWire
	if q.Store != nil {
		if reads, err = takesLinks(ctx, q.Store, s.Node); err != nil {
			return node.Grant{}, true, err
		}
	}
	if !reads {
		return node.Grant{}, true, fmt.Errorf("MAM-NODE-0104: the CLI links of k3s on %s: the mamelet there does not read them (it is older than %s); update mamelet first (docs/mamelet-update.md), then plan again", s.Node, LinksRelease)
	}
	links := toChange(o, &s)
	if len(links) == 0 {
		return node.Grant{}, true, fmt.Errorf("the CLI links of k3s on %s point at k3s already in the approved plan's observation (plan again)", s.Node)
	}
	var change LinksChange
	approved := map[string]string{}
	for _, d := range q.Step.Approved.Diffs {
		approved[d.Field] = d.From + "\x00" + d.To
	}
	for _, l := range links {
		if !replaceable(l) {
			return node.Grant{}, true, fmt.Errorf("the CLI links of k3s on %s: %s is %s, which mamelet does not replace (plan again)", s.Node, linkField(l.Name), linkFrom(l))
		}
	}
	for _, l := range links {
		if got, want := approved[linkField(l.Name)], linkFrom(l)+"\x00"+linkTo; got != want {
			return node.Grant{}, true, fmt.Errorf("the CLI links of k3s on %s: the approved plan's change of %s is not what its observation says (%q) (plan again)", s.Node, linkField(l.Name), linkFrom(l))
		}
		change.Links = append(change.Links, LinkFrom{Name: l.Name, Target: l.Target})
	}
	for _, d := range q.Step.Approved.Diffs {
		if strings.HasPrefix(d.Field, binDir+"/") && !slices.ContainsFunc(change.Links, func(f LinkFrom) bool { return linkField(f.Name) == d.Field }) {
			return node.Grant{}, true, fmt.Errorf("the CLI links of k3s on %s: the approved plan changes %s, which its observation does not (plan again)", s.Node, d.Field)
		}
	}
	names := make([]string, 0, len(change.Links))
	for _, f := range change.Links {
		names = append(names, f.Name)
	}
	g := node.Grant{Node: s.Node, What: "point " + strings.Join(names, ", ") + " at k3s on " + s.Node}
	g.Put = func(rev *noderev.Revision, once func(string) noderev.Once) error {
		p := existingPartOf(rev)
		if p.Member == nil {
			return fmt.Errorf("the revision of %s has no k3s-existing member (plan again)", s.Node)
		}
		m := *p.Member
		if !slices.Equal(m.Links, s.Links) {
			m.Links = slices.Clone(s.Links)
		}
		c := change
		c.Grant = once(ActionLinksExisting)
		m.Relink = &c
		setExistingPart(rev, ExistingPart{Member: &m})
		return nil
	}
	return g, true, nil
}
