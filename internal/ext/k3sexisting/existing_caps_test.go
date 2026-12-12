package k3sexisting

import (
	"slices"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
)

// The order the capabilities say is the order the planner keeps: an upgrade of the whole cluster,
// planned again after each member's, plans the members in upgradeOrder; machines that all restart
// restart in the agents', then the servers' order. Both with a declared order that is not the
// names' (K3s 0.3.0), and without one (K3s 0.2). If the planner's order changes, this fails until
// the capabilities change too.
func TestOrderOfTheCapabilitiesIsThePlanners(t *testing.T) {
	for _, c := range []struct {
		name  string
		at    func(version, sum string) *graph.Graph
		order string // the upgrade's
	}{
		{"declared", func(v, s string) *graph.Graph { return clusterInOrder(t, v, s, declaredOrder) }, "k3s-2 k3s-3 k3s-1 k3s-4"},
		{"by name", func(v, s string) *graph.Graph { return clusterAt(t, v, s) }, "k3s-1 k3s-2 k3s-3 k3s-4"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := c.at(newVer, newSum)
			servers, agents, declared := upgradeOrder(g.Resources, "home")
			if want := append(slices.Clone(servers), agents...); strings.Join(want, " ") != c.order || declared != (c.name == "declared") {
				t.Fatalf("upgradeOrder: %v %v %t", servers, agents, declared)
			}
			w := newWorld()
			var got []string
			for range nodes {
				p := build(t, g, w, policy.Default)
				var planned []string
				for _, ch := range p.Changes {
					if ch.Kind == KindExisting && ch.Status == plan.StatusChange {
						planned = append(planned, strings.TrimSuffix(ch.Name, "/k3s"))
					}
				}
				if len(planned) != 1 {
					t.Fatalf("after %v: %v planned, want one member", got, planned)
				}
				got = append(got, planned[0])
				w.upgraded(planned[0])
			}
			if want := append(slices.Clone(servers), agents...); !slices.Equal(got, want) {
				t.Errorf("the planner upgrades %v, the capabilities say %v", got, want)
			}

			g = c.at(oldVer, oldSum)
			want := append(slices.Clone(agents), servers...)
			w = newWorld()
			w.restarts = map[string]bool{}
			for _, n := range nodes {
				w.restarts[n] = true
			}
			got = nil
			for range nodes {
				p := build(t, g, w, policy.Default)
				var planned []string
				for _, ch := range p.Changes {
					if ch.Kind == "TestVM" && ch.Status == plan.StatusChange && w.restarts[ch.Name] {
						planned = append(planned, ch.Name)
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

			// The capabilities say the order as the plan's notes do.
			members, declared := UpgradeOrder(g.Resources, "home")
			if rule := existingConstraints(g)[0].Rule; !strings.HasPrefix(rule, "one member at a time: "+orderText(members, declared)+";") {
				t.Errorf("%s\ndoes not say %s", rule, orderText(members, declared))
			}
		})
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
		"k3s.upgrade-existing (cluster home): one member at a time: the servers k3s-1, k3s-2, k3s-3, then the agent k3s-4, in the order of their names; each after the one before runs the declared release, " +
			"with every member Ready and, for a server, etcd healthy with exactly k3s-1, k3s-2, k3s-3 as members; never in a plan that restarts a member's machine",
		"k3s.links-existing (cluster home): on a member only once it runs its declared release: never in the plan of its upgrade",
		"machine restarts (cluster home): one machine at a time: the agent k3s-4, then the servers k3s-1, k3s-2, k3s-3, each in the order of their names; only with every member Ready and, for a server, " +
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
	// A declared order (K3s 0.3.0) is said as declared: changing it in the declaration changes these
	// lines, so `mamela check --diff` and mamela.caps show it.
	lines = nil
	for _, c := range existingConstraints(clusterInOrder(t, newVer, newSum, declaredOrder)) {
		lines = append(lines, c.Op+" ("+c.Scope+"): "+c.Rule)
	}
	want = []string{
		"k3s.upgrade-existing (cluster home): one member at a time: the servers k3s-2, k3s-3, k3s-1, then the agent k3s-4, in the declared order; each after the one before runs the declared release, " +
			"with every member Ready and, for a server, etcd healthy with exactly k3s-1, k3s-2, k3s-3 as members; never in a plan that restarts a member's machine",
		"machine restarts (cluster home): one machine at a time: the agent k3s-4, then the servers k3s-2, k3s-3, k3s-1, each in the declared order; only with every member Ready and, for a server, " +
			"etcd healthy with exactly k3s-1, k3s-2, k3s-3 as members, and never while an upgrade of k3s in the cluster is under way or has failed",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("declared:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}
