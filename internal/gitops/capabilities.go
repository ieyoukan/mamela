package gitops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"strings"

	"github.com/ieyoukan/mamela/internal/api"
	"github.com/ieyoukan/mamela/internal/caps/capset"
)

// Capabilities (ADR 0021). The Control Plane's API returns, with each plan, what the declaration
// can do (the lines of a mamela.caps), computed from the tree it evaluated: mamelacd trusts no file
// of the repository for them. For each declaration mamelacd keeps a baseline, the capabilities of
// the head last applied (or found in sync and able to do no more), and when the head's differ:
//
//   - logs it once (MAM-GIT-0701);
//   - sets a commit status of its own on the head, "mamela/capabilities: <dir>", always success
//     (it tells, it decides nothing): "+4 k3s.links-existing (k3s-server-1..) since <sha>";
//   - when they expanded, posts them to notify_webhook_file (MAM-GIT-0704 when that fails, tried
//     again at later polls, a bounded number of times);
//   - says the difference in the plan's comment on a pull request.
//
// With capability_expansion = "host" (and sync = "push"), a push does not approve a plan of the
// head whose capabilities expanded, nor one whose capabilities are not known (an older API, or no
// baseline yet): a person approves it on the Control Plane's host (MAM-GIT-0702).

// Codes of mamelacd's capabilities (docs/reason-codes.md).
const (
	CodeCapsChanged  = "MAM-GIT-0701" // the head's capabilities differ from the baseline's
	CodeCapsExpanded = "MAM-GIT-0702" // a push does not approve a plan whose capabilities expanded
	CodeCapsUnknown  = "MAM-GIT-0703" // the Control Plane's API says nothing of capabilities
	CodeCapsRead     = "MAM-GIT-0705" // a saved head plan and baseline could not be compared
	CodeCapsNotify   = "MAM-GIT-0704" // an expansion could not be posted to the webhook
)

// capsContext is the commit status of a declaration's capabilities: apart from its deployment's
// and its health's.
func capsContext(dir string) string { return "mamela/capabilities: " + dir }

// CapsNotification is what a webhook is sent when the capabilities of a declaration at the head
// expanded.
type CapsNotification struct {
	Event string `json:"event"` // "capabilities"
	// Content (Discord) and Text (Slack) are the same line, for a person.
	Content string   `json:"content"`
	Text    string   `json:"text"`
	Repo    string   `json:"repo"`
	Dir     string   `json:"dir"`
	Commit  string   `json:"commit"`
	Base    string   `json:"base"` // the head the baseline is of
	Summary string   `json:"summary"`
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
}

// capsView is a plan's capabilities against the declaration's baseline.
type capsView struct {
	known   bool // the API said them
	baseSHA string
	diff    capset.Diff
}

// expanded: the plan can do what the baseline could not, or that is not known.
func (v capsView) expanded() bool { return !v.known || v.baseSHA == "" || len(v.diff.Added) > 0 }

func viewOf(rec DirCaps, lines []string) capsView {
	v := capsView{known: lines != nil, baseSHA: rec.BaseSHA}
	if v.known && v.baseSHA != "" {
		v.diff = capset.Compare(capset.SetOfLines(rec.Base), capset.SetOfLines(lines))
	}
	return v
}

// capabilities looks at the capabilities of a plan of the head: it announces a difference with the
// baseline, and moves the baseline to a head found in sync that can do no more.
func (h *headSync) capabilities(ctx context.Context, p api.Planned) error {
	e := h.e
	if p.Capabilities == nil {
		h.caps = capsView{}
		// Said once, where it matters: a push then approves nothing (an API and a mamelacd of one
		// release say capabilities; an older API only during an update).
		if !e.warnedNoCaps && e.Config.ExpansionNeedsHost() {
			e.warnedNoCaps = true
			e.logf("mamelacd: %s: the Control Plane's API says nothing of capabilities (it is older than ADR 0021): with capability_expansion = \"host\" a push approves no plan until mamela on the Control Plane is updated", CodeCapsUnknown)
		}
		return nil
	}
	rec, _, err := e.Store.Caps(ctx, e.Config.Repo, h.dir)
	if err != nil {
		return err
	}
	h.caps = viewOf(rec, p.Capabilities)
	if err := e.announceCaps(ctx, &rec, h.caps, h.sha, h.dir, p); err != nil {
		return err
	}
	if headState(p) == HeadInSync && (h.caps.baseSHA == "" || len(h.caps.diff.Added) == 0) {
		// In sync, and it can do no more than what was applied: it is what runs, the new baseline
		// (the first one comes so too).
		rec.BaseSHA, rec.Base = h.sha, p.Capabilities
	}
	return e.Store.SetCaps(ctx, e.Config.Repo, rec)
}

// capsApplied moves the baseline of a declaration to a head whose plan was applied.
func (e *Engine) capsApplied(ctx context.Context, dir, sha string, p Plan) error {
	if !p.CapsKnown {
		return nil
	}
	rec, _, err := e.Store.Caps(ctx, e.Config.Repo, dir)
	if err != nil {
		return err
	}
	rec.BaseSHA, rec.Base = sha, p.Capabilities
	return e.Store.SetCaps(ctx, e.Config.Repo, rec)
}

// announceCaps says, once per head and capabilities, how they differ from the baseline: the log,
// the commit status, and the webhook when they expanded.
func (e *Engine) announceCaps(ctx context.Context, rec *DirCaps, v capsView, sha, dir string, p api.Planned) error {
	lines := p.Capabilities
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	key := sha + " " + hex.EncodeToString(sum[:8])
	if rec.Seen == key {
		return nil
	}
	var desc string
	switch {
	case v.baseSHA == "":
		desc = fmt.Sprintf("%d capabilities; no applied head to compare with yet", len(lines))
		e.logf("mamelacd: %s at %s: %d capabilities (the first seen: nothing applied to compare them with)", dir, short(sha), len(lines))
	case v.diff.Empty():
		desc = "unchanged since " + short(v.baseSHA)
	default:
		since := " since " + short(v.baseSHA)
		desc = capset.Summary(v.diff, 140-len(since)) + since
		e.logf("mamelacd: %s: %s at %s can do what %s could not, or no longer: %s\n%s", CodeCapsChanged, dir, short(sha), short(v.baseSHA), desc, diffLines(v.diff, 40))
	}
	if err := e.GitHub.Status(ctx, sha, "success", capsContext(dir), desc); err != nil {
		e.logf("mamelacd: the capabilities status of %s at %s: %v", dir, short(sha), err)
		if fatal(err) {
			return err
		}
		return nil // said again at the next poll
	}
	rec.Seen = key
	if len(v.diff.Added) > 0 {
		n := CapsNotification{Event: "capabilities", Repo: e.Config.Repo, Dir: dir, Commit: sha, Base: v.baseSHA, Summary: desc,
			Added: itemLines(v.diff.Added), Removed: itemLines(v.diff.Removed)}
		text := e.capsMessage(n, p, v.diff)
		n.Content, n.Text = text, text
		body, err := json.Marshal(n, json.Deterministic(true))
		if err != nil {
			return err
		}
		rec.NotifyBody, rec.NotifyAttempts, rec.NotifyMs = string(body), 0, 0
	}
	return nil
}

// capsMessage describes the saved plan at the time of comparison. Its
// delivery (or retry) can be later than an approval or an apply.
func (e *Engine) capsMessage(n CapsNotification, p api.Planned, d capset.Diff) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Mamela %s %s at %s · declared capabilities vs %s\n", n.Repo, n.Dir, short(n.Commit), short(n.Base))
	// The short commit status favors operation names. Also count permission
	// and order lines even when the same side has operation changes.
	group := func(items []capset.Item) map[capset.Section][]capset.Item {
		groups := make(map[capset.Section][]capset.Item)
		for _, it := range items {
			groups[it.Section] = append(groups[it.Section], it)
		}
		return groups
	}
	added, removed := group(d.Added), group(d.Removed)
	var counts []string
	for _, section := range capset.Sections {
		add, remove := len(added[section]), len(removed[section])
		if add+remove > 0 {
			counts = append(counts, fmt.Sprintf("%s +%d/-%d", section, add, remove))
		}
	}
	b.WriteString(strings.Join(counts, ", ") + ". This notice grants no access.\n")
	ops := capset.Diff{Added: added[capset.Operation], Removed: removed[capset.Operation]}
	if !ops.Empty() {
		b.WriteString("Operation entries · " + capset.Summary(ops, 240) + "\n")
	}
	if headState(p) == HeadInSync {
		b.WriteString("Plan was in sync. No changes planned.")
	} else {
		fmt.Fprintf(&b, "Plan at evaluation (%s) · %d changes, %d blocked, %d waiting, %d held. Deletion entries across all states %d.", headState(p), p.Changes, p.Blocked, p.Waiting, p.Held, p.Removals)
	}
	switch {
	case p.Blocked > 0:
		b.WriteString(" Resolve the block before approval.")
	case p.Changes == 0 && p.Held > 0:
		b.WriteString(" Observe-only entries remain on hold.")
	case p.Changes == 0 && p.Waiting > 0:
		b.WriteString(" Waiting for observations or dependencies.")
	case p.Removals > 0:
		b.WriteString(" Deletions require host approval.")
	case p.HostOnly > 0:
		b.WriteString(" k3s manifests require host approval.")
	case e.Config.ExpansionNeedsHost():
		b.WriteString(" Pushes require host approval for changes with expanded capabilities.")
	case e.Config.PushSync():
		b.WriteString(" A trusted push may approve eligible changes.")
	default:
		b.WriteString(" Review the plan and approval status.")
	}
	b.WriteString("\nInspect the current diff with mamelacd caps --config <file> --dir <dir>")
	return boundedNotification(b.String())
}

func itemLines(items []capset.Item) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.Line)
	}
	return out
}

// diffLines are the lines of a difference, "+ line" and "- line", at most max (then how many more).
func diffLines(d capset.Diff, max int) string {
	var out []string
	for _, side := range []struct {
		sign  string
		items []capset.Item
	}{{"+", d.Added}, {"-", d.Removed}} {
		for _, it := range side.items {
			out = append(out, "  "+side.sign+" "+it.Line)
		}
	}
	if len(out) > max {
		out = append(out[:max], fmt.Sprintf("  ... and %d more", len(out)-max))
	}
	return strings.Join(out, "\n")
}

// capsNote is what a plan's comment says of its capabilities against the baseline ("": nothing to say).
func (e *Engine) capsNote(ctx context.Context, dir string, p api.Planned, atHead bool) string {
	if p.Capabilities == nil {
		return ""
	}
	rec, _, err := e.Store.Caps(ctx, e.Config.Repo, dir)
	if err != nil {
		return ""
	}
	v := viewOf(rec, p.Capabilities)
	switch {
	case v.baseSHA == "":
		return fmt.Sprintf("Capabilities (ADR 0021): %d; no applied head of `%s` to compare them with yet.\n\n", len(p.Capabilities), dir)
	case v.diff.Empty():
		return fmt.Sprintf("Capabilities (ADR 0021): the same as at the last applied head %s.\n\n", short(v.baseSHA))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**Capabilities (ADR 0021)** compared with the last applied head %s (what the declaration can do that it could not, and no longer can; `mamela check --diff %s <dir>` shows the same):\n\n```diff\n%s\n```\n\n",
		short(v.baseSHA), short(v.baseSHA), clip(strings.ReplaceAll(diffLines(v.diff, 200), "  ", "")))
	if atHead && len(v.diff.Added) > 0 && e.Config.ExpansionNeedsHost() {
		fmt.Fprintf(&b, "With `capability_expansion = \"host\"`, a push does not approve it (%s): a person approves it on the Control Plane's host.\n\n", CodeCapsExpanded)
	}
	return b.String()
}

// gatesExpansion says whether a push does not approve plan p of the head because its capabilities
// expanded (or are not known), and says so in the head's status and the log.
func (h *headSync) gatesExpansion(ctx context.Context, p api.Planned) bool {
	e := h.e
	if !e.Config.ExpansionNeedsHost() || !h.caps.expanded() {
		return false
	}
	why := "its capabilities expanded since " + short(h.caps.baseSHA)
	switch {
	case !h.caps.known:
		why = "the Control Plane's API says nothing of its capabilities"
	case h.caps.baseSHA == "":
		why = "no applied head to compare its capabilities with yet"
	}
	e.logf("mamelacd: %s: %s plan %s is not approved by the push: %s (capability_expansion = \"host\"); on the Control Plane's host: mamela approve %s",
		CodeCapsExpanded, h.dir, short(p.Digest), why, p.Digest)
	e.GitHub.Status(ctx, h.sha, "pending", statusContext(h.dir), fmt.Sprintf("%s: more capabilities; on the host: mamela approve %s", CodeCapsExpanded, p.Digest))
	return true
}

// maxCapsNotifyAttempts bounds the posts of one expansion that fail; each comes notifyRetry after the last.
const maxCapsNotifyAttempts = 5

// notifyCaps posts the expansions not told yet. Without a webhook they are only logged and in the status.
func (e *Engine) notifyCaps(ctx context.Context) {
	recs, err := e.Store.AllCaps(ctx, e.Config.Repo)
	if err != nil {
		e.logf("mamelacd: reading the capability records: %v", err)
		return
	}
	now := e.Store.Now().UnixMilli()
	for _, rec := range recs {
		if rec.NotifyBody == "" || rec.NotifyAttempts >= maxCapsNotifyAttempts ||
			rec.NotifyAttempts > 0 && now-rec.NotifyMs < notifyRetry.Milliseconds() {
			continue
		}
		var n CapsNotification
		if err := json.Unmarshal([]byte(rec.NotifyBody), &n); err != nil || e.Config.NotifyWebhookFile == "" && e.NotifyCapabilities == nil {
			rec.NotifyBody = "" // nowhere to post it (or it cannot be read): the log and the status have it
		} else if err := e.notifyCapsOnce(ctx, n); err == nil {
			e.logf("mamelacd: the capabilities of %s at %s notified: %s", rec.Dir, short(n.Commit), n.Summary)
			rec.NotifyBody, rec.NotifyAttempts, rec.NotifyMs = "", 0, now
		} else {
			rec.NotifyAttempts, rec.NotifyMs = rec.NotifyAttempts+1, now
			if rec.NotifyAttempts >= maxCapsNotifyAttempts {
				e.logf("mamelacd: %s: the expansion of the capabilities of %s at %s could not be notified (%v); gave up after %d attempts (the status and this log have it)", CodeCapsNotify, rec.Dir, short(n.Commit), err, rec.NotifyAttempts)
			} else {
				e.logf("mamelacd: %s: the expansion of the capabilities of %s at %s could not be notified (%v): trying again in %s", CodeCapsNotify, rec.Dir, short(n.Commit), err, notifyRetry)
			}
		}
		if err := e.Store.SetCaps(ctx, e.Config.Repo, rec); err != nil {
			e.logf("mamelacd: recording the notification of %s: %v", rec.Dir, err)
		}
	}
}

func (e *Engine) notifyCapsOnce(ctx context.Context, n CapsNotification) error {
	if e.NotifyCapabilities != nil {
		return e.NotifyCapabilities(ctx, n)
	}
	return postWebhook(ctx, e.Config.NotifyWebhookFile, n)
}
