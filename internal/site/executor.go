package site

import (
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ieyoukan/mamela/internal/noderev"
)

// Executor selects a transport for one registered node. Only the operator
// can choose the SSH endpoint, key and host trust store.
type Executor struct {
	Node           string `toml:"node"`
	Kind           string `toml:"kind"`
	Host           string `toml:"host"`
	User           string `toml:"user"`
	Port           int    `toml:"port"`
	IdentityFile   string `toml:"identity_file"`
	KnownHostsFile string `toml:"known_hosts_file"`
}

func (s *Site) Route(node string) Executor {
	if s != nil {
		for _, e := range s.Executors {
			if e.Node == node {
				return e
			}
		}
	}
	return Executor{Node: node, Kind: "mamelet"}
}

var sshUser = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
var sshLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
var sshPath = regexp.MustCompile(`^/[A-Za-z0-9/_.-]+$`)

func validSSHHost(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}
	if len(s) > 253 {
		return false
	}
	for _, part := range strings.Split(s, ".") {
		if !sshLabel.MatchString(part) {
			return false
		}
	}
	return true
}

func (s *Site) validateExecutors() error {
	seen := map[string]bool{}
	local := false
	safePath := func(p string) bool { return sshPath.MatchString(p) && filepath.Clean(p) == p && p != "/dev/null" }
	for _, e := range s.Executors {
		if !s.ControlPlane.Enabled() || !noderev.ValidNode(e.Node) || seen[e.Node] {
			return fmt.Errorf("MAM-SITE-0311: each executor needs one unique node and an enabled controlplane. Check [[executor]]")
		}
		seen[e.Node] = true
		switch e.Kind {
		case "local":
			if local {
				return fmt.Errorf("MAM-SITE-0311: local dispatch uses one enrolled host. Configure only one local node")
			}
			local = true
			if e != (Executor{Node: e.Node, Kind: "local"}) {
				return fmt.Errorf("MAM-SITE-0311: local executor for %s accepts only node and kind. Remove SSH settings", e.Node)
			}
		case "ssh":
			if !validSSHHost(e.Host) || !sshUser.MatchString(e.User) || e.Port < 0 || e.Port > 65535 || !safePath(e.IdentityFile) || !safePath(e.KnownHostsFile) || e.IdentityFile == e.KnownHostsFile {
				return fmt.Errorf("MAM-SITE-0311: SSH executor for %s needs a literal host, user, optional port and distinct absolute identity_file and known_hosts_file without expansions", e.Node)
			}
		default:
			return fmt.Errorf("MAM-SITE-0311: select local or ssh for %s, or omit the entry for pull mode", e.Node)
		}
	}
	return nil
}
