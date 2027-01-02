package linux

import (
	"fmt"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
)

const (
	freezeAwait   = "MAM-PLAN-0234"
	freezeBlocked = "MAM-PLAN-0235"
)

type freezeObserved struct {
	Files [2]FileState `json:"files"`
}

func freezeDiffs(o freezeObserved, s *freezeSpec) ([]plan.Diff, error) {
	var diffs []plan.Diff
	for i, text := range s.contents() {
		f := o.Files[i]
		if f.Path != freezePaths[i] || f.Unsafe != "" || f.Error != "" || len(f.Exposed) > 0 || f.Large || beforeOf(f).check() != "" {
			return nil, fmt.Errorf("cannot safely manage %s: check the file, its parent permissions and mamelet's report (%s%s)", freezePaths[i], f.Unsafe, f.Error)
		}
		if f.SHA256 != ContentSHA256(text) || f.Mode != DefaultMode || f.Owner != DefaultOwner || f.Group != DefaultGroup {
			diffs = append(diffs, plan.Diff{Field: f.Path, From: beforeOf(f).String(), To: "0644 root:root\n" + text})
		}
	}
	return diffs, nil
}

func planFreeze(k *plan.Kit, r graph.Resource) plan.Change {
	s := r.Ext.(*freezeSpec)
	c := plan.NewChange(r)
	if ok, n := k.NodeReady(s.Node); !ok {
		c.Status, c.Note = plan.StatusWaiting, n
		return c
	}
	if status, n := k.ExtNotTaken(s.Node, freezeName, 1, "0.13.0"); n != nil {
		c.Status, c.Note = status, n
		return c
	}
	e, ok := k.Ext(s.Node, freezeName)
	if !ok || len(e.Payload) == 0 {
		c.Status, c.Note = k.AwaitAgent(s.Node, &plan.Note{Code: freezeAwait, Message: "waiting for APT policy files on " + s.Node})
		return c
	}
	if k.Stale(e.ObservedAt) {
		c.Status, c.Note = plan.StatusBlocked, k.StaleNote(e.ObservedAt)
		return c
	}
	var o freezeObserved
	err := decodeStrict(e.Payload, &o)
	if err == nil {
		c.Diffs, err = freezeDiffs(o, s)
	}
	if err != nil {
		c.Status, c.Note = plan.StatusBlocked, &plan.Note{Code: freezeBlocked, Message: err.Error(), Hint: "check both APT fragments on " + s.Node + " and plan again"}
		return c
	}
	if len(c.Diffs) == 0 {
		return k.WithOps(c)
	}
	return k.WithOps(c, policy.Subject{Op: freezeOp})
}

func init() {
	plan.Register(plan.Extension{Name: freezeName, Codes: []string{freezeAwait, freezeBlocked}, Planners: map[graph.Kind]plan.Planner{
		freezeKind: {Plan: planFreeze, Reported: func(k *plan.Kit, r graph.Resource) bool {
			e, ok := k.Ext(r.Ext.(*freezeSpec).Node, freezeName)
			return ok && len(e.Payload) > 0
		}},
	}})
}
