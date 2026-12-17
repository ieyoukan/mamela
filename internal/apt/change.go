// Package apt interprets APT simulations. It has no access to the OS, policy,
// agent or graph. Callers supply all input and decide what may be executed.
package apt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"slices"
	"strings"
)

// Actions printed by a simulation.
const (
	Install = "install"
	Upgrade = "upgrade"
	Remove  = "remove"
)

// Change is one line of an upgrade's change set: a package upgraded (From the installed version
// to Version), installed (a new dependency) or removed.
type Change struct {
	Action  string   `json:"action"` // Upgrade, Install, Remove
	Package string   `json:"package"`
	From    string   `json:"from,omitempty"`
	Version string   `json:"version,omitempty"`
	Origins []string `json:"origins,omitempty"`
}

// Line is the change for a person: "upgrade bind9-libs 1:9.20.11-4 -> 1:9.20.15-1~deb13u1
// (Debian-Security:13/stable-security)".
func (c Change) Line() string {
	line := c.Action + " " + c.Package
	switch {
	case c.From != "" && c.Version != "":
		line += " " + c.From + " -> " + c.Version
	case c.Version != "":
		line += " " + c.Version
	case c.From != "":
		line += " " + c.From
	}
	if len(c.Origins) > 0 {
		line += " (" + strings.Join(c.Origins, ", ") + ")"
	}
	return line
}

// Canonical returns a sorted copy of the changes and the SHA-256 digest of
// their deterministic JSON. Both the Control Plane and mamelet sort by
// package, then action, and sort the origins of each change.
func Canonical(changes []Change) ([]Change, string) {
	out := slices.Clone(changes)
	if out == nil {
		out = []Change{}
	}
	for i := range out {
		out[i].Origins = slices.Sorted(slices.Values(out[i].Origins))
	}
	slices.SortFunc(out, func(a, b Change) int {
		if c := strings.Compare(a.Package, b.Package); c != 0 {
			return c
		}
		return strings.Compare(a.Action, b.Action)
	})
	data, err := json.Marshal(out, json.Deterministic(true))
	if err != nil {
		panic("apt: encoding failed: " + err.Error())
	}
	sum := sha256.Sum256(data)
	return out, "sha256:" + hex.EncodeToString(sum[:])
}
