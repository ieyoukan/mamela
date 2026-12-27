package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ieyoukan/mamela/internal/caps/capset"
	"github.com/ieyoukan/mamela/internal/plan"
	sitedef "github.com/ieyoukan/mamela/internal/site"
	"github.com/ieyoukan/mamela/internal/store"
	"github.com/ieyoukan/mamela/provider/protocol"
)

const defaultDB = ".mamela/state.db"

// claimWindow is how long a plan's creates are taken for other plans: as long as it can be
// approved and its approval used (an approval lasts an hour from when it is given).
const claimWindow = 2 * time.Hour

// wallClock is the only place the CLI reads the current time; planning itself never does.
var wallClock = func() time.Time { return time.Now().UTC() }

func openStore(ctx context.Context, path string) (*store.Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return store.Open(ctx, path, wallClock)
}

func runPlan(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mamela plan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	db := fs.String("db", envOr("MAMELA_DB", defaultDB), "state database (SQLite)")
	snapshotFile := fs.String("snapshot", "", "observed state as a snapshot JSON file (default: an empty world, observed now)")
	sitePath := addSiteFlag(fs)
	replay := fs.String("replay", "", "recompute a stored plan by digest and check that it is unchanged")
	tf := addToolFlags(fs)
	policyFile := fs.String("policy", "", "policy JSON file (default: the built-in conservative policy)")
	providersFile := addProvidersFlag(fs)
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: mamela plan [flags] <pome-dir>\n       mamela plan --replay <plan-digest>\n\n"+
			"Shows what would change, why, and what needs approval. Saves the plan so it can be approved.\n"+
			"Nothing outside the state database is changed. With a site that has a Control Plane, it also updates\n"+
			"what each node's mamelet observes (never what it may change: that takes an approved apply).\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}

	st, err := openStore(ctx, *db)
	if err != nil {
		return report(stderr, err)
	}
	defer st.Close()

	if *replay != "" {
		if fs.NArg() != 0 {
			fs.Usage()
			return 2
		}
		digest, err := st.ResolvePlanDigest(ctx, *replay)
		if err != nil {
			return report(stderr, err)
		}
		p, _, err := st.LoadPlan(ctx, digest)
		if errors.Is(err, store.ErrNotFound) {
			fmt.Fprintf(stderr, "no plan %s in %s\n", *replay, *db)
			return 1
		}
		if err != nil {
			fmt.Fprintf(stderr, "MAM-REC-0001: %v\n  hint: the stored plan or its inputs changed; do not apply it, make a new plan\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "plan %s recomputes to the same digest from its stored inputs\n\n", p.Digest)
		plan.Render(stdout, p)
		return 0
	}

	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	res, err := planDeclaration(ctx, st, fs.Arg(0), planOptions{SitePath: *sitePath, ProvidersFile: *providersFile,
		PolicyFile: *policyFile, SnapshotFile: *snapshotFile, Tools: tf.find})
	if err != nil {
		return report(stderr, err)
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(stderr, w)
	}
	p := res.Plan
	plan.Render(stdout, p)
	if res.Site != nil {
		renderPlanUses(stdout, res.Site, p, res.Graph, res.Policy, res.Manifests)
	}
	// How the resources are doing, from the same observation: not part of the plan or its digest,
	// and nothing is approved by it (ADR 0020). `mamela health` runs the guards too.
	fmt.Fprintln(stdout)
	plan.RenderHealth(stdout, res.Health)
	fmt.Fprintf(stdout, "\nSaved to %s. To approve: mamela approve --db %s %s\n", *db, shellQuote(*db), p.Digest)
	return 0
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

func runApprove(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runApproveWithInput(ctx, args, os.Stdin, stdout, stderr)
}

func runApproveWithInput(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mamela approve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	db := fs.String("db", envOr("MAMELA_DB", defaultDB), "state database (SQLite)")
	by := fs.String("by", envOr("USER", ""), "who approves")
	ttl := fs.Duration("ttl", time.Hour, "how long the approval stays valid")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: mamela approve [flags] [plan-digest]\n\n"+
			"With no plan-digest, lists plans waiting for approval (grouped by stack), shows the selected\n"+
			"plan and its capability difference, and asks y/N before approving.\n"+
			"The digest may be a prefix of 8 or more hex digits, as the commit status shows it.\n"+
			"Approves exactly this plan. Any change to the declaration, the observation or the policy makes a\n"+
			"different plan, which needs its own approval. Denied operations never run, approved or not.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 1 || *by == "" || *ttl <= 0 {
		fs.Usage()
		return 2
	}
	st, err := openStore(ctx, *db)
	if err != nil {
		return report(stderr, err)
	}
	defer st.Close()
	if fs.NArg() == 0 {
		return approveInteractive(ctx, st, stdin, stdout, stderr, *by, *ttl)
	}
	digest, err := st.ResolvePlanDigest(ctx, fs.Arg(0))
	if err != nil {
		return report(stderr, err)
	}
	return finishApprove(ctx, st, digest, *by, *ttl, stdout, stderr)
}

func finishApprove(ctx context.Context, st *store.Store, digest, by string, ttl time.Duration, stdout, stderr io.Writer) int {
	res, err := approvePlan(ctx, st, digest, by, ttl, true)
	if err != nil {
		return report(stderr, err)
	}
	if res.Approval.Kept {
		fmt.Fprintf(stdout, "MAM-APR-0002: %s is approved already, by %s until %s; this request by %s changed nothing (an approval is a record: it is not rewritten)\n"+
			"  hint: to change who approved it or until when, revoke it (mamela revoke) and approve it again\n",
			res.Approval.PlanDigest, res.Approval.Approver, res.Approval.ExpiresAt.Format(time.RFC3339), by)
	} else {
		fmt.Fprintf(stdout, "approved %s by %s until %s\n", res.Approval.PlanDigest, res.Approval.Approver, res.Approval.ExpiresAt.Format(time.RFC3339))
	}
	if n := len(res.Removed); n > 0 {
		fmt.Fprintf(stdout, "note: this plan DELETES %d object%s once applied: %s\n", n, plural(n), strings.Join(res.Removed, ", "))
	}
	if n := res.Denied; n > 0 {
		held := ""
		if res.Held > 0 {
			held = fmt.Sprintf(" (%d held by observe-only, MAM-POL-0312)", res.Held)
		}
		fmt.Fprintf(stdout, "note: %d change%s in this plan %s denied and will not run%s\n", n, plural(n), choose(n == 1, "is", "are"), held)
	}
	return 0
}

func approveInteractive(ctx context.Context, st *store.Store, stdin io.Reader, stdout, stderr io.Writer, by string, ttl time.Duration) int {
	pending, err := st.PendingPlans(ctx)
	if err != nil {
		return report(stderr, err)
	}
	var selectable []store.PendingPlan
	var unreadable []store.PendingPlan
	for _, pp := range pending {
		if pp.LoadErr != nil {
			unreadable = append(unreadable, pp)
			continue
		}
		selectable = append(selectable, pp)
	}
	if len(selectable) == 0 && len(unreadable) == 0 {
		fmt.Fprintln(stdout, "no plans waiting for approval")
		return 0
	}
	fmt.Fprintln(stdout, "Plans waiting for approval:")
	lastStack := "\x00"
	for i, pp := range selectable {
		stackLabel := pp.Stack
		if stackLabel == "" {
			stackLabel = "(no stack)"
		}
		if stackLabel != lastStack {
			fmt.Fprintf(stdout, "\nStack: %s\n", stackLabel)
			lastStack = stackLabel
		}
		flags := []string{fmt.Sprintf("%d change%s", pp.Changes, plural(pp.Changes))}
		if pp.Removals > 0 {
			flags = append(flags, fmt.Sprintf("DELETES %d", pp.Removals))
		}
		if pp.Blocked > 0 {
			flags = append(flags, fmt.Sprintf("%d blocked", pp.Blocked))
		}
		if pp.Waiting > 0 {
			flags = append(flags, fmt.Sprintf("%d waiting", pp.Waiting))
		}
		if pp.Superseded > 0 {
			flags = append(flags, fmt.Sprintf("+%d older plan%s", pp.Superseded, plural(pp.Superseded)))
		}
		summary := ""
		if len(pp.Resources) > 0 {
			const maxShow = 3
			shown := pp.Resources
			more := ""
			if len(shown) > maxShow {
				more = fmt.Sprintf(", +%d more", len(shown)-maxShow)
				shown = shown[:maxShow]
			}
			summary = " — " + strings.Join(shown, ", ") + more
		}
		fmt.Fprintf(stdout, "  [%d] %s  %s  (%s)%s\n", i+1, shortPlanDigest(pp.Digest), pp.CreatedAt.Format(time.RFC3339), strings.Join(flags, ", "), summary)
	}
	if len(unreadable) > 0 {
		fmt.Fprintf(stdout, "\nUnreadable plans (cannot be approved; re-plan with this version of mamela):\n")
		for _, pp := range unreadable {
			fmt.Fprintf(stdout, "  [!] %s  %s  %v\n", shortPlanDigest(pp.Digest), pp.CreatedAt.Format(time.RFC3339), pp.LoadErr)
		}
	}
	if len(selectable) == 0 {
		return 0
	}
	reader := bufio.NewReader(stdin)
	fmt.Fprintf(stdout, "\nSelect plan [1-%d, q to quit]: ", len(selectable))
	choice, err := reader.ReadString('\n')
	if err != nil && len(strings.TrimSpace(choice)) == 0 {
		fmt.Fprintln(stdout, "\nnot approved")
		return 0
	}
	choice = strings.TrimSpace(choice)
	if choice == "" || strings.EqualFold(choice, "q") {
		fmt.Fprintln(stdout, "not approved")
		return 0
	}
	idx, err := strconv.Atoi(choice)
	if err != nil || idx < 1 || idx > len(selectable) {
		fmt.Fprintf(stderr, "mamela approve: invalid selection %q (expected 1-%d or q)\n", choice, len(selectable))
		return 2
	}
	selected := selectable[idx-1]
	fmt.Fprintln(stdout)
	plan.Render(stdout, selected.Plan)
	if len(selected.Deleted) > 0 {
		fmt.Fprintf(stdout, "\nWARNING: this plan DELETES %d object%s once applied: %s\n", len(selected.Deleted), plural(len(selected.Deleted)), strings.Join(selected.Deleted, ", "))
	}
	fmt.Fprintln(stdout, "\nCapabilities:")
	printApprovalCapabilities(ctx, st, selected, stdout)
	fmt.Fprintf(stdout, "\nApprove %s by %s for %s? [y/N]: ", shortPlanDigest(selected.Digest), by, ttl)
	answer, err := reader.ReadString('\n')
	if err != nil && len(strings.TrimSpace(answer)) == 0 {
		fmt.Fprintln(stdout, "\nnot approved")
		return 0
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	if answer != "y" && answer != "yes" {
		fmt.Fprintln(stdout, "not approved")
		return 0
	}
	return finishApprove(ctx, st, selected.Digest, by, ttl, stdout, stderr)
}

func printApprovalCapabilities(ctx context.Context, st *store.Store, pp store.PendingPlan, stdout io.Writer) {
	lines, ok, err := st.PlanCapabilities(ctx, pp.Digest)
	if err != nil {
		fmt.Fprintf(stdout, "  (could not read recorded capabilities: %v)\n", err)
		return
	}
	if !ok {
		fmt.Fprintln(stdout, "  (not recorded for this plan; re-plan with this version of mamela to inspect the capability diff)")
		return
	}
	baseDigest, baseLines, hasBase, err := st.LastAppliedCapabilities(ctx, pp.Stack, pp.Digest)
	if err != nil {
		fmt.Fprintf(stdout, "  (could not read previous applied capabilities: %v)\n", err)
		return
	}
	if !hasBase {
		fmt.Fprintf(stdout, "  no previously applied plan with recorded capabilities for stack %q (%d capability line%s in this plan)\n",
			pp.Stack, len(lines), plural(len(lines)))
		return
	}
	diff := capset.Compare(capset.SetOfLines(baseLines), capset.SetOfLines(lines))
	cd := capset.ClassifyDiff(diff)
	if cd.Empty() {
		fmt.Fprintf(stdout, "  no capability changes since applied plan %s\n", shortPlanDigest(baseDigest))
		return
	}
	fmt.Fprintf(stdout, "  compared with applied plan %s:\n", shortPlanDigest(baseDigest))
	capset.WriteClassifiedDiff(stdout, cd)
}

func shortPlanDigest(d string) string {
	h := strings.TrimPrefix(d, "sha256:")
	if len(h) > 12 {
		return "sha256:" + h[:12]
	}
	return d
}

// siteRefusals says which machines the plan would create with a network the site does not allow:
// providers' machines whose seed names a network (ADR 0004).
func siteRefusals(site *sitedef.Site, p *plan.Plan) []string {
	var out []string
	for _, c := range p.Changes {
		for _, pc := range c.ProviderChanges {
			for _, a := range pc.Artifacts {
				if a.Kind == protocol.ArtifactSeed && a.Network != nil {
					if err := site.Allows(a.Node, graphNetwork(*a.Network)); err != nil {
						out = append(out, err.Error())
					}
				}
			}
		}
	}
	return out
}
