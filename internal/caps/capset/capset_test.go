package capset

import (
	"bytes"
	"strings"
	"testing"
)

func TestClassifyDiff(t *testing.T) {
	base := SetOfLines([]string{
		"resource ProxmoxExistingVM a (proxmox)",
		"permission ProxmoxExistingVM a: configure-vm: proxmox VM.Config.Options on /pool/x",
		"permission ProxmoxExistingVM a: configure-vm: proxmox VM.Config.CPU on /vms/201",
		"permission ProxmoxExistingVM a: configure-vm: proxmox VM.Config.Memory on /vms/201; only if foo = bar",
		"permission ProxmoxExistingVM a: configure-vm: proxmox VM.Config.Disk on /pool/a",
		"permission ProxmoxExistingVM a: configure-vm: proxmox VM.Config.Disk on /pool/b",
		"permission ProxmoxExistingVM a: old-op: proxmox Old.Perm on /vms/201",
	})
	head := SetOfLines([]string{
		"resource ProxmoxExistingVM a (proxmox)",
		// Unambiguous target change (never labeled "narrowed").
		"permission ProxmoxExistingVM a: configure-vm: proxmox VM.Config.Options on /vms/201",
		// Different sibling target: must also appear under TargetChanged with both paths.
		"permission ProxmoxExistingVM a: configure-vm: proxmox VM.Config.CPU on /vms/202",
		// Condition changed: must NOT pair.
		"permission ProxmoxExistingVM a: configure-vm: proxmox VM.Config.Memory on /vms/202; only if foo = baz",
		// Ambiguous 2-to-2: must NOT pair.
		"permission ProxmoxExistingVM a: configure-vm: proxmox VM.Config.Disk on /vms/1",
		"permission ProxmoxExistingVM a: configure-vm: proxmox VM.Config.Disk on /vms/2",
		// Pure addition.
		"permission ProxmoxExistingVM a: configure-vm: proxmox VM.Config.Network on /vms/201",
	})

	cd := ClassifyDiff(Compare(base, head))
	if len(cd.TargetChanged) != 2 {
		t.Fatalf("TargetChanged = %d, want 2: %+v", len(cd.TargetChanged), cd.TargetChanged)
	}
	if cd.TargetChanged[0].From != "/vms/201" || cd.TargetChanged[0].To != "/vms/202" {
		t.Errorf("TargetChanged[0] = %+v", cd.TargetChanged[0])
	}
	if cd.TargetChanged[1].From != "/pool/x" || cd.TargetChanged[1].To != "/vms/201" {
		t.Errorf("TargetChanged[1] = %+v", cd.TargetChanged[1])
	}
	// Pure additions: Memory (condition changed), Disk x2 (ambiguous), Network (new).
	if len(cd.Added) != 4 {
		t.Fatalf("Added = %d, want 4: %+v", len(cd.Added), cd.Added)
	}
	// Pure removals: Memory (condition changed), Disk x2 (ambiguous), old-op.
	if len(cd.Removed) != 4 {
		t.Fatalf("Removed = %d, want 4: %+v", len(cd.Removed), cd.Removed)
	}

	var buf bytes.Buffer
	WriteClassifiedDiff(&buf, cd)
	out := buf.String()
	for _, want := range []string{"Added (4):", "Target changed (2; verify scope manually):", "Removed (4):", "from: /pool/x", "to:   /vms/201"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(strings.ToLower(out), "narrow") {
		t.Errorf("output must not claim a target change is narrowed:\n%s", out)
	}
}

func TestClassifyDiffEmptyAndObserving(t *testing.T) {
	if !(ClassifyDiff(Compare(SetOfLines(nil), SetOfLines(nil)))).Empty() {
		t.Fatal("expected empty diff")
	}
	base := SetOfLines([]string{"permission observing: proxmox Pool.Audit on /pool/x"})
	head := SetOfLines([]string{"permission observing: proxmox Pool.Audit on /pool/y"})
	cd := ClassifyDiff(Compare(base, head))
	if len(cd.TargetChanged) != 1 || cd.TargetChanged[0].From != "/pool/x" || cd.TargetChanged[0].To != "/pool/y" {
		t.Fatalf("observing target change = %+v", cd)
	}
}
