package caps_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/caps"
	_ "github.com/ieyoukan/mamela/internal/ext/k3sexisting" // its orders
	_ "github.com/ieyoukan/mamela/internal/ext/linux"       // a file's content is not a capability
	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/provider/spec"
	"github.com/ieyoukan/mamela/provider/protocol"
)

// guests is a provider of machines that says, as ADR 0021 lets it, what each guest's declaration
// leads to: a guest that manages nothing is configured (its tag) and never started, a named one's
// permissions are on its own place.
func guests() spec.Manifest {
	acl := func(capability string, when ...protocol.SpecTest) spec.Need {
		return spec.Need{Capability: capability, Always: true, When: when, Target: spec.Target{Type: "acl", Ref: "/pool/{pool}",
			Cases: []protocol.TargetCase{{When: []protocol.SpecTest{{Field: "named", OneOf: []string{"true"}}}, Ref: "/vms/{vmid}"}}}}
	}
	return spec.Manifest{Schema: spec.Schema, Provider: "guests", Version: "1", API: "https://guests.example", Kinds: []spec.Kind{{Kind: "Guest",
		Spec: []protocol.Field{{Name: "pool", Type: "string"}, {Name: "vmid", Type: "int"}, {Name: "named", Type: "bool", Optional: true},
			{Name: "cores", Type: "int", Optional: true}, {Name: "power", Type: "string", Optional: true}},
		Operations: []spec.Operation{
			{Op: "configure", Support: spec.Supported, Needs: []spec.Need{acl("Config.Options"), acl("Config.CPU", protocol.SpecTest{Field: "cores"})}},
			{Op: "start", Support: spec.Supported, When: []protocol.SpecTest{{Field: "power", OneOf: []string{"running"}}}, Needs: []spec.Need{acl("PowerMgmt")}},
			{Op: "delete", Support: spec.Supported, Explicit: true, Removes: true, Needs: []spec.Need{acl("Allocate")}},
			{Op: "shrink", Support: spec.Unsupported, Why: "never"},
		}}},
		Observe: []spec.Need{{Capability: "Audit", Always: true, Target: spec.Target{Type: "acl", Ref: "/pool/{pool}"}}}}
}

// cluster is a k3s-like declaration: three named servers and a named agent of an existing cluster
// (in the order K3s.Existing lists them), their CLI links, and a file. Names and addresses are examples.
func cluster(t *testing.T, extra ...string) *graph.Graph {
	t.Helper()
	var rs []string
	for i, n := range []string{"k3s-server-1", "k3s-server-2", "k3s-server-3", "k3s-worker-1"} {
		vmid, role := 201+i, "server"
		if strings.HasPrefix(n, "k3s-worker") {
			vmid, role = 211, "agent"
		}
		rs = append(rs,
			fmt.Sprintf(`{"kind":"Guest","name":"%s","provider":"guests","spec":{"pool":"lab","vmid":%d,"named":true}}`, n, vmid),
			fmt.Sprintf(`{"kind":"NodeK3sExisting","name":"%s/k3s","spec":{"cluster":"home","join":"https://192.0.2.10:6443","node":"%s","order":%d,"role":"%s","sha256":"%s","version":"v1.34.2+k3s1"}}`,
				n, n, i+1, role, strings.Repeat("b", 64)))
	}
	for _, n := range []string{"k3s-server-1", "k3s-server-2", "k3s-server-3", "k3s-worker-1"} {
		rs = append(rs, fmt.Sprintf(`{"kind":"NodeK3sExistingLinks","name":"%s/k3s-links","spec":{"cluster":"home","links":["crictl","kubectl"],"node":"%s"}}`, n, n))
	}
	g, err := graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[` + strings.Join(append(rs, extra...), ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func providers() spec.Providers { return spec.Providers{node.Manifest(), guests()} }

func TestOfAK3sLikeDeclaration(t *testing.T) {
	g := cluster(t)
	s := caps.Of(g, providers())
	lines := s.Lines()
	for _, want := range []string{
		"resource Guest k3s-server-1 (guests)",
		"resource NodeK3sExisting k3s-server-1/k3s (mamelet)",
		"operation Guest k3s-server-1: configure",
		"operation Guest k3s-server-1: delete (deletes it once the declaration no longer has it, approved on the Control Plane's host; or mamela act --confirm)",
		"operation NodeK3sExisting k3s-server-1/k3s: k3s.upgrade-existing",
		"permission observing: guests Audit on /pool/{pool}", // the provider's own setting, not the declaration's
		"permission Guest k3s-server-1: configure: guests Config.Options on /vms/201",
		"permission Guest k3s-worker-1: delete: guests Allocate on /vms/211",
		"action NodeK3sExisting k3s-server-1/k3s: k3s.upgrade-existing: k3s.upgrade-existing k3s v1.34.2+k3s1 of cluster home on node k3s-server-1; only if mamela:k3s.sha256 = " + strings.Repeat("b", 64),
		"action NodeK3sExistingLinks k3s-server-1/k3s-links: k3s.links-existing: k3s.links-existing the CLI links of k3s (crictl, kubectl) of cluster home on node k3s-server-1",
		"order k3s.upgrade-existing (cluster home): one member at a time: the servers k3s-server-1, k3s-server-2, k3s-server-3, then the agent k3s-worker-1, in the declared order; " +
			"each after the one before runs the declared release, with every member Ready and, for a server, etcd healthy with exactly k3s-server-1, k3s-server-2, k3s-server-3 as members; " +
			"never in a plan that restarts a member's machine",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("no line %q in:\n%s", want, caps.Format(s))
		}
	}
	for _, l := range lines {
		if strings.HasPrefix(l, "permission observing: ") {
			continue
		}
		for _, never := range []string{": start", "PowerMgmt", "Config.CPU", "/pool/", "shrink", "mamela:node", "mamela:operation", "mamela:now", "{"} {
			if strings.Contains(l, never) {
				t.Errorf("%q says %q (a guest that manages no cores, no power; a named guest; an unsupported operation; what every grant has; a plan-time value)", l, never)
			}
		}
	}

	// The same declaration, its resources in another order, gives the same lines.
	again := cluster(t)
	slices.Reverse(again.Resources)
	if b, a := caps.Format(caps.Of(again, providers())), caps.Format(s); !bytes.Equal(a, b) {
		t.Errorf("the order of the resources changed the capabilities:\n%s\n%s", a, b)
	}
	// Sections in their order, each line once.
	var rank []int
	for _, it := range s.Items {
		rank = append(rank, slices.Index(caps.Sections, it.Section))
	}
	if !slices.IsSorted(rank) || len(slices.Compact(slices.Clone(lines))) != len(lines) {
		t.Errorf("not in order, or a line twice:\n%s", caps.Format(s))
	}
}

// A provider that says nothing of ADR 0021 (an older one, or one that does not know) gets every
// operation, at the widest place: unknown narrows nothing.
func TestOfWithoutWhenListsEverything(t *testing.T) {
	g := cluster(t)
	wide := caps.Of(g, spec.Providers{node.Manifest(), guests().WithoutWhen()})
	narrow := caps.Of(g, providers())
	for _, want := range []string{
		"operation Guest k3s-server-1: start",
		"permission Guest k3s-server-1: configure: guests Config.CPU on /pool/lab",
		"permission Guest k3s-server-1: start: guests PowerMgmt on /pool/lab",
	} {
		if !wide.Has(want) {
			t.Errorf("the wide listing has no %q:\n%s", want, caps.Format(wide))
		}
		if narrow.Has(want) {
			t.Errorf("the narrowed listing has %q", want)
		}
	}
	// Narrowing takes operations away and moves permissions to a narrower place; it adds none.
	for _, it := range narrow.Items {
		if it.Section == caps.Operation && !wide.Has(it.Line) {
			t.Errorf("narrowing added %q", it.Line)
		}
	}
	if len(narrow.Items) >= len(wide.Items) {
		t.Errorf("narrowed %d lines, wide %d", len(narrow.Items), len(wide.Items))
	}
	// A spec Mamela cannot read is not narrowed either.
	k := guests().Kinds[0]
	if !k.Reaches(k.Operations[1], []byte(`["not an object"]`)) {
		t.Errorf("an unreadable spec narrowed the operations")
	}
}

// A file's content digest is not in the lines (an edit of the content is reviewed in the content);
// its path is.
func TestFileContentIsNotACapability(t *testing.T) {
	file := func(content string) string {
		return fmt.Sprintf(`{"kind":"NodeFile","name":"k3s-server-1/file/etc/example.conf","spec":{"content":%q,"group":"root","mode":"0644","node":"k3s-server-1","owner":"root","path":"/etc/example.conf"}}`, content)
	}
	a, b := caps.Of(cluster(t, file("a = 1\n")), providers()), caps.Of(cluster(t, file("a = 2\n")), providers())
	if !bytes.Equal(caps.Format(a), caps.Format(b)) {
		t.Errorf("the content changed the capabilities:\n%v", caps.Compare(a, b))
	}
	if !slices.ContainsFunc(a.Lines(), func(l string) bool {
		return strings.HasPrefix(l, "action NodeFile k3s-server-1/file/etc/example.conf: ")
	}) {
		t.Errorf("no action of the file:\n%s", caps.Format(a))
	}
	for _, l := range a.Lines() {
		if strings.Contains(l, "sha256") && strings.Contains(l, "NodeFile") {
			t.Errorf("%q", l)
		}
	}
}

func TestLockRoundTrip(t *testing.T) {
	s := caps.Of(cluster(t), providers())
	data := caps.Format(s)
	back, err := caps.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(back.Lines(), s.Lines()) {
		t.Errorf("read back:\n%v\nwant:\n%v", back.Lines(), s.Lines())
	}
	for i, it := range back.Items {
		if made := s.Items[i]; it.Section != made.Section || it.Resource != made.Resource || it.Op != made.Op ||
			(it.Section == caps.Resource && it.Provider != made.Provider) {
			t.Errorf("read back %+v, made %+v", it, s.Items[i])
		}
	}
	dir := t.TempDir()
	if _, found, err := caps.Read(dir); found || err != nil {
		t.Errorf("no lock: found %v, %v", found, err)
	}
	if err := caps.Write(dir, s); err != nil {
		t.Fatal(err)
	}
	got, found, err := caps.Read(dir)
	if !found || err != nil || !slices.Equal(got.Lines(), s.Lines()) {
		t.Errorf("read %v %v", found, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the write left %v", entries)
	}
}

func TestLockMalformed(t *testing.T) {
	s := caps.Of(cluster(t), providers())
	good := string(caps.Format(s))
	lines := strings.Split(strings.TrimSuffix(good, "\n"), "\n")
	first := len(caps.Header) + 2 // the first capability, after the header, the schema and a blank line
	swap := slices.Clone(lines)
	swap[first], swap[first+1] = swap[first+1], swap[first]
	dup := slices.Insert(slices.Clone(lines), first, lines[first])
	cases := map[string]string{
		"empty":           "",
		"no final LF":     strings.TrimSuffix(good, "\n"),
		"no header":       strings.Join(lines[len(caps.Header):], "\n") + "\n",
		"other schema":    strings.Replace(good, caps.Schema, "mamela-caps/v2", 1),
		"out of order":    strings.Join(swap, "\n") + "\n",
		"a line twice":    strings.Join(dup, "\n") + "\n",
		"unknown section": good + "power everything\n",
		"CRLF":            strings.ReplaceAll(good, "\n", "\r\n"),
		"no blank line":   strings.Replace(good, "\n\noperation", "\noperation", 1),
		"two blank lines": strings.Replace(good, "\n\noperation", "\n\n\noperation", 1),
		"hidden":          strings.Replace(good, "resource Guest k3s-server-1", "resource Guest k3s-server-1\u202e", 1),
		"edited comment":  strings.Replace(good, "Do not edit.", "Edit freely.", 1),
		"too big":         good + strings.Repeat("x", caps.MaxBytes),
	}
	for name, data := range cases {
		_, err := caps.Parse([]byte(data))
		var ce *caps.Error
		if !errors.As(err, &ce) {
			t.Errorf("%s: %v, want a caps.Error", name, err)
		}
	}
	if _, err := caps.Parse([]byte(good)); err != nil {
		t.Errorf("the lock as written: %v", err)
	}
	// A link in its place is refused, not followed.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "elsewhere"), []byte(good), 0o644)
	if err := os.Symlink("elsewhere", filepath.Join(dir, caps.Name)); err != nil {
		t.Skip(err)
	}
	if _, found, err := caps.Read(dir); !found || err == nil {
		t.Errorf("a link: found %v, %v", found, err)
	}
}

func TestCoversAndSummary(t *testing.T) {
	without := caps.Of(cluster(t), spec.Providers{node.Manifest(), guests()})
	// The lock lists less than the declaration can do: the links were added since it was written.
	var noLinks []caps.Item
	for _, it := range without.Items {
		if !strings.Contains(it.Line, "links") {
			noLinks = append(noLinks, it)
		}
	}
	lock := caps.NewSet(append(noLinks, caps.Item{Section: caps.Operation, Line: "operation Guest old: configure"}))
	c := caps.Covers(lock, without)
	if len(c.Exceeded) == 0 || !slices.ContainsFunc(c.Exceeded, func(it caps.Item) bool { return it.Section == caps.Operation && it.Op == "k3s.links-existing" }) {
		t.Errorf("exceeded: %v", c.Exceeded)
	}
	if len(c.Stale) != 1 || c.Stale[0].Line != "operation Guest old: configure" {
		t.Errorf("stale: %v", c.Stale)
	}
	d := caps.Compare(lock, without)
	if got := caps.Summary(d, 140); !strings.HasPrefix(got, "+4 k3s.links-existing (k3s-server-1..), -1 configure (old)") {
		t.Errorf("summary %q", got)
	}
	if got := caps.Summary(caps.Diff{Added: []caps.Item{{Section: caps.Permission, Line: "permission x"}}}, 140); got != "+1 permission" {
		t.Errorf("summary %q", got)
	}
	long := caps.Diff{}
	for i := range 40 {
		long.Added = append(long.Added, caps.ItemOf(fmt.Sprintf("operation Guest g%d: op-number-%d", i, i)))
	}
	if got := caps.Summary(long, 140); len([]rune(got)) != 140 || !strings.HasSuffix(got, "…") {
		t.Errorf("summary of %d runes: %q", len([]rune(got)), got)
	}
	if !caps.Compare(without, without).Empty() {
		t.Errorf("a set differs from itself")
	}
}

func TestItemOf(t *testing.T) {
	for line, want := range map[string]caps.Item{
		"resource Guest a (guests)":                     {Section: caps.Resource, Resource: "Guest a", Provider: "guests"},
		"operation Guest a: delete (deletes it once …)": {Section: caps.Operation, Resource: "Guest a", Op: "delete"},
		"permission Guest a: configure: guests X on /":  {Section: caps.Permission, Resource: "Guest a", Op: "configure"},
		"permission observing: guests Audit on /":       {Section: caps.Permission},
		"order machine restarts (cluster home): one":    {Section: caps.Order, Op: "machine restarts"},
	} {
		want.Line = line
		if got := caps.ItemOf(line); got != want {
			t.Errorf("%q: %+v, want %+v", line, got, want)
		}
	}
}
