package k3sexisting

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ieyoukan/mamela/internal/ext/k3s"
	"github.com/ieyoukan/mamela/internal/mamelet"
	"github.com/ieyoukan/mamela/internal/noderev"
)

// What mamelet reads on a member of an existing cluster. It writes only /usr/local/bin/k3s, the
// previous binary next to it, and its own record in its state directory; it reads the unit and
// config.yaml for a few values, and never opens the token file or the units' environment files.
const (
	k3sAgentUnit      = "/etc/systemd/system/k3s-agent.service"
	k3sConfig         = "/etc/rancher/k3s/config.yaml"
	kubeletKubeconfig = "/var/lib/rancher/k3s/agent/kubelet.kubeconfig"
	etcdTLSDir        = "/var/lib/rancher/k3s/server/tls/etcd"
	etcdLocal         = "https://127.0.0.1:2379"
	// recordName is mamelet's record of an upgrade it began, in its state directory.
	recordName = "k3s-existing-upgrade.json"
	maxSmall   = 256 << 10
)

// Test seams: how mamelet waits, what time it is, and how it asks etcd.
var (
	existingSleep = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}
	existingNow = time.Now
	etcdProbe   = func(ctx context.Context, s system) *EtcdState { return s.etcdStatus(ctx) }
)

// pollInterval is how often mamelet looks at the node while it waits for it.
const pollInterval = 5 * time.Second

func init() {
	mamelet.Register(mamelet.Extension{
		Name:     ExistingName,
		Wire:     ExistingWire,
		Check:    checkExistingPart,
		Programs: []string{progK3s},
		Observe:  observeExistingNode,
		Act:      actExisting,
		Results:  existingResults,
		Recover:  recoverExisting,
	})
}

// partOfRevision is the member the revision's part names (nil: none, or a part Check refused).
func partOfRevision(rev *noderev.Revision) *Member {
	raw, ok := rev.Ext[ExistingName]
	if !ok {
		return nil
	}
	var p ExistingPart
	if decodeExistingStrict(raw, &p) != nil {
		return nil
	}
	return p.Member
}

func observeExistingNode(ctx context.Context, sys *mamelet.System, rev *noderev.Revision, rep *noderev.Report) {
	m := partOfRevision(rev)
	if m == nil {
		return
	}
	o := system{sys}.observeExisting(ctx, m.Role, rev.Node)
	if rep.Ext == nil {
		rep.Ext = map[string]jsontext.Value{}
	}
	rep.Ext[ExistingName] = encodeExisting(o)
}

// observeExisting observes a member, read-only.
func (s system) observeExisting(ctx context.Context, role, node string) ExistingObserved {
	var o ExistingObserved
	o.Binary = s.binaryState(ctx)
	if sum, err := mamelet.FileSHA256(s.Path(previousBinary)); err == nil {
		o.Previous = sum
	}
	unit, err := s.unitState()
	if err != nil {
		o.Error = redact(err.Error())
		return o
	}
	o.Unit = unit
	o.Config = s.configState()
	if unit.Name != "" {
		o.Running, o.Stale = s.unitProcess(ctx, unit.Name)
	}
	if o.Running {
		if role == noderev.K3sServer {
			nodes, err := s.kubeNodes(ctx, k3sKubeconfig, "")
			o.Nodes, o.NodesError = nodes, errText(err)
			o.Etcd = etcdProbe(ctx, s)
		} else {
			nodes, err := s.kubeNodes(ctx, kubeletKubeconfig, node)
			o.Nodes, o.NodesError = nodes, errText(err)
		}
	}
	if dir := s.stateDir(); dir != "" {
		if rec, err := loadUpgradeRecord(dir); err == nil && rec != nil {
			r := rec.UpgradeRecord
			o.Record = &r
		} else if err != nil {
			o.Error = redact(err.Error())
		}
	}
	return o
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return redact(err.Error())
}

// ipv4Re finds IPv4 addresses, which a report does not carry (a plan may be shown in public).
var ipv4Re = regexp.MustCompile(`\b[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\b`)

// redact is what mamelet reports of a message: no address but the loopback's, at most 300 characters.
func redact(s string) string {
	s = ipv4Re.ReplaceAllStringFunc(s, func(a string) string {
		if strings.HasPrefix(a, "127.") {
			return a
		}
		return "<address>"
	})
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}

// versionRe is the release `k3s --version` names on its first line ("k3s version v1.33.6+k3s1 (...)").
var versionRe = regexp.MustCompile(`^k3s version (v[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}(\+k3s[0-9]{1,4})?)\b`)

func (s system) binaryState(ctx context.Context) BinaryState {
	var b BinaryState
	sum, err := mamelet.FileSHA256(s.Path(k3sBinary))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return b
	case err != nil:
		b.Error = redact(err.Error())
		return b
	}
	b.SHA256 = sum
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := s.Run(cctx, progK3s, []string{"--version"})
	if err != nil {
		b.Error = redact(err.Error())
		return b
	}
	if m := versionRe.FindStringSubmatch(strings.TrimSpace(out)); m != nil {
		b.Version = m[1]
	} else {
		b.Error = "k3s --version did not name a release"
	}
	return b
}

// readSmall reads a file of at most maxSmall bytes.
func (s system) readSmall(path string) ([]byte, error) {
	f, err := os.Open(s.Path(path))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSmall+1))
	if err == nil && len(b) > maxSmall {
		err = fmt.Errorf("%s is larger than %d KiB", path, maxSmall>>10)
	}
	return b, err
}

// unitState reads the unit that runs k3s: k3s.service (the install script's name for a server, and
// for an agent installed so), else k3s-agent.service.
func (s system) unitState() (UnitState, error) {
	for _, c := range []struct{ name, path string }{{unitK3s, k3sUnit}, {unitK3sAgent, k3sAgentUnit}} {
		b, err := s.readSmall(c.path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return UnitState{}, err
		}
		u := ParseUnit(string(b))
		u.Name = c.name
		return u, nil
	}
	return UnitState{}, nil
}

// ParseUnit reads what Mamela needs of a k3s unit: who wrote it (as its text says), the mode its
// ExecStart runs (server or agent), its --server and --cluster-init. Nothing else of it is kept: an
// ExecStart may hold a token (--token), and it is never reported.
func ParseUnit(text string) UnitState {
	var u UnitState
	switch {
	case isMameletUnit(text):
		u.Origin = originMamelet
	case strings.Contains(text, "Documentation=https://k3s.io") && strings.Contains(text, "EnvironmentFile=-/etc/systemd/system/") &&
		strings.Contains(text, ".service.env") && strings.Contains(text, "KillMode=process"):
		u.Origin = originInstall
	default:
		u.Origin = originOther
	}
	args := execStart(text)
	if len(args) == 0 || args[0] != k3sBinary {
		return u
	}
	args = args[1:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case u.Mode == "" && (a == "server" || a == "agent"):
			u.Mode = a
		case a == "--cluster-init":
			u.ClusterInit = true
		case (a == "--server" || a == "-s") && i+1 < len(args):
			u.Server = args[i+1]
			i++
		case strings.HasPrefix(a, "--server="):
			u.Server = strings.TrimPrefix(a, "--server=")
		}
	}
	if !ValidJoin(strings.TrimSuffix(u.Server, "/")) {
		u.Server = "" // something else (a variable, a typo): not a URL Mamela compares
	}
	return u
}

// execStart is the ExecStart of a unit as words: its continuation lines joined, each word without
// the quotes the install script puts around it.
func execStart(text string) []string {
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "ExecStart=") {
			continue
		}
		cmd := strings.TrimPrefix(line, "ExecStart=")
		for strings.HasSuffix(cmd, `\`) && i+1 < len(lines) {
			i++
			cmd = strings.TrimSuffix(cmd, `\`) + " " + strings.TrimSpace(lines[i])
		}
		var words []string
		for _, w := range strings.Fields(cmd) {
			words = append(words, strings.Trim(w, `'"`))
		}
		return words
	}
	return nil
}

// configState reads config.yaml's top-level server and cluster-init (nothing else, never its token).
func (s system) configState() ConfigState {
	b, err := s.readSmall(k3sConfig)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ConfigState{}
	case err != nil:
		return ConfigState{Exists: true, Error: redact(err.Error())}
	}
	c := ParseConfig(string(b))
	c.Exists = true
	return c
}

// ParseConfig reads config.yaml's top-level server and cluster-init, as plain YAML scalars.
func ParseConfig(text string) ConfigState {
	var c ConfigState
	for _, line := range strings.Split(text, "\n") {
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' || line[0] == '-' {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if i := strings.Index(value, " #"); i >= 0 {
			value = strings.TrimSpace(value[:i])
		}
		value = strings.Trim(value, `'"`)
		switch strings.TrimSpace(key) {
		case "server":
			if ValidJoin(strings.TrimSuffix(value, "/")) {
				c.Server = value
			}
		case "cluster-init":
			c.ClusterInit = value == "true"
		}
	}
	return c
}

// unitProcess says whether the unit runs and whether its process started before the binary on disk
// was written (as k3sProcess, for a unit of either name).
func (s system) unitProcess(ctx context.Context, unit string) (running, stale bool) {
	out, err := s.Run(ctx, progSystemctl, []string{"show", "--timestamp=unix", "--property=ActiveState,ExecMainStartTimestamp", "--", unit})
	if err != nil {
		return false, false
	}
	var started time.Time
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "ActiveState":
			running = v == "active"
		case "ExecMainStartTimestamp":
			var n int64
			if _, err := fmt.Sscanf(v, "@%d", &n); err == nil && n > 0 {
				started = time.Unix(n, 0)
			}
		}
	}
	fi, err := os.Stat(s.Path(k3sBinary))
	if !running || started.IsZero() || err != nil {
		return running, false
	}
	return true, started.Before(fi.ModTime().Truncate(time.Second))
}

// k3sNodeFormat is one node: name, kubelet release and Ready, tab separated.
const k3sNodeFormat = `jsonpath={.metadata.name}{"\t"}{.status.nodeInfo.kubeletVersion}{"\t"}{.status.conditions[?(@.type=="Ready")].status}{"\n"}`

// kubeNodes reads the Kubernetes nodes with the kubeconfig (a fixed, read-only command): every node,
// or only the one named (an agent's kubelet may read its own node only).
func (s system) kubeNodes(ctx context.Context, kubeconfig, name string) ([]NodeState, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args := []string{"kubectl", "get", "nodes", "--output=" + k3s.NodesFormat}
	if name != "" {
		if !noderev.ValidNode(name) {
			return nil, fmt.Errorf("%q is not a node name", name)
		}
		args = []string{"kubectl", "get", "node", name, "--output=" + k3sNodeFormat}
	}
	out, err := s.Run(cctx, progK3s, args, "KUBECONFIG="+kubeconfig)
	if err != nil {
		return nil, err
	}
	var nodes []NodeState
	for _, n := range k3s.ParseK3sNodes(out) {
		nodes = append(nodes, NodeState{Name: n.Name, Version: n.Version, Ready: n.Ready})
	}
	return nodes, nil
}

// etcdStatus asks the local etcd member for the members (with the server's own etcd client
// certificate, as k3s does), and each member whether it is healthy. It reports their names only.
func (s system) etcdStatus(ctx context.Context) *EtcdState {
	dir := s.Path(etcdTLSDir)
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "server-client.crt"), filepath.Join(dir, "server-client.key"))
	if err != nil {
		return &EtcdState{Error: "the etcd client certificate cannot be read: " + redact(err.Error())}
	}
	ca, err := os.ReadFile(filepath.Join(dir, "server-ca.crt"))
	if err != nil {
		return &EtcdState{Error: "the etcd CA cannot be read: " + redact(err.Error())}
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return &EtcdState{Error: "the etcd CA is not a PEM certificate"}
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil,
		TLSClientConfig: &tls.Config{Certificates: []tls.Certificate{cert}, RootCAs: pool, MinVersion: tls.VersionTLS12}}}
	var list struct {
		Members []struct {
			Name       string   `json:"name"`
			ClientURLs []string `json:"clientURLs"`
			IsLearner  bool     `json:"isLearner"`
		} `json:"members"`
	}
	if err := etcdCall(ctx, client, "POST", etcdLocal+"/v3/cluster/member/list", &list); err != nil {
		return &EtcdState{Error: "the member list cannot be read: " + redact(err.Error())}
	}
	e := &EtcdState{}
	for _, m := range list.Members {
		em := EtcdMember{Name: m.Name, Learner: m.IsLearner}
		if len(m.ClientURLs) > 0 {
			if u, err := url.Parse(m.ClientURLs[0]); err == nil && u.Scheme == "https" {
				var h struct {
					Health string `json:"health"`
				}
				em.Healthy = etcdCall(ctx, client, "GET", strings.TrimSuffix(m.ClientURLs[0], "/")+"/health", &h) == nil && h.Health == "true"
			}
		}
		e.Members = append(e.Members, em)
	}
	slices.SortFunc(e.Members, func(a, b EtcdMember) int { return strings.Compare(a.Name, b.Name) })
	return e
}

func etcdCall(ctx context.Context, c *http.Client, method, u string, v any) error {
	var body io.Reader
	if method == "POST" {
		body = bytes.NewReader([]byte("{}"))
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// upgradeFile is mamelet's record of an upgrade it began: what it reports, and what it needs to
// finish or undo it after a restart.
type upgradeFile struct {
	UpgradeRecord
	Node      string `json:"node"`
	Role      string `json:"role"`
	Unit      string `json:"unit"`
	Members   int    `json:"members,omitempty"`
	Operation string `json:"operation"`
	Attempt   int    `json:"attempt"`
	// Deadline (unix seconds): an upgrade not Ready by then is rolled back.
	Deadline int64 `json:"deadline"`
}

func (s system) stateDir() string {
	if s.StateDir == "" {
		return ""
	}
	return s.Path(s.StateDir)
}

// loadUpgradeRecord reads the record (nil: none). One that cannot be read is an error: nothing
// is upgraded on top of it.
func loadUpgradeRecord(dir string) (*upgradeFile, error) {
	b, err := os.ReadFile(filepath.Join(dir, recordName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("mamelet's record of a k3s upgrade (%s) cannot be read: %w", recordName, err)
	}
	var r upgradeFile
	if err := json.Unmarshal(b, &r); err != nil || (r.State != RecordUpgrading && r.State != RecordFailed) {
		return nil, fmt.Errorf("mamelet's record of a k3s upgrade (%s in its state directory) is not one it wrote: look at it, and remove it", recordName)
	}
	return &r, nil
}

func saveUpgradeRecord(dir string, r upgradeFile) error {
	b, err := json.Marshal(r, json.Deterministic(true))
	if err != nil {
		return err
	}
	return mamelet.WriteFile(filepath.Join(dir, recordName), b, 0o600)
}

// copyBinary copies the binary at from (under Root) to a new file next to the binary and returns it.
func (s system) copyBinary(from string) (string, error) {
	src, err := os.Open(s.Path(from))
	if err != nil {
		return "", err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(s.Path(k3sBinary)), ".k3s-*")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(tmp, src)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o755)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// keepPrevious keeps the binary in place as the previous one, atomically.
func (s system) keepPrevious() error {
	tmp, err := s.copyBinary(k3sBinary)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, s.Path(previousBinary)); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// selfNode reads the node's own Kubernetes node: a server with its own kubeconfig, an agent with its
// kubelet's.
func (s system) selfNode(ctx context.Context, role, node string) (NodeState, error) {
	kubeconfig := kubeletKubeconfig
	if role == noderev.K3sServer {
		kubeconfig = k3sKubeconfig
	}
	nodes, err := s.kubeNodes(ctx, kubeconfig, node)
	if err != nil {
		return NodeState{}, err
	}
	for _, n := range nodes {
		if n.Name == node {
			return n, nil
		}
	}
	return NodeState{}, fmt.Errorf("Kubernetes has no node named %s", node)
}

// unhealthy says why the node is not well ("" when it is): k3s runs the binary on disk, its
// Kubernetes node is Ready (at version, unless it is ""), and on a server etcd has exactly members
// members, all healthy.
func (s system) unhealthy(ctx context.Context, role, node, version, unit string, members int) string {
	if running, stale := s.unitProcess(ctx, unit); !running {
		return unit + " does not run"
	} else if stale {
		return unit + " runs an older process than the binary"
	}
	n, err := s.selfNode(ctx, role, node)
	if err != nil {
		return "its Kubernetes node cannot be read: " + redact(err.Error())
	}
	if !n.Ready {
		return "its Kubernetes node is not Ready"
	}
	if version != "" {
		d, okD := ParseRelease(version)
		got, okN := ParseRelease(n.Version)
		if !okD || !okN || d.Compare(got) != 0 {
			return "its Kubernetes node reports " + n.Version + ", not " + version
		}
	}
	if role == noderev.K3sServer {
		e := etcdProbe(ctx, s)
		switch {
		case e == nil:
			return "etcd cannot be read"
		case e.Error != "":
			return "etcd: " + e.Error
		case !e.Healthy(members):
			return fmt.Sprintf("etcd has %d of %d members healthy, and %d are wanted", e.HealthyCount(), len(e.Members), members)
		}
	}
	return ""
}

// waitHealthy waits up to timeout for the node to be well (unhealthy says ""), and says why it is
// not when the time is up.
func (s system) waitHealthy(ctx context.Context, role, node, version, unit string, members int, timeout time.Duration) string {
	end := existingNow().Add(timeout)
	for {
		if err := existingSleep(ctx, pollInterval); err != nil {
			return "mamelet stopped waiting: " + err.Error()
		}
		why := s.unhealthy(ctx, role, node, version, unit, members)
		if why == "" {
			return ""
		}
		if !existingNow().Before(end) {
			return why
		}
	}
}

// rollback puts the previous binary back (when it is the one the upgrade replaced), restarts the
// unit, waits for the node, and records the upgrade as failed: the cluster's upgrade stops there. It
// says what it did.
func (s system) rollback(ctx context.Context, dir string, rec upgradeFile, why string) string {
	detail := why
	prev, err := mamelet.FileSHA256(s.Path(previousBinary))
	switch {
	case err != nil || prev != rec.Replaces:
		detail += "; the previous binary is not there (or is not the one replaced), so k3s is left at " + rec.Version + ": put the previous release back by hand"
	default:
		tmp, err := s.copyBinary(previousBinary)
		if err == nil {
			err = os.Rename(tmp, s.Path(k3sBinary))
			if err != nil {
				os.Remove(tmp)
			}
		}
		if err != nil {
			detail += "; putting the previous binary back failed (" + redact(err.Error()) + "): put it back by hand from " + previousBinary
			break
		}
		_ = s.Restart(ctx, rec.Unit)
		if again := s.waitHealthy(ctx, rec.Role, rec.Node, "", rec.Unit, rec.Members, RollbackTimeout); again == "" {
			detail += "; mamelet put the previous binary back and restarted " + rec.Unit + ", and the node is well again on it"
		} else {
			detail += "; mamelet put the previous binary back and restarted " + rec.Unit + ", and the node is not well on it either (" + again + "): look at the node now"
		}
	}
	rec.State, rec.Detail = RecordFailed, redact(detail)
	_ = saveUpgradeRecord(dir, rec)
	return rec.Detail
}

// actExisting carries out the upgrade grant (before mamelet's own update).
func actExisting(ctx context.Context, x *mamelet.Act, phase mamelet.Phase) bool {
	if phase != mamelet.BeforeUpdate || !x.Online {
		return false
	}
	m := partOfRevision(x.Revision)
	if m == nil || m.Upgrade == nil {
		return false
	}
	g := m.Upgrade.Grant
	if x.Done(g.Operation, g.Attempt) {
		return false
	}
	outcome, detail, changed := system{x.System}.upgradeExisting(ctx, x.Node, *m)
	if outcome != "" {
		x.Record(g.Operation, g.Attempt, outcome, detail)
	}
	return changed
}

// upgradeExisting carries out an approved upgrade of a member. It changes nothing until every check
// holds; then, on a server, it takes an etcd snapshot, keeps the binary it replaces, replaces it,
// restarts the unit and waits for the node. A node that is not well in time gets the previous binary
// back, and the upgrade is recorded as failed. The outcome "" records nothing: an upgrade of an
// earlier round is still under way (Recover finishes it).
func (s system) upgradeExisting(ctx context.Context, node string, m Member) (outcome, detail string, changed bool) {
	u := *m.Upgrade
	refused := func(why string) (string, string, bool) {
		return noderev.OutcomeRefused, why + "; nothing was changed", false
	}
	dir := s.stateDir()
	if dir == "" {
		return refused("mamelet has no state directory to keep a record of the upgrade in")
	}
	rec, err := loadUpgradeRecord(dir)
	if err != nil {
		return refused(redact(err.Error()))
	}
	if rec != nil {
		switch {
		case rec.State == RecordFailed && rec.SHA256 == u.SHA256:
			return refused("an upgrade of this node to " + rec.Version + " failed before (" + rec.Detail + "); remove " + recordName + " from mamelet's state directory to try again")
		case rec.State == RecordUpgrading:
			if rec.SHA256 == u.SHA256 && s.unhealthy(ctx, m.Role, node, u.Version, u.Unit, u.Members) == "" {
				os.Remove(filepath.Join(dir, recordName))
				return noderev.OutcomeDone, "k3s " + u.Version + " runs on " + node + " (an upgrade mamelet was cut short in finished)", false
			}
			return "", "", false
		}
	}
	unit, err := s.unitState()
	switch {
	case err != nil:
		return refused("the unit of k3s cannot be read: " + redact(err.Error()))
	case unit.Name != u.Unit:
		return refused(fmt.Sprintf("k3s runs as %q, and the approved plan saw %q (plan again)", unit.Name, u.Unit))
	case unit.Mode != m.Role:
		return refused(fmt.Sprintf("the unit runs k3s %q, and the approved plan is for a %s", unit.Mode, m.Role))
	}
	bin, err := mamelet.FileSHA256(s.Path(k3sBinary))
	if err != nil {
		return refused("the k3s binary cannot be read: " + redact(err.Error()))
	}
	if bin == u.SHA256 && s.unhealthy(ctx, m.Role, node, u.Version, u.Unit, u.Members) == "" {
		return noderev.OutcomeDone, "k3s " + u.Version + " already runs on " + node, false
	}
	if bin != u.Replaces {
		return refused(fmt.Sprintf("the k3s binary has sha256 %s, not the %s the approved plan saw (plan again)", short(bin), short(u.Replaces)))
	}
	// The cluster as this node sees it, before anything changes.
	if why := s.unhealthy(ctx, m.Role, node, "", u.Unit, u.Members); why != "" {
		return refused("the node is not well enough to be upgraded: " + why)
	}
	tmp, err := s.fetchK3s(ctx, u.Version, u.SHA256)
	if err != nil {
		return noderev.OutcomeFailed, redact(err.Error()) + "; nothing was changed", false
	}
	defer os.Remove(tmp)
	snapshot := ""
	if m.Role == noderev.K3sServer {
		// Again, just before: the download may have taken minutes.
		if why := s.unhealthy(ctx, m.Role, node, "", u.Unit, u.Members); why != "" {
			return refused("the node is not well enough to be upgraded: " + why)
		}
		sctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		_, err := s.Run(sctx, progK3s, []string{"etcd-snapshot", "save", "--name", u.Snapshot})
		cancel()
		if err != nil {
			return noderev.OutcomeFailed, "the etcd snapshot failed: " + redact(err.Error()) + "; nothing was changed", false
		}
		snapshot = "; etcd snapshot " + u.Snapshot + " taken first"
	}
	if err := s.keepPrevious(); err != nil {
		return noderev.OutcomeFailed, "keeping the previous binary failed: " + redact(err.Error()) + "; nothing was changed", false
	}
	r := upgradeFile{UpgradeRecord: UpgradeRecord{State: RecordUpgrading, Version: u.Version, SHA256: u.SHA256, Replaces: u.Replaces},
		Node: node, Role: m.Role, Unit: u.Unit, Members: u.Members, Operation: u.Grant.Operation, Attempt: u.Grant.Attempt,
		Deadline: existingNow().Add(ReadyTimeout + time.Minute).Unix()}
	if err := saveUpgradeRecord(dir, r); err != nil {
		return noderev.OutcomeFailed, "mamelet could not keep a record of the upgrade: " + redact(err.Error()) + "; nothing was changed", false
	}
	if err := os.Rename(tmp, s.Path(k3sBinary)); err != nil {
		os.Remove(filepath.Join(dir, recordName))
		return noderev.OutcomeFailed, "replacing the binary failed: " + redact(err.Error()) + "; nothing was changed", false
	}
	restartErr := s.Restart(ctx, u.Unit)
	why := s.waitHealthy(ctx, m.Role, node, u.Version, u.Unit, u.Members, ReadyTimeout)
	if why == "" {
		os.Remove(filepath.Join(dir, recordName))
		well := "its Kubernetes node is Ready at " + u.Version
		if m.Role == noderev.K3sServer {
			well += fmt.Sprintf(" and etcd has %d of %d members healthy", u.Members, u.Members)
		}
		return noderev.OutcomeDone, fmt.Sprintf("upgraded k3s on %s to %s and restarted %s: %s%s; the previous binary is kept as %s",
			node, u.Version, u.Unit, well, snapshot, previousBinary), true
	}
	if restartErr != nil {
		why = redact(restartErr.Error()) + "; " + why
	}
	detail = s.rollback(ctx, dir, r, fmt.Sprintf("k3s %s was not well within %s of its restart (%s)", u.Version, ReadyTimeoutText, why))
	return noderev.OutcomeFailed, detail + "; the cluster's upgrade stops here (MAM-PLAN-0207)", true
}

func short(sum string) string { return sum[:min(12, len(sum))] }

// recoverExisting finishes, at the start of a round, an upgrade mamelet was stopped in the middle of:
// done when the node is well on the new release, nothing when the binary was not replaced yet, and
// rolled back once the record's deadline has passed.
func recoverExisting(ctx context.Context, sys *mamelet.System) {
	s := system{sys}
	dir := s.stateDir()
	if dir == "" {
		return
	}
	rec, err := loadUpgradeRecord(dir)
	if err != nil || rec == nil || rec.State != RecordUpgrading {
		return
	}
	bin, _ := mamelet.FileSHA256(s.Path(k3sBinary))
	if bin == rec.Replaces {
		if _, stale := s.unitProcess(ctx, rec.Unit); !stale {
			os.Remove(filepath.Join(dir, recordName)) // stopped before the binary was replaced
			return
		}
	}
	why := s.unhealthy(ctx, rec.Role, rec.Node, rec.Version, rec.Unit, rec.Members)
	if bin == rec.SHA256 && why == "" {
		os.Remove(filepath.Join(dir, recordName))
		return
	}
	if existingNow().Unix() < rec.Deadline {
		return
	}
	if bin != rec.SHA256 {
		why = "the binary is not the new release"
	}
	s.rollback(ctx, dir, *rec, fmt.Sprintf("mamelet stopped during the upgrade to %s, and the node was not well by its deadline (%s)", rec.Version, why))
}

// existingResults is the recorded outcome of the upgrade grant.
func existingResults(rev *noderev.Revision, phase mamelet.Phase, known func(op string, attempt int) (noderev.Result, bool)) []noderev.Result {
	if phase != mamelet.BeforeUpdate {
		return nil
	}
	m := partOfRevision(rev)
	if m == nil || m.Upgrade == nil {
		return nil
	}
	if r, ok := known(m.Upgrade.Grant.Operation, m.Upgrade.Grant.Attempt); ok {
		return []noderev.Result{r}
	}
	return nil
}
