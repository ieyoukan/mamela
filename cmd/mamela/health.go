package main

import (
	"context"
	"encoding/json/v2"
	"flag"
	"fmt"
	"io"

	"github.com/ieyoukan/mamela/internal/health"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/store"
	"github.com/ieyoukan/mamela/provider/protocol"
)

// runHealth says how the declared resources are doing (ADR 0020): it evaluates the declaration,
// observes (the providers read, mamelet's last reports are read from the database), runs the
// providers' guards (read-only, as `mamela guard`) and computes the health. It saves no plan,
// publishes nothing to mamelet, approves and applies nothing.
func runHealth(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mamela health", flag.ContinueOnError)
	fs.SetOutput(stderr)
	db := fs.String("db", envOr("MAMELA_DB", defaultDB), "state database (SQLite), read for mamelet's reports and what Mamela made")
	sitePath := addSiteFlag(fs)
	providersFile := addProvidersFlag(fs)
	policyFile := fs.String("policy", "", "policy JSON file (default: the built-in conservative policy)")
	asJSON := fs.Bool("json", false, "print the "+health.Schema+" JSON")
	noGuard := fs.Bool("no-guard", false, "do not run the providers' guards")
	tf := addToolFlags(fs)
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: mamela health [flags] <pome-dir>\n\n"+
			"Says how the declared resources are doing: ok, degraded, unhealthy or unknown, with reasons (ADR 0020).\n"+
			"It observes as a plan does and runs the providers' guards (read-only); it saves no plan and changes\n"+
			"nothing. Exit status 1 when anything is degraded or unhealthy.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	st, err := openStore(ctx, *db)
	if err != nil {
		return report(stderr, err)
	}
	defer st.Close()
	r, err := declarationHealth(ctx, st, fs.Arg(0), healthOptions{SitePath: *sitePath, ProvidersFile: *providersFile,
		PolicyFile: *policyFile, Tools: tf.find, Guards: !*noGuard})
	if err != nil {
		return report(stderr, err)
	}
	if *asJSON {
		out, err := json.Marshal(r, json.Deterministic(true))
		if err != nil {
			return report(stderr, err)
		}
		fmt.Fprintf(stdout, "%s\n", out)
	} else {
		plan.RenderHealth(stdout, r)
	}
	if r.State == health.Degraded || r.State == health.Unhealthy {
		return 1
	}
	return 0
}

// healthOptions say what a health check reads besides the declaration.
type healthOptions struct {
	SitePath      string
	ProvidersFile string
	PolicyFile    string
	Tools         func() (tools, error)
	Guards        bool // run the providers' guards (read-only)
}

// declarationHealth evaluates the declaration in dir, observes the world as a plan does and computes
// its health. It writes nothing: no plan, no claim, nothing for mamelet.
func declarationHealth(ctx context.Context, st *store.Store, dir string, o healthOptions) (health.Report, error) {
	t, err := o.Tools()
	if err != nil {
		return health.Report{}, err
	}
	res, err := t.evaluator().Evaluate(ctx, dir)
	if err != nil {
		return health.Report{}, err
	}
	if _, err := checkTrust(dir, t, o.ProvidersFile); err != nil {
		return health.Report{}, err
	}
	rt, err := startProviders(ctx, dir, t, o.ProvidersFile)
	if err != nil {
		return health.Report{}, err
	}
	defer rt.Close()
	if err := setRecords(ctx, rt, st); err != nil {
		return health.Report{}, err
	}
	rt.SetStack(res.Stack)
	if err := rt.CheckGraph(res.Graph); err != nil {
		return health.Report{}, err
	}
	site, err := loadSite(o.SitePath)
	if err != nil {
		return health.Report{}, err
	}
	if err := site.Resolve(res.Stack, res.Graph); err != nil {
		return health.Report{}, err
	}
	if site != nil && site.Boundaries != nil {
		if _, err := site.CheckBoundary(res.Stack, capsOf(res.Graph, rt.Manifests())); err != nil {
			return health.Report{}, err
		}
	}
	snap, err := (&node.Provider{Store: st, Clock: wallClock}).Observe(ctx)
	if err != nil {
		return health.Report{}, err
	}
	pol, err := currentPolicy(site, o.PolicyFile)
	if err != nil {
		return health.Report{}, err
	}
	rt.SetLimits(siteLimits(site))
	provided, err := rt.Observe(ctx, res.Graph, snap.AsOf)
	if err != nil {
		return health.Report{}, err
	}
	snap.Stack = res.Stack
	snap.AddProvided(provided)
	in := plan.HealthInputs{Provided: rt.Health()}
	if o.Guards {
		for _, g := range rt.Guard(ctx, protocol.GuardBefore, nil, nil) {
			in.Guards = append(in.Guards, plan.GuardFindings{Provider: g.Provider, Findings: g.Result.Findings, Err: g.Err})
		}
	}
	return plan.Health(res.Graph, snap, pol, in), nil
}
