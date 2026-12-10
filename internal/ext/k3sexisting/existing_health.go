package k3sexisting

import (
	"strconv"
	"strings"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/health"
	"github.com/ieyoukan/mamela/internal/plan"
)

// Reason codes of an existing cluster's health (ADR 0020; docs/reason-codes.md).
const (
	codeHealthNotRunning = "MAM-HEALTH-1001" // k3s does not run on the member
	codeHealthNotReady   = "MAM-HEALTH-1002" // its Kubernetes node is not Ready (as a server sees it)
	codeHealthEtcdDown   = "MAM-HEALTH-1003" // a server cannot read its etcd
	codeHealthEtcdMember = "MAM-HEALTH-1004" // an etcd member is not healthy (quorum kept: degraded; lost: unhealthy)
	codeHealthMembership = "MAM-HEALTH-1005" // etcd's members are not the declared servers
	codeHealthUpgrade    = "MAM-HEALTH-1006" // an upgrade failed: the cluster's upgrades stop until a person looks
	codeHealthUnobserved = "MAM-HEALTH-1007" // mamelet cannot observe k3s on the member
)

// existingHealth is how a member of an existing cluster is doing, from what the members' mamelets
// reported: the same observation the upgrade's gates read (cluster.health), mapped to a health. A
// member that has not reported, or whose report is old, is unknown here: the core says why
// (mamelet's silence is the machine's health).
func existingHealth(k *plan.Kit, r graph.Resource) *health.Health {
	want := ExistingOf(r)
	e, reported := k.Ext(want.Node, ExistingName)
	o, readable := decodeObserved(e)
	switch {
	case !reported || len(e.Payload) == 0 || k.Stale(e.ObservedAt):
		return health.New(health.Unknown, health.CodeNotObserved, "k3s on %s is not observed freshly", want.Node)
	case !readable:
		return health.New(health.Unknown, codeHealthUnobserved, "the report of mamelet on %s about k3s cannot be read (mamelet older or newer than the Control Plane)", want.Node)
	case o.Error != "":
		return health.New(health.Unknown, codeHealthUnobserved, "mamelet on %s cannot observe k3s: %s", want.Node, o.Error)
	}
	cl := clusterOf(k, want.Cluster)
	h := &health.Health{State: health.OK}
	add := func(st health.State, code, msg string) {
		h.State = health.Worse(h.State, st)
		h.Reasons = append(h.Reasons, health.Reason{Code: code, Message: msg})
	}
	if !o.Running {
		add(health.Unhealthy, codeHealthNotRunning, "k3s does not run on "+want.Node)
	}
	switch _, ready, listed := cl.node(want.Node); {
	case listed && !ready:
		add(health.Unhealthy, codeHealthNotReady, "Kubernetes node "+want.Node+" is not Ready")
	case !listed && anySeenServer(cl):
		add(health.Degraded, codeHealthNotReady, "no server of cluster "+want.Cluster+" lists the Kubernetes node "+want.Node)
	}
	if want.Role == RoleServer && o.Running {
		names := serverNames(k.Resources(), want.Cluster)
		switch et := o.Etcd; {
		case et == nil || et.Error != "":
			why := "no answer"
			if et != nil {
				why = et.Error
			}
			add(health.Unhealthy, codeHealthEtcdDown, "the server "+want.Node+" cannot read its etcd: "+why)
		default:
			if m := et.Membership(names); m != "" {
				add(health.Degraded, codeHealthMembership, "etcd of cluster "+want.Cluster+" as "+want.Node+" sees it is not the declared servers ("+strings.Join(names, ", ")+"): "+m)
			}
			if n, total := et.HealthyCount(), len(et.Members); n < total {
				st := health.Degraded
				if n*2 <= total {
					st = health.Unhealthy // etcd's quorum is a majority of its members
				}
				add(st, codeHealthEtcdMember, "etcd of cluster "+want.Cluster+": "+strconv.Itoa(n)+" of "+strconv.Itoa(total)+" members healthy as "+want.Node+" sees it ("+et.Names()+")")
			}
		}
	}
	if o.Record != nil && o.Record.State == RecordFailed {
		add(health.Degraded, codeHealthUpgrade, "the upgrade of k3s on "+want.Node+" to "+o.Record.Version+" failed: the cluster's upgrades stop until a person removes the record (mamela plan says how)")
	}
	return h
}

// anySeenServer is whether a server of the cluster reported its view of the Kubernetes nodes.
func anySeenServer(c cluster) bool {
	for _, s := range c.servers() {
		if s.seen && s.obs.NodesError == "" && len(s.obs.Nodes) > 0 {
			return true
		}
	}
	return false
}
