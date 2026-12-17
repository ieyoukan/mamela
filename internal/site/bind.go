package site

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/safetext"
)

// Binding replaces a specific provider string at a required resource with a
// site-local, non-secret value. It is never made available to Emela.
type Binding struct {
	Kind  graph.Kind `toml:"kind"`
	Name  string     `toml:"name"`
	Field string     `toml:"field"`
	Value string     `toml:"value"`
}

// reference is tied to its destination. A declaration cannot read another
// resource's value, interpolate it into a command or choose a file to read.
func (b Binding) reference() string { return "site:" + b.Name + "." + b.Field }

func (d Declaration) validateBindings() error {
	seen := map[[3]string]bool{}
	for _, b := range d.Bind {
		key := [3]string{string(b.Kind), b.Name, b.Field}
		if seen[key] {
			return fmt.Errorf("duplicate binding for %s %s spec.%s", b.Kind, b.Name, b.Field)
		}
		seen[key] = true
		if !slices.ContainsFunc(d.Require, func(r graph.Requirement) bool {
			return r.Kind == b.Kind && slices.Contains(r.Names, b.Name) && slices.Contains(r.Fields, b.Field)
		}) {
			return fmt.Errorf("binding for %s %s spec.%s must target a required name and field", b.Kind, b.Name, b.Field)
		}
		if _, bad := safetext.Find(b.Value, false); bad || len(b.Value) > 4096 || strings.TrimSpace(b.Value) == "" || strings.HasPrefix(b.Value, "site:") {
			return fmt.Errorf("binding for %s %s spec.%s needs a nonempty single-line literal of at most 4096 bytes", b.Kind, b.Name, b.Field)
		}
	}
	return nil
}

// bindings returns only this stack's bindings, in destination order. Validation
// rejects duplicate destinations, so the order in the TOML never matters.
func (s *Site) bindings(stack string) []Binding {
	if s != nil {
		for _, d := range s.Declarations {
			if d.Stack == stack {
				bindings := slices.Clone(d.Bind)
				slices.SortFunc(bindings, func(a, b Binding) int {
					return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Field, b.Field))
				})
				return bindings
			}
		}
	}
	return nil
}

// BindingDigest identifies the exact bindings that contributed to the saved
// revision. The resolved graph alone cannot distinguish a removed binding
// from a literal. Include any operator ceiling so omitting it at apply
// cannot expand a saved plan. Pin the routes too, preserving the original
// encoding on sites with neither a boundary nor any executor overrides.
func (s *Site) BindingDigest(stack string) string {
	bindings := s.bindings(stack)
	var input any = bindings
	if s != nil && s.Boundaries != nil {
		for _, b := range s.Boundaries {
			if b.Stack == stack {
				b.Capabilities = slices.Sorted(slices.Values(b.Capabilities))
				input = struct {
					Bindings []Binding
					Boundary Boundary
				}{bindings, b}
				break
			}
		}
	} else if len(bindings) == 0 && (s == nil || len(s.Executors) == 0) {
		return ""
	}
	if s != nil && len(s.Executors) > 0 {
		routes := slices.Clone(s.Executors)
		slices.SortFunc(routes, func(a, b Executor) int { return cmp.Compare(a.Node, b.Node) })
		input = struct {
			Site      any
			Executors []Executor
		}{input, routes}
	}
	data, err := json.Marshal(input, json.Deterministic(true))
	if err != nil {
		panic("site: encoding bindings: " + err.Error())
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
}

// Resolve fills site references after evaluation and before the capabilities,
// observation and revision digest are computed. Errors leave g untouched.
func (s *Site) Resolve(stack string, g *graph.Graph) error { return s.bind(stack, g, false) }

// CheckResolved rechecks saved inputs against the operator's current values.
// Never rewrite an approved graph.
func (s *Site) CheckResolved(stack string, g *graph.Graph, savedDigest string) error {
	if s.BindingDigest(stack) != savedDigest {
		return fmt.Errorf("MAM-SITE-0307: site bindings, executor or boundary for stack %q changed since planning. Review [[declaration.bind]] and [[boundary]] and [[executor]] and plan again", stack)
	}
	return s.bind(stack, g, true)
}

func (s *Site) bind(stack string, g *graph.Graph, saved bool) error {
	bindings := s.bindings(stack)
	if len(bindings) == 0 {
		return checkReferences(g)
	}
	if err := s.CheckDeclaration(stack, g); err != nil {
		return err
	}
	next := *g
	next.Resources = slices.Clone(g.Resources)
	index := make(map[string]int, len(g.Resources))
	for i, r := range g.Resources {
		index[r.ID()] = i
	}
	for _, b := range bindings {
		id := string(b.Kind) + " " + b.Name
		i, ok := index[id]
		if !ok || next.Resources[i].Provided == nil {
			return fmt.Errorf("MAM-SITE-0307: missing %s for a site binding; restore it and plan again", id)
		}
		p := *next.Resources[i].Provided
		var fields map[string]jsontext.Value
		if err := json.Unmarshal(p.Spec, &fields); err != nil {
			return err
		}
		var value string
		if json.Unmarshal(fields[b.Field], &value) != nil || (!saved && value != b.reference()) || (saved && value != b.Value) {
			return fmt.Errorf("MAM-SITE-0307: %s spec.%s does not match the site binding; declare %q and plan again", id, b.Field, b.reference())
		}
		if saved {
			continue
		}
		data, err := json.Marshal(b.Value)
		if err != nil {
			return err
		}
		fields[b.Field] = data
		raw, err := json.Marshal(fields, json.Deterministic(true))
		if err != nil {
			return err
		}
		v := jsontext.Value(raw)
		if err := v.Canonicalize(); err != nil {
			return err
		}
		p.Spec = v
		next.Resources[i].Provided = &p
	}
	if err := checkReferences(&next); err != nil {
		return err
	}
	if !saved {
		if len(next.Canonical()) > graph.MaxDocumentBytes {
			return fmt.Errorf("MAM-SITE-0307: resolved graph too large; split the stack")
		}
		*g = next
	}
	return nil
}

// Only exact self-references in top-level provider strings are reserved.
// Match in canonical order so the diagnostic is stable even without a site.
func checkReferences(g *graph.Graph) error {
	for _, r := range g.Sorted() {
		// Provider specs have already been canonicalized by graph.Decode.
		if r.Provided == nil || !bytes.Contains(r.Provided.Spec, []byte("site:")) {
			continue
		}
		var fields map[string]jsontext.Value
		if err := json.Unmarshal(r.Provided.Spec, &fields); err != nil {
			return err
		}
		for _, field := range slices.Sorted(maps.Keys(fields)) {
			var value string
			b := Binding{Name: r.Name, Field: field}
			if json.Unmarshal(fields[field], &value) == nil && value == b.reference() {
				return fmt.Errorf("MAM-SITE-0307: %s spec.%s has an unresolved site reference; configure [[declaration.bind]] for this stack and plan again", r.ID(), field)
			}
		}
	}
	return nil
}
