package k3sexisting

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ieyoukan/mamela/internal/caps"
	"github.com/ieyoukan/mamela/internal/graph"
)

// The orders the planning of an existing cluster keeps, as the capabilities of a declaration say
// them (ADR 0021): `mamela check`, `mamela check --diff` and mamela.caps show them, so that a
// change of the order is read in review like a change of what the declaration can do.
func init() {
	caps.Register(caps.Extension{Name: ExistingName, Constraints: existingConstraints})
}

// upgradeOrder is the order in which the members of cluster are upgraded, one at a time: the
// servers, then the agents (each group in the order turn keeps; existing_plan.go). A test holds the
// two together: change both, or neither.
func upgradeOrder(rs []graph.Resource, cluster string) (servers, agents []string) {
	for _, r := range sameCluster(rs, cluster) {
		if s := ExistingOf(r); s.Role == RoleServer {
			servers = append(servers, s.Node)
		} else {
			agents = append(agents, s.Node)
		}
	}
	return servers, agents
}

// restartOrder is the order in which the machines of cluster's members are restarted, one at a time:
// the agents, then the servers (each group in the order existingRestartGate keeps).
func restartOrder(rs []graph.Resource, cluster string) (agents, servers []string) {
	servers, agents = upgradeOrder(rs, cluster)
	return agents, servers
}

// existingConstraints are the orders of each existing cluster g declares.
func existingConstraints(g *graph.Graph) []caps.Constraint {
	rs := g.Sorted()
	var clusters []string
	links := map[string]bool{}
	for _, r := range rs {
		if s := ExistingOf(r); s != nil {
			clusters = append(clusters, s.Cluster)
		}
		if l := LinksOf(r); l != nil {
			links[l.Cluster] = true
		}
	}
	slices.Sort(clusters)
	var out []caps.Constraint
	for _, name := range slices.Compact(clusters) {
		scope := "cluster " + name
		servers, agents := upgradeOrder(rs, name)
		health := "every member Ready"
		if len(servers) > 0 {
			health += fmt.Sprintf(" and, for a server, etcd healthy with exactly %s as members", strings.Join(servers, ", "))
		}
		out = append(out, caps.Constraint{Op: string(OpUpgradeExisting), Scope: scope,
			Rule: fmt.Sprintf("one member at a time: %s; each after the one before runs the declared release, with %s; never in a plan that restarts a member's machine",
				inOrder(servers, agents), health)})
		if links[name] {
			out = append(out, caps.Constraint{Op: string(OpLinksExisting), Scope: scope,
				Rule: "on a member only once it runs its declared release: never in the plan of its upgrade"})
		}
		ra, rserv := restartOrder(rs, name)
		out = append(out, caps.Constraint{Op: "machine restarts", Scope: scope,
			Rule: fmt.Sprintf("one machine at a time: %s; only with %s, and never while an upgrade of k3s in the cluster is under way or has failed",
				inOrder(ra, rserv), health)})
	}
	return out
}

// inOrder says two groups one after the other: "a, b, then c, d".
func inOrder(first, then []string) string {
	switch {
	case len(first) == 0:
		return strings.Join(then, ", ")
	case len(then) == 0:
		return strings.Join(first, ", ")
	}
	return strings.Join(first, ", ") + ", then " + strings.Join(then, ", ")
}
