package plan

import (
	"fmt"
	"strconv"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/health"
	"github.com/ieyoukan/mamela/internal/policy"
)

func planService(k *Kit, r graph.Resource) Change {
	want := r.NodeService
	c := NewChange(r)
	if ok, note := k.NodeReady(want.Node); !ok {
		c.Status, c.Note = StatusWaiting, note
		return c
	}
	got, observed := k.snap.Services[r.Name]
	if !observed {
		c.Status, c.Note = k.AwaitAgent(want.Node, &Note{Code: "MAM-PLAN-0104",
			Message: fmt.Sprintf("waits for the agent on %s to report services", want.Node)})
		return c
	}
	if k.Stale(got.ObservedAt) {
		c.Status, c.Note = StatusBlocked, k.StaleNote(got.ObservedAt)
		return c
	}
	if !got.Exists {
		c.Status, c.Note = StatusWaiting, &Note{Code: "MAM-PLAN-0106",
			Message: fmt.Sprintf("waits for service %s to exist on %s (what provides it, a package or k3s, is not installed yet)", want.Service, want.Node)}
		return c
	}
	var subjects []policy.Subject
	if got.Enabled != want.Enabled {
		c.Diffs = append(c.Diffs, Diff{"enabled", strconv.FormatBool(got.Enabled), strconv.FormatBool(want.Enabled)})
		op := policy.OpEnableService
		if !want.Enabled {
			op = policy.OpDisableService
		}
		subjects = append(subjects, policy.Subject{Op: op, Service: want.Service})
	}
	if got.Running != want.Running && want.Running {
		// What a start waits for is the node extensions' to say (a k3s agent's waits for its server).
		if note := k.b.serviceStartGate(want.Node, want.Service); note != nil {
			c.Status, c.Note = StatusWaiting, note
			return c
		}
	}
	if got.Running != want.Running {
		c.Diffs = append(c.Diffs, Diff{"running", strconv.FormatBool(got.Running), strconv.FormatBool(want.Running)})
		op := policy.OpStartService
		if !want.Running {
			op = policy.OpStopService
		}
		subjects = append(subjects, policy.Subject{Op: op, Service: want.Service})
	}
	repair := want.Running && k.Decide(policy.Subject{Op: policy.OpStartService, Service: want.Service}).Verdict == policy.Auto
	if got.RepairStart != repair {
		c.Diffs = append(c.Diffs, Diff{"automaticStartRepair", strconv.FormatBool(got.RepairStart), strconv.FormatBool(repair)})
		subjects = append(subjects, policy.Subject{Op: policy.OpConfigureService, Service: want.Service})
	}
	return k.WithOps(c, subjects...)
}

// serviceHealth: a service declared running that is observed not running is unhealthy; one not
// installed yet, or not observed freshly, is unknown. A service declared stopped is not judged:
// whether it should run is the declaration's, and a difference is the plan's business.
func serviceHealth(k *Kit, r graph.Resource) *health.Health {
	want := r.NodeService
	got, observed := k.snap.Services[r.Name]
	switch {
	case !want.Running:
		return nil
	case !observed || k.Stale(got.ObservedAt):
		return health.New(health.Unknown, health.CodeNotObserved, "service %s on %s is not observed freshly", want.Service, want.Node)
	case !got.Exists:
		return health.New(health.Unknown, health.CodeServiceMissing, "service %s on %s is not installed yet", want.Service, want.Node)
	case !got.Running:
		return health.New(health.Unhealthy, health.CodeServiceDown, "service %s on %s is declared running and does not run", want.Service, want.Node)
	}
	return health.New(health.OK, "", "")
}
