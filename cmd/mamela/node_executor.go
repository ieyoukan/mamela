package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/site"
	"github.com/ieyoukan/mamela/internal/store"
)

// The only remote command is a constant. The target receives no credentials
// or commands in its stdin. SSH success alone never proves an operation ran.
func sshOnce(ctx context.Context, e site.Executor, data []byte) *exec.Cmd {
	port := e.Port
	if port == 0 {
		port = 22
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/ssh", "-F", "/dev/null", "-T",
		"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "UpdateHostKeys=no",
		"-o", "GlobalKnownHostsFile=/dev/null", "-o", "UserKnownHostsFile="+e.KnownHostsFile,
		"-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "ClearAllForwardings=yes",
		"-o", "ForwardAgent=no", "-o", "ConnectTimeout=15", "-i", e.IdentityFile,
		"-l", e.User, "-p", strconv.Itoa(port), "--", e.Host, "/usr/local/bin/mamela node once")
	cmd.Stdin = bytes.NewReader(data)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	return cmd
}

func dispatch(ctx context.Context, e site.Executor, d noderev.Dispatch) error {
	if e.Node != d.Node {
		return fmt.Errorf("executor node mismatch")
	}
	switch e.Kind {
	case "local":
		return nodeOnce(ctx, d)
	case "ssh":
		data, err := json.Marshal(d)
		if err != nil {
			return err
		}
		return sshOnce(ctx, e, data).Run()
	default:
		return fmt.Errorf("MAM-NODE-0106: %s has no on-demand executor. Check [[executor]]", d.Node)
	}
}

// Require a report from the selected mode before granting anything.
// A stale daemon registration must never consume an SSH/local operation.
func checkRoutes(ctx context.Context, st *store.Store, s *site.Site, g *graph.Graph, pol policy.Policy) ([]string, error) {
	var notes []string
	seen := map[string]bool{}
	for _, r := range g.Resources {
		n := r.Node()
		if n == "" {
			continue
		}
		e := s.Route(n)
		once := e.Kind != "mamelet"
		if once && (r.NodeMamelet != nil || r.NodeService != nil && r.NodeService.Running && pol.Decide(policy.Subject{Op: policy.OpStartService, Service: r.NodeService.Service}).Verdict == policy.Auto) {
			return nil, fmt.Errorf("MAM-NODE-0106: %s requires a pull agent. Remove automatic service repair and self-updates or use mamelet", r.ID())
		}
		if seen[n] {
			continue
		}
		seen[n] = true
		nr, ok, err := st.CurrentNodeReport(ctx, n)
		if err != nil {
			return nil, err
		}
		if ok && strings.HasSuffix(nr.Report.Version, onceVersion) != once {
			return nil, fmt.Errorf("MAM-NODE-0106: %s reported via a different executor mode. Check its registration and site before planning", n)
		}
		if once {
			notes = append(notes, fmt.Sprintf("%s uses %s. Refresh its report with mamela node observe --node %s before planning changes", n, e.Kind, n))
		}
	}
	return notes, nil
}
