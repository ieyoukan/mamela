package k3sexisting

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/health"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
)

// The plan notes and the health of a member's CLI links (docs/reason-codes.md).
const (
	codeLinksWait    = "MAM-PLAN-0128"   // the links wait for k3s on the member to run its declared release (no upgrade planned or under way)
	codeLinksRefused = "MAM-PLAN-0233"   // a link's path holds what mamelet does not replace (a file, a directory), or the link would shadow the command
	codeHealthLinks  = "MAM-HEALTH-1008" // a declared link does not point at k3s: degraded
)

// linksChange plans the CLI links of a member: in sync when each declared one is a symbolic link to
// k3s; otherwise the links that are absent or point elsewhere are pointed at k3s (k3s.links-existing),
// once the member runs its declared release and no upgrade of it is under way (an upgrade and the
// links never come in the same plan); blocked while any declared path holds something mamelet does
// not replace.
func linksChange(k *plan.Kit, r graph.Resource) plan.Change {
	want := LinksOf(r)
	c := plan.NewChange(r)
	if ok, note := k.NodeReady(want.Node); !ok {
		c.Status, c.Note = plan.StatusWaiting, note
		return c
	}
	if status, note := k.ExtNotTaken(want.Node, ExistingName, LinksWire, LinksRelease); note != nil {
		c.Status, c.Note = status, note
		return c
	}
	e, reported := k.Ext(want.Node, ExistingName)
	o, readable := decodeObserved(e)
	blocked := func(code, message, hint string) plan.Change {
		c.Status, c.Note = plan.StatusBlocked, &plan.Note{Code: code, Message: message, Hint: hint}
		return c
	}
	switch {
	case reported && len(e.Payload) > 0 && !readable:
		return blocked(codeExistingUnobserved, fmt.Sprintf("the report of mamelet on %s about k3s cannot be read", want.Node),
			"the node's mamelet and this Control Plane do not agree on the report's form: update mamelet (docs/mamelet-update.md)")
	case !reported || len(e.Payload) == 0:
		c.Status, c.Note = k.AwaitAgent(want.Node, &plan.Note{Code: codeExistingAwait,
			Message: fmt.Sprintf("waits for the agent on %s to report its k3s", want.Node)})
		return c
	case k.Stale(e.ObservedAt):
		c.Status, c.Note = plan.StatusBlocked, k.StaleNote(e.ObservedAt)
		return c
	case o.Error != "":
		return blocked(codeExistingUnobserved, fmt.Sprintf("the agent on %s cannot observe its k3s: %s", want.Node, o.Error),
			"fix it on the node, then plan again")
	}
	links := observedLinks(o, want)
	if len(links) != len(want.Links) {
		c.Status, c.Note = plan.StatusWaiting, &plan.Note{Code: codeExistingAwait,
			Message: fmt.Sprintf("waits for mamelet on %s to report the CLI links %s of k3s (it observes them from the revision after this plan)", want.Node, strings.Join(want.Links, ", ")),
			Hint:    "plan again in a minute"}
		return c
	}
	about := linksFacts(o, want)
	var refused []string
	for _, l := range links {
		if !l.LinkOK() && !replaceable(l) {
			refused = append(refused, linkProblem(l))
		}
	}
	if len(refused) > 0 {
		c.Status, c.Note = plan.StatusBlocked, &plan.Note{Code: codeLinksRefused,
			Message: fmt.Sprintf("mamelet does not make the CLI links of k3s on %s: %s (observed: %s)", want.Node, strings.Join(refused, "; "), about),
			Hint: "Mamela makes a link only where nothing is, or replaces a symbolic link; it never replaces or removes a regular file or a directory, and never shadows a command elsewhere on PATH (as the install script): " +
				"move what is there aside by hand (after checking nothing needs it), or leave the link out of the declaration (K3s.existing_links(nodes, cluster, [...]) names the links); then plan again"}
		return c
	}
	change := toChange(o, want)
	if len(change) == 0 {
		c = k.WithOps(c)
		c.Note = &plan.Note{Code: codeExistingFacts, Message: about}
		return c
	}
	// An upgrade of the member, planned, waiting or under way, comes first: the links change only on
	// a member that runs its declared release, so the two never come in one plan.
	var res graph.Resource
	for _, m := range k.Resources() {
		if s := ExistingOf(m); s != nil && s.Node == want.Node {
			res = m
		}
	}
	spec := ExistingOf(res)
	waiting := func(message string) plan.Change {
		c.Status, c.Note = plan.StatusWaiting, &plan.Note{Code: codeLinksWait, Message: message + " (observed: " + about + ")",
			Hint: "the plan of " + want.Node + "/k3s says what its upgrade waits for; the links follow once it runs the declared release"}
		return c
	}
	if o.Record != nil && o.Record.State == RecordUpgrading {
		return waiting(fmt.Sprintf("the CLI links of k3s on %s wait for the upgrade of k3s there to %s to end (mamelet has not finished it)", want.Node, o.Record.Version))
	}
	cl := clusterOf(k, want.Cluster)
	me := member{r: res, spec: spec, obs: o, seen: true}
	if msg, _ := mismatch(cl, me); msg != "" || !cl.current(me) {
		return waiting(fmt.Sprintf("the CLI links of k3s on %s wait for k3s there to run the declared release %s (an upgrade of it is planned, waits or is blocked: its plan says which)", want.Node, spec.Version))
	}

	var kept []string
	for _, l := range change {
		c.Diffs = append(c.Diffs, diff(linkField(l.Name), linkFrom(l), linkTo))
		if t := leftoverOf(l); t != "" && !slices.Contains(kept, t) {
			kept = append(kept, t)
		}
	}
	for _, f := range leftovers(o) {
		if !slices.Contains(kept, f) {
			kept = append(kept, f)
		}
	}
	how := "a missing link is made with a symbolic link at its path (which replaces nothing); a link that points elsewhere is replaced by a new symbolic link renamed over it (atomic); " +
		"mamelet does it only while each path is still what this plan saw"
	c.Diffs = append(c.Diffs, diff("how", "", how))
	if len(kept) > 0 {
		c.Diffs = append(c.Diffs, diff("keeps", "", strings.Join(kept, ", ")+": Mamela never removes it; remove it by hand once nothing uses it"))
	}
	c.Diffs = append(c.Diffs, diff("restarts", "", "nothing: k3s and its unit are not touched; programs started from then on through the links run "+spec.Version))
	c = k.WithOps(c, policy.Subject{Op: OpLinksExisting})
	c.Note = &plan.Note{Code: codeExistingFacts, Message: about}
	return c
}

// leftoverOf is the versioned copy of k3s in /usr/local/bin a link points at ("" none).
func leftoverOf(l LinkState) string {
	if l.Type != LinkSymlink {
		return ""
	}
	name, ok := strings.CutPrefix(l.Target, binDir+"/")
	if !ok {
		name = l.Target
	}
	if leftoverRe.MatchString(name) {
		return binDir + "/" + name
	}
	return ""
}

// leftovers are the versioned copies of k3s in /usr/local/bin that mamelet reported, as paths.
func leftovers(o ExistingObserved) []string {
	var out []string
	for _, f := range o.Leftovers {
		if leftoverRe.MatchString(f) {
			out = append(out, binDir+"/"+f)
		}
	}
	return out
}

// linkProblem says why mamelet does not make a link at its path.
func linkProblem(l LinkState) string {
	p := linkField(l.Name)
	switch {
	case l.Error != "":
		return p + ": " + l.Error
	case l.Type == LinkAbsent:
		return fmt.Sprintf("%s is absent, and %s is at %s: a link would shadow it", p, l.Name, l.Elsewhere)
	case l.Type == LinkFile:
		return fmt.Sprintf("%s is a regular file (sha256 %s), not a symbolic link: a person moves it", p, short(l.SHA256))
	case l.Type == LinkDirectory:
		return p + " is a directory: a person moves it"
	case l.Type == LinkSymlink:
		return p + " is a symbolic link whose target mamelet does not report"
	}
	return p + " is neither a file nor a symbolic link: a person moves it"
}

// linksFacts says what the member's CLI links are, for the plan: each link and what the versioned
// copies of k3s in /usr/local/bin are (never removed).
func linksFacts(o ExistingObserved, want *LinksSpec) string {
	var parts []string
	targeted := map[string]bool{}
	for _, l := range observedLinks(o, want) {
		p := linkField(l.Name)
		switch {
		case l.LinkOK():
			parts = append(parts, p+" -> k3s")
		case l.Error != "":
			parts = append(parts, p+": "+l.Error)
		case l.Type == LinkSymlink:
			parts = append(parts, p+" -> "+l.Target+" (not k3s)")
		case l.Type == LinkAbsent && l.Elsewhere != "":
			parts = append(parts, p+" absent ("+l.Name+" is at "+l.Elsewhere+")")
		case l.Type == LinkAbsent:
			parts = append(parts, p+" absent")
		case l.Type == LinkFile:
			parts = append(parts, p+" is a regular file (sha256 "+short(l.SHA256)+")")
		default:
			parts = append(parts, p+" is a "+l.Type)
		}
		if t := leftoverOf(l); t != "" {
			targeted[t] = true
		}
	}
	s := want.Node + ": " + strings.Join(parts, ", ")
	var left []string
	for _, f := range leftovers(o) {
		if !targeted[f] {
			left = append(left, f)
		}
	}
	if len(left) > 0 {
		s += "; left in " + binDir + ", no declared link points at it: " + strings.Join(left, ", ") + " (Mamela never removes it)"
	}
	return s
}

// linksHealth is how a member's CLI links are doing: ok when each declared one points at k3s,
// degraded when one does not (it runs another release, or nothing): never unhealthy, k3s itself is
// not affected.
func linksHealth(k *plan.Kit, r graph.Resource) *health.Health {
	want := LinksOf(r)
	e, reported := k.Ext(want.Node, ExistingName)
	o, readable := decodeObserved(e)
	switch {
	case !reported || len(e.Payload) == 0 || k.Stale(e.ObservedAt):
		return health.New(health.Unknown, health.CodeNotObserved, "the CLI links of k3s on %s are not observed freshly", want.Node)
	case !readable:
		return health.New(health.Unknown, codeHealthUnobserved, "the report of mamelet on %s about k3s cannot be read (mamelet older or newer than the Control Plane)", want.Node)
	case o.Error != "":
		return health.New(health.Unknown, codeHealthUnobserved, "mamelet on %s cannot observe k3s: %s", want.Node, o.Error)
	}
	links := observedLinks(o, want)
	if len(links) != len(want.Links) {
		return health.New(health.Unknown, health.CodeNotObserved, "mamelet on %s has not reported the CLI links %s of k3s yet (mamelet %s or later reports them)", want.Node, strings.Join(want.Links, ", "), LinksRelease)
	}
	h := &health.Health{State: health.OK}
	for _, l := range links {
		if l.LinkOK() {
			continue
		}
		h.State = health.Degraded
		msg := linkField(l.Name) + " on " + want.Node + " does not point at k3s"
		switch {
		case l.Type == LinkSymlink && l.Error == "":
			msg += " (it points at " + l.Target + ": it runs another program than the node's k3s)"
		case l.Type == LinkAbsent:
			msg += " (it is absent)"
		default:
			msg += " (" + linkProblem(l) + ")"
		}
		h.Reasons = append(h.Reasons, health.Reason{Code: codeHealthLinks, Message: msg})
	}
	return h
}
