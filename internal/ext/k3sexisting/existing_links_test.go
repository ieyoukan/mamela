package k3sexisting

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/health"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/reconcile"
)

// The versioned copy of k3s another installer put in /usr/local/bin, which the links point at.
const leftover = "k3s-v1.33.6+k3s1"

func linksRes(n string, links ...string) string {
	if len(links) == 0 {
		links = CLILinks
	}
	return fmt.Sprintf(`{"kind":"NodeK3sExistingLinks","name":"%s/k3s-links","spec":{"cluster":"home","links":["%s"],"node":"%s"}}`, n, strings.Join(links, `","`), n)
}

// clusterWithLinks declares the cluster at a release, and the CLI links of every member.
func clusterWithLinks(t *testing.T, version, sum string) *graph.Graph {
	t.Helper()
	var rs []string
	for _, n := range nodes {
		rs = append(rs, memberRes(n, version, sum), linksRes(n))
	}
	g, err := decode(rs...)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// linkedWorld is newWorld with mamelets that read the CLI links (LinksWire), each reporting them as
// the real cluster has them: symbolic links to the versioned copy, which is there too.
func linkedWorld() *world {
	w := newWorld()
	w.accepts = LinksWire
	for _, n := range nodes {
		w.setLinks(n, func(name string) LinkState {
			return LinkState{Name: name, Type: LinkSymlink, Target: binDir + "/" + leftover}
		})
		w.obs[n].Leftovers = []string{leftover}
	}
	return w
}

func (w *world) setLinks(n string, f func(name string) LinkState) {
	w.obs[n].Links = nil
	for _, name := range CLILinks {
		w.obs[n].Links = append(w.obs[n].Links, f(name))
	}
}

func linksChangeOf(t *testing.T, p *plan.Plan, n string) plan.Change {
	t.Helper()
	for _, c := range p.Changes {
		if c.Kind == KindExistingLinks && c.Name == n+"/k3s-links" {
			return c
		}
	}
	t.Fatalf("no change of the links of %s in %s", n, p.Canonical())
	return plan.Change{}
}

func diffsOf(c plan.Change) map[string]plan.Diff {
	out := map[string]plan.Diff{}
	for _, d := range c.Diffs {
		out[d.Field] = d
	}
	return out
}

// The real situation: the links point at a versioned copy of k3s. Once the member runs its declared
// release, the plan points them at k3s (approval required, nothing deleted, nothing restarted), and
// keeps the copy.
func TestLinksRepointedAtK3s(t *testing.T) {
	p := build(t, clusterWithLinks(t, oldVer, oldSum), linkedWorld(), policy.Default)
	c := linksChangeOf(t, p, "k3s-1")
	if c.Status != plan.StatusChange || len(c.Operations) != 1 || c.Operations[0].Op != OpLinksExisting ||
		c.Operations[0].Decision.Verdict != policy.ApprovalRequired || c.Operations[0].Decision.Code != "MAM-POL-0217" || c.Operations[0].Deletes || c.Deletes() {
		t.Fatalf("%+v", c)
	}
	d := diffsOf(c)
	for _, name := range CLILinks {
		if got := d[binDir+"/"+name]; got.From != "symbolic link to "+binDir+"/"+leftover || got.To != linkTo {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if !strings.Contains(d["keeps"].To, binDir+"/"+leftover+": Mamela never removes it") || !strings.HasPrefix(d["restarts"].To, "nothing") ||
		!strings.Contains(d["how"].To, "renamed over it") {
		t.Errorf("%+v", d)
	}
	if c.Note == nil || c.Note.Code != codeExistingFacts || !strings.Contains(c.Note.Message, "/usr/local/bin/kubectl -> "+binDir+"/"+leftover+" (not k3s)") {
		t.Errorf("%+v", c.Note)
	}
	// Every member's links, in this one plan: they restart nothing, so they need no turn.
	for _, n := range nodes {
		if c := linksChangeOf(t, p, n); c.Status != plan.StatusChange {
			t.Errorf("%s: %s %+v", n, c.Status, c.Note)
		}
		expect(t, changeOf(t, p, n), plan.StatusInSync, codeExistingFacts)
	}
}

// Absent links are made, as the install script makes them; links to k3s (either form) are in sync,
// and the facts name the copy no link points at any more.
func TestLinksAbsentAndInSync(t *testing.T) {
	w := linkedWorld()
	w.setLinks("k3s-1", func(name string) LinkState { return LinkState{Name: name, Type: LinkAbsent} })
	w.setLinks("k3s-2", func(name string) LinkState {
		if name == "ctr" {
			return LinkState{Name: name, Type: LinkSymlink, Target: k3sBinary}
		}
		return LinkState{Name: name, Type: LinkSymlink, Target: LinkTarget}
	})
	p := build(t, clusterWithLinks(t, oldVer, oldSum), w, policy.Default)
	c := linksChangeOf(t, p, "k3s-1")
	if c.Status != plan.StatusChange || diffsOf(c)[binDir+"/kubectl"].From != "nothing" {
		t.Fatalf("%+v", c)
	}
	in := linksChangeOf(t, p, "k3s-2")
	expect(t, in, plan.StatusInSync, codeExistingFacts)
	if !strings.Contains(in.Note.Message, "/usr/local/bin/kubectl -> k3s") || !strings.Contains(in.Note.Message, "no declared link points at it: "+binDir+"/"+leftover+" (Mamela never removes it)") {
		t.Errorf("%s", in.Note.Message)
	}
}

// A path that holds a regular file, a directory, a link mamelet does not report, or a missing link
// whose command is elsewhere on PATH: nothing is planned for the member's links, and the plan says
// what a person moves.
func TestLinksRefused(t *testing.T) {
	cases := map[string]LinkState{
		"a regular file":    {Name: "kubectl", Type: LinkFile, SHA256: oldSum},
		"a directory":       {Name: "kubectl", Type: LinkDirectory},
		"an odd target":     {Name: "kubectl", Type: LinkSymlink, Error: "it is a symbolic link whose target is not a plain path (mamelet does not report it)"},
		"shadows a command": {Name: "kubectl", Type: LinkAbsent, Elsewhere: "/usr/bin/kubectl"},
	}
	for name, l := range cases {
		t.Run(name, func(t *testing.T) {
			w := linkedWorld()
			w.setLinks("k3s-3", func(n string) LinkState {
				if n == "kubectl" {
					return l
				}
				return LinkState{Name: n, Type: LinkAbsent}
			})
			p := build(t, clusterWithLinks(t, oldVer, oldSum), w, policy.Default)
			c := linksChangeOf(t, p, "k3s-3")
			expect(t, c, plan.StatusBlocked, codeLinksRefused)
			if !strings.Contains(c.Note.Message, "/usr/local/bin/kubectl") || !strings.Contains(c.Note.Hint, "never replaces or removes a regular file") {
				t.Errorf("%+v", c.Note)
			}
		})
	}
}

// An upgrade of the member, planned or under way, comes first: its links wait, and the two never
// come in one plan.
func TestLinksWaitForTheUpgrade(t *testing.T) {
	p := build(t, clusterWithLinks(t, newVer, newSum), linkedWorld(), policy.Default)
	if c := changeOf(t, p, "k3s-1"); c.Status != plan.StatusChange || c.Operations[0].Op != OpUpgradeExisting {
		t.Fatalf("the upgrade: %+v", c)
	}
	for _, n := range nodes {
		c := linksChangeOf(t, p, n)
		expect(t, c, plan.StatusWaiting, codeLinksWait)
		if !strings.Contains(c.Note.Message, "run the declared release "+newVer) {
			t.Errorf("%s", c.Note.Message)
		}
	}
	// k3s-1 upgraded, k3s-2 under way: k3s-1's links go on, k3s-2's wait.
	w := linkedWorld()
	w.upgraded("k3s-1")
	w.obs["k3s-2"].Record = &UpgradeRecord{State: RecordUpgrading, Version: newVer, SHA256: newSum, Replaces: oldSum}
	p = build(t, clusterWithLinks(t, newVer, newSum), w, policy.Default)
	if c := linksChangeOf(t, p, "k3s-1"); c.Status != plan.StatusChange {
		t.Errorf("k3s-1: %s %+v", c.Status, c.Note)
	}
	c := linksChangeOf(t, p, "k3s-2")
	expect(t, c, plan.StatusWaiting, codeLinksWait)
	if !strings.Contains(c.Note.Message, "upgrade of k3s there to "+newVer+" to end") {
		t.Errorf("%s", c.Note.Message)
	}
}

// Observe-only: the plan shows the change and denies it, and a held node's part has no grant of it.
func TestLinksObserveOnly(t *testing.T) {
	pol := policy.Policy{Version: "t/1", MaxObservationAgeSeconds: 600, ObserveOnly: nodes}
	p := build(t, clusterWithLinks(t, oldVer, oldSum), linkedWorld(), pol)
	c := linksChangeOf(t, p, "k3s-1")
	if c.Status != plan.StatusChange || c.Verdict != policy.Denied || c.Operations[0].Decision.Code != policy.ObserveOnlyDecision.Code {
		t.Errorf("%+v", c)
	}
	rev := &noderev.Revision{}
	setExistingPart(rev, ExistingPart{Member: &Member{Role: "server", Links: CLILinks, Relink: &LinksChange{
		Links: []LinkFrom{{Name: "kubectl"}}, Grant: noderev.Once{Operation: "op-x", Attempt: 1, Action: ActionLinksExisting}}}})
	protectExisting(rev)
	if p := existingPartOf(rev); p.Member == nil || p.Member.Relink != nil || !p.Member.Held || len(p.Member.Links) != 3 {
		t.Errorf("a held node keeps the grant, or stops observing its links: %+v", p.Member)
	}
}

// Before mamelet has reported the links (it observes them from the revision after the plan that
// declares them), and on a mamelet older than LinksRelease: the links wait or are blocked, and the
// members' plans do not change.
func TestLinksNeedAMameletThatReadsThem(t *testing.T) {
	w := linkedWorld()
	for _, n := range nodes {
		w.obs[n].Links = nil
	}
	p := build(t, clusterWithLinks(t, oldVer, oldSum), w, policy.Default)
	expect(t, linksChangeOf(t, p, "k3s-1"), plan.StatusWaiting, codeExistingAwait)

	w = newWorld() // mamelet 0.12.1: LinksWire not listed
	p = build(t, clusterWithLinks(t, newVer, newSum), w, policy.Default)
	c := linksChangeOf(t, p, "k3s-1")
	expect(t, c, plan.StatusBlocked, "MAM-PLAN-0122")
	if !strings.Contains(c.Note.Message, LinksRelease) {
		t.Errorf("%s", c.Note.Message)
	}
	if m := changeOf(t, p, "k3s-1"); m.Status != plan.StatusChange || m.Operations[0].Op != OpUpgradeExisting {
		t.Errorf("the member's upgrade stops for its links: %+v", m)
	}
}

// A declaration without links: the members' plans are what they were, and the part mamelet gets has
// no member a mamelet of ExistingWire does not know. Declaring links leaves the members' plans as
// they were too.
func TestNoLinksDeclaredChangesNothing(t *testing.T) {
	for _, version := range []struct{ v, sum string }{{oldVer, oldSum}, {newVer, newSum}} {
		without := build(t, clusterAt(t, version.v, version.sum), newWorld(), policy.Default)
		with := build(t, clusterWithLinks(t, version.v, version.sum), linkedWorld(), policy.Default)
		for _, n := range nodes {
			a, _ := json.Marshal(changeOf(t, without, n), json.Deterministic(true))
			b, _ := json.Marshal(changeOf(t, with, n), json.Deterministic(true))
			if string(a) != string(b) {
				t.Errorf("%s: the member's plan changes with its links declared:\n%s\n%s", n, a, b)
			}
		}
		for _, c := range without.Changes {
			if c.Kind == KindExistingLinks || strings.Contains(string(without.Canonical()), "links") {
				t.Errorf("a plan without links has %s", c.ID())
			}
		}
	}
	add, err := publishExisting(context.Background(), nil, clusterWithLinks(t, oldVer, oldSum), "k3s-1")
	if err != nil {
		t.Fatal(err)
	}
	rev := &noderev.Revision{}
	add(rev)
	if raw := string(rev.Ext[ExistingName]); raw != `{"member":{"role":"server"}}` {
		t.Errorf("a node whose mamelet is not known to read links gets %s", raw)
	}
}

func TestLinksGraph(t *testing.T) {
	g := clusterWithLinks(t, oldVer, oldSum)
	want := `{"kind":"NodeK3sExistingLinks","name":"k3s-2/k3s-links","spec":{"cluster":"home","links":["crictl","ctr","kubectl"],"node":"k3s-2"}}`
	if !strings.Contains(string(g.Canonical()), want) {
		t.Errorf("%s", g.Canonical())
	}
	// The order a declaration writes them in is not the graph's.
	if g2, err := decode(memberRes("k3s-1", oldVer, oldSum), linksRes("k3s-1", "kubectl", "crictl")); err != nil || !strings.Contains(string(g2.Canonical()), `"links":["crictl","kubectl"]`) {
		t.Errorf("%v", err)
	}
	bad := func(name string, rs ...string) {
		t.Helper()
		_, err := decode(rs...)
		var ge *graph.Error
		if !errors.As(err, &ge) {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
	m := memberRes("k3s-1", oldVer, oldSum)
	bad("another program", m, linksRes("k3s-1", "kubectl", "helm"))
	bad("twice", m, linksRes("k3s-1", "kubectl", "kubectl"))
	bad("none", m, strings.Replace(linksRes("k3s-1"), `["crictl","ctr","kubectl"]`, `[]`, 1))
	bad("a path", m, linksRes("k3s-1", "../sbin/kubectl"))
	bad("name", m, strings.Replace(linksRes("k3s-1"), `"k3s-1/k3s-links"`, `"k3s-1/links"`, 1))
	bad("no member there", m, linksRes("k3s-2"))
	bad("another cluster", m, strings.Replace(linksRes("k3s-1"), `"home"`, `"work"`, 1))
	bad("a target", m, strings.Replace(linksRes("k3s-1"), `"node"`, `"target":"/tmp/x","node"`, 1))
}

func linkGrantRequest(t *testing.T, g *graph.Graph, w *world, n string) (node.GrantRequest, plan.Change) {
	t.Helper()
	snap := w.snapshot(g)
	p := plan.Build(g, snap, policy.Default)
	c := linksChangeOf(t, p, n)
	var res graph.Resource
	for _, r := range g.Resources {
		if r.Kind == KindExistingLinks && r.Name == n+"/k3s-links" {
			res = r
		}
	}
	return node.GrantRequest{Step: reconcile.Step{OperationID: "op-aaaaaaaaaaaaaaaaaaaaaaaa", Op: OpLinksExisting, Resource: res, Approved: c}, Declaration: g, Observed: snap}, c
}

// The grant is the approved change, each link as the plan's observation found it, and no other.
func TestLinksGrant(t *testing.T) {
	g := clusterWithLinks(t, oldVer, oldSum)
	w := linkedWorld()
	w.obs["k3s-1"].Links[0] = LinkState{Name: "crictl", Type: LinkAbsent}
	w.obs["k3s-1"].Links[1] = LinkState{Name: "ctr", Type: LinkSymlink, Target: LinkTarget}
	q, _ := linkGrantRequest(t, g, w, "k3s-1")
	gr, ok, err := grantLinksExisting(context.Background(), q)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	rev := &noderev.Revision{}
	setExistingPart(rev, ExistingPart{Member: &Member{Role: "server", Links: CLILinks}})
	if err := gr.Put(rev, func(a string) noderev.Once {
		return noderev.Once{Operation: "op-aaaaaaaaaaaaaaaaaaaaaaaa", Attempt: 1, Action: a}
	}); err != nil {
		t.Fatal(err)
	}
	r := existingPartOf(rev).Member.Relink
	if r == nil || len(r.Links) != 2 || r.Links[0] != (LinkFrom{Name: "crictl"}) || r.Links[1] != (LinkFrom{Name: "kubectl", Target: binDir + "/" + leftover}) {
		t.Fatalf("%+v", r)
	}
	if err := checkExistingPart(rev.Ext[ExistingName]); err != nil {
		t.Errorf("mamelet refuses the grant: %v", err)
	}
	if gs, err := existingGrants(rev.Ext[ExistingName]); err != nil || len(gs) != 1 || gs[0].Action != ActionLinksExisting {
		t.Errorf("%+v %v", gs, err)
	}

	// The node changed since the plan, the approved change differs, or the mamelet is older: no grant.
	changed := linkedWorld()
	changed.obs["k3s-1"].Links = slices.Clone(w.obs["k3s-1"].Links)
	changed.obs["k3s-1"].Links[2] = LinkState{Name: "kubectl", Type: LinkSymlink, Target: binDir + "/k3s-v1.33.7+k3s1"}
	q2 := q
	q2.Observed = changed.snapshot(g)
	if _, _, err := grantLinksExisting(context.Background(), q2); err == nil || !strings.Contains(err.Error(), "not what its observation says") {
		t.Errorf("err = %v", err)
	}
	file := linkedWorld()
	file.obs["k3s-1"].Links = slices.Clone(w.obs["k3s-1"].Links)
	file.obs["k3s-1"].Links[2] = LinkState{Name: "kubectl", Type: LinkFile, SHA256: oldSum}
	q2.Observed = file.snapshot(g)
	if _, _, err := grantLinksExisting(context.Background(), q2); err == nil || !strings.Contains(err.Error(), "does not replace") {
		t.Errorf("err = %v", err)
	}
	old := newWorld()
	for _, n := range nodes {
		old.obs[n].Links = w.obs[n].Links
	}
	q2.Observed = old.snapshot(g)
	if _, _, err := grantLinksExisting(context.Background(), q2); err == nil || !strings.Contains(err.Error(), "MAM-NODE-0104") {
		t.Errorf("err = %v", err)
	}
}

func TestLinksPartChecks(t *testing.T) {
	once := noderev.Once{Operation: "op-aaaaaaaaaaaaaaaaaaaaaaaa", Attempt: 1, Action: ActionLinksExisting}
	part := func(f func(m *Member)) []byte {
		m := Member{Role: "server", Links: CLILinks, Relink: &LinksChange{Links: []LinkFrom{{Name: "ctr"}, {Name: "kubectl", Target: binDir + "/" + leftover}}, Grant: once}}
		f(&m)
		return encodeExisting(ExistingPart{Member: &m})
	}
	if err := checkExistingPart(part(func(*Member) {})); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"another program":  part(func(m *Member) { m.Links = []string{"helm"} }),
		"unsorted":         part(func(m *Member) { m.Links = []string{"kubectl", "ctr"} }),
		"undeclared link":  part(func(m *Member) { m.Links = []string{"crictl", "kubectl"} }),
		"a path":           part(func(m *Member) { m.Relink.Links[0].Name = "../ctr" }),
		"an odd target":    part(func(m *Member) { m.Relink.Links[1].Target = "/tmp/x y" }),
		"no link":          part(func(m *Member) { m.Relink.Links = nil }),
		"held":             part(func(m *Member) { m.Held = true }),
		"another action":   part(func(m *Member) { m.Relink.Grant.Action = ActionUpgradeExisting }),
		"an unknown field": []byte(`{"member":{"role":"server","links":["ctr"],"relink":{"links":[{"name":"ctr","force":true}],"grant":{}}}}`),
	} {
		if err := checkExistingPart(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Prune keeps the links (and their grant) a declaration in force still has, and takes away the rest.
func TestLinksPrune(t *testing.T) {
	rev := &noderev.Revision{}
	m := Member{Role: "server", Links: CLILinks, Relink: &LinksChange{Links: []LinkFrom{{Name: "ctr"}},
		Grant: noderev.Once{Operation: "op-aaaaaaaaaaaaaaaaaaaaaaaa", Attempt: 1, Action: ActionLinksExisting}}}
	setExistingPart(rev, ExistingPart{Member: &m})
	pruneExisting(clusterWithLinks(t, oldVer, oldSum), "k3s-1", rev)
	if p := existingPartOf(rev); p.Member.Relink == nil || len(p.Member.Links) != 3 {
		t.Errorf("%+v", p.Member)
	}
	pruneExisting(clusterAt(t, oldVer, oldSum), "k3s-1", rev)
	if raw := string(rev.Ext[ExistingName]); raw != `{"member":{"role":"server"}}` {
		t.Errorf("links no longer declared stay in the part: %s", raw)
	}
}

// A link that does not point at k3s degrades the member's links (never unhealthy); links to k3s are
// ok; links mamelet has not reported are unknown.
func TestLinksHealth(t *testing.T) {
	g := clusterWithLinks(t, oldVer, oldSum)
	w := linkedWorld()
	w.setLinks("k3s-2", func(n string) LinkState { return LinkState{Name: n, Type: LinkSymlink, Target: LinkTarget} })
	w.obs["k3s-3"].Links = nil
	r := plan.Health(g, w.snapshot(g), policy.Default, plan.HealthInputs{})
	e := entryOf(t, r, "NodeK3sExistingLinks k3s-1/k3s-links")
	if e.State != health.Degraded || !hasCode(e, codeHealthLinks) || !strings.Contains(e.Reasons[0].Message, "it points at "+binDir+"/"+leftover) {
		t.Errorf("%+v", e)
	}
	if e := entryOf(t, r, "NodeK3sExistingLinks k3s-2/k3s-links"); e.State != health.OK {
		t.Errorf("%+v", e)
	}
	if e := entryOf(t, r, "NodeK3sExistingLinks k3s-3/k3s-links"); e.State != health.Unknown {
		t.Errorf("%+v", e)
	}
	if e := entryOf(t, r, "NodeK3sExisting k3s-1/k3s"); e.State != health.OK {
		t.Errorf("the member's own health: %+v", e)
	}
	if r.State != health.Degraded {
		t.Errorf("%s", r.State)
	}
}
