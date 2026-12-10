package k3sexisting

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/mamelet"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/provider/node"
)

// The token as it is on a member: in the token file, in config.yaml and in the unit's arguments. No
// report, plan or record may ever have it.
const secret = "K10secretsecretsecret::server:do-not-leak-0123456789"

// The unit the upstream install script writes (a joining server), and an agent's (named k3s.service,
// as on the target cluster).
const installServerUnit = `[Unit]
Description=Lightweight Kubernetes
Documentation=https://k3s.io
Wants=network-online.target
After=network-online.target

[Install]
WantedBy=multi-user.target

[Service]
Type=notify
EnvironmentFile=-/etc/default/%N
EnvironmentFile=-/etc/sysconfig/%N
EnvironmentFile=-/etc/systemd/system/k3s.service.env
KillMode=process
Delegate=yes
LimitNOFILE=1048576
TimeoutStartSec=0
Restart=always
RestartSec=5s
ExecStartPre=/bin/sh -xc '! /usr/bin/systemctl is-enabled --quiet nm-cloud-setup.service 2>/dev/null'
ExecStartPre=-/sbin/modprobe br_netfilter
ExecStartPre=-/sbin/modprobe overlay
ExecStart=/usr/local/bin/k3s \
    server \
	'--server' \
	'https://k3s.example.internal:6443' \
	'--token' \
	'` + secret + `' \

`

var installAgentUnit = strings.NewReplacer("    server \\", "    agent \\", "'--token' \\\n\t'"+secret+"' \\", "'--token-file' \\\n\t'/etc/rancher/k3s/cluster-token' \\").Replace(installServerUnit)

const configYAML = `# example
cluster-init: true
token: "` + secret + `"
tls-san:
  - k3s.example.internal
disable:
  - servicelb
flannel-backend: vxlan
`

func binaryOf(version string) []byte { return []byte("k3s binary " + version + "\n") }

func sumOf(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// fakeNode is a member: files under a root, systemd, kubectl and etcd, and a release server.
type fakeNode struct {
	t        *testing.T
	root     string
	name     string
	role     string
	sys      *mamelet.System
	commands []string
	// running is the release k3s runs (what the binary was at its last restart); started when.
	running string
	started int64
	// readyAt says whether the node becomes Ready running a release.
	readyAt       func(version string) bool
	etcd          EtcdState
	snapshotFails bool
	// snapshotOf is the release the binary was when the snapshot was taken ("" none).
	snapshotOf string
	now        time.Time
	// etcdHook changes etcd before each look at it; localDown: the local member does not answer
	// (only the peers can be asked, and this node's member is not healthy).
	etcdHook  func(f *fakeNode)
	localDown bool
	// peerProbes counts the looks at etcd that asked the peers.
	peerProbes int
	// onSnapshot and onRestart run when k3s takes the snapshot and when the unit restarts.
	onSnapshot, onRestart func(f *fakeNode)
	// versionOut replaces what `k3s --version` says.
	versionOut string
	// restartFails says whether the restart fails (it runs onRestart first).
	restartFails func(f *fakeNode) bool
}

func newFakeNode(t *testing.T, name, role string) *fakeNode {
	f := &fakeNode{t: t, root: t.TempDir(), name: name, role: role, running: oldVer, started: time.Now().Unix() + 5,
		readyAt: func(string) bool { return true }, now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
	f.etcd = EtcdState{Members: []EtcdMember{{Name: "k3s-1-1a2b3c4d", Healthy: true}, {Name: "k3s-2-2b3c4d5e", Healthy: true}, {Name: "k3s-3-3c4d5e6f", Healthy: true}}}
	f.write(k3sBinary, binaryOf(oldVer), 0o755)
	unit := installServerUnit
	if role == "agent" {
		unit = installAgentUnit
	}
	f.write(k3sUnit, []byte(unit), 0o644)
	f.write(k3sConfig, []byte(configYAML), 0o600)
	f.write("/etc/rancher/k3s/cluster-token", []byte(secret+"\n"), 0o600)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, v := range []string{oldVer, newVer} {
			if (strings.HasSuffix(r.URL.Path, "/k3s") || strings.HasSuffix(r.URL.Path, "/k3s-arm64")) && strings.Contains(r.URL.Path, strings.SplitN(v, "+", 2)[0]+"+") {
				w.Write(binaryOf(v))
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	f.sys = &mamelet.System{Runner: f, Root: f.root, StateDir: "/var/lib/mamelet", HTTP: srv.Client(), K3sReleases: srv.URL}
	if err := os.MkdirAll(f.sys.Path("/var/lib/mamelet"), 0o700); err != nil {
		t.Fatal(err)
	}
	oldSleep, oldNow, oldProbe, oldDisk := existingSleep, existingNow, etcdProbe, diskSpace
	existingSleep = func(ctx context.Context, _ time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		f.now = f.now.Add(pollInterval)
		return nil
	}
	existingNow = func() time.Time { return f.now }
	etcdProbe = func(_ context.Context, _ system, peers map[string]EtcdPeer) (*EtcdState, map[string]EtcdPeer) {
		if f.etcdHook != nil {
			f.etcdHook(f)
		}
		members := slices.Clone(f.etcd.Members)
		if f.localDown {
			if len(peers) == 0 {
				return &EtcdState{Error: "the member list cannot be read: connection refused"}, nil
			}
			f.peerProbes++
			e := &EtcdState{}
			for _, name := range slices.Sorted(maps.Keys(peers)) {
				healthy := false
				for _, m := range members {
					healthy = healthy || (m.Name == name && m.Healthy && !MemberOf(name, f.name))
				}
				e.Members = append(e.Members, EtcdMember{Name: name, Healthy: healthy})
			}
			return e, peers
		}
		urls := map[string]EtcdPeer{}
		for i, m := range members {
			urls[m.Name] = EtcdPeer{URL: "https://" + m.Name + ".example.internal:2379", ID: uint64(i + 1)}
		}
		return &EtcdState{Members: members}, urls
	}
	diskSpace = func(string) (int64, int64, error) { return 10 << 30, 20 << 30, nil }
	t.Cleanup(func() { existingSleep, existingNow, etcdProbe, diskSpace = oldSleep, oldNow, oldProbe, oldDisk })
	return f
}

func (f *fakeNode) write(path string, b []byte, mode os.FileMode) {
	f.t.Helper()
	p := filepath.Join(f.root, path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, b, mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeNode) read(path string) string {
	b, _ := os.ReadFile(filepath.Join(f.root, path))
	return string(b)
}

// onDisk is the release of the binary on disk.
func (f *fakeNode) onDisk() string {
	return strings.TrimSuffix(strings.TrimPrefix(f.read(k3sBinary), "k3s binary "), "\n")
}

func (f *fakeNode) Run(_ context.Context, program string, args []string, _ []string) ([]byte, []byte, int, error) {
	f.commands = append(f.commands, program+" "+strings.Join(args, " "))
	switch program {
	case progSystemctl:
		switch args[0] {
		case "show":
			return []byte(fmt.Sprintf("ActiveState=active\nExecMainStartTimestamp=@%d\n", f.started)), nil, 0, nil
		case "restart":
			if f.onRestart != nil {
				f.onRestart(f)
			}
			if f.restartFails != nil && f.restartFails(f) {
				f.commands = append(f.commands, "(failed)")
				return nil, []byte("Job for k3s.service canceled."), 1, nil
			}
			f.running, f.started = f.onDisk(), time.Now().Unix()+5
			return nil, nil, 0, nil
		}
	case progK3s:
		switch {
		case args[0] == "--version":
			if f.versionOut != "" {
				return []byte(f.versionOut), nil, 0, nil
			}
			return []byte("k3s version " + f.onDisk() + " (0123abcd)\ngo version go1.24.9\n"), nil, 0, nil
		case args[0] == "etcd-snapshot":
			if f.snapshotFails {
				return nil, []byte("etcd-snapshot: context deadline exceeded"), 1, nil
			}
			f.snapshotOf = f.onDisk()
			if f.onSnapshot != nil {
				f.onSnapshot(f)
			}
			return []byte("Snapshot " + args[3] + " saved.\n"), nil, 0, nil
		case args[0] == "kubectl" && args[1] == "get":
			ready := "False"
			if f.readyAt(f.running) {
				ready = "True"
			}
			line := f.name + "\t" + strings.SplitN(f.running, "+", 2)[0] + "\t" + ready + "\n"
			if args[2] == "nodes" {
				return []byte(line + "k3s-4\t" + strings.SplitN(oldVer, "+", 2)[0] + "\tTrue\n"), nil, 0, nil
			}
			return []byte(line), nil, 0, nil
		}
	}
	return nil, []byte("unexpected " + program), 1, nil
}

func (f *fakeNode) did(prefix string) bool {
	return slices.ContainsFunc(f.commands, func(c string) bool { return strings.HasPrefix(c, prefix) })
}

// etcFiles are the files under /etc, with their content: an upgrade changes none of them.
func (f *fakeNode) etcFiles() map[string]string {
	out := map[string]string{}
	filepath.WalkDir(filepath.Join(f.root, "etc"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			out[p] = string(b)
		}
		return nil
	})
	return out
}

func (f *fakeNode) member(op string) Member {
	u := &ExistingUpgrade{Version: newVer, SHA256: sumOf(binaryOf(newVer)), Replaces: sumOf(binaryOf(oldVer)), Unit: "k3s",
		Grant: noderev.Once{Operation: op, Attempt: 1, Action: ActionUpgradeExisting}}
	if f.role == "server" {
		u.Snapshot, u.Servers = SnapshotName(newVer), servers3
	}
	return Member{Role: f.role, Upgrade: u}
}

func (f *fakeNode) upgrade(op string) (string, string, bool) {
	return f.upgradeIn(context.Background(), op)
}

func (f *fakeNode) upgradeIn(ctx context.Context, op string) (string, string, bool) {
	return system{f.sys}.upgradeExisting(ctx, f.name, f.member(op))
}

func (f *fakeNode) observe() ExistingObserved {
	return system{f.sys}.observeExisting(context.Background(), f.role, f.name)
}

const op1, op2 = "op-aaaaaaaaaaaaaaaaaaaaaaaa", "op-bbbbbbbbbbbbbbbbbbbbbbbb"

func TestObserveAnInstallScriptServer(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	o := f.observe()
	if o.Binary.Version != oldVer || o.Binary.SHA256 != sumOf(binaryOf(oldVer)) || o.Unit.Name != "k3s" || o.Unit.Mode != "server" ||
		o.Unit.Origin != originInstall || o.Unit.JoinSHA256 != JoinDigest(join) || !o.Config.Exists || !o.Config.ClusterInit || !o.Running || o.Stale ||
		len(o.Nodes) != 2 || !o.Nodes[0].Ready || o.Etcd == nil || !o.Etcd.Healthy(servers3) || o.Record != nil || o.Error != "" {
		t.Errorf("%+v", o)
	}
	if raw := string(encodeExisting(o)); strings.Contains(raw, secret) || strings.Contains(raw, "do-not-leak") || strings.Contains(raw, "example.internal") {
		t.Errorf("the report has the token: %s", raw)
	}
	for _, c := range f.commands {
		if strings.Contains(c, "cluster-token") || strings.Contains(c, secret) {
			t.Errorf("mamelet ran %s", c)
		}
	}
}

func TestObserveAnAgentNamedK3s(t *testing.T) {
	f := newFakeNode(t, "k3s-4", "agent")
	o := f.observe()
	if o.Unit.Name != "k3s" || o.Unit.Mode != "agent" || o.Unit.JoinSHA256 != JoinDigest(join) || o.Etcd != nil || len(o.Nodes) != 1 || o.Nodes[0].Name != "k3s-4" {
		t.Errorf("%+v", o)
	}
	if !slices.ContainsFunc(f.commands, func(c string) bool { return strings.Contains(c, "get node k3s-4") }) {
		t.Errorf("an agent reads its own node only: %v", f.commands)
	}
}

func TestParseUnitAndConfig(t *testing.T) {
	if u := ParseUnit("[Service]\nExecStart=/usr/local/bin/k3s server --cluster-init --server=https://192.0.2.10:6443/\n"); u.Mode != "server" || !u.ClusterInit || u.JoinSHA256 != JoinDigest("https://192.0.2.10:6443") || u.Origin != originOther {
		t.Errorf("%+v", u)
	}
	if u := ParseUnit("[Service]\nExecStart=/usr/local/bin/k3s agent -s ${K3S_URL}\n"); u.Mode != "agent" || u.JoinSHA256 != "" {
		t.Errorf("a variable is not a join URL: %+v", u)
	}
	if c := ParseConfig("server: \"https://k3s.example.internal:6443\" # vip\ncluster-init: false\n  server: https://nested.example:1\n"); c.JoinSHA256 != JoinDigest(join) || c.ClusterInit {
		t.Errorf("%+v", c)
	}
}

func TestUpgradeAServer(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	etc := f.etcFiles()
	outcome, detail, changed := f.upgrade(op1)
	if outcome != noderev.OutcomeDone || !changed {
		t.Fatalf("%s: %s", outcome, detail)
	}
	if f.onDisk() != newVer || f.running != newVer || f.read(previousBinary) != string(binaryOf(oldVer)) {
		t.Errorf("binary %s, running %s, previous %q", f.onDisk(), f.running, f.read(previousBinary))
	}
	if f.snapshotOf != oldVer || !f.did(progK3s+" etcd-snapshot save --name mamela-pre-upgrade-v1-34-2-k3s1") {
		t.Errorf("the snapshot was taken at %q: %v", f.snapshotOf, f.commands)
	}
	if i, j := slices.IndexFunc(f.commands, func(c string) bool { return strings.Contains(c, "etcd-snapshot") }),
		slices.IndexFunc(f.commands, func(c string) bool { return strings.Contains(c, "restart") }); i < 0 || j < i {
		t.Errorf("the snapshot comes before the restart: %v", f.commands)
	}
	if got := f.etcFiles(); fmt.Sprint(got) != fmt.Sprint(etc) {
		t.Errorf("the upgrade changed /etc (the unit, config.yaml, the token)")
	}
	if _, err := os.Stat(f.sys.Path("/var/lib/mamelet/" + recordName)); err == nil {
		t.Error("the record of a finished upgrade is left")
	}
	for _, want := range []string{"etcd snapshot mamela-pre-upgrade-v1-34-2-k3s1 taken first", "Ready at " + newVer, "etcd's members k3s-1, k3s-2, k3s-3 are all healthy"} {
		if !strings.Contains(detail, want) {
			t.Errorf("%q does not say %q", detail, want)
		}
	}
	// The same grant again (mamelet restarted): already done.
	if outcome, _, changed := f.upgrade(op1); outcome != noderev.OutcomeDone || changed {
		t.Errorf("again: %s %v", outcome, changed)
	}
}

func TestUpgradeIsRefusedOnAnUnhealthyNode(t *testing.T) {
	for name, spoil := range map[string]func(f *fakeNode){
		"etcd with a member down":   func(f *fakeNode) { f.etcd.Members[2].Healthy = false },
		"etcd with a fourth member": func(f *fakeNode) { f.etcd.Members = append(f.etcd.Members, EtcdMember{Name: "x", Healthy: true}) },
		"etcd with a learner":       func(f *fakeNode) { f.etcd.Members[1].Learner = true },
		"etcd with another server":  func(f *fakeNode) { f.etcd.Members[2].Name = "k3s-9-3c4d5e6f" },
		"etcd cannot be read":       func(f *fakeNode) { f.localDown = true },
		"the node not Ready":        func(f *fakeNode) { f.readyAt = func(string) bool { return false } },
		"the binary since the plan": func(f *fakeNode) {
			f.write(k3sBinary, binaryOf("v1.33.7+k3s1"), 0o755)
			f.started = time.Now().Unix() + 5
		},
		"another unit": func(f *fakeNode) {
			os.Remove(filepath.Join(f.root, k3sUnit))
			f.write(k3sAgentUnit, []byte(installAgentUnit), 0o644)
		},
		"a unit of another role": func(f *fakeNode) { f.write(k3sUnit, []byte(installAgentUnit), 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeNode(t, "k3s-2", "server")
			spoil(f)
			before := f.read(k3sBinary)
			outcome, detail, changed := f.upgrade(op1)
			if outcome != noderev.OutcomeRefused || changed || !strings.Contains(detail, "nothing was changed") {
				t.Errorf("%s %v: %s", outcome, changed, detail)
			}
			if f.read(k3sBinary) != before || f.did(progK3s+" etcd-snapshot") || f.did(progSystemctl+" restart") {
				t.Errorf("something changed: %v", f.commands)
			}
		})
	}
}

func TestUpgradeStopsWhenTheSnapshotFails(t *testing.T) {
	f := newFakeNode(t, "k3s-1", "server")
	f.snapshotFails = true
	outcome, detail, _ := f.upgrade(op1)
	if outcome != noderev.OutcomeFailed || !strings.Contains(detail, "snapshot failed") || f.onDisk() != oldVer || f.did(progSystemctl+" restart") {
		t.Errorf("%s: %s %v", outcome, detail, f.commands)
	}
}

// A node that does not come back Ready on the new release gets the previous binary back, and the
// failure stays recorded: the cluster's upgrade stops (the plan says MAM-PLAN-0207) until a person
// removes the record or declares another release.
func TestUpgradeRollsBack(t *testing.T) {
	f := newFakeNode(t, "k3s-3", "server")
	f.readyAt = func(v string) bool { return v != newVer }
	outcome, detail, changed := f.upgrade(op1)
	if outcome != noderev.OutcomeFailed || !changed || !strings.Contains(detail, "put the previous binary back") || !strings.Contains(detail, "well again") {
		t.Fatalf("%s: %s", outcome, detail)
	}
	if f.onDisk() != oldVer || f.running != oldVer {
		t.Errorf("binary %s, running %s", f.onDisk(), f.running)
	}
	o := f.observe()
	if o.Record == nil || o.Record.State != RecordFailed || o.Record.SHA256 != sumOf(binaryOf(newVer)) {
		t.Errorf("%+v", o.Record)
	}
	if outcome, detail, _ := f.upgrade(op2); outcome != noderev.OutcomeRefused || !strings.Contains(detail, "failed before") {
		t.Errorf("a second attempt: %s %s", outcome, detail)
	}
}

// mamelet killed in the middle: Recover finishes or undoes what it began, whatever the revision.
func TestRecoverAnInterruptedUpgrade(t *testing.T) {
	rec := func(f *fakeNode, deadline time.Time) {
		saveUpgradeRecord(f.sys.Path("/var/lib/mamelet"), upgradeFile{UpgradeRecord: UpgradeRecord{State: RecordUpgrading, Version: newVer,
			SHA256: sumOf(binaryOf(newVer)), Replaces: sumOf(binaryOf(oldVer))}, Node: f.name, Role: f.role, Unit: "k3s", Servers: servers3,
			Operation: op1, Attempt: 1, Deadline: deadline.Unix()})
	}
	// Stopped after the restart, and the node is not well on the new release by the deadline: rolled
	// back.
	f := newFakeNode(t, "k3s-2", "server")
	f.write(previousBinary, binaryOf(oldVer), 0o755)
	f.write(k3sBinary, binaryOf(newVer), 0o755)
	f.running = newVer
	f.readyAt = func(v string) bool { return v != newVer }
	rec(f, f.now.Add(time.Minute))
	recoverExisting(context.Background(), f.sys)
	if f.onDisk() != newVer || f.observe().Record.State != RecordUpgrading {
		t.Fatalf("before the deadline nothing is undone: %s", f.onDisk())
	}
	f.now = f.now.Add(2 * time.Minute)
	recoverExisting(context.Background(), f.sys)
	if f.onDisk() != oldVer || f.observe().Record.State != RecordFailed {
		t.Errorf("after the deadline: %s %+v", f.onDisk(), f.observe().Record)
	}
	// Stopped before the binary was replaced: nothing to undo.
	g := newFakeNode(t, "k3s-1", "server")
	rec(g, g.now.Add(-time.Minute))
	recoverExisting(context.Background(), g.sys)
	if g.observe().Record != nil || g.onDisk() != oldVer {
		t.Errorf("%+v", g.observe().Record)
	}
	// Stopped after the restart, and the node is well on the new release: done.
	h := newFakeNode(t, "k3s-3", "server")
	h.write(k3sBinary, binaryOf(newVer), 0o755)
	h.running, h.started = newVer, time.Now().Unix()+5
	rec(h, h.now.Add(-time.Minute))
	recoverExisting(context.Background(), h.sys)
	if h.observe().Record != nil || h.onDisk() != newVer {
		t.Errorf("%+v", h.observe().Record)
	}
}

func TestUpgradeAnAgent(t *testing.T) {
	f := newFakeNode(t, "k3s-4", "agent")
	outcome, detail, _ := f.upgrade(op1)
	if outcome != noderev.OutcomeDone || f.onDisk() != newVer || f.did(progK3s+" etcd-snapshot") {
		t.Errorf("%s: %s %v", outcome, detail, f.commands)
	}
}

// A whole round: the revision's part is checked, the grant carried out once, its result and the
// observation reported, and the report lists the extension (capability negotiation).
func TestARoundWithTheExtension(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	m := f.member(op1)
	m.Upgrade.Grant.Expires = time.Time{}
	rev := noderev.Revision{Schema: noderev.Schema, Node: "k3s-2", VMID: 7002, Serial: 1, IssuedAt: now, ExpiresAt: now.Add(time.Hour)}
	setExistingPart(&rev, ExistingPart{Member: &m})
	signed, err := noderev.Sign(key, rev)
	if err != nil {
		t.Fatal(err)
	}
	cp := &roundCP{signed: signed}
	a := &mamelet.Agent{Config: mamelet.Config{Node: "k3s-2", VMID: 7002, RevisionKey: key.Public().(ed25519.PublicKey), StateDir: "/var/lib/mamelet"},
		CP: cp, System: f.sys, State: mamelet.FileState{Path: filepath.Join(t.TempDir(), "state.json")}, Now: func() time.Time { return now }, Version: "test"}
	rep, err := a.Round(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Extensions[ExistingName] != ExistingWire || len(rep.Results) != 1 || rep.Results[0].Outcome != noderev.OutcomeDone || f.onDisk() != newVer {
		t.Fatalf("%+v %v", rep.Results, rep.Extensions)
	}
	if strings.Contains(string(rep.Ext[ExistingName]), secret) {
		t.Error("the report has the token")
	}
	restarts := strings.Count(strings.Join(f.commands, "\n"), "restart")
	if _, err := a.Round(context.Background()); err != nil || strings.Count(strings.Join(f.commands, "\n"), "restart") != restarts {
		t.Errorf("a grant is carried out once: %v", err)
	}
	// A part mamelet cannot read is refused alone.
	rev.Ext[ExistingName] = []byte(`{"member":{"role":"server","upgrade":{"unit":"sshd"}}}`)
	rev.Serial = 2
	if cp.signed, err = noderev.Sign(key, rev); err != nil {
		t.Fatal(err)
	}
	rep, _ = a.Round(context.Background())
	if rep.ExtRefused[ExistingName] == "" {
		t.Errorf("%+v", rep.ExtRefused)
	}
}

type roundCP struct {
	signed  noderev.Signed
	reports []noderev.Report
}

func (c *roundCP) Revision(context.Context) (noderev.Signed, error) { return c.signed, nil }
func (c *roundCP) Report(_ context.Context, r noderev.Report) error {
	c.reports = append(c.reports, r)
	return nil
}

// restarts counts the unit's restarts.
func (f *fakeNode) restarts() int {
	return strings.Count(strings.Join(f.commands, "\n"), progSystemctl+" restart")
}

func (f *fakeNode) record() *upgradeFile {
	f.t.Helper()
	r, err := loadUpgradeRecord(f.sys.Path("/var/lib/mamelet"))
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// k3s-3's etcd member goes down once the node runs version (another member's own failure).
func memberDownAt(version string) func(f *fakeNode) {
	return func(f *fakeNode) { f.etcd.Members[2].Healthy = f.running != version }
}

// This node is well on the new release, but another member is not: the node is not the problem, so
// it is not rolled back (that restart could take the quorum away); the failure is recorded and the
// cluster's upgrade stops.
func TestUpgradeLeavesTheNewReleaseWhenAnotherMemberFails(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	f.etcdHook = memberDownAt(newVer)
	outcome, detail, changed := f.upgrade(op1)
	if outcome != noderev.OutcomeFailed || !changed || !strings.Contains(detail, "left it at "+newVer) || !strings.Contains(detail, "k3s-3-3c4d5e6f") {
		t.Fatalf("%s: %s", outcome, detail)
	}
	if f.onDisk() != newVer || f.running != newVer || f.restarts() != 1 {
		t.Errorf("binary %s, running %s, %d restarts", f.onDisk(), f.running, f.restarts())
	}
	if r := f.record(); r == nil || r.State != RecordFailed {
		t.Errorf("%+v", r)
	}
}

// This node is not well on the new release, and another member is down too: putting the previous
// binary back means restarting this server, which could take the quorum away. Nothing is restarted.
func TestNoRollbackWhileAnotherMemberIsDown(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	f.readyAt = func(v string) bool { return v != newVer }
	f.etcdHook = memberDownAt(newVer)
	outcome, detail, _ := f.upgrade(op1)
	if outcome != noderev.OutcomeFailed || !strings.Contains(detail, "quorum") || !strings.Contains(detail, "did not put the previous binary back") {
		t.Fatalf("%s: %s", outcome, detail)
	}
	if f.onDisk() != newVer || f.restarts() != 1 {
		t.Errorf("binary %s, %d restarts", f.onDisk(), f.restarts())
	}
	if r := f.record(); r == nil || r.State != RecordFailed || !strings.Contains(r.Detail, "quorum") {
		t.Errorf("%+v", r)
	}
}

// The failure is recorded before the rollback begins: an interruption during it cannot lose it.
func TestTheFailureIsRecordedBeforeTheRollback(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	f.readyAt = func(v string) bool { return v != newVer }
	var atRollback *upgradeFile
	f.onRestart = func(f *fakeNode) {
		if f.onDisk() == oldVer && f.running == newVer {
			atRollback = f.record()
		}
	}
	outcome, detail, _ := f.upgrade(op1)
	if outcome != noderev.OutcomeFailed || f.onDisk() != oldVer || f.restarts() != 2 {
		t.Fatalf("%s: %s (%d restarts)", outcome, detail, f.restarts())
	}
	if atRollback == nil || atRollback.State != RecordFailed || !strings.Contains(atRollback.Detail, "began to put the previous binary back") {
		t.Errorf("the record at the rollback's restart: %+v", atRollback)
	}
	// Were mamelet killed there, Recover would leave the failed record alone.
	recoverExisting(context.Background(), f.sys)
	if r := f.record(); r == nil || r.State != RecordFailed {
		t.Errorf("%+v", r)
	}
}

// When this server's own etcd does not answer after the restart, mamelet asks the other members (at
// the URLs it found before) whether they are healthy, and rolls back only when they are.
func TestRollbackAsksThePeersWhenTheLocalEtcdIsDown(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	f.etcdHook = func(f *fakeNode) { f.localDown = f.running == newVer }
	outcome, detail, _ := f.upgrade(op1)
	if outcome != noderev.OutcomeFailed || !strings.Contains(detail, "well again") || !strings.Contains(detail, "its etcd member k3s-2-2b3c4d5e is not healthy") {
		t.Fatalf("%s: %s", outcome, detail)
	}
	if f.onDisk() != oldVer || f.restarts() != 2 || f.peerProbes == 0 {
		t.Errorf("binary %s, %d restarts, %d looks at the peers", f.onDisk(), f.restarts(), f.peerProbes)
	}
	if strings.Contains(detail, "example.internal") {
		t.Errorf("the detail has a host name: %s", detail)
	}
	// The same, with another member down as well: no rollback.
	g := newFakeNode(t, "k3s-2", "server")
	g.etcdHook = func(f *fakeNode) {
		f.localDown = f.running == newVer
		f.etcd.Members[2].Healthy = f.running != newVer
	}
	if outcome, detail, _ := g.upgrade(op1); outcome != noderev.OutcomeFailed || g.onDisk() != newVer || g.restarts() != 1 || !strings.Contains(detail, "quorum") {
		t.Errorf("%s: %s (%d restarts)", outcome, detail, g.restarts())
	}
}

// The cluster is looked at once more just before the binary is replaced and k3s restarted: the
// snapshot and the copy may take minutes.
func TestUpgradeChecksAgainJustBeforeTheRestart(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	f.onSnapshot = func(f *fakeNode) { f.etcd.Members[0].Healthy = false }
	outcome, detail, changed := f.upgrade(op1)
	if outcome != noderev.OutcomeRefused || changed || !strings.Contains(detail, "just before its restart") || !strings.Contains(detail, "k3s-1-1a2b3c4d") {
		t.Fatalf("%s %v: %s", outcome, changed, detail)
	}
	if f.onDisk() != oldVer || f.restarts() != 0 || f.record() != nil {
		t.Errorf("binary %s, %d restarts, record %+v", f.onDisk(), f.restarts(), f.record())
	}
	// An agent too: its node not Ready any more.
	a := newFakeNode(t, "k3s-4", "agent")
	looks := 0
	a.readyAt = func(string) bool { looks++; return looks < 2 }
	if outcome, detail, _ := a.upgrade(op1); outcome != noderev.OutcomeRefused || !strings.Contains(detail, "just before its restart") || a.onDisk() != oldVer || a.restarts() != 0 {
		t.Errorf("%s: %s", outcome, detail)
	}
}

// Recover restarts k3s only to roll back a node that is not well, with the rest of the cluster
// healthy; never when the old process still runs, when someone replaced the binary, or while another
// member is down. Those it records as failed.
func TestRecoverDoesNotRestartWhatItShouldNot(t *testing.T) {
	rec := func(f *fakeNode) {
		saveUpgradeRecord(f.sys.Path("/var/lib/mamelet"), upgradeFile{UpgradeRecord: UpgradeRecord{State: RecordUpgrading, Version: newVer,
			SHA256: sumOf(binaryOf(newVer)), Replaces: sumOf(binaryOf(oldVer))}, Node: f.name, Role: f.role, Unit: "k3s", Servers: servers3,
			Operation: op1, Attempt: 1, Deadline: f.now.Add(-time.Minute).Unix()})
		f.write(previousBinary, binaryOf(oldVer), 0o755)
	}
	for name, c := range map[string]struct {
		setup func(f *fakeNode)
		disk  string
		says  string
	}{
		"the old process still runs": {func(f *fakeNode) {
			f.started = time.Now().Unix() - 100
			f.write(k3sBinary, binaryOf(newVer), 0o755)
		}, newVer, "the old process still runs"},
		"someone replaced the binary": {func(f *fakeNode) {
			f.write(k3sBinary, binaryOf("v1.33.9+k3s1"), 0o755)
		}, "v1.33.9+k3s1", "someone replaced it"},
		"another member is down": {func(f *fakeNode) {
			f.write(k3sBinary, binaryOf(newVer), 0o755)
			f.running = newVer
			f.readyAt = func(v string) bool { return v != newVer }
			f.etcd.Members[2].Healthy = false
		}, newVer, "quorum"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeNode(t, "k3s-2", "server")
			c.setup(f)
			rec(f)
			recoverExisting(context.Background(), f.sys)
			r := f.record()
			if r == nil || r.State != RecordFailed || !strings.Contains(r.Detail, c.says) {
				t.Errorf("%+v", r)
			}
			if f.onDisk() != c.disk || f.restarts() != 0 {
				t.Errorf("binary %s, %d restarts", f.onDisk(), f.restarts())
			}
		})
	}
}

func TestUpgradeNeedsFreeSpace(t *testing.T) {
	for name, space := range map[string][2]int64{
		"less than the margin":            {60 << 20, 1 << 30},
		"less than 5% of the file system": {4 << 30, 100 << 30},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeNode(t, "k3s-2", "server")
			diskSpace = func(string) (int64, int64, error) { return space[0], space[1], nil }
			outcome, detail, _ := f.upgrade(op1)
			if outcome != noderev.OutcomeRefused || !strings.Contains(detail, "not enough free space") {
				t.Errorf("%s: %s", outcome, detail)
			}
			if f.onDisk() != oldVer || f.did(progK3s+" etcd-snapshot") || f.restarts() != 0 {
				t.Errorf("something changed: %v", f.commands)
			}
		})
	}
	// The snapshots' file system is checked too, with twice etcd's database.
	f := newFakeNode(t, "k3s-2", "server")
	f.write(etcdDB, make([]byte, 1<<20), 0o600)
	f.write(k3sConfig, []byte("etcd-snapshot-dir: /srv/snapshots\n"), 0o600)
	var asked []string
	diskSpace = func(dir string) (int64, int64, error) {
		asked = append(asked, strings.TrimPrefix(dir, f.root))
		if strings.HasPrefix(dir, filepath.Join(f.root, "usr")) {
			return 10 << 30, 20 << 30, nil
		}
		return 65 << 20, 1 << 30, nil
	}
	if outcome, detail, _ := f.upgrade(op1); outcome != noderev.OutcomeRefused || !strings.Contains(detail, "etcd snapshots (/srv/snapshots)") {
		t.Errorf("%s: %s (asked %v)", outcome, detail, asked)
	}
}

func TestAPreReleaseIsNoRelease(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	f.versionOut = "k3s version v1.33.6-rc1+k3s1 (0123abcd)\n"
	if b := (system{f.sys}).binaryState(context.Background()); b.Version != "" || b.Error == "" {
		t.Errorf("%+v", b)
	}
	f.versionOut = "k3s version v1.33.6+k3s1\n"
	if b := (system{f.sys}).binaryState(context.Background()); b.Version != "v1.33.6+k3s1" {
		t.Errorf("%+v", b)
	}
}

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		`Get "https://k3s-2.example.internal:2379/health": dial tcp 192.0.2.12:2379: connect: connection refused`: `Get "https://<host>:2379/health": dial tcp <address>:2379: connect: connection refused`,
		`dial tcp: lookup vip.example.internal on 127.0.0.53:53: no such host`:                                    `dial tcp: lookup <host> on 127.0.0.53:53: no such host`,
		`dial tcp k3s.example.internal:6443: i/o timeout`:                                                         `dial tcp <host>:6443: i/o timeout`,
		`x509: certificate is valid for k3s-1, k3s.example.internal, localhost, not other.example.internal`:       `x509: certificate is valid for <hosts>, not <host>`,
		`Get "https://[2001:db8::12]:2379/health": refused`:                                                       `Get "https://[<address>]:2379/health": refused`,
		`Get "https://127.0.0.1:2379/v3/cluster/member/list": status 503`:                                         `Get "https://127.0.0.1:2379/v3/cluster/member/list": status 503`,
		`open /etc/rancher/k3s/config.yaml: permission denied`:                                                    `open /etc/rancher/k3s/config.yaml: permission denied`,
	} {
		if got := redact(in); got != want {
			t.Errorf("redact(%q)\n = %q\nwant %q", in, got, want)
		}
	}
}

// mamelet stopped (SIGTERM) while it waits for the node after the restart: it decides and records
// nothing, and Recover finishes the upgrade at the next round. On an agent, too.
func TestAStoppedMameletLeavesTheUpgradeToRecover(t *testing.T) {
	for _, role := range []string{"server", "agent"} {
		t.Run(role, func(t *testing.T) {
			name := map[string]string{"server": "k3s-2", "agent": "k3s-4"}[role]
			f := newFakeNode(t, name, role)
			f.readyAt = func(v string) bool { return v != newVer }
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.onRestart = func(f *fakeNode) {
				if f.running == oldVer {
					cancel() // mamelet gets SIGTERM during the restart
				}
			}
			outcome, detail, changed := f.upgradeIn(ctx, op1)
			if outcome != "" || detail != "" || !changed {
				t.Fatalf("%q %q %v", outcome, detail, changed)
			}
			if r := f.record(); r == nil || r.State != RecordUpgrading || f.onDisk() != newVer || f.restarts() != 1 {
				t.Fatalf("record %+v, binary %s, %d restarts", r, f.onDisk(), f.restarts())
			}
			// The next round, after the deadline: Recover rolls back.
			f.now = f.now.Add(ReadyTimeout + 2*time.Minute)
			recoverExisting(context.Background(), f.sys)
			if r := f.record(); r == nil || r.State != RecordFailed || f.onDisk() != oldVer || f.running != oldVer || !strings.Contains(r.Detail, "well again") {
				t.Errorf("record %+v, binary %s, running %s", r, f.onDisk(), f.running)
			}
		})
	}
}

// A restart that failed is never reported as done.
func TestARollbackWhoseRestartFailsSaysSo(t *testing.T) {
	f := newFakeNode(t, "k3s-4", "agent")
	f.readyAt = func(v string) bool { return v != newVer }
	f.restartFails = func(f *fakeNode) bool { return f.running == newVer }
	outcome, detail, _ := f.upgrade(op1)
	if outcome != noderev.OutcomeFailed || !strings.Contains(detail, "restarting k3s failed") || strings.Contains(detail, "and restarted") {
		t.Errorf("%s: %s", outcome, detail)
	}
	if r := f.record(); r == nil || r.State != RecordFailed || !strings.Contains(r.Detail, "may still run "+newVer) {
		t.Errorf("%+v", r)
	}
}

// A failure that cannot be recorded stops everything: no rollback, no restart.
func TestNoRollbackWithoutTheFailureOnRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	f := newFakeNode(t, "k3s-2", "server")
	f.readyAt = func(v string) bool { return v != newVer }
	dir := f.sys.Path("/var/lib/mamelet")
	f.onRestart = func(f *fakeNode) {
		if f.running == oldVer {
			os.Chmod(dir, 0o500)
		}
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	outcome, detail, _ := f.upgrade(op1)
	if outcome != noderev.OutcomeFailed || !strings.Contains(detail, "could not record the failure") {
		t.Errorf("%s: %s", outcome, detail)
	}
	if f.onDisk() != newVer || f.restarts() != 1 {
		t.Errorf("binary %s, %d restarts", f.onDisk(), f.restarts())
	}
	os.Chmod(dir, 0o700)
	if r := f.record(); r == nil || r.State != RecordUpgrading {
		t.Errorf("the record: %+v", r)
	}
}

// A failure of another release is not overwritten by a new upgrade: a person looks at it first.
func TestAnEarlierFailureOfAnotherReleaseBlocks(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	saveUpgradeRecord(f.sys.Path("/var/lib/mamelet"), upgradeFile{UpgradeRecord: UpgradeRecord{State: RecordFailed, Version: "v1.34.1+k3s1",
		SHA256: sumOf(binaryOf("v1.34.1+k3s1")), Replaces: sumOf(binaryOf(oldVer)), Detail: "it was not Ready"}, Node: f.name, Role: f.role, Unit: "k3s"})
	outcome, detail, _ := f.upgrade(op1)
	if outcome != noderev.OutcomeRefused || !strings.Contains(detail, "failed before") || f.onDisk() != oldVer {
		t.Errorf("%s: %s", outcome, detail)
	}
	if r := f.record(); r == nil || r.Version != "v1.34.1+k3s1" || r.Detail != "it was not Ready" {
		t.Errorf("the record was overwritten: %+v", r)
	}
}

// On a node that is observe-only or protected now, Recover restarts nothing: it records the failure.
// mamelet learns it from the revision (the part says held) and keeps it in its record.
func TestRecoverRestartsNothingOnAHeldNode(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	f.write(previousBinary, binaryOf(oldVer), 0o755)
	f.write(k3sBinary, binaryOf(newVer), 0o755)
	f.running = newVer
	f.readyAt = func(v string) bool { return v != newVer }
	saveUpgradeRecord(f.sys.Path("/var/lib/mamelet"), upgradeFile{UpgradeRecord: UpgradeRecord{State: RecordUpgrading, Version: newVer,
		SHA256: sumOf(binaryOf(newVer)), Replaces: sumOf(binaryOf(oldVer))}, Node: f.name, Role: f.role, Unit: "k3s", Servers: servers3,
		Operation: op1, Attempt: 1, Deadline: f.now.Add(-time.Minute).Unix()})
	rev := &noderev.Revision{Node: f.name}
	setExistingPart(rev, ExistingPart{Member: &Member{Role: "server"}})
	protectExisting(rev)
	rep := noderev.Report{}
	observeExistingNode(context.Background(), f.sys, rev, &rep)
	if r := f.record(); r == nil || !r.Held {
		t.Fatalf("the record does not say held: %+v", r)
	}
	recoverExisting(context.Background(), f.sys)
	if r := f.record(); r == nil || r.State != RecordFailed || !strings.Contains(r.Detail, "observe-only or protected") || f.onDisk() != newVer || f.restarts() != 0 {
		t.Errorf("record %+v, binary %s, %d restarts", r, f.onDisk(), f.restarts())
	}
	// Taken out of observe-only again: the next revision says so, and the record forgets it.
	g := newFakeNode(t, "k3s-2", "server")
	saveUpgradeRecord(g.sys.Path("/var/lib/mamelet"), upgradeFile{UpgradeRecord: UpgradeRecord{State: RecordUpgrading, Version: newVer,
		SHA256: sumOf(binaryOf(newVer)), Replaces: sumOf(binaryOf(oldVer))}, Node: g.name, Role: g.role, Unit: "k3s", Held: true, Deadline: g.now.Unix()})
	rev = &noderev.Revision{Node: g.name}
	setExistingPart(rev, ExistingPart{Member: &Member{Role: "server"}})
	observeExistingNode(context.Background(), g.sys, rev, &rep)
	if r := g.record(); r == nil || r.Held {
		t.Errorf("%+v", r)
	}
}

// Where the snapshots go is resolved as k3s does: the unit's flags over config.yaml.d (the last file
// wins) over config.yaml. Another data directory, or a value mamelet cannot read, is refused.
func TestWhereTheSnapshotsGo(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string
		unit  string
		want  string
		err   string
	}{
		"the default":            {want: snapshotsDir},
		"config.yaml":            {files: map[string]string{k3sConfig: "etcd-snapshot-dir: /srv/a\n"}, want: "/srv/a"},
		"config.yaml.d wins":     {files: map[string]string{k3sConfig: "etcd-snapshot-dir: /srv/a\n", k3sConfigDir + "/10-x.yaml": "etcd-snapshot-dir: /srv/b\n", k3sConfigDir + "/20-y.yml": "etcd-snapshot-dir: '/srv/c'\n", k3sConfigDir + "/notes.txt": "etcd-snapshot-dir: /srv/z\n"}, want: "/srv/c"},
		"the unit's flag wins":   {files: map[string]string{k3sConfigDir + "/10-x.yaml": "etcd-snapshot-dir: /srv/b\n"}, unit: "--etcd-snapshot-dir=/srv/u", want: "/srv/u"},
		"another data-dir":       {files: map[string]string{k3sConfigDir + "/10-x.yaml": "data-dir: /data/k3s\n"}, err: "default data directory"},
		"data-dir in the unit":   {unit: "-d /data/k3s", err: "default data directory"},
		"the default data-dir":   {files: map[string]string{k3sConfig: "data-dir: /var/lib/rancher/k3s/\n"}, want: snapshotsDir},
		"a value it cannot read": {files: map[string]string{k3sConfigDir + "/10-x.yaml": "etcd-snapshot-dir:\n  - /srv/a\n"}, err: "not an absolute path"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeNode(t, "k3s-2", "server")
			os.Remove(filepath.Join(f.root, k3sConfig))
			for path, text := range c.files {
				f.write(path, []byte(text), 0o600)
			}
			if c.unit != "" {
				f.write(k3sUnit, []byte(strings.Replace(installServerUnit, "    server \\", "    server \\\n\t'"+strings.ReplaceAll(c.unit, " ", "' '")+"' \\", 1)), 0o644)
			}
			got, err := system{f.sys}.k3sDirs("k3s")
			switch {
			case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
				t.Errorf("err = %v, want %q", err, c.err)
			case c.err == "" && (err != nil || got != c.want):
				t.Errorf("%q %v, want %q", got, err, c.want)
			}
		})
	}
	// An upgrade refuses what it cannot resolve.
	f := newFakeNode(t, "k3s-2", "server")
	f.write(k3sConfigDir+"/10-x.yaml", []byte("data-dir: /data/k3s\n"), 0o600)
	if outcome, detail, _ := f.upgrade(op1); outcome != noderev.OutcomeRefused || !strings.Contains(detail, "default data directory") {
		t.Errorf("%s: %s", outcome, detail)
	}
}

func TestTheUpgradeWaitBoundsEveryPart(t *testing.T) {
	look := 30*time.Second + 30*time.Second + 5*time.Second*(2+9)
	worst := 10*time.Minute + 5*time.Minute + 2*2*time.Minute + 5*time.Minute + 3*time.Minute + 6*look + 2*5*time.Second
	if LookTimeout != look || UpgradeWorstCase != worst {
		t.Errorf("look %s (%s), worst case %s (%s)", LookTimeout, look, UpgradeWorstCase, worst)
	}
	if UpgradeWait < worst+5*time.Minute || UpgradeWait < 45*time.Minute || UpgradeWait > node.MaxGrantWait {
		t.Errorf("UpgradeWait %s: the worst case is %s, and the cap %s", UpgradeWait, worst, node.MaxGrantWait)
	}
	if mamelet.StartTimeout > RestartTimeout {
		t.Errorf("a restart may take %s, more than the %s counted", mamelet.StartTimeout, RestartTimeout)
	}
}
