package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ieyoukan/mamela/internal/caps"
	"github.com/ieyoukan/mamela/internal/evaluate"
	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/provider/spec"
	sitedef "github.com/ieyoukan/mamela/internal/site"
	"github.com/ieyoukan/mamela/provider/protocol"
)

// The reason codes of the capability lock (ADR 0021; docs/reason-codes.md).
const (
	codeCapsExceeded = "MAM-CAPS-0101" // the declaration can do what its lock does not list: no plan
	codeCapsStale    = "MAM-CAPS-0102" // the lock lists what the declaration no longer can (a warning)
	codeCapsBadLock  = "MAM-CAPS-0103" // the lock cannot be read: no plan
	codeCapsNoLock   = "MAM-CAPS-0104" // there is no lock (a hint)
	codeCapsBase     = "MAM-CAPS-0201" // `mamela check --diff`: the base cannot be read
)

// CapsDiffSchema names the format of `mamela check --diff --json`.
const CapsDiffSchema = "mamela-caps-diff/v1"

// CapsDiff is what `mamela check --diff --json` prints.
type CapsDiff struct {
	Schema  string      `json:"schema"`
	Pome    string      `json:"pome"`
	Base    string      `json:"base"`
	Added   []caps.Item `json:"added"`
	Removed []caps.Item `json:"removed"`
}

// LockStatus is how a declaration's capabilities compare with its mamela.caps.
type LockStatus struct {
	// State: "absent", "exact", "stale" (it lists more), "exceeded" (the declaration can do more;
	// plan refuses), "malformed" (plan refuses).
	State    string      `json:"state"`
	Exceeded []caps.Item `json:"exceeded,omitempty"`
	Stale    []caps.Item `json:"stale,omitempty"`
	Error    string      `json:"error,omitempty"`
}

// lockStatus compares s with the lock in dir.
func lockStatus(dir string, s caps.Set) LockStatus {
	lock, found, err := caps.Read(dir)
	switch {
	case err != nil:
		return LockStatus{State: "malformed", Error: err.Error()}
	case !found:
		return LockStatus{State: "absent"}
	}
	c := caps.Covers(lock, s)
	st := LockStatus{State: "exact", Exceeded: c.Exceeded, Stale: c.Stale}
	switch {
	case len(c.Exceeded) > 0:
		st.State = "exceeded"
	case len(c.Stale) > 0:
		st.State = "stale"
	}
	return st
}

// enforceLock is what a plan does with the declaration's lock (ADR 0021, 5): it refuses a
// declaration that can do more than its lock lists, or a lock it cannot read; it warns of a lock
// that lists more, and says once that there is none.
func enforceLock(dir string, s caps.Set) (warnings []string, err error) {
	st := lockStatus(dir, s)
	write := fmt.Sprintf("mamela caps --write %s", shellQuote(dir))
	switch st.State {
	case "malformed":
		return nil, told{fmt.Sprintf("%s: %s; nothing was planned\n  hint: %s is the tool's file: take it back from git (git checkout -- %s), or write it again with `%s` and review `git diff %s` before you commit it",
			codeCapsBadLock, st.Error, caps.Name, caps.Name, write, caps.Name)}
	case "absent":
		return []string{fmt.Sprintf("%s: the declaration has no %s: write it with `%s` and commit it, so that what the declaration can do is reviewed with it and a plan refuses more (ADR 0021)",
			codeCapsNoLock, caps.Name, write)}, nil
	case "exceeded":
		var b strings.Builder
		fmt.Fprintf(&b, "%s: the declaration can do %d thing%s its %s does not list; nothing was planned:\n", codeCapsExceeded, len(st.Exceeded), plural(len(st.Exceeded)), caps.Name)
		for _, it := range st.Exceeded {
			fmt.Fprintf(&b, "  + %s\n", it.Line)
		}
		fmt.Fprintf(&b, "  hint: if the declaration is meant to do this, run `%s`, read `git diff %s` (what it can now do) and commit it with the declaration; "+
			"otherwise take out of the declaration what leads to it", write, caps.Name)
		return nil, told{b.String()}
	case "stale":
		return []string{fmt.Sprintf("%s: %s lists %d thing%s the declaration can no longer do (%s): `%s` narrows it",
			codeCapsStale, caps.Name, len(st.Stale), plural(len(st.Stale)), st.Stale[0].Line, write)}, nil
	}
	return nil, nil
}

// capabilitiesIn evaluates the declaration in dir and computes its capabilities with the providers
// it imports (started isolated, contacting nothing).
func capabilitiesIn(ctx context.Context, dir string, t tools) (*evaluate.Result, caps.Set, error) {
	res, ps, err := capabilityInputs(ctx, dir, t, nil)
	if err != nil {
		return nil, caps.Set{}, err
	}
	return res, caps.Of(res.Graph, ps), nil
}

func capabilityInputs(ctx context.Context, dir string, t tools, site *sitedef.Site) (*evaluate.Result, spec.Providers, error) {
	res, err := t.evaluator().Evaluate(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	if site != nil {
		if err := site.Resolve(res.Stack, res.Graph); err != nil {
			return nil, nil, err
		}
	}
	ps, err := declaredProviders(ctx, site, dir, t)
	if err != nil {
		return nil, nil, err
	}
	if err := checkProviderNames(ps, res.Graph); err != nil {
		return nil, nil, err
	}
	return res, ps, nil
}

func runCaps(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mamela caps", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var catalogPaths stringList
	fs.Var(&catalogPaths, "catalog", "preview API effects in --json with this catalog file (once per API)")
	asJSON := fs.Bool("json", false, "show resource dependencies, executors, API call templates and typed permission requirements")
	boundary := fs.Bool("boundary", false, "print a candidate [[boundary]] for independent site review")
	sitePath := fs.String("site", "", "resolve host bindings and compare with this site's boundary, offline")
	write := fs.Bool("write", false, "write "+caps.Name+" next to Pome.toml")
	check := fs.Bool("check", false, "write nothing; fail unless "+caps.Name+" is exactly the declaration's capabilities (for CI)")
	tf := addToolFlags(fs)
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: mamela caps [--write | --check | --json | --boundary] [--site FILE] [flags] <pome-dir>\n\n"+
			"Evaluates the declaration and prints what it can do (ADR 0021): the resources it declares, the operations\n"+
			"they can lead to, each provider's permissions with where, mamelet's actions with their conditions, and the\n"+
			"orders the extensions keep. --write writes them to "+caps.Name+", which you commit: `mamela plan` then refuses\n"+
			"the declaration while it can do what the file does not list, and `git diff "+caps.Name+"` shows what a change\n"+
			"lets it do. Offline. Only --site reads a site. No API calls, policy decisions or approvals.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	modes := 0
	for _, enabled := range []bool{*write, *check, *asJSON, *boundary} {
		if enabled {
			modes++
		}
	}
	if fs.NArg() != 1 || modes > 1 || *write && *sitePath != "" || len(catalogPaths) > 0 && !*asJSON {
		fs.Usage()
		return 2
	}
	dir := fs.Arg(0)
	t, err := tf.find()
	if err != nil {
		return report(stderr, err)
	}
	var site *sitedef.Site
	if *sitePath != "" {
		site, err = sitedef.Load(*sitePath)
		if err != nil {
			return report(stderr, err)
		}
	}
	res, ps, err := capabilityInputs(ctx, dir, t, site)
	if err != nil {
		return report(stderr, err)
	}
	s := caps.Of(res.Graph, ps)
	if *boundary {
		if err := printBoundary(stdout, res.Stack, s); err != nil {
			return report(stderr, err)
		}
		return 0
	}
	if site != nil {
		b, err := site.CheckBoundary(res.Stack, s)
		for _, existing := range site.Boundaries {
			if existing.Stack == res.Stack {
				writeDiff(stderr, caps.Compare(caps.SetOfLines(existing.Capabilities), s))
			}
		}
		if err != nil {
			return report(stderr, err)
		}
		if b == nil && !*asJSON {
			return report(stderr, fmt.Errorf("MAM-SITE-0308: no site boundary is configured. Review mamela caps --boundary before adding one"))
		}
	}
	switch {
	case *asJSON:
		catalogs := map[string]protocol.Catalog{}
		for _, path := range catalogPaths {
			c, err := loadCatalog(path)
			if err != nil {
				return report(stderr, err)
			}
			if _, exists := catalogs[c.API]; exists {
				return report(stderr, fmt.Errorf("more than one catalog for API %q. Choose just one file per API", c.API))
			}
			catalogs[c.API] = c
		}
		trace, err := caps.Explain(res.Stack, res.Graph, ps, catalogs)
		if err != nil {
			return report(stderr, err)
		}
		for i, r := range trace.Resources {
			if r.Executor == "mamelet" {
				trace.Resources[i].Executor = site.Route(r.Node).Kind
			}
		}
		data, err := json.Marshal(trace, json.Deterministic(true))
		if err != nil {
			return report(stderr, err)
		}
		_, err = fmt.Fprintln(stdout, string(data))
		if err != nil {
			return report(stderr, err)
		}
		return 0
	case *write:
		before, _, rerr := caps.Read(dir) // a lock that cannot be read is replaced
		if err := caps.Write(dir, s); err != nil {
			return report(stderr, err)
		}
		d := caps.Compare(before, s)
		p := filepath.Join(dir, caps.Name)
		if rerr != nil {
			fmt.Fprintf(stdout, "%s: written (the one there could not be read: %v)\n", p, rerr)
		} else if d.Empty() {
			fmt.Fprintf(stdout, "%s: unchanged (%d lines)\n", p, len(s.Items))
			return 0
		} else {
			fmt.Fprintf(stdout, "%s: %d added, %d removed (review them with git diff %s, and commit the file)\n", p, len(d.Added), len(d.Removed), caps.Name)
		}
		writeDiff(stdout, d)
		return 0
	case *check:
		st := lockStatus(dir, s)
		switch st.State {
		case "exact":
			fmt.Fprintf(stdout, "%s: the declaration's capabilities, exactly\n", filepath.Join(dir, caps.Name))
			return 0
		case "absent":
			fmt.Fprintf(stderr, "%s: the declaration has no %s; write it with `mamela caps --write %s`\n", codeCapsNoLock, caps.Name, shellQuote(dir))
		case "malformed":
			fmt.Fprintf(stderr, "%s: %s\n", codeCapsBadLock, st.Error)
		default:
			if len(st.Exceeded) > 0 {
				fmt.Fprintf(stderr, "%s: the declaration can do %d thing%s %s does not list\n", codeCapsExceeded, len(st.Exceeded), plural(len(st.Exceeded)), caps.Name)
			}
			if len(st.Stale) > 0 {
				fmt.Fprintf(stderr, "%s: %s lists %d thing%s the declaration can no longer do\n", codeCapsStale, caps.Name, len(st.Stale), plural(len(st.Stale)))
			}
			writeDiff(stderr, caps.Diff{Added: st.Exceeded, Removed: st.Stale})
			fmt.Fprintf(stderr, "  hint: run `mamela caps --write %s` and review `git diff %s`\n", shellQuote(dir), caps.Name)
		}
		return 1
	}
	stdout.Write(caps.Format(s))
	return 0
}

// writeDiff prints the lines of a difference, by section: "+ line", "- line".
func writeDiff(w io.Writer, d caps.Diff) {
	for _, sec := range caps.Sections {
		for _, side := range []struct {
			sign  string
			items []caps.Item
		}{{"+", d.Added}, {"-", d.Removed}} {
			for _, it := range side.items {
				if it.Section == sec {
					fmt.Fprintf(w, "%s %s\n", side.sign, it.Line)
				}
			}
		}
	}
}

// runCheckDiff is `mamela check --diff <base>`: the capabilities the declaration in dir has and the
// one at base had not, and the other way round. base is a directory, or a revision of the git
// repository dir is in (the whole tree at that revision is extracted, so that relative [replace]
// paths reach the same Pomes).
func runCheckDiff(ctx context.Context, dir, base string, asJSON, same bool, t tools, stdout, stderr io.Writer) int {
	current, head, err := capabilitiesIn(ctx, dir, t)
	if err != nil {
		return report(stderr, err)
	}
	baseDir, cleanup, err := baseDeclaration(ctx, dir, base)
	if err != nil {
		return report(stderr, err)
	}
	defer cleanup()
	old, before, err := capabilitiesIn(ctx, baseDir, t)
	if err != nil {
		var b strings.Builder
		report(&b, err)
		return report(stderr, told{fmt.Sprintf("%s: the declaration at %s cannot be evaluated:\n%s", codeCapsBase, base, indent(strings.TrimSpace(b.String()), "  "))})
	}
	d := caps.Compare(before, head)
	if same {
		if !d.Empty() {
			writeDiff(stdout, d)
		}
		if current.Stack == "" || old.Stack != current.Stack {
			return report(stderr, told{fmt.Sprintf("MAM-CAPS-0202: stack identity differs or is missing (%q to %q). Review the creation records before changing the Pome name", old.Stack, current.Stack)})
		}
		if old.Digest != current.Digest || !d.Empty() {
			return report(stderr, told{fmt.Sprintf("MAM-CAPS-0202: graph or capabilities differ from %s (graph %s to %s). Compare mamela eval --json and review a fresh plan", base, old.Digest, current.Digest)})
		}
		fmt.Fprintf(stdout, "%s: same stack, graph and capabilities as at %s (%d lines)\n", dir, base, len(head.Items))
		return 0
	}
	if asJSON {
		data, err := json.Marshal(CapsDiff{Schema: CapsDiffSchema, Pome: dir, Base: base, Added: d.Added, Removed: d.Removed}, json.Deterministic(true))
		if err != nil {
			return report(stderr, err)
		}
		fmt.Fprintf(stdout, "%s\n", data)
	} else if d.Empty() {
		fmt.Fprintf(stdout, "%s: the same capabilities as at %s (%d lines)\n", dir, base, len(head.Items))
	} else {
		fmt.Fprintf(stdout, "%s: %d capabilit%s added, %d removed since %s\n", dir, len(d.Added), ies(len(d.Added)), len(d.Removed), base)
		writeDiff(stdout, d)
	}
	if d.Empty() {
		return 0
	}
	return 1
}

func ies(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}

// baseDeclaration is the directory of the declaration to compare with: base itself when it is a
// directory, else dir's place in the tree of its git repository at revision base, extracted into a
// temporary directory (removed by cleanup). git is asked only for the tree (no network).
func baseDeclaration(ctx context.Context, dir, base string) (string, func(), error) {
	none := func() {}
	if fi, err := os.Stat(base); err == nil && fi.IsDir() {
		return base, none, nil
	}
	bad := func(format string, a ...any) (string, func(), error) {
		return "", none, told{fmt.Sprintf("%s: "+format, append([]any{codeCapsBase}, a...)...) +
			"\n  hint: --diff and --same-as take a directory of the declaration as it was, or a git revision (a commit, a branch, a tag) of the repository the declaration is in"}
	}
	if base == "" || strings.HasPrefix(base, "-") {
		return bad("%q is neither a directory nor a git revision", base)
	}
	git := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
		var errb bytes.Buffer
		cmd.Stderr = &errb
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
		}
		return out, nil
	}
	prefix, err := git("rev-parse", "--show-prefix")
	if err != nil {
		return bad("%s is not a directory, and %s is not in a git repository (%v)", base, dir, err)
	}
	top, err := git("rev-parse", "--show-toplevel")
	if err != nil {
		return bad("%v", err)
	}
	commit, err := git("rev-parse", "--verify", "--quiet", base+"^{commit}")
	if err != nil {
		return bad("%s is not a directory, nor a commit of the repository %s is in", base, dir)
	}
	tmp, err := os.MkdirTemp("", "mamela-base-*")
	if err != nil {
		return "", none, err
	}
	cleanup := func() { os.RemoveAll(tmp) }
	// The whole tree, from the top (git archive in a subdirectory gives only that directory).
	cmd := exec.CommandContext(ctx, "git", "-C", strings.TrimSpace(string(top)), "archive", "--format=tar", strings.TrimSpace(string(commit)))
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err == nil {
		err = untar(tmp, out)
		io.Copy(io.Discard, out) // what is left, so that git ends
		if werr := cmd.Wait(); err == nil && werr != nil {
			err = fmt.Errorf("git archive: %v: %s", werr, strings.TrimSpace(errb.String()))
		}
	}
	if err != nil {
		cleanup()
		return bad("the tree at %s cannot be extracted: %v", base, err)
	}
	at := filepath.Join(tmp, filepath.FromSlash(strings.TrimSpace(string(prefix))))
	if fi, err := os.Stat(at); err != nil || !fi.IsDir() {
		cleanup()
		return bad("the declaration's directory (%s) is not in the tree at %s", strings.TrimSpace(string(prefix)), base)
	}
	return at, cleanup, nil
}

// untar extracts a tree git archive wrote into root: directories, files, and links that stay in the
// tree (others are left out). A name that leaves root is refused.
func untar(root string, r io.Reader) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.FromSlash(h.Name)
		if !filepath.IsLocal(name) {
			if h.Typeflag == tar.TypeXGlobalHeader {
				continue
			}
			return fmt.Errorf("%q leaves the tree", h.Name)
		}
		p := filepath.Join(root, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(h.Linkname) || !filepath.IsLocal(filepath.Join(filepath.Dir(name), filepath.FromSlash(h.Linkname))) {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(h.Linkname, p); err != nil {
				return err
			}
		}
	}
}

// renderCaps prints the orders and the lock's state for `mamela check`.
func renderCaps(w io.Writer, dir string, s caps.Set) {
	var orders []string
	for _, it := range s.Items {
		if it.Section == caps.Order {
			orders = append(orders, strings.TrimPrefix(it.Line, "order "))
		}
	}
	if len(orders) > 0 {
		fmt.Fprintln(w, "\nOrders the plans keep (ADR 0021):")
		for _, o := range orders {
			fmt.Fprintf(w, "  %s\n", o)
		}
	}
	st := lockStatus(dir, s)
	fmt.Fprintf(w, "\n%s: ", caps.Name)
	switch st.State {
	case "exact":
		fmt.Fprintf(w, "lists exactly what the declaration can do (%d lines)\n", len(s.Items))
	case "absent":
		fmt.Fprintf(w, "none (`mamela caps --write %s` writes it; commit it with the declaration)\n", shellQuote(dir))
	case "malformed":
		fmt.Fprintf(w, "cannot be read, and a plan is refused (%s): %s\n", codeCapsBadLock, st.Error)
	case "stale":
		fmt.Fprintf(w, "lists %d thing%s the declaration can no longer do (%s; `mamela caps --write` narrows it)\n", len(st.Stale), plural(len(st.Stale)), codeCapsStale)
	case "exceeded":
		fmt.Fprintf(w, "does not list %d thing%s the declaration can do, and a plan is refused (%s):\n", len(st.Exceeded), plural(len(st.Exceeded)), codeCapsExceeded)
		for _, it := range st.Exceeded {
			fmt.Fprintf(w, "  + %s\n", it.Line)
		}
	}
}

// capsOf is the capabilities of a graph with the built-in node provider and the external ones.
func capsOf(g *graph.Graph, external spec.Providers) caps.Set {
	var site *sitedef.Site
	return caps.Of(g, append(site.Providers(), external...))
}

// printBoundary only emits a candidate. No command writes an operator's
// site. Use TOML basic strings, with each capability separately reviewable.
func printBoundary(w io.Writer, stack string, s caps.Set) error {
	var buf bytes.Buffer
	quoted, err := json.Marshal(stack)
	if err != nil {
		return err
	}
	fmt.Fprintf(&buf, "[[boundary]]\nstack = %s\nallow_create = true\nallow_update = true\nallow_delete = false\ncapabilities = [\n", quoted)
	for _, item := range s.Items {
		line, err := json.Marshal(item.Line)
		if err != nil {
			return err
		}
		fmt.Fprintf(&buf, "  %s,\n", line)
	}
	fmt.Fprintln(&buf, "]")
	_, err = buf.WriteTo(w)
	return err
}
