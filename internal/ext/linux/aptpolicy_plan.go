package linux

import (
	"context"
	"fmt"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/state"
	"github.com/ieyoukan/mamela/internal/store"
)

type aptObservation struct {
	File    FileState `json:"file"`
	Managed []string  `json:"managed,omitempty"`
}

// Ownership comes from what the Control Plane granted, never from the agent or
// the presence of a file with a familiar name.
func (a aptRule) annotate(ctx context.Context, st *store.Store, rev *noderev.Revision, e *state.ExtObservation) error {
	var o aptObservation
	if decodeStrict(e.Payload, &o) != nil {
		return nil
	}
	p, err := a.confirmed(ctx, st, rev)
	if err != nil {
		return err
	}
	o.Managed = a.owned(p, o.File)
	e.Payload = encode(o)
	return nil
}

func (a aptRule) release(name string, e state.ExtObservation) *graph.Resource {
	var o aptObservation
	if decodeStrict(e.Payload, &o) != nil || len(o.Managed) == 0 {
		return nil
	}
	return &graph.Resource{Kind: a.kind, Name: name + "/" + a.name, Ext: &aptPolicySpec{Node: name}}
}

func (a aptRule) diff(o aptObservation, entries []string) ([]plan.Diff, error) {
	f := o.File
	if f.Path != a.path || f.Unsafe != "" || f.Error != "" || len(f.Exposed) > 0 || f.Large || beforeOf(f).check() != "" {
		return nil, fmt.Errorf("cannot safely manage %s: check its parent directories and the node report (%s%s)", a.path, f.Unsafe, f.Error)
	}
	from := "absent"
	if f.Exists {
		old, err := a.render(o.Managed)
		if err != nil || ContentSHA256(old) != f.SHA256 || f.Mode != DefaultMode || f.Owner != DefaultOwner || f.Group != DefaultGroup {
			return nil, fmt.Errorf("%s is unmanaged or was edited outside Mamela; refusing to overwrite or remove it", a.path)
		}
		from = old
	}
	to := "absent"
	if len(entries) > 0 {
		text, err := a.render(entries)
		if err != nil {
			return nil, err
		}
		to = text
	}
	if from == to {
		return []plan.Diff{}, nil
	}
	return []plan.Diff{{Field: a.path, From: from, To: to}}, nil
}

func (a aptRule) plan(k *plan.Kit, r graph.Resource) plan.Change {
	s := r.Ext.(*aptPolicySpec)
	c := plan.NewChange(r)
	if ok, n := k.NodeReady(s.Node); !ok {
		c.Status, c.Note = plan.StatusWaiting, n
		return c
	}
	if status, n := k.ExtNotTaken(s.Node, a.name, 1, "0.13.0"); n != nil {
		c.Status, c.Note = status, n
		return c
	}
	e, ok := k.Ext(s.Node, a.name)
	if !ok || len(e.Payload) == 0 {
		c.Status, c.Note = k.AwaitAgent(s.Node, &plan.Note{Code: a.await, Message: "waiting for " + a.path + " on " + s.Node})
		return c
	}
	if k.Stale(e.ObservedAt) {
		c.Status, c.Note = plan.StatusBlocked, k.StaleNote(e.ObservedAt)
		return c
	}
	var o aptObservation
	err := decodeStrict(e.Payload, &o)
	if err == nil {
		c.Diffs, err = a.diff(o, s.Entries)
	}
	if err != nil {
		c.Status, c.Note = plan.StatusBlocked, &plan.Note{Code: a.blocked, Message: err.Error(), Hint: "check " + a.path + " on " + s.Node + " and plan again"}
		return c
	}
	if len(c.Diffs) == 0 {
		return k.WithOps(c)
	}
	if len(s.Entries) == 0 && !k.Policy().Deletes() {
		c.Status, c.Note = plan.StatusRetained, &plan.Note{Code: "MAM-PLAN-0305", Message: "the policy retains the managed fragment (removal = retain)"}
		return c
	}
	c = k.WithOps(c, policy.Subject{Op: a.op})
	if len(s.Entries) == 0 {
		c.Operations[0].Deletes = true
		c.Operations[0].Late = true
	}
	return c
}
