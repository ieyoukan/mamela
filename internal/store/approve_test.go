package store

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/state"
)

func saveTestPlan(t *testing.T, ctx context.Context, s *Store, stack, pkgName string, asOf time.Time, caps []string) *plan.Plan {
	t.Helper()
	raw := `{"resources":[{"kind":"TestVM","name":"web","provider":"test","spec":{}},{"kind":"NodePackage","name":"web/` + pkgName + `","spec":{"node":"web","package":"` + pkgName + `","state":"Present"}}],"schema":"mamela-graph/v2"}`
	g, err := graph.Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	cs := noderev.NewChangeSet([]noderev.Change{{Action: noderev.ChangeInstall, Package: pkgName, Version: "1.0.0"}})
	snap := state.Snapshot{
		AsOf:  asOf,
		Stack: stack,
		Nodes: map[string]state.Node{"web": {Provider: "test", Kind: "TestVM", Managed: true, ID: 1, Running: true, ObservedAt: asOf}},
		Packages: map[string]state.Package{
			"web/" + pkgName: {
				Installed:  false,
				ObservedAt: asOf,
				ChangeSet:  &cs,
			},
		},
	}
	p := plan.Build(g, snap, policy.Default)
	if len(p.Changes) == 0 || p.Changes[0].Status != plan.StatusChange {
		t.Fatalf("expected StatusChange plan for %s, got %+v", pkgName, p.Changes)
	}
	if err := s.SavePlan(ctx, g, snap, policy.Default, p); err != nil {
		t.Fatal(err)
	}
	if caps != nil {
		if err := s.SavePlanCapabilities(ctx, p.Digest, stack, caps); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestPendingPlansAndCapabilities(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	s, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"), clock)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Stack beta: applied baseline plan.
	base := saveTestPlan(t, ctx, s, "beta", "curl", now, []string{"permission NodePackage web/curl: install: node pkg on node web"})
	if _, err := s.Intend(ctx, "op-1", base.Digest, "NodePackage web/curl", "install"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Claim(ctx, "op-1", "w1", time.Hour); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if err := s.Finish(ctx, "op-1", "w1", StageSucceeded, "ok"); err != nil {
		t.Fatal(err)
	}

	// Stack beta: newer pending plan (same revision has two snapshots -> collapses to newest).
	now = now.Add(time.Minute)
	_ = saveTestPlan(t, ctx, s, "beta", "nginx", now, []string{"permission NodePackage web/nginx: install: node pkg on node web"})
	now = now.Add(time.Minute)
	betaNew := saveTestPlan(t, ctx, s, "beta", "nginx", now, []string{"permission NodePackage web/nginx: install: node pkg on node web"})

	// Stack alpha: pending plan (sorted before beta).
	now = now.Add(time.Minute)
	alpha := saveTestPlan(t, ctx, s, "alpha", "vim", now, []string{"permission NodePackage web/vim: install: node pkg on node web"})

	// Approved plan should NOT appear; revoked one SHOULD appear.
	now = now.Add(time.Minute)
	approvedPlan := saveTestPlan(t, ctx, s, "gamma", "git", now, nil)
	if _, err := s.Approve(ctx, approvedPlan.Digest, "alice", time.Hour); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	revokedPlan := saveTestPlan(t, ctx, s, "delta", "jq", now, nil)
	if _, err := s.Approve(ctx, revokedPlan.Digest, "alice", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Revoke(ctx, revokedPlan.Digest, "alice", "changed mind"); err != nil {
		t.Fatal(err)
	}

	// Check pending list order and collapse.
	pending, err := s.PendingPlans(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, pp := range pending {
		if pp.LoadErr != nil {
			t.Fatalf("unexpected LoadErr for %s: %v", pp.Digest, pp.LoadErr)
		}
	}
	var got []string
	for _, pp := range pending {
		got = append(got, pp.Stack+":"+pp.Digest)
	}
	want := []string{"alpha:" + alpha.Digest, "beta:" + betaNew.Digest, "delta:" + revokedPlan.Digest}
	if !slices.Equal(got, want) {
		t.Fatalf("pending = %v, want %v", got, want)
	}
	if pending[1].Superseded != 1 {
		t.Errorf("beta Superseded = %d, want 1", pending[1].Superseded)
	}

	// Check LastAppliedCapabilities for beta.
	bd, bl, ok, err := s.LastAppliedCapabilities(ctx, "beta", betaNew.Digest)
	if err != nil || !ok || bd != base.Digest || len(bl) != 1 {
		t.Fatalf("LastAppliedCapabilities = (%s, %v, %v, %v)", bd, bl, ok, err)
	}

	// Pruning old unapproved plans must delete plan_capabilities without FK error.
	if _, err := s.Prune(ctx, now.Add(time.Hour)); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if _, found, err := s.PlanCapabilities(ctx, alpha.Digest); err != nil || found {
		t.Fatalf("expected alpha capabilities pruned, got found=%v err=%v", found, err)
	}
	if _, found, err := s.PlanCapabilities(ctx, base.Digest); err != nil || !found {
		t.Fatalf("expected applied base capabilities kept, got found=%v err=%v", found, err)
	}
}
