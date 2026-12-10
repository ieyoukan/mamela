package k3sexisting

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/reconcile"
	"github.com/ieyoukan/mamela/internal/state"
	"github.com/ieyoukan/mamela/provider/protocol"
)

// The example cluster: three servers (embedded etcd) and one agent, joined at a VIP. Names and
// addresses are examples.
const (
	join    = "https://k3s.example.internal:6443"
	oldVer  = "v1.33.6+k3s1"
	newVer  = "v1.34.2+k3s1"
	skipVer = "v1.35.0+k3s1"
)

var (
	oldSum   = strings.Repeat("a", 64)
	newSum   = strings.Repeat("b", 64)
	nodes    = []string{"k3s-1", "k3s-2", "k3s-3", "k3s-4"}
	servers3 = []string{"k3s-1", "k3s-2", "k3s-3"}
)

func roleOf(n string) Role {
	if n == "k3s-4" {
		return RoleAgent
	}
	return RoleServer
}

func memberRes(n, version, sum string) string {
	return fmt.Sprintf(`{"kind":"NodeK3sExisting","name":"%s/k3s","spec":{"cluster":"home","join":"%s","node":"%s","role":"%s","sha256":"%s","version":"%s"}}`,
		n, join, n, roleOf(n), sum, version)
}

func decode(extra ...string) (*graph.Graph, error) {
	var rs []string
	for _, n := range nodes {
		rs = append(rs, fmt.Sprintf(`{"kind":"TestVM","name":"%s","provider":"test","spec":{}}`, n))
	}
	return graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[` + strings.Join(append(rs, extra...), ",") + `]}`))
}

// cluster declares the whole cluster at a release.
func clusterAt(t *testing.T, version, sum string) *graph.Graph {
	t.Helper()
	var ms []string
	for _, n := range nodes {
		ms = append(ms, memberRes(n, version, sum))
	}
	g, err := decode(ms...)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

var pt0 = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// world is what every member's mamelet reports: by default each runs oldVer, Ready, etcd healthy
// with the three servers.
type world struct {
	obs     map[string]*ExistingObserved
	accepts int
	// restarts are the machines the plan restarts (their provider's change interrupts them).
	restarts map[string]bool
}

func newWorld() *world {
	w := &world{obs: map[string]*ExistingObserved{}, accepts: ExistingWire}
	for _, n := range nodes {
		o := &ExistingObserved{
			Binary: BinaryState{SHA256: oldSum, Version: oldVer},
			Unit:   UnitState{Name: "k3s", Mode: string(roleOf(n)), Origin: originInstall, JoinSHA256: JoinDigest(join)},
			Config: ConfigState{Exists: true}, Running: true,
		}
		if n == "k3s-1" {
			o.Unit.JoinSHA256, o.Unit.ClusterInit = "", true
		}
		w.obs[n] = o
	}
	w.setNodes(func(string) (string, bool) { return oldVer, true })
	w.setEtcd(3, 3)
	return w
}

// setNodes sets what every server sees of every node (version, Ready).
func (w *world) setNodes(f func(n string) (string, bool)) {
	var ns []NodeState
	for _, n := range nodes {
		v, ready := f(n)
		ns = append(ns, NodeState{Name: n, Version: v, Ready: ready})
	}
	for _, n := range nodes {
		if roleOf(n) == RoleServer {
			w.obs[n].Nodes = ns
		} else {
			w.obs[n].Nodes = nil
		}
	}
}

// setEtcd sets etcd as every server sees it: members, of which healthy answer.
func (w *world) setEtcd(members, healthy int) {
	for _, n := range nodes {
		if roleOf(n) != RoleServer {
			continue
		}
		e := &EtcdState{}
		for i := range members {
			e.Members = append(e.Members, EtcdMember{Name: fmt.Sprintf("k3s-%d-0a1b2c3d", i+1), Healthy: i < healthy})
		}
		w.obs[n].Etcd = e
	}
}

// upgraded makes a member run newVer.
func (w *world) upgraded(n string) {
	w.obs[n].Binary = BinaryState{SHA256: newSum, Version: newVer}
	for _, s := range nodes {
		for i := range w.obs[s].Nodes {
			if w.obs[s].Nodes[i].Name == n {
				w.obs[s].Nodes[i].Version = newVer
			}
		}
	}
}

func (w *world) snapshot(g *graph.Graph) state.Snapshot {
	s := state.Empty(pt0.Add(time.Minute))
	provided := map[string]state.Provided{}
	for i, r := range g.Resources {
		if r.Provided != nil {
			pr := state.Provided{Provider: r.Provided.Provider, Kind: r.Kind, Name: r.Name, Declared: true,
				SpecDigest: state.SpecDigest(r.Provided.Spec), ObservedAt: pt0,
				Observed: protocol.Observed{ID: r.ID(), Kind: r.Kind, Name: r.Name, Exists: true, Owned: true, IDs: map[string]string{"vmid": fmt.Sprint(7001 + i)},
					Node: &protocol.ObservedNode{ID: int64(7001 + i), Running: true, UptimeSeconds: 3600}}}
			if w.restarts[r.Name] {
				pr.Changes = []state.ProvidedChange{{Change: protocol.Change{Resource: r.ID(), Kind: r.Kind, Op: "resize-vm", Reasons: []string{"resize-vm"}},
					Verified: protocol.Verified{Effects: []protocol.Effect{protocol.EffectRestart}}}}
			}
			provided[r.ID()] = pr
		}
	}
	s.AddProvided(provided)
	s.Mamelets = map[string]state.Mamelet{}
	s.Ext = map[string]map[string]state.ExtObservation{}
	for _, n := range nodes {
		s.Mamelets[n+"/mamelet"] = state.Mamelet{SHA256: strings.Repeat("ab", 32), Version: ExistingRelease, ObservedAt: pt0}
		if w.accepts == 0 {
			continue
		}
		o := state.ExtObservation{Accepts: w.accepts, ObservedAt: pt0}
		if w.obs[n] != nil {
			o.Payload = encodeExisting(*w.obs[n])
		}
		s.Ext[n] = map[string]state.ExtObservation{ExistingName: o}
	}
	out, err := state.Decode(s.Canonical())
	if err != nil {
		panic(err)
	}
	return out
}

func changeOf(t *testing.T, p *plan.Plan, n string) plan.Change {
	t.Helper()
	for _, c := range p.Changes {
		if c.Kind == KindExisting && c.Name == n+"/k3s" {
			return c
		}
	}
	t.Fatalf("no change of %s in %s", n, p.Canonical())
	return plan.Change{}
}

func expect(t *testing.T, c plan.Change, status plan.Status, code string) {
	t.Helper()
	if c.Status != status || c.Note == nil || c.Note.Code != code {
		note := "<none>"
		if c.Note != nil {
			note = c.Note.Code + " " + c.Note.Message
		}
		t.Errorf("%s: %s with %s, want %s with %s", c.Name, c.Status, note, status, code)
	}
	if status != plan.StatusChange && len(c.Operations) > 0 {
		t.Errorf("%s: %s with operations %v", c.Name, status, c.Operations)
	}
}

func build(t *testing.T, g *graph.Graph, w *world, pol policy.Policy) *plan.Plan {
	t.Helper()
	p := plan.Build(g, w.snapshot(g), pol)
	if q := plan.Build(g, w.snapshot(g), pol); q.Digest != p.Digest {
		t.Errorf("two plans of the same inputs differ: %s %s", p.Digest, q.Digest)
	}
	return p
}

func TestExistingInSyncShowsWhatRuns(t *testing.T) {
	p := build(t, clusterAt(t, oldVer, oldSum), newWorld(), policy.Default)
	for _, n := range nodes {
		c := changeOf(t, p, n)
		expect(t, c, plan.StatusInSync, codeExistingFacts)
	}
	msg := changeOf(t, p, "k3s-1").Note.Message
	for _, want := range []string{"k3s.service (the install script's) runs k3s server", "binary " + oldVer, "cluster-init", "Kubernetes node Ready at " + oldVer, "etcd 3 of 3 members healthy"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the facts do not say %q: %s", want, msg)
		}
	}
	if m := changeOf(t, p, "k3s-2").Note.Message; !strings.Contains(m, "joins the declared join URL") {
		t.Errorf("%s", m)
	}
}

// An upgrade: the first server by name is planned (with a snapshot, what restarts, and the rollback),
// every other member waits for its turn.
func TestExistingUpgradeOneServerAtATime(t *testing.T) {
	p := build(t, clusterAt(t, newVer, newSum), newWorld(), policy.Default)
	c := changeOf(t, p, "k3s-1")
	if c.Status != plan.StatusChange || len(c.Operations) != 1 || c.Operations[0].Op != OpUpgradeExisting ||
		c.Operations[0].Decision.Verdict != policy.ApprovalRequired || c.Operations[0].Decision.Code != "MAM-POL-0216" || c.Operations[0].Deletes {
		t.Fatalf("%+v", c)
	}
	diffs := map[string]string{}
	for _, d := range c.Diffs {
		diffs[d.Field] = d.To
	}
	for field, want := range map[string]string{"version": newVer, "sha256": newSum, "replaces": oldSum, "unit": "k3s", "etcd members": "k3s-1, k3s-2, k3s-3",
		"snapshot": "k3s etcd-snapshot save --name mamela-pre-upgrade-v1-34-2-k3s1 on k3s-1", "restarts": "pods keep running", "waits": "etcd's members exactly the servers k3s-1, k3s-2, k3s-3, all healthy",
		"untouched": "the token, /etc/rancher/k3s/config.yaml, the unit's file"} {
		if !strings.Contains(diffs[field], want) {
			t.Errorf("diff %s = %q, want it to say %q", field, diffs[field], want)
		}
	}
	for _, n := range []string{"k3s-2", "k3s-3", "k3s-4"} {
		expect(t, changeOf(t, p, n), plan.StatusWaiting, codeExistingOrder)
	}
	if !strings.Contains(changeOf(t, p, "k3s-4").Note.Message, "servers first") {
		t.Errorf("%s", changeOf(t, p, "k3s-4").Note.Message)
	}
	for _, ch := range p.Changes {
		if ch.Deletes() {
			t.Errorf("%s deletes: an upgrade deletes nothing (push sync may approve it)", ch.ID())
		}
	}

	// k3s-1 done: k3s-2 is next, then k3s-3, then the agent.
	w := newWorld()
	w.upgraded("k3s-1")
	p = build(t, clusterAt(t, newVer, newSum), w, policy.Default)
	expect(t, changeOf(t, p, "k3s-1"), plan.StatusInSync, codeExistingFacts)
	if c := changeOf(t, p, "k3s-2"); c.Status != plan.StatusChange {
		t.Errorf("k3s-2: %s %+v", c.Status, c.Note)
	}
	expect(t, changeOf(t, p, "k3s-3"), plan.StatusWaiting, codeExistingOrder)
	expect(t, changeOf(t, p, "k3s-4"), plan.StatusWaiting, codeExistingOrder)

	w.upgraded("k3s-2")
	w.upgraded("k3s-3")
	p = build(t, clusterAt(t, newVer, newSum), w, policy.Default)
	c = changeOf(t, p, "k3s-4")
	if c.Status != plan.StatusChange {
		t.Fatalf("the agent, after the servers: %s %+v", c.Status, c.Note)
	}
	for _, d := range c.Diffs {
		if d.Field == "snapshot" || d.Field == "etcd members" {
			t.Errorf("an agent's upgrade has %s", d.Field)
		}
	}
}

func TestExistingGates(t *testing.T) {
	g := clusterAt(t, newVer, newSum)
	cases := []struct {
		name   string
		world  func(w *world)
		pol    policy.Policy
		node   string
		status plan.Status
		code   string
	}{
		{"etcd has an unhealthy member: no server upgrade", func(w *world) { w.setEtcd(3, 2) }, policy.Default, "k3s-1", plan.StatusWaiting, codeExistingHealth},
		{"etcd cannot be read", func(w *world) { w.obs["k3s-2"].Etcd = &EtcdState{Error: "the member list cannot be read: status 503"} }, policy.Default, "k3s-1", plan.StatusWaiting, codeExistingHealth},
		{"etcd has a member the declaration does not have", func(w *world) { w.setEtcd(4, 4) }, policy.Default, "k3s-1", plan.StatusBlocked, codeExistingMismatch},
		{"a server not Ready", func(w *world) {
			w.setNodes(func(n string) (string, bool) { return oldVer, n != "k3s-3" })
		}, policy.Default, "k3s-1", plan.StatusWaiting, codeExistingHealth},
		{"a server does not run k3s", func(w *world) { w.obs["k3s-2"].Running = false }, policy.Default, "k3s-1", plan.StatusWaiting, codeExistingHealth},
		{"a member not reported", func(w *world) { w.obs["k3s-4"] = nil }, policy.Default, "k3s-1", plan.StatusWaiting, codeExistingOrder},
		{"another member observe-only", func(*world) {}, policy.Policy{Version: "t/1", MaxObservationAgeSeconds: 600, ObserveOnly: []string{"k3s-2"}}, "k3s-1", plan.StatusBlocked, codeExistingHeld},
		{"a failed upgrade of another member", func(w *world) {
			w.obs["k3s-3"].Record = &UpgradeRecord{State: RecordFailed, Version: newVer, SHA256: newSum, Replaces: oldSum, Detail: "k3s v1.34.2+k3s1 was not well"}
		}, policy.Default, "k3s-1", plan.StatusBlocked, codeExistingFailed},
		{"a failed upgrade to another release", func(w *world) {
			w.obs["k3s-3"].Record = &UpgradeRecord{State: RecordFailed, Version: "v1.34.1+k3s1", SHA256: strings.Repeat("c", 64), Replaces: oldSum, Detail: "not Ready"}
		}, policy.Default, "k3s-1", plan.StatusBlocked, codeExistingFailed},
		{"a failed upgrade in a cluster at the declared release", func(w *world) {
			for _, n := range nodes {
				w.upgraded(n)
			}
			w.obs["k3s-3"].Record = &UpgradeRecord{State: RecordFailed, Version: newVer, SHA256: newSum, Replaces: oldSum, Detail: "another member was not healthy"}
		}, policy.Default, "k3s-1", plan.StatusBlocked, codeExistingFailed},
		{"an upgrade under way", func(w *world) {
			w.obs["k3s-2"].Record = &UpgradeRecord{State: RecordUpgrading, Version: newVer, SHA256: newSum, Replaces: oldSum}
		}, policy.Default, "k3s-1", plan.StatusWaiting, codeExistingHealth},
		{"the unit runs another role", func(w *world) { w.obs["k3s-1"].Unit.Mode = "agent" }, policy.Default, "k3s-1", plan.StatusBlocked, codeExistingMismatch},
		{"another join URL", func(w *world) { w.obs["k3s-2"].Unit.JoinSHA256 = JoinDigest("https://192.0.2.99:6443") }, policy.Default, "k3s-2", plan.StatusBlocked, codeExistingMismatch},
		{"an agent that names no server", func(w *world) { w.obs["k3s-4"].Unit.JoinSHA256 = "" }, policy.Default, "k3s-4", plan.StatusBlocked, codeExistingMismatch},
		{"no binary", func(w *world) { w.obs["k3s-1"].Binary = BinaryState{} }, policy.Default, "k3s-1", plan.StatusBlocked, codeExistingMismatch},
		{"no Kubernetes node of the machine's name", func(w *world) {
			for _, n := range nodes {
				for i := range w.obs[n].Nodes {
					w.obs[n].Nodes[i].Name += ".lan"
				}
			}
		}, policy.Default, "k3s-1", plan.StatusBlocked, codeExistingMismatch},
		{"an older mamelet", func(w *world) { w.accepts = 0 }, policy.Default, "k3s-1", plan.StatusBlocked, "MAM-PLAN-0122"},
		{"mamelet's error", func(w *world) { w.obs["k3s-1"].Error = "the unit cannot be read" }, policy.Default, "k3s-1", plan.StatusBlocked, codeExistingUnobserved},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld()
			c.world(w)
			p := build(t, g, w, c.pol)
			expect(t, changeOf(t, p, c.node), c.status, c.code)
			for _, ch := range p.Changes {
				if ch.Kind == KindExisting && ch.Status == plan.StatusChange && ch.Verdict != policy.Denied {
					t.Errorf("%s is planned while %s", ch.Name, c.name)
				}
			}
		})
	}
}

func TestExistingVersionRules(t *testing.T) {
	p := build(t, clusterAt(t, skipVer, newSum), newWorld(), policy.Default)
	c := changeOf(t, p, "k3s-1")
	expect(t, c, plan.StatusBlocked, codeExistingVersion)
	if !strings.Contains(c.Note.Message, "one minor release at a time") || !strings.Contains(c.Note.Hint, "v1.34.x") {
		t.Errorf("%+v", c.Note)
	}
	p = build(t, clusterAt(t, "v1.33.5+k3s1", newSum), newWorld(), policy.Default)
	expect(t, changeOf(t, p, "k3s-1"), plan.StatusBlocked, codeExistingVersion)
	// A patch release is one step too.
	p = build(t, clusterAt(t, "v1.33.7+k3s1", newSum), newWorld(), policy.Default)
	if c := changeOf(t, p, "k3s-1"); c.Status != plan.StatusChange {
		t.Errorf("a patch release: %s %+v", c.Status, c.Note)
	}
}

// Observe-only: the plan shows what an upgrade would do, and denies it; mamelet gets no grant.
func TestExistingObserveOnly(t *testing.T) {
	pol := policy.Policy{Version: "t/1", MaxObservationAgeSeconds: 600, ObserveOnly: nodes}
	p := build(t, clusterAt(t, newVer, newSum), newWorld(), pol)
	c := changeOf(t, p, "k3s-1")
	if c.Status != plan.StatusChange || c.Verdict != policy.Denied || c.Operations[0].Decision.Code != policy.ObserveOnlyDecision.Code {
		t.Errorf("%+v", c)
	}
	rev := &noderev.Revision{}
	setExistingPart(rev, ExistingPart{Member: &Member{Role: "server", Upgrade: &ExistingUpgrade{Version: newVer, SHA256: newSum, Replaces: oldSum, Unit: "k3s",
		Snapshot: SnapshotName(newVer), Servers: servers3, Grant: noderev.Once{Operation: "op-x", Attempt: 1, Action: ActionUpgradeExisting}}}})
	protectExisting(rev)
	if p := existingPartOf(rev); p.Member == nil || p.Member.Upgrade != nil {
		t.Errorf("a held node keeps the grant: %+v", p.Member)
	}
}

// The grant is the approved upgrade, as the plan's observation found the node, and no other.
func TestExistingGrant(t *testing.T) {
	g := clusterAt(t, newVer, newSum)
	w := newWorld()
	snap := w.snapshot(g)
	p := plan.Build(g, snap, policy.Default)
	c := changeOf(t, p, "k3s-1")
	var res graph.Resource
	for _, r := range g.Resources {
		if r.Kind == KindExisting && r.Name == "k3s-1/k3s" {
			res = r
		}
	}
	q := node.GrantRequest{Step: reconcile.Step{OperationID: "op-aaaaaaaaaaaaaaaaaaaaaaaa", Op: OpUpgradeExisting, Resource: res, Approved: c}, Declaration: g, Observed: snap}
	gr, ok, err := grantUpgradeExisting(context.Background(), q)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if gr.Wait != UpgradeWait {
		t.Errorf("the apply waits %s for the upgrade, want %s", gr.Wait, UpgradeWait)
	}
	rev := &noderev.Revision{}
	if err := gr.Put(rev, func(a string) noderev.Once {
		return noderev.Once{Operation: "op-aaaaaaaaaaaaaaaaaaaaaaaa", Attempt: 1, Action: a}
	}); err != nil {
		t.Fatal(err)
	}
	part := existingPartOf(rev)
	u := part.Member.Upgrade
	if u == nil || u.Version != newVer || u.SHA256 != newSum || u.Replaces != oldSum || u.Unit != "k3s" || strings.Join(u.Servers, ",") != "k3s-1,k3s-2,k3s-3" || u.Snapshot != "mamela-pre-upgrade-v1-34-2-k3s1" {
		t.Fatalf("%+v", u)
	}
	if err := checkExistingPart(rev.Ext[ExistingName]); err != nil {
		t.Errorf("mamelet refuses the grant: %v", err)
	}
	// The node changed since the plan: no grant.
	w.obs["k3s-1"].Binary.SHA256 = strings.Repeat("c", 64)
	q.Observed = w.snapshot(g)
	if _, _, err := grantUpgradeExisting(context.Background(), q); err == nil || !strings.Contains(err.Error(), "replaced binary") {
		t.Errorf("err = %v", err)
	}
}

func TestExistingPartChecks(t *testing.T) {
	good := ExistingUpgrade{Version: newVer, SHA256: newSum, Replaces: oldSum, Unit: "k3s", Snapshot: SnapshotName(newVer), Servers: servers3,
		Grant: noderev.Once{Operation: "op-aaaaaaaaaaaaaaaaaaaaaaaa", Attempt: 1, Action: ActionUpgradeExisting}}
	part := func(role string, f func(u *ExistingUpgrade)) []byte {
		u := good
		f(&u)
		return encodeExisting(ExistingPart{Member: &Member{Role: role, Upgrade: &u}})
	}
	if err := checkExistingPart(part("server", func(*ExistingUpgrade) {})); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"no member":        []byte(`{}`),
		"unknown member":   []byte(`{"member":{"role":"server","token":"x"}}`),
		"role":             part("etcd", func(*ExistingUpgrade) {}),
		"version":          part("server", func(u *ExistingUpgrade) { u.Version = "latest" }),
		"itself":           part("server", func(u *ExistingUpgrade) { u.Replaces = u.SHA256 }),
		"unit":             part("server", func(u *ExistingUpgrade) { u.Unit = "ssh" }),
		"snapshot":         part("server", func(u *ExistingUpgrade) { u.Snapshot = "x; rm -rf /" }),
		"no servers":       part("server", func(u *ExistingUpgrade) { u.Servers = nil }),
		"servers unsorted": part("server", func(u *ExistingUpgrade) { u.Servers = []string{"k3s-2", "k3s-1"} }),
		"a server twice":   part("server", func(u *ExistingUpgrade) { u.Servers = []string{"k3s-1", "k3s-1"} }),
		"a server's name":  part("server", func(u *ExistingUpgrade) { u.Servers = []string{"k3s-1", "--all"} }),
		"agent snapshot":   part("agent", func(*ExistingUpgrade) {}),
		"another action":   part("server", func(u *ExistingUpgrade) { u.Grant.Action = "install" }),
		"another sha256":   part("server", func(u *ExistingUpgrade) { u.SHA256 = "nope" }),
	} {
		if err := checkExistingPart(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestExistingGraph(t *testing.T) {
	g := clusterAt(t, oldVer, oldSum)
	if len(g.Warnings()) != 0 {
		t.Errorf("warnings %v", g.Warnings())
	}
	want := `{"kind":"NodeK3sExisting","name":"k3s-2/k3s","spec":{"cluster":"home","join":"https://k3s.example.internal:6443","node":"k3s-2","role":"server","sha256":"` + oldSum + `","version":"v1.33.6+k3s1"}}`
	if !strings.Contains(string(g.Canonical()), want) {
		t.Errorf("%s", g.Canonical())
	}
	bad := func(name, res string, extra ...string) {
		t.Helper()
		_, err := decode(append([]string{res}, extra...)...)
		var ge *graph.Error
		if !errors.As(err, &ge) {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
	spec := func(over string) string {
		return `{"kind":"NodeK3sExisting","name":"k3s-1/k3s","spec":{"cluster":"home","join":"` + join + `","node":"k3s-1","role":"server","sha256":"` + oldSum + `","version":"` + oldVer + `"` + over + `}}`
	}
	bad("unknown member (no flags, no token)", spec(`,"token":"x"`))
	bad("join with a path", strings.Replace(spec(""), join, join+"/x", 1))
	bad("join over http", strings.Replace(spec(""), "https://", "http://", 1))
	bad("cluster name", strings.Replace(spec(""), `"home"`, `"Home Lab"`, 1))
	bad("role", strings.Replace(spec(""), `"server"`, `"etcd"`, 1))
	bad("version", strings.Replace(spec(""), oldVer, "latest", 1))
	bad("name", strings.Replace(spec(""), `"k3s-1/k3s"`, `"k3s-1/k3s-existing"`, 1))
	bad("members disagree", memberRes("k3s-1", oldVer, oldSum), memberRes("k3s-2", newVer, newSum))
	bad("no server", memberRes("k3s-4", oldVer, oldSum))
	bad("a k3s of Mamela's on the node too", memberRes("k3s-1", oldVer, oldSum),
		`{"kind":"NodeK3s","name":"k3s-1/k3s","spec":{"node":"k3s-1","role":"server","sha256":"`+oldSum+`","version":"`+oldVer+`"}}`)
	two, err := decode(memberRes("k3s-1", oldVer, oldSum), memberRes("k3s-2", oldVer, oldSum))
	if err != nil {
		t.Fatal(err)
	}
	if ws := two.Warnings(); len(ws) != 2 || ws[0].Code != CodeFewServers || !strings.Contains(ws[0].Message, "quorum") {
		t.Errorf("%v", ws)
	}
}

// The declared release is checked against every member, not only the one to upgrade: never older
// than any, at most one minor above the oldest, and while the members run different releases only
// the highest of them.
func TestExistingVersionRulesAcrossTheCluster(t *testing.T) {
	// The agent is a minor behind the servers: the servers' next minor would skip it.
	w := newWorld()
	w.obs["k3s-4"].Binary.Version = "v1.32.9+k3s1"
	for _, n := range nodes {
		for i := range w.obs[n].Nodes {
			if w.obs[n].Nodes[i].Name == "k3s-4" {
				w.obs[n].Nodes[i].Version = "v1.32.9+k3s1"
			}
		}
	}
	p := build(t, clusterAt(t, newVer, newSum), w, policy.Default)
	c := changeOf(t, p, "k3s-1")
	expect(t, c, plan.StatusBlocked, codeExistingVersion)
	if !strings.Contains(c.Note.Message, "oldest member is at v1.32 (k3s-4 runs v1.32.9+k3s1)") {
		t.Errorf("%s", c.Note.Message)
	}
	// k3s-1 runs newVer: another release than newVer is not declared until every member runs it.
	w = newWorld()
	w.upgraded("k3s-1")
	p = build(t, clusterAt(t, "v1.34.3+k3s1", newSum), w, policy.Default)
	c = changeOf(t, p, "k3s-2")
	expect(t, c, plan.StatusBlocked, codeExistingVersion)
	if !strings.Contains(c.Note.Message, "run different releases") {
		t.Errorf("%s", c.Note.Message)
	}
	// Nor an older one than a member runs, though newer than this member's.
	p = build(t, clusterAt(t, "v1.33.7+k3s1", newSum), w, policy.Default)
	c = changeOf(t, p, "k3s-2")
	expect(t, c, plan.StatusBlocked, codeExistingVersion)
	if !strings.Contains(c.Note.Message, "does not downgrade") {
		t.Errorf("%s", c.Note.Message)
	}
	// The release under way goes on.
	p = build(t, clusterAt(t, newVer, newSum), w, policy.Default)
	if c := changeOf(t, p, "k3s-2"); c.Status != plan.StatusChange {
		t.Errorf("k3s-2: %s %+v", c.Status, c.Note)
	}
}

// A member's machine and k3s never restart in the same plan: an upgrade waits while the plan restarts
// any member's machine, and a machine waits while an upgrade of k3s in the cluster is under way or
// has failed.
func TestExistingUpgradeAndMachineRestartsExcludeEachOther(t *testing.T) {
	machine := func(p *plan.Plan, n string) plan.Change {
		t.Helper()
		for _, c := range p.Changes {
			if c.Kind == "TestVM" && c.Name == n {
				return c
			}
		}
		t.Fatalf("no machine %s", n)
		return plan.Change{}
	}
	w := newWorld()
	w.restarts = map[string]bool{"k3s-3": true}
	p := build(t, clusterAt(t, newVer, newSum), w, policy.Default)
	c := changeOf(t, p, "k3s-1")
	expect(t, c, plan.StatusWaiting, codeExistingOrder)
	if !strings.Contains(c.Note.Message, "machine k3s-3") {
		t.Errorf("%s", c.Note.Message)
	}
	if m := machine(p, "k3s-3"); m.Status != plan.StatusChange {
		t.Errorf("the machine's restart: %s %+v", m.Status, m.Note)
	}
	for _, rec := range []string{RecordUpgrading, RecordFailed} {
		w = newWorld()
		w.restarts = map[string]bool{"k3s-3": true}
		w.upgraded("k3s-1")
		w.obs["k3s-2"].Record = &UpgradeRecord{State: rec, Version: newVer, SHA256: newSum, Replaces: oldSum}
		p = build(t, clusterAt(t, newVer, newSum), w, policy.Default)
		m := machine(p, "k3s-3")
		if m.Status != plan.StatusWaiting || m.Note == nil || m.Note.Code != codeExistingHealth || !strings.Contains(m.Note.Message, "upgrade of k3s-2") {
			t.Errorf("%s: the machine's restart: %s %+v", rec, m.Status, m.Note)
		}
		for _, ch := range p.Changes {
			if ch.Status == plan.StatusChange && len(ch.Operations) > 0 {
				t.Errorf("%s: %s is planned", rec, ch.ID())
			}
		}
	}
}

// etcd's members are compared by name with the declared servers, not only counted.
func TestExistingEtcdMembersByName(t *testing.T) {
	w := newWorld()
	for _, n := range []string{"k3s-1", "k3s-2", "k3s-3"} {
		w.obs[n].Etcd.Members[2].Name = "old-server-0a1b2c3d"
	}
	p := build(t, clusterAt(t, newVer, newSum), w, policy.Default)
	c := changeOf(t, p, "k3s-1")
	expect(t, c, plan.StatusBlocked, codeExistingMismatch)
	if !strings.Contains(c.Note.Message, "no member is the server k3s-3's") || !strings.Contains(c.Note.Message, "old-server-0a1b2c3d is no declared server's") {
		t.Errorf("%s", c.Note.Message)
	}
	for name, want := range map[[2]string]bool{
		{"k3s-1-0a1b2c3d", "k3s-1"}: true, {"k3s-1-0a1b2c3d", "k3s-1.lan"}: true, {"k3s-10-0a1b2c3d", "k3s-1"}: false,
		{"k3s-1", "k3s-1"}: false, {"k3s-1-0a1b2c3d-x", "k3s-1"}: false, {"k3s-1-0A1B2C3D", "k3s-1"}: false,
	} {
		if MemberOf(name[0], name[1]) != want {
			t.Errorf("MemberOf(%q, %q) != %v", name[0], name[1], want)
		}
	}
}

// The plan never shows the URL a member joins at (it may be an address): only whether it is the
// declared one.
func TestExistingJoinURLIsNotShown(t *testing.T) {
	w := newWorld()
	w.obs["k3s-2"].Unit.JoinSHA256 = JoinDigest("https://192.0.2.99:6443")
	p := build(t, clusterAt(t, oldVer, oldSum), w, policy.Default)
	c := changeOf(t, p, "k3s-2")
	expect(t, c, plan.StatusBlocked, codeExistingMismatch)
	if !strings.Contains(c.Note.Message, "joins another URL than the declared join URL") || strings.Contains(string(p.Canonical()), "192.0.2.99") {
		t.Errorf("%s", c.Note.Message)
	}
}

// A held node's part says so, has no upgrade, and the next publish of a node no longer held takes the
// mark away (Protect, which comes after it, puts it back while the node is held).
func TestExistingHeldPart(t *testing.T) {
	rev := &noderev.Revision{}
	setExistingPart(rev, ExistingPart{Member: &Member{Role: "server"}})
	protectExisting(rev)
	if p := existingPartOf(rev); p.Member == nil || !p.Member.Held || checkExistingPart(rev.Ext[ExistingName]) != nil {
		t.Fatalf("%+v", p.Member)
	}
	held := encodeExisting(ExistingPart{Member: &Member{Role: "server", Held: true, Upgrade: &ExistingUpgrade{Version: newVer, SHA256: newSum, Replaces: oldSum, Unit: "k3s",
		Snapshot: SnapshotName(newVer), Servers: servers3, Grant: noderev.Once{Operation: "op-aaaaaaaaaaaaaaaaaaaaaaaa", Attempt: 1, Action: ActionUpgradeExisting}}}})
	if checkExistingPart(held) == nil {
		t.Error("a held node with an upgrade is accepted")
	}
	add, err := publishExisting(context.Background(), nil, clusterAt(t, oldVer, oldSum), "k3s-1")
	if err != nil {
		t.Fatal(err)
	}
	add(rev)
	if p := existingPartOf(rev); p.Member == nil || p.Member.Held {
		t.Errorf("%+v", p.Member)
	}
}

// Right after an upgrade replaced a server's binary and restarted k3s, its node may still report the
// old release (seen on a real cluster: the next plan, 4 seconds later, planned the same upgrade again
// and mamelet refused it). With the declared binary in place, nothing is planned: it waits, and the
// next member is not upgraded until this one runs the release.
func TestExistingMidRestartWaits(t *testing.T) {
	w := newWorld()
	w.upgraded("k3s-1")
	w.obs["k3s-2"].Binary = BinaryState{SHA256: newSum, Version: newVer} // replaced; its node still says the old release
	p := build(t, clusterAt(t, newVer, newSum), w, policy.Default)
	c := changeOf(t, p, "k3s-2")
	if c.Status != plan.StatusWaiting || len(c.Operations) != 0 || !strings.Contains(c.Note.Message, "the declared release already") {
		t.Fatalf("k3s-2 coming back: %s %+v %+v", c.Status, c.Operations, c.Note)
	}
	for _, n := range []string{"k3s-3", "k3s-4"} {
		if c := changeOf(t, p, n); c.Status == plan.StatusChange {
			t.Errorf("%s is upgraded while k3s-2 comes back", n)
		}
	}
}
