package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/state"
	"github.com/ieyoukan/mamela/internal/store"
)

func TestApproveInteractive(t *testing.T) {
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "state.db")
	now := time.Now().UTC().Truncate(time.Second)
	st, err := store.Open(ctx, db, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}

	// Empty DB: nothing to approve.
	var out, errOut bytes.Buffer
	if code := runApproveWithInput(ctx, []string{"--db", db, "--by", "alice"}, strings.NewReader(""), &out, &errOut); code != 0 || !strings.Contains(out.String(), "no plans waiting for approval") {
		t.Fatalf("empty: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	// Seed an applied baseline plan and a pending plan for stack "home".
	mk := func(pkg string, at time.Time, caps []string) *plan.Plan {
		t.Helper()
		raw := `{"resources":[{"kind":"TestVM","name":"web","provider":"test","spec":{}},{"kind":"NodePackage","name":"web/` + pkg + `","spec":{"node":"web","package":"` + pkg + `","state":"Present"}}],"schema":"mamela-graph/v2"}`
		g, err := graph.Decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		cs := noderev.NewChangeSet([]noderev.Change{{Action: noderev.ChangeInstall, Package: pkg, Version: "1.0.0"}})
		snap := state.Snapshot{
			AsOf:  at,
			Stack: "home",
			Nodes: map[string]state.Node{"web": {Provider: "test", Kind: "TestVM", Managed: true, ID: 1, Running: true, ObservedAt: at}},
			Packages: map[string]state.Package{
				"web/" + pkg: {
					Installed:  false,
					ObservedAt: at,
					ChangeSet:  &cs,
				},
			},
		}
		p := plan.Build(g, snap, policy.Default)
		if len(p.Changes) == 0 || p.Changes[0].Status != plan.StatusChange {
			t.Fatalf("expected StatusChange plan for %s, got %+v", pkg, p.Changes)
		}
		if err := st.SavePlan(ctx, g, snap, policy.Default, p); err != nil {
			t.Fatal(err)
		}
		if err := st.SavePlanCapabilities(ctx, p.Digest, "home", caps); err != nil {
			t.Fatal(err)
		}
		return p
	}
	base := mk("curl", now, []string{
		"permission ProxmoxExistingVM web: configure-vm: proxmox VM.Config.Options on /pool/x",
	})
	if _, err := st.Intend(ctx, "op-base", base.Digest, "NodePackage web/curl", "install"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Claim(ctx, "op-base", "w1", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := st.Finish(ctx, "op-base", "w1", store.StageSucceeded, "ok"); err != nil {
		t.Fatal(err)
	}

	cand := mk("nginx", now.Add(time.Minute), []string{
		"permission ProxmoxExistingVM web: configure-vm: proxmox VM.Config.Options on /vms/201",
		"permission ProxmoxExistingVM web: configure-vm: proxmox VM.Config.Network on /vms/201",
	})
	st.Close()

	// Answer "n": must NOT approve, and must show grouped capability diff.
	out.Reset()
	errOut.Reset()
	if code := runApproveWithInput(ctx, []string{"--db", db, "--by", "alice"}, strings.NewReader("1\nn\n"), &out, &errOut); code != 0 {
		t.Fatalf("decline: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	for _, want := range []string{
		"Stack: home",
		shortPlanDigest(cand.Digest),
		"Added (1):",
		"VM.Config.Network",
		"Target changed (1; verify scope manually):",
		"from: /pool/x",
		"to:   /vms/201",
		"not approved",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("decline output missing %q:\n%s", want, out.String())
		}
	}

	// EOF / empty answer must NOT approve either.
	out.Reset()
	errOut.Reset()
	if code := runApproveWithInput(ctx, []string{"--db", db, "--by", "alice"}, strings.NewReader("1\n"), &out, &errOut); code != 0 || !strings.Contains(out.String(), "not approved") {
		t.Fatalf("eof: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	// Invalid selection returns exit code 2.
	out.Reset()
	errOut.Reset()
	if code := runApproveWithInput(ctx, []string{"--db", db, "--by", "alice"}, strings.NewReader("9\n"), &out, &errOut); code != 2 {
		t.Fatalf("invalid selection: code=%d err=%q", code, errOut.String())
	}

	// Answer "y": approves exactly cand.
	out.Reset()
	errOut.Reset()
	if code := runApproveWithInput(ctx, []string{"--db", db, "--by", "alice"}, strings.NewReader("1\ny\n"), &out, &errOut); code != 0 {
		t.Fatalf("approve: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "approved "+cand.Digest+" by alice") {
		t.Fatalf("unexpected approve output:\n%s", out.String())
	}

	// Verify DB actually holds the approval and pending list is now empty.
	st, err = store.Open(ctx, db, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, err := st.ValidApproval(ctx, cand.Digest)
	if err != nil || a == nil || a.Approver != "alice" {
		t.Fatalf("ValidApproval = (%+v, %v)", a, err)
	}
	rest, err := st.PendingPlans(ctx)
	if err != nil || len(rest) != 0 {
		t.Fatalf("expected no pending plans left, got %d (%v)", len(rest), err)
	}
}
