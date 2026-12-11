package k3sexisting

import (
	"context"
	"crypto/ed25519"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/mamelet"
	"github.com/ieyoukan/mamela/internal/noderev"
)

// symlink makes path (under the node's root) a symbolic link to target.
func (f *fakeNode) symlink(target, path string) {
	f.t.Helper()
	p := filepath.Join(f.root, path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeNode) readlink(path string) string {
	t, _ := os.Readlink(filepath.Join(f.root, path))
	return t
}

// tree is every path under the node's root with what it is: a file's content, a link's target.
func (f *fakeNode) tree() map[string]string {
	out := map[string]string{}
	filepath.WalkDir(f.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(f.root, p)
		if d.Type()&fs.ModeSymlink != 0 {
			t, _ := os.Readlink(p)
			out["/"+rel] = "-> " + t
		} else {
			b, _ := os.ReadFile(p)
			out["/"+rel] = string(b)
		}
		return nil
	})
	return out
}

// linkedNode is a member as the real cluster has it: kubectl, crictl and ctr are symbolic links to a
// versioned copy of k3s another installer put next to it.
func linkedNode(t *testing.T) *fakeNode {
	f := newFakeNode(t, "k3s-2", "server")
	f.write(binDir+"/"+leftover, binaryOf(oldVer), 0o755)
	for _, n := range CLILinks {
		f.symlink(binDir+"/"+leftover, binDir+"/"+n)
	}
	return f
}

func relinkMember(links ...LinkFrom) Member {
	return Member{Role: "server", Links: CLILinks, Relink: &LinksChange{Links: links, Grant: noderev.Once{Operation: op1, Attempt: 1, Action: ActionLinksExisting}}}
}

func (f *fakeNode) relink(links ...LinkFrom) (string, string, bool) {
	return system{f.sys}.relink(f.name, relinkMember(links...))
}

func allFrom(target string) []LinkFrom {
	var out []LinkFrom
	for _, n := range CLILinks {
		out = append(out, LinkFrom{Name: n, Target: target})
	}
	return out
}

func TestObserveLinks(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	f.write(binDir+"/"+leftover, binaryOf(oldVer), 0o755)
	f.symlink(binDir+"/"+leftover, binDir+"/kubectl")
	f.write(binDir+"/crictl", []byte("a copy"), 0o755)
	f.write("/usr/bin/ctr", []byte("containerd's ctr"), 0o755)
	f.write(binDir+"/k3s-uninstall.sh", []byte("#!/bin/sh"), 0o755)
	links, left := system{f.sys}.observeLinks(CLILinks)
	want := []LinkState{
		{Name: "crictl", Type: LinkFile, SHA256: sumOf([]byte("a copy"))},
		{Name: "ctr", Type: LinkAbsent, Elsewhere: "/usr/bin/ctr"},
		{Name: "kubectl", Type: LinkSymlink, Target: binDir + "/" + leftover},
	}
	if !slices.Equal(links, want) || !slices.Equal(left, []string{leftover}) {
		t.Errorf("%+v %v", links, left)
	}
	f.symlink("k3s", binDir+"/ctr")
	if l := (system{f.sys}).linkState("ctr"); !l.LinkOK() {
		t.Errorf("%+v", l)
	}
	if err := os.Mkdir(filepath.Join(f.root, binDir, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A target that is not a plain path (it may say anything) is not reported.
	f.symlink("/home/someone/192.0.2.10/kubectl", binDir+"/odd")
	if l := (system{f.sys}).linkState("odd"); l.Target != "" || l.Error == "" || l.LinkOK() {
		t.Errorf("%+v", l)
	}
	if l := (system{f.sys}).linkState("dir"); l.Type != LinkDirectory {
		t.Errorf("%+v", l)
	}
}

// A revision without links: the report has none of them (an older Control Plane reads it), and the
// links are not looked at.
func TestNoLinksObservedUnlessDeclared(t *testing.T) {
	f := linkedNode(t)
	rev := &noderev.Revision{Node: "k3s-2"}
	setExistingPart(rev, ExistingPart{Member: &Member{Role: "server"}})
	rep := &noderev.Report{}
	observeExistingNode(context.Background(), f.sys, rev, rep)
	if raw := string(rep.Ext[ExistingName]); strings.Contains(raw, "links") || strings.Contains(raw, "leftovers") {
		t.Errorf("%s", raw)
	}
	setExistingPart(rev, ExistingPart{Member: &Member{Role: "server", Links: CLILinks}})
	observeExistingNode(context.Background(), f.sys, rev, rep)
	var o ExistingObserved
	if err := decodeExistingStrict(rep.Ext[ExistingName], &o); err != nil || len(o.Links) != 3 || o.Leftovers[0] != leftover {
		t.Errorf("%v %+v", err, o)
	}
}

// Links that point elsewhere are repointed at k3s with a new link renamed over each: the path is
// never absent meanwhile, the file they pointed at stays, nothing restarts, and nothing outside
// /usr/local/bin changes.
func TestRelinkRepoints(t *testing.T) {
	f := linkedNode(t)
	before := f.tree()
	var seen []string
	old := renameLink
	renameLink = func(from, to string) error {
		if f.readlink(strings.TrimPrefix(to, f.root)) != binDir+"/"+leftover || f.readlink(strings.TrimPrefix(from, f.root)) != LinkTarget {
			t.Errorf("at the rename: %s -> %q, %s -> %q", to, f.readlink(strings.TrimPrefix(to, f.root)), from, f.readlink(strings.TrimPrefix(from, f.root)))
		}
		if filepath.Dir(from) != filepath.Dir(to) {
			t.Errorf("the new link is not next to the link: %s %s", from, to)
		}
		seen = append(seen, filepath.Base(to))
		return old(from, to)
	}
	t.Cleanup(func() { renameLink = old })
	outcome, detail, changed := f.relink(allFrom(binDir + "/" + leftover)...)
	if outcome != noderev.OutcomeDone || !changed || !strings.Contains(detail, "nothing was restarted") {
		t.Fatalf("%s: %s", outcome, detail)
	}
	if !slices.Equal(seen, CLILinks) {
		t.Errorf("renamed %v", seen)
	}
	after := f.tree()
	for _, n := range CLILinks {
		if f.readlink(binDir+"/"+n) != LinkTarget {
			t.Errorf("%s -> %q", n, f.readlink(binDir+"/"+n))
		}
		before[binDir+"/"+n] = "-> " + LinkTarget
	}
	if !maps.Equal(before, after) {
		t.Errorf("more changed than the links:\n%v\n%v", before, after)
	}
	if after[binDir+"/"+leftover] != string(binaryOf(oldVer)) {
		t.Error("the versioned copy is gone")
	}
	if f.did(progSystemctl+" restart") || len(f.commands) != 0 {
		t.Errorf("ran %v", f.commands)
	}
}

func TestRelinkCreatesAbsentLinks(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	outcome, detail, _ := f.relink(LinkFrom{Name: "crictl"}, LinkFrom{Name: "kubectl"})
	if outcome != noderev.OutcomeDone || f.readlink(binDir+"/kubectl") != LinkTarget || f.readlink(binDir+"/crictl") != LinkTarget || f.readlink(binDir+"/ctr") != "" {
		t.Errorf("%s: %s", outcome, detail)
	}
	// It resolves to the binary, as the install script's link does.
	if b, err := os.ReadFile(filepath.Join(f.root, binDir, "kubectl")); err != nil || string(b) != string(binaryOf(oldVer)) {
		t.Errorf("%q %v", b, err)
	}
}

// What the plan did not see is never replaced: a regular file or a directory where it saw nothing or
// a link, a link to another target, a command that appeared elsewhere on PATH. Nothing changes, not
// even the links that are still as the plan saw them.
func TestRelinkRefusesWhatThePlanDidNotSee(t *testing.T) {
	cases := map[string]func(f *fakeNode){
		"a regular file": func(f *fakeNode) {
			os.Remove(filepath.Join(f.root, binDir, "kubectl"))
			f.write(binDir+"/kubectl", []byte("someone's kubectl"), 0o755)
		},
		"a directory": func(f *fakeNode) {
			os.Remove(filepath.Join(f.root, binDir, "kubectl"))
			os.Mkdir(filepath.Join(f.root, binDir, "kubectl"), 0o755)
		},
		"another target": func(f *fakeNode) {
			os.Remove(filepath.Join(f.root, binDir, "kubectl"))
			f.symlink(binDir+"/k3s-v1.33.7+k3s1", binDir+"/kubectl")
		},
		"removed": func(f *fakeNode) { os.Remove(filepath.Join(f.root, binDir, "kubectl")) },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			f := linkedNode(t)
			change(f)
			before := f.tree()
			outcome, detail, changed := f.relink(allFrom(binDir + "/" + leftover)...)
			if outcome != noderev.OutcomeRefused || changed || !strings.Contains(detail, "/usr/local/bin/kubectl is now") || !strings.Contains(detail, "nothing was changed") {
				t.Errorf("%s: %s", outcome, detail)
			}
			if !maps.Equal(before, f.tree()) {
				t.Error("something changed")
			}
		})
	}
	f := newFakeNode(t, "k3s-2", "server")
	f.write("/usr/bin/kubectl", []byte("a package's kubectl"), 0o755)
	if outcome, detail, _ := f.relink(LinkFrom{Name: "kubectl"}); outcome != noderev.OutcomeRefused || !strings.Contains(detail, "/usr/bin/kubectl") || f.readlink(binDir+"/kubectl") != "" {
		t.Errorf("a link that would shadow a command: %s: %s", outcome, detail)
	}
}

// A file put at the path between the check and the change: symlink(2) replaces nothing, and a link
// that changed just before the rename is left as it is.
func TestRelinkRaces(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	old := renameLink
	t.Cleanup(func() { renameLink = old })
	// The plan saw nothing; a regular file appears just before: symlink fails, the file stays.
	m := relinkMember(LinkFrom{Name: "kubectl"})
	f.write(binDir+"/kubectl", []byte("appeared"), 0o755)
	if err := (system{f.sys}).makeLink(m.Relink.Links[0]); err == nil || f.read(binDir+"/kubectl") != "appeared" {
		t.Errorf("%v", err)
	}
	// A leftover new link of an interrupted change is replaced; a regular file at its path is not.
	g := linkedNode(t)
	g.symlink("k3s", relinkTmp("kubectl"))
	if outcome, detail, _ := g.relink(LinkFrom{Name: "kubectl", Target: binDir + "/" + leftover}); outcome != noderev.OutcomeDone || g.readlink(binDir+"/kubectl") != LinkTarget {
		t.Errorf("%s: %s", outcome, detail)
	}
	h := linkedNode(t)
	h.write(relinkTmp("kubectl"), []byte("not mamelet's"), 0o644)
	if outcome, detail, _ := h.relink(LinkFrom{Name: "kubectl", Target: binDir + "/" + leftover}); outcome != noderev.OutcomeFailed || h.read(relinkTmp("kubectl")) != "not mamelet's" ||
		h.readlink(binDir+"/kubectl") != binDir+"/"+leftover {
		t.Errorf("%s: %s", outcome, detail)
	}
	// The second link fails: the detail says the first was changed.
	k := linkedNode(t)
	renameLink = func(from, to string) error {
		if strings.HasSuffix(to, "/kubectl") {
			return os.ErrPermission
		}
		return old(from, to)
	}
	outcome, detail, changed := k.relink(LinkFrom{Name: "crictl", Target: binDir + "/" + leftover}, LinkFrom{Name: "kubectl", Target: binDir + "/" + leftover})
	if outcome != noderev.OutcomeFailed || !changed || !strings.Contains(detail, "changed before it: /usr/local/bin/crictl") {
		t.Errorf("%s: %s", outcome, detail)
	}
	if _, err := os.Lstat(filepath.Join(k.root, relinkTmp("kubectl"))); err == nil {
		t.Error("the new link is left behind")
	}
}

func TestRelinkRefusedWhileHeldOrUpgrading(t *testing.T) {
	f := linkedNode(t)
	m := relinkMember(allFrom(binDir + "/" + leftover)...)
	m.Held = true
	if outcome, _, _ := (system{f.sys}).relink(f.name, m); outcome != noderev.OutcomeRefused || f.readlink(binDir+"/kubectl") != binDir+"/"+leftover {
		t.Errorf("held: %s", outcome)
	}
	if err := saveUpgradeRecord(f.sys.Path(f.sys.StateDir), upgradeFile{UpgradeRecord: UpgradeRecord{State: RecordUpgrading, Version: newVer, SHA256: newSum, Replaces: oldSum}}); err != nil {
		t.Fatal(err)
	}
	if outcome, detail, _ := f.relink(allFrom(binDir + "/" + leftover)...); outcome != noderev.OutcomeRefused || !strings.Contains(detail, "under way") {
		t.Errorf("upgrading: %s %s", outcome, detail)
	}
}

// A whole round: the grant is carried out once, and its result reported with the links.
func TestARoundThatRelinks(t *testing.T) {
	f := linkedNode(t)
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	m := relinkMember(allFrom(binDir + "/" + leftover)...)
	rev := noderev.Revision{Schema: noderev.Schema, Node: "k3s-2", VMID: 7002, Serial: 1, IssuedAt: now, ExpiresAt: now.Add(time.Hour)}
	setExistingPart(&rev, ExistingPart{Member: &m})
	signed, err := noderev.Sign(key, rev)
	if err != nil {
		t.Fatal(err)
	}
	a := &mamelet.Agent{Config: mamelet.Config{Node: "k3s-2", VMID: 7002, RevisionKey: key.Public().(ed25519.PublicKey), StateDir: "/var/lib/mamelet"},
		CP: &roundCP{signed: signed}, System: f.sys, State: mamelet.FileState{Path: filepath.Join(t.TempDir(), "state.json")}, Now: func() time.Time { return now }, Version: "test"}
	rep, err := a.Round(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 1 || rep.Results[0].Outcome != noderev.OutcomeDone || f.readlink(binDir+"/kubectl") != LinkTarget {
		t.Fatalf("%+v %v", rep.Results, rep.ExtRefused)
	}
	var o ExistingObserved
	if err := decodeExistingStrict(rep.Ext[ExistingName], &o); err != nil || len(o.Links) != 3 || !o.Links[2].LinkOK() {
		t.Errorf("%v %+v", err, o.Links)
	}
	// Carried out once: a link someone points elsewhere again is not changed by the same grant.
	os.Remove(filepath.Join(f.root, binDir, "kubectl"))
	f.symlink(binDir+"/"+leftover, binDir+"/kubectl")
	if _, err := a.Round(context.Background()); err != nil || f.readlink(binDir+"/kubectl") != binDir+"/"+leftover {
		t.Errorf("a grant is carried out once: %v", err)
	}
}
