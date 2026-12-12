// Package caps is what a declaration can do, as lines a person reads (ADR 0021): the resources it
// declares, the operations they can lead to, the permissions each provider uses for them on its API
// (with where), the actions mamelet is granted for them (with the conditions), and the order the
// node extensions keep. It is computed from the graph, the providers' manifests and the extensions
// alone: no site, policy, observation or clock, so the same declaration gives the same lines, in the
// same order, anywhere.
//
// The lines are what `mamela check` shows, what `mamela check --diff` compares, and what the
// declaration's lock, mamela.caps (lock.go), holds: `mamela plan` refuses a declaration that can do
// what its lock does not list.
package caps

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/ieyoukan/mamela/internal/caps/capset"
	"github.com/ieyoukan/mamela/internal/graph"
	mamelet "github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/provider/spec"
	"github.com/ieyoukan/mamela/internal/safetext"
)

// The lines and how they compare are in capset, which mamelacd uses alone.
type (
	Section = capset.Section
	Item    = capset.Item
	Set     = capset.Set
	Diff    = capset.Diff
)

const (
	Resource   = capset.Resource
	Operation  = capset.Operation
	Permission = capset.Permission
	Action     = capset.Action
	Order      = capset.Order
)

var (
	Sections   = capset.Sections
	NewSet     = capset.NewSet
	SectionOf  = capset.SectionOf
	ItemOf     = capset.ItemOf
	Compare    = capset.Compare
	SetOfLines = capset.SetOfLines
	Summary    = capset.Summary
)

// Constraint is an order or a separation a node extension keeps between operations: Op is what it
// orders ("k3s.upgrade-existing", "machine restarts"), Scope what it applies to ("cluster home"),
// Rule the rule, for a person.
type Constraint struct {
	Op    string
	Scope string
	Rule  string
}

// Extension is what a node extension says of capabilities.
type Extension struct {
	Name string
	// Constraints are the orders its planning keeps for a declaration, from the declaration alone
	// (the planner decides; this says what it decides, for check, --diff and mamela.caps).
	Constraints func(g *graph.Graph) []Constraint
	// Content are condition keys whose values are the declaration's own content, which is in the
	// repository and read there (a file's sha256): left out of the lines, so that a capability does
	// not change with every edit of what the file says (the file's path bounds what it can do).
	Content []string
}

var (
	mu         sync.Mutex
	extensions []Extension
)

// Register adds an extension's description. It panics on a name registered twice (a programming
// error, found when the program starts).
func Register(e Extension) {
	mu.Lock()
	defer mu.Unlock()
	if e.Name == "" || slices.ContainsFunc(extensions, func(x Extension) bool { return x.Name == e.Name }) {
		panic(fmt.Sprintf("caps: extension %q has no name, or is registered twice", e.Name))
	}
	extensions = append(extensions, e)
	slices.SortFunc(extensions, func(a, b Extension) int { return strings.Compare(a.Name, b.Name) })
}

// Of is what the declaration g can do with the providers ps (the built-in node provider's manifest
// and the external providers'). Each resource's operations and their needs are those its spec can
// lead to (ADR 0021; spec.Analyze), resolved over its own fields: no site resolves a target.
func Of(g *graph.Graph, ps spec.Providers) Set {
	mu.Lock()
	exts := slices.Clone(extensions)
	mu.Unlock()
	// Every grant of mamelet's is for its node, one approved operation and until the revision
	// expires: the lock's header says so once, not on every line.
	node, omit := mamelet.Manifest().Provider, map[string]bool{}
	for _, c := range mamelet.GrantConditions() {
		omit[c.Key] = true
	}
	for _, e := range exts {
		for _, k := range e.Content {
			omit[k] = true
		}
	}
	var items []Item
	for _, r := range g.Sorted() {
		m, ok := ps.For(r.Kind)
		if !ok {
			continue // no provider: the declaration is refused before anything (MAM-GRAPH-0111)
		}
		items = append(items, Item{Section: Resource, Resource: r.ID(), Provider: m.Provider,
			Line: fmt.Sprintf("resource %s (%s)", r.ID(), m.Provider)})
		k, _ := m.KindOf(r.Kind)
		for _, o := range k.Operations {
			if o.Support != spec.Supported || !spec.Reaches(k, o, r) {
				continue
			}
			items = append(items, Item{Section: Operation, Resource: r.ID(), Op: string(o.Op), Provider: m.Provider,
				Line: fmt.Sprintf("operation %s: %s%s", r.ID(), o.Op, how(o))})
		}
	}
	for _, q := range append(ps.Observation(nil), ps.Analyze(g, nil)...) {
		if q.Support != spec.Supported || q.Capability == "" {
			continue
		}
		items = append(items, requirement(q, node, omit))
	}
	for _, e := range exts {
		if e.Constraints == nil {
			continue
		}
		for _, c := range e.Constraints(g) {
			line := "order " + c.Op
			if c.Scope != "" {
				line += " (" + c.Scope + ")"
			}
			items = append(items, Item{Section: Order, Op: c.Op, Line: line + ": " + c.Rule})
		}
	}
	for i := range items {
		// What a person reads is what is compared: text that does not show as itself is written out
		// (the graph refuses it in names; a provider's spec may still carry it into a target).
		items[i].Line = safetext.Escape(items[i].Line)
	}
	return NewSet(items)
}

// how says when an operation that is not planned like the others happens.
func how(o spec.Operation) string {
	switch {
	case o.Removes:
		return " (deletes it once the declaration no longer has it, approved on the Control Plane's host; or mamela act --confirm)"
	case o.Adopts:
		return " (adopts it: only mamela act --confirm)"
	case o.Explicit:
		return " (explicit: only mamela act --confirm)"
	}
	return ""
}

// requirement is the line of one resolved need: a permission of a provider, or mamelet's action.
func requirement(q spec.Requirement, node string, omit map[string]bool) Item {
	subject := "observing"
	if q.Resource != "" {
		subject = q.Resource + ": " + string(q.Op)
	}
	what := q.Capability
	if q.Object != "" {
		what += " " + q.Object
	}
	on := q.Target
	if t := q.TargetType; t != "" && !strings.HasPrefix(on, "/") {
		on = t + " " + on // "node web"; a path speaks for itself
	}
	section, line := Permission, fmt.Sprintf("permission %s: %s %s on %s", subject, q.Provider, what, on)
	if q.Provider == node {
		section, line = Action, fmt.Sprintf("action %s: %s on %s", subject, what, on)
	}
	if q.Grant == spec.Standing {
		line += "; standing (not tied to one operation)"
	}
	if len(q.StandingIf) > 0 {
		var cs []string
		for _, c := range q.StandingIf {
			cs = append(cs, Condition(c))
		}
		line += "; may be standing if " + strings.Join(cs, " and ")
	}
	var cs []string
	for _, c := range q.Conditions {
		if !omit[c.Key] {
			cs = append(cs, Condition(c))
		}
	}
	if len(cs) > 0 {
		line += "; only if " + strings.Join(cs, ", ")
	}
	return Item{Section: section, Resource: q.Resource, Op: string(q.Op), Provider: q.Provider, Line: line}
}

// Condition renders a condition for people, from its fields.
func Condition(c spec.Condition) string {
	vals := strings.Join(c.Values, " | ")
	switch c.Test {
	case spec.Equals:
		return c.Key + " = " + vals
	case spec.In, spec.Like:
		return c.Key + " " + string(c.Test) + " [" + vals + "]"
	case spec.Before:
		return c.Key + " < " + vals
	case spec.Contains:
		return c.Key + " ∋ " + vals
	case spec.NotPresent:
		return "no " + c.Key
	}
	return c.Key + " " + string(c.Test) + " " + vals
}
