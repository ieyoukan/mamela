// Package reconcile carries out an approved plan through a Provider, safely:
//
//   - the plan is re-derived from its stored inputs (never trusted as stored text);
//   - the world is observed again right before acting, and a resource whose situation differs
//     from what the plan assumed is not touched (the plan must be made again);
//   - Denied operations never run; ApprovalRequired ones run only with a valid approval of that
//     exact plan digest;
//   - intent is written to the journal before every side effect, each operation is claimed under a
//     lease, and an operation whose outcome is unknown stops the run until the world is observed
//     again. Exactly-once execution is never assumed: completion is confirmed by observation.
package reconcile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/state"
	"github.com/ieyoukan/mamela/internal/store"
)

// CodeStale is the reason code (MAM-REC-0002, docs/reason-codes.md) of a run that stopped because the
// world was not what the plan assumed: nothing was changed for it, and the plan is made again.
const CodeStale = "MAM-REC-0002"

// Reason codes of runs that stopped before changing what was approved (docs/reason-codes.md).
const (
	// CodeUnobservable (MAM-REC-0008): the world could not be observed right before a deletion.
	CodeUnobservable = "MAM-REC-0008"
	// CodeApplyBusy (MAM-REC-0009): another apply holds this database.
	CodeApplyBusy = "MAM-REC-0009"
	// CodePolicyChanged (MAM-REC-0010): the plan was made under another policy than the one in force.
	CodePolicyChanged = "MAM-REC-0010"
	// CodeRevoked (MAM-REC-0011): the approval was revoked while the plan was being applied.
	CodeRevoked = "MAM-REC-0011"
)

// ErrUnknownOutcome is returned by a Provider when it cannot tell whether an operation took
// effect (a timeout, a lost connection). The reconciler then stops and re-observes next time.
var ErrUnknownOutcome = errors.New("outcome unknown")

// ErrPartlyDone is returned by a Provider when an operation failed after some of its changes took
// effect (or may have): neither a clean failure nor unknown as a whole. The reconciler stops, and
// the next run observes before doing anything, so the operation continues from what is there.
var ErrPartlyDone = errors.New("partly done")

// Step is one operation handed to a provider.
type Step struct {
	OperationID string // stable idempotency key: the same plan, resource and operation give the same ID
	PlanDigest  string
	Op          policy.Op
	Resource    graph.Resource // the desired resource
	// Approved is the resource's change in the approved plan. A provider acts on what was approved
	// (for example the exact apt change set), never on a newer observation.
	Approved plan.Change
}

// Provider observes and changes the real world.
type Provider interface {
	Observe(ctx context.Context) (state.Snapshot, error)
	Apply(ctx context.Context, step Step) error
}

// Outcome is what happened to one operation in a run.
type Outcome string

const (
	OutcomeDone          Outcome = "done"           // executed and reported successful
	OutcomeAlreadyDone   Outcome = "already-done"   // observation shows the effect; not executed again
	OutcomeNeedsApproval Outcome = "needs-approval" // not executed: no valid approval of this plan
	OutcomeDenied        Outcome = "denied"         // never executed
	OutcomeBusy          Outcome = "busy"           // another worker holds the operation
	OutcomeFailed        Outcome = "failed"         // executed and known not to have taken effect
	OutcomeUnknown       Outcome = "unknown"        // executed, outcome unknown
	OutcomePartial       Outcome = "partly-done"    // failed after some of its changes took effect
)

// StepReport is one line of a run report.
type StepReport struct {
	Resource string
	Op       policy.Op
	Outcome  Outcome
	Detail   string
}

// Stop explains why a run stopped early. Code is a stable reason code.
type Stop struct {
	Code    string
	Message string
	Hint    string
}

// Report is the result of a run.
type Report struct {
	PlanDigest string
	Steps      []StepReport
	Stopped    *Stop
	Remaining  *plan.Plan // fresh observation after this phase; success is not necessarily convergence
	// RemainingErr says why Remaining is missing: the observation after the operations failed.
	// The operations' outcomes above stand; only whether the declaration converged is unknown.
	RemainingErr string
}

// Reconciler applies plans.
type Reconciler struct {
	Store    *store.Store
	Provider Provider
	Owner    string        // identity of this worker in the journal
	Lease    time.Duration // how long a claim lasts without being finished
	// Providers is the digest of the contracts of the providers this run uses
	// (spec.Providers.Digest). A plan made for other providers is not applied.
	Providers string
	// PolicyDigest is the digest of the policy in force now (policy.Policy.Digest). A plan made under
	// another policy is not applied: its approval was a judgment under the old one (a policy that
	// since retains what it deleted, a node it since protects). "" asks for no check; mamela always
	// sets it.
	PolicyDigest string
	// Prune, when set, takes away what the plan's declaration no longer has from what the providers
	// were once allowed to do (the node provider's permissions). It runs once, at the start of the
	// apply of an approved plan, after the plan's checks and before any operation: the declaration of
	// an approved plan is the one in force, while a plan that nobody approved (a pull request) is
	// only a candidate and takes nothing away. It returns what it changed, for the event log.
	Prune func(ctx context.Context, declaration *graph.Graph) (changed []string, err error)
}

// OperationID is the idempotency key of one operation of one plan.
func OperationID(planDigest, resource string, op policy.Op) string {
	sum := sha256.Sum256([]byte(planDigest + "\x00" + resource + "\x00" + string(op)))
	return "op-" + hex.EncodeToString(sum[:12])
}

func orNone(s string) string {
	if s == "" {
		return "(none recorded)"
	}
	return s
}

// Apply runs the plan identified by digest as far as it safely can.
func (r *Reconciler) Apply(ctx context.Context, planDigest string) (*Report, error) {
	p, in, err := r.Store.LoadPlan(ctx, planDigest)
	if err != nil {
		return nil, err
	}
	rep := &Report{PlanDigest: planDigest}
	if in.Providers != r.Providers {
		rep.Stopped = &Stop{Code: "MAM-REC-0007",
			Message: fmt.Sprintf("the plan was made for providers %s, but this Mamela has %s; its approval does not cover them",
				orNone(in.Providers), orNone(r.Providers)),
			Hint: "make the plan again (mamela plan) and review and approve the new one"}
		return rep, nil
	}
	if r.PolicyDigest != "" && in.Policy.Digest() != r.PolicyDigest {
		rep.Stopped = &Stop{Code: CodePolicyChanged,
			Message: fmt.Sprintf("the plan was made under policy %s, but the policy in force is %s; its approval does not cover the current policy",
				in.Policy.Digest(), r.PolicyDigest),
			Hint: "make the plan again (mamela plan) and review and approve the new one; if this is not the policy file the plan was made with, name it with --policy"}
		r.event(ctx, planDigest, "", "conflict", rep.Stopped.Message)
		return rep, nil
	}

	// One apply at a time on this database. Everything below rests on a world observed once: a
	// second apply (the CLI beside mamela api, or two plans approved at once) that observed it before
	// the first one's changes would send the same create again. The operating system frees the lock
	// when its holder dies, so a crashed apply keeps no one out.
	lock, holder, err := r.Store.LockApply(r.Owner, planDigest)
	if errors.Is(err, store.ErrApplyBusy) {
		if holder == "" {
			holder = "another program"
		}
		rep.Stopped = &Stop{Code: CodeApplyBusy,
			Message: fmt.Sprintf("another apply is running on this database (%s); applies run one at a time, each on a world observed after the one before it", holder),
			Hint:    "wait for it to finish, then run apply again"}
		return rep, nil
	}
	if err != nil {
		return nil, err
	}
	defer lock.Release()

	approval, err := r.Store.ValidApproval(ctx, planDigest)
	if err != nil {
		return nil, err
	}

	if approval != nil && r.Prune != nil {
		changed, err := r.Prune(ctx, in.Revision)
		if err != nil {
			return nil, fmt.Errorf("take away what the declaration no longer has (nothing was changed): %w", err)
		}
		if len(changed) > 0 {
			r.event(ctx, planDigest, "", "pruned", "took away the permissions of what the approved declaration no longer has, on "+strings.Join(changed, ", "))
		}
	}

	fresh, err := r.Provider.Observe(ctx)
	if err != nil {
		return nil, fmt.Errorf("observe before applying: %w", err)
	}
	if _, err := r.Store.PutSnapshot(ctx, fresh); err != nil {
		return nil, err
	}
	r.event(ctx, planDigest, "", "observed", "observed the world before applying (snapshot "+fresh.Digest()+")")
	now := plan.BuildFor(in.Revision, fresh, in.Policy, in.Providers)
	desired := map[string]graph.Resource{}
	for _, res := range slices.Concat(in.Revision.Resources, plan.Releases(in.Revision, in.Snapshot)) {
		desired[res.ID()] = res
	}

	// Operations run in phases: late ones after all others (every machine of the run is created
	// before any is started, so that no first boot competes with another machine's disk import; a
	// boot that waits too long for its disk ends in emergency mode), and deletions last of all: a
	// change that failed has stopped the run before anything is deleted.
	for phase := range 3 {
		for _, full := range p.Changes {
			if full.Status != plan.StatusChange {
				continue
			}
			c := full
			c.Operations = slices.DeleteFunc(slices.Clone(full.Operations), func(o plan.Operation) bool { return opPhase(full, o) != phase })
			if len(c.Operations) == 0 {
				continue
			}
			id := c.ID()
			switch {
			case c.Verdict == policy.Denied && full.Held():
				r.addAll(rep, c, OutcomeDenied, "held: observe-only (MAM-POL-0312); Mamela never runs it")
				continue
			case c.Verdict == policy.Denied:
				r.addAll(rep, c, OutcomeDenied, "denied by policy; Mamela never runs it")
				continue
			case c.Verdict == policy.ApprovalRequired && approval == nil:
				r.addAll(rep, c, OutcomeNeedsApproval, "approve plan "+planDigest+" to run it")
				continue
			}
			if c.Verdict == policy.ApprovalRequired {
				// Revoking an approval stops what has not begun, even in a run that has.
				revoked, err := r.Store.ApprovalRevoked(ctx, approval.ID)
				if err != nil {
					return nil, err
				}
				if revoked {
					rep.Stopped = &Stop{Code: CodeRevoked,
						Message: fmt.Sprintf("the approval of plan %s was revoked while it was being applied; %s and what follows did not run", planDigest, id),
						Hint:    "if the plan is still wanted, approve it again (mamela approve); otherwise make a new plan"}
					r.event(ctx, planDigest, id, "conflict", rep.Stopped.Message)
					return rep, nil
				}
			}

			if full.Removes {
				// A deletion is decided on the world as it is right now. Everything before it (an image
				// import takes hours) may have changed the object: that is not known from the observation
				// this run began with.
				if stop, err := r.beforeDeleting(ctx, planDigest, id, &fresh); err != nil {
					return nil, err
				} else if stop != nil {
					rep.Stopped = stop
					return rep, nil
				}
				now = plan.BuildFor(in.Revision, fresh, in.Policy, in.Providers)
			}
			current, found := findChange(now, id)
			if gone(c, fresh) {
				// A deleted object is no longer in the plan: the provider finishes what follows
				// the deletion (it may have been done by an earlier run).
				found, current = true, c
			}
			if found && current.Status == plan.StatusInSync {
				// The effect is already visible (a previous run finished, or its response was lost).
				for _, op := range c.Operations {
					opID := OperationID(planDigest, id, op.Op)
					if _, err := r.Store.Intend(ctx, opID, planDigest, id, string(op.Op)); err != nil {
						return nil, err
					}
					if err := r.releaseIfWorkerGone(ctx, planDigest, id, opID); err != nil {
						return nil, err
					}
					if err := r.Store.Confirm(ctx, opID, "confirmed by observation"); err != nil {
						return nil, err
					}
					o, err := r.Store.Operation(ctx, opID)
					if err != nil {
						return nil, err
					}
					if o.Stage != store.StageSucceeded {
						rep.add(id, op.Op, OutcomeBusy, "another worker holds this operation")
						rep.Stopped = &Stop{Code: "MAM-REC-0005", Message: "another worker is applying this plan",
							Hint: "wait for it to finish, then run apply again"}
						return rep, nil
					}
					rep.add(id, op.Op, OutcomeAlreadyDone, "observation shows it is done")
				}
				continue
			}
			if !found || !partOf(current, full) {
				rep.Stopped = &Stop{Code: CodeStale,
					Message: fmt.Sprintf("%s is no longer as the plan assumed; nothing more was changed", id),
					Hint:    "make a new plan from a fresh observation and review it"}
				if full.Removes {
					rep.Stopped.Message = fmt.Sprintf("%s is no longer as the plan assumed (it changed since the plan, or while this run was in progress); it was not deleted", id)
				}
				r.event(ctx, planDigest, id, "conflict", rep.Stopped.Message)
				return rep, nil
			}

			for _, op := range c.Operations {
				opID := OperationID(planDigest, id, op.Op)
				if !slices.ContainsFunc(current.Operations, func(o plan.Operation) bool { return o.Op == op.Op }) {
					// Part of the approved change is already visible (an earlier run did it, or its
					// answer was lost): confirm it by observation instead of doing it again.
					if _, err := r.Store.Intend(ctx, opID, planDigest, id, string(op.Op)); err != nil {
						return nil, err
					}
					if err := r.Store.Confirm(ctx, opID, "confirmed by observation"); err != nil {
						return nil, err
					}
					rep.add(id, op.Op, OutcomeAlreadyDone, "observation shows it is done")
					continue
				}
				o, err := r.Store.Intend(ctx, opID, planDigest, id, string(op.Op))
				if err != nil {
					return nil, err
				}
				if err := r.releaseIfWorkerGone(ctx, planDigest, id, opID); err != nil {
					return nil, err
				}
				if o.Stage == store.StageSucceeded {
					rep.add(id, op.Op, OutcomeAlreadyDone, "the journal shows it succeeded")
					continue
				}
				claimed, err := r.Store.Claim(ctx, opID, r.Owner, r.Lease)
				if err != nil {
					return nil, err
				}
				if !claimed {
					rep.add(id, op.Op, OutcomeBusy, "another worker holds this operation")
					rep.Stopped = &Stop{Code: "MAM-REC-0005", Message: "another worker is applying this plan",
						Hint: "wait for it to finish, then run apply again"}
					return rep, nil
				}
				r.event(ctx, planDigest, id, "started", fmt.Sprintf("%s started (operation %s)", op.Op, opID))
				applyErr := r.Provider.Apply(ctx, Step{OperationID: opID, PlanDigest: planDigest, Op: op.Op, Resource: desired[id], Approved: full})
				switch {
				case applyErr == nil:
					if err := r.Store.Finish(ctx, opID, r.Owner, store.StageSucceeded, ""); err != nil {
						return nil, err
					}
					rep.add(id, op.Op, OutcomeDone, "")
					r.event(ctx, planDigest, id, "succeeded", string(op.Op)+" succeeded")
				case errors.Is(applyErr, ErrPartlyDone):
					// Recorded like an unknown outcome: it must be observed before it is retried.
					if err := r.Store.Finish(ctx, opID, r.Owner, store.StageUnknown, applyErr.Error()); err != nil {
						return nil, err
					}
					rep.add(id, op.Op, OutcomePartial, applyErr.Error())
					rep.Stopped = &Stop{Code: "MAM-REC-0006",
						Message: fmt.Sprintf("%s on %s failed after some of its changes took effect: %v", op.Op, id, applyErr),
						Hint:    "fix the cause, then run apply again: it observes first and continues from what is there"}
					r.event(ctx, planDigest, id, "partly-done", rep.Stopped.Message)
					return rep, nil
				case errors.Is(applyErr, ErrUnknownOutcome):
					if err := r.Store.Finish(ctx, opID, r.Owner, store.StageUnknown, applyErr.Error()); err != nil {
						return nil, err
					}
					rep.add(id, op.Op, OutcomeUnknown, applyErr.Error())
					rep.Stopped = &Stop{Code: "MAM-REC-0003",
						Message: fmt.Sprintf("the outcome of %s on %s is unknown; Mamela does not assume it succeeded", op.Op, id),
						Hint:    "run apply again: it observes first and either confirms the result or retries"}
					r.event(ctx, planDigest, id, "unknown", rep.Stopped.Message)
					return rep, nil
				default:
					if err := r.Store.Finish(ctx, opID, r.Owner, store.StageFailed, applyErr.Error()); err != nil {
						return nil, err
					}
					rep.add(id, op.Op, OutcomeFailed, applyErr.Error())
					rep.Stopped = &Stop{Code: "MAM-REC-0004",
						Message: fmt.Sprintf("%s on %s failed: %v", op.Op, id, applyErr),
						Hint:    "fix the cause, then run apply again; the failed operation is retried"}
					r.event(ctx, planDigest, id, "failed", rep.Stopped.Message)
					return rep, nil
				}
			}
		}
	}
	fresh, err = r.Provider.Observe(ctx)
	if err != nil {
		rep.RemainingErr = err.Error()
		return rep, nil
	}
	rep.Remaining = plan.BuildFor(in.Revision, fresh, in.Policy, in.Providers)
	return rep, nil
}

// beforeDeleting observes the world again, right before one deletion, and keeps the observation (in
// fresh and in the store, like the first). It stops the run, with a reason, if the world cannot be
// observed.
func (r *Reconciler) beforeDeleting(ctx context.Context, planDigest, id string, fresh *state.Snapshot) (*Stop, error) {
	snap, err := r.Provider.Observe(ctx)
	if err != nil {
		stop := &Stop{Code: CodeUnobservable,
			Message: fmt.Sprintf("%s was not deleted: the world could not be observed again right before it (%v)", id, err),
			Hint:    "run apply again when the provider answers: it observes first, and deletes only what it then finds as approved"}
		r.event(ctx, planDigest, id, "conflict", stop.Message)
		return stop, nil
	}
	if _, err := r.Store.PutSnapshot(ctx, snap); err != nil {
		return nil, err
	}
	r.event(ctx, planDigest, id, "observed", "observed the world again before deleting "+id+" (snapshot "+snap.Digest()+")")
	*fresh = snap
	return nil, nil
}

// releaseIfWorkerGone frees an operation claimed by a worker that no longer exists, so that a
// crashed apply does not keep the next one waiting for the claim's lease (hours: an apply can wait
// for an image import). Its outcome is unknown, and the apply observes before it does anything.
func (r *Reconciler) releaseIfWorkerGone(ctx context.Context, planDigest, resource, opID string) error {
	o, err := r.Store.Operation(ctx, opID)
	if err != nil || o.Stage != store.StageStarted || !workerGone(o.Owner) {
		return err
	}
	if err := r.Store.Release(ctx, opID, o.Owner); err != nil {
		return err
	}
	r.event(ctx, planDigest, resource, "released", "the worker "+o.Owner+" is gone: its claim on "+opID+" was released")
	return nil
}

// opPhase is the phase an operation runs in: late ones after everything else but the deletions,
// which come last.
func opPhase(c plan.Change, op plan.Operation) int {
	switch {
	case c.Removes:
		return 2
	case op.Late:
		return 1
	}
	return 0
}

// gone reports whether the object a deletion is for is no longer there.
func gone(c plan.Change, fresh state.Snapshot) bool {
	if !c.Removes {
		return false
	}
	o, there := fresh.Provided[c.ID()]
	return !there || !o.Observed.Exists
}

func (r *Reconciler) addAll(rep *Report, c plan.Change, outcome Outcome, detail string) {
	for _, op := range c.Operations {
		rep.add(c.ID(), op.Op, outcome, detail)
	}
}

func (rep *Report) add(resource string, op policy.Op, outcome Outcome, detail string) {
	rep.Steps = append(rep.Steps, StepReport{Resource: resource, Op: op, Outcome: outcome, Detail: detail})
}

func (r *Reconciler) event(ctx context.Context, planDigest, resource, kind, message string) {
	// The event log is for people; failing to write it must not hide the real outcome.
	_ = r.Store.AppendEvent(ctx, planDigest, resource, kind, message)
}

func findChange(p *plan.Plan, id string) (plan.Change, bool) {
	for _, c := range p.Changes {
		if c.ID() == id {
			return c, true
		}
	}
	return plan.Change{}, false
}

// partOf reports whether the fresh change asks for what the approved one did, or for part of it:
// the same status, and every remaining diff and operation (with its verdict) was in the approved
// change. Anything new or different means the plan must be made again.
func partOf(fresh, approved plan.Change) bool {
	if fresh.Status != approved.Status || len(fresh.Operations) == 0 {
		return false
	}
	// A provider's change must still be exactly an approved one: the same requests, objects and
	// precondition. Anything else (a new version of the object, other values) needs a new plan.
	if fresh.Provider != approved.Provider || !plan.SameProviderChanges(fresh.ProviderChanges, approved.ProviderChanges) {
		return false
	}
	for _, d := range fresh.Diffs {
		if !slices.Contains(approved.Diffs, d) {
			return false
		}
	}
	for _, o := range fresh.Operations {
		if !slices.ContainsFunc(approved.Operations, func(x plan.Operation) bool {
			return x.Op == o.Op && x.Decision.Verdict == o.Decision.Verdict
		}) {
			return false
		}
	}
	return true
}
