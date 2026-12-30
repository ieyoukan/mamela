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
	Older          bool // a newer declaration of the stack was planned since
	Deleted        []string
	Resources      []string
	Plan           *plan.Plan
	// LoadErr is set when a stored plan cannot be recomputed (tampering or version mismatch).
	LoadErr error
}

// PendingPlans lists saved plans waiting for approval, grouped by stack (unnamed stack last) and
// ordered newest first within each stack. Of the plans of one declaration (stack and revision) only
// the newest counts, whatever became of it: one that is in sync, approved or applied leaves nothing
// to approve in those before it.
func (s *Store) PendingPlans(ctx context.Context) ([]PendingPlan, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT digest, revision_digest, created_ms, older FROM (
  SELECT p.digest, p.revision_digest, p.created_ms,
    ROW_NUMBER() OVER (PARTITION BY COALESCE(c.stack, ''), p.revision_digest ORDER BY p.created_ms DESC, p.digest) AS n,
    COALESCE(c.stack, '') <> '' AND p.revision_digest <> FIRST_VALUE(p.revision_digest)
      OVER (PARTITION BY COALESCE(c.stack, '') ORDER BY p.created_ms DESC, p.digest) AS older
  FROM plans p LEFT JOIN plan_capabilities c ON c.plan_digest = p.digest
) p
WHERE n = 1 AND NOT EXISTS (
    SELECT 1 FROM approvals a
    LEFT JOIN approval_revocations r ON r.approval_id = a.id
    WHERE a.plan_digest = p.digest AND r.approval_id IS NULL AND a.expires_ms > ?
)
AND NOT EXISTS (
    SELECT 1 FROM operations o WHERE o.plan_digest = p.digest
)`, s.nowMs())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cands []PendingPlan
	for rows.Next() {
		var c PendingPlan
		var createdMs int64
		if err := rows.Scan(&c.Digest, &c.RevisionDigest, &createdMs, &c.Older); err != nil {
			return nil, err
		}
		c.CreatedAt = time.UnixMilli(createdMs).UTC()
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close() // before LoadPlan reads

	var out []PendingPlan
	for _, pp := range cands {
		p, in, err := s.LoadPlan(ctx, pp.Digest)
		if err != nil {
			pp.LoadErr = err
			out = append(out, pp)
			continue
		}
		pp.Stack, pp.Plan = in.Snapshot.Stack, p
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
		if pp.Changes > 0 || pp.Removals > 0 {
			out = append(out, pp)
		}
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
