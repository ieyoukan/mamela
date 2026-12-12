package k3sexisting

import (
	"slices"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
)

// The order the capabilities say is the order the planner keeps: an upgrade of the whole cluster,
// planned again after each member's, plans the members in upgradeOrder; machines that all restart
// restart in restartOrder. If the planner's order changes, this fails until the helpers change too.
func TestOrderOfTheCapabilitiesIsThePlanners(t *testing.T) {
	g := clusterAt(t, newVer, newSum)
	servers, agents := upgradeOrder(g.Resources, "home")
	want := append(slices.Clone(servers), agents...)
	w := newWorld()
	var got []string
	for range nodes {
		p := build(t, g, w, policy.Default)
		var planned []string
		for _, c := range p.Changes {
			if c.Kind == KindExisting && c.Status == plan.StatusChange {
				planned = append(planned, strings.TrimSuffix(c.Name, "/k3s"))
			}
		}
		if len(planned) != 1 {
			t.Fatalf("after %v: %v planned, want one member", got, planned)
		}
		got = append(got, planned[0])
		w.upgraded(planned[0])
	}
	if !slices.Equal(got, want) {
		t.Errorf("the planner upgrades %v, the capabilities say %v", got, want)
	}

	g = clusterAt(t, oldVer, oldSum)
	ra, rs := restartOrder(g.Resources, "home")
	want = append(slices.Clone(ra), rs...)
	w = newWorld()
	w.restarts = map[string]bool{}
	for _, n := range nodes {
		w.restarts[n] = true
	}
	got = nil
	for range nodes {
		p := build(t, g, w, policy.Default)
		var planned []string
		for _, c := range p.Changes {
			if c.Kind == "TestVM" && c.Status == plan.StatusChange && w.restarts[c.Name] {
				planned = append(planned, c.Name)
			}
		}
		if len(planned) != 1 {
			t.Fatalf("after %v: the machines %v restart, want one", got, planned)
		}
		got = append(got, planned[0])
		delete(w.restarts, planned[0])
	}
	if !slices.Equal(got, want) {
		t.Errorf("the planner restarts %v, the capabilities say %v", got, want)
	}
}

func TestExistingConstraints(t *testing.T) {
	g, err := decode(append(func() []string {
		var ms []string
		for _, n := range nodes {
			ms = append(ms, memberRes(n, newVer, newSum))
		}
		return ms
	}(), `{"kind":"NodeK3sExistingLinks","name":"k3s-1/k3s-links","spec":{"cluster":"home","links":["kubectl"],"node":"k3s-1"}}`)...)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, c := range existingConstraints(g) {
		lines = append(lines, c.Op+" ("+c.Scope+"): "+c.Rule)
	}
	want := []string{
		"k3s.upgrade-existing (cluster home): one member at a time: k3s-1, k3s-2, k3s-3, then k3s-4; each after the one before runs the declared release, " +
			"with every member Ready and, for a server, etcd healthy with exactly k3s-1, k3s-2, k3s-3 as members; never in a plan that restarts a member's machine",
		"k3s.links-existing (cluster home): on a member only once it runs its declared release: never in the plan of its upgrade",
		"machine restarts (cluster home): one machine at a time: k3s-4, then k3s-1, k3s-2, k3s-3; only with every member Ready and, for a server, " +
			"etcd healthy with exactly k3s-1, k3s-2, k3s-3 as members, and never while an upgrade of k3s in the cluster is under way or has failed",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("constraints:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	// The release is not in the order: an upgrade changes the action's line (its version and sha256),
	// not the order's.
	if other := existingConstraints(clusterAt(t, oldVer, oldSum)); other[0] != existingConstraints(g)[0] {
		t.Errorf("the order changed with the release: %v", other[0])
	}
	if c := existingConstraints(g); len(c) != 3 || c[0].Op != string(OpUpgradeExisting) {
		t.Errorf("%v", c)
	}
}
