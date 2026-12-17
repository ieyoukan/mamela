package plan

import (
	"fmt"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/policy"
)

func planPackage(k *Kit, r graph.Resource) Change {
	want := r.NodePackage
	c := NewChange(r)
	if ok, note := k.NodeReady(want.Node); !ok {
		c.Status, c.Note = StatusWaiting, note
		return c
	}
	got, observed := k.snap.Packages[r.Name]
	if !observed {
		c.Status, c.Note = k.AwaitAgent(want.Node, &Note{Code: "MAM-PLAN-0103",
			Message: fmt.Sprintf("waits for the agent on %s to report packages", want.Node)})
		return c
	}
	if k.Stale(got.ObservedAt) {
		c.Status, c.Note = StatusBlocked, k.StaleNote(got.ObservedAt)
		return c
	}
	if got.Installed {
		return k.WithOps(c)
	}
	// What an installation waits for is the node extensions' to say (an APT source it comes from).
	if note := k.b.packageGate(want.Node, want.Package); note != nil {
		c.Status, c.Note = StatusWaiting, note
		return c
	}
	if got.Error != "" {
		c.Status, c.Note = StatusBlocked, &Note{Code: "MAM-PLAN-0202",
			Message: fmt.Sprintf("the agent on %s cannot observe %s: %s", want.Node, want.Package, got.Error),
			Hint:    "fix the cause on the node (for example apt sources), then plan again"}
		return c
	}
	cs := got.ChangeSet
	if cs == nil {
		c.Status, c.Note = StatusWaiting, &Note{Code: "MAM-PLAN-0105",
			Message: fmt.Sprintf("waits for the agent on %s to work out what installing %s would change", want.Node, want.Package)}
		return c
	}
	// The diff names every package apt would touch, and the change set digest: approving the plan
	// approves exactly this set, and the agent refuses to install anything else.
	c.Diffs = []Diff{{"installed", "false", "true"}, {"changeSet", "", cs.Digest}}
	var origins []string
	for _, ch := range cs.Changes {
		c.Diffs = append(c.Diffs, Diff{"apt", "", ch.Apt().Line()})
		origins = append(origins, ch.Origins...)
	}
	return k.WithOps(c, policy.Subject{Op: policy.OpInstallPackage, Removes: cs.Removes(), Origins: origins})
}
