package site

import (
	"slices"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/caps"
	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/provider/protocol"
)

func TestBoundaryIsAnIndependentCeiling(t *testing.T) {
	lines := []string{"resource Guest web (example)", "operation Guest web: resize", "permission Guest web: resize: example Configure on /pool/demo"}
	s := exampleSite(t)
	s.Boundaries = []Boundary{{Stack: "app", Capabilities: lines, AllowUpdate: true}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CheckBoundary("app", caps.SetOfLines(lines[:2])); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CheckBoundary("other", caps.Set{}); err == nil {
		t.Fatal("stack rename bypassed the boundary")
	}
	if _, err := s.CheckBoundary("app", caps.SetOfLines([]string{"permission Guest web: resize: example Configure on /pool/other"})); err == nil || !strings.Contains(err.Error(), "MAM-SITE-0308") {
		t.Fatalf("expanded target: %v", err)
	}
	for _, bad := range [][]Boundary{
		{}, {{Stack: "app"}}, {s.Boundaries[0], s.Boundaries[0]},
		{{Stack: "app", Capabilities: []string{"resource a\noperation bad"}}},
		{{Stack: "app", Capabilities: []string{"unknown capability"}}},
	} {
		s.Boundaries = bad
		if err := s.Validate(); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestBoundaryChecksRemovalsAndHostEffects(t *testing.T) {
	c := plan.Change{Kind: "Guest", Name: "web", Provider: "example", Status: plan.StatusChange, Verdict: policy.ApprovalRequired, Removes: true, Operations: []plan.Operation{{Op: "remove"}}}
	p := &plan.Plan{Changes: []plan.Change{c}}
	b := &Boundary{AllowUpdate: true, Capabilities: []string{"resource Guest web (example)", "operation Guest web: remove (deletes it once the declaration no longer has it)"}}
	if err := b.CheckPlan(p, nil); err == nil {
		t.Fatal("removal granted by default")
	}
	b.AllowDelete = true
	if err := b.CheckPlan(p, nil); err != nil {
		t.Fatal(err)
	}
	p.Changes[0].Provider = "other"
	if err := b.CheckPlan(p, nil); err == nil {
		t.Fatal("another provider granted removal")
	}
	p.Changes[0] = c
	p.Changes[0].Operations = []plan.Operation{{Op: "different"}}
	if err := b.CheckPlan(p, nil); err == nil {
		t.Fatal("unlisted operation granted")
	}
	b.AllowDelete = false
	for _, v := range []protocol.Verified{
		{}, {Unclassified: []protocol.Call{{Method: "POST"}}},
		{Effects: []protocol.Effect{protocol.EffectRead, protocol.EffectLoseData}},
		{Effects: []protocol.Effect{protocol.EffectCreate}},
		{Effects: []protocol.Effect{"future"}},
	} {
		if err := b.CheckExplicit(c.ID(), protocol.Operation{Op: "remove"}, protocol.Change{Requests: []protocol.Approved{{}}}, v); err == nil {
			t.Fatalf("allowed %+v", v)
		}
	}
	if err := b.CheckExplicit(c.ID(), protocol.Operation{Op: "remove", Removes: true}, protocol.Change{}, protocol.Verified{}); err == nil {
		t.Fatal("explicit removal ignored boundary")
	}
}

func TestBoundaryDigest(t *testing.T) {
	var absent *Site
	g := &graph.Graph{}
	s := &Site{Boundaries: []Boundary{{Stack: "app", Capabilities: []string{"resource Guest web (example)", "operation Guest web: resize"}}}}
	want := s.BindingDigest("app")
	if want == "" || absent.CheckResolved("app", g, want) == nil || s.CheckResolved("app", g, "") == nil {
		t.Fatal("removed or added boundary did not invalidate the plan")
	}
	slices.Reverse(s.Boundaries[0].Capabilities)
	if err := s.CheckResolved("app", g, want); err != nil {
		t.Fatal(err)
	}
	s.Boundaries[0].AllowDelete = true
	if s.CheckResolved("app", g, want) == nil {
		t.Fatal("changed delete permission left the plan valid")
	}
}
