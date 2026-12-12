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
// change of the order is read in review like a change of what the declaration can do. The order is
// UpgradeOrder's, the one the plan's gates keep.
func init() {
	caps.Register(caps.Extension{Name: ExistingName, Constraints: existingConstraints})
}

// upgradeOrder are the nodes of cluster's members in the order they are upgraded, one at a time
// (UpgradeOrder: the servers, then the agents, each in the declared order, or by name without one).
func upgradeOrder(rs []graph.Resource, cluster string) (servers, agents []string, declared bool) {
	members, declared := UpgradeOrder(rs, cluster)
	for _, r := range members {
		if s := ExistingOf(r); s.Role == RoleServer {
			servers = append(servers, s.Node)
		} else {
			agents = append(agents, s.Node)
		}
	}
	return servers, agents, declared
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
		servers, agents, declared := upgradeOrder(rs, name)
		health := "every member Ready"
		if members := serverNames(rs, name); len(members) > 0 {
			health += fmt.Sprintf(" and, for a server, etcd healthy with exactly %s as members", strings.Join(members, ", "))
		}
		out = append(out, caps.Constraint{Op: string(OpUpgradeExisting), Scope: scope,
			Rule: fmt.Sprintf("one member at a time: %s, %s; each after the one before runs the declared release, with %s; never in a plan that restarts a member's machine",
				groups(role(RoleServer, servers), role(RoleAgent, agents)), orderHow(declared), health)})
		if links[name] {
			out = append(out, caps.Constraint{Op: string(OpLinksExisting), Scope: scope,
				Rule: "on a member only once it runs its declared release: never in the plan of its upgrade"})
		}
		out = append(out, caps.Constraint{Op: "machine restarts", Scope: scope,
			Rule: fmt.Sprintf("one machine at a time: %s, each %s; only with %s, and never while an upgrade of k3s in the cluster is under way or has failed",
				groups(role(RoleAgent, agents), role(RoleServer, servers)), orderHow(declared), health)})
	}
	return out
}

// role says the members of a role: "the server k3s-1", "the agents k3s-4, k3s-5" ("" for none).
func role(r Role, nodes []string) string {
	switch len(nodes) {
	case 0:
		return ""
	case 1:
		return "the " + string(r) + " " + nodes[0]
	}
	return "the " + string(r) + "s " + strings.Join(nodes, ", ")
}

// groups says two groups one after the other: "the servers a, b, then the agent c".
func groups(first, then string) string {
	switch {
	case first == "":
		return then
	case then == "":
		return first
	}
	return first + ", then " + then
}
