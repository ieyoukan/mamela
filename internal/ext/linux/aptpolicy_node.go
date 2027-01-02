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
	"github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/store"
)

// Managed is Control Plane bookkeeping, not a continuing permission. An empty
// part asks only to observe. Even a release names the exact previously managed entries.
// Unsettled is a write whose grant was taken back before its result was known.
type aptPolicyPart struct {
	Managed   []string         `json:"managed,omitempty"`
	Unsettled []string         `json:"unsettled,omitempty"`
	Change    *aptPolicyChange `json:"change,omitempty"`
}
type aptPolicyChange struct {
	Entries []string     `json:"entries"`
	Release bool         `json:"release,omitempty"`
	Before  Before       `json:"before"`
	SHA256  string       `json:"sha256"`
	Grant   noderev.Once `json:"grant"`
}

func (a aptRule) part(r *noderev.Revision) aptPolicyPart {
	var p aptPolicyPart
	if r == nil || r.Ext[a.name] == nil || decodeStrict(r.Ext[a.name], &p) != nil {
		return aptPolicyPart{}
	}
	return p
}
func (a aptRule) put(r *noderev.Revision, p *aptPolicyPart) {
	r.Ext = maps.Clone(r.Ext)
	if p == nil {
		delete(r.Ext, a.name)
		if len(r.Ext) == 0 {
			r.Ext = nil
		}
		return
	}
	if r.Ext == nil {
		r.Ext = map[string]jsontext.Value{}
	}
	r.Ext[a.name] = encode(p)
}

func aptGrants(raw jsontext.Value) ([]noderev.Grant, error) {
	var p aptPolicyPart
	if err := decodeStrict(raw, &p); err != nil {
		return nil, err
	}
	if p.Change == nil {
		return nil, nil
	}
	g := p.Change.Grant
	return []noderev.Grant{{Operation: g.Operation, Attempt: g.Attempt, Action: g.Action, Expires: g.Expires}}, nil
}

func handAptPolicy(raw jsontext.Value, now time.Time) (jsontext.Value, error) {
	var p aptPolicyPart
	if err := decodeStrict(raw, &p); err != nil {
		return nil, err
	}
	p.Managed, p.Unsettled = nil, nil
	if c := p.Change; c != nil {
		if g := noderev.HandOut(&c.Grant, now); g != nil {
			c.Grant = *g
		} else {
			p.Change = nil
		}
	}
	return encode(p), nil
}

// The CLI snapshots before Publish. Both must see the same completed grants,
// even on the first plan after an apply. A preview or a failed grant owns nothing.
func (a aptRule) confirmed(ctx context.Context, st *store.Store, rev *noderev.Revision) (aptPolicyPart, error) {
	p := a.part(rev)
	if c := p.Change; c != nil {
		op, err := st.Operation(ctx, c.Grant.Operation)
		if err != nil {
			return aptPolicyPart{}, err
		}
		if op.Stage == store.StageSucceeded && op.Attempt == c.Grant.Attempt {
			p.Managed = c.Entries
			if c.Release {
				p.Managed = nil
			}
			p.Unsettled, p.Change = nil, nil
		}
	}
	return p, nil
}

// owned also counts a granted write without a result (the connection was lost), but only while
// the file is exactly what was granted: the plan is then in sync, and an apply confirms it.
func (a aptRule) owned(p aptPolicyPart, f FileState) []string {
	granted := p.Unsettled
	if c := p.Change; c != nil && !c.Release {
		granted = c.Entries
	}
	if text, err := a.render(granted); err == nil && f.Exists && f.SHA256 == ContentSHA256(text) {
		return granted
	}
	return p.Managed
}

func (a aptRule) publish(ctx context.Context, st *store.Store, g *graph.Graph, name string) (func(*noderev.Revision), error) {
	rev, err := st.NodeRevision(ctx, name)
	if err != nil {
		return nil, err
	}
	p, err := a.confirmed(ctx, st, rev)
	if err != nil {
		return nil, err
	}
	return func(r *noderev.Revision) {
		// Do not replace a newer grant issued since we read the journal.
		if (rev == nil && r.Serial != 0) || (rev != nil && rev.Serial != r.Serial) {
			return
		}
		if a.on(g, name) == nil && len(p.Managed) == 0 && len(p.Unsettled) == 0 && p.Change == nil {
			if r.Ext[a.name] != nil {
				a.put(r, nil)
			}
			return
		}
		a.put(r, &p)
	}, nil
}

func (a aptRule) protect(r *noderev.Revision) {
	if p := a.part(r); p.Change != nil {
		if !p.Change.Release {
			p.Unsettled = p.Change.Entries
		}
		p.Change = nil
		a.put(r, &p)
	}
}

func (a aptRule) prune(g *graph.Graph, name string, r *noderev.Revision) {
	c := a.part(r).Change
	if c == nil {
		return
	}
	s := a.on(g, name)
	if s == nil || c.Release || !slices.Equal(s.Entries, c.Entries) {
		a.protect(r)
	}
}

func (a aptRule) grant(_ context.Context, q node.GrantRequest) (node.Grant, bool, error) {
	r := q.Step.Resource
	if r.Kind != a.kind || q.Step.Op != a.op {
		return node.Grant{}, false, nil
	}
	s := r.Ext.(*aptPolicySpec)
	var o aptObservation
	if decodeStrict(q.Observed.Ext[s.Node][a.name].Payload, &o) != nil {
		return node.Grant{}, true, fmt.Errorf("missing observation of %s", r.ID())
	}
	diffs, err := a.diff(o, s.Entries)
	release := len(s.Entries) == 0
	if err != nil || len(diffs) != 1 || !slices.Equal(diffs, q.Step.Approved.Diffs) || release != q.Step.Approved.Deletes() {
		return node.Grant{}, true, fmt.Errorf("%s differs from the approved plan: plan again", r.ID())
	}
	c := aptPolicyChange{Entries: s.Entries, Before: beforeOf(o.File), Release: release, SHA256: ContentSHA256(diffs[0].To)}
	if release {
		c.Entries = o.Managed
		c.SHA256 = c.Before.SHA256
	}
	return node.Grant{Node: s.Node, What: string(a.op) + " on " + s.Node, Put: func(rev *noderev.Revision, once func(string) noderev.Once) error {
		p := a.part(rev)
		if !slices.Equal(a.owned(p, o.File), o.Managed) {
			return fmt.Errorf("%s ownership changed: plan again", r.ID())
		}
		c.Grant = once(string(a.op))
		p = aptPolicyPart{Managed: o.Managed, Change: &c}
		a.put(rev, &p)
		return nil
	}}, true, nil
}
