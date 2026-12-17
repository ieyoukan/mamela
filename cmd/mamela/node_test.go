package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/cp"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/site"
	"github.com/ieyoukan/mamela/internal/store"
)

func TestSSHDispatch(t *testing.T) {
	e := site.Executor{Host: "web.example.invalid", User: "admin", IdentityFile: "/keys/id", KnownHostsFile: "/keys/hosts"}
	cmd := sshOnce(context.Background(), e, []byte("opaque-ticket"))
	in, _ := io.ReadAll(cmd.Stdin)
	args := strings.Join(cmd.Args, " ")
	if !strings.HasSuffix(args, "-- web.example.invalid /usr/local/bin/mamela node once") || strings.Contains(args, "ticket") || string(in) != "opaque-ticket" || !strings.Contains(args, "StrictHostKeyChecking=yes") || !strings.Contains(args, "IdentityAgent=none") {
		t.Fatal(args)
	}
	for _, raw := range []string{`{"command":"echo"}`, `{"node":"a","node":"b"}`, "{} {}", strings.Repeat(" ", 65536) + "{}"} {
		if readNodeInput(strings.NewReader(raw), &noderev.Dispatch{}) == nil {
			t.Fatal("accepted unexpected dispatch input")
		}
	}
}

// Only a signed observation of an empty revision, over loopback mTLS.
// Neither a daemon nor an SSH server runs during the test.
func TestOnDemandEnrollmentAndObservation(t *testing.T) {
	ctx := context.Background()
	f := newCPFixture(t)
	withRevision(t, f, "worker", 7090)
	st, err := store.Open(ctx, f.db, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pki, err := cp.LoadPKI(f.dir, []string{"127.0.0.1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	server := cp.Server{Store: st, PKI: pki, Now: time.Now}
	srv := httptest.NewUnstartedServer(server.Handler())
	srv.TLS = server.TLSConfig()
	srv.StartTLS()
	defer srv.Close()
	siteText := strings.NewReplacer("https://10.0.0.45:8443", srv.URL, "0.0.0.0:0", "127.0.0.1:8443", `mamelet_binary = ".mamela/bin/mamelet-linux-amd64"`, "").Replace(string(mustRead(t, f.site)))
	siteText += "\n[[executor]]\nnode=\"worker\"\nkind=\"local\"\n"
	if err := os.WriteFile(f.site, []byte(siteText), 0600); err != nil {
		t.Fatal(err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "one-time")
	if code, _, stderr := runCLI(f.args("controlplane", "enroll", "--node", "worker", "--vmid", "7090", "--hostname", host, "--out", out)...); code != 0 {
		t.Fatal(stderr)
	}
	var e enrollment
	if err := readNodeInput(bytes.NewReader(mustRead(t, out)), &e); err != nil {
		t.Fatal(err)
	}
	if !e.Config.OnDemand || e.Config.Server != srv.URL || e.Config.StateDir != onceState || e.Token == "" {
		t.Fatal("bad on-demand enrollment")
	}
	cfg := filepath.Join(dir, "node.json")
	state := filepath.Join(dir, "state")
	e.Config.StateDir = state
	raw, _ := json.Marshal(e)
	if err := enrollNodeAt(ctx, bytes.NewReader(raw), cfg, state); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(mustRead(t, cfg), []byte(e.Token)) {
		t.Fatal("saved one-time secret")
	}
	if err := enrollNodeAt(ctx, bytes.NewReader(raw), cfg, state); err == nil {
		t.Fatal("overwrote existing enrollment")
	}
	a, ok, err := st.Agent(ctx, "worker")
	if err != nil || !ok {
		t.Fatal("missing agent", err)
	}
	d := noderev.Dispatch{Node: "worker", VMID: 7090, Serial: 1, Registration: a.CertSerial}
	if err := runOnceAt(ctx, d, cfg, state); err != nil {
		t.Fatal(err)
	}
	r, ok, err := st.CurrentNodeReport(ctx, d.Node)
	if err != nil || !ok || r.Report.Serial != 1 || !strings.HasSuffix(r.Report.Version, onceVersion) {
		t.Fatal("no authenticated observation", err)
	}
	d.Registration = "other"
	if err := runOnceAt(ctx, d, cfg, state); err == nil {
		t.Fatal("used wrong registration")
	}
}

func TestRenderedControlPlaneRetainsOperatorRoutes(t *testing.T) {
	f := newCPFixture(t)
	original := string(mustRead(t, f.site)) + `
[[executor]]
kind = "local"
node = "web-local"

[[executor]]
kind = "ssh"
node = "web-remote"
host = "worker.example.invalid"
user = "mamela"
identity_file = "/etc/mamela/secrets/worker"
known_hosts_file = "/etc/mamela/known_hosts"
`
	if err := os.WriteFile(f.site, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	tools := toolchainDir(t)
	args := []string{"controlplane", "render", "--site", f.site, "--toolchain", tools, "../../examples/controlplane"}
	code, out, stderr := runCLI(args...)
	if code != 0 {
		t.Fatal(stderr)
	}
	if string(mustRead(t, f.site)) != original {
		t.Fatal("render modified the site")
	}
	proposal := filepath.Join(t.TempDir(), "proposed.toml")
	if err := os.WriteFile(proposal, []byte(out), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := site.Load(proposal)
	if err != nil || s.ControlPlane.Host != "controller" || s.ControlPlane.StateDir != f.dir || len(s.Executors) != 2 {
		t.Fatalf("invalid proposal: %v", err)
	}
	code, out, stderr = runCLI("caps", "--json", "--site", proposal, "--toolchain", tools, "../../examples/portable")
	if code != 0 {
		t.Fatal(stderr)
	}
	var trace struct {
		Resources []struct {
			Node     string `json:"node"`
			Executor string `json:"executor"`
		} `json:"resources"`
	}
	if err := json.Unmarshal([]byte(out), &trace); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, r := range trace.Resources {
		if r.Executor == "provider" {
			continue
		}
		if r.Node == "" || s.Route(r.Node).Kind != r.Executor {
			t.Fatal(r)
		}
		count++
	}
	if count != 4 {
		t.Fatalf("expected four OS resources, got %d", count)
	}
	if err := os.WriteFile(f.site, []byte(strings.Replace(original, `host = ""`, `host = "protected"`, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCLI(args...); code == 0 || !strings.Contains(stderr, "MAM-SITE-0310") {
		t.Fatalf("replaced protected host: %d %s", code, stderr)
	}
}
