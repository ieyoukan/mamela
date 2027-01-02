package linux

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ieyoukan/mamela/internal/apt"
	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/names"
	"github.com/ieyoukan/mamela/internal/policy"
)

// A role on explicitly granted nodes, with its own wire: an older mamelet keeps
// its linux part, and neither NodeFile nor NodeArtifact gains an APT path.
const (
	freezeName                 = "apt-freeze"
	freezeKind      graph.Kind = "NodeAptFreeze"
	freezeOp        policy.Op  = "apt-freeze.configure"
	freezeAction               = "configure-apt-freeze"
	freezePins                 = "/etc/apt/preferences.d/00-mamela-freeze.pref"
	freezeBlacklist            = "/etc/apt/apt.conf.d/99mamela-freeze"
)

type freezeSpec struct {
	Node string `json:"node"`
	freezePolicy
}

type freezePolicy struct {
	Pins            []string `json:"pins"`
	ExcludePrefixes []string `json:"excludePrefixes"`
}

var freezePrefix = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}-$`)

// Each literal prefix must cover a pin and vice versa. No raw regexp, glob,
// architecture qualifier, repository selector or APT directive crosses the wire.
func (p freezePolicy) valid() bool {
	if len(p.Pins) < 1 || len(p.Pins) > 64 || len(p.ExcludePrefixes) < 1 || len(p.ExcludePrefixes) > 16 {
		return false
	}
	covered := map[string]bool{}
	for _, prefix := range p.ExcludePrefixes {
		if _, dup := covered[prefix]; dup || !freezePrefix.MatchString(prefix) {
			return false
		}
		covered[prefix] = false
	}
	seen := map[string]bool{}
	for _, pin := range p.Pins {
		name, v, ok := apt.SplitPin(pin)
		if !ok || !names.Package(name) || v[0] < '0' || v[0] > '9' || seen[name] {
			return false
		}
		for _, prefix := range p.ExcludePrefixes {
			if strings.HasPrefix(name, prefix) {
				covered[prefix], seen[name] = true, true
			}
		}
		if !seen[name] {
			return false
		}
	}
	for _, ok := range covered {
		if !ok {
			return false
		}
	}
	return true
}

func (p freezePolicy) summary() string {
	return "pins [" + strings.Join(p.Pins, ", ") + "], unattended exclusions [" + strings.Join(p.ExcludePrefixes, ", ") + "]"
}

var freezePaths = [...]string{freezePins, freezeBlacklist}

// APT uses the first matching specific record. Never force a downgrade;
// deny other candidates even if the selected version disappears from mirrors.
func (p freezePolicy) contents() [2]string {
	var pins, blacklist strings.Builder
	for _, pin := range p.Pins {
		name, v, _ := apt.SplitPin(pin)
		fmt.Fprintf(&pins, "Package: %s:any\nPin: version %s\nPin-Priority: 990\n\nPackage: %s:any\nPin: version *\nPin-Priority: -1\n\n", name, v, name)
	}
	blacklist.WriteString("Unattended-Upgrade::Package-Blacklist {\n")
	for _, prefix := range p.ExcludePrefixes {
		fmt.Fprintf(&blacklist, "  \"^%s\";\n", prefix)
	}
	blacklist.WriteString("};\n")
	return [2]string{pins.String(), blacklist.String()}
}

func freezeOn(g *graph.Graph, node string) *freezeSpec {
	for _, r := range g.Resources {
		if s, ok := r.Ext.(*freezeSpec); ok && s.Node == node {
			return s
		}
	}
	return nil
}

func init() {
	graph.Register(graph.Extension{Name: freezeName, Kinds: []graph.KindDef{{
		Kind: freezeKind, Order: 13,
		New: func() any { return &freezeSpec{} },
		Decode: func(d *graph.SpecDecoder) any {
			var s freezeSpec
			if !d.Strict(&s) {
				return nil
			}
			d.Need(s.Node != "", "node")
			d.Need(s.Pins != nil, "pins")
			d.Need(s.ExcludePrefixes != nil, "excludePrefixes")
			if !d.OK() {
				return nil
			}
			slices.Sort(s.Pins)
			slices.Sort(s.ExcludePrefixes)
			return &s
		},
		Validate: func(v *graph.Validator, r graph.Resource) {
			s := r.Ext.(*freezeSpec)
			v.NodeRef(r, s.Node)
			if r.Name != s.Node+"/apt-freeze" {
				v.Problem(r, graph.CodeNameMismatch, "name", "expected "+s.Node+"/apt-freeze", "")
			}
			if !s.valid() {
				v.Problem(r, graph.CodeInvalidValue, "spec", "invalid APT freeze policy", "use 1–64 unique package=version pins and 1–16 literal lower-case package prefixes ending in '-' (letters, digits and hyphens only); cover every pin and use each prefix")
			}
		},
		Canonical: func(s any) any { return s },
		Node:      func(s any) string { return s.(*freezeSpec).Node },
		Fields:    func(s any) map[string]string { return map[string]string{"policy": s.(*freezeSpec).summary()} },
		Describe:  func(s any) string { return "APT policy on " + s.(*freezeSpec).Node + ": " + s.(*freezeSpec).summary() },
	}}})
	policy.RegisterOp(freezeName, freezeOp, policy.Decision{Verdict: policy.ApprovalRequired, Code: "MAM-POL-0228",
		Message: "writes APT pins and unattended-upgrades exclusions, including for security updates; installs nothing and restarts nothing",
		Hint:    "check the installed versions, excluded families and maintenance schedule; removing the declaration leaves both files in place"})
}
