package graph

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"

	"github.com/ieyoukan/mamela/internal/names"
)

// Requirements set a minimum for a stack. One rule per provider kind,
// applied to every instance, including instances added after the rule.
type Requirements []Requirement

// Requirement names resources that must remain present, the top-level spec
// fields they must manage and the kinds each machine must declare on itself.
type Requirement struct {
	Provider  string   `toml:"provider"`
	Kind      Kind     `toml:"kind"`
	Names     []string `toml:"names"`
	Fields    []string `toml:"fields"`
	NodeKinds []Kind   `toml:"node_kinds"`
}

// ValidRequirementKey checks the spelling of a TOML key path, never its values.
// The TOML decoder also matches struct fields by Unicode case folding, so
// fields and Fields could both set the same field in map iteration order.
// The decoder's unused-key check separately rejects unknown names.
func ValidRequirementKey(path []string) bool {
	for _, part := range path {
		if part == "" || strings.Trim(part, "abcdefghijklmnopqrstuvwxyz_") != "" {
			return false
		}
	}
	return true
}

// Validate rejects ambiguous rules and misspelt node kinds.
func (rs Requirements) Validate() error {
	if len(rs) == 0 {
		return fmt.Errorf("expected at least one requirement")
	}
	seen := map[Kind]bool{}
	for i, r := range rs {
		if !providerNameRe.MatchString(r.Provider) || !providedKindRe.MatchString(string(r.Kind)) || Builtin(r.Kind) || len(r.Names) == 0 || len(r.Fields) == 0 {
			return fmt.Errorf("rule %d is incomplete", i+1)
		}
		if seen[r.Kind] {
			return fmt.Errorf("duplicate rule for %q", r.Kind)
		}
		for _, name := range r.Names {
			if !names.Resource(name) {
				return fmt.Errorf("invalid resource name %q", name)
			}
		}
		for _, field := range r.Fields {
			if strings.TrimSpace(field) == "" {
				return fmt.Errorf("empty field name")
			}
		}
		for _, k := range r.NodeKinds {
			if !Builtin(k) {
				return fmt.Errorf("unknown node kind %q", k)
			}
		}
		seen[r.Kind] = true
	}

	return nil
}

// Missing describes the first unmet requirement in rule and canonical resource
// order. An explicit false or zero is a value. The provider checks its meaning.
func (rs Requirements) Missing(g *Graph) string {
	rules := map[Kind]Requirement{}
	for _, r := range rs {
		rules[r.Kind] = r
	}
	type key struct {
		kind Kind
		name string
	}
	present := map[key]bool{}
	onNode := map[key]bool{}
	for _, res := range g.Resources {
		if res.Provided != nil {
			present[key{res.Kind, res.Name}] = true
		} else if node := res.Node(); node != "" {
			onNode[key{res.Kind, node}] = true
		}
	}
	for _, r := range rs {
		for _, n := range r.Names {
			if !present[key{r.Kind, n}] {
				return fmt.Sprintf("%s %s from %s", r.Kind, n, r.Provider)
			}
		}
	}
	for _, res := range g.Sorted() {
		r, ok := rules[res.Kind]
		if !ok {
			continue
		}
		if res.Provided == nil || res.Provided.Provider != r.Provider {
			return res.ID() + " from " + r.Provider
		}
		var fields map[string]jsontext.Value
		if err := json.Unmarshal(res.Provided.Spec, &fields); err != nil {
			return res.ID() + " with an object spec"
		}
		for _, field := range r.Fields {
			v := fields[field]
			if len(v) == 0 || v.Kind() == 'n' || string(v) == `""` {
				return res.ID() + " spec." + field + " with an explicit value"
			}
		}
		for _, kind := range r.NodeKinds {
			if !onNode[key{kind, res.Name}] {
				return fmt.Sprintf("%s on %s", kind, res.ID())
			}
		}
	}
	return ""
}
