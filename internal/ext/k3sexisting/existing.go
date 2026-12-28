package k3sexisting

import (
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ieyoukan/mamela/internal/ext/k3s"
	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/names"
)

// An existing k3s cluster (ADR 0019): a k3s HA cluster with embedded etcd that Mamela did not
// install (the upstream install script did), whose members Mamela observes and upgrades one node
// at a time, and nothing else. Each member is one NodeK3sExisting: the cluster's name, the member's
// role, the cluster's join URL (its registration address, a VIP) and the declared release. Mamela
// never writes the token, config.yaml or the systemd unit, never reinstalls, never adds flags, and
// never removes or deletes a node: the only operation is the upgrade (k3s.upgrade-existing), which
// replaces /usr/local/bin/k3s with the pinned release and restarts the k3s unit.
//
// It is its own extension of the generic wire (ExistingName): the members of a cluster Mamela made
// (NodeK3s) keep their wire, and an older mamelet keeps working on them.

// ExistingName is the name of the extension of existing clusters: its part of a revision and of a
// report.
const ExistingName = "k3s-existing"

// KindExisting is a member of an existing k3s cluster.
const KindExisting graph.Kind = "NodeK3sExisting"

// ExistingSpec says a node is a member of an existing k3s cluster: a server (an etcd member) or an
// agent, that should run this exact release, whose binary for the node's architecture has this
// sha256. Join is the URL the cluster's members register at (its VIP): Mamela checks that the node's
// unit or config.yaml names it, and never writes it. The Kubernetes node is named as the machine.
type ExistingSpec struct {
	Node    string
	Cluster string
	Role    Role
	Join    string
	Version string
	SHA256  string
	// Order is the member's place in the order its cluster is upgraded, one member at a time, as the
	// declaration lists them (1 first): the servers of K3s.Existing in their order, then its agents in
	// theirs (K3s 0.3.0 writes it). 0: not declared (K3s 0.2), and the members go by the names of
	// their nodes. UpgradeOrder is where the plan reads it.
	Order int
}

// K3sManifestServer allows a separate NodeK3sManifest to target an existing server.
func (s *ExistingSpec) K3sManifestServer() bool { return s.Role == RoleServer }

// ExistingOf is the existing-cluster member a resource declares (nil for a resource of another kind).
func ExistingOf(r graph.Resource) *ExistingSpec { s, _ := r.Ext.(*ExistingSpec); return s }

// CodeFewServers: an existing cluster whose servers lose etcd's quorum (or the API) while one of
// them restarts.
const CodeFewServers graph.Code = "MAM-GRAPH-0220"

type wireNodeK3sExisting struct {
	Node    *string        `json:"node"`
	Cluster *string        `json:"cluster"`
	Role    *string        `json:"role"`
	Join    *string        `json:"join"`
	Version *string        `json:"version"`
	SHA256  *string        `json:"sha256"`
	Order   jsontext.Value `json:"order"` // optional (K3s 0.3.0)
}

// canonNodeK3sExisting: a member without an order (K3s 0.2) has the canonical form, and the digest,
// it had before the order was added.
type canonNodeK3sExisting struct {
	Cluster string `json:"cluster"`
	Join    string `json:"join"`
	Node    string `json:"node"`
	Order   int    `json:"order,omitzero"`
	Role    string `json:"role"`
	SHA256  string `json:"sha256"`
	Version string `json:"version"`
}

// MaxOrder bounds a member's place in its cluster's order.
const MaxOrder = 9999

// orderRe is a member's place as a declaration writes it: digits only (no sign, fraction or exponent).
var orderRe = regexp.MustCompile(`^[0-9]{1,4}$`)

// clusterRe is a cluster's name; joinRe a join URL: https, a host name or an IPv4 address, a port,
// nothing else.
var (
	clusterRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	joinRe    = regexp.MustCompile(`^https://([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*:[0-9]{1,5}$`)
)

// ValidJoin reports whether s is a join URL as a declaration writes it ("https://k3s.example.internal:6443").
func ValidJoin(s string) bool { return len(s) <= 253 && joinRe.MatchString(s) }

func init() {
	graph.Register(graph.Extension{
		Name: ExistingName,
		Kinds: []graph.KindDef{{
			Kind: KindExisting, Order: 11,
			New:      func() any { return &ExistingSpec{} },
			Decode:   decodeExisting,
			Validate: validateExisting,
			Canonical: func(spec any) any {
				s := spec.(*ExistingSpec)
				return canonNodeK3sExisting{Cluster: s.Cluster, Join: s.Join, Node: s.Node, Order: s.Order, Role: string(s.Role), SHA256: s.SHA256, Version: s.Version}
			},
			Node: func(spec any) string { return spec.(*ExistingSpec).Node },
			Fields: func(spec any) map[string]string {
				s := spec.(*ExistingSpec)
				return map[string]string{"version": s.Version, "sha256": s.SHA256, "cluster": s.Cluster}
			},
			Describe: func(spec any) string {
				s := spec.(*ExistingSpec)
				sum := "sha256 from mamela.sum"
				if s.SHA256 != "" {
					sum = "sha256 " + s.SHA256[:min(12, len(s.SHA256))] + "…"
				}
				order := "in the order of the names of its members"
				if s.Order > 0 {
					order = fmt.Sprintf("number %d in the declared order", s.Order)
				}
				return fmt.Sprintf("existing k3s %s of cluster %s (joined at %s) on %s, upgraded to %s (%s), %s; its token, config and unit are not Mamela's",
					s.Role, s.Cluster, s.Join, s.Node, s.Version, sum, order)
			},
		}, linksKind},
		Check:        checkExisting,
		Warnings:     existingWarnings,
		WarningCodes: []graph.Code{CodeFewServers},
	})
}

func decodeExisting(d *graph.SpecDecoder) any {
	var s wireNodeK3sExisting
	if !d.Strict(&s) {
		return nil
	}
	d.Need(s.Node != nil, "node")
	d.Need(s.Cluster != nil, "cluster")
	d.Need(s.Role != nil, "role")
	d.Need(s.Join != nil, "join")
	d.Need(s.Version != nil, "version")
	// Left out, the sha256 is mamela.sum's for the release's binary, as for NodeK3s.
	d.Need(s.SHA256 != nil || d.Summed(), "sha256")
	if !d.OK() {
		return nil
	}
	k := &ExistingSpec{Node: *s.Node, Cluster: *s.Cluster, Role: Role(*s.Role), Join: *s.Join, Version: *s.Version}
	if s.Order != nil {
		n, err := strconv.Atoi(string(s.Order))
		switch {
		case !orderRe.MatchString(string(s.Order)) || err != nil:
			d.Invalid(graph.CodeWrongType, "order", fmt.Sprintf("order %s is not a positive integer", short(string(s.Order))),
				"leave the member out (the members go by name), or write the member's place in the cluster's order, 1 first (K3s 0.3.0 writes it)")
			return nil
		case n < 1:
			d.Invalid(graph.CodeInvalidValue, "order", "order 0: the first member is 1", "write the member's place in the cluster's order, 1 first")
			return nil
		}
		k.Order = n
	}
	if s.SHA256 != nil {
		k.SHA256 = *s.SHA256
	} else {
		d.FromSum("sha256", k3s.PinnedURL(k.Version), false, func(h string) { k.SHA256 = h })
	}
	return k
}

func validateExisting(v *graph.Validator, r graph.Resource) {
	s := ExistingOf(r)
	v.NodeRef(r, s.Node)
	if !clusterRe.MatchString(s.Cluster) {
		v.Problem(r, graph.CodeInvalidValue, "spec.cluster", fmt.Sprintf("%q is not a cluster's name", s.Cluster),
			"use lowercase letters, digits and '-' (at most 63): the name the members of one cluster share")
	}
	if s.Role != RoleServer && s.Role != RoleAgent {
		v.Problem(r, graph.CodeInvalidValue, "spec.role", fmt.Sprintf("role %q is not server or agent", s.Role), "")
	}
	if !ValidJoin(s.Join) {
		v.Problem(r, graph.CodeInvalidValue, "spec.join", fmt.Sprintf("%q is not a join URL", s.Join),
			"write the URL the members register at, as their unit or config.yaml says: https://<host or address>:6443 (lowercase, no path)")
	}
	if !names.K3sVersion(s.Version) {
		v.Problem(r, graph.CodeInvalidValue, "spec.version", fmt.Sprintf("%q is not a k3s release", s.Version),
			"write the release tag, such as \"v1.33.6+k3s1\"")
	}
	if !names.SHA256(s.SHA256) {
		v.Problem(r, graph.CodeInvalidValue, "spec.sha256", "sha256 is not 64 lowercase hex digits",
			"copy it from the release's sha256sum file for the node's architecture, or leave it to mamela.sum (mamela pin)")
	}
	if want := s.Node + "/k3s"; r.Name != want {
		v.Problem(r, graph.CodeNameMismatch, "name", fmt.Sprintf("the name should be %q (node/k3s)", want), "")
	}
}

// existingClusters are the members of each existing cluster the graph declares, by cluster name, in
// the canonical order of their resources.
func existingClusters(g *graph.Graph) map[string][]graph.Resource {
	out := map[string][]graph.Resource{}
	for _, r := range g.Sorted() {
		if s := ExistingOf(r); s != nil {
			out[s.Cluster] = append(out[s.Cluster], r)
		}
	}
	return out
}

// checkExisting refuses what concerns more than one member: the members of a cluster disagree on its
// join URL or release, a cluster has no server, or a node is a member of an existing cluster and runs
// a k3s Mamela installs (NodeK3s) too.
func checkExisting(g *graph.Graph, v *graph.Validator) {
	clusters := existingClusters(g)
	for _, name := range slices.Sorted(maps.Keys(clusters)) {
		members := clusters[name]
		first := ExistingOf(members[0])
		servers := 0
		for _, r := range members {
			s := ExistingOf(r)
			if s.Role == RoleServer {
				servers++
			}
			if s.Join != first.Join || s.Version != first.Version || s.SHA256 != first.SHA256 {
				v.Problem(r, graph.CodeConflict, "spec", fmt.Sprintf("%s and %s are members of cluster %s with another join URL, version or sha256 (%s %s, %s %s)",
					r.ID(), members[0].ID(), name, s.Join, s.Version, first.Join, first.Version),
					"a cluster is upgraded as a whole: declare it once (K3s.existing) with one join URL and one release")
			}
		}
		if servers == 0 {
			v.Problem(members[0], graph.CodeInvalidValue, "spec.role", fmt.Sprintf("cluster %s has no server: its etcd members are its servers", name),
				"declare every server of the cluster (K3s.Existing(servers: [...]))")
		}
		checkOrder(v, name, members)
	}
	// A declared start, stop, restart or reload of k3s on a member restarts it outside the cluster's
	// gates (one member at a time, only while the cluster is healthy): a file of several members
	// would restart them all in one apply, and etcd would lose its quorum. Refused.
	memberOf := map[string]string{}
	for _, r := range g.Resources {
		if s := ExistingOf(r); s != nil {
			memberOf[s.Node] = s.Cluster
		}
	}
	for _, r := range g.Sorted() {
		cluster, ok := memberOf[r.Node()]
		if !ok || ExistingOf(r) != nil {
			continue
		}
		for _, svc := range r.Services() {
			if u := strings.TrimSuffix(svc, ".service"); u == unitK3s || u == unitK3sAgent {
				v.Problem(r, graph.CodeConflict, "spec", fmt.Sprintf("%s would start, stop, restart or reload %s on %s, a member of the existing k3s cluster %s: only an approved upgrade restarts k3s there, one member at a time and only while the cluster is healthy (ADR 0019)",
					r.ID(), svc, r.Node(), cluster),
					"take k3s out of the services the resource restarts or reloads, and do not declare k3s as a NodeService on a member; a change of k3s's own configuration is made by hand, one member at a time")
			}
		}
	}
	checkLinks(g, v)
	legacy := map[string]bool{}
	for _, r := range g.Resources {
		if k := k3s.SpecOf(r); k != nil {
			legacy[k.Node] = true
		}
	}
	for _, r := range g.Sorted() {
		if s := ExistingOf(r); s != nil && legacy[s.Node] {
			v.Problem(r, graph.CodeConflict, "spec.node", fmt.Sprintf("%s is a member of the existing cluster %s, and NodeK3s %s/k3s installs a k3s of Mamela's there", s.Node, s.Cluster, s.Node),
				"a node runs one k3s: take NodeK3s out (Mamela never installs over an existing k3s), or the existing member")
		}
	}
}

// checkOrder refuses an order that does not say one: some members of a cluster with a place in its
// order and some without, two members in one place, or an agent before a server (the servers are
// upgraded first, whatever the order says).
func checkOrder(v *graph.Validator, name string, members []graph.Resource) {
	places := map[int]string{}
	with, lastServer, firstAgent := 0, 0, 0
	var without graph.Resource
	for _, r := range members {
		s := ExistingOf(r)
		if s.Order == 0 {
			without = r
			continue
		}
		with++
		if other, dup := places[s.Order]; dup {
			v.Problem(r, graph.CodeConflict, "spec.order", fmt.Sprintf("%s and %s are both number %d in the order of cluster %s", s.Node, other, s.Order, name),
				"a cluster is upgraded one member at a time, in the order K3s.Existing lists them: declare it once (K3s.existing)")
		}
		places[s.Order] = s.Node
		switch {
		case s.Role == RoleServer:
			lastServer = max(lastServer, s.Order)
		case firstAgent == 0 || s.Order < firstAgent:
			firstAgent = s.Order
		}
	}
	if with > 0 && with < len(members) {
		v.Problem(without, graph.CodeConflict, "spec.order", fmt.Sprintf("%s has no place in the order of cluster %s, and other members have one", ExistingOf(without).Node, name),
			"a cluster's members are upgraded in the order K3s.Existing lists them, which each member says: declare the cluster once (K3s.existing), with one K3s Pome")
	}
	if firstAgent > 0 && lastServer > firstAgent {
		for _, r := range members {
			if s := ExistingOf(r); s.Role == RoleAgent && s.Order == firstAgent {
				v.Problem(r, graph.CodeInvalidValue, "spec.order", fmt.Sprintf("the agent %s is number %d in the order of cluster %s, before a server (number %d): the servers are upgraded first", s.Node, s.Order, name, lastServer),
					"give the servers the first places and the agents the next ones, as K3s.existing does (the servers of K3s.Existing, then its agents)")
			}
		}
	}
}

// UpgradeOrder are the members of the existing cluster in the order Mamela upgrades them, one member
// at a time: the servers, then the agents, each in the order the declaration lists them in
// K3s.Existing (spec.order, which K3s 0.3.0 writes; ADR 0022). declared is false for a cluster
// declared without an order (K3s 0.2): its servers, then its agents, by the names of their nodes.
// This is the one place the order is decided: the plan's gates (an upgrade's turn, and the order the
// members' machines restart in) and what reads the order for a person take it from here.
func UpgradeOrder(rs []graph.Resource, cluster string) (members []graph.Resource, declared bool) {
	members = sameCluster(rs, cluster) // by name
	declared = len(members) > 0
	for _, r := range members {
		if ExistingOf(r).Order == 0 {
			declared = false
		}
	}
	slices.SortStableFunc(members, func(a, b graph.Resource) int {
		x, y := ExistingOf(a), ExistingOf(b)
		if (x.Role == RoleServer) != (y.Role == RoleServer) {
			if x.Role == RoleServer {
				return -1
			}
			return 1
		}
		if declared {
			return x.Order - y.Order
		}
		return strings.Compare(x.Node, y.Node)
	})
	return members, declared
}

// orderText is a cluster's upgrade order for a person: "k3s-1, k3s-2, then the agent k3s-4, in the
// declared order".
func orderText(members []graph.Resource, declared bool) string {
	var servers, agents []string
	for _, r := range members {
		if s := ExistingOf(r); s.Role == RoleServer {
			servers = append(servers, s.Node)
		} else {
			agents = append(agents, s.Node)
		}
	}
	text := "the servers " + strings.Join(servers, ", ")
	if len(servers) == 1 {
		text = "the server " + servers[0]
	}
	switch len(agents) {
	case 0:
	case 1:
		text += ", then the agent " + agents[0]
	default:
		text += ", then the agents " + strings.Join(agents, ", ")
	}
	return text + ", " + orderHow(declared)
}

// orderHow says where the order comes from.
func orderHow(declared bool) string {
	if declared {
		return "in the declared order"
	}
	return "in the order of their names"
}

// orderHint is what to do about an order that comes from the names.
const orderHint = "declare the cluster with K3s 0.3.0 (K3s.existing) to upgrade its servers and agents in the order K3s.Existing lists them"

// existingWarnings: a cluster whose servers cannot lose one (one server: the API is down while it
// restarts; two: etcd loses its quorum).
func existingWarnings(g *graph.Graph) []graph.Warning {
	clusters := existingClusters(g)
	var out []graph.Warning
	for _, r := range g.Sorted() {
		s := ExistingOf(r)
		if s == nil || s.Role != RoleServer {
			continue
		}
		servers := 0
		for _, m := range clusters[s.Cluster] {
			if ExistingOf(m).Role == RoleServer {
				servers++
			}
		}
		if servers <= 2 {
			why := "the cluster's API is unavailable while it restarts"
			if servers == 2 {
				why = "etcd loses its quorum (2 of 2 members are needed) while either restarts, and the API is unavailable meanwhile"
			}
			out = append(out, graph.Warning{Code: CodeFewServers, Resource: r.ID(),
				Message: fmt.Sprintf("cluster %s has %d server(s): an upgrade restarts them one at a time, and %s", s.Cluster, servers, why),
				Hint:    "an HA cluster with embedded etcd has 3 servers (or 5); if this one has more, declare them all, since the upgrade checks etcd's membership against the declared servers"})
		}
	}
	return out
}

// sameCluster are the members of r's cluster in the declaration (r with them), in canonical order.
func sameCluster(rs []graph.Resource, cluster string) []graph.Resource {
	var out []graph.Resource
	for _, r := range rs {
		if s := ExistingOf(r); s != nil && s.Cluster == cluster {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b graph.Resource) int { return strings.Compare(ExistingOf(a).Node, ExistingOf(b).Node) })
	return out
}

// serverNames are the node names of the cluster's declared servers, sorted.
func serverNames(rs []graph.Resource, cluster string) []string {
	var out []string
	for _, r := range sameCluster(rs, cluster) {
		if s := ExistingOf(r); s.Role == RoleServer {
			out = append(out, s.Node)
		}
	}
	return out
}
