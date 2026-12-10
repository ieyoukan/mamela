package k3sexisting

import (
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/health"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
)

func healthOf(t *testing.T, w *world) health.Report {
	t.Helper()
	g := clusterAt(t, oldVer, oldSum)
	return plan.Health(g, w.snapshot(g), policy.Default, plan.HealthInputs{})
}

func entryOf(t *testing.T, r health.Report, subject string) health.Entry {
	t.Helper()
	for _, e := range r.Entries {
		if e.Subject == subject {
			return e
		}
	}
	t.Fatalf("no entry %s in %+v", subject, r.Entries)
	return health.Entry{}
}

func hasCode(e health.Entry, code string) bool {
	for _, r := range e.Reasons {
		if r.Code == code {
			return true
		}
	}
	return false
}

// The health of an existing cluster is the observation the upgrade's gates read: a healthy cluster is
// ok; a member whose k3s does not run or whose node is not Ready is unhealthy; an etcd that loses a
// member degrades it, and one that loses its quorum (or cannot be read) makes it unhealthy; a
// membership other than the declared servers and a failed upgrade degrade it.
func TestExistingHealth(t *testing.T) {
	r := healthOf(t, newWorld())
	if r.State != health.OK {
		t.Fatalf("a healthy cluster: %s %+v", r.State, r.Entries)
	}
	for _, n := range nodes {
		if e := entryOf(t, r, "NodeK3sExisting "+n+"/k3s"); e.State != health.OK || !strings.Contains(strings.Join(e.Sources, ","), "extension:"+ExistingName) {
			t.Errorf("%s: %+v", n, e)
		}
		// Its machine: mamelet reports, the provider says nothing of its health.
		if e := entryOf(t, r, "TestVM "+n); e.State != health.OK {
			t.Errorf("machine %s: %+v", n, e)
		}
	}

	cases := []struct {
		name   string
		change func(w *world)
		member string
		state  health.State
		code   string
	}{
		{"k3s stopped", func(w *world) { w.obs["k3s-4"].Running = false }, "k3s-4", health.Unhealthy, codeHealthNotRunning},
		{"not Ready", func(w *world) {
			w.setNodes(func(n string) (string, bool) { return oldVer, n != "k3s-2" })
		}, "k3s-2", health.Unhealthy, codeHealthNotReady},
		{"a member unhealthy", func(w *world) { w.setEtcd(3, 2) }, "k3s-1", health.Degraded, codeHealthEtcdMember},
		{"quorum lost", func(w *world) { w.setEtcd(3, 1) }, "k3s-1", health.Unhealthy, codeHealthEtcdMember},
		{"etcd unreachable", func(w *world) { w.obs["k3s-3"].Etcd = &EtcdState{Error: "dial tcp <address>:2379: connection refused"} }, "k3s-3", health.Unhealthy, codeHealthEtcdDown},
		{"membership", func(w *world) { w.setEtcd(4, 4) }, "k3s-2", health.Degraded, codeHealthMembership},
		{"failed upgrade", func(w *world) {
			w.obs["k3s-1"].Record = &UpgradeRecord{State: RecordFailed, Version: newVer, SHA256: newSum, Replaces: oldSum, Detail: "not Ready in time"}
		}, "k3s-1", health.Degraded, codeHealthUpgrade},
		{"cannot observe", func(w *world) { w.obs["k3s-2"].Error = "systemctl: timed out" }, "k3s-2", health.Unknown, codeHealthUnobserved},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld()
			c.change(w)
			r := healthOf(t, w)
			e := entryOf(t, r, "NodeK3sExisting "+c.member+"/k3s")
			if e.State != c.state || !hasCode(e, c.code) {
				t.Fatalf("%s: %s %+v, want %s with %s", c.member, e.State, e.Reasons, c.state, c.code)
			}
			if c.state != health.Unknown && r.State != c.state {
				t.Errorf("the report: %s, want %s", r.State, c.state)
			}
		})
	}
}

// What a member reports never puts an address or a host name in the health, even when mamelet's
// redaction missed one.
func TestExistingHealthRedacts(t *testing.T) {
	w := newWorld()
	w.obs["k3s-1"].Etcd = &EtcdState{Error: "dial tcp 192.0.2.10:2379: lookup etcd.example.internal: no such host; https://k3s-1.lab.example.internal:6443 token=K10abc"}
	r := healthOf(t, w)
	out, _ := json.Marshal(r)
	for _, leak := range []string{"192.0.2.10", "example.internal", "K10abc"} {
		if strings.Contains(string(out), leak) {
			t.Errorf("the health carries %q: %s", leak, out)
		}
	}
}
