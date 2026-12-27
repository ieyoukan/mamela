// Package capset is a declaration's capabilities as lines (ADR 0021), without what computes them:
// what mamelacd compares and summarizes, from the lines the Control Plane's API gives, with no part
// of the controller in it.
package capset

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// Section is the kind of a capability: the first word of its line.
type Section string

const (
	Resource   Section = "resource"   // a resource the declaration declares, and its provider
	Operation  Section = "operation"  // an operation a resource can lead to
	Permission Section = "permission" // a provider's permission on its API, for an operation (or for observing)
	Action     Section = "action"     // what mamelet is granted for an operation, with its conditions
	Order      Section = "order"      // an order or a separation a node extension keeps between operations
)

// Sections are the sections in the order of a lock.
var Sections = []Section{Resource, Operation, Permission, Action, Order}

// Item is one capability. Line is all of it, and what identifies it; the other fields say what it is
// about, for tools (they are empty in a lock read back).
type Item struct {
	Section  Section `json:"section"`
	Resource string  `json:"resource,omitempty"` // the resource's graph ID
	Op       string  `json:"op,omitempty"`
	Provider string  `json:"provider,omitempty"`
	Line     string  `json:"line"`
}

// Set is a declaration's capabilities: each line once, in the order of the sections, then of the
// lines' bytes.
type Set struct {
	Items []Item
}

// NewSet is the set of items: sorted, each line once (the first item with it).
func NewSet(items []Item) Set {
	rank := map[Section]int{}
	for i, s := range Sections {
		rank[s] = i
	}
	out := slices.Clone(items)
	slices.SortStableFunc(out, func(a, b Item) int {
		if a.Section != b.Section {
			return rank[a.Section] - rank[b.Section]
		}
		return strings.Compare(a.Line, b.Line)
	})
	return Set{Items: slices.CompactFunc(out, func(a, b Item) bool { return a.Line == b.Line })}
}

// Lines are the set's lines, in order.
func (s Set) Lines() []string {
	out := make([]string, 0, len(s.Items))
	for _, it := range s.Items {
		out = append(out, it.Line)
	}
	return out
}

// Has reports whether the set has the line.
func (s Set) Has(line string) bool {
	_, ok := slices.BinarySearchFunc(s.Items, line, func(it Item, l string) int {
		if c := compareSection(it.Section, SectionOf(l)); c != 0 {
			return c
		}
		return strings.Compare(it.Line, l)
	})
	return ok
}

func compareSection(a, b Section) int {
	return slices.Index(Sections, a) - slices.Index(Sections, b)
}

// SectionOf is the section of a line ("" when its first word is none).
func SectionOf(line string) Section {
	word, _, _ := strings.Cut(line, " ")
	if s := Section(word); slices.Contains(Sections, s) {
		return s
	}
	return ""
}

// ItemOf is what a line says, for a line read back (a lock, or the lines the Control Plane's API
// gives): its section, and for an operation, a permission or an action its resource and operation.
func ItemOf(line string) Item {
	it := Item{Section: SectionOf(line), Line: line}
	rest := strings.TrimPrefix(line, string(it.Section)+" ")
	switch it.Section {
	case Operation, Permission, Action:
		if strings.HasPrefix(rest, "observing: ") {
			break
		}
		if res, after, ok := strings.Cut(rest, ": "); ok {
			it.Resource = res
			op, _, _ := strings.Cut(after, ": ")
			op, _, _ = strings.Cut(op, " (")
			it.Op = op
		}
	case Resource:
		if i := strings.LastIndex(rest, " ("); i > 0 && strings.HasSuffix(rest, ")") {
			it.Resource, it.Provider = rest[:i], rest[i+2:len(rest)-1]
		}
	case Order:
		op, _, _ := strings.Cut(rest, ": ")
		op, _, _ = strings.Cut(op, " (")
		it.Op = op
	}
	return it
}

// Diff is how one set differs from another: the lines only the newer has, and only the older.
type Diff struct {
	Added   []Item `json:"added"`
	Removed []Item `json:"removed"`
}

// Compare is how head differs from base.
func Compare(base, head Set) Diff {
	d := Diff{Added: []Item{}, Removed: []Item{}}
	for _, it := range head.Items {
		if !base.Has(it.Line) {
			d.Added = append(d.Added, it)
		}
	}
	for _, it := range base.Items {
		if !head.Has(it.Line) {
			d.Removed = append(d.Removed, it)
		}
	}
	return d
}

// Empty reports whether the sets are the same.
func (d Diff) Empty() bool { return len(d.Added) == 0 && len(d.Removed) == 0 }

// SetOfLines is the set of lines read back (from the Control Plane's API).
func SetOfLines(lines []string) Set {
	items := make([]Item, 0, len(lines))
	for _, l := range lines {
		items = append(items, ItemOf(l))
	}
	return NewSet(items)
}

// Summary says a difference in one line of at most max characters, by operation where operations
// changed ("+4 k3s.links-existing (k3s-server-1..)"), else by section ("+2 permission").
func Summary(d Diff, max int) string {
	var parts []string
	for _, side := range []struct {
		sign  string
		items []Item
	}{{"+", d.Added}, {"-", d.Removed}} {
		byOp := map[string][]string{}
		for _, it := range side.items {
			if it.Op == "" && it.Resource == "" {
				it = ItemOf(it.Line)
			}
			if it.Section == Operation {
				byOp[it.Op] = append(byOp[it.Op], shortName(it.Resource))
			}
		}
		for _, op := range slices.Sorted(maps.Keys(byOp)) {
			names := byOp[op]
			who := names[0]
			if len(names) > 1 {
				who += ".."
			}
			parts = append(parts, fmt.Sprintf("%s%d %s (%s)", side.sign, len(names), op, who))
		}
		if len(byOp) > 0 {
			continue
		}
		for _, s := range Sections {
			n := 0
			for _, it := range side.items {
				if it.Section == s {
					n++
				}
			}
			if n > 0 {
				parts = append(parts, fmt.Sprintf("%s%d %s", side.sign, n, s))
			}
		}
	}
	out := strings.Join(parts, ", ")
	if r := []rune(out); len(r) > max {
		out = string(r[:max-1]) + "…"
	}
	return out
}

// shortName is a resource's name, before its first "/" ("k3s-server-1" of "NodeK3sExisting k3s-server-1/k3s").
func shortName(id string) string {
	_, name, ok := strings.Cut(id, " ")
	if !ok {
		name = id
	}
	first, _, _ := strings.Cut(name, "/")
	return first
}

// TargetChange pairs one removed line and one added line that differ only in their target (after
// " on "). Because the core does not know provider scope hierarchies (ADR 0006), this does NOT
// claim that the change narrowed or widened access: a reviewer must inspect From and To.
type TargetChange struct {
	Section    Section
	Resource   string
	Op         string
	Prefix     string // everything before " on "
	Conditions string // optional "; ..." suffix, identical on both sides
	From       string
	To         string
	Old        Item
	New        Item
}

// ClassifiedDiff groups a Diff into pure additions, unambiguous 1-to-1 target changes, and pure
// removals. Ambiguous pairings (more than one removed or added line sharing the same prefix and
// conditions) stay in Added and Removed so nothing is hidden.
type ClassifiedDiff struct {
	Added         []Item
	TargetChanged []TargetChange
	Removed       []Item
}

// Empty reports whether there are no differences.
func (cd ClassifiedDiff) Empty() bool {
	return len(cd.Added) == 0 && len(cd.TargetChanged) == 0 && len(cd.Removed) == 0
}

type targetParts struct {
	key        string
	prefix     string
	target     string
	conditions string
}

func splitTarget(it Item) (targetParts, bool) {
	if it.Section != Permission && it.Section != Action {
		return targetParts{}, false
	}
	head, conds, hasConds := strings.Cut(it.Line, "; ")
	idx := strings.LastIndex(head, " on ")
	if idx < 0 {
		return targetParts{}, false
	}
	prefix, target := head[:idx], head[idx+len(" on "):]
	if prefix == "" || target == "" {
		return targetParts{}, false
	}
	fullConds := ""
	if hasConds {
		fullConds = "; " + conds
	}
	return targetParts{
		key:        string(it.Section) + "\x00" + prefix + "\x00" + fullConds,
		prefix:     prefix,
		target:     target,
		conditions: fullConds,
	}, true
}

// ClassifyDiff separates a Diff into Added, TargetChanged (unambiguous 1-to-1 target changes), and
// Removed.
func ClassifyDiff(d Diff) ClassifiedDiff {
	type indexed struct {
		item  Item
		parts targetParts
	}
	remByKey := map[string][]indexed{}
	addByKey := map[string][]indexed{}
	var added, removed []Item

	for _, it := range d.Removed {
		if p, ok := splitTarget(it); ok {
			remByKey[p.key] = append(remByKey[p.key], indexed{it, p})
		} else {
			removed = append(removed, it)
		}
	}
	for _, it := range d.Added {
		if p, ok := splitTarget(it); ok {
			addByKey[p.key] = append(addByKey[p.key], indexed{it, p})
		} else {
			added = append(added, it)
		}
	}
	var changed []TargetChange
	paired := map[string]bool{}
	for k, rs := range remByKey {
		as := addByKey[k]
		if len(rs) == 1 && len(as) == 1 && rs[0].parts.target != as[0].parts.target {
			paired[k] = true
			changed = append(changed, TargetChange{
				Section:    rs[0].item.Section,
				Resource:   rs[0].item.Resource,
				Op:         rs[0].item.Op,
				Prefix:     rs[0].parts.prefix,
				Conditions: rs[0].parts.conditions,
				From:       rs[0].parts.target,
				To:         as[0].parts.target,
				Old:        rs[0].item,
				New:        as[0].item,
			})
		} else {
			for _, r := range rs {
				removed = append(removed, r.item)
			}
		}
	}
	for k, as := range addByKey {
		if paired[k] {
			continue
		}
		for _, a := range as {
			added = append(added, a.item)
		}
	}
	rank := map[Section]int{}
	for i, s := range Sections {
		rank[s] = i
	}
	sortItems := func(items []Item) {
		slices.SortFunc(items, func(a, b Item) int {
			if a.Section != b.Section {
				return rank[a.Section] - rank[b.Section]
			}
			return strings.Compare(a.Line, b.Line)
		})
	}
	sortItems(added)
	sortItems(removed)
	slices.SortFunc(changed, func(a, b TargetChange) int {
		if a.Section != b.Section {
			return rank[a.Section] - rank[b.Section]
		}
		return strings.Compare(a.Old.Line, b.Old.Line)
	})
	return ClassifiedDiff{Added: added, TargetChanged: changed, Removed: removed}
}

// WriteClassifiedDiff prints a ClassifiedDiff in a fixed order: Added first, then TargetChanged
// (explicitly asking the reviewer to verify scope), then Removed.
func WriteClassifiedDiff(w io.Writer, cd ClassifiedDiff) {
	if len(cd.Added) > 0 {
		fmt.Fprintf(w, "  Added (%d):\n", len(cd.Added))
		for _, it := range cd.Added {
			fmt.Fprintf(w, "    + %s\n", it.Line)
		}
	}
	if len(cd.TargetChanged) > 0 {
		fmt.Fprintf(w, "  Target changed (%d; verify scope manually):\n", len(cd.TargetChanged))
		for _, tc := range cd.TargetChanged {
			fmt.Fprintf(w, "    ~ %s%s\n      from: %s\n      to:   %s\n", tc.Prefix, tc.Conditions, tc.From, tc.To)
		}
	}
	if len(cd.Removed) > 0 {
		fmt.Fprintf(w, "  Removed (%d):\n", len(cd.Removed))
		for _, it := range cd.Removed {
			fmt.Fprintf(w, "    - %s\n", it.Line)
		}
	}
}
