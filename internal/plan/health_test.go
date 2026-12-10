package plan

import (
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/health"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/state"
	"github.com/ieyoukan/mamela/provider/protocol"
)

func healthEntry(t *testing.T, r health.Report, subject string) health.Entry {
	t.Helper()
	for _, e := range r.Entries {
		if e.Subject == subject {
			return e
		}
	}
	t.Fatalf("no entry %s in %+v", subject, r.Entries)
	return health.Entry{}
}

func reasonCodes(e health.Entry) string {
	var cs []string
	for _, r := range e.Reasons {
		cs = append(cs, r.Code)
	}
	return strings.Join(cs, ",")
}

// A converged world whose provider says nothing of health: the machine is ok by its mamelet (the
// provider's part unknown, MAM-HEALTH-0001), the running service ok.
func TestHealthOfAConvergedWorld(t *testing.T) {
	g := desired(t)
	r := Health(g, converged(), policy.Default, HealthInputs{})
	if r.State != health.OK || r.Schema != health.Schema || !r.AsOf.Equal(t0) || r.Revision != g.Digest() {
		t.Fatalf("%+v", r)
	}
	vm := healthEntry(t, r, "TestVM app-server")
	if vm.State != health.OK || reasonCodes(vm) != health.CodeNotReported || strings.Join(vm.Sources, ",") != "core,provider" {
		t.Errorf("machine: %+v", vm)
	}
	if svc := healthEntry(t, r, "NodeService app-server/nginx"); svc.State != health.OK {
		t.Errorf("service: %+v", svc)
	}
	// The package has no health rule: it is not an entry.
	for _, e := range r.Entries {
		if e.Kind == string(graph.KindNodePackage) {
			t.Errorf("a package has an entry: %+v", e)
		}
	}
}

// A provider that reports no health (an older one) leaves its resource unknown; one that reports is
// shown as it says, checked: an unknown state or a code it may not use is not shown as it came.
func TestHealthFromProviders(t *testing.T) {
	g, err := graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[` + `{"kind":"KVItem","name":"web","provider":"kv","spec":{"value":"x"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	s := state.Empty(t0)
	s.AddProvided(map[string]state.Provided{"KVItem web": {Provider: "kv", Kind: "KVItem", Name: "web", Declared: true, ObservedAt: t0,
		Observed: protocol.Observed{ID: "KVItem web", Kind: "KVItem", Name: "web", Exists: true, Owned: true}}})
	if e := healthEntry(t, Health(g, s, policy.Default, HealthInputs{}), "KVItem web"); e.State != health.Unknown || reasonCodes(e) != health.CodeNotReported || e.Provider != "kv" {
		t.Errorf("an older provider: %+v", e)
	}
	in := HealthInputs{Provided: map[string]protocol.Health{"KVItem web": {State: "unhealthy", Reasons: []protocol.HealthReason{{Code: "KV-0101", Message: "the item cannot be read from 203.0.113.7"}}}}}
	r := Health(g, s, policy.Default, in)
	e := healthEntry(t, r, "KVItem web")
	if e.State != health.Unhealthy || r.State != health.Unhealthy || reasonCodes(e) != "KV-0101" || strings.Contains(e.Reasons[0].Message, "203.0.113.7") {
		t.Errorf("a provider's health: %+v", e)
	}
	in.Provided["KVItem web"] = protocol.Health{State: "on-fire"}
	if e := healthEntry(t, Health(g, s, policy.Default, in), "KVItem web"); e.State != health.Unknown || reasonCodes(e) != health.CodeInvalid {
		t.Errorf("an unknown state: %+v", e)
	}
	in.Provided["KVItem web"] = protocol.Health{State: "degraded", Reasons: []protocol.HealthReason{{Code: "not a code", Message: "x"}}}
	if e := healthEntry(t, Health(g, s, policy.Default, in), "KVItem web"); e.State != health.Degraded || reasonCodes(e) != health.CodeInvalid {
		t.Errorf("a reason without a code: %+v", e)
	}
	// Not observed yet: unknown.
	if e := healthEntry(t, Health(g, state.Empty(t0), policy.Default, in), "KVItem web"); e.State != health.Unknown || reasonCodes(e) != health.CodeNotObserved {
		t.Errorf("not observed: %+v", e)
	}
}

// The core's rules know no infrastructure: a mamelet that never reported long after its machine
// started, or that has gone silent; a machine that is stopped; a mamelet that refuses the revision; a
// service declared running that is not.
func TestHealthCoreRules(t *testing.T) {
	g := desired(t)
	cases := []struct {
		name    string
		world   func() state.Snapshot
		subject string
		state   health.State
		code    string
	}{
		{"never reported", func() state.Snapshot {
			s := state.Empty(t0)
			machineObserved(&s, g, "app-server", true, true, true, 3600)
			return s
		}, "TestVM app-server", health.Unhealthy, health.CodeAgentSilent},
		{"booting", func() state.Snapshot {
			s := state.Empty(t0)
			machineObserved(&s, g, "app-server", true, true, true, 60)
			return s
		}, "TestVM app-server", health.Unknown, health.CodeAgentBooting},
		{"silent", func() state.Snapshot {
			s := converged()
			s.AsOf = t0.Add(time.Hour)
			return s
		}, "TestVM app-server", health.Unhealthy, health.CodeAgentStale},
		{"stopped", func() state.Snapshot {
			s := converged()
			machineObserved(&s, g, "app-server", true, true, false, 0)
			return s
		}, "TestVM app-server", health.Unknown, health.CodeMachineStopped},
		{"refuses", func() state.Snapshot {
			s := converged()
			s.NodeRefusals = map[string]state.NodeRefusal{"app-server": {Serial: 9, Reason: "revision expired", ObservedAt: t0}}
			return s
		}, "TestVM app-server", health.Degraded, health.CodeAgentRefuses},
		{"service down", func() state.Snapshot {
			s := converged()
			s.Services["app-server/nginx"] = state.Service{Exists: true, Enabled: true, ObservedAt: t0}
			return s
		}, "NodeService app-server/nginx", health.Unhealthy, health.CodeServiceDown},
		{"service not installed", func() state.Snapshot {
			s := converged()
			s.Services["app-server/nginx"] = state.Service{ObservedAt: t0}
			return s
		}, "NodeService app-server/nginx", health.Unknown, health.CodeServiceMissing},
		{"service stale", func() state.Snapshot {
			s := converged()
			s.Services["app-server/nginx"] = state.Service{Exists: true, Running: true, ObservedAt: t0.Add(-time.Hour)}
			return s
		}, "NodeService app-server/nginx", health.Unknown, health.CodeNotObserved},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Health(g, c.world(), policy.Default, HealthInputs{})
			e := healthEntry(t, r, c.subject)
			if e.State != c.state || !strings.Contains(reasonCodes(e), c.code) {
				t.Fatalf("%s: %s %+v, want %s with %s", c.subject, e.State, e.Reasons, c.state, c.code)
			}
		})
	}
	// A service declared stopped is not judged.
	gs, err := graph.Decode([]byte(strings.Replace(homelab, `"running":true`, `"running":false`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range Health(gs, converged(), policy.Default, HealthInputs{}).Entries {
		if e.Kind == "NodeService" {
			t.Errorf("a service declared stopped has an entry: %+v", e)
		}
	}
}

// A guard's warn degrades, a block makes it unhealthy, a guard that could not run is unknown; its
// findings' words are redacted.
func TestHealthOfGuards(t *testing.T) {
	g := desired(t)
	in := HealthInputs{Guards: []GuardFindings{
		{Provider: "proxmox", Findings: []protocol.Finding{{Code: "PVE-0001", Severity: protocol.SeverityOK, Message: "boundary kept"},
			{Code: "PVE-0002", Severity: protocol.SeverityWarn, Message: "cluster quorum: node node-b (198.51.100.12) is offline"}}},
		{Provider: "kv", Findings: []protocol.Finding{{Code: "KV-0001", Severity: protocol.SeverityBlock, Message: "too many items"}}},
		{Provider: "aws", Err: errors.New(`Get "https://ec2.example.internal/": dial tcp 203.0.113.3:443: i/o timeout`)},
	}}
	r := Health(g, converged(), policy.Default, in)
	if e := healthEntry(t, r, "guard proxmox"); e.State != health.Degraded || reasonCodes(e) != health.CodeGuardWarn || e.Kind != "Guard" {
		t.Errorf("warn: %+v", e)
	}
	if e := healthEntry(t, r, "guard kv"); e.State != health.Unhealthy || reasonCodes(e) != health.CodeGuardBlock {
		t.Errorf("block: %+v", e)
	}
	if e := healthEntry(t, r, "guard aws"); e.State != health.Unknown || reasonCodes(e) != health.CodeGuardFailed {
		t.Errorf("failed: %+v", e)
	}
	if r.State != health.Unhealthy || r.Counts != (health.Counts{OK: 2, Degraded: 1, Unhealthy: 1, Unknown: 1}) {
		t.Errorf("report: %s %+v", r.State, r.Counts)
	}
	out, _ := json.Marshal(r)
	for _, leak := range []string{"198.51.100.12", "203.0.113.3", "example.internal"} {
		if strings.Contains(string(out), leak) {
			t.Errorf("leaks %s: %s", leak, out)
		}
	}
}

// Health is a pure function of its inputs, and is no part of a plan: a provider's health in the
// observation changes neither the snapshot's digest nor the plan's.
func TestHealthIsDeterministicAndOutsideThePlan(t *testing.T) {
	g := desired(t)
	in := HealthInputs{Guards: []GuardFindings{{Provider: "b"}, {Provider: "a", Findings: []protocol.Finding{{Code: "A-1", Severity: "warn", Message: "x"}}}}}
	a, _ := json.Marshal(Health(g, converged(), policy.Default, in), json.Deterministic(true))
	for range 20 {
		b, _ := json.Marshal(Health(g, converged(), policy.Default, in), json.Deterministic(true))
		if string(a) != string(b) {
			t.Fatalf("not deterministic:\n%s\n%s", a, b)
		}
	}
	plain := converged()
	withHealth := converged()
	p := withHealth.Provided["TestVM app-server"]
	p.Observed.Health = &protocol.Health{State: "unhealthy", Reasons: []protocol.HealthReason{{Code: "T-1", Message: "down"}}}
	withHealth.AddProvided(map[string]state.Provided{"TestVM app-server": p})
	if plain.Digest() != withHealth.Digest() {
		t.Error("a provider's health changes the snapshot's digest")
	}
	if Build(g, plain, policy.Default).Digest != Build(g, withHealth, policy.Default).Digest {
		t.Error("a provider's health changes the plan's digest")
	}
}
