package k3sexisting

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
)

// declaredOrder is the order K3s 0.3.0 writes for K3s.Existing(servers: [k3s-2, k3s-3, k3s-1],
// agents: [k3s-4]): not the order of the names.
var declaredOrder = map[string]int{"k3s-2": 1, "k3s-3": 2, "k3s-1": 3, "k3s-4": 4}

func orderedRes(n, version, sum string, order int) string {
	return strings.Replace(memberRes(n, version, sum), `"node":"`+n+`",`, fmt.Sprintf(`"node":"%s","order":%d,`, n, order), 1)
}

// clusterInOrder declares the whole cluster at a release, in the order of places.
func clusterInOrder(t *testing.T, version, sum string, places map[string]int) *graph.Graph {
	t.Helper()
	var ms []string
	for _, n := range nodes {
		ms = append(ms, orderedRes(n, version, sum, places[n]))
	}
	g, err := decode(ms...)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func nodesOf(rs []graph.Resource) string {
	var out []string
	for _, r := range rs {
		out = append(out, ExistingOf(r).Node)
	}
	return strings.Join(out, " ")
}

// The order is the declared one (the servers as K3s.Existing lists them, then the agents), and the
// names' when the declaration has none (K3s 0.2): UpgradeOrder decides it for every reader.
func TestUpgradeOrder(t *testing.T) {
	order, declared := UpgradeOrder(clusterInOrder(t, oldVer, oldSum, declaredOrder).Resources, "home")
	if !declared || nodesOf(order) != "k3s-2 k3s-3 k3s-1 k3s-4" {
		t.Errorf("declared: %s %t", nodesOf(order), declared)
	}
	if got := orderText(order, declared); got != "the servers k3s-2, k3s-3, k3s-1, then the agent k3s-4, in the declared order" {
		t.Errorf("%s", got)
	}
	order, declared = UpgradeOrder(clusterAt(t, oldVer, oldSum).Resources, "home")
	if declared || nodesOf(order) != "k3s-1 k3s-2 k3s-3 k3s-4" {
		t.Errorf("by name: %s %t", nodesOf(order), declared)
	}
	if order, _ := UpgradeOrder(clusterAt(t, oldVer, oldSum).Resources, "other"); len(order) != 0 {
		t.Errorf("another cluster: %s", nodesOf(order))
	}
}

// The order is part of the graph (and its digest) only when it is declared: a cluster without one
// has the canonical form it had before.
func TestExistingOrderInTheGraph(t *testing.T) {
	g := clusterInOrder(t, oldVer, oldSum, declaredOrder)
	if !strings.Contains(string(g.Canonical()), `"node":"k3s-2","order":1,"role":"server"`) {
		t.Errorf("%s", g.Canonical())
	}
	if strings.Contains(string(clusterAt(t, oldVer, oldSum).Canonical()), `"order"`) {
		t.Error("a cluster without an order has one in its canonical form")
	}
	if clusterAt(t, oldVer, oldSum).Digest() == g.Digest() {
		t.Error("the order does not change the digest")
	}
	for _, r := range g.Resources {
		if s := ExistingOf(r); s != nil && s.Node == "k3s-1" {
			if d, _ := graph.KindOf(KindExisting); !strings.Contains(d.Describe(s), "number 3 in the declared order") {
				t.Errorf("%s", d.Describe(s))
			}
		}
	}
	bad := func(name string, code graph.Code, says string, rs ...string) {
		t.Helper()
		_, err := decode(rs...)
		var ge *graph.Error
		if !errors.As(err, &ge) || !ge.Has(code) || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: want %s saying %q, got %v", name, code, says, err)
		}
	}
	one := func(order string) string {
		return strings.Replace(memberRes("k3s-1", oldVer, oldSum), `"node":"k3s-1",`, `"node":"k3s-1","order":`+order+`,`, 1)
	}
	bad("order 0", graph.CodeInvalidValue, "the first member is 1", one("0"))
	bad("a negative order", graph.CodeWrongType, "is not a positive integer", one("-1"))
	bad("a fraction", graph.CodeWrongType, "is not a positive integer", one("1.5"))
	bad("a string", graph.CodeWrongType, "is not a positive integer", one(`"1"`))
	bad("null", graph.CodeWrongType, "is not a positive integer", one("null"))
	bad("too large", graph.CodeWrongType, "is not a positive integer", one("10000"))
	bad("some members without an order", graph.CodeConflict, "k3s-2 has no place in the order of cluster home, and other members have one",
		orderedRes("k3s-1", oldVer, oldSum, 1), memberRes("k3s-2", oldVer, oldSum), orderedRes("k3s-3", oldVer, oldSum, 3))
	bad("two members in one place", graph.CodeConflict, "are both number 1 in the order of cluster home",
		orderedRes("k3s-1", oldVer, oldSum, 1), orderedRes("k3s-2", oldVer, oldSum, 1))
	bad("an agent before a server", graph.CodeInvalidValue, "the agent k3s-4 is number 1 in the order of cluster home, before a server (number 3)",
		orderedRes("k3s-4", oldVer, oldSum, 1), orderedRes("k3s-1", oldVer, oldSum, 2), orderedRes("k3s-2", oldVer, oldSum, 3))
	// Places need not follow each other (main may declare some members through extensions of its own).
	if _, err := decode(orderedRes("k3s-1", oldVer, oldSum, 2), orderedRes("k3s-2", oldVer, oldSum, 5), orderedRes("k3s-4", oldVer, oldSum, 9)); err != nil {
		t.Errorf("places with gaps: %v", err)
	}
}

// The members are upgraded one at a time in the declared order, the servers first; the plan says so,
// in the notes of the members that wait and in the diff of the one it upgrades.
func TestExistingUpgradeInTheDeclaredOrder(t *testing.T) {
	g := clusterInOrder(t, newVer, newSum, declaredOrder)
	p := build(t, g, newWorld(), policy.Default)
	c := changeOf(t, p, "k3s-2")
	if c.Status != plan.StatusChange {
		t.Fatalf("k3s-2, the first declared: %s %+v", c.Status, c.Note)
	}
	diffs := map[string]string{}
	for _, d := range c.Diffs {
		diffs[d.Field] = d.To
	}
	if diffs["order"] != "one member at a time: the servers k3s-2, k3s-3, k3s-1, then the agent k3s-4, in the declared order" {
		t.Errorf("order diff: %q", diffs["order"])
	}
	for _, n := range []string{"k3s-1", "k3s-3", "k3s-4"} {
		c := changeOf(t, p, n)
		expect(t, c, plan.StatusWaiting, codeExistingOrder)
		if !strings.Contains(c.Note.Message, "waits for") || !strings.Contains(c.Note.Message, "k3s-2 to run "+newVer) ||
			!strings.Contains(c.Note.Message, "in the declared order") || strings.Contains(c.Note.Hint, "K3s 0.3.0") {
			t.Errorf("%s: %s (%s)", n, c.Note.Message, c.Note.Hint)
		}
	}
	if m := changeOf(t, p, "k3s-4").Note.Message; !strings.Contains(m, "the servers first") {
		t.Errorf("%s", m)
	}

	// k3s-2 done: k3s-3 is next (not k3s-1, the first by name), then k3s-1, then the agent.
	w := newWorld()
	w.upgraded("k3s-2")
	p = build(t, g, w, policy.Default)
	if c := changeOf(t, p, "k3s-3"); c.Status != plan.StatusChange {
		t.Errorf("k3s-3: %s %+v", c.Status, c.Note)
	}
	c = changeOf(t, p, "k3s-1")
	expect(t, c, plan.StatusWaiting, codeExistingOrder)
	if !strings.Contains(c.Note.Message, "waits for k3s-3 to run") {
		t.Errorf("%s", c.Note.Message)
	}
	w.upgraded("k3s-3")
	p = build(t, g, w, policy.Default)
	if c := changeOf(t, p, "k3s-1"); c.Status != plan.StatusChange {
		t.Errorf("k3s-1: %s %+v", c.Status, c.Note)
	}
	expect(t, changeOf(t, p, "k3s-4"), plan.StatusWaiting, codeExistingOrder)

	// Without a declared order (K3s 0.2), by name, and the plan says how to declare one.
	p = build(t, clusterAt(t, newVer, newSum), newWorld(), policy.Default)
	c = changeOf(t, p, "k3s-2")
	expect(t, c, plan.StatusWaiting, codeExistingOrder)
	if !strings.Contains(c.Note.Message, "waits for k3s-1 to run") || !strings.Contains(c.Note.Message, "in the order of their names") ||
		!strings.Contains(c.Note.Hint, "K3s 0.3.0") {
		t.Errorf("%s (%s)", c.Note.Message, c.Note.Hint)
	}
	for _, d := range changeOf(t, p, "k3s-1").Diffs {
		if d.Field == "order" && d.To != "one member at a time: the servers k3s-1, k3s-2, k3s-3, then the agent k3s-4, in the order of their names" {
			t.Errorf("order diff by name: %q", d.To)
		}
	}
}

// The members' machines restart one at a time too: the agents first, then the servers, each in the
// declared order.
func TestExistingMachineRestartsInTheDeclaredOrder(t *testing.T) {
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
	w.restarts = map[string]bool{"k3s-1": true, "k3s-3": true}
	p := build(t, clusterInOrder(t, oldVer, oldSum, declaredOrder), w, policy.Default)
	// k3s-3 comes before k3s-1 in the declared order (k3s-2, k3s-3, k3s-1).
	if m := machine(p, "k3s-3"); m.Status != plan.StatusChange {
		t.Errorf("k3s-3: %s %+v", m.Status, m.Note)
	}
	m := machine(p, "k3s-1")
	if m.Status != plan.StatusWaiting || m.Note == nil || m.Note.Code != codeExistingOrder ||
		!strings.Contains(m.Note.Message, "waits for machine k3s-3 to be restarted before k3s-1") || !strings.Contains(m.Note.Message, "each in the declared order") {
		t.Errorf("k3s-1: %s %+v", m.Status, m.Note)
	}
	// By name without a declared order: k3s-1 first.
	p = build(t, clusterAt(t, oldVer, oldSum), w, policy.Default)
	if m := machine(p, "k3s-1"); m.Status != plan.StatusChange {
		t.Errorf("by name, k3s-1: %s %+v", m.Status, m.Note)
	}
	if m := machine(p, "k3s-3"); m.Status != plan.StatusWaiting || !strings.Contains(m.Note.Message, "in the order of their names") {
		t.Errorf("by name, k3s-3: %s %+v", m.Status, m.Note)
	}
}
