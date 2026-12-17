package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A host that has a Control Plane already gets mamelacd's units and a script that installs them,
// without the rest of a bundle: the script is valid, and mamelacd's database is private to it.
func TestGitopsUnits(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "units")
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"units", "--out", dir}, &out, &errb); code != 0 {
		t.Fatalf("%d: %s", code, errb.String())
	}
	for _, f := range []string{"mamela-api.service", "mamelacd.service", "install-gitops.sh"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := exec.Command("bash", "-n", filepath.Join(dir, "install-gitops.sh")).CombinedOutput(); err != nil {
		t.Fatalf("install-gitops.sh: %v\n%s", err, b)
	}
	script, _ := os.ReadFile(filepath.Join(dir, "install-gitops.sh"))
	if !bytes.Contains(script, []byte("groupadd --system mamela-api")) || bytes.Contains(script, []byte("mamela-cp")) {
		t.Errorf("the script prepares mamelacd only:\n%s", script)
	}
	unit, _ := os.ReadFile(filepath.Join(dir, "mamelacd.service"))
	for _, want := range []string{"UMask=0077", "InaccessiblePaths=-/etc/mamela -/var/lib/mamela", "NoNewPrivileges=yes"} {
		if !bytes.Contains(unit, []byte(want)) {
			t.Errorf("mamelacd.service lacks %q", want)
		}
	}
}
