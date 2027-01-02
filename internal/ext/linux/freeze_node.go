package linux

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/provider/spec"
	"github.com/ieyoukan/mamela/internal/store"
)

// An empty part asks only for observation. A grant contains no paths or file contents.
type freezePart struct {
	Configure *freezeGrant `json:"configure,omitempty"`
}
type freezeGrant struct {
	Policy freezePolicy `json:"policy"`
	Before [2]Before    `json:"before"`
	SHA256 [2]string    `json:"sha256"`
	Grant  noderev.Once `json:"grant"`
}

func putFreeze(r *noderev.Revision, p *freezePart) {
	r.Ext = maps.Clone(r.Ext)
	if p == nil {
		delete(r.Ext, freezeName)
		if len(r.Ext) == 0 {
			r.Ext = nil
		}
		return
	}
	if r.Ext == nil {
		r.Ext = map[string]jsontext.Value{}
	}
	r.Ext[freezeName] = encode(p)
}

func freezeGrants(raw jsontext.Value) ([]noderev.Grant, error) {
	var p freezePart
	if err := decodeStrict(raw, &p); err != nil {
		return nil, err
	}
	if p.Configure == nil {
		return nil, nil
	}
	g := p.Configure.Grant
	return []noderev.Grant{{Operation: g.Operation, Attempt: g.Attempt, Action: g.Action, Expires: g.Expires}}, nil
}

func handFreeze(raw jsontext.Value, now time.Time) (jsontext.Value, error) {
	var p freezePart
	if err := decodeStrict(raw, &p); err != nil {
		return nil, err
	}
	if c := p.Configure; c != nil {
		if grant := noderev.HandOut(&c.Grant, now); grant != nil {
			c.Grant = *grant
		} else {
			p.Configure = nil
		}
	}
	return encode(p), nil
}

func publishFreeze(_ context.Context, _ *store.Store, g *graph.Graph, name string) (func(*noderev.Revision), error) {
	return func(r *noderev.Revision) {
		if freezeOn(g, name) != nil && r.Ext[freezeName] == nil {
			putFreeze(r, &freezePart{})
		}
	}, nil
}

func protectFreeze(r *noderev.Revision) {
	if r.Ext[freezeName] != nil {
		putFreeze(r, &freezePart{})
	}
}

func pruneFreeze(g *graph.Graph, name string, r *noderev.Revision) {
	s := freezeOn(g, name)
	if s == nil {
		putFreeze(r, nil)
		return
	}
	if c := readFreeze(r); c != nil && (!slices.Equal(s.Pins, c.Policy.Pins) || !slices.Equal(s.ExcludePrefixes, c.Policy.ExcludePrefixes)) {
		protectFreeze(r)
	}
}

func grantFreeze(_ context.Context, q node.GrantRequest) (node.Grant, bool, error) {
	s, ok := q.Step.Resource.Ext.(*freezeSpec)
	if !ok {
		return node.Grant{}, false, nil
	}
	var o freezeObserved
	if !s.valid() || decodeStrict(q.Observed.Ext[s.Node][freezeName].Payload, &o) != nil {
		return node.Grant{}, true, fmt.Errorf("missing APT freeze policy or observation on %s: plan again", s.Node)
	}
	diffs, err := freezeDiffs(o, s)
	if err != nil || len(diffs) == 0 || !slices.Equal(diffs, q.Step.Approved.Diffs) {
		return node.Grant{}, true, fmt.Errorf("APT freeze on %s differs from the approved plan: plan again", s.Node)
	}
	c := freezeGrant{Policy: s.freezePolicy}
	for i, text := range s.contents() {
		c.Before[i] = beforeOf(o.Files[i])
		c.SHA256[i] = ContentSHA256(text)
	}
	return node.Grant{Node: s.Node, What: "configure APT freeze on " + s.Node, Put: func(r *noderev.Revision, once func(string) noderev.Once) error {
		c.Grant = once(freezeAction)
		putFreeze(r, &freezePart{Configure: &c})
		return nil
	}}, true, nil
}

func init() {
	noderev.RegisterPart(freezeName, noderev.Part{Version: 1, Grants: freezeGrants, ForMamelet: handFreeze})
	node.Register(node.Extension{Name: freezeName, Wire: 1,
		Kinds: []spec.Kind{{Kind: freezeKind, Operations: []spec.Operation{{Op: freezeOp, Support: spec.Supported, Needs: []spec.Need{{
			Capability: string(freezeOp), Target: spec.Target{Type: node.TargetNode, Ref: "{node}"}, Object: "{policy}", Always: true,
			Conditions: node.GrantConditions(), Note: "only " + freezePins + " and " + freezeBlacklist + ", rendered from validated names and versions; no commands",
			Reasons: []string{"mamelet writes two APT policy fragments as root"},
		}}}}}},
		Publish: publishFreeze, Protect: protectFreeze, Prune: pruneFreeze, Grants: map[policy.Op]node.GrantFunc{freezeOp: grantFreeze},
	})
}
