package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
)

// SavePlanCapabilities stores the capability lines computed for a plan (ADR 0021) alongside its
// stack name, idempotently, so interactive host approval can show capability differences without
// starting providers or re-evaluating the declaration.
func (s *Store) SavePlanCapabilities(ctx context.Context, planDigest, stack string, lines []string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO plan_capabilities(plan_digest, stack, lines) VALUES(?, ?, ?) ON CONFLICT(plan_digest) DO NOTHING`,
		planDigest, stack, strings.Join(lines, "\n"))
	return err
}

// PlanCapabilities returns the capability lines recorded for a plan, if any.
func (s *Store) PlanCapabilities(ctx context.Context, planDigest string) (lines []string, ok bool, err error) {
	var raw string
	err = s.db.QueryRowContext(ctx, `SELECT lines FROM plan_capabilities WHERE plan_digest = ?`, planDigest).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return splitCapLines(raw), true, nil
}

// LastAppliedCapabilities returns the capabilities of the most recently applied plan (one with at
// least one Succeeded operation) for stack, excluding excludeDigest.
func (s *Store) LastAppliedCapabilities(ctx context.Context, stack, excludeDigest string) (baseDigest string, lines []string, ok bool, err error) {
	var raw string
	err = s.db.QueryRowContext(ctx, `SELECT pc.plan_digest, pc.lines
FROM plan_capabilities pc
JOIN plans p ON p.digest = pc.plan_digest
WHERE pc.stack = ? AND pc.plan_digest <> ?
  AND EXISTS (SELECT 1 FROM operations o WHERE o.plan_digest = p.digest AND o.stage = 'Succeeded')
ORDER BY p.created_ms DESC, p.digest ASC
LIMIT 1`, stack, excludeDigest).Scan(&baseDigest, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	return baseDigest, splitCapLines(raw), true, nil
}

func splitCapLines(raw string) []string {
	if raw == "" {
		return []string{}
	}
	return strings.Split(raw, "\n")
}

// PendingPlan is a saved plan that has changes (or deletions) to approve, no currently valid
// approval, and no recorded operation yet.
type PendingPlan struct {
	Digest         string
	RevisionDigest string
	Stack          string
	CreatedAt      time.Time
	Changes        int
	Removals       int
	Blocked        int
	Waiting        int
	Held           int
	Superseded     int // older pending plans of the same (stack, revision) omitted from the list
	Deleted        []string
	Resources      []string
	Plan           *plan.Plan
	// LoadErr is set when a stored plan cannot be recomputed (tampering or version mismatch).
	LoadErr error
}

// PendingPlans lists saved plans waiting for approval, grouped by stack (unnamed stack last) and
// ordered newest first within each stack. Multiple pending plans for the same (stack, revision)
// collapse to the newest one, with Superseded counting the older ones.
func (s *Store) PendingPlans(ctx context.Context) ([]PendingPlan, error) {
	now := s.nowMs()
	rows, err := s.db.QueryContext(ctx, `SELECT p.digest, p.revision_digest, p.created_ms
FROM plans p
WHERE NOT EXISTS (
    SELECT 1 FROM approvals a
    LEFT JOIN approval_revocations r ON r.approval_id = a.id
    WHERE a.plan_digest = p.digest AND r.approval_id IS NULL AND a.expires_ms > ?
)
AND NOT EXISTS (
    SELECT 1 FROM operations o WHERE o.plan_digest = p.digest
)
ORDER BY p.created_ms DESC, p.digest ASC`, now)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		digest, rev string
		createdMs   int64
	}
	var cands []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.digest, &c.rev, &c.createdMs); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	type key struct{ stack, rev string }
	index := map[key]int{}
	var out []PendingPlan
	for _, c := range cands {
		p, in, err := s.LoadPlan(ctx, c.digest)
		if err != nil {
			out = append(out, PendingPlan{
				Digest:         c.digest,
				RevisionDigest: c.rev,
				CreatedAt:      time.UnixMilli(c.createdMs).UTC(),
				LoadErr:        err,
			})
			continue
		}
		pp := PendingPlan{
			Digest:         c.digest,
			RevisionDigest: c.rev,
			Stack:          in.Snapshot.Stack,
			CreatedAt:      time.UnixMilli(c.createdMs).UTC(),
			Plan:           p,
		}
		for _, ch := range p.Changes {
			switch {
			case ch.Held():
				pp.Held++
			case ch.Status == plan.StatusBlocked || ch.Verdict == policy.Denied:
				pp.Blocked++
			case ch.Status == plan.StatusWaiting:
				pp.Waiting++
			case ch.Status == plan.StatusChange:
				pp.Changes++
				pp.Resources = append(pp.Resources, string(ch.Kind)+" "+ch.Name)
			}
			if ch.Deletes() {
				pp.Removals++
				pp.Deleted = append(pp.Deleted, ch.Deleted()...)
			}
		}
		if pp.Changes == 0 && pp.Removals == 0 {
			continue
		}
		k := key{stack: pp.Stack, rev: pp.RevisionDigest}
		if i, seen := index[k]; seen {
			out[i].Superseded++
			continue
		}
		index[k] = len(out)
		out = append(out, pp)
	}
	slices.SortFunc(out, func(a, b PendingPlan) int {
		// Unreadable plans go last; unnamed stack goes after named stacks.
		if (a.LoadErr != nil) != (b.LoadErr != nil) {
			if a.LoadErr != nil {
				return 1
			}
			return -1
		}
		if (a.Stack == "") != (b.Stack == "") {
			if a.Stack == "" {
				return 1
			}
			return -1
		}
		if a.Stack != b.Stack {
			return strings.Compare(a.Stack, b.Stack)
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return b.CreatedAt.Compare(a.CreatedAt)
		}
		return strings.Compare(a.Digest, b.Digest)
	})
	return out, nil
}
