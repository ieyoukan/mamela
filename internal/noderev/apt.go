package noderev

import (
	"fmt"
	"slices"

	"github.com/ieyoukan/mamela/internal/apt"
)

// ChangeSet is what apt would do to install a package: every package installed, upgraded or
// removed, with versions and origins.
type ChangeSet struct {
	Digest  string   `json:"digest"`
	Changes []Change `json:"changes"`
}

// Change is one line of a change set.
type Change struct {
	Action  string   `json:"action"` // install, upgrade, remove
	Package string   `json:"package"`
	Version string   `json:"version,omitempty"`
	Origins []string `json:"origins,omitempty"` // e.g. "Ubuntu:24.04/noble-updates"
}

// Change actions.
const (
	ChangeInstall = apt.Install
	ChangeUpgrade = apt.Upgrade
	ChangeRemove  = apt.Remove
)

// Apt returns the detail available on the install wire. From must remain
// absent here, including on upgrades pulled in as dependencies.
func (c Change) Apt() apt.Change {
	return apt.Change{Action: c.Action, Package: c.Package, Version: c.Version, Origins: c.Origins}
}

// InstallChanges projects a simulation onto the original, strictly decoded
// NodePackage wire. For a removal its only version is the installed one.
func InstallChanges(changes []apt.Change) []Change {
	out := make([]Change, len(changes))
	for i, c := range changes {
		version := c.Version
		if c.Action == apt.Remove && c.From != "" {
			version = c.From
		}
		out[i] = Change{Action: c.Action, Package: c.Package, Version: version, Origins: c.Origins}
	}
	return out
}

// NewChangeSet hashes just the fields of the install wire. The empty From
// field is omitted in apt.Change, preserving existing digests.
func NewChangeSet(changes []Change) ChangeSet {
	rows := make([]apt.Change, len(changes))
	for i, c := range changes {
		rows[i] = c.Apt()
	}
	sorted, digest := apt.Canonical(rows)
	return ChangeSet{Changes: InstallChanges(sorted), Digest: digest}
}

// Check verifies the digest against the changes (a report is not trusted as sent).
func (c ChangeSet) Check() error {
	if got := NewChangeSet(c.Changes).Digest; got != c.Digest {
		return fmt.Errorf("change set digest %s does not match its changes (%s)", c.Digest, got)
	}
	return nil
}

// Removes reports whether the change set removes any package.
func (c ChangeSet) Removes() bool {
	return slices.ContainsFunc(c.Changes, func(ch Change) bool { return ch.Action == ChangeRemove })
}
