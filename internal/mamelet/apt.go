package mamelet

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ieyoukan/mamela/internal/apt"
	"github.com/ieyoukan/mamela/internal/noderev"
)

// Package observes one package: installed (fully) and its version.
func (s *System) Package(ctx context.Context, name string) (installed bool, version string, err error) {
	if !noderev.ValidPackage(name) {
		return false, "", fmt.Errorf("invalid package name %q", name)
	}
	out, errOut, code, err := s.Runner.Run(ctx, progDpkgQuery, []string{"-W", "-f=${db:Status-Status}\t${Version}\n", name}, nil)
	if err != nil {
		return false, "", err
	}
	if code != 0 {
		if strings.Contains(string(errOut), "no packages found") {
			return false, "", nil
		}
		return false, "", fmt.Errorf("dpkg-query %s: exit %d: %s", name, code, strings.TrimSpace(string(errOut)))
	}
	status, ver, _ := strings.Cut(strings.TrimSpace(string(out)), "\t")
	if status != "installed" {
		return false, "", nil
	}
	return true, ver, nil
}

const aptEnv = "DEBIAN_FRONTEND=noninteractive"

// Use identical solver and dpkg options for a simulation and the actual
// operation. Only mamelet chooses the command and flags.
func aptArgs(simulate bool, command ...string) []string {
	args := []string{"-o", "DPkg::Lock::Timeout=300"}
	if simulate {
		args = []string{"-s", "-o", "Debug::NoLocking=1"}
	}
	args = append(args, "-y", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold")
	return append(args, command...)
}

func (s *System) simulate(ctx context.Context, command ...string) ([]apt.Change, error) {
	out, err := s.Run(ctx, progAptGet, aptArgs(true, command...), aptEnv)
	if err != nil {
		return nil, err
	}
	return apt.ParseSimulation(out)
}

// Simulate computes what installing a package would change (apt-get -s).
func (s *System) Simulate(ctx context.Context, name string) (noderev.ChangeSet, error) {
	if !noderev.ValidPackage(name) {
		return noderev.ChangeSet{}, fmt.Errorf("invalid package name %q", name)
	}
	rows, err := s.simulate(ctx, "install", name)
	if err != nil {
		return noderev.ChangeSet{}, err
	}
	return noderev.NewChangeSet(noderev.InstallChanges(rows)), nil
}

// Install installs a package. The caller has checked the change set just before.
func (s *System) Install(ctx context.Context, name string) error {
	if !noderev.ValidPackage(name) {
		return fmt.Errorf("invalid package name %q", name)
	}
	_, err := s.Run(ctx, progAptGet, aptArgs(false, "install", name), aptEnv)
	return err
}

// PendingUpgrades discovers candidates. dist-upgrade is only ever simulated.
func (s *System) PendingUpgrades(ctx context.Context) ([]apt.Change, error) {
	return s.simulate(ctx, "dist-upgrade")
}

func upgradeCommand(pins []string) ([]string, error) {
	if len(pins) == 0 {
		return nil, fmt.Errorf("no package versions to upgrade")
	}
	for _, p := range pins {
		if _, _, ok := apt.SplitPin(p); !ok {
			return nil, fmt.Errorf("%q is not a package and version mamelet passes to apt-get", p)
		}
	}
	return append([]string{"install", "--only-upgrade"}, pins...), nil
}

// SimulateUpgrade computes the full change set for these pinned versions.
func (s *System) SimulateUpgrade(ctx context.Context, pins []string) ([]apt.Change, error) {
	command, err := upgradeCommand(pins)
	if err != nil {
		return nil, err
	}
	rows, err := s.simulate(ctx, command...)
	// Upgrade reports count each origin once. The older install wire
	// preserves repeated origins, which also enter its approved digest.
	for i, row := range rows {
		slices.Sort(row.Origins)
		rows[i].Origins = slices.Compact(row.Origins)
	}
	return rows, err
}

// Upgrade installs only the pins the caller just simulated and checked.
func (s *System) Upgrade(ctx context.Context, pins []string) error {
	command, err := upgradeCommand(pins)
	if err != nil {
		return err
	}
	_, err = s.Run(ctx, progAptGet, aptArgs(false, command...), aptEnv)
	return err
}

// UpdateLists reads package indexes once. Return diagnostics even on exit 0.
func (s *System) UpdateLists(ctx context.Context) (string, error) {
	out, diag, err := s.runOutput(ctx, progAptGet, []string{"-o", "DPkg::Lock::Timeout=300", "update"}, aptEnv)
	return out + diag, err
}

// Refusal says why a change set may not be installed by mamelet, whatever the revision says.
func (s *System) Refusal(cs noderev.ChangeSet) string {
	if cs.Removes() {
		return "installing would remove packages; mamelet never removes packages"
	}
	for _, c := range cs.Changes {
		if len(c.Origins) == 0 {
			return fmt.Sprintf("%s %s has no known origin", c.Package, c.Version)
		}
		for _, o := range c.Origins {
			if !apt.MatchesOrigin(s.AllowedOrigins, o) {
				return fmt.Sprintf("%s %s comes from %s, which is not an allowed APT origin (%s)", c.Package, c.Version, o,
					strings.Join(s.AllowedOrigins, ", "))
			}
		}
	}
	return ""
}

// ParseSimulation projects apt-get -s output onto the NodePackage wire.
func ParseSimulation(out string) ([]noderev.Change, error) {
	rows, err := apt.ParseSimulation(out)
	if err != nil {
		return nil, err
	}
	return noderev.InstallChanges(rows), nil
}

func (s *System) observePackages(ctx context.Context, packages []noderev.Package) []noderev.PackageState {
	pkgs := []noderev.PackageState{}
	for _, p := range packages {
		ps := noderev.PackageState{Name: p.Name}
		installed, ver, err := s.Package(ctx, p.Name)
		switch {
		case err != nil:
			ps.Error = err.Error()
		case installed:
			ps.Installed, ps.Version = true, ver
		default:
			cs, err := s.Simulate(ctx, p.Name)
			if err != nil {
				ps.Error = "simulate: " + err.Error()
			} else {
				ps.ChangeSet = &cs
			}
		}
		pkgs = append(pkgs, ps)
	}
	return pkgs
}

func (x *Act) actPackages(ctx context.Context, pkgs []noderev.PackageState) bool {
	changed := false
	for i, p := range x.Revision.Packages {
		in := p.Install
		if in == nil || !x.Online || pkgs[i].Installed || pkgs[i].Error != "" {
			continue
		}
		if x.Done(in.Operation, in.Attempt) {
			continue
		}
		cs := pkgs[i].ChangeSet
		switch {
		case cs == nil:
			x.Record(in.Operation, in.Attempt, noderev.OutcomeFailed, "the installation could not be simulated")
		case cs.Digest != in.ChangeSet:
			x.Record(in.Operation, in.Attempt, noderev.OutcomeRefused, fmt.Sprintf(
				"installing %s would now change %s, not the approved %s; plan again", p.Name, cs.Digest, in.ChangeSet))
		default:
			if why := x.System.Refusal(*cs); why != "" {
				x.Record(in.Operation, in.Attempt, noderev.OutcomeRefused, why)
				continue
			}
			changed = true
			if err := x.System.Install(ctx, p.Name); err != nil {
				x.Record(in.Operation, in.Attempt, noderev.OutcomeFailed, err.Error())
			} else {
				x.Record(in.Operation, in.Attempt, noderev.OutcomeDone, "installed "+p.Name)
			}
		}
	}

	return changed
}
