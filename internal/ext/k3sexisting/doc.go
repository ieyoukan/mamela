// Package k3sexisting is the node extension of existing k3s clusters (ADR 0019): a k3s HA cluster
// with embedded etcd that Mamela did not install, whose members Mamela observes and upgrades one
// node at a time (NodeK3sExisting), and, when the declaration says they are Mamela's, the CLI links
// of k3s in /usr/local/bin (NodeK3sExistingLinks: kubectl, crictl and ctr pointed at k3s, never
// replacing a file), and nothing else. It is an extension of its own (its own part of
// the generic wire, "k3s-existing"), apart from the k3s extension of the clusters Mamela makes, so
// that their kinds, wire and plans stay as they were. It registers itself in init; cmd/mamela and
// cmd/mamelet compile it in with a blank import.
package k3sexisting

import (
	"context"

	"github.com/ieyoukan/mamela/internal/ext/k3s"
	"github.com/ieyoukan/mamela/internal/mamelet"
	"github.com/ieyoukan/mamela/internal/plan"
)

// The k3s extension's names this one shares: a role, and a release.
type (
	Role    = k3s.Role
	Release = k3s.Release
)

const (
	RoleServer = k3s.RoleServer
	RoleAgent  = k3s.RoleAgent
)

// ParseRelease reads "v1.37.2+k3s1" or "v1.37.2".
func ParseRelease(s string) (Release, bool) { return k3s.ParseRelease(s) }

// Where the install script puts k3s, and what mamelet runs (as the k3s extension).
const (
	progK3s       = "/usr/local/bin/k3s"
	progSystemctl = "/usr/bin/systemctl"
	k3sBinary     = "/usr/local/bin/k3s"
	k3sUnit       = "/etc/systemd/system/k3s.service"
	k3sKubeconfig = "/etc/rancher/k3s/k3s.yaml"
)

// system is mamelet's view of the node.
type system struct{ *mamelet.System }

func (s system) fetchK3s(ctx context.Context, version, sha string) (string, error) {
	return k3s.FetchBinary(ctx, s.System, version, sha)
}

func isMameletUnit(unit string) bool { return k3s.IsMameletUnit(unit) }

func diff(field, from, to string) plan.Diff { return plan.Diff{Field: field, From: from, To: to} }
