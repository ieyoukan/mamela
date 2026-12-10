package plan

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/health"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/state"
	"github.com/ieyoukan/mamela/provider/protocol"
)

// HealthInputs are what a declaration's health is computed from besides the declaration, the
// snapshot and the policy: what each provider said of its objects' health (by graph ID; the
// providers' runtime keeps it apart from the snapshot) and its guard's findings (by provider; nil
// when the guards were not run). Neither is part of a plan.
type HealthInputs struct {
	Provided map[string]protocol.Health
	Guards   []GuardFindings
}

// GuardFindings are what one provider's guard found, or why it could not run.
type GuardFindings struct {
	Provider string
	Findings []protocol.Finding
	Err      error
}

// Health is how the declared resources are doing (ADR 0020), from the same inputs as a plan and,
// like a plan, a pure function of them: no clock but the snapshot's AsOf, no map order. It is not
// part of the plan: it changes no digest, and nothing approves, blocks or applies by it.
//
// What it says comes from three sources, merged per resource (the worst state, with every reason):
//
//   - a provider's own reading of its object (Observed.Health), when it reports one; a resource of a
//     provider that does not is unknown (MAM-HEALTH-0001);
//   - a node extension's reading of what mamelet reported (Planner.Health; k3s-existing: Ready,
//     etcd, a failed upgrade);
//   - the core's rules, which know no infrastructure: a machine whose mamelet never reported or is
//     silent, a service declared running that does not run, a guard that warns or blocks.
func Health(g *graph.Graph, snap state.Snapshot, pol policy.Policy, in HealthInputs) health.Report {
	b := builder{snap: snap, pol: pol, g: g}
	k := newKit(b)
	var hb health.Builder
	nodes := map[string]bool{}
	for _, r := range g.Sorted() {
		switch {
		case r.Provided != nil:
			b.providedHealth(&hb, r, in.Provided)
		case r.NodeService != nil:
			hb.Add(r.ID(), string(r.Kind), r.Name, "", health.SourceCore, b.serviceHealth(r))
		default:
			if pl, ok := planners[r.Kind]; ok && pl.Health != nil {
				hb.Add(r.ID(), string(r.Kind), r.Name, "", "extension:"+pl.extension, pl.Health(k, r))
			}
		}
		if r.Provided == nil && r.Node() != "" {
			nodes[r.Node()] = true
		}
	}
	// A machine that something is declared on runs mamelet: whether it reports is the machine's
	// health, whatever its provider.
	for _, node := range slices.Sorted(maps.Keys(nodes)) {
		n, ok := snap.Nodes[node]
		if !ok || !n.Managed {
			continue // not made yet, or not Mamela's: what is on it waits, and its plan says so
		}
		id := graph.Resource{Kind: graph.Kind(n.Kind), Name: node}.ID()
		hb.Add(id, n.Kind, node, n.Provider, health.SourceCore, b.agentHealth(node))
	}
	for _, gf := range in.Guards {
		hb.Add("guard "+gf.Provider, "Guard", gf.Provider, gf.Provider, health.SourceGuard, health.Guard(gf.Provider, gf.Findings, gf.Err))
	}
	return hb.Report(snap.AsOf, g.Digest())
}

// providedHealth is what the provider of r says of its object.
func (b builder) providedHealth(hb *health.Builder, r graph.Resource, reported map[string]protocol.Health) {
	add := func(h *health.Health) {
		hb.Add(r.ID(), string(r.Kind), r.Name, r.Provided.Provider, health.SourceProvider, h)
	}
	got, observed := b.snap.Provided[r.ID()]
	switch {
	case !observed || !got.Observed.Exists:
		add(health.New(health.Unknown, health.CodeNotObserved, "%s does not exist yet (or was not observed)", r.ID()))
	case b.stale(got.ObservedAt):
		add(health.New(health.Unknown, health.CodeNotObserved, "the observation of %s is too old to tell", r.ID()))
	default:
		h, ok := reported[r.ID()]
		if !ok {
			add(health.New(health.Unknown, health.CodeNotReported, "provider %s does not report the health of %s", r.Provided.Provider, r.Kind))
			return
		}
		add(health.FromProvider(r.Provided.Provider, h))
	}
}

// serviceHealth: a service declared running that is observed not running is unhealthy; one not
// installed yet, or not observed freshly, is unknown. A service declared stopped is not judged:
// whether it should run is the declaration's, and a difference is the plan's business.
func (b builder) serviceHealth(r graph.Resource) *health.Health {
	want := r.NodeService
	got, observed := b.snap.Services[r.Name]
	switch {
	case !want.Running:
		return nil
	case !observed || b.stale(got.ObservedAt):
		return health.New(health.Unknown, health.CodeNotObserved, "service %s on %s is not observed freshly", want.Service, want.Node)
	case !got.Exists:
		return health.New(health.Unknown, health.CodeServiceMissing, "service %s on %s is not installed yet", want.Service, want.Node)
	case !got.Running:
		return health.New(health.Unhealthy, health.CodeServiceDown, "service %s on %s is declared running and does not run", want.Service, want.Node)
	}
	return health.New(health.OK, "", "")
}

// agentHealth is whether the mamelet of a machine Mamela manages reports: the newest of its reports
// against the snapshot's time.
func (b builder) agentHealth(node string) *health.Health {
	m, _ := b.machine(node)
	if m.stopped {
		return health.New(health.Unknown, health.CodeMachineStopped, "machine %s is stopped: nothing on it is observed", node)
	}
	if r, refuses := b.snap.NodeRefusals[node]; refuses {
		return health.New(health.Degraded, health.CodeAgentRefuses, "mamelet on %s refuses the Control Plane's revision %d: no approved change reaches the node (mamela plan says why)", node, r.Serial)
	}
	last, reported := b.lastReport(node)
	switch {
	case !reported && m.uptime < SilentAgentAfter:
		return health.New(health.Unknown, health.CodeAgentBooting, "machine %s started %s ago and its mamelet has not reported yet", node, m.uptime.Truncate(time.Minute))
	case !reported:
		return health.New(health.Unhealthy, health.CodeAgentSilent, "machine %s has run for %s and its mamelet has never reported (stuck at boot, unable to reach the Control Plane, or mamelet not installed)", node, m.uptime.Truncate(time.Minute))
	case b.stale(last):
		return health.New(health.Unhealthy, health.CodeAgentStale, "mamelet on %s last reported %s before the observation (more than %s): the machine may be down or unable to reach the Control Plane", node, b.snap.AsOf.Sub(last).Truncate(time.Second), b.pol.MaxObservationAge())
	}
	return health.New(health.OK, "", "")
}

// lastReport is when the mamelet of node last reported anything: which mamelet it runs, a package,
// a service, a node extension, a refusal.
func (b builder) lastReport(node string) (time.Time, bool) {
	var last time.Time
	seen := false
	note := func(t time.Time) {
		if !seen || t.After(last) {
			last, seen = t, true
		}
	}
	if m, ok := b.snap.Mamelets[node+"/mamelet"]; ok {
		note(m.ObservedAt)
	}
	prefix := node + "/"
	for _, key := range slices.Sorted(maps.Keys(b.snap.Packages)) {
		if strings.HasPrefix(key, prefix) {
			note(b.snap.Packages[key].ObservedAt)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(b.snap.Services)) {
		if strings.HasPrefix(key, prefix) {
			note(b.snap.Services[key].ObservedAt)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(b.snap.Ext[node])) {
		note(b.snap.Ext[node][name].ObservedAt)
	}
	if r, ok := b.snap.NodeRefusals[node]; ok {
		note(r.ObservedAt)
	}
	return last, seen
}

// RenderHealth writes a report for a person: the state, the counts, and each entry that is not ok
// with its reasons (an entry that is ok, or unknown only because nothing reports, is counted).
func RenderHealth(w interface{ Write([]byte) (int, error) }, r health.Report) {
	fmt.Fprintf(w, "Health: %s (%d ok, %d degraded, %d unhealthy, %d unknown), observed %s\n",
		r.State, r.Counts.OK, r.Counts.Degraded, r.Counts.Unhealthy, r.Counts.Unknown, r.AsOf.UTC().Format(time.RFC3339))
	for _, e := range r.Entries {
		if e.State == health.OK || e.State == health.Unknown && onlyNotReported(e) {
			continue
		}
		fmt.Fprintf(w, "  %-9s %s\n", e.State, esc(e.Subject))
		for _, reason := range e.Reasons {
			fmt.Fprintf(w, "            %s %s\n", esc(reason.Code), esc(reason.Message))
		}
	}
	fmt.Fprintln(w, "Health only describes: it approves, blocks and applies nothing.")
}

func onlyNotReported(e health.Entry) bool {
	return !slices.ContainsFunc(e.Reasons, func(r health.Reason) bool { return r.Code != health.CodeNotReported })
}
