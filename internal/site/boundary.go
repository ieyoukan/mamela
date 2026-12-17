package site

import (
	"fmt"
	"strings"

	"github.com/ieyoukan/mamela/internal/caps"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/safetext"
	"github.com/ieyoukan/mamela/provider/protocol"
)

// Boundary is an operator-owned ceiling for a stack. Unlike mamela.caps,
// the declaration cannot rewrite it. It never authorizes an operation.
type Boundary struct {
	Stack        string   `toml:"stack"`
	AllowCreate  bool     `toml:"allow_create"`
	AllowUpdate  bool     `toml:"allow_update"`
	AllowDelete  bool     `toml:"allow_delete"`
	Capabilities []string `toml:"capabilities"`
}

func (s *Site) validateBoundaries() error {
	if s.Boundaries == nil {
		return nil
	}
	if len(s.Boundaries) == 0 {
		return fmt.Errorf("boundary must list at least one stack")
	}
	seen := map[string]bool{}
	for _, b := range s.Boundaries {
		if strings.TrimSpace(b.Stack) == "" || seen[b.Stack] {
			return fmt.Errorf("empty or duplicate boundary stack %q", b.Stack)
		}
		seen[b.Stack] = true
		if b.Capabilities == nil {
			return fmt.Errorf("boundary %q needs capabilities (use mamela caps --boundary)", b.Stack)
		}
		for _, line := range b.Capabilities {
			if _, hidden := safetext.Find(line, false); hidden || caps.SectionOf(line) == "" {
				return fmt.Errorf("boundary %q needs single-line capabilities from mamela caps --boundary", b.Stack)
			}
		}
		set := caps.SetOfLines(b.Capabilities)
		if len(set.Items) != len(b.Capabilities) || len(caps.Format(set)) > caps.MaxBytes {
			return fmt.Errorf("boundary %q has duplicate or too many capabilities", b.Stack)
		}
	}
	return nil
}

// CheckBoundary rejects an unlisted stack as well as an expanded one.
// With no site boundaries existing sites behave exactly as before.
func (s *Site) CheckBoundary(stack string, requested caps.Set) (*Boundary, error) {
	if s == nil || s.Boundaries == nil {
		return nil, nil
	}
	for i := range s.Boundaries {
		b := &s.Boundaries[i]
		if b.Stack != stack {
			continue
		}
		diff := caps.Covers(caps.SetOfLines(b.Capabilities), requested)
		if len(diff.Exceeded) > 0 {
			return nil, fmt.Errorf("MAM-SITE-0308: stack %q exceeds its site boundary by %d capabilities, starting with %q. Remove the expansion or have the site administrator review mamela caps --boundary", stack, len(diff.Exceeded), diff.Exceeded[0].Line)
		}
		return b, nil
	}
	return nil, fmt.Errorf("MAM-SITE-0308: stack %q has no site boundary. Check its Pome name or have the site administrator register it", stack)
}

func (b *Boundary) denied(id, reason string) error {
	return fmt.Errorf("MAM-SITE-0309: the site boundary for stack %q blocks %s (%s). Restore the declaration or ask the site administrator to review the boundary, then plan again", b.Stack, id, reason)
}

// The host's catalog may identify additional effects. A missing
// classification must never turn a delete into an ordinary update.
func (b *Boundary) checkEffects(id string, change protocol.Change, v protocol.Verified) error {
	if b == nil {
		return nil
	}
	if len(v.Unclassified) > 0 || len(change.Requests) > 0 && len(v.Effects) == 0 {
		return b.denied(id, "unclassified API call")
	}
	for _, effect := range v.Effects {
		switch effect {
		case protocol.EffectRead:
		case protocol.EffectCreate:
			if !b.AllowCreate {
				return b.denied(id, "create")
			}
		case protocol.EffectChange, protocol.EffectRestart:
			if !b.AllowUpdate {
				return b.denied(id, "update or restart")
			}
		case protocol.EffectLoseData:
			if !b.AllowDelete {
				return b.denied(id, "possible data loss")
			}
		default:
			return b.denied(id, "unknown API effect")
		}
	}
	return nil
}

// An explicit operation also needs the exact declared resource and
// operation. This excludes acting on an unlisted object by its name.
func (b *Boundary) CheckExplicit(id string, op protocol.Operation, change protocol.Change, v protocol.Verified) error {
	if b == nil {
		return nil
	}
	if !b.AllowUpdate {
		return b.denied(id, "explicit changes disabled")
	}
	if op.Removes && !b.AllowDelete {
		return b.denied(id, "delete")
	}
	if !b.operations()[operation{id, string(op.Op)}] {
		return b.denied(id, "operation outside boundary")
	}
	return b.checkEffects(id, change, v)
}

type operation struct{ id, op string }

func (b *Boundary) operations() map[operation]bool {
	out := map[operation]bool{}
	for _, line := range b.Capabilities {
		if it := caps.ItemOf(line); it.Section == caps.Operation {
			out[operation{it.Resource, it.Op}] = true
		}
	}
	return out
}

// CheckPlan also covers removals. A removed object is absent from caps.Of
// for the current declaration, so check its identity against the host copy.
func (b *Boundary) CheckPlan(p *plan.Plan, verify func(string, protocol.Change) protocol.Verified) error {
	if b == nil {
		return nil
	}
	ops := b.operations()
	baseline := caps.SetOfLines(b.Capabilities)
	for _, c := range p.Changes {
		if c.Status != plan.StatusChange || c.Verdict == policy.Denied {
			continue
		}
		switch {
		case c.Deletes() && !b.AllowDelete:
			return b.denied(c.ID(), "delete")
		case c.Creates && !b.AllowCreate:
			return b.denied(c.ID(), "create")
		case !c.Creates && !c.Removes && !b.AllowUpdate:
			return b.denied(c.ID(), "update")
		}
		for _, op := range c.Operations {
			if !ops[operation{c.ID(), string(op.Op)}] {
				return b.denied(c.ID(), "operation outside boundary")
			}
		}
		if c.Removes && !baseline.Has(fmt.Sprintf("resource %s (%s)", c.ID(), c.Provider)) {
			return b.denied(c.ID(), "removal outside boundary")
		}
		for _, ch := range c.ProviderChanges {
			if err := b.checkEffects(c.ID(), ch, verify(c.Provider, ch)); err != nil {
				return err
			}
		}
	}
	return nil
}
