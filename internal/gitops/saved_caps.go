package gitops

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
)

// ShowCapabilities compares the plan mamelacd recorded for the current head
// with the baseline it keeps. One SQLite read sees both together. Unlike
// OpenStore this must never create or migrate the daemon's database.
func ShowCapabilities(ctx context.Context, cfg Config, dir string, w io.Writer) error {
	if len(cfg.Dirs) > 0 && !slices.Contains(cfg.Dirs, dir) {
		return fmt.Errorf(CodeCapsRead+": %q is not configured, choose a directory in dirs", dir)
	}
	path, err := filepath.Abs(cfg.StateDB)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	// A new commit with an unchanged revision can reuse the previous head's
	// plan. Match its exact digest and revision, and print both commits.
	var head, state, planned, digest, lines, base, before string
	err = db.QueryRowContext(ctx, `SELECT h.sha,h.state,p.sha,p.digest,p.capabilities,c.base_sha,c.base_lines
FROM heads h
JOIN plans p ON p.repo=h.repo AND p.dir=h.dir AND p.digest=h.digest AND p.revision=h.revision
JOIN capabilities c ON c.repo=h.repo AND c.dir=h.dir
WHERE h.repo=? AND h.dir=? AND h.digest<>'' AND h.revision<>'' AND p.caps_known=1 AND c.base_sha<>''`,
		cfg.Repo, dir).Scan(&head, &state, &planned, &digest, &lines, &base, &before)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf(CodeCapsRead+": %s has no comparable saved plan and baseline, check mamelacd status and the next successful poll", dir)
	}
	if err != nil {
		return fmt.Errorf(CodeCapsRead+": cannot read saved capabilities, check state_db and the daemon version: %w", err)
	}
	v := viewOf(DirCaps{BaseSHA: base, Base: splitLines(before)}, splitLines(lines))
	var out strings.Builder
	fmt.Fprintf(&out, "%s %s at %s (%s)\nSaved plan %s at %s\nCapability baseline %s\n", cfg.Repo, dir, head, state, digest, planned, base)
	if v.diff.Empty() {
		out.WriteString("No differences from the current baseline.\n")
	} else {
		out.WriteString("Declared capabilities (+ added, - removed). Check actual grants with the provider.\n")
		out.WriteString(diffLines(v.diff, len(v.diff.Added)+len(v.diff.Removed)) + "\n")
	}
	_, err = io.WriteString(w, out.String())
	return err
}
