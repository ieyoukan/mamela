package gitops

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ieyoukan/mamela/internal/api"
	"github.com/ieyoukan/mamela/internal/health"
)

// Health monitoring (ADR 0020). At the health interval, and after each apply, mamelacd asks the
// Control Plane's API how the resources of each declaration at the head are doing, and
//
//   - sets a commit status of its own on the head, "mamela/health: <dir>" (success when ok or
//     unknown, failure when degraded or unhealthy), apart from the deployment's "mamela/<dir>";
//   - logs a change of state once (ok -> unhealthy, and back), not every check;
//   - records the state and since when (`mamelacd status` shows them);
//   - posts a change of state to a webhook, when notify_webhook_file says one: once the new state has
//     lasted notify_settle (unhealthy at once), at most one per declaration every notifyGap, and a
//     failed post is tried again at later polls, a bounded number of times.
//
// Health decides nothing: no plan is approved, held or applied by it. A check that cannot be made
// (the API does not answer, or is older) is logged and leaves everything else as it is.

// Codes of mamelacd's health monitoring (docs/reason-codes.md).
const (
	CodeHealthCheck  = health.CodeCheckFailed     // the check could not be made
	CodeHealthOldAPI = health.CodeAPIWithoutCheck // the Control Plane's API has no health
	CodeNotify       = "MAM-GIT-0601"             // a notification could not be posted
)

// HealthChecker is the part of the Control Plane's API that says how a declaration is doing
// (api.Client). A Mamela without it is not monitored.
type HealthChecker interface {
	Health(ctx context.Context, tree, dir string) (health.Report, error)
}

// healthContext is the commit status of a declaration's health: apart from its deployment's.
func healthContext(dir string) string { return "mamela/health: " + dir }

// notifyGap is the least time between two notifications of one declaration: a health that flaps
// is told at most this often (the state it has then).
const notifyGap = 5 * time.Minute

// maxNotifyAttempts bounds the posts of one change that fail; notifyRetry is the wait after each.
const (
	maxNotifyAttempts = 5
	notifyRetry       = time.Minute
)

// Notification is what a webhook is sent when a declaration's health changes.
type Notification struct {
	// Content (Discord) and Text (Slack) are the same line, for a person.
	Content  string          `json:"content"`
	Text     string          `json:"text"`
	Repo     string          `json:"repo"`
	Dir      string          `json:"dir"`
	Commit   string          `json:"commit"`
	State    string          `json:"state"`
	Previous string          `json:"previous,omitempty"`
	Since    string          `json:"since"`
	Summary  string          `json:"summary"`
	Reasons  []health.Reason `json:"reasons,omitempty"`
}

// checkHealth checks, for each declaration whose head was brought about this poll and is due, how
// it is doing; then posts the notifications that are due. Errors are logged here: health never
// fails a poll.
func (e *Engine) checkHealth(ctx context.Context, head string) {
	every := e.Config.HealthIntervalOrDefault()
	checker, ok := e.Mamela.(HealthChecker)
	if every <= 0 || !ok || e.noHealth {
		return
	}
	for _, d := range e.Config.Dirs {
		if err := e.checkDir(ctx, checker, head, d, every); err != nil {
			if errors.Is(err, api.ErrNoHealth) {
				e.noHealth = true
				e.logf("mamelacd: %v; health is not monitored until mamela is updated and mamelacd restarted", err)
				return
			}
			if ctx.Err() != nil || fatal(err) {
				return
			}
		}
	}
	e.notifyAll(ctx)
}

// checkDir checks the health of one declaration at the head, if it is due.
func (e *Engine) checkDir(ctx context.Context, checker HealthChecker, head, dir string, every time.Duration) error {
	h, known, err := e.Store.Head(ctx, e.Config.Repo, dir)
	if err != nil || !known || h.SHA != head {
		return err
	}
	switch h.State {
	case HeadUntrusted, HeadError, HeadEvalRetry:
		return nil // not evaluated (and an untrusted head is never evaluated)
	}
	rec, had, err := e.Store.Health(ctx, e.Config.Repo, dir)
	if err != nil {
		return err
	}
	now := e.Store.Now()
	due := !had || rec.SHA != head || e.healthDue[dir] || now.UnixMilli()-rec.CheckedMs >= every.Milliseconds()
	if !due {
		return nil
	}
	delete(e.healthDue, dir)
	tree, err := e.tree(ctx, head)
	var r health.Report
	if err == nil {
		r, err = checker.Health(ctx, tree, dir)
	}
	if err != nil {
		if errors.Is(err, api.ErrNoHealth) || fatal(err) {
			return err
		}
		why := failureSummary(health.Redact(err.Error()), 200)
		if !had || rec.Error != why {
			e.logf("mamelacd: %s: the health of %s could not be checked: %s (tried again in %s)", CodeHealthCheck, dir, why, every)
		}
		if !had {
			rec = DirHealth{Dir: dir, State: string(health.Unknown), SinceMs: now.UnixMilli(), SHA: head}
		}
		rec.Error, rec.CheckedMs = why, now.UnixMilli()
		return e.Store.SetHealth(ctx, e.Config.Repo, rec)
	}
	return e.recordHealth(ctx, rec, had, head, dir, r)
}

// recordHealth records a check: a change of state is logged once and resets the notification's
// attempts; the commit status is posted when it says something new or the head moved.
func (e *Engine) recordHealth(ctx context.Context, rec DirHealth, had bool, head, dir string, r health.Report) error {
	now := e.Store.Now().UnixMilli()
	state := string(r.State)
	summary := health.Summary(r, 140)
	switch {
	case !had:
		rec = DirHealth{Dir: dir, State: state, SinceMs: now}
		if r.State == health.OK || r.State == health.Unknown {
			rec.Notified = state // a healthy start is no news
		}
		e.logf("mamelacd: health of %s: %s (first check): %s", dir, state, summary)
	case rec.State != state:
		e.logf("mamelacd: health of %s: %s -> %s after %s: %s", dir, rec.State, state,
			(time.Duration(now-rec.SinceMs) * time.Millisecond).Round(time.Second), summary)
		rec.State, rec.SinceMs, rec.NotifyAttempts, rec.NotifyMs = state, now, 0, 0
	case rec.Error != "":
		e.logf("mamelacd: the health of %s is checked again (%s)", dir, state)
	}
	rec.CheckedMs, rec.SHA, rec.Summary, rec.Error = now, head, summary, ""
	rec.Reasons = reasonLines(r)
	// Deduplicate by what was published. A varying measurement can stay
	// visible locally without turning every observation into a public post.
	description := summary
	if e.Config.HealthStatus == "state" {
		switch r.State {
		case health.OK, health.Unknown, health.Degraded, health.Unhealthy:
			description = state
		default:
			description = string(health.Unknown)
		}
	}
	if rec.StatusSHA != head || rec.StatusDesc != description {
		if err := e.GitHub.Status(ctx, head, statusOfHealth(r.State), healthContext(dir), description); err != nil {
			e.logf("mamelacd: the health status of %s at %s: %v", dir, short(head), err)
			if fatal(err) {
				e.Store.SetHealth(ctx, e.Config.Repo, rec)
				return err
			}
		} else {
			rec.StatusSHA, rec.StatusDesc = head, description
		}
	}
	return e.Store.SetHealth(ctx, e.Config.Repo, rec)
}

// statusOfHealth is the commit status of a health: a failure only when something is wrong.
func statusOfHealth(s health.State) string {
	if s == health.Degraded || s == health.Unhealthy {
		return "failure"
	}
	return "success"
}

// reasonLines are the reasons of what is not ok, one per line (at most 20), for status and the webhook.
func reasonLines(r health.Report) string {
	var lines []string
	// Subject order alone could exhaust the limit on warnings before the
	// first unhealthy subject, hiding the reason behind the summary.
	for _, state := range []health.State{health.Unhealthy, health.Degraded} {
		for _, e := range r.Entries {
			if e.State != state {
				continue
			}
			for _, reason := range e.Reasons {
				if len(lines) == 20 {
					return strings.Join(append(lines, "..."), "\n")
				}
				lines = append(lines, reason.Code+" "+e.Subject+": "+reason.Message)
			}
		}
	}
	return strings.Join(lines, "\n")
}

// notifyAll posts the changes of health that are not told yet: one per declaration, the state it has
// now, once it has settled, not within notifyGap of the last, and a failed post again after notifyRetry, at most
// maxNotifyAttempts times. Without a webhook, a change is only logged and in the status.
func (e *Engine) notifyAll(ctx context.Context) {
	recs, err := e.Store.Healths(ctx, e.Config.Repo)
	if err != nil {
		e.logf("mamelacd: reading the health records: %v", err)
		return
	}
	now := e.Store.Now().UnixMilli()
	for _, rec := range recs {
		if rec.Notified == rec.State || rec.NotifyAttempts >= maxNotifyAttempts {
			continue
		}
		if e.Config.NotifyWebhookFile == "" {
			rec.Notified, rec.NotifiedMs = rec.State, now
			e.Store.SetHealth(ctx, e.Config.Repo, rec)
			continue
		}
		if now-rec.NotifiedMs < notifyGap.Milliseconds() || rec.NotifyAttempts > 0 && now-rec.NotifyMs < notifyRetry.Milliseconds() {
			continue
		}
		if !settled(rec, now, e.Config.NotifySettleOrDefault()) {
			continue
		}
		n := e.notification(rec)
		err := e.notify(ctx, n)
		if err == nil {
			e.logf("mamelacd: health of %s notified: %s", rec.Dir, rec.State)
			rec.Notified, rec.NotifiedMs, rec.NotifyAttempts, rec.NotifyMs = rec.State, now, 0, now
		} else {
			rec.NotifyAttempts, rec.NotifyMs = rec.NotifyAttempts+1, now
			if rec.NotifyAttempts >= maxNotifyAttempts {
				e.logf("mamelacd: %s: the change of the health of %s to %s could not be notified (%v); gave up after %d attempts (the status and this log have it)", CodeNotify, rec.Dir, rec.State, err, rec.NotifyAttempts)
			} else {
				e.logf("mamelacd: %s: the change of the health of %s to %s could not be notified (%v): trying again in %s", CodeNotify, rec.Dir, rec.State, err, notifyRetry)
			}
		}
		if err := e.Store.SetHealth(ctx, e.Config.Repo, rec); err != nil {
			e.logf("mamelacd: recording the notification of %s: %v", rec.Dir, err)
		}
	}
}

// settled says whether a state has lasted long enough to be notified: unhealthy at once, any
// other after settle. A state that turns back to the one notified before it settles is not told.
func settled(rec DirHealth, now int64, settle time.Duration) bool {
	return rec.State == string(health.Unhealthy) || now-rec.SinceMs >= settle.Milliseconds()
}

func (e *Engine) notification(rec DirHealth) Notification {
	var reasons []health.Reason
	for _, line := range strings.Split(rec.Reasons, "\n") {
		if code, msg, ok := strings.Cut(line, " "); ok {
			reasons = append(reasons, health.Reason{Code: code, Message: msg})
		}
	}
	prev := rec.Notified
	text := fmt.Sprintf("Mamela %s %s: %s", e.Config.Repo, rec.Dir, rec.Summary)
	if prev != "" {
		text = fmt.Sprintf("Mamela %s %s: %s -> %s", e.Config.Repo, rec.Dir, prev, rec.Summary)
	}
	// The GitHub summary has only 140 characters. Retain the diagnostic
	// from the same, already redacted report when the summary was cut off.
	if strings.Contains(rec.Summary, "…") && len(reasons) > 0 {
		// Keep the leading summary for possibly mixed reports. Older
		// daemons saved reasons in subject order, sometimes omitting
		// the most severe one before the twenty-entry cutoff.
		if rec.State == string(health.Degraded) || len(reasons) == 1 {
			text = fmt.Sprintf("Mamela %s %s · health ", e.Config.Repo, rec.Dir)
			if prev != "" {
				text += prev + " -> "
			}
			text += rec.State
		}
		for _, r := range reasons {
			text += "\n" + r.Code + " " + r.Message
		}
	}
	text = boundedNotification(text)
	return Notification{Content: text, Text: text, Repo: e.Config.Repo, Dir: rec.Dir, Commit: rec.SHA, State: rec.State, Previous: prev,
		Since: time.UnixMilli(rec.SinceMs).UTC().Format(time.RFC3339), Summary: rec.Summary, Reasons: reasons}
}

func boundedNotification(text string) string {
	if r := []rune(text); len(r) > 1900 {
		return string(r[:1899]) + "…"
	}
	return text
}

// notify posts a notification: with Engine.Notify when set (tests), else to the webhook.
func (e *Engine) notify(ctx context.Context, n Notification) error {
	if e.Notify != nil {
		return e.Notify(ctx, n)
	}
	return postWebhook(ctx, e.Config.NotifyWebhookFile, n)
}

// webhookTimeout bounds one post.
const webhookTimeout = 10 * time.Second

// postWebhook posts n (a Notification, a CapsNotification) to the URL in file, read at each post (so it can be replaced without a
// restart). The URL is a secret: no error says it. Only https, or http to the loopback; no redirect.
func postWebhook(ctx context.Context, file string, n any) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("notify_webhook_file: %w", err)
	}
	raw := strings.TrimSpace(string(b))
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("notify_webhook_file %s does not hold a URL", file)
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname())) {
		return fmt.Errorf("the webhook in %s is not https (only https, or http to the loopback, is posted to)", file)
	}
	body, err := json.Marshal(n, json.Deterministic(true))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, webhookTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", raw, bytes.NewReader(body))
	if err != nil {
		return errors.New("the webhook's URL cannot be used")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "mamelacd")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the URL
		}
		return fmt.Errorf("the webhook did not answer: %s", health.Redact(err.Error()))
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("the webhook answered %d", resp.StatusCode)
	}
	return nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
