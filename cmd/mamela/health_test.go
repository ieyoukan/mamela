package main

import (
	"encoding/json/v2"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/health"
)

// mamela health observes and computes, and changes nothing: no plan is saved. The example's provider
// reports no health (an older provider): its machine is unknown, and so is the whole.
func TestHealthCommand(t *testing.T) {
	dir := toolchainDir(t)
	db := filepath.Join(t.TempDir(), "state.db")
	providers := fakeEC2(t)
	homelab := filepath.Join("..", "..", "examples", "homelab")
	code, stdout, stderr := runCLI("health", "--json", "--db", db, "--providers", providers, "--toolchain", dir, homelab)
	if code != 0 {
		t.Fatalf("health: code=%d stderr=%s", code, stderr)
	}
	var r health.Report
	if err := json.Unmarshal([]byte(stdout), &r, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("%v: %s", err, stdout)
	}
	if r.Schema != health.Schema || r.State != health.Unknown || len(r.Entries) == 0 {
		t.Fatalf("%+v", r)
	}
	for _, e := range r.Entries {
		if e.Provider == "ec2-example" && e.Kind != "Guard" && e.State != health.Unknown {
			t.Errorf("a resource of a provider that does not report health: %+v", e)
		}
	}
	code, stdout, _ = runCLI("health", "--db", db, "--providers", providers, "--toolchain", dir, homelab)
	if code != 0 || !strings.Contains(stdout, "Health: unknown") || !strings.Contains(stdout, "approves, blocks and applies nothing") {
		t.Fatalf("text: code=%d\n%s", code, stdout)
	}
	// Nothing was saved: there is no plan to replay or approve.
	if code, _, _ := runCLI("approve", "--db", db, "--by", "alice", "sha256:"+strings.Repeat("0", 64)); code != 1 {
		t.Fatalf("approve: %d", code)
	}
	// A plan shows the health after it, outside the plan.
	code, stdout, _ = runCLI("plan", "--db", db, "--providers", providers, "--toolchain", dir, homelab)
	if code != 0 || !strings.Contains(stdout, "Nothing has been changed: a plan only describes.\n\nHealth: ") {
		t.Fatalf("plan: code=%d\n%s", code, stdout)
	}
	if code, _, _ := runCLI("health"); code != 2 {
		t.Errorf("usage: %d", code)
	}
}
