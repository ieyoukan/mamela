package k3sexisting

import (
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
	etcdProbe   = func(ctx context.Context, s system, peers map[string]EtcdPeer) (*EtcdState, map[string]EtcdPeer) {
		return s.etcdStatus(ctx, peers)
	}
)

// pollInterval is how often mamelet looks at the node while it waits for it.
const pollInterval = 5 * time.Second

func init() {
	mamelet.Register(mamelet.Extension{
		Name:     ExistingName,
		Wire:     LinksWire, // it reads a part of ExistingWire too (LinksWire only adds members)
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
	s := system{sys}
	s.markHeld(m.Held)
	o := s.observeExisting(ctx, m.Role, rev.Node)
	if len(m.Links) > 0 {
		o.Links, o.Leftovers = s.observeLinks(m.Links)
	}
	if rep.Ext == nil {
		rep.Ext = map[string]jsontext.Value{}
	}
	rep.Ext[ExistingName] = encodeExisting(o)
}

// markHeld keeps in the record of an upgrade under way whether the node is held (observe-only or
// protected) as the revision says: Recover, which runs before the next revision is fetched, then
// restarts nothing on a held node.
func (s system) markHeld(held bool) {
	dir := s.stateDir()
	if dir == "" {
		return
	}
	if rec, err := loadUpgradeRecord(dir); err == nil && rec != nil && rec.State == RecordUpgrading && rec.Held != held {
		rec.Held = held
		_ = saveUpgradeRecord(dir, *rec) // if it cannot be written, neither can the failure Recover writes before any restart
	}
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
			o.Etcd, _ = etcdProbe(ctx, s, nil)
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

// What a report does not carry (a plan may be shown in public, in a pull request's comment): IPv4
// and IPv6 addresses, and host names where an error names one (a URL, a lookup, a dial, the names
// a certificate is valid for).
var (
	ipv4Re  = regexp.MustCompile(`\b[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\b`)
	ipv6Re  = regexp.MustCompile(`\[[0-9A-Fa-f:.%]*:[0-9A-Fa-f:.%]*\]`)
	sanRe   = regexp.MustCompile(`(certificate is valid for )(.*?)(, not )(\S+)`)
	hostRes = []*regexp.Regexp{
		regexp.MustCompile(`(https?://)([^/\s:"'\[\]]+)`),
		regexp.MustCompile(`(lookup )([^\s:]+)`),
		regexp.MustCompile(`(dial (?:tcp|udp)[46]? )([^\s:\[\]]+)`),
	}
)

// redact is what mamelet reports of a message: no address but the loopback's, no host name but
// localhost where it can tell one, at most 600 characters.
func redact(s string) string {
	s = ipv4Re.ReplaceAllStringFunc(s, func(a string) string {
		if strings.HasPrefix(a, "127.") {
			return a
		}
		return "<address>"
	})
	s = ipv6Re.ReplaceAllStringFunc(s, func(a string) string {
		if a == "[::1]" {
			return a
		}
		return "[<address>]"
	})
	s = sanRe.ReplaceAllString(s, "${1}<hosts>${3}<host>")
	for _, re := range hostRes {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			sub := re.FindStringSubmatch(m)
			if host := sub[2]; host == "localhost" || host == "<address>" || strings.HasPrefix(host, "127.") {
				return m
			}
			return sub[1] + "<host>"
		})
	}
	if r := []rune(s); len(r) > 600 {
		s = string(r[:600]) + "…"
	}
	return s
}

// versionRe is the release `k3s --version` names on its first line ("k3s version v1.33.6+k3s1 (...)").
// A pre-release ("v1.33.6-rc1+k3s1") is no release.
var versionRe = regexp.MustCompile(`^k3s version (v[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}(?:\+k3s[0-9]{1,4})?)(?:\s|$)`)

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
	name, text, err := s.unitText()
	if err != nil || name == "" {
		return UnitState{}, err
	}
	u := ParseUnit(text)
	u.Name = name
	return u, nil
}

// unitText is the name and text of the unit that runs k3s (unitState; "" when there is none).
func (s system) unitText() (name, text string, err error) {
	for _, c := range []struct{ name, path string }{{unitK3s, k3sUnit}, {unitK3sAgent, k3sAgentUnit}} {
		b, err := s.readSmall(c.path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", "", err
		}
		return c.name, string(b), nil
	}
	return "", "", nil
}

// ParseUnit reads what Mamela needs of a k3s unit: who wrote it (as its text says), the mode its
// ExecStart runs (server or agent), its --server (as JoinDigest) and --cluster-init. Nothing else of it is kept: an
// ExecStart may hold a token (--token), and it is never reported.
func ParseUnit(text string) UnitState {
	var u UnitState
	switch {
	case isMameletUnit(text):
		u.Origin = originMamelet
	case isInstallUnit(text):
		u.Origin = originInstall
	default:
		u.Origin = originOther
	}
	args := execStart(text)
	if len(args) == 0 || args[0] != k3sBinary {
		return u
	}
	args = args[1:]
	server := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case u.Mode == "" && (a == "server" || a == "agent"):
			u.Mode = a
		case a == "--cluster-init":
			u.ClusterInit = true
		case (a == "--server" || a == "-s") && i+1 < len(args):
			server = args[i+1]
			i++
		case strings.HasPrefix(a, "--server="):
			server = strings.TrimPrefix(a, "--server=")
		}
	}
	if ValidJoin(strings.TrimSuffix(server, "/")) { // else something else (a variable, a typo): not a URL Mamela compares
		u.JoinSHA256 = JoinDigest(server)
	}
	return u
}

// isInstallUnit is whether a unit looks like one the upstream install script wrote: its description
// and documentation, and an ExecStart of /usr/local/bin/k3s. It is only reported (no decision rests
// on it), so it is lenient: the script's environment files and limits vary with its version and
// options.
func isInstallUnit(text string) bool {
	has := func(key, value string) bool {
		for _, line := range strings.Split(text, "\n") {
			if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.TrimSpace(k) == key && strings.TrimSpace(v) == value {
				return true
			}
		}
		return false
	}
	args := execStart(text)
	return has("Description", "Lightweight Kubernetes") && has("Documentation", "https://k3s.io") && len(args) > 0 && args[0] == k3sBinary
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

// ParseConfig reads config.yaml's top-level server (as JoinDigest) and cluster-init, as plain YAML
// scalars.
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
				c.JoinSHA256 = JoinDigest(value)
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
	cctx, cancel := context.WithTimeout(ctx, SystemctlTimeout)
	defer cancel()
	out, err := s.Run(cctx, progSystemctl, []string{"show", "--timestamp=unix", "--property=ActiveState,ExecMainStartTimestamp", "--", unit})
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
	cctx, cancel := context.WithTimeout(ctx, KubectlTimeout)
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

// etcdStatus reads etcd as this server sees it (etcdReader), with the server's own etcd client
// certificate and etcd's server CA, as k3s does: the members' names, learners and health, and their
// client URLs and IDs (which are never reported). When the local member does not answer and peers
// (an earlier look's) are known, it asks those for their status instead.
func (s system) etcdStatus(ctx context.Context, peers map[string]EtcdPeer) (*EtcdState, map[string]EtcdPeer) {
	dir := s.Path(etcdTLSDir)
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "server-client.crt"), filepath.Join(dir, "server-client.key"))
	if err != nil {
		return &EtcdState{Error: "the etcd client certificate cannot be read: " + redact(err.Error())}, nil
	}
	ca, err := os.ReadFile(filepath.Join(dir, "server-ca.crt"))
	if err != nil {
		return &EtcdState{Error: "the etcd CA cannot be read: " + redact(err.Error())}, nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return &EtcdState{Error: "the etcd CA is not a PEM certificate"}, nil
	}
	r := newEtcdReader(&tls.Config{Certificates: []tls.Certificate{cert}, RootCAs: pool, MinVersion: tls.VersionTLS12})
	defer r.close()
	r.gateway, r.gatewayErr = s.etcdGateway()
	if r.gatewayErr != nil {
		r.gateway = ""
	}
	return r.read(ctx, peers)
}

// newEtcdReader is an etcdReader with conf: HTTP/1.1 to the gateway, HTTP/2 only (ALPN h2) to the
// members, no proxy, and EtcdCallTimeout for each call.
func newEtcdReader(conf *tls.Config) etcdReader {
	var h2 http.Protocols
	h2.SetHTTP2(true)
	return etcdReader{
		http:    &http.Client{Transport: &http.Transport{Proxy: nil, TLSClientConfig: conf.Clone()}},
		grpc:    &http.Client{Transport: &http.Transport{Proxy: nil, TLSClientConfig: conf.Clone(), Protocols: &h2}},
		timeout: EtcdCallTimeout,
	}
}

func (r etcdReader) close() {
	for _, c := range []*http.Client{r.http, r.grpc} {
		c.CloseIdleConnections()
	}
}

// etcdGateway is where the local etcd member serves its HTTP API: k3s's https://127.0.0.1:2382,
// unless k3s's configuration (the unit, config.yaml, config.yaml.d) sets etcd's
// listen-client-http-urls (etcd-arg) or names another config file, which mamelet does not resolve.
func (s system) etcdGateway() (string, error) {
	name, text, err := s.unitText()
	if err != nil {
		return "", err
	}
	if strings.Contains(text, "listen-client-http-urls") {
		return "", fmt.Errorf("the unit %s sets etcd's listen-client-http-urls: mamelet reads the local etcd member only at k3s's own %s, and does not guess another", name, etcdGatewayURL)
	}
	files, err := s.k3sConfigFiles(execStart(text))
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if strings.Contains(f.text, "listen-client-http-urls") {
			return "", fmt.Errorf("%s sets etcd's listen-client-http-urls: mamelet reads the local etcd member only at k3s's own %s, and does not guess another", f.name, etcdGatewayURL)
		}
	}
	return etcdGatewayURL, nil
}

// upgradeFile is mamelet's record of an upgrade it began: what it reports, and what it needs to
// finish or undo it after a restart.
type upgradeFile struct {
	UpgradeRecord
	Node string `json:"node"`
	Role string `json:"role"`
	Unit string `json:"unit"`
	// Servers are the declared servers (etcd's whole membership); Peers their etcd members' client
	// URLs and IDs as the local member listed them before the upgrade, to ask them when it does not
	// answer. (mamelet 0.12.0 wrote "peers", URLs only, and never with an upgrade under way: it could
	// not read k3s's etcd.)
	Servers []string            `json:"servers,omitempty"`
	Peers   map[string]EtcdPeer `json:"etcd_peers,omitempty"`
	// Held: the last revision said the node is observe-only or protected (Recover restarts nothing).
	Held      bool   `json:"held,omitempty"`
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

// wellness is what mamelet sees, at one moment, of the node and of the rest of its cluster. Only
// what is wrong with this node is a reason to put its previous binary back; what is wrong with the
// rest is a reason to restart nothing.
type wellness struct {
	self   string // why this node is not well ("" it is)
	others string // why the rest of the cluster is not ("" it is; always "" on an agent)
	// peers are etcd's members' client URLs and IDs, as the local member listed them (a server's; kept
	// in the record, never reported).
	peers map[string]EtcdPeer
}

// problem is why the node or the cluster is not well ("" when both are).
func (w wellness) problem() string {
	switch {
	case w.self != "" && w.others != "":
		return w.self + "; and " + w.others
	case w.self != "":
		return w.self
	}
	return w.others
}

// look says how well the node and its cluster are: the node's k3s runs the binary on disk, its
// Kubernetes node is Ready (at version, unless it is ""), and on a server etcd's members are exactly
// the declared servers, this node's own healthy (self) and every other's healthy (others). When the
// local etcd does not answer, it asks the members at peers (the URLs an earlier look found) for their
// health.
func (s system) look(ctx context.Context, role, node, version, unit string, servers []string, peers map[string]EtcdPeer) wellness {
	var w wellness
	var self []string
	if running, stale := s.unitProcess(ctx, unit); !running {
		self = append(self, unit+" does not run")
	} else if stale {
		self = append(self, unit+" runs an older process than the binary")
	}
	if n, err := s.selfNode(ctx, role, node); err != nil {
		self = append(self, "its Kubernetes node cannot be read: "+redact(err.Error()))
	} else if !n.Ready {
		self = append(self, "its Kubernetes node is not Ready")
	} else if version != "" {
		d, okD := ParseRelease(version)
		got, okN := ParseRelease(n.Version)
		if !okD || !okN || d.Compare(got) != 0 {
			self = append(self, "its Kubernetes node reports "+n.Version+", not "+version)
		}
	}
	if role == noderev.K3sServer {
		e, urls := etcdProbe(ctx, s, peers)
		w.peers = urls
		switch {
		case e == nil || e.Error != "":
			why := "etcd cannot be read"
			if e != nil {
				why = "etcd: " + e.Error
			}
			self = append(self, why)
			w.others = why + ", so the health of the other members is not known"
		default:
			var others []string
			if why := e.Membership(servers); why != "" {
				others = append(others, "etcd's members are not the declared servers ("+why+")")
			}
			var sick []string
			for _, m := range e.Members {
				switch {
				case MemberOf(m.Name, node):
					if !m.Healthy {
						self = append(self, "its etcd member "+m.Name+" is not healthy"+suffix(m.why))
					}
				case !m.Healthy:
					sick = append(sick, m.Name+suffix(m.why))
				}
			}
			if len(sick) > 0 {
				others = append(others, "etcd members not healthy: "+strings.Join(sick, ", "))
			}
			w.others = strings.Join(others, "; ")
		}
	}
	w.self = strings.Join(self, "; ")
	return w
}

// waitWell waits up to timeout for the node and its cluster to be well, and says how they were last
// seen.
func (s system) waitWell(ctx context.Context, role, node, version, unit string, servers []string, peers map[string]EtcdPeer, timeout time.Duration) wellness {
	end := existingNow().Add(timeout)
	for {
		if err := existingSleep(ctx, pollInterval); err != nil {
			return wellness{self: "mamelet stopped waiting: " + err.Error(), others: "mamelet stopped waiting"}
		}
		w := s.look(ctx, role, node, version, unit, servers, peers)
		if w.problem() == "" || !existingNow().Before(end) {
			return w
		}
		if len(w.peers) > 0 {
			peers = w.peers
		}
	}
}

// failed ends an upgrade whose node or cluster was not well in time (w: as last seen). It records
// the failure first, so that no interruption loses it (the cluster's upgrade stops on it). Then only
// when this node is the one not well, and the node is not held (observe-only or protected), it puts
// the previous binary back and restarts k3s (rollback); when only the rest of the cluster is not
// well, it restarts nothing more and leaves the new release. It says what it did.
//
// recorded is false when it changed and recorded nothing: mamelet is stopping (ctx is done), or the
// failure could not be written. The record then still says upgrading, and Recover decides at the
// next round; nothing is restarted without the failure on record first.
func (s system) failed(ctx context.Context, dir string, rec upgradeFile, why string, w wellness) (detail string, recorded bool) {
	if ctx.Err() != nil {
		return "", false
	}
	rec.State = RecordFailed
	switch {
	case w.self == "":
		rec.Detail = redact(why + "; this node runs " + rec.Version + " and is well, but the rest of the cluster is not (" + w.others +
			"), so mamelet left it at " + rec.Version + " and restarted nothing more: look at the cluster now")
	case rec.Held:
		rec.Detail = redact(why + "; the node is observe-only or protected now, so mamelet did not put the previous binary back or restart k3s: look at the node, and put back " +
			previousBinary + " by hand if it is needed")
	default:
		rec.Detail = redact(why + "; mamelet began to put the previous binary back (if this stays, it was cut short: look at the node)")
	}
	if err := saveUpgradeRecord(dir, rec); err != nil {
		return redact(why + "; mamelet could not record the failure (" + err.Error() + "), so it changed nothing more and restarted nothing: look at the node and mamelet's state directory"), false
	}
	if w.self == "" || rec.Held {
		return rec.Detail, true
	}
	rec.Detail = redact(why + "; " + s.rollback(ctx, rec))
	if err := saveUpgradeRecord(dir, rec); err != nil {
		return rec.Detail + " (the record of the failure still says that the rollback began: " + redact(err.Error()) + ")", true
	}
	return rec.Detail, true
}

// rollback puts the previous binary back (when it is the one the upgrade replaced) and restarts the
// unit, then waits for the node. On a server it does so only when every other etcd member is healthy
// just before: restarting it otherwise could take etcd's quorum away. It says what it did, and never
// that it restarted k3s when the restart failed.
func (s system) rollback(ctx context.Context, rec upgradeFile) string {
	prev, err := mamelet.FileSHA256(s.Path(previousBinary))
	if err != nil || prev != rec.Replaces {
		return "the previous binary is not there (or is not the one replaced), so k3s is left at " + rec.Version + ": put the previous release back by hand"
	}
	if rec.Role == noderev.K3sServer {
		if w := s.look(ctx, rec.Role, rec.Node, "", rec.Unit, rec.Servers, rec.Peers); w.others != "" {
			return "mamelet did not put the previous binary back or restart k3s: restarting this server could take etcd's quorum away while the rest of the cluster is not well (" +
				w.others + "); look at the cluster now, and put back " + previousBinary + " by hand once it is safe"
		}
	}
	if ctx.Err() != nil {
		return "mamelet was stopped before it put the previous binary back; it changed nothing more: look at the node, and put back " + previousBinary + " by hand if it is needed"
	}
	tmp, err := s.copyBinary(previousBinary)
	if err == nil {
		if err = os.Rename(tmp, s.Path(k3sBinary)); err != nil {
			os.Remove(tmp)
		}
	}
	if err != nil {
		return "putting the previous binary back failed (" + redact(err.Error()) + "): put it back by hand from " + previousBinary
	}
	if err := s.Restart(ctx, rec.Unit); err != nil {
		return "mamelet put the previous binary back, but restarting " + rec.Unit + " failed (" + redact(err.Error()) + "), so k3s may still run " + rec.Version +
			": look at the node now, and restart " + rec.Unit + " by hand once the cluster is healthy"
	}
	again := s.waitWell(ctx, rec.Role, rec.Node, "", rec.Unit, rec.Servers, rec.Peers, RollbackTimeout)
	if again.problem() != "" {
		return "mamelet put the previous binary back and restarted " + rec.Unit + ", and the node or the cluster is not well on it either (" + again.problem() + "): look at the node now"
	}
	return "mamelet put the previous binary back and restarted " + rec.Unit + ", and the node is well again on it"
}

// Free space an upgrade leaves on a file system it writes to, at least: spaceMargin, and
// minFreePercent of the file system. The data directory is the default (dataDir refuses another).
const (
	spaceMargin    = 64 << 20
	minFreePercent = 5
	k3sDataDir     = "/var/lib/rancher/k3s"
	etcdDB         = k3sDataDir + "/server/db/etcd/member/snap/db"
	snapshotsDir   = k3sDataDir + "/server/db/snapshots"
	k3sConfigDir   = "/etc/rancher/k3s/config.yaml.d"
)

// diskSpace is how many bytes of the file system of dir may still be written, and its size (a test
// seam).
var diskSpace = statDisk

// room says why the node has not the space an upgrade needs ("" it has): next to the binary, the new
// release, the previous binary kept and a copy of it for a rollback (three binaries); on a server
// also, where the snapshots go, twice etcd's database. It needs to know where k3s keeps its data and
// its snapshots (k3sDirs); what it cannot resolve is a reason too.
func (s system) room(role, unit string) string {
	fi, err := os.Stat(s.Path(k3sBinary))
	if err != nil {
		return "the k3s binary cannot be read: " + redact(err.Error())
	}
	dir, err := s.k3sDirs(unit)
	if err != nil {
		return redact(err.Error())
	}
	need := 3 * fi.Size()
	if why := s.roomAt(filepath.Dir(s.Path(k3sBinary)), need, "the k3s binary's file system"); why != "" || role != noderev.K3sServer {
		return why
	}
	db := int64(0)
	if fi, err := os.Stat(s.Path(etcdDB)); err == nil {
		db = fi.Size()
	}
	at := s.Path(dir)
	for {
		if _, err := os.Stat(at); err == nil || at == filepath.Dir(at) {
			break
		}
		at = filepath.Dir(at)
	}
	// The same file system as the binary's, or not: both needs, to be sure.
	return s.roomAt(at, need+2*db, "the file system of the etcd snapshots ("+dir+")")
}

func (s system) roomAt(dir string, need int64, what string) string {
	avail, total, err := diskSpace(dir)
	if err != nil {
		return fmt.Sprintf("the free space of %s cannot be read: %s", what, redact(err.Error()))
	}
	keep := max(int64(spaceMargin), total*minFreePercent/100)
	if avail-need < keep {
		return fmt.Sprintf("%s has %d MiB free; the upgrade writes up to %d MiB there and leaves at least %d MiB (%d%%) free", what, avail>>20, need>>20, keep>>20, minFreePercent)
	}
	return ""
}

// k3sDirs is where k3s takes its etcd snapshots, as k3s resolves it: the flags of its unit over
// config.yaml.d/*.yaml and *.yml (in the order of their names, the last wins) over config.yaml, else
// the default. A data directory other than the default is refused (the etcd certificates and the
// kubeconfigs mamelet reads are under it), as is a value mamelet cannot read as an absolute path.
// The unit's environment files (which may hold the token) are not read: a K3S_DATA_DIR or
// K3S_ETCD_SNAPSHOT_DIR there is not seen.
func (s system) k3sDirs(unit string) (snapshots string, err error) {
	unitPath := k3sUnit
	if unit == unitK3sAgent {
		unitPath = k3sAgentUnit
	}
	var args []string
	if b, err := s.readSmall(unitPath); err == nil {
		args = execStart(string(b))
	}
	sources, err := s.k3sConfigFiles(args)
	if err != nil {
		return "", err
	}
	values := map[string]string{}
	for _, src := range sources {
		for _, key := range []string{"data-dir", "etcd-snapshot-dir"} {
			if v, ok := configKey(src.text, key); ok {
				if !strings.HasPrefix(v, "/") {
					return "", fmt.Errorf("%s of %s is not an absolute path mamelet can read (%q)", key, src.name, v)
				}
				values[key] = filepath.Clean(v)
			}
		}
	}
	for i := 0; i < len(args); i++ {
		for _, f := range []struct{ key, flag, short string }{{"data-dir", "--data-dir", "-d"}, {"etcd-snapshot-dir", "--etcd-snapshot-dir", ""}} {
			if v, found := flagValue(args, i, f.flag, f.short); found {
				if !strings.HasPrefix(v, "/") {
					return "", fmt.Errorf("%s of the unit %s is not an absolute path mamelet can read (%q)", f.flag, unit, v)
				}
				values[f.key] = filepath.Clean(v)
			}
		}
	}
	if d, ok := values["data-dir"]; ok && d != k3sDataDir {
		return "", fmt.Errorf("k3s keeps its data in %s, not in %s: Mamela upgrades only a k3s with the default data directory", d, k3sDataDir)
	}
	if d, ok := values["etcd-snapshot-dir"]; ok {
		return d, nil
	}
	return snapshotsDir, nil
}

// flagValue is the value of the flag (--flag v, --flag=v, or the short -x v) at args[i], and whether
// args[i] is that flag.
func flagValue(args []string, i int, flag, short string) (string, bool) {
	a := args[i]
	switch {
	case (a == flag || (short != "" && a == short)) && i+1 < len(args):
		return args[i+1], true
	case strings.HasPrefix(a, flag+"="):
		return strings.TrimPrefix(a, flag+"="), true
	}
	return "", false
}

// configSource is one of k3s's config files: its path and text.
type configSource struct{ name, text string }

// k3sConfigFiles are k3s's config files as k3s reads them: config.yaml, then config.yaml.d/*.yaml
// and *.yml in the order of their names (a later one wins). A unit (its ExecStart's args) that names
// another config file (--config, -c) is refused: mamelet reads only the default one.
func (s system) k3sConfigFiles(args []string) ([]configSource, error) {
	for i := range args {
		if v, found := flagValue(args, i, "--config", "-c"); found && filepath.Clean(v) != k3sConfig {
			return nil, fmt.Errorf("the unit of k3s names the config file %s: mamelet reads only %s", v, k3sConfig)
		}
	}
	var sources []configSource
	if b, err := s.readSmall(k3sConfig); err == nil {
		sources = append(sources, configSource{k3sConfig, string(b)})
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s cannot be read: %w", k3sConfig, err)
	}
	entries, err := os.ReadDir(s.Path(k3sConfigDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s cannot be read: %w", k3sConfigDir, err)
	}
	for _, e := range entries { // sorted by name
		if e.IsDir() || !(strings.HasSuffix(e.Name(), ".yaml") || strings.HasSuffix(e.Name(), ".yml")) {
			continue
		}
		name := k3sConfigDir + "/" + e.Name()
		b, err := s.readSmall(name)
		if err != nil {
			return nil, fmt.Errorf("%s cannot be read: %w", name, err)
		}
		sources = append(sources, configSource{name, string(b)})
	}
	return sources, nil
}

// configKey is the top-level scalar key of a k3s config file, and whether the file has the key.
func configKey(text, key string) (string, bool) {
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimRight(line, "\r"), ":")
		if !ok || k != key {
			continue
		}
		v = strings.TrimSpace(v)
		if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		return strings.Trim(v, `'"`), true
	}
	return "", false
}

// actExisting carries out the grants of the part (before mamelet's own update): the change of the
// CLI links, which restarts nothing, then the upgrade.
func actExisting(ctx context.Context, x *mamelet.Act, phase mamelet.Phase) bool {
	if phase != mamelet.BeforeUpdate || !x.Online {
		return false
	}
	m := partOfRevision(x.Revision)
	if m == nil {
		return false
	}
	changed := false
	if m.Relink != nil {
		if g := m.Relink.Grant; !x.Done(g.Operation, g.Attempt) {
			outcome, detail, did := system{x.System}.relink(x.Node, *m)
			x.Record(g.Operation, g.Attempt, outcome, detail)
			changed = changed || did
		}
	}
	if m.Upgrade == nil {
		return changed
	}
	g := m.Upgrade.Grant
	if x.Done(g.Operation, g.Attempt) {
		return changed
	}
	outcome, detail, did := system{x.System}.upgradeExisting(ctx, x.Node, *m)
	if outcome != "" {
		x.Record(g.Operation, g.Attempt, outcome, detail)
	}
	return changed || did
}

// upgradeExisting carries out an approved upgrade of a member. It changes nothing until every check
// holds; then, on a server, it takes an etcd snapshot, keeps the binary it replaces, looks at the
// node and its cluster once more, replaces the binary, restarts the unit and waits for the node. When
// the node or the cluster is not well in time, the upgrade is recorded as failed (failed). The
// outcome "" records nothing: an upgrade of an earlier round is still under way (Recover finishes it).
func (s system) upgradeExisting(ctx context.Context, node string, m Member) (outcome, detail string, changed bool) {
	u := *m.Upgrade
	refused := func(why string) (string, string, bool) {
		return noderev.OutcomeRefused, why + "; nothing was changed", false
	}
	dir := s.stateDir()
	if dir == "" {
		return refused("mamelet has no state directory to keep a record of the upgrade in")
	}
	if m.Held {
		return refused("the node is observe-only or protected")
	}
	if m.Role == noderev.K3sServer && !slices.Contains(u.Servers, node) {
		return refused(fmt.Sprintf("the approved plan's servers (%s) do not include this node, %s", strings.Join(u.Servers, ", "), node))
	}
	rec, err := loadUpgradeRecord(dir)
	if err != nil {
		return refused(redact(err.Error()))
	}
	if rec != nil {
		switch {
		case rec.State == RecordFailed:
			// Of this release or another: a person looks at it first, and removes the record.
			return refused("an upgrade of this node to " + rec.Version + " failed before (" + rec.Detail + "); remove " + recordName + " from mamelet's state directory once you have looked at it, to upgrade again")
		case rec.State == RecordUpgrading:
			if rec.SHA256 == u.SHA256 && s.look(ctx, m.Role, node, u.Version, u.Unit, u.Servers, rec.Peers).problem() == "" {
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
	if bin == u.SHA256 && s.look(ctx, m.Role, node, u.Version, u.Unit, u.Servers, nil).problem() == "" {
		return noderev.OutcomeDone, "k3s " + u.Version + " already runs on " + node, false
	}
	if bin != u.Replaces {
		return refused(fmt.Sprintf("the k3s binary has sha256 %s, not the %s the approved plan saw (plan again)", short(bin), short(u.Replaces)))
	}
	// The cluster as this node sees it, before anything changes.
	w := s.look(ctx, m.Role, node, "", u.Unit, u.Servers, nil)
	if why := w.problem(); why != "" {
		return refused("the node is not well enough to be upgraded: " + why)
	}
	peers := w.peers
	if why := s.room(m.Role, u.Unit); why != "" {
		return refused("not enough free space: " + why)
	}
	dctx, cancel := context.WithTimeout(ctx, DownloadTimeout)
	tmp, err := s.fetchK3s(dctx, u.Version, u.SHA256)
	cancel()
	if err != nil {
		return noderev.OutcomeFailed, redact(err.Error()) + "; nothing was changed", false
	}
	defer os.Remove(tmp)
	snapshot := ""
	if m.Role == noderev.K3sServer {
		// Again, just before: the download may have taken minutes.
		if why := s.look(ctx, m.Role, node, "", u.Unit, u.Servers, peers).problem(); why != "" {
			return refused("the node is not well enough to be upgraded: " + why)
		}
		sctx, cancel := context.WithTimeout(ctx, SnapshotTimeout)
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
		Node: node, Role: m.Role, Unit: u.Unit, Servers: u.Servers, Peers: peers, Operation: u.Grant.Operation, Attempt: u.Grant.Attempt,
		Deadline: existingNow().Add(ReadyTimeout + time.Minute).Unix()}
	if err := saveUpgradeRecord(dir, r); err != nil {
		return noderev.OutcomeFailed, "mamelet could not keep a record of the upgrade: " + redact(err.Error()) + "; nothing was changed", false
	}
	// Once more, immediately before the restart: the snapshot and the copy may have taken minutes.
	if why := s.look(ctx, m.Role, node, "", u.Unit, u.Servers, peers).problem(); why != "" {
		os.Remove(filepath.Join(dir, recordName))
		return noderev.OutcomeRefused, "the node is not well enough to be upgraded, just before its restart: " + why + "; nothing was changed (the binary in place was kept as " + previousBinary + snapshot + ")", false
	}
	if err := os.Rename(tmp, s.Path(k3sBinary)); err != nil {
		os.Remove(filepath.Join(dir, recordName))
		return noderev.OutcomeFailed, "replacing the binary failed: " + redact(err.Error()) + "; nothing was changed", false
	}
	restartErr := s.Restart(ctx, u.Unit)
	w = s.waitWell(ctx, m.Role, node, u.Version, u.Unit, u.Servers, peers, ReadyTimeout)
	if w.problem() != "" && ctx.Err() != nil {
		// mamelet is stopping (SIGTERM): nothing more is decided or recorded. The record says
		// upgrading, and Recover finishes or undoes it at the next round. No outcome is recorded
		// either: the grant's attempt is carried out by then.
		return "", "", true
	}
	if w.problem() == "" {
		os.Remove(filepath.Join(dir, recordName))
		well := "its Kubernetes node is Ready at " + u.Version
		if m.Role == noderev.K3sServer {
			well += " and etcd's members " + strings.Join(u.Servers, ", ") + " are all healthy"
		}
		return noderev.OutcomeDone, fmt.Sprintf("upgraded k3s on %s to %s and restarted %s: %s%s; the previous binary is kept as %s",
			node, u.Version, u.Unit, well, snapshot, previousBinary), true
	}
	why := w.problem()
	if restartErr != nil {
		why = redact(restartErr.Error()) + "; " + why
	}
	detail, recorded := s.failed(ctx, dir, r, fmt.Sprintf("k3s %s was not well within %s of its restart (%s)", u.Version, ReadyTimeoutText, why), w)
	if !recorded && ctx.Err() != nil {
		return "", "", true
	}
	return noderev.OutcomeFailed, detail + "; the cluster's upgrade stops here (MAM-PLAN-0207)", true
}

func short(sum string) string { return sum[:min(12, len(sum))] }

// recoverExisting finishes, at the start of a round, an upgrade mamelet was stopped in the middle of.
// It restarts k3s only to put the previous binary back, and only as failed does (with the failure on
// record first): never on a node that is observe-only or protected now (the record says so, from the
// last revision mamelet saw), never when the old process still runs (the restart never happened), and
// never when the binary is neither the old nor the new one (a person replaced it); those it records
// as failed, and the cluster's upgrade stops. A record it cannot write stays as it is (upgrading),
// and the next round decides again.
func recoverExisting(ctx context.Context, sys *mamelet.System) {
	s := system{sys}
	dir := s.stateDir()
	if dir == "" || ctx.Err() != nil {
		return
	}
	rec, err := loadUpgradeRecord(dir)
	if err != nil || rec == nil || rec.State != RecordUpgrading {
		return
	}
	stop := func(detail string) {
		r := *rec
		r.State, r.Detail = RecordFailed, redact(detail)
		_ = saveUpgradeRecord(dir, r) // if it cannot be written, the record stays upgrading: nothing was changed
	}
	bin, _ := mamelet.FileSHA256(s.Path(k3sBinary))
	_, stale := s.unitProcess(ctx, rec.Unit)
	if ctx.Err() != nil {
		return
	}
	switch {
	case bin == rec.Replaces && !stale:
		os.Remove(filepath.Join(dir, recordName)) // stopped before the binary was replaced
		return
	case bin == rec.Replaces:
		stop("mamelet stopped during the upgrade to " + rec.Version + "; the binary is the one it replaces, but k3s runs an older process than it: mamelet changed nothing more; look at the node")
		return
	case bin != rec.SHA256:
		stop(fmt.Sprintf("mamelet stopped during the upgrade to %s, and the k3s binary (sha256 %s) is now neither the one it replaces nor the new one: someone replaced it; mamelet changed nothing more and restarted nothing; look at the node", rec.Version, short(bin)))
		return
	case stale:
		stop("mamelet stopped during the upgrade to " + rec.Version + " after it replaced the binary and before it restarted k3s: the old process still runs; mamelet did not restart it or put the old binary back; " +
			"restart k3s by hand (systemctl restart " + rec.Unit + ") once the cluster is healthy, or put back " + previousBinary)
		return
	}
	w := s.look(ctx, rec.Role, rec.Node, rec.Version, rec.Unit, rec.Servers, rec.Peers)
	if w.problem() == "" {
		os.Remove(filepath.Join(dir, recordName))
		return
	}
	if existingNow().Unix() < rec.Deadline {
		return
	}
	s.failed(ctx, dir, *rec, fmt.Sprintf("mamelet stopped during the upgrade to %s, and the node or the cluster was not well by its deadline (%s)", rec.Version, w.problem()), w)
}

// existingResults are the recorded outcomes of the part's grants: the change of the CLI links, then
// the upgrade (the order actExisting carries them out in).
func existingResults(rev *noderev.Revision, phase mamelet.Phase, known func(op string, attempt int) (noderev.Result, bool)) []noderev.Result {
	if phase != mamelet.BeforeUpdate {
		return nil
	}
	m := partOfRevision(rev)
	if m == nil {
		return nil
	}
	var out []noderev.Result
	var grants []noderev.Once
	if m.Relink != nil {
		grants = append(grants, m.Relink.Grant)
	}
	if m.Upgrade != nil {
		grants = append(grants, m.Upgrade.Grant)
	}
	for _, g := range grants {
		if r, ok := known(g.Operation, g.Attempt); ok {
			out = append(out, r)
		}
	}
	return out
}
