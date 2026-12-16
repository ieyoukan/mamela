package gitops

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/api"
	"github.com/ieyoukan/mamela/internal/health"
)

// healthMamela is the fake Control Plane's API with health: its report is what state says now.
type healthMamela struct {
	*fakeMamela
	state   health.State
	reason  string
	checks  int
	err     error
	planned int // plans when the last check was made
}

func (m *healthMamela) Health(_ context.Context, tree, dir string) (health.Report, error) {
	m.checks++
	if m.err != nil {
		return health.Report{}, m.err
	}
	var b health.Builder
	h := health.New(m.state, "", "")
	if m.state != health.OK {
		h = health.New(m.state, health.CodeServiceDown, "%s", m.reason)
	}
	b.Add("NodeService web/nginx", "NodeService", "web/nginx", "", health.SourceCore, h)
	return b.Report(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), "rev"), nil
}

// clock is a test's clock that moves only when told (and by a millisecond per reading, so that
// records keep their order).
type clock struct{ t time.Time }

func (c *clock) now() time.Time       { c.t = c.t.Add(time.Millisecond); return c.t }
func (c *clock) pass(d time.Duration) { c.t = c.t.Add(d) }

type healthFixture struct {
	*fixture
	hm      *healthMamela
	clk     *clock
	sent    []Notification
	failing bool
}

// newHealthFixture follows the branch with sync = "push" and health checked every 10 minutes; the
// head is applied and in sync.
func newHealthFixture(t *testing.T) *healthFixture {
	t.Helper()
	f := pushFixture(t)
	hf := &healthFixture{fixture: f, hm: &healthMamela{fakeMamela: f.m, state: health.OK}, clk: &clock{t: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}}
	f.e.Mamela = hf.hm
	f.e.Store.clock = hf.clk.now
	f.e.Config.NotifyWebhookFile = "/etc/mamelacd/webhook-url"
	f.e.Config.NotifySettle = "0" // TestHealthNotificationSettles has the default
	f.e.Notify = func(_ context.Context, n Notification) error {
		if hf.failing {
			return errors.New("the webhook answered 502")
		}
		hf.sent = append(hf.sent, n)
		return nil
	}
	return hf
}

func (f *healthFixture) healthStatuses(sha string) []string {
	var out []string
	for _, s := range f.gh.Statuses(sha) {
		if s.Context == healthContext("infra") {
			out = append(out, s.State+" "+s.Description)
		}
	}
	return out
}

func (f *healthFixture) record() DirHealth {
	f.t.Helper()
	h, ok, err := f.e.Store.Health(context.Background(), f.e.Config.Repo, "infra")
	if err != nil || !ok {
		f.t.Fatalf("no health record: %v", err)
	}
	return h
}

// Health is checked after the apply and at the health interval, not at every poll; its commit status
// is a context of its own, apart from the deployment's; a change of state is logged once, and
// notified once (the recovery too); a healthy start is no news.
func TestHealthMonitoring(t *testing.T) {
	f := newHealthFixture(t)
	var logs []string
	f.e.Logf = func(format string, args ...any) { logs = append(logs, strings.TrimSpace(fmt.Sprintf(format, args...))) }
	head := f.push("v1", "alice")
	f.once()
	if f.hm.checks != 1 {
		t.Fatalf("checks after the first apply: %d", f.hm.checks)
	}
	deploy := f.gh.Statuses(head)
	if s := f.healthStatuses(head); len(s) != 1 || !strings.HasPrefix(s[0], "success ok: 1 resource(s) healthy") {
		t.Fatalf("health status: %v (all: %+v)", s, deploy)
	}
	var deployCtx bool
	for _, s := range deploy {
		deployCtx = deployCtx || s.Context == statusContext("infra")
	}
	if !deployCtx {
		t.Fatalf("the deployment's status is gone: %+v", deploy)
	}
	if len(f.sent) != 0 {
		t.Fatalf("a healthy start was notified: %+v", f.sent)
	}

	// Polls within the interval do not check again.
	f.once()
	f.once()
	if f.hm.checks != 1 {
		t.Fatalf("checked at every poll: %d", f.hm.checks)
	}

	// The service goes down: the next check (after the interval) sees it.
	f.hm.state, f.hm.reason = health.Unhealthy, "service nginx on web is declared running and does not run"
	f.clk.pass(11 * time.Minute)
	f.once()
	if f.hm.checks != 2 || f.record().State != "unhealthy" {
		t.Fatalf("checks %d, record %+v", f.hm.checks, f.record())
	}
	s := f.healthStatuses(head)
	if last := s[len(s)-1]; !strings.HasPrefix(last, "failure unhealthy: web/nginx: service nginx") || len(last) > len("failure ")+140 {
		t.Fatalf("status: %q", last)
	}
	if len(f.sent) != 1 || f.sent[0].State != "unhealthy" || f.sent[0].Previous != "ok" || f.sent[0].Dir != "infra" ||
		!strings.Contains(f.sent[0].Content, "ok -> unhealthy") || f.sent[0].Content != f.sent[0].Text || len(f.sent[0].Reasons) != 1 {
		t.Fatalf("notified: %+v", f.sent)
	}
	transitions := 0
	for _, l := range logs {
		if strings.Contains(l, "ok -> unhealthy") {
			transitions++
		}
	}
	// Still down at the next checks: nothing new is said or sent, the status is not posted again.
	for range 3 {
		f.clk.pass(11 * time.Minute)
		f.once()
	}
	if f.hm.checks != 5 || len(f.sent) != 1 || len(f.healthStatuses(head)) != len(s) {
		t.Fatalf("checks %d, sent %d, statuses %v", f.hm.checks, len(f.sent), f.healthStatuses(head))
	}
	for _, l := range logs {
		if strings.Contains(l, "ok -> unhealthy") {
			transitions--
		}
	}
	if transitions != 0 {
		t.Fatalf("the transition was logged more than once: %v", logs)
	}

	// It recovers: told once.
	f.hm.state = health.OK
	f.clk.pass(11 * time.Minute)
	f.once()
	if len(f.sent) != 2 || f.sent[1].State != "ok" || f.sent[1].Previous != "unhealthy" {
		t.Fatalf("recovery: %+v", f.sent)
	}
	if last := f.healthStatuses(head); !strings.HasPrefix(last[len(last)-1], "success ok") {
		t.Fatalf("status after recovery: %v", last)
	}
	// Health never approved or applied anything: one apply, of the push.
	if len(f.m.applied) != 1 {
		t.Fatalf("applied %v", f.m.applied)
	}
	// mamelacd status shows it.
	var out strings.Builder
	if _, err := Status(context.Background(), f.e.Config, f.clk.t, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "health (mamela/health: <dir>") || !strings.Contains(out.String(), "infra            ok        since") {
		t.Fatalf("status:\n%s", out.String())
	}
}

// A health that flaps is notified at most once per notifyGap, with the state it has then; a webhook
// that fails does not fail the poll, is tried again (a bounded number of times), and a state that
// comes back before it was told is not told.
func TestHealthNotificationsAreBounded(t *testing.T) {
	f := newHealthFixture(t)
	f.e.Config.HealthInterval = "1m"
	f.push("v1", "alice")
	f.once()
	f.hm.state = health.Unhealthy
	f.clk.pass(2 * time.Minute)
	f.once()
	if len(f.sent) != 1 {
		t.Fatalf("sent %d", len(f.sent))
	}
	// Back to ok and down again within the gap: the ok is not sent before the gap, and once the state
	// is unhealthy again there is nothing new to tell.
	f.hm.state = health.OK
	f.clk.pass(2 * time.Minute)
	f.once()
	f.hm.state = health.Unhealthy
	f.clk.pass(2 * time.Minute)
	f.once()
	f.clk.pass(2 * time.Minute)
	f.once()
	if len(f.sent) != 1 {
		t.Fatalf("flapping was notified: %+v", f.sent)
	}

	// The webhook fails: the poll goes on, and the post is tried again until maxNotifyAttempts.
	f.failing = true
	f.hm.state = health.Degraded
	for range 10 {
		f.clk.pass(2 * time.Minute)
		if err := f.e.Once(context.Background()); err != nil {
			t.Fatalf("a failing webhook failed the poll: %v", err)
		}
	}
	if r := f.record(); r.NotifyAttempts != maxNotifyAttempts || r.Notified != "unhealthy" {
		t.Fatalf("attempts: %+v", r)
	}
	// A new change starts over.
	f.failing = false
	f.hm.state = health.OK
	f.clk.pass(2 * time.Minute)
	f.once()
	if len(f.sent) != 2 || f.sent[1].State != "ok" {
		t.Fatalf("after the webhook came back: %+v", f.sent)
	}
}

// A health that goes back and forth around a limit (a host's free memory near a guard's minimum) is
// not notified at every turn: a new state is told once it has lasted notify_settle (default 30m),
// unhealthy at once. The commit status follows every check.
func TestHealthNotificationSettles(t *testing.T) {
	f := newHealthFixture(t)
	f.e.Config.NotifySettle = ""
	head := f.push("v1", "alice")
	f.once()
	for range 4 {
		f.hm.state, f.hm.reason = health.Degraded, "only 2009 MiB is available on pve-2"
		f.clk.pass(10 * time.Minute)
		f.once()
		f.hm.state = health.OK
		f.clk.pass(20 * time.Minute)
		f.once()
	}
	if len(f.sent) != 0 {
		t.Fatalf("flapping was notified: %+v", f.sent)
	}
	if s := f.healthStatuses(head); len(s) < 8 {
		t.Fatalf("the status does not follow the checks: %v", s)
	}

	// Degraded for longer than notify_settle: told once, with the time it began.
	f.hm.state = health.Degraded
	f.clk.pass(10 * time.Minute)
	f.once()
	since := f.record().SinceMs
	for range 3 {
		f.clk.pass(10 * time.Minute)
		f.once()
	}
	if len(f.sent) != 1 || f.sent[0].State != "degraded" || f.sent[0].Previous != "ok" || f.sent[0].Since != time.UnixMilli(since).UTC().Format(time.RFC3339) {
		t.Fatalf("a lasting degraded: %+v", f.sent)
	}
	var out strings.Builder
	f.hm.state = health.OK
	f.clk.pass(10 * time.Minute)
	f.once()
	writeHealth(&out, f.e.Config, []DirHealth{f.record()}, func(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339) }, func(int64) string { return "0s" })
	if !strings.Contains(out.String(), "the change to ok is notified if it lasts 30m0s") {
		t.Fatalf("status does not say the change waits: %s", out.String())
	}

	// Unhealthy is told at once.
	f.hm.state = health.Unhealthy
	f.clk.pass(10 * time.Minute)
	f.once()
	if len(f.sent) != 2 || f.sent[1].State != "unhealthy" || f.sent[1].Previous != "degraded" {
		t.Fatalf("unhealthy waited: %+v", f.sent)
	}
}

func TestNotifySettleConfig(t *testing.T) {
	for v, ok := range map[string]bool{"": true, "0": true, "45m": true, "-1m": false, "25h": false, "soon": false} {
		c := Config{NotifySettle: v}
		_, err := c.notifySettle()
		if (err == nil) != ok {
			t.Errorf("notify_settle %q: %v", v, err)
		}
	}
}

// Without a webhook, a change is only in the status and the log; health_interval = "0" checks nothing.
func TestHealthWithoutNotificationOrCheck(t *testing.T) {
	f := newHealthFixture(t)
	f.e.Config.NotifyWebhookFile = ""
	f.e.Notify = func(context.Context, Notification) error { t.Fatal("notified without a webhook"); return nil }
	head := f.push("v1", "alice")
	f.hm.state = health.Degraded
	f.once()
	if r := f.record(); r.State != "degraded" || r.Notified != "degraded" {
		t.Fatalf("%+v", r)
	}
	if s := f.healthStatuses(head); len(s) != 1 || !strings.HasPrefix(s[0], "failure degraded") {
		t.Fatalf("%v", s)
	}

	g := newHealthFixture(t)
	g.e.Config.HealthInterval = "0"
	g.push("v1", "alice")
	g.once()
	if g.hm.checks != 0 {
		t.Fatalf("checked with health_interval = 0: %d", g.hm.checks)
	}
}

// An API older than health (404) is said once and not asked again; a check that fails is logged once
// and does not fail the poll or touch the deployment; an untrusted head is not checked.
func TestHealthAPICompatibility(t *testing.T) {
	f := newHealthFixture(t)
	var logs []string
	f.e.Logf = func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	f.hm.err = api.ErrNoHealth
	head := f.push("v1", "alice")
	f.once()
	f.clk.pass(time.Hour)
	f.once()
	if f.hm.checks != 1 || len(f.healthStatuses(head)) != 0 || len(f.m.applied) != 1 {
		t.Fatalf("checks %d, statuses %v, applied %v", f.hm.checks, f.healthStatuses(head), f.m.applied)
	}
	said := 0
	for _, l := range logs {
		if strings.Contains(l, "MAM-HEALTH-0402") {
			said++
		}
	}
	if said != 1 {
		t.Fatalf("said %d times: %v", said, logs)
	}

	// A Mamela without health at all (an older client): nothing is asked.
	g := newHealthFixture(t)
	g.e.Mamela = g.m
	g.push("v1", "alice")
	g.once()
	if g.hm.checks != 0 {
		t.Fatal("asked a Mamela without health")
	}

	// A check that fails: logged once, the poll is fine, tried again at the next interval.
	h := newHealthFixture(t)
	logs = nil
	h.e.Logf = func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	h.hm.err = &api.Error{Status: 422, Message: "provider kv: observe: dial tcp 192.0.2.4:443: connection refused"}
	head = h.push("v1", "alice")
	h.once()
	h.once()
	h.clk.pass(11 * time.Minute)
	h.once()
	if h.hm.checks != 2 {
		t.Fatalf("checks %d", h.hm.checks)
	}
	n := 0
	for _, l := range logs {
		if strings.Contains(l, CodeHealthCheck) {
			n++
			if strings.Contains(l, "192.0.2.4") {
				t.Errorf("the log has the address: %s", l)
			}
		}
	}
	if n != 1 || len(h.healthStatuses(head)) != 0 {
		t.Fatalf("logged %d: %v; statuses %v", n, logs, h.healthStatuses(head))
	}
	h.hm.err = nil
	h.clk.pass(11 * time.Minute)
	h.once()
	if r := h.record(); r.Error != "" || r.State != "ok" {
		t.Fatalf("%+v", r)
	}

	// An untrusted head is never checked.
	u := newHealthFixture(t)
	u.push("v1", "mallory")
	u.once()
	if u.hm.checks != 0 {
		t.Fatal("checked an untrusted head")
	}
}

// The webhook: JSON with content and text, to https or the loopback only; its URL is read at each post
// and never in an error; a redirect is not followed.
func TestPostWebhook(t *testing.T) {
	var mu sync.Mutex
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		got = nil
		json.Unmarshal(b, &got)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/fail") {
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	file := filepath.Join(dir, "webhook-url")
	n := Notification{Content: "Mamela me/infra infra: ok -> unhealthy: x", Text: "Mamela me/infra infra: ok -> unhealthy: x", Dir: "infra", State: "unhealthy"}
	write := func(u string) { os.WriteFile(file, []byte(u+"\n"), 0o600) }

	write(srv.URL + "/hook/secret-token")
	if err := postWebhook(context.Background(), file, n); err != nil {
		t.Fatal(err)
	}
	if got["content"] != n.Content || got["text"] != n.Text || got["state"] != "unhealthy" || got["dir"] != "infra" {
		t.Fatalf("body: %v", got)
	}
	for _, c := range []struct{ url, want string }{
		{srv.URL + "/fail/secret-token", "answered 500"},
		{srv.URL + "/redirect", "answered 302"},
		{"http://hooks.example.com/secret-token", "not https"},
		{"https://127.0.0.1:1/secret-token", "did not answer"},
	} {
		write(c.url)
		err := postWebhook(context.Background(), file, n)
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "secret-token") {
			t.Errorf("%s: %v", c.url, err)
		}
	}
	if err := postWebhook(context.Background(), filepath.Join(dir, "none"), n); err == nil {
		t.Error("no file")
	}
}

func TestHealthNotificationRetainsReason(t *testing.T) {
	e := Engine{Config: Config{Repo: "me/infra"}}
	rec := DirHealth{Dir: "infra", State: "degraded", Notified: "ok", Summary: "degraded: guard warns…", Reasons: "EXAMPLE-01 guard: " + strings.Repeat("x", 150) + " zero resources requested"}
	n := e.notification(rec)
	if n.Summary != rec.Summary || n.Text != n.Content || !strings.Contains(n.Text, "ok -> degraded") || !strings.Contains(n.Text, "zero resources requested") {
		t.Errorf("notification: %+v", n)
	}
	rec.Reasons += strings.Repeat("例", 2000)
	if text := e.notification(rec).Content; len([]rune(text)) != 1900 || !strings.HasSuffix(text, "…") {
		t.Errorf("long message length %d", len([]rune(text)))
	}
}

func TestClippedHealthKeepsWorstBeforeReasonAndTextLimits(t *testing.T) {
	r := health.Report{State: health.Unhealthy, Counts: health.Counts{Unhealthy: 1, Degraded: 22}}
	for range 22 {
		r.Entries = append(r.Entries, health.Entry{Subject: "A", State: health.Degraded, Reasons: []health.Reason{{Code: "WARN", Message: strings.Repeat("w", 150)}}})
	}
	rec := DirHealth{State: "unhealthy", Reasons: reasonLines(r)}
	r.Entries = append(r.Entries, health.Entry{Subject: "Z", Name: "fatal", State: health.Unhealthy, Reasons: []health.Reason{{Code: "DOWN", Message: strings.Repeat("f", 160) + " failure detail"}}})
	rec.Summary = health.Summary(r, 140)
	var e Engine
	if text := e.notification(rec).Content; !strings.Contains(text, "fatal") {
		t.Fatalf("old records lost summary: %q", text)
	}
	rec.Reasons = reasonLines(r)
	n := e.notification(rec)
	if len(n.Reasons) != 20 || n.Reasons[0].Code != "DOWN" || !strings.Contains(n.Text, "failure detail") || len([]rune(n.Text)) > 1900 {
		t.Fatalf("lost most severe diagnosis: %s", n.Text)
	}
}
