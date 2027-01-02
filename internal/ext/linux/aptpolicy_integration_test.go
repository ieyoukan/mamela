package linux

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/reconcile"
)

const (
	pinResource       = `{"kind":"NodeAptPin","name":"web/apt-pin","spec":{"node":"web","pins":["sample=1.0"]}}`
	exclusionResource = `{"kind":"NodeUnattendedUpgradeExclusion","name":"web/unattended-exclusion","spec":{"node":"web","prefixes":["other-"]}}`
	pinID             = "NodeAptPin web/apt-pin"
	exclusionID       = "NodeUnattendedUpgradeExclusion web/unattended-exclusion"
)

func applyPolicy(t *testing.T, f *flow, id, op string, release bool) {
	t.Helper()
	// The CLI snapshots and saves the plan before it publishes new observation targets.
	snap, err := f.rec.Provider.Observe(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := plan.Build(f.g, snap, policy.Default)
	if err := f.st.SavePlan(f.ctx, f.g, snap, policy.Default, p); err != nil {
		t.Fatal(err)
	}
	f.publish()
	c := change(t, p, id)
	if c.Status != plan.StatusChange || c.Verdict != policy.ApprovalRequired || len(c.Operations) != 1 || string(c.Operations[0].Op) != op || c.Deletes() != release {
		t.Fatalf("unexpected plan: %+v", c)
	}
	if rep := f.apply(p); rep.Stopped != nil || len(rep.Steps) != 1 || rep.Steps[0].Outcome != reconcile.OutcomeDone {
		t.Fatalf("apply: %+v (%+v)", rep, rep.Stopped)
	}
}

// Real APT with only a local Packages index. No network, system state or root privileges.
func TestAptPoliciesWithRealAPT(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("APT integration runs on Linux")
	}
	if _, err := exec.LookPath("apt-get"); err != nil && os.Getenv("GITHUB_ACTIONS") == "" {
		t.Skip("no APT")
	}
	f := newFlow(t, pinResource)
	dir := f.node.root
	config := filepath.Join(dir, "apt.conf")
	write(t, config, fmt.Sprintf(`Dir::Etc "%[1]s/etc/apt";
Dir::Etc::main "-";
Dir::Etc::sourceparts "-";
Dir::State "%[1]s/state";
Dir::State::status "%[1]s/state/status";
Dir::Cache "%[1]s/cache";
Dir::Cache::pkgcache "";
Dir::Cache::srcpkgcache "";
Dir::Log "%[1]s/log";
APT::Architecture "amd64";
`, dir))
	write(t, filepath.Join(dir, "etc/apt/sources.list"), "deb [trusted=yes] file:/nonexistent/fixture ./\n")
	write(t, filepath.Join(dir, "etc/apt/apt.conf.d/10local"), `Unattended-Upgrade::Package-Blacklist { "^existing-"; };`)
	var status, index strings.Builder
	for _, pkg := range []string{"sample", "other-app"} {
		fmt.Fprintf(&status, "Package: %s\nStatus: install ok installed\nArchitecture: amd64\nVersion: 1.0\nDescription: sample\n\n", pkg)
		fmt.Fprintf(&index, "Package: %[1]s\nArchitecture: amd64\nVersion: 2.0\nSize: 1\nSHA256: %[2]s\nFilename: %[1]s.deb\nDescription: sample\n\n", pkg, strings.Repeat("0", 64))
	}
	write(t, filepath.Join(dir, "state/status"), status.String())
	write(t, filepath.Join(dir, "state/lists/_nonexistent_fixture_._Packages"), index.String())
	apt := func(prog string, args ...string) string {
		t.Helper()
		cmd := exec.Command(prog, args...)
		cmd.Env = []string{"APT_CONFIG=" + config, "LC_ALL=C", "PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", prog, err, out)
		}
		return string(out)
	}
	check := func(pinned, excluded bool) {
		t.Helper()
		candidate := "2.0"
		if pinned {
			candidate = "1.0"
		}
		if out := apt("apt-cache", "policy", "sample"); !strings.Contains(out, "Candidate: "+candidate) {
			t.Fatal(out)
		}
		if out := apt("apt-get", "-s", "upgrade"); strings.Contains(out, "Inst sample ") == pinned || !strings.Contains(out, "Inst other-app ") {
			t.Fatal(out)
		}
		if out := apt("apt-config", "dump"); !strings.Contains(out, `Package-Blacklist:: "^existing-"`) || strings.Contains(out, `Package-Blacklist:: "^other-"`) != excluded {
			t.Fatal("unexpected unattended upgrade policy")
		}
		t.Logf("sample candidate=%s, other-app upgradable, unattended exclusion=%t", candidate, excluded)
	}
	check(false, false)
	f.reported(policy.Default)
	applyPolicy(t, f, pinID, "linux.pin-packages", false)
	check(true, false)
	// Reconcile withdrawal on the very first plan after a successful apply,
	// without an intervening publish or extra agent round.
	f.declare()
	applyPolicy(t, f, pinID, "linux.pin-packages", true)
	check(false, false)
	f.declare(pinResource)
	f.reported(policy.Default)
	applyPolicy(t, f, pinID, "linux.pin-packages", false)
	f.declare(pinResource, exclusionResource)
	f.reported(policy.Default)
	applyPolicy(t, f, exclusionID, "linux.exclude-automatic-upgrades", false)
	check(true, true)
	f.declare(exclusionResource)
	applyPolicy(t, f, pinID, "linux.pin-packages", true)
	check(false, true)
	f.declare()
	applyPolicy(t, f, exclusionID, "linux.exclude-automatic-upgrades", true)
	check(false, false)
	if p := f.planWith(policy.Default); p.Removals() != 0 {
		t.Fatal("repeated release")
	}
}
