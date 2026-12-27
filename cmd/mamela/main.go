// Command mamela is the Mamela CLI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/ieyoukan/mamela/internal/evaluate"
	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/provider/spec"
	sitedef "github.com/ieyoukan/mamela/internal/site"
	"github.com/ieyoukan/mamela/provider/protocol"

	// The node extensions Mamela is built with (docs/design/node-extensions.md).
	_ "github.com/ieyoukan/mamela/internal/ext/k3s"
	_ "github.com/ieyoukan/mamela/internal/ext/k3sexisting"
	_ "github.com/ieyoukan/mamela/internal/ext/linux"
)

const usage = `mamela - safe, declarative infrastructure (early development)

Usage:
  mamela eval [flags] <pome-dir>      evaluate an Emela declaration into a Resource Graph (read-only)
  mamela check [--json] <pome-dir>    list what each resource can need (capability, target) and any problems
  mamela check --diff <base> <pome-dir>
                                      what the declaration can do that it could not at base (a git revision
                                      or a directory), and the other way round (ADR 0021)
  mamela caps [--write|--check|--json|--boundary] [--site FILE] <pome-dir>
                                      print what the declaration can do; --write writes mamela.caps, which
                                      mamela plan holds it to (ADR 0021). --json traces operations and permissions.
                                      --boundary drafts a site ceiling and --site compares it (ADR 0024).
  mamela pin [--check|--verify] <pome-dir>
                                      download what the declaration leaves to mamela.sum and write its sha256 there
  mamela plan [flags] <pome-dir>      show and save what would change, and what needs approval
  mamela plan --replay <plan-digest>  recompute a saved plan and check it is unchanged
  mamela approve [plan-digest]        approve exactly that plan (no digest: pick interactively and review)
  mamela revoke <plan-digest>         end the approval of a plan (an apply under way stops before what it has not begun)
  mamela apply <plan-digest>          carry out an approved plan (each provider's guard checks before and after)
  mamela guard <pome-dir>             run the providers' safety checks, as before an apply (read-only)
  mamela health [--json] <pome-dir>   how the declared resources are doing: ok, degraded, unhealthy or
                                      unknown, with reasons (read-only; ADR 0020)
  mamela act <op> <resource> <pome-dir>  an explicit operation of a provider (delete, reboot, adopt...);
                                      shows it, and does it only with --confirm <resource name>
  mamela claim <pome-dir>             record that a declaration made what it declares and Mamela made before
                                      it recorded which declaration did, so that removing it deletes it (ADR 0013)
  mamela import terraform <pome-dir>  move what Terraform/OpenTofu manages to Mamela: declarations of the
                                      resources of a state (terraform show -json), to adopt (ADR 0009)
  mamela controlplane render <pome-dir>  render the operator's Control Plane settings for review
  mamela controlplane bundle --url <u> pack the Control Plane for its own host (ADR 0003)
  mamela controlplane enroll --node <n> --vmid <id> --out <file>
                                      write a pull enrollment script or SSH/Local enrollment JSON for a managed node
  mamela node observe --node <name>  request one observation via the site SSH or local executor
  mamela node enroll|once           register or run an on-demand node on its own host
  mamela serve                        serve mamelet (the agent on the machines): enrollment, revisions, reports
  mamela backup --out <file>          save the database and the Control Plane's keys (secret: they hold the CA key)
  mamela restore --in <file>          put a backup back, on a host that has none of it (docs/recovery.md)
  mamela api --socket <path>          serve the Control Plane's local API to mamelacd, which follows a
                                      repository of declarations on GitHub (ADR 0010, 0012)
  mamela provider <new|pome|inspect|catalog|trust|script>
                                      write a new provider; generate its Pome's Emela; check a provider
                                      program; show its catalogs; trust a native one; print its scripts
  mamela toolchain [status|install]  check or install the pinned emela and wasmtime
  mamela version                      print the Mamela version and its pinned toolchain

Run 'mamela <command> -h' for flags.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "eval":
		return runEval(ctx, args[1:], stdout, stderr)
	case "check":
		return runCheck(ctx, args[1:], stdout, stderr)
	case "pin":
		return runPin(ctx, args[1:], stdout, stderr)
	case "caps":
		return runCaps(ctx, args[1:], stdout, stderr)
	case "plan":
		return runPlan(ctx, args[1:], stdout, stderr)
	case "approve":
		return runApprove(ctx, args[1:], stdout, stderr)
	case "revoke":
		return runRevoke(ctx, args[1:], stdout, stderr)
	case "apply":
		return runApply(ctx, args[1:], stdout, stderr)
	case "guard":
		return runGuard(ctx, args[1:], stdout, stderr)
	case "health":
		return runHealth(ctx, args[1:], stdout, stderr)
	case "act":
		return runAct(ctx, args[1:], stdout, stderr)
	case "claim":
		return runClaim(ctx, args[1:], stdout, stderr)
	case "import":
		return runImport(ctx, args[1:], stdout, stderr)
	case "serve":
		return runServe(ctx, args[1:], stdout, stderr)
	case "backup":
		return runBackup(ctx, args[1:], stdout, stderr)
	case "restore":
		return runRestore(ctx, args[1:], stdout, stderr)
	case "api":
		return runAPI(ctx, args[1:], stdout, stderr)
	case "node":
		return runNode(ctx, args[1:], stdout, stderr)
	case "controlplane":
		return runControlPlane(ctx, args[1:], stdout, stderr)
	case "provider":
		return runProvider(ctx, args[1:], stdout, stderr)
	case "toolchain":
		return runToolchain(ctx, args[1:], stdout, stderr)
	case "version", "--version":
		return runVersion(stdout)
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "mamela: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func runEval(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mamela eval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the canonical mamela-graph/v1 JSON instead of a summary")
	twice := fs.Bool("twice", false, "evaluate twice and require the same digest (determinism check)")
	tf := addToolFlags(fs)
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: mamela eval [flags] <pome-dir>\n\n"+
			"Builds the Pome to WASM, checks its imports, runs it in a sandbox and validates the graph.\n"+
			"Nothing outside the sandbox is changed.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	dir := fs.Arg(0)

	t, err := tf.find()
	if err != nil {
		return report(stderr, err)
	}
	e := t.evaluator()
	var res *evaluate.Result
	if *twice {
		res, err = e.EvaluateTwice(ctx, dir)
	} else {
		res, err = e.Evaluate(ctx, dir)
	}
	if err != nil {
		return report(stderr, err)
	}

	if *asJSON {
		fmt.Fprintf(stdout, "%s\n", res.Graph.Canonical())
		return 0
	}
	printSummary(stdout, dir, res, *twice)
	var site *sitedef.Site // a provider's targets are templates over its resources' fields
	ps, err := declaredProviders(ctx, site, dir, t)
	if err != nil {
		return report(stderr, err)
	}
	if err := checkProviderNames(ps, res.Graph); err != nil {
		return report(stderr, err)
	}
	renderMayNeed(stdout, site, ps, res.Graph)
	if s := strings.TrimSpace(res.Stderr); s != "" {
		fmt.Fprintf(stderr, "diagnostics from the declaration:\n%s\n", indent(s, "  "))
	}
	return 0
}

func printSummary(w io.Writer, dir string, res *evaluate.Result, twice bool) {
	n := len(res.Graph.Resources)
	fmt.Fprintf(w, "%s: %d resource%s\n", dir, n, plural(n))
	names := make([]string, len(res.Imports))
	for i, im := range res.Imports {
		names[i] = im.Name
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "  graph\t%s\n", res.Digest)
	if twice {
		fmt.Fprintf(tw, "  \t(evaluated twice, same digest)\n")
	}
	fmt.Fprintf(tw, "  wasm\t%s\n", res.WasmDigest)
	fmt.Fprintf(tw, "  toolchain\temela %s, wasmtime %s\n", res.Versions.Emela, res.Versions.Wasmtime)
	fmt.Fprintf(tw, "  imports\t%s (all allowed)\n", strings.Join(names, ", "))
	tw.Flush()
	if n == 0 {
		fmt.Fprintln(w, "\n  nothing is declared")
		return
	}
	fmt.Fprintln(w)
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, r := range res.Graph.Sorted() {
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", r.Kind, r.Name, describe(r))
	}
	tw.Flush()
	// What main gave role Pomes, and what each declared through it (checked when the graph was).
	if gs := res.Graph.Grants; len(gs) > 0 {
		fmt.Fprintf(w, "\ngiven to role Pomes (nodes.Nodes: they declare only these kinds on these nodes):\n")
		for _, g := range gs {
			fmt.Fprintf(w, "  %s: %d resource%s declared through it\n", g, len(g.Resources), plural(len(g.Resources)))
		}
	}
	// What is valid but probably not meant: shown while writing, not only in the plan.
	if ws := res.Graph.Warnings(); len(ws) > 0 {
		fmt.Fprintf(w, "\nwarnings (the plan shows them with their resources):\n")
		for _, x := range ws {
			fmt.Fprintf(w, "  %s %s: %s\n", x.Code, x.Resource, x.Message)
			if x.Hint != "" {
				fmt.Fprintf(w, "    hint: %s\n", x.Hint)
			}
		}
	}
}

// describe is the resource in a few words, and where its texts were read from.
func describe(r graph.Resource) string {
	s := describeSpec(r)
	for _, member := range slices.Sorted(maps.Keys(r.Sources)) {
		s += fmt.Sprintf(" (%s from %s)", member, r.Sources[member])
	}
	return s
}

func describeSpec(r graph.Resource) string {
	switch r.Kind {
	case graph.KindNodePackage:
		s := r.NodePackage
		return fmt.Sprintf("package %s present on %s", s.Package, s.Node)
	case graph.KindNodeService:
		s := r.NodeService
		return fmt.Sprintf("service %s %s, %s on %s", s.Service,
			choose(s.Enabled, "enabled", "disabled"), choose(s.Running, "running", "stopped"), s.Node)
	case graph.KindNodeMamelet:
		m := r.NodeMamelet
		return fmt.Sprintf("mamelet %s(sha256 %s…) on %s", choose(m.Version != "", m.Version+" ", ""), m.SHA256[:12], m.Node)
	}
	if d, ok := graph.KindOf(r.Kind); ok && r.Ext != nil && d.Describe != nil {
		return d.Describe(r.Ext)
	}
	if p := r.Provided; p != nil {
		return fmt.Sprintf("via provider %s: %s", p.Provider, p.Spec)
	}
	return ""
}

// report prints an error for a person and returns the exit code: 1 when the declaration was
// rejected or could not be evaluated.
func report(w io.Writer, err error) int {
	var ge *graph.Error
	var ee *evaluate.Error
	var te told
	switch {
	case errors.As(err, &te):
		fmt.Fprintln(w, te.text)
	case errors.As(err, &ge):
		fmt.Fprintf(w, "the declaration produced an invalid graph (%d problem%s):\n\n", len(ge.Problems), plural(len(ge.Problems)))
		for _, p := range ge.Problems {
			fmt.Fprintf(w, "%s\n\n", indent(p.String(), "  "))
		}
	case errors.As(err, &ee):
		fmt.Fprintf(w, "evaluation failed at the %s step:\n\n%s\n", ee.Stage, indent(ee.Error(), "  "))
	default:
		fmt.Fprintf(w, "mamela: %v\n", err)
	}
	return 1
}

func defaultPomeCache() string {
	if v := os.Getenv("EMELA_POME_CACHE"); v != "" {
		return v
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".emela", "pomes")
	}
	return ""
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func indent(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = prefix + l
		}
	}
	return strings.Join(lines, "\n")
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func choose(b bool, yes, no string) string {
	if b {
		return yes
	}
	return no
}

// checkProviderNames refuses, before a plan, a resource whose provider none of the declaration's
// Pomes provides (a misspelt `providers.Provider("...")`), or whose kind is not that provider's (a
// provider opened for another provider's Pome). The plan refuses them too, once it runs the
// providers; this says it while the declaration is written, offline.
func checkProviderNames(ps spec.Providers, g *graph.Graph) error {
	var names []string
	for _, m := range ps {
		if m.API != "" || len(m.APIs) > 0 || slices.ContainsFunc(m.Kinds, func(k protocol.Kind) bool { return len(k.Spec) > 0 }) {
			names = append(names, m.Provider)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	var problems []graph.Problem
	for _, r := range g.Sorted() {
		if r.Provided == nil {
			continue
		}
		i := slices.IndexFunc(ps, func(m spec.Manifest) bool { return m.Provider == r.Provided.Provider })
		if i < 0 {
			problems = append(problems, graph.Problem{Code: graph.CodeUnknownProvider, Path: r.ID(),
				Message: fmt.Sprintf("it is declared through providers.Provider(%q), which none of the declaration's Pomes provides", r.Provided.Provider),
				Hint:    fmt.Sprintf("open the provider by the name its Pome's manifest gives (%s), or add the provider's Pome to Pome.toml", strings.Join(names, ", "))})
			continue
		}
		if !slices.ContainsFunc(ps[i].Kinds, func(k protocol.Kind) bool { return k.Kind == r.Kind }) {
			owner := ""
			for _, m := range ps {
				if slices.ContainsFunc(m.Kinds, func(k protocol.Kind) bool { return k.Kind == r.Kind }) {
					owner = m.Provider
				}
			}
			hint := "give each provider's Pome the provider opened for it"
			if owner != "" {
				hint = fmt.Sprintf("%s is a kind of provider %s: open providers.Provider(%q) for the Pome that declares it", r.Kind, owner, owner)
			}
			problems = append(problems, graph.Problem{Code: graph.CodeUnknownProvider, Path: r.ID(),
				Message: fmt.Sprintf("it is declared through providers.Provider(%q), whose provider has no kind %s", r.Provided.Provider, r.Kind),
				Hint:    hint})
		}
	}
	if len(problems) > 0 {
		return &graph.Error{Problems: problems}
	}
	return nil
}
