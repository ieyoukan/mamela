package linux

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/reconcile"
	"github.com/ieyoukan/mamela/internal/state"
)

func TestAptPinPartialAndLastWithdrawal(t *testing.T) {
	f := newFlow(t, strings.Replace(pinResource, `"sample=1.0"`, `"sample=1.0","client=1:2.0+1"`, 1))
	f.reported(policy.Default)
	applyPolicy(t, f, pinID, "linux.pin-packages", false)
	if !strings.Contains(f.node.read(pinRule.path), "Pin: version 1:2.0+1") {
		t.Fatal("second pin missing")
	}
	f.declare(pinResource)
	applyPolicy(t, f, pinID, "linux.pin-packages", false)
	if got := f.node.read(pinRule.path); strings.Contains(got, "client") || !strings.Contains(got, "sample:any") {
		t.Fatal(got)
	}
	if c := change(t, f.planWith(policy.Default), pinID); c.Status != plan.StatusInSync {
		t.Fatalf("did not converge: %+v", c)
	}
	f.declare(strings.Replace(pinResource, `"sample=1.0"`, "", 1))
	applyPolicy(t, f, pinID, "linux.pin-packages", true)
	if _, err := os.Stat(filepath.Join(f.node.root, pinRule.path)); !os.IsNotExist(err) {
		t.Fatal("managed preferences still present")
	}
}

func TestAptWithdrawalRequiresOwnershipAndFreshApproval(t *testing.T) {
	f := newFlow(t, pinResource)
	f.reported(policy.Default)
	f.declare()
	if f.planWith(policy.Default).Removals() != 0 {
		t.Fatal("preview took ownership")
	}
	f.declare(pinResource)
	f.reported(policy.Default)
	applyPolicy(t, f, pinID, "linux.pin-packages", false)
	f.declare()
	retain := policy.Default
	retain.Removal = "retain"
	if c := change(t, f.planWith(retain), pinID); c.Status != plan.StatusRetained || len(c.Operations) > 0 {
		t.Fatal(c)
	}
	hold := policy.Default
	hold.ObserveOnly = []string{"web"}
	if c := change(t, f.planWith(hold), pinID); c.Verdict != policy.Denied {
		t.Fatal(c)
	}
	p := f.planWith(policy.Default)
	if p.Removals() != 1 || change(t, p, pinID).Verdict != policy.ApprovalRequired {
		t.Fatal(p)
	}
	if rep, err := f.rec.Apply(f.ctx, p.Digest); err != nil || rep.Stopped != nil || f.node.read(pinRule.path) == "" {
		t.Fatalf("unapproved: %v %+v", err, rep)
	}
	write(t, filepath.Join(f.node.root, pinRule.path), "administrator edit")
	if rep := f.apply(p); rep.Stopped == nil || f.node.read(pinRule.path) != "administrator edit" {
		t.Fatal("removed a changed file")
	}
	f.node.round()
	if c := change(t, f.planWith(policy.Default), pinID); c.Status != plan.StatusBlocked {
		t.Fatal(c)
	}
}

// A connection lost during an apply leaves the outcome unknown. mamelet still does it within the
// grace, and Mamela must recognize its own file: on the same plan, and on one that prunes the grant.
func TestAptPoliciesAfterALostConnection(t *testing.T) {
	f := newFlow(t, pinResource)
	f.reported(policy.Default)
	lost := func() *plan.Plan {
		t.Helper()
		p := f.planWith(policy.Default)
		f.applyUnknown(p)
		f.node.round()
		f.node.round()
		return p
	}
	confirm := func(p *plan.Plan) {
		t.Helper()
		if rep := f.apply(p); rep.Stopped != nil || len(rep.Steps) != 1 || rep.Steps[0].Outcome != reconcile.OutcomeAlreadyDone {
			t.Fatalf("not confirmed: %+v (%+v)", rep, rep.Stopped)
		}
	}
	confirm(lost())
	f.declare(strings.Replace(pinResource, `"sample=1.0"`, `"sample=1.0","client=1:2.0+1"`, 1))
	lost()
	if c := change(t, f.planWith(policy.Default), pinID); c.Status != plan.StatusInSync {
		t.Fatalf("its own file is not recognized: %+v", c)
	}
	f.declare()
	applyPolicy(t, f, pinID, "linux.pin-packages", true)

	f.declare(pinResource)
	f.reported(policy.Default)
	applyPolicy(t, f, pinID, "linux.pin-packages", false)
	f.declare()
	confirm(lost())
	if _, err := os.Stat(filepath.Join(f.node.root, pinRule.path)); !os.IsNotExist(err) {
		t.Fatal("managed preferences still present")
	}
	if p := f.planWith(policy.Default); p.Removals() != 0 {
		t.Fatal("repeated release")
	}
}

func TestAptDoesNotAdoptOrTrustReportedOwnership(t *testing.T) {
	f := newFlow(t, pinResource)
	text, err := pinRule.render([]string{"sample=1.0"})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.node.root, pinRule.path), text)
	f.reported(policy.Default)
	if c := change(t, f.planWith(policy.Default), pinID); c.Status != plan.StatusBlocked {
		t.Fatalf("adopted a pre-existing file: %+v", c)
	}
	e := state.ExtObservation{Payload: encode(aptObservation{Managed: []string{"sample=1.0"}})}
	if err := pinRule.annotate(f.ctx, f.st, nil, &e); err != nil {
		t.Fatal(err)
	}
	if pinRule.release("web", e) != nil {
		t.Fatal("accepted ownership from a node")
	}
}

func TestAptRulesRejectCrossGrantsAndUnsafeInput(t *testing.T) {
	for _, bad := range []string{"*=1", "sample=*", `sample=0\nPin-Priority: 1001`, "sample:amd64=1", `sample=1\";`, `sample=1","sample=2`} {
		if _, err := decodeGraph(strings.Replace(pinResource, "sample=1.0", bad, 1)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, bad := range []string{".*", "other-.*", "a|b", `other-\";`, ""} {
		if _, err := decodeGraph(strings.Replace(exclusionResource, "other-", bad, 1)); err == nil {
			t.Errorf("accepted prefix %q", bad)
		}
	}
	for _, a := range []aptRule{pinRule, exclusionRule} {
		if CheckPath(a.path) == nil {
			t.Fatal("NodeFile accepted", a.path)
		}
	}
	c := aptPolicyChange{Entries: []string{"sample=1.0"}, Grant: noderev.Once{Action: string(pinRule.op), Operation: opA, Attempt: 1, Expires: mt0.Add(time.Hour)}}
	text, _ := pinRule.render(c.Entries)
	c.SHA256 = ContentSHA256(text)
	raw := encode(aptPolicyPart{Change: &c})
	if err := pinRule.check(raw); err != nil {
		t.Fatal(err)
	}
	if exclusionRule.check(raw) == nil {
		t.Fatal("pin granted an exclusion")
	}
	if expired, err := handAptPolicy(raw, mt0.Add(time.Hour)); err != nil || string(expired) != "{}" {
		t.Fatalf("expired: %s %v", expired, err)
	}
	c.Release = true
	if pinRule.check(encode(aptPolicyPart{Change: &c})) == nil {
		t.Fatal("accepted unbound removal")
	}
	c.Release = false
	c.Entries[0] = "sample=1\nAPT::Update::Pre-Invoke"
	if pinRule.check(encode(aptPolicyPart{Change: &c})) == nil {
		t.Fatal("accepted injection")
	}
}
