package linux

import (
	"slices"
	"strings"

	"github.com/ieyoukan/mamela/internal/apt"
	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/mamelet"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/provider/spec"
)

// Each rule has its own graph kind, operation, observation and one-time grant.
// Only the executor maps that intent to a file; no path or raw APT text is input.
type aptRule struct {
	kind           graph.Kind
	name           string
	op             policy.Op
	path           string
	render         func([]string) (string, error)
	await, blocked string
}

var pinRule = aptRule{"NodeAptPin", "apt-pin", "linux.pin-packages", "/etc/apt/preferences.d/00-mamela-pin.pref", apt.Preferences, "MAM-PLAN-0234", "MAM-PLAN-0235"}
var exclusionRule = aptRule{"NodeUnattendedUpgradeExclusion", "unattended-exclusion", "linux.exclude-automatic-upgrades", "/etc/apt/apt.conf.d/99mamela-exclusions", apt.UnattendedExclusions, "MAM-PLAN-0236", "MAM-PLAN-0237"}

type aptPolicySpec struct {
	Node    string
	Entries []string
}
type pinSpec struct {
	Node string   `json:"node"`
	Pins []string `json:"pins"`
}
type exclusionSpec struct {
	Node     string   `json:"node"`
	Prefixes []string `json:"prefixes"`
}

func (a aptRule) decode(d *graph.SpecDecoder) any {
	var s aptPolicySpec
	if a.kind == pinRule.kind {
		var p pinSpec
		if !d.Strict(&p) {
			return nil
		}
		d.Need(p.Pins != nil, "pins")
		s = aptPolicySpec{p.Node, p.Pins}
	} else {
		var e exclusionSpec
		if !d.Strict(&e) {
			return nil
		}
		d.Need(e.Prefixes != nil, "prefixes")
		s = aptPolicySpec{e.Node, e.Prefixes}
	}
	d.Need(s.Node != "", "node")
	if !d.OK() {
		return nil
	}
	slices.Sort(s.Entries)
	return &s
}

func (a aptRule) canonical(v any) any {
	s := v.(*aptPolicySpec)
	if a.kind == pinRule.kind {
		return pinSpec{s.Node, s.Entries}
	}
	return exclusionSpec{s.Node, s.Entries}
}

func (a aptRule) validate(v *graph.Validator, r graph.Resource) {
	s := r.Ext.(*aptPolicySpec)
	v.NodeRef(r, s.Node)
	if want := s.Node + "/" + a.name; r.Name != want {
		v.Problem(r, graph.CodeNameMismatch, "name", "expected "+want, "")
	}
	if len(s.Entries) > 0 {
		if _, err := a.render(s.Entries); err != nil {
			v.Problem(r, graph.CodeInvalidValue, "spec", err.Error(), "")
		}
	}
}

func (a aptRule) on(g *graph.Graph, name string) *aptPolicySpec {
	for _, r := range g.Resources {
		if r.Kind == a.kind && r.Node() == name {
			return r.Ext.(*aptPolicySpec)
		}
	}
	return nil
}

func init() {
	pinRule.register(13, "MAM-POL-0228", "pins exact package versions for all architectures")
	exclusionRule.register(14, "MAM-POL-0229", "excludes literal package prefixes from automatic upgrades")
}

func (a aptRule) register(order int, code policy.Code, message string) {
	summary := func(v any) string {
		return "[" + strings.Join(v.(*aptPolicySpec).Entries, ", ") + "] (release managed entries when withdrawn)"
	}
	graph.Register(graph.Extension{Name: a.name, Kinds: []graph.KindDef{{
		Kind: a.kind, Order: order, New: func() any { return &aptPolicySpec{} }, Decode: a.decode, Validate: a.validate, Canonical: a.canonical,
		Node:     func(v any) string { return v.(*aptPolicySpec).Node },
		Fields:   func(v any) map[string]string { return map[string]string{"entries": summary(v)} },
		Describe: func(v any) string { return string(a.op) + " on " + v.(*aptPolicySpec).Node + ": " + summary(v) },
	}}})
	policy.RegisterOp(a.name, a.op, policy.Decision{Verdict: policy.ApprovalRequired, Code: code,
		Message: message + "; security updates can be affected", Hint: "review the affected packages; no installation, upgrade or restart"})
	plan.Register(plan.Extension{Name: a.name, Codes: []string{a.await, a.blocked}, Planners: map[graph.Kind]plan.Planner{
		a.kind: {Plan: a.plan, Release: a.release, Reported: func(k *plan.Kit, r graph.Resource) bool {
			e, ok := k.Ext(r.Node(), a.name)
			return ok && len(e.Payload) > 0
		}},
	}})
	noderev.RegisterPart(a.name, noderev.Part{Version: 1, Grants: aptGrants, ForMamelet: handAptPolicy})
	node.Register(node.Extension{Name: a.name, Wire: 1,
		Kinds: []spec.Kind{{Kind: a.kind, Operations: []spec.Operation{{Op: a.op, Support: spec.Supported, Needs: []spec.Need{{
			Capability: string(a.op), Target: spec.Target{Type: node.TargetNode, Ref: "{node}"}, Object: "{entries}", Always: true,
			Conditions: node.GrantConditions(), Note: "only " + a.path + "; no commands", Reasons: []string{message},
		}}}}}},
		Publish: a.publish, Annotate: a.annotate, Prune: a.prune, Protect: a.protect, Grants: map[policy.Op]node.GrantFunc{a.op: a.grant},
	})
	mamelet.Register(mamelet.Extension{Name: a.name, Wire: 1, Check: a.check, Observe: a.observe, Act: a.act, Results: a.results})
}
