// Package health is how the declared resources are doing (ADR 0020): a state (ok, degraded,
// unhealthy, unknown) with stable reason codes and short reasons for a person, per resource.
//
// Health only describes. It is computed from an observation (the snapshot, the providers' own
// readings, the guards' findings) and never approves, blocks, plans or applies anything: the plan,
// the policy and the guards stay the only gates. It is not part of a plan or its digest.
//
// Every reason passes through Redact: a health is shown where a plan is (a pull request), and in
// places a plan is not (a commit status, a webhook), so it never carries an address, a host name or
// anything that looks like a secret.
package health

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ieyoukan/mamela/internal/safetext"
	"github.com/ieyoukan/mamela/provider/protocol"
)

// Schema names the JSON of a Report (mamela health --json, the local API's /v1/health).
const Schema = "mamela-health/v1"

// State is how a resource is doing.
type State string

const (
	OK        State = protocol.HealthOK
	Degraded  State = protocol.HealthDegraded
	Unhealthy State = protocol.HealthUnhealthy
	Unknown   State = protocol.HealthUnknown
)

// rank orders the states: what is known beats what is not, and the worse beats the better.
func (s State) rank() int {
	switch s {
	case OK:
		return 1
	case Degraded:
		return 2
	case Unhealthy:
		return 3
	}
	return 0
}

// Valid is whether s is one of the four states.
func (s State) Valid() bool { return s == OK || s == Degraded || s == Unhealthy || s == Unknown }

// Worse is the worse of a and b. Unknown is the least: any reading beats none.
func Worse(a, b State) State {
	if b.rank() > a.rank() {
		return b
	}
	if a == "" {
		return Unknown
	}
	return a
}

// Reason codes of the core (docs/reason-codes.md, MAM-HEALTH).
const (
	CodeNotReported     = "MAM-HEALTH-0001" // the provider does not report health (an older provider)
	CodeNotObserved     = "MAM-HEALTH-0002" // not observed (yet), or the observation is too old to tell
	CodeInvalid         = "MAM-HEALTH-0003" // the provider's health was not valid: not shown
	CodeAgentSilent     = "MAM-HEALTH-0101" // mamelet has never reported, long after the machine started
	CodeAgentStale      = "MAM-HEALTH-0102" // mamelet has not reported for longer than the observation may be old
	CodeMachineStopped  = "MAM-HEALTH-0103" // the machine is stopped: nothing on it is observed
	CodeAgentRefuses    = "MAM-HEALTH-0104" // mamelet refuses the Control Plane's revision: nothing reaches the node
	CodeAgentBooting    = "MAM-HEALTH-0105" // the machine started recently and mamelet has not reported yet
	CodeServiceDown     = "MAM-HEALTH-0201" // a service declared running does not run
	CodeServiceMissing  = "MAM-HEALTH-0202" // a service declared running is not installed yet
	CodeGuardWarn       = "MAM-HEALTH-0301" // a provider's guard warns
	CodeGuardBlock      = "MAM-HEALTH-0302" // a provider's guard blocks (an apply would change nothing)
	CodeGuardFailed     = "MAM-HEALTH-0303" // a provider's guard could not run
	CodeCheckFailed     = "MAM-HEALTH-0401" // mamelacd could not have the health checked
	CodeAPIWithoutCheck = "MAM-HEALTH-0402" // the Control Plane's API is older and has no health
)

// Reason is why a resource is in its state, for a person.
type Reason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Health is a state and its reasons.
type Health struct {
	State   State    `json:"state"`
	Reasons []Reason `json:"reasons,omitempty"`
}

// Sources of a health.
const (
	SourceCore     = "core"     // derived by Mamela from the observation
	SourceProvider = "provider" // the object's provider's reading
	SourceGuard    = "guard"    // a provider's guard (its findings)
	// An extension's health is "extension:<name>".
)

// Entry is the health of one resource (or one provider's guard).
type Entry struct {
	// Subject is the resource's graph ID ("NodeService web/nginx"), or "guard <provider>".
	Subject string `json:"subject"`
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	// Provider is set for a resource of a provider's kind, and for a guard.
	Provider string `json:"provider,omitempty"`
	State    State  `json:"state"`
	// Sources say where the state came from, sorted ("core", "provider", "extension:k3s-existing").
	Sources []string `json:"sources"`
	Reasons []Reason `json:"reasons,omitempty"`
}

// Counts are how many entries are in each state.
type Counts struct {
	OK        int `json:"ok"`
	Degraded  int `json:"degraded"`
	Unhealthy int `json:"unhealthy"`
	Unknown   int `json:"unknown"`
}

// Report is the health of a declaration.
type Report struct {
	Schema string `json:"schema"`
	// AsOf is the observation's time (the snapshot's): nothing else is read of a clock.
	AsOf time.Time `json:"asOf"`
	// Revision is the declaration's digest.
	Revision string `json:"revision,omitempty"`
	// State is the worst of the entries' (unknown only when none says more).
	State   State   `json:"state"`
	Counts  Counts  `json:"counts"`
	Entries []Entry `json:"entries"`
}

// Builder gathers the entries of a report; the same subject from several sources is one entry, in
// the worst of their states, with all their reasons.
type Builder struct {
	entries map[string]*Entry
}

// Add adds what source says of a subject. A nil h adds nothing.
func (b *Builder) Add(subject, kind, name, provider, source string, h *Health) {
	if h == nil {
		return
	}
	if b.entries == nil {
		b.entries = map[string]*Entry{}
	}
	e, ok := b.entries[subject]
	if !ok {
		e = &Entry{Subject: subject, Kind: kind, Name: name, Provider: provider, State: Unknown}
		b.entries[subject] = e
	}
	if e.Provider == "" {
		e.Provider = provider
	}
	st := h.State
	if !st.Valid() {
		st = Unknown
	}
	// The reasons of the worse state come first: they are what a one-line summary shows.
	first := st.rank() > e.State.rank()
	e.State = Worse(e.State, st)
	if !slices.Contains(e.Sources, source) {
		e.Sources = append(e.Sources, source)
		slices.Sort(e.Sources)
	}
	var add []Reason
	for _, r := range h.Reasons {
		r = Reason{Code: cleanCode(r.Code), Message: Redact(r.Message)}
		if !slices.Contains(e.Reasons, r) && !slices.Contains(add, r) {
			add = append(add, r)
		}
	}
	if first {
		e.Reasons = append(add, e.Reasons...)
	} else {
		e.Reasons = append(e.Reasons, add...)
	}
}

// Report is the report of what was added, as of asOf: entries in the order of their subjects.
func (b *Builder) Report(asOf time.Time, revision string) Report {
	r := Report{Schema: Schema, AsOf: asOf.UTC(), Revision: revision, State: Unknown, Entries: []Entry{}}
	subjects := make([]string, 0, len(b.entries))
	for s := range b.entries {
		subjects = append(subjects, s)
	}
	slices.Sort(subjects)
	for _, s := range subjects {
		e := *b.entries[s]
		r.Entries = append(r.Entries, e)
		r.State = Worse(r.State, e.State)
		switch e.State {
		case OK:
			r.Counts.OK++
		case Degraded:
			r.Counts.Degraded++
		case Unhealthy:
			r.Counts.Unhealthy++
		default:
			r.Counts.Unknown++
		}
	}
	return r
}

// New is a health of state with one reason (none when code is "").
func New(state State, code, format string, args ...any) *Health {
	h := &Health{State: state}
	if code != "" {
		h.Reasons = []Reason{{Code: code, Message: fmt.Sprintf(format, args...)}}
	}
	return h
}

// codeRe is a reason's code as a provider or Mamela writes it: "PVE-0002", "MAM-HEALTH-0101".
var codeRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,15}(-[A-Z0-9]{1,16}){1,3}$`)

func cleanCode(c string) string {
	if codeRe.MatchString(c) {
		return c
	}
	return "UNKNOWN"
}

// MaxReasons is how many reasons of a provider's health are kept.
const MaxReasons = 8

// FromProvider is a provider's health, checked: a state it does not know, or a reason without a
// code, makes it unknown (MAM-HEALTH-0003) rather than failing the observation; too many reasons are
// cut. The messages are redacted when they are added (Builder.Add).
func FromProvider(provider string, h protocol.Health) *Health {
	st := State(h.State)
	if !st.Valid() {
		return New(Unknown, CodeInvalid, "provider %s reported a health state Mamela does not know (%q): not shown", provider, clip(h.State, 32))
	}
	out := &Health{State: st}
	for i, r := range h.Reasons {
		if i == MaxReasons {
			out.Reasons = append(out.Reasons, Reason{Code: CodeInvalid, Message: fmt.Sprintf("and %d more reason(s) of provider %s, not shown", len(h.Reasons)-MaxReasons, provider)})
			break
		}
		if !codeRe.MatchString(r.Code) {
			out.Reasons = append(out.Reasons, Reason{Code: CodeInvalid, Message: fmt.Sprintf("provider %s gave a reason without a code it may use: not shown", provider)})
			continue
		}
		out.Reasons = append(out.Reasons, Reason{Code: r.Code, Message: r.Message})
	}
	return out
}

// Guard is the health of a provider's guard, from its findings (protocol.Finding) or the error that
// kept it from running: a warn finding is degraded, a block finding unhealthy, a guard that could
// not run unknown. Findings that are ok say nothing.
func Guard(provider string, findings []protocol.Finding, err error) *Health {
	if err != nil {
		return New(Unknown, CodeGuardFailed, "the guard of provider %s could not run: %v", provider, err)
	}
	h := &Health{State: OK}
	for _, f := range findings {
		switch f.Severity {
		case protocol.SeverityWarn:
			h.State = Worse(h.State, Degraded)
			h.Reasons = append(h.Reasons, Reason{Code: CodeGuardWarn, Message: fmt.Sprintf("guard of %s warns: %s %s", provider, cleanCode(f.Code), f.Message)})
		case protocol.SeverityBlock:
			h.State = Worse(h.State, Unhealthy)
			h.Reasons = append(h.Reasons, Reason{Code: CodeGuardBlock, Message: fmt.Sprintf("guard of %s blocks (an apply would change nothing): %s %s", provider, cleanCode(f.Code), f.Message)})
		}
	}
	return h
}

// MaxMessage is the most characters a reason's message keeps.
const MaxMessage = 300

// What a health does not carry: IPv4 and IPv6 addresses (but the loopback's), host names where a
// message names one (a URL, a lookup, a dial, the names of a certificate, a name in a private
// domain), and what follows a word that announces a secret (token, password, authorization, ...).
var (
	ipv4Re = regexp.MustCompile(`\b[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\b`)
	// IPv6: in brackets, written in full (8 groups; 6 or more to be safe), or with "::". A time
	// ("15:04:05") is neither.
	ipv6Re  = regexp.MustCompile(`\[[0-9A-Fa-f:.%]*:[0-9A-Fa-f:.%]*\]|\b(?:[0-9A-Fa-f]{1,4}:){5,7}[0-9A-Fa-f]{1,4}\b|\b(?:[0-9A-Fa-f]{1,4}:){1,6}:(?:[0-9A-Fa-f]{1,4}\b)?`)
	sanRe   = regexp.MustCompile(`(certificate is valid for )(.*?)(, not )(\S+)`)
	hostRes = []*regexp.Regexp{
		regexp.MustCompile(`(https?://)([^/\s:"'\[\]]+)`),
		regexp.MustCompile(`(lookup )([^\s:]+)`),
		regexp.MustCompile(`(dial (?:tcp|udp)[46]? )([^\s:\[\]]+)`),
	}
	privateNameRe = regexp.MustCompile(`(?i)\b[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*\.(internal|local|localdomain|lan|home|arpa|corp|intranet|private)\b`)
	bearerRe      = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[^\s"',;]+`)
	secretRe      = regexp.MustCompile(`(?i)(token|secret|password|passwd|api[_-]?key|authorization|cookie)(\s*[=:]\s*|\s+)("?)([^\s"',;]+)`)
	k3sTokenRe    = regexp.MustCompile(`K10[0-9a-f]{16,}::\S+`)
)

// Redact is s as a health may carry it: one line, no character that does not show as itself, no
// address but the loopback's, no host name where it can tell one, nothing after a word that
// announces a secret, at most MaxMessage characters.
func Redact(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = k3sTokenRe.ReplaceAllString(s, "<redacted>")
	s = bearerRe.ReplaceAllString(s, "${1} <redacted>")
	s = secretRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := secretRe.FindStringSubmatch(m)
		if strings.HasSuffix(m, "<redacted>") || strings.EqualFold(sub[4], "bearer") || strings.EqualFold(sub[4], "basic") {
			return m
		}
		return sub[1] + sub[2] + sub[3] + "<redacted>"
	})
	s = ipv4Re.ReplaceAllStringFunc(s, func(a string) string {
		if strings.HasPrefix(a, "127.") {
			return a
		}
		return "<address>"
	})
	s = ipv6Re.ReplaceAllStringFunc(s, func(a string) string {
		if a == "[::1]" || a == "::1" {
			return a
		}
		if strings.HasPrefix(a, "[") {
			return "[<address>]"
		}
		return "<address>"
	})
	s = sanRe.ReplaceAllString(s, "${1}<hosts>${3}<host>")
	for _, re := range hostRes {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			sub := re.FindStringSubmatch(m)
			if host := sub[2]; host == "localhost" || strings.HasPrefix(host, "127.") || strings.HasPrefix(host, "<") {
				return m
			}
			return sub[1] + "<host>"
		})
	}
	s = privateNameRe.ReplaceAllString(s, "<host>")
	return clip(safetext.Escape(s), MaxMessage)
}

func clip(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// Summary is one line of a report for a commit status (at most max characters, GitHub's is 140):
// the state, and the first reason of the worst entries.
func Summary(r Report, max int) string {
	var s string
	switch r.State {
	case OK:
		s = fmt.Sprintf("ok: %d resource(s) healthy", r.Counts.OK)
		if r.Counts.Unknown > 0 {
			s += fmt.Sprintf(", %d unknown", r.Counts.Unknown)
		}
	case Unknown:
		s = fmt.Sprintf("unknown: nothing reports health (%d resource(s))", r.Counts.Unknown)
	default:
		var worst []Entry
		for _, e := range r.Entries {
			if e.State == r.State {
				worst = append(worst, e)
			}
		}
		suffix := ""
		if more := r.Counts.Unhealthy + r.Counts.Degraded - 1; more > 0 {
			suffix = fmt.Sprintf("; +%d more", more)
		}
		s = string(r.State) + ": "
		if len(worst) > 0 {
			e := worst[0]
			s += e.Name
			if len(e.Reasons) > 0 {
				s += ": " + e.Reasons[0].Message + " (" + e.Reasons[0].Code + ")"
			}
		}
		return clip(s, max-len([]rune(suffix))) + suffix
	}
	return clip(s, max)
}
