package gitops

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/api"
	"github.com/ieyoukan/mamela/internal/caps/capset"
	"github.com/ieyoukan/mamela/internal/gitops/fakegithub"
)

// The capabilities of the example declaration at each revision (names are examples).
var exampleCaps = map[string][]string{
	"v1": {"resource NodeK3sExisting k3s-server-1/k3s (mamelet)", "operation NodeK3sExisting k3s-server-1/k3s: k3s.upgrade-existing"},
	"v2": {"resource NodeK3sExisting k3s-server-1/k3s (mamelet)", "resource NodeK3sExistingLinks k3s-server-1/k3s-links (mamelet)",
		"resource NodeK3sExistingLinks k3s-server-2/k3s-links (mamelet)",
		"operation NodeK3sExisting k3s-server-1/k3s: k3s.upgrade-existing",
		"operation NodeK3sExistingLinks k3s-server-1/k3s-links: k3s.links-existing",
		"operation NodeK3sExistingLinks k3s-server-2/k3s-links: k3s.links-existing"},
	"v4": {"resource NodeK3sExisting k3s-server-1/k3s (mamelet)"},
}

func capsFixture(t *testing.T, push bool) (*fixture, *[]string, *[]CapsNotification) {
	t.Helper()
	f := newFixture(t)
	if push {
		f.e.Config.Sync = SyncPush
	}
	f.m.capsOf = func(rev string) []string {
		if rev == "v3" {
			rev = "v2" // another declaration that can do the same
		}
		return slices.Clone(exampleCaps[rev])
	}
	var logs []string
	f.e.Logf = func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
	var sent []CapsNotification
	f.e.NotifyCapabilities = func(_ context.Context, n CapsNotification) error { sent = append(sent, n); return nil }
	return f, &logs, &sent
}

// capsStatuses are the statuses of a commit in the capabilities' context.
func (f *fixture) capsStatuses(sha string) []fakegithub.Status {
	var out []fakegithub.Status
	for _, s := range f.gh.Statuses(sha) {
		if s.Context == capsContext("infra") {
			out = append(out, s)
		}
	}
	return out
}

func logged(logs []string, code string) int {
	n := 0
	for _, l := range logs {
		if strings.Contains(l, code) {
			n++
		}
	}
	return n
}

// A head's capabilities are compared with the last applied head's: shown in a status of their own
// (always success), logged once, posted to the webhook when they expanded; a push still approves
// (capability_expansion is "push" by default).
func TestCapabilitiesAreAnnounced(t *testing.T) {
	f, logs, sent := capsFixture(t, true)
	h1 := f.push("v1", "alice")
	f.once()
	if s := f.capsStatuses(h1); len(s) != 1 || s[0].State != "success" || s[0].Description != "2 capabilities; no applied head to compare with yet" {
		t.Fatalf("the first head: %+v", s)
	}
	if len(f.m.applied) != 1 || len(*sent) != 0 {
		t.Fatalf("applied %v, notified %v", f.m.applied, *sent)
	}

	h2 := f.push("v2", "alice")
	f.once()
	s := f.capsStatuses(h2)
	want := "+2 k3s.links-existing (k3s-server-1..) since " + short(h1)
	if len(s) != 1 || s[0].State != "success" || s[0].Description != want {
		t.Fatalf("the expanded head: %+v, want %q", s, want)
	}
	if len(*sent) != 1 || (*sent)[0].Event != "capabilities" || (*sent)[0].Commit != h2 || (*sent)[0].Base != h1 ||
		len((*sent)[0].Added) != 4 || len((*sent)[0].Removed) != 0 || !strings.Contains((*sent)[0].Text, "declared capabilities vs "+short(h1)) {
		t.Fatalf("the notification: %+v", *sent)
	}
	if logged(*logs, CodeCapsChanged) != 1 || len(f.m.applied) != 2 {
		t.Fatalf("logged %d times, applied %v", logged(*logs, CodeCapsChanged), f.m.applied)
	}

	// Another declaration that can do the same: unchanged, nothing posted.
	h3 := f.push("v3", "alice")
	f.once()
	if s := f.capsStatuses(h3); len(s) != 1 || s[0].Description != "unchanged since "+short(h2) {
		t.Fatalf("the same capabilities: %+v", s)
	}
	// Narrowed: shown, not posted (nothing more can be done).
	h4 := f.push("v4", "alice")
	f.once()
	if s := f.capsStatuses(h4); len(s) != 1 || !strings.HasPrefix(s[0].Description, "-1 k3s.upgrade-existing") && !strings.HasPrefix(s[0].Description, "-2 k3s.links-existing") {
		t.Fatalf("narrowed: %+v", s)
	}
	f.once()
	f.once()
	if len(*sent) != 1 || logged(*logs, CodeCapsChanged) != 2 || len(f.capsStatuses(h4)) != 1 {
		t.Fatalf("said again: %d notifications, %d log lines, %+v", len(*sent), logged(*logs, CodeCapsChanged), f.capsStatuses(h4))
	}
}

// With capability_expansion = "host", a push does not approve a plan that can do more than the last
// applied head (nor one whose capabilities are not known): it is approved on the host, then applied.
func TestCapabilityExpansionNeedsTheHost(t *testing.T) {
	f, logs, _ := capsFixture(t, true)
	f.e.Config.CapabilityExpansion = ExpansionHost
	h1 := f.push("v1", "alice")
	f.once()
	if len(f.m.applied) != 0 || !strings.HasPrefix(f.lastStatus(h1).Description, CodeCapsExpanded) && !slices.ContainsFunc(f.gh.Statuses(h1), func(s fakegithub.Status) bool {
		return s.Context == statusContext("infra") && strings.HasPrefix(s.Description, CodeCapsExpanded+": more capabilities; on the host: mamela approve sha256:")
	}) {
		t.Fatalf("no baseline yet: applied %v, statuses %+v", f.m.applied, f.gh.Statuses(h1))
	}
	// The person on the host approves it: the next poll applies it, and it is the baseline.
	for d := range f.m.plans {
		f.m.approved[d] = true
	}
	f.once()
	if len(f.m.applied) != 1 {
		t.Fatalf("approved on the host: applied %v", f.m.applied)
	}

	// The same capabilities (another declaration): the push approves it.
	f.push("v3", "alice") // v3 can do what v2 can: more than v1
	f.once()
	if len(f.m.applied) != 1 || logged(*logs, CodeCapsExpanded) != 2 {
		t.Fatalf("expanded: applied %v, %d refusals logged", f.m.applied, logged(*logs, CodeCapsExpanded))
	}
	for d := range f.m.plans {
		f.m.approved[d] = true
	}
	f.once()
	if len(f.m.applied) != 2 {
		t.Fatalf("approved on the host: %v", f.m.applied)
	}
	f.push("v2", "alice") // what v3 could do: no more
	f.once()
	if len(f.m.applied) != 3 || f.m.world != "v2" {
		t.Fatalf("no expansion: applied %v", f.m.applied)
	}
	f.push("v4", "alice") // narrowed
	f.once()
	if len(f.m.applied) != 4 {
		t.Fatalf("narrowed: applied %v", f.m.applied)
	}

	// An API that says nothing of capabilities: not approved by a push, and said once.
	f.m.capsOf = nil
	f.push("v1", "alice")
	f.once()
	f.push("v2", "alice")
	f.once()
	if len(f.m.applied) != 4 || logged(*logs, CodeCapsUnknown) != 1 {
		t.Fatalf("unknown capabilities: applied %v, %d lines of %s", f.m.applied, logged(*logs, CodeCapsUnknown), CodeCapsUnknown)
	}
}

// Without the option, an API that says nothing of capabilities changes nothing (and says nothing).
func TestCapabilitiesOfAnOlderAPI(t *testing.T) {
	f, logs, sent := capsFixture(t, true)
	f.m.capsOf = nil
	h := f.push("v1", "alice")
	f.once()
	if len(f.m.applied) != 1 || len(f.capsStatuses(h)) != 0 || len(*sent) != 0 || logged(*logs, "MAM-GIT-07") != 0 {
		t.Fatalf("applied %v, statuses %+v, notified %v, logs %v", f.m.applied, f.capsStatuses(h), *sent, *logs)
	}
}

// A post that fails is tried again at later polls, a minute apart, five times; then given up, once.
func TestCapabilityNotificationRetries(t *testing.T) {
	f, logs, _ := capsFixture(t, true)
	attempts := 0
	f.e.NotifyCapabilities = func(context.Context, CapsNotification) error {
		attempts++
		return errors.New("the webhook answered 502")
	}
	f.push("v1", "alice")
	f.once()
	f.push("v2", "alice")
	f.once()
	if attempts != 1 {
		t.Fatalf("%d attempts", attempts)
	}
	ctx := context.Background()
	f.e.notifyCaps(ctx) // within the minute: not again
	if attempts != 1 {
		t.Fatalf("tried again at once: %d", attempts)
	}
	for range 10 {
		rec, _, err := f.e.Store.Caps(ctx, "me/infra", "infra")
		if err != nil {
			t.Fatal(err)
		}
		rec.NotifyMs -= (2 * time.Minute).Milliseconds()
		f.e.Store.SetCaps(ctx, "me/infra", rec)
		f.e.notifyCaps(ctx)
	}
	if attempts != maxCapsNotifyAttempts || logged(*logs, "gave up after 5 attempts") != 1 || logged(*logs, CodeCapsNotify) != maxCapsNotifyAttempts {
		t.Fatalf("%d attempts; logs %v", attempts, *logs)
	}
}

// A pull request's plan says how its capabilities differ from the last applied head's.
func TestPlanCommentSaysTheCapabilities(t *testing.T) {
	f, _, _ := capsFixture(t, false)
	f.gh.Open(fakegithub.PR{Number: 1, Author: "alice", Base: "main", HeadSHA: f.commit("v1")})
	f.once()
	if !f.said(1, "Capabilities (ADR 0021): 2; no applied head of `infra` to compare them with yet") {
		t.Fatalf("%+v", f.gh.Comments(1))
	}
	f.gh.Say(1, "bob", "/mamela approve "+f.lastPlan(1))
	f.gh.Merge(1, f.commit("v1"))
	f.once()
	if len(f.m.applied) != 1 {
		t.Fatalf("applied %v", f.m.applied)
	}
	f.gh.Open(fakegithub.PR{Number: 2, Author: "alice", Base: "main", HeadSHA: f.commit("v2")})
	f.once()
	if !f.said(2, "```diff\n+ resource NodeK3sExistingLinks k3s-server-1/k3s-links (mamelet)") || !f.said(2, "+ operation NodeK3sExistingLinks k3s-server-2/k3s-links: k3s.links-existing") {
		t.Fatalf("%+v", f.gh.Comments(2))
	}
}

func TestCapabilityExpansionConfig(t *testing.T) {
	c := Config{Repo: "me/infra", Branch: "main", Dirs: []string{"infra"}, TokenFile: "x", Authors: []string{"alice"}, Approvers: []string{"bob"},
		MamelaSocket: "x", StateDB: "x"}
	for value, ok := range map[string]bool{"": true, "push": true, "host": false, "never": false} {
		c.CapabilityExpansion = value
		if err := c.Check(); (err == nil) != ok {
			t.Errorf("%q with sync = approval: %v", value, err)
		}
	}
	c.Sync, c.CapabilityExpansion = SyncPush, ExpansionHost
	if err := c.Check(); err != nil || !c.ExpansionNeedsHost() {
		t.Errorf("host with sync = push: %v", err)
	}
}

// A plan with no changes can still declare more capabilities. The baseline
// stays put until an apply, even if the declaration remains in sync for days.
func TestExpansionInSyncUsesSavedBaseline(t *testing.T) {
	f, _, sent := capsFixture(t, true)
	f.e.Config.CapabilityExpansion = ExpansionHost
	f.m.capsOf = func(rev string) []string {
		if rev == "v1" {
			return []string{"operation Guest demo: shutdown", "permission Guest demo: set: example Edit on /pool"}
		}
		return []string{"permission Guest demo: set: example Edit on /demo", "permission Guest demo: set: example Port on /demo", "order update: one at a time"}
	}
	f.m.world = "v1"
	base := f.push("v1", "alice")
	f.once()
	f.m.world = "v2"
	sha := f.push("v2", "alice")
	f.once()
	f.once()
	if len(*sent) != 1 || len(f.m.applied) != 0 || len(f.m.approved) != 0 {
		t.Fatalf("notifications %v, applied %v, approved %v", *sent, f.m.applied, f.m.approved)
	}
	n := (*sent)[0]
	for _, s := range []string{short(base), short(sha), "in sync", "No changes planned", "permission +2/-1", "operation +0/-1", "order +1/-0", "host approval", "mamelacd caps"} {
		if !strings.Contains(n.Content, s) {
			t.Errorf("missing %q in %q", s, n.Content)
		}
	}
	if n.Text != n.Content || len(n.Added) != 3 || len(n.Removed) != 2 {
		t.Fatalf("unexpected webhook: %+v", n)
	}
	var diff strings.Builder
	if err := ShowCapabilities(t.Context(), f.e.Config, "infra", &diff); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{sha, base, "+ permission Guest demo: set: example Port on /demo", "- permission Guest demo: set: example Edit on /pool", "- operation Guest demo: shutdown"} {
		if !strings.Contains(diff.String(), s) {
			t.Errorf("missing %q in %q", s, diff.String())
		}
	}
}

func TestCapsMessagePlanStates(t *testing.T) {
	e := Engine{Config: Config{Sync: SyncPush}}
	for _, tc := range []struct {
		p             api.Planned
		state, policy string
	}{
		{api.Planned{Changes: 1}, "pending", "trusted push"},
		{api.Planned{Changes: 1, Removals: 1}, "pending", "host approval"},
		{api.Planned{Changes: 1, Blocked: 1}, "blocked", "1 blocked"},
		{api.Planned{Removals: 1, Blocked: 1}, "blocked", "Resolve the block"},
		{api.Planned{Removals: 1, Held: 1}, "held", "Observe-only"},
		{api.Planned{Waiting: 1}, "waiting", "1 waiting"},
		{api.Planned{Held: 1}, "held", "1 held"},
	} {
		msg := e.capsMessage(CapsNotification{}, tc.p, capset.Diff{Added: []capset.Item{capset.ItemOf("permission observing: example Read")}})
		if tc.p.Removals > 0 && tc.p.Changes == 0 && (strings.Contains(msg, "host approval") || !strings.Contains(msg, "Deletion entries across all states 1")) {
			t.Error(msg)
		}
		if strings.Contains(msg, "in sync") || !strings.Contains(msg, tc.state) || !strings.Contains(msg, tc.policy) {
			t.Error(msg)
		}
	}
}
