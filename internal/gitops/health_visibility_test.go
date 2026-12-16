package gitops

import (
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/health"
)

func TestHealthStateOnly(t *testing.T) {
	f := newHealthFixture(t)
	f.e.Config.HealthStatus = "state"
	h := f.push("v1", "alice")
	f.once()
	if s := f.healthStatuses(h); len(s) != 1 || s[0] != "success ok" {
		t.Fatal(s)
	}
	f.hm.state, f.hm.reason = health.Degraded, "example warning 123"
	f.clk.pass(11 * time.Minute)
	f.once()
	if s := f.healthStatuses(h); len(s) != 2 || s[1] != "failure degraded" {
		t.Fatal(s)
	}
	if len(f.sent) != 1 || !strings.Contains(f.sent[0].Text, f.hm.reason) {
		t.Fatalf("missing private reason: %+v", f.sent)
	}
	f.hm.reason = "example warning 321"
	f.clk.pass(11 * time.Minute)
	f.once()
	if s := f.healthStatuses(h); len(s) != 2 || !strings.Contains(f.record().Summary, f.hm.reason) {
		t.Fatalf("statuses %v, local %s", s, f.record().Summary)
	}
	f.hm.state = health.Unhealthy
	f.clk.pass(11 * time.Minute)
	f.once()
	if s := f.healthStatuses(h); len(s) != 3 || s[2] != "failure unhealthy" {
		t.Fatal(s)
	}
	f.e.Config.HealthStatus = "summary"
	f.clk.pass(11 * time.Minute)
	f.once()
	if s := f.healthStatuses(h); len(s) != 4 || !strings.Contains(s[3], f.hm.reason) {
		t.Fatal(s)
	}
	f.e.Config.HealthStatus = "state"
	f.clk.pass(11 * time.Minute)
	f.once()
	if s := f.healthStatuses(h); len(s) != 5 || s[4] != "failure unhealthy" {
		t.Fatal(s)
	}
	if len(f.m.applied) != 1 {
		t.Fatal(f.m.applied)
	}
}

func TestHealthStatusConfig(t *testing.T) {
	f := newHealthFixture(t)
	for _, mode := range []string{"", "state", "summary", "typo"} {
		c := f.e.Config
		c.HealthStatus = mode
		if err := c.Check(); (err == nil) != (mode != "typo") {
			t.Errorf("%q: %v", mode, err)
		}
	}
}
