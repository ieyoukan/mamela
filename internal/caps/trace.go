package caps

import (
	"fmt"
	"slices"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/provider/spec"
	"github.com/ieyoukan/mamela/provider/protocol"
)

// Trace is the offline explanation of a declaration. A possible API call
// is a template, never an approval or a request to send.
type Trace struct {
	Schema       string             `json:"schema"`
	Stack        string             `json:"stack"`
	GraphDigest  string             `json:"graphDigest"`
	Resources    []ResourceTrace    `json:"resources"`
	Providers    []ProviderTrace    `json:"providers"`
	Observation  []spec.Requirement `json:"observation"`
	Capabilities []Item             `json:"capabilities"`
}

type ProviderTrace struct {
	Provider string      `json:"provider"`
	Version  string      `json:"version"`
	Observe  []CallTrace `json:"observe"`
	Guard    []CallTrace `json:"guard"`
}

// Effect is explicitly unknown until a matching operator catalog is supplied.
// This preview never supplies catalogs to a provider session.
type CallTrace struct {
	protocol.Call
	Effect string `json:"effect"`
}

func traceCalls(api string, calls []protocol.Call, catalogs map[string]protocol.Catalog) []CallTrace {
	out := make([]CallTrace, 0, len(calls))
	for _, call := range calls {
		if call.API == "" {
			call.API = api
		}
		row := CallTrace{Call: call, Effect: "unclassified"}
		if c, ok := catalogs[call.API]; ok && c.API == call.API {
			if entry, known := c.LookupCall(call); known {
				row.Effect = string(entry.Effect)
			}
		}
		out = append(out, row)
	}
	return out
}

type ResourceTrace struct {
	ID         string            `json:"id"`
	Provider   string            `json:"provider"`
	Executor   string            `json:"executor"`
	Node       string            `json:"node,omitempty"`
	Machine    string            `json:"machine,omitempty"`
	After      []string          `json:"after"`
	Sources    map[string]string `json:"sources,omitempty"`
	Operations []OperationTrace  `json:"operations"`
}

type OperationTrace struct {
	Op       protocol.Op        `json:"op"`
	Support  protocol.Support   `json:"support"`
	Why      string             `json:"why,omitempty"`
	Explicit bool               `json:"explicit,omitempty"`
	Adopts   bool               `json:"adopts,omitempty"`
	Removes  bool               `json:"removes,omitempty"`
	Calls    []CallTrace        `json:"calls"`
	Needs    []spec.Requirement `json:"needs"`
}

// Explain links provider dependencies and the machine on which each node
// resource runs. Keep the edges separate: only After is a declared order.
func Explain(stack string, g *graph.Graph, ps spec.Providers, catalogs map[string]protocol.Catalog) (Trace, error) {
	t := Trace{Schema: "mamela-capabilities/v1", Stack: stack, GraphDigest: g.Digest(), Observation: ps.Observation(nil), Capabilities: Of(g, ps).Items}
	for _, m := range ps {
		p := ProviderTrace{Provider: m.Provider, Version: m.Version, Observe: traceCalls(m.API, m.ObserveCalls, catalogs)}
		if m.Guard != nil {
			p.Guard = traceCalls(m.API, m.Guard.Calls, catalogs)
		}
		t.Providers = append(t.Providers, p)
	}
	machines := map[string]string{}
	for _, r := range g.Resources {
		if m, ok := ps.For(r.Kind); ok && r.Provided != nil {
			if k, ok := m.KindOf(r.Kind); ok && k.Node {
				if _, exists := machines[r.Name]; exists {
					return Trace{}, fmt.Errorf("MAM-GRAPH-0103: more than one provider machine named %s. Give each node a distinct name", r.Name)
				}
				machines[r.Name] = r.ID()
			}
		}
	}
	for _, r := range g.Sorted() {
		m, ok := ps.For(r.Kind)
		if !ok || r.Provided != nil && m.Provider != r.Provided.Provider {
			return Trace{}, fmt.Errorf("MAM-GRAPH-0111: no matching provider for %s. Check the declaration's provider dependencies", r.ID())
		}
		k, _ := m.KindOf(r.Kind)
		row := ResourceTrace{ID: r.ID(), Provider: m.Provider, Executor: "provider", After: slices.Clone(r.After), Sources: r.Sources, Node: r.Node()}
		if r.Provided == nil {
			row.Executor = "mamelet"
			row.Machine = machines[row.Node]
		}
		for _, op := range k.Operations {
			if !spec.Reaches(k, op, r) {
				continue
			}
			o := OperationTrace{Op: op.Op, Support: op.Support, Why: op.Why, Explicit: op.Explicit, Adopts: op.Adopts, Removes: op.Removes, Calls: traceCalls(m.API, op.Calls, catalogs)}
			if op.Support == spec.Supported {
				o.Needs = ps.OperationRequirements(r, op.Op, nil)
			}
			row.Operations = append(row.Operations, o)
		}
		t.Resources = append(t.Resources, row)
	}
	return t, nil
}
