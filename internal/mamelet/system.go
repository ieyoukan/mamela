// Package mamelet is the agent that runs in each VM. It pulls a signed revision from the Control
// Plane, observes APT packages and systemd services, makes only the changes the revision allows,
// and reports back. It never runs a shell: every command is a fixed program with arguments that
// were checked against narrow patterns (noderev).
package mamelet

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ieyoukan/mamela/internal/noderev"
)

// Runner runs one program. Tests replace it; the real one is ExecRunner.
type Runner interface {
	Run(ctx context.Context, program string, args []string, env []string) (stdout, stderr []byte, exitCode int, err error)
}

// The only programs mamelet runs.
const (
	progDpkgQuery = "/usr/bin/dpkg-query"
	progAptGet    = "/usr/bin/apt-get"
	progSystemctl = "/usr/bin/systemctl"
	progMameletNx = noderev.MameletNextPath // a staged update, only to run it with -version (update.go)
)

// Programs are the only programs mamelet runs (ExecRunner refuses any other), sorted: the core's
// and the compiled-in extensions' (k3s runs /usr/local/bin/k3s, for kubectl).
func Programs() []string {
	ps := []string{progDpkgQuery, progAptGet, progSystemctl, progMameletNx}
	for _, e := range extensions {
		ps = append(ps, e.Programs...)
	}
	return slices.Compact(slices.Sorted(slices.Values(ps)))
}

// ExecRunner runs programs directly (no shell), with a minimal environment.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, program string, args []string, env []string) ([]byte, []byte, int, error) {
	if !slices.Contains(Programs(), program) {
		return nil, nil, -1, fmt.Errorf("mamelet does not run %s", program)
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = append([]string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}, env...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out.Bytes(), errOut.Bytes(), exit.ExitCode(), nil
	}
	if err != nil {
		return out.Bytes(), errOut.Bytes(), -1, err
	}
	return out.Bytes(), errOut.Bytes(), 0, nil
}

// System is the OS as mamelet sees it.
type System struct {
	Runner Runner
	// AllowedOrigins are the APT origins packages may come from (prefixes, e.g. "Ubuntu:").
	AllowedOrigins []string
	// Root prefixes the files mamelet writes (k3s); empty is "/". Tests use a directory.
	Root string
	// HTTP downloads k3s and the linux extension's artifacts (nil: a client with a timeout);
	// K3sReleases overrides where k3s comes from (tests).
	HTTP        *http.Client
	K3sReleases string
	// StateDir is mamelet's own directory (Config.StateDir: Agent.Round sets it when it is empty), at
	// Path(StateDir): an extension keeps the record of what it did there (the linux extension, of
	// the artifacts it installed), and nothing else.
	StateDir string
	// SelfPath overrides the file mamelet hashes to tell which binary runs (tests); selfSHA caches it.
	SelfPath string
	selfSHA  string
	// Addresses overrides how the node's IPv4 addresses are read (tests).
	Addresses func() []string
}

// Run runs one of the programs mamelet runs (Programs), with args and env, and returns its output;
// an exit code other than 0 is an error that says the last lines it wrote.
func (s *System) Run(ctx context.Context, program string, args []string, env ...string) (string, error) {
	out, _, err := s.runOutput(ctx, program, args, env...)
	return out, err
}

// runOutput keeps diagnostics separate. APT can report a failed index
// download on stderr even when it exits successfully.
func (s *System) runOutput(ctx context.Context, program string, args []string, env ...string) (string, string, error) {
	out, errOut, code, err := s.Runner.Run(ctx, program, args, env)
	if err != nil {
		// On interruption any partial output is diagnostic only.
		return "", string(out) + string(errOut), err
	}
	if code != 0 {
		msg := strings.TrimSpace(string(errOut))
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		return string(out), string(errOut), fmt.Errorf("%s %s: exit %d: %s", program, strings.Join(args, " "), code, lastLines(msg, 5))
	}
	return string(out), string(errOut), nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

// Path is where p (an absolute path on the node) is under Root.
func (s *System) Path(p string) string { return filepath.Join(s.Root, p) }

// WriteFile replaces the file at path with data, atomically, with mode.
func WriteFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mamelet-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// FileSHA256 is the sha256 (hex) of the file at p.
func FileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
