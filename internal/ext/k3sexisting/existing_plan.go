package k3sexisting

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/state"
)

// The plan notes of existing clusters (docs/reason-codes.md).
const (
	codeExistingOrder      = "MAM-PLAN-0124" // waits for its turn: servers one at a time, then agents, in the declared order (UpgradeOrder)
	codeExistingHealth     = "MAM-PLAN-0125" // waits for the cluster to be healthy (Ready, etcd), or for an upgrade under way
	codeExistingAwait      = "MAM-PLAN-0126" // waits for mamelet to report the member
	codeExistingFacts      = "MAM-PLAN-0127" // information: what the member runs
	codeExistingUnobserved = "MAM-PLAN-0205" // mamelet cannot observe the member
	codeExistingMismatch   = "MAM-PLAN-0206" // the node is not what the declaration says
	codeExistingFailed     = "MAM-PLAN-0207" // an upgrade failed (rolled back, or left for a person): the cluster's upgrade stops
	codeExistingVersion    = "MAM-PLAN-0208" // a downgrade, or more than one minor release at a time
	codeExistingHeld       = "MAM-PLAN-0209" // another member is observe-only or protected
)

var existingCodes = []string{codeExistingOrder, codeExistingHealth, codeExistingAwait, codeExistingFacts,
	codeExistingUnobserved, codeExistingMismatch, codeExistingFailed, codeExistingVersion, codeExistingHeld,
	codeLinksWait, codeLinksRefused}

// How long the parts of an upgrade may take on the node. ReadyTimeout is how long mamelet waits,
// after it restarts k3s into a new release, for the node to be Ready at it (and a server's etcd
// healthy with every member) before it decides the upgrade failed; RollbackTimeout how long it then
// waits for the node to come back on the previous binary. Each look at the node and its cluster takes
// at most LookTimeout (systemctl, kubectl, and etcd: the local member's list and /health, and each
// member's status, every call bounded), and a restart at most RestartTimeout (mamelet.StartTimeout).
const (
	DownloadTimeout  = 10 * time.Minute
	SnapshotTimeout  = 5 * time.Minute
	ReadyTimeout     = 5 * time.Minute
	RollbackTimeout  = 3 * time.Minute
	RestartTimeout   = 2 * time.Minute
	SystemctlTimeout = 30 * time.Second
	KubectlTimeout   = 30 * time.Second
	EtcdCallTimeout  = 5 * time.Second
	// MaxEtcdMembers is the most members mamelet asks for their health (more: etcd is not read).
	MaxEtcdMembers = 9
	LookTimeout    = SystemctlTimeout + KubectlTimeout + EtcdCallTimeout*(2+MaxEtcdMembers)
	// UpgradeWorstCase is the longest an upgrade takes on the node: the download, the snapshot, two
	// restarts (the upgrade's and a rollback's), the waits for the node (each may end one look and
	// one poll after its timeout), and six looks besides (before the download, before the snapshot,
	// before the restart, at the end of each wait, and before the rollback).
	UpgradeWorstCase = DownloadTimeout + SnapshotTimeout + 2*RestartTimeout + ReadyTimeout + RollbackTimeout + 6*LookTimeout + 2*pollInterval
	// UpgradeWait is how long the apply waits for mamelet's result (and the grant lasts): the worst
	// case, and time for mamelet to take the grant (its round may be busy). A slow upgrade that goes
	// well ends done, not with an unknown outcome.
	UpgradeWait = UpgradeWorstCase + 10*time.Minute
)

// ReadyTimeoutText is ReadyTimeout for a person.
var ReadyTimeoutText = fmt.Sprintf("%d minutes", int(ReadyTimeout.Minutes()))

// previousBinary is where an upgrade keeps the binary it replaced.
const previousBinary = k3sBinary + ".mamela-previous"

func init() {
	plan.Register(plan.Extension{
		Name: ExistingName,
		Planners: map[graph.Kind]plan.Planner{
			KindExisting: {
				Plan:   existingChange,
				Health: existingHealth,
				Reported: func(k *plan.Kit, r graph.Resource) bool {
					e, ok := k.Ext(ExistingOf(r).Node, ExistingName)
					return ok && len(e.Payload) > 0
				},
			},
			KindExistingLinks: {
				Plan:   linksChange,
				Health: linksHealth,
				Reported: func(k *plan.Kit, r graph.Resource) bool {
					e, ok := k.Ext(LinksOf(r).Node, ExistingName)
					return ok && len(e.Payload) > 0
				},
			},
		},
		RestartGate: existingRestartGate,
		Codes:       existingCodes,
	})
}

// member is a member of an existing cluster as the plan sees it.
type member struct {
	r    graph.Resource
	spec *ExistingSpec
	obs  ExistingObserved
	// seen: mamelet's report of it is there, fresh and readable, without an error.
	seen bool
}

// cluster is an existing cluster as the plan sees it: its declared members (by node name) with what
// their mamelets reported.
type cluster struct {
	k       *plan.Kit
	name    string
	members []member
}

func clusterOf(k *plan.Kit, name string) cluster {
	c := cluster{k: k, name: name}
	for _, r := range sameCluster(k.Resources(), name) {
		m := member{r: r, spec: ExistingOf(r)}
		if e, ok := k.Ext(m.spec.Node, ExistingName); ok && !k.Stale(e.ObservedAt) {
			if o, readable := decodeObserved(e); readable && o.Error == "" {
				m.obs, m.seen = o, true
			}
		}
		c.members = append(c.members, m)
	}
	return c
}

func decodeObserved(e state.ExtObservation) (ExistingObserved, bool) {
	var o ExistingObserved
	if len(e.Payload) == 0 || decodeExistingStrict(e.Payload, &o) != nil {
		return ExistingObserved{}, false
	}
	return o, true
}

func (c cluster) servers() []member {
	var out []member
	for _, m := range c.members {
		if m.spec.Role == RoleServer {
			out = append(out, m)
		}
	}
	return out
}

// node is what the cluster's servers say of a Kubernetes node: the release its kubelet reports (the
// first server's, by name, that lists it), whether every server that lists it says it is Ready, and
// whether any lists it.
func (c cluster) node(name string) (version string, ready, listed bool) {
	ready = true
	for _, s := range c.servers() {
		if !s.seen {
			continue
		}
		for _, n := range s.obs.Nodes {
			if n.Name == name {
				if !listed {
					version = n.Version
				}
				listed = true
				ready = ready && n.Ready
			}
		}
	}
	return version, ready && listed, listed
}

// current is whether a member runs its declared release: the declared binary, running it (not an
// older process), and its Kubernetes node reports that release.
func (c cluster) current(m member) bool {
	if !m.seen || m.obs.Binary.SHA256 != m.spec.SHA256 || !m.obs.Running || m.obs.Stale {
		return false
	}
	v, _, listed := c.node(m.spec.Node)
	d, okD := ParseRelease(m.spec.Version)
	n, okN := ParseRelease(v)
	return listed && okD && okN && d.Compare(n) == 0
}

// running is the release a member runs: what its Kubernetes node reports, or else what its binary
// says it is ("" unknown).
func (c cluster) running(m member) string {
	if v, _, listed := c.node(m.spec.Node); listed && v != "" {
		return v
	}
	if !m.obs.Stale {
		return m.obs.Binary.Version
	}
	return ""
}

// facts says what a member runs, for the plan: never an address or the token.
func facts(c cluster, m member) string {
	o := m.obs
	var b strings.Builder
	unit := "no unit of k3s"
	if o.Unit.Name != "" {
		unit = o.Unit.Name + ".service"
		switch o.Unit.Origin {
		case originInstall:
			unit += " (the install script's)"
		case originMamelet:
			unit += " (mamelet's)"
		default:
			unit += " (written by hand?)"
		}
		if o.Unit.Mode != "" {
			unit += " runs k3s " + o.Unit.Mode
		}
	}
	fmt.Fprintf(&b, "%s: %s", m.spec.Node, unit)
	switch {
	case o.Binary.SHA256 == "":
		b.WriteString("; no /usr/local/bin/k3s")
	default:
		v := o.Binary.Version
		if v == "" {
			v = "a release it does not say"
		}
		fmt.Fprintf(&b, "; binary %s (sha256 %s)", v, o.Binary.SHA256[:min(12, len(o.Binary.SHA256))])
	}
	switch {
	case !o.Running:
		b.WriteString(", not running")
	case o.Stale:
		b.WriteString(", running an older process than the binary")
	default:
		b.WriteString(", running")
	}
	switch join := observedJoin(o); {
	case join == JoinDigest(m.spec.Join):
		b.WriteString("; joins the declared join URL")
	case join != "":
		b.WriteString("; joins another URL than the declared one")
	}
	if o.Unit.ClusterInit || o.Config.ClusterInit {
		b.WriteString("; cluster-init")
	}
	if v, ready, listed := c.node(m.spec.Node); listed {
		state := "not Ready"
		if ready {
			state = "Ready"
		}
		fmt.Fprintf(&b, "; Kubernetes node %s at %s", state, v)
	}
	if m.spec.Role == RoleServer && o.Etcd != nil {
		if o.Etcd.Error != "" {
			fmt.Fprintf(&b, "; etcd cannot be read: %s", o.Etcd.Error)
		} else {
			fmt.Fprintf(&b, "; etcd %d of %d members healthy (%s)", o.Etcd.HealthyCount(), len(o.Etcd.Members), o.Etcd.Names())
		}
	}
	if o.Previous != "" {
		fmt.Fprintf(&b, "; previous binary kept (sha256 %s)", o.Previous[:min(12, len(o.Previous))])
	}
	return b.String()
}

// observedJoin is JoinDigest of the URL the member's unit, or else its config.yaml, says it joins
// ("" none).
func observedJoin(o ExistingObserved) string {
	if o.Unit.JoinSHA256 != "" {
		return o.Unit.JoinSHA256
	}
	return o.Config.JoinSHA256
}

// mismatch says how a member is not what the declaration says ("" when it is).
func mismatch(c cluster, m member) (string, string) {
	o, want := m.obs, m.spec
	switch {
	case o.Binary.SHA256 == "":
		return fmt.Sprintf("%s has no k3s binary at /usr/local/bin/k3s", want.Node),
			"Mamela upgrades a k3s that the install script put there, and never installs one on an existing member: check the node and the declaration"
	case o.Binary.Error != "":
		return fmt.Sprintf("the k3s binary on %s does not say its release: %s", want.Node, o.Binary.Error),
			"check /usr/local/bin/k3s on the node (k3s --version)"
	case o.Unit.Name == "":
		return fmt.Sprintf("%s has no k3s.service or k3s-agent.service in /etc/systemd/system", want.Node),
			"Mamela restarts the unit the install script wrote, and never writes one: check how k3s runs on the node"
	case o.Unit.Mode != string(want.Role):
		mode := o.Unit.Mode
		if mode == "" {
			mode = "neither server nor agent"
		}
		return fmt.Sprintf("the declaration says %s is a %s of cluster %s, but its unit %s.service runs k3s %s", want.Node, want.Role, want.Cluster, o.Unit.Name, mode),
			"declare the node's real role (K3s.Existing(servers: ..., agents: ...)); Mamela never changes a node's role"
	}
	if join := observedJoin(o); join != "" && join != JoinDigest(want.Join) {
		return fmt.Sprintf("%s joins another URL than the declared join URL %s of cluster %s (the plan does not show the node's: it may be an address)", want.Node, want.Join, want.Cluster),
			"declare the URL the members join at (the unit's --server or config.yaml's server), or the node in the cluster it belongs to"
	} else if join == "" && want.Role == RoleAgent {
		return fmt.Sprintf("neither the unit nor config.yaml of the agent %s names the server it joins", want.Node),
			"Mamela reads only --server of the unit and server: of /etc/rancher/k3s/config.yaml (never the environment files, which may hold the token); name the join URL in one of them"
	}
	if want.Role == RoleServer && o.Running && o.NodesError == "" && len(o.Nodes) > 0 &&
		!slices.ContainsFunc(o.Nodes, func(n NodeState) bool { return n.Name == want.Node }) {
		return fmt.Sprintf("the Kubernetes nodes the server %s sees include none named %s", want.Node, want.Node),
			"Mamela takes the Kubernetes node's name to be the machine's: name the machine as its Kubernetes node (its hostname)"
	}
	if o.Binary.SHA256 == want.SHA256 && o.Running && o.Stale && o.Record == nil {
		return fmt.Sprintf("the binary on %s is the declared one (sha256 %s) but k3s runs an older process: the binary was replaced without a restart", want.Node, want.SHA256[:12]),
			"Mamela restarts k3s only as part of an upgrade it makes: find out who replaced it, then restart k3s by hand (systemctl restart " + o.Unit.Name + ") or put the old binary back"
	}
	return "", ""
}

// existingChange plans a member of an existing cluster: in sync when it runs the declared release,
// otherwise its upgrade, once the gates allow it (servers one at a time, then agents, in the declared
// order: UpgradeOrder; every member
// Ready; a server only with etcd healthy at full membership; one minor release at a time; nothing
// failed before), or why not.
func existingChange(k *plan.Kit, r graph.Resource) plan.Change {
	want := ExistingOf(r)
	c := plan.NewChange(r)
	if ok, note := k.NodeReady(want.Node); !ok {
		c.Status, c.Note = plan.StatusWaiting, note
		return c
	}
	if status, note := k.ExtNotTaken(want.Node, ExistingName, ExistingWire, ExistingRelease); note != nil {
		c.Status, c.Note = status, note
		return c
	}
	e, reported := k.Ext(want.Node, ExistingName)
	o, readable := decodeObserved(e)
	blocked := func(code, message, hint string) plan.Change {
		c.Status, c.Note = plan.StatusBlocked, &plan.Note{Code: code, Message: message, Hint: hint}
		return c
	}
	switch {
	case reported && len(e.Payload) > 0 && !readable:
		return blocked(codeExistingUnobserved, fmt.Sprintf("the report of mamelet on %s about k3s cannot be read", want.Node),
			"the node's mamelet and this Control Plane do not agree on the report's form: update mamelet (docs/mamelet-update.md)")
	case !reported || len(e.Payload) == 0:
		c.Status, c.Note = k.AwaitAgent(want.Node, &plan.Note{Code: codeExistingAwait,
			Message: fmt.Sprintf("waits for the agent on %s to report its k3s", want.Node)})
		return c
	case k.Stale(e.ObservedAt):
		c.Status, c.Note = plan.StatusBlocked, k.StaleNote(e.ObservedAt)
		return c
	case o.Error != "":
		return blocked(codeExistingUnobserved, fmt.Sprintf("the agent on %s cannot observe its k3s: %s", want.Node, o.Error),
			"fix it on the node, then plan again")
	}
	cl := clusterOf(k, want.Cluster)
	me := member{r: r, spec: want, obs: o, seen: true}
	about := facts(cl, me)
	with := func(n *plan.Note) *plan.Note { n.Message += " (observed: " + about + ")"; return n }
	if msg, hint := mismatch(cl, me); msg != "" {
		c.Status, c.Note = plan.StatusBlocked, with(&plan.Note{Code: codeExistingMismatch, Message: msg, Hint: hint})
		return c
	}
	// A failed upgrade, to any release on any member, stops the cluster's upgrade until a person has
	// looked at it and removed the record (declaring another release does not clear it).
	for _, m := range cl.members {
		if m.seen && m.obs.Record != nil && m.obs.Record.State == RecordFailed {
			c.Status, c.Note = plan.StatusBlocked, with(&plan.Note{Code: codeExistingFailed,
				Message: fmt.Sprintf("the upgrade of %s to %s failed, so the upgrade of cluster %s stops: %s", m.spec.Node, m.obs.Record.Version, want.Cluster, m.obs.Record.Detail),
				Hint: fmt.Sprintf("find out why on %s (journalctl -u %s); then remove mamelet's record of it (%s in mamelet's state directory, /var/lib/mamelet by default) before any member is upgraded again (to this release or another)",
					m.spec.Node, unitOr(m.obs.Unit.Name), recordName)})
			return c
		}
	}
	if cl.current(me) {
		c = k.WithOps(c)
		c.Note = &plan.Note{Code: codeExistingFacts, Message: about}
		return c
	}
	waiting := func(code, message, hint string) plan.Change {
		c.Status, c.Note = plan.StatusWaiting, with(&plan.Note{Code: code, Message: message, Hint: hint})
		return c
	}
	for _, m := range cl.members {
		if m.seen && m.obs.Record != nil && m.obs.Record.State == RecordUpgrading {
			return waiting(codeExistingHealth, fmt.Sprintf("an upgrade of %s to %s is under way (mamelet has not finished it)", m.spec.Node, m.obs.Record.Version),
				"mamelet finishes it, or puts the previous binary back when the node is not Ready in time; plan again in a few minutes")
		}
	}
	// The binary is the declared one already (an upgrade has just replaced it and restarted k3s), but
	// the release is not yet what its node reports: k3s is coming back. Nothing is planned again
	// (an upgrade "to" the binary it runs would be refused by mamelet: it replaces only what the plan
	// saw); the next plan sees it current. A process older than the binary is a mismatch (above).
	if o.Binary.SHA256 == want.SHA256 {
		return waiting(codeExistingHealth, fmt.Sprintf("the binary on %s is the declared release already; waits for k3s there to run it and its node to report %s", want.Node, want.Version),
			"k3s is coming back after an upgrade: plan again in a minute; if it does not, look at journalctl -u "+unitOr(o.Unit.Name)+" on "+want.Node)
	}
	// One minor release at a time, and never back.
	running := cl.running(me)
	d, _ := ParseRelease(want.Version)
	n, okN := ParseRelease(running)
	switch {
	case !okN:
		return blocked(codeExistingMismatch, fmt.Sprintf("the release k3s runs on %s is not known (its node reports %q)", want.Node, running),
			"the upgrade is planned from the release that runs: check k3s on the node (k3s --version) and that a server lists its node")
	case d.Compare(n) < 0:
		c.Status, c.Note = plan.StatusBlocked, with(&plan.Note{Code: codeExistingVersion,
			Message: fmt.Sprintf("k3s on %s runs %s and the declaration says %s, an older release: Mamela does not downgrade a cluster", want.Node, running, want.Version),
			Hint:    "if this is a typo, fix the version (and sha256); to really go back, restore the cluster from an etcd snapshot taken at that release (k3s's own procedure)"})
		return c
	case d.Major != n.Major || d.Minor > n.Minor+1:
		c.Status, c.Note = plan.StatusBlocked, with(&plan.Note{Code: codeExistingVersion,
			Message: fmt.Sprintf("k3s on %s runs %s and the declaration says %s: an upgrade goes one minor release at a time (Kubernetes does not support skipping one)", want.Node, running, want.Version),
			Hint:    fmt.Sprintf("declare the latest v%d.%d.x release first, upgrade the whole cluster to it, then the next minor", n.Major, n.Minor+1)})
		return c
	}
	for _, m := range cl.members {
		if m.spec.Node != want.Node && k.Policy().Holds(m.spec.Node) && !k.Policy().Holds(want.Node) {
			return blocked(codeExistingHeld, fmt.Sprintf("%s of cluster %s is observe-only (or protected), so no member of the cluster is upgraded", m.spec.Node, want.Cluster),
				"a cluster is upgraded as a whole: take every member out of observe_only together (mamela.site.toml or the policy), or none")
		}
	}
	for _, m := range cl.members {
		if !m.seen {
			return waiting(codeExistingOrder, fmt.Sprintf("waits for mamelet on %s to report its k3s (fresh) before any member of cluster %s is upgraded", m.spec.Node, want.Cluster),
				"every member is observed before the cluster's upgrade goes on: enroll mamelet on it (mamela controlplane enroll) or look at why it does not report")
		}
	}
	for _, m := range cl.members {
		if msg, _ := mismatch(cl, m); msg != "" && m.spec.Node != want.Node {
			return blocked(codeExistingMismatch, fmt.Sprintf("no member of cluster %s is upgraded while %s is not what the declaration says: %s", want.Cluster, m.spec.Node, msg),
				"the plan of "+m.spec.Node+" says how to resolve it")
		}
	}
	if note := cl.versions(want); note != nil {
		c.Status, c.Note = plan.StatusBlocked, with(note)
		return c
	}
	// A member's machine and k3s never restart in the same plan: the machine's restart goes first.
	for _, m := range cl.members {
		if k.MachineRestarts(m.spec.Node) {
			return waiting(codeExistingOrder, fmt.Sprintf("waits for machine %s of cluster %s, which this plan restarts, before k3s on %s is upgraded (a member's machine and k3s never restart in the same plan)", m.spec.Node, want.Cluster, want.Node),
				"apply the plan that restarts the machine, then plan again")
		}
	}
	if note := cl.turn(me); note != nil {
		c.Status, c.Note = plan.StatusWaiting, with(note)
		return c
	}
	if status, note := cl.health(me); note != nil {
		c.Status, c.Note = status, with(note)
		return c
	}

	servers := len(cl.servers())
	serverList := strings.Join(serverNames(k.Resources(), want.Cluster), ", ")
	unit := o.Unit.Name
	order, declared := UpgradeOrder(k.Resources(), want.Cluster)
	c.Diffs = []plan.Diff{
		diff("version", running, want.Version),
		diff("order", "", fmt.Sprintf("one member at a time: %s", orderText(order, declared))),
		diff("sha256", o.Binary.SHA256, want.SHA256),
		diff("from", "", noderev.K3sReleases+"/"+noderev.K3sTag(want.Version)+"/k3s (k3s-arm64 on arm64)"),
		diff("replaces", "", o.Binary.SHA256),
		diff("keeps", "", "the binary it replaces, as "+previousBinary+", for a rollback"),
		diff("unit", "", unit),
	}
	waits := fmt.Sprintf("Kubernetes node %s Ready at %s", want.Node, want.Version)
	restarts := fmt.Sprintf("systemctl restart %s on %s: the k3s process restarts (its kubelet", unit, want.Node)
	if want.Role == RoleServer {
		c.Diffs = append(c.Diffs,
			diff("etcd members", "", serverList),
			diff("snapshot", "", fmt.Sprintf("k3s etcd-snapshot save --name %s on %s, just before the binary is replaced", SnapshotName(want.Version), want.Node)))
		waits += fmt.Sprintf(" and etcd's members exactly the servers %s, all healthy", serverList)
		restarts += fmt.Sprintf(", and this server's API server and etcd member: %d of %d etcd members stay up", servers-1, servers)
	}
	restarts += "); pods keep running (KillMode=process: containerd and its containers are not stopped), the node is not Ready for a while; nothing is cordoned or drained"
	c.Diffs = append(c.Diffs,
		diff("restarts", "", restarts),
		diff("waits", "", waits+" within "+ReadyTimeoutText+"; otherwise the cluster's upgrade stops (MAM-PLAN-0207): when this node is the one not well, mamelet puts the previous binary back and restarts k3s again, only if every other etcd member is healthy just before; when another member is not, it restarts nothing and leaves the new release"),
		diff("untouched", "", "the token, /etc/rancher/k3s/config.yaml, the unit's file, the cluster's manifests and nodes: Mamela does not write or delete them"))
	c = k.WithOps(c, policy.Subject{Op: OpUpgradeExisting})
	c.Note = &plan.Note{Code: codeExistingFacts, Message: about}
	return c
}

// versions says why the declared release cannot be the cluster's next (nil: it can), from what every
// member runs: never older than any member's, at most one minor release above the lowest's, and while
// the members run different releases, only the highest of them (the upgrade under way is finished
// before another begins).
func (c cluster) versions(want *ExistingSpec) *plan.Note {
	d, _ := ParseRelease(want.Version)
	var lo, hi Release
	var loAt, hiAt string
	for i, m := range c.members {
		running := c.running(m)
		r, ok := ParseRelease(running)
		if !ok {
			return &plan.Note{Code: codeExistingMismatch, Message: fmt.Sprintf("the release k3s runs on %s of cluster %s is not known (its node reports %q), so no member is upgraded", m.spec.Node, c.name, running),
				Hint: "an upgrade is planned from the releases that run: check k3s on the node (k3s --version) and that a server lists its node"}
		}
		if i == 0 || r.Compare(lo) < 0 {
			lo, loAt = r, m.spec.Node+" runs "+running
		}
		if i == 0 || r.Compare(hi) > 0 {
			hi, hiAt = r, m.spec.Node+" runs "+running
		}
	}
	switch {
	case d.Compare(hi) < 0:
		return &plan.Note{Code: codeExistingVersion,
			Message: fmt.Sprintf("the declaration says %s for cluster %s, older than a member runs (%s): Mamela does not downgrade a cluster", want.Version, c.name, hiAt),
			Hint:    "if this is a typo, fix the version (and sha256); to really go back, restore the cluster from an etcd snapshot taken at that release (k3s's own procedure)"}
	case d.Major != lo.Major || d.Minor > lo.Minor+1:
		return &plan.Note{Code: codeExistingVersion,
			Message: fmt.Sprintf("the declaration says %s for cluster %s, and its oldest member is at v%d.%d (%s): an upgrade goes one minor release at a time, for every member (Kubernetes does not support skipping one)", want.Version, c.name, lo.Major, lo.Minor, loAt),
			Hint:    fmt.Sprintf("declare the latest v%d.%d.x release first, upgrade the whole cluster to it, then the next minor", lo.Major, lo.Minor+1)}
	case lo.Compare(hi) != 0 && d.Compare(hi) != 0:
		return &plan.Note{Code: codeExistingVersion,
			Message: fmt.Sprintf("the members of cluster %s run different releases (%s; %s), and the declaration says %s: the upgrade under way is finished before another begins", c.name, loAt, hiAt, want.Version),
			Hint:    "declare the release the upgraded members run until every member runs it, then the next one"}
	}
	return nil
}

func unitOr(name string) string {
	if name == "" {
		return unitK3s
	}
	return name
}

// member is the declared member on node (with what its mamelet reported).
func (c cluster) member(node string) member {
	for _, m := range c.members {
		if m.spec.Node == node {
			return m
		}
	}
	return member{}
}

// turn says what a member's upgrade waits for in the cluster's order (nil: it is its turn): every
// member before it in UpgradeOrder (the servers first, one at a time, then the agents, each in the
// declared order) runs the declared release.
func (c cluster) turn(me member) *plan.Note {
	order, declared := UpgradeOrder(c.k.Resources(), c.name)
	hint := "apply the plan that upgrades it, then plan again"
	if !declared {
		hint += "; " + orderHint
	}
	for _, r := range order {
		m := c.member(ExistingOf(r).Node)
		if m.spec.Node == me.spec.Node {
			return nil
		}
		if c.current(m) {
			continue
		}
		if m.spec.Role == RoleServer && me.spec.Role == RoleAgent {
			return &plan.Note{Code: codeExistingOrder, Message: fmt.Sprintf("waits for the server %s to run %s before the agent %s is upgraded (the servers first, one at a time: %s)", m.spec.Node, me.spec.Version, me.spec.Node, orderText(order, declared)),
				Hint: "the servers' upgrades come in this or earlier plans; " + hint}
		}
		return &plan.Note{Code: codeExistingOrder, Message: fmt.Sprintf("waits for %s to run %s before %s is upgraded (one member at a time: %s)", m.spec.Node, me.spec.Version, me.spec.Node, orderText(order, declared)),
			Hint: hint}
	}
	return nil
}

// health says why the cluster is not healthy enough for an upgrade of me (nil: it is): every member's
// Kubernetes node Ready, as every server sees it; for a server, etcd with exactly the declared servers
// as members, each healthy, as every server sees it. A membership that differs from the declaration is
// the declaration's problem (blocked); anything else may pass (waiting).
func (c cluster) health(me member) (plan.Status, *plan.Note) {
	var notReady []string
	for _, s := range c.servers() {
		switch {
		case !s.obs.Running:
			notReady = append(notReady, s.spec.Node+" (k3s does not run)")
		case s.obs.NodesError != "" || len(s.obs.Nodes) == 0:
			return plan.StatusWaiting, &plan.Note{Code: codeExistingHealth,
				Message: fmt.Sprintf("waits for the server %s to report the cluster's Kubernetes nodes before %s is upgraded%s", s.spec.Node, me.spec.Node, suffix(s.obs.NodesError)),
				Hint:    "a server reports them with its own kubeconfig while k3s runs; if it never does, look at k3s on the server"}
		}
	}
	for _, m := range c.members {
		if _, ready, _ := c.node(m.spec.Node); !ready && !slices.ContainsFunc(notReady, func(s string) bool { return strings.HasPrefix(s, m.spec.Node+" ") }) {
			notReady = append(notReady, m.spec.Node)
		}
	}
	if len(notReady) > 0 {
		return plan.StatusWaiting, &plan.Note{Code: codeExistingHealth,
			Message: fmt.Sprintf("waits for every member of cluster %s to be Ready before %s is upgraded (not Ready: %s)", c.name, me.spec.Node, strings.Join(notReady, ", ")),
			Hint:    "an upgrade goes on only on a healthy cluster; find out why the node is not Ready"}
	}
	if me.spec.Role != RoleServer {
		return "", nil
	}
	names := serverNames(c.k.Resources(), c.name)
	for _, s := range c.servers() {
		e := s.obs.Etcd
		switch {
		case e == nil || e.Error != "":
			why := ""
			if e != nil {
				why = ": " + e.Error
			}
			return plan.StatusWaiting, &plan.Note{Code: codeExistingHealth,
				Message: fmt.Sprintf("waits for the server %s to report etcd's health before the server %s is upgraded%s", s.spec.Node, me.spec.Node, why),
				Hint:    "mamelet (0.12.1 or later: 0.12.0 cannot read k3s's etcd, update it) reads the local etcd member at k3s's https://127.0.0.1:2382 and asks each member over gRPC, with the server's own etcd client certificate; if it never can, look at etcd on the server"}
		case e.Membership(names) != "" && e.HealthyCount() == len(e.Members):
			return plan.StatusBlocked, &plan.Note{Code: codeExistingMismatch,
				Message: fmt.Sprintf("etcd of cluster %s has the members %s, as %s sees it, and the declared servers are %s (%s): a server's upgrade needs the declared servers to be etcd's whole membership", c.name, e.Names(), s.spec.Node, strings.Join(names, ", "), e.Membership(names)),
				Hint:    "declare every server of the cluster (and only those), each named as its Kubernetes node (k3s names a member <node>-<8 hex digits>), or take the member that is not a server out of etcd (k3s's own procedure)"}
		case !e.Healthy(names):
			return plan.StatusWaiting, &plan.Note{Code: codeExistingHealth,
				Message: fmt.Sprintf("waits for etcd of cluster %s to have its members %s all healthy before the server %s is upgraded (%s sees %d of %d healthy: %s)", c.name, strings.Join(names, ", "), me.spec.Node, s.spec.Node, e.HealthyCount(), len(e.Members), e.Names()),
				Hint:    "restarting a server with an unhealthy etcd member could lose the quorum; find out why the member is not healthy"}
		}
	}
	return "", nil
}

func suffix(s string) string {
	if s == "" {
		return ""
	}
	return " (" + s + ")"
}

// existingRestartGate says what the restart of a machine that is a member of an existing cluster
// waits for: the machines of a cluster restart one at a time (the agents first, then the servers,
// each in the order of UpgradeOrder: the declared order), only while every member is Ready (and, for a server, etcd healthy at
// full membership), and never while an upgrade of k3s in the cluster is under way or has failed. A
// plan that restarts two servers of three takes etcd's quorum away. The other way round, an upgrade
// of k3s waits while the plan restarts any member's machine (existingChange): the two never come in
// the same plan.
func existingRestartGate(k *plan.Kit, machine graph.Resource) *plan.Note {
	var mine *ExistingSpec
	for _, r := range k.Resources() {
		if s := ExistingOf(r); s != nil && s.Node == machine.Name {
			mine = s
		}
	}
	if mine == nil {
		return nil
	}
	cl := clusterOf(k, mine.Cluster)
	order, declared := UpgradeOrder(k.Resources(), mine.Cluster)
	place := map[string]int{} // a member's place in the cluster's order
	for i, r := range order {
		place[ExistingOf(r).Node] = i
	}
	for _, m := range cl.members {
		if m.seen && m.obs.Record != nil {
			return &plan.Note{Code: codeExistingHealth, Message: fmt.Sprintf("waits for the k3s upgrade of %s (%s) to end before machine %s of cluster %s is restarted", m.spec.Node, m.obs.Record.State, machine.Name, mine.Cluster),
				Hint: "a member's machine is not restarted while an upgrade of k3s in the cluster is under way or has failed; see the plan of " + m.spec.Node}
		}
	}
	for _, m := range cl.members {
		before := m.spec.Role != mine.Role && m.spec.Role == RoleAgent || m.spec.Role == mine.Role && place[m.spec.Node] < place[mine.Node]
		if m.spec.Node != mine.Node && before && k.MachineRestarts(m.spec.Node) {
			return &plan.Note{Code: codeExistingOrder, Message: fmt.Sprintf("waits for machine %s to be restarted before %s (the machines of cluster %s restart one at a time: the agents, then the servers, each %s)", m.spec.Node, machine.Name, mine.Cluster, orderHow(declared)),
				Hint: "apply the plan that restarts it, then plan again"}
		}
	}
	for _, m := range cl.members {
		if !m.seen {
			return &plan.Note{Code: codeExistingHealth, Message: fmt.Sprintf("waits for mamelet on %s to report its k3s before machine %s of cluster %s is restarted", m.spec.Node, machine.Name, mine.Cluster),
				Hint: "a member's machine restarts only when the whole cluster is seen healthy"}
		}
	}
	var me member
	for _, m := range cl.members {
		if m.spec.Node == mine.Node {
			me = m
		}
	}
	if _, note := cl.health(me); note != nil {
		n := *note
		n.Message = strings.Replace(n.Message, "is upgraded", "'s machine is restarted", 1)
		return &n
	}
	return nil
}
