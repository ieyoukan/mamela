package k3sexisting

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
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
}

func newFakeNode(t *testing.T, name, role string) *fakeNode {
	f := &fakeNode{t: t, root: t.TempDir(), name: name, role: role, running: oldVer, started: time.Now().Unix() + 5,
		readyAt: func(string) bool { return true }, now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
	f.etcd = EtcdState{Members: []EtcdMember{{Name: "k3s-1-a", Healthy: true}, {Name: "k3s-2-b", Healthy: true}, {Name: "k3s-3-c", Healthy: true}}}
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
	oldSleep, oldNow, oldProbe := existingSleep, existingNow, etcdProbe
	existingSleep = func(context.Context, time.Duration) error { f.now = f.now.Add(pollInterval); return nil }
	existingNow = func() time.Time { return f.now }
	etcdProbe = func(context.Context, system) *EtcdState { e := f.etcd; return &e }
	t.Cleanup(func() { existingSleep, existingNow, etcdProbe = oldSleep, oldNow, oldProbe })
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
			f.running, f.started = f.onDisk(), time.Now().Unix()+5
			return nil, nil, 0, nil
		}
	case progK3s:
		switch {
		case args[0] == "--version":
			return []byte("k3s version " + f.onDisk() + " (0123abcd)\ngo version go1.24.9\n"), nil, 0, nil
		case args[0] == "etcd-snapshot":
			if f.snapshotFails {
				return nil, []byte("etcd-snapshot: context deadline exceeded"), 1, nil
			}
			f.snapshotOf = f.onDisk()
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
		u.Snapshot, u.Members = SnapshotName(newVer), 3
	}
	return Member{Role: f.role, Upgrade: u}
}

func (f *fakeNode) upgrade(op string) (string, string, bool) {
	return system{f.sys}.upgradeExisting(context.Background(), f.name, f.member(op))
}

func (f *fakeNode) observe() ExistingObserved {
	return system{f.sys}.observeExisting(context.Background(), f.role, f.name)
}

const op1, op2 = "op-aaaaaaaaaaaaaaaaaaaaaaaa", "op-bbbbbbbbbbbbbbbbbbbbbbbb"

func TestObserveAnInstallScriptServer(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	o := f.observe()
	if o.Binary.Version != oldVer || o.Binary.SHA256 != sumOf(binaryOf(oldVer)) || o.Unit.Name != "k3s" || o.Unit.Mode != "server" ||
		o.Unit.Origin != originInstall || o.Unit.Server != join || !o.Config.Exists || !o.Config.ClusterInit || !o.Running || o.Stale ||
		len(o.Nodes) != 2 || !o.Nodes[0].Ready || o.Etcd == nil || !o.Etcd.Healthy(3) || o.Record != nil || o.Error != "" {
		t.Errorf("%+v", o)
	}
	if raw := string(encodeExisting(o)); strings.Contains(raw, secret) || strings.Contains(raw, "do-not-leak") {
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
	if o.Unit.Name != "k3s" || o.Unit.Mode != "agent" || o.Unit.Server != join || o.Etcd != nil || len(o.Nodes) != 1 || o.Nodes[0].Name != "k3s-4" {
		t.Errorf("%+v", o)
	}
	if !slices.ContainsFunc(f.commands, func(c string) bool { return strings.Contains(c, "get node k3s-4") }) {
		t.Errorf("an agent reads its own node only: %v", f.commands)
	}
}

func TestParseUnitAndConfig(t *testing.T) {
	if u := ParseUnit("[Service]\nExecStart=/usr/local/bin/k3s server --cluster-init --server=https://192.0.2.10:6443/\n"); u.Mode != "server" || !u.ClusterInit || u.Server != "https://192.0.2.10:6443/" || u.Origin != originOther {
		t.Errorf("%+v", u)
	}
	if u := ParseUnit("[Service]\nExecStart=/usr/local/bin/k3s agent -s ${K3S_URL}\n"); u.Mode != "agent" || u.Server != "" {
		t.Errorf("a variable is not a join URL: %+v", u)
	}
	if c := ParseConfig("server: \"https://k3s.example.internal:6443\" # vip\ncluster-init: false\n  server: https://nested.example:1\n"); c.Server != join || c.ClusterInit {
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
	for _, want := range []string{"etcd snapshot mamela-pre-upgrade-v1-34-2-k3s1 taken first", "Ready at " + newVer, "3 of 3"} {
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
			SHA256: sumOf(binaryOf(newVer)), Replaces: sumOf(binaryOf(oldVer))}, Node: f.name, Role: f.role, Unit: "k3s", Members: 3,
			Operation: op1, Attempt: 1, Deadline: deadline.Unix()})
	}
	// Stopped after the binary was replaced, before the restart, and the deadline passed: rolled back.
	f := newFakeNode(t, "k3s-2", "server")
	f.write(previousBinary, binaryOf(oldVer), 0o755)
	f.write(k3sBinary, binaryOf(newVer), 0o755)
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
