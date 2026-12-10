package health

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/provider/protocol"
)

// What a health carries may be public (a commit status, a webhook): no address, no host name where
// one can be told, nothing after a word that announces a secret, no character that does not show.
func TestRedact(t *testing.T) {
	cases := []struct{ in, want string }{
		{"dial tcp 192.0.2.10:2379: connection refused", "dial tcp <address>:2379: connection refused"},
		{"Get \"https://pve1.lab.example.com:8006/api2/json\": EOF", "Get \"https://<host>:8006/api2/json\": EOF"},
		{"lookup etcd.example.org: no such host", "lookup <host>: no such host"},
		{"node pve2.home.internal is offline", "node <host> is offline"},
		{"peer [2001:db8::1]:2380 and fe80::1 down", "peer [<address>]:2380 and <address> down"},
		{"x509: certificate is valid for a.example.com, b, not c.example.com", "x509: certificate is valid for <hosts>, not <host>"},
		{"Authorization: PVEAPIToken=root@pam!mamela=0b4e-11ef", "Authorization: <redacted>"},
		{"Authorization: Bearer ghp_abcdef123", "Authorization: Bearer <redacted>"},
		{"password=hunter2 rejected", "password=<redacted> rejected"},
		{"join with K10deadbeefdeadbeef0011::server:s3cr3t now", "join with <redacted> now"},
		{"local 127.0.0.1:2379 and [::1] answer", "local 127.0.0.1:2379 and [::1] answer"},
		{"observed 2026-12-10T15:04:05Z, k3s v1.33.6+k3s1, sha256 0a1b2c3d", "observed 2026-12-10T15:04:05Z, k3s v1.33.6+k3s1, sha256 0a1b2c3d"},
		{"two\nlines\x1b[2J", `two lines\x1b[2J`},
	}
	for _, c := range cases {
		if got := Redact(c.in); got != c.want {
			t.Errorf("Redact(%q)\n  = %q\nwant %q", c.in, got, c.want)
		}
	}
	if got := Redact(strings.Repeat("a", 1000)); len([]rune(got)) != MaxMessage {
		t.Errorf("not cut: %d", len([]rune(got)))
	}
}

func TestWorse(t *testing.T) {
	for _, c := range []struct{ a, b, want State }{
		{Unknown, OK, OK}, {OK, Unknown, OK}, {OK, Degraded, Degraded}, {Unhealthy, Degraded, Unhealthy}, {"", Unknown, Unknown}, {Unknown, "bogus", Unknown},
	} {
		if got := Worse(c.a, c.b); got != c.want {
			t.Errorf("Worse(%s, %s) = %s, want %s", c.a, c.b, got, c.want)
		}
	}
}

// One subject from several sources is one entry: the worst state, the worse source's reasons first.
func TestBuilderMerges(t *testing.T) {
	var b Builder
	b.Add("TestVM a", "TestVM", "a", "test", SourceProvider, New(Unknown, CodeNotReported, "provider test does not report"))
	b.Add("TestVM a", "TestVM", "a", "", SourceCore, New(Unhealthy, CodeAgentSilent, "silent"))
	b.Add("TestVM a", "TestVM", "a", "", SourceCore, New(Unhealthy, CodeAgentSilent, "silent"))
	b.Add("NodeService a/x", "NodeService", "a/x", "", SourceCore, nil)
	r := b.Report(time.Date(2026, 12, 10, 1, 0, 0, 0, time.FixedZone("x", 3600)), "")
	if len(r.Entries) != 1 || r.State != Unhealthy || r.AsOf.Location() != time.UTC {
		t.Fatalf("%+v", r)
	}
	e := r.Entries[0]
	if e.State != Unhealthy || len(e.Reasons) != 2 || e.Reasons[0].Code != CodeAgentSilent || e.Provider != "test" || strings.Join(e.Sources, ",") != "core,provider" {
		t.Errorf("%+v", e)
	}
	if empty := (&Builder{}).Report(time.Time{}, ""); empty.State != Unknown || empty.Entries == nil {
		t.Errorf("empty: %+v", empty)
	}
}

func TestFromProviderAndGuard(t *testing.T) {
	var rs []protocol.HealthReason
	for range 12 {
		rs = append(rs, protocol.HealthReason{Code: "PVE-0101", Message: "x"})
	}
	if h := FromProvider("p", protocol.Health{State: "degraded", Reasons: rs}); h.State != Degraded || len(h.Reasons) != MaxReasons+1 || h.Reasons[MaxReasons].Code != CodeInvalid {
		t.Errorf("too many reasons: %+v", h)
	}
	if h := Guard("p", nil, errors.New("boom")); h.State != Unknown {
		t.Errorf("%+v", h)
	}
	if h := Guard("p", []protocol.Finding{{Code: "X-1", Severity: protocol.SeverityOK}}, nil); h.State != OK || len(h.Reasons) != 0 {
		t.Errorf("%+v", h)
	}
}

// A commit status holds 140 characters: the summary fits, and still says how many more.
func TestSummary(t *testing.T) {
	var b Builder
	for _, n := range []string{"a", "b", "c"} {
		b.Add("NodeService "+n, "NodeService", n, "", SourceCore, New(Unhealthy, CodeServiceDown, "%s", strings.Repeat("long ", 60)))
	}
	b.Add("TestVM d", "TestVM", "d", "", SourceCore, New(Degraded, CodeAgentRefuses, "refuses"))
	s := Summary(b.Report(time.Time{}, ""), 140)
	if len([]rune(s)) > 140 || !strings.HasPrefix(s, "unhealthy: a: long") || !strings.HasSuffix(s, "; +3 more") {
		t.Errorf("%d %q", len([]rune(s)), s)
	}
	var ok Builder
	ok.Add("x", "K", "x", "", SourceCore, New(OK, "", ""))
	ok.Add("y", "K", "y", "", SourceProvider, New(Unknown, CodeNotReported, "n"))
	if s := Summary(ok.Report(time.Time{}, ""), 140); s != "ok: 1 resource(s) healthy, 1 unknown" {
		t.Errorf("%q", s)
	}
}
