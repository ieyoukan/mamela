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
)

const freezeResource = `{"kind":"NodeAptFreeze","name":"web/apt-freeze","spec":{"node":"web","pins":["gpu-lib=1:2.0+1"],"excludePrefixes":["gpu-"]}}`

func TestFreezeFromDeclarationToNode(t *testing.T) {
	f := newFlow(t, freezeResource)
	f.reported(policy.Default)
	p := f.planWith(policy.Default)
	c := change(t, p, "NodeAptFreeze web/apt-freeze")
	if c.Status != plan.StatusChange || c.Verdict != policy.ApprovalRequired || len(c.Operations) != 1 || c.Operations[0].Op != "apt-freeze.configure" {
		t.Fatalf("plan: %+v", c)
	}
	if rep := f.apply(p); len(rep.Steps) != 1 || rep.Steps[0].Outcome != reconcile.OutcomeDone {
		t.Fatalf("apply: %+v", rep)
	}
	if got := f.node.read(freezePins); got != "Package: gpu-lib:any\nPin: version 1:2.0+1\nPin-Priority: 990\n\nPackage: gpu-lib:any\nPin: version *\nPin-Priority: -1\n\n" {
		t.Fatal(got)
	}
	if got := f.node.read(freezeBlacklist); got != "Unattended-Upgrade::Package-Blacklist {\n  \"^gpu-\";\n};\n" {
		t.Fatal(got)
	}
	if c := change(t, f.planWith(policy.Default), "NodeAptFreeze web/apt-freeze"); c.Status != plan.StatusInSync {
		t.Fatal(c)
	}
	f.declare()
	f.apply(f.planWith(policy.Default))
	if f.revision().Ext[freezeName] != nil || f.node.read(freezePins) == "" {
		t.Fatal("undeclaring must revoke the grant but leave the files")
	}
}

func TestFreezeRejectsUntrustedInput(t *testing.T) {
	for _, bad := range []string{"*=1", "gpu-lib=*", "gpu-lib=0\nPin-Priority: 1001", "gpu-lib:amd64=1", "gpu-lib=1\";", "other-lib=1"} {
		if _, err := decodeGraph(strings.Replace(freezeResource, "gpu-lib=1:2.0+1", bad, 1)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, bad := range []string{".*", "gpu-.*", "gpu-|other-", "gpu-\";", ""} {
		if _, err := decodeGraph(strings.Replace(freezeResource, `"gpu-"`, `"`+bad+`"`, 1)); err == nil {
			t.Errorf("accepted prefix %q", bad)
		}
	}
	for _, path := range []string{freezePins, freezeBlacklist} {
		if CheckPath(path) == nil {
			t.Fatal("NodeFile must not write", path)
		}
	}
	g := freezeGrant{Policy: freezePolicy{Pins: []string{"gpu-lib=1"}, ExcludePrefixes: []string{"gpu-"}}, Grant: noderev.Once{Action: freezeAction, Operation: opA, Attempt: 1, Expires: mt0.Add(time.Hour)}}
	for i, text := range g.Policy.contents() {
		g.SHA256[i] = ContentSHA256(text)
	}
	raw := encode(freezePart{Configure: &g})
	if err := checkFreeze(raw); err != nil {
		t.Fatal(err)
	}
	expired, err := handFreeze(raw, mt0.Add(time.Hour))
	if err != nil || string(expired) != "{}" {
		t.Fatalf("expired: %s %v", expired, err)
	}
	g.Policy.Pins[0] = "gpu-lib=1\nAPT::Update::Pre-Invoke"
	if checkFreeze(encode(freezePart{Configure: &g})) == nil {
		t.Fatal("accepted an injected revision")
	}
}

func TestFreezePreflightsBothFilesAndResumes(t *testing.T) {
	f := newFlow(t, freezeResource)
	f.reported(policy.Default)
	p := f.planWith(policy.Default)
	write(t, filepath.Join(f.node.root, freezeBlacklist), "admin edit")
	if rep := f.apply(p); rep.Stopped == nil {
		t.Fatal("stale approval applied")
	}
	if _, err := os.Stat(filepath.Join(f.node.root, freezePins)); !os.IsNotExist(err) {
		t.Fatal("wrote the first file before checking the second")
	}
	if got := f.node.read(freezeBlacklist); got != "admin edit" {
		t.Fatal(got)
	}
	f.node.round()
	p = f.planWith(policy.Default)
	// Simulate interruption after the first rename, before recording the result.
	write(t, filepath.Join(f.node.root, freezePins), "Package: gpu-lib:any\nPin: version 1:2.0+1\nPin-Priority: 990\n\nPackage: gpu-lib:any\nPin: version *\nPin-Priority: -1\n\n")
	if rep := f.apply(p); rep.Stopped != nil || !strings.Contains(f.node.read(freezeBlacklist), "^gpu-") {
		t.Fatalf("retry: %+v", rep)
	}
}
