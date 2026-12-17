package main

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/caps"
	sitedef "github.com/ieyoukan/mamela/internal/site"
)

func TestBoundaryExportRoundTrip(t *testing.T) {
	s := caps.SetOfLines([]string{"resource Guest web (provider)", "permission Guest web: write: provider \"quoted\" on /path\\x"})
	var buf bytes.Buffer
	buf.Write(mustRead(t, "../../mamela.site.example.toml"))
	buf.WriteString("\n")
	if err := printBoundary(&buf, "example/app", s); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "site.toml")
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	site, err := sitedef.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := site.CheckBoundary("example/app", s); err != nil || b == nil || b.AllowDelete {
		t.Fatalf("round trip: %+v %v", b, err)
	}
}

func TestCapsTraceAndHostBoundary(t *testing.T) {
	tools := toolchainDir(t)
	work := t.TempDir()
	dir := filepath.Join(work, "decl")
	kvDeclaration(t, dir, "web=v1")
	run := func(flags ...string) (int, string, string) {
		return runCLI(append(append([]string{"caps", "--toolchain", tools}, flags...), dir)...)
	}
	code, out, diag := run("--json")
	var trace caps.Trace
	if err := json.Unmarshal([]byte(out), &trace); err != nil || code != 0 || len(trace.Resources) != 1 || trace.Resources[0].ID != "KVItem web" || trace.Resources[0].Executor != "provider" || !strings.Contains(out, "kv:Write") {
		t.Fatalf("trace: %d %v %s %s", code, err, out, diag)
	}
	if !strings.Contains(out, `"effect":"unclassified"`) {
		t.Fatal("missing classification status")
	}
	code, out, diag = run("--json", "--catalog", "../../examples/kv-demo/kv-catalog.json")
	if code != 0 || !strings.Contains(out, `"effect":"lose-data"`) || !strings.Contains(out, `"effect":"read"`) || strings.Contains(out, `"effect":"unclassified"`) {
		t.Fatalf("catalog preview: %d %s %s", code, diag, out)
	}
	code, out, diag = run("--boundary")
	if code != 0 {
		t.Fatal(diag)
	}
	host := filepath.Join(work, "site.toml")
	if err := os.WriteFile(host, append(mustRead(t, "../../mamela.site.example.toml"), []byte("\n"+out)...), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, diag = run("--site", host); code != 0 {
		t.Fatal(diag)
	}
	kvDeclaration(t, dir, "web=v1", "db=v1")
	if code, _, diag = run("--write"); code != 0 {
		t.Fatal(diag)
	}
	if code, _, diag = run("--site", host); code == 0 || !strings.Contains(diag, "MAM-SITE-0308") || !strings.Contains(diag, "+ resource KVItem db") {
		t.Fatalf("lock rewrite bypassed site: %d %s", code, diag)
	}
	if code, _, _ = run("--write", "--site", host); code != 2 {
		t.Fatal("wrote a host-resolved lock")
	}
}

func TestBoundaryAtPlanAndApply(t *testing.T) {
	lab := newKVLab(t)
	dir := lab.declaration("example.invalid/app", "web")
	code, rendered := lab.mamela("caps", "--toolchain", lab.tools, "--boundary", dir)
	if code != 0 {
		t.Fatal(rendered)
	}
	base, _, _ := strings.Cut(string(mustRead(t, filepath.Join(lab.repo, "mamela.site.example.toml"))), "\n[controlplane]")
	config := filepath.Join(lab.dir, "site.toml")
	write := func(b string) {
		t.Helper()
		text := strings.ReplaceAll(base, `"~/.ssh/id_ed25519.pub"`, `""`) + "\n" + b
		if err := os.WriteFile(config, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(strings.Replace(rendered, "allow_create = true", "allow_create = false", 1))
	if code, out := lab.mamela("plan", "--db", lab.db, "--providers", lab.providers, "--toolchain", lab.tools, "--site", config, dir); code == 0 || !strings.Contains(out, "MAM-SITE-0309") {
		t.Fatalf("creation not blocked: %d %s", code, out)
	}
	write(rendered)
	digest, out := lab.plan(dir, "--site", config)
	if digest == "" {
		t.Fatal(out)
	}
	if code, out := lab.approve(digest); code != 0 {
		t.Fatal(out)
	}
	write(strings.Replace(rendered, "allow_delete = false", "allow_delete = true", 1))
	for _, path := range []string{config, ""} {
		if code, out := lab.apply(digest, "--site", path); code == 0 || !strings.Contains(out, "MAM-SITE-0307") {
			t.Fatalf("boundary change ignored: %d %s", code, out)
		}
	}
	write(rendered)
	if code, out := lab.apply(digest, "--site", config); code != 0 {
		t.Fatal(out)
	}
	if _, out := lab.plan(dir, "--site", config); !strings.Contains(out, "1 in sync") {
		t.Fatal(out)
	}
	// The same ceiling applies to an explicit request and an ADR 0013
	// removal, even though the latter is missing from the new graph.
	rejected := func(args ...string) {
		t.Helper()
		flags := []string{args[0], "--db", lab.db, "--providers", lab.providers, "--toolchain", lab.tools, "--site", config}
		code, out := lab.mamela(append(flags, args[1:]...)...)
		if code == 0 || !strings.Contains(out, "MAM-SITE-0309") || lab.kv.Items()["web"].Value != "v1" {
			t.Fatalf("boundary failed to protect web: %d %s", code, out)
		}
	}
	rejected("act", "--confirm", "web", "delete-item", "web", dir)
	write(strings.Replace(rendered, "allow_update = true", "allow_update = false", 1))
	rejected("claim", "--confirm", dir)
	write(rendered)
	empty := lab.declaration("example.invalid/app")
	rejected("plan", empty)
	expanded := lab.declaration("example.invalid/app", "web", "new")
	if code, out := lab.mamela("health", "--db", lab.db, "--providers", lab.providers, "--toolchain", lab.tools, "--site", config, expanded); code == 0 || !strings.Contains(out, "MAM-SITE-0308") {
		t.Fatalf("health observed outside its boundary: %d %s", code, out)
	}
}

func TestPortableCapabilityTrace(t *testing.T) {
	args := []string{"caps", "--toolchain", toolchainDir(t), "--json", "../../examples/portable"}
	code, out, diag := runCLI(args...)
	var trace caps.Trace
	if err := json.Unmarshal([]byte(out), &trace); err != nil || code != 0 || len(trace.Resources) != 7 || trace.Schema != "mamela-capabilities/v1" {
		t.Fatalf("portable: %v %s", err, diag)
	}
	machines := map[string]string{"web-local": "ProxmoxVM web-local", "web-remote": "Ec2Instance web-remote"}
	nodeItems := 0
	seen := map[string]bool{}
	for _, r := range trace.Resources {
		if r.Executor == "mamelet" {
			nodeItems++
			if r.Machine == "" || r.Machine != machines[r.Node] {
				t.Fatalf("host missing: %+v", r)
			}
		}
		if r.ID == "ProxmoxVM web-local" && strings.Join(r.After, ",") != "ProxmoxTemplate ubuntu-24.04-example-node" {
			t.Fatal(r.After)
		}
		for _, op := range r.Operations {
			for _, q := range op.Needs {
				if op.Op == "create-vm" && len(op.Calls) > 0 && q.Resolved {
					seen[r.ID+" "+q.Capability+" "+q.Target] = true
				}
			}
		}
	}
	if nodeItems != 4 || !seen["ProxmoxVM web-local VM.Allocate /pool/example-pool"] || !seen["Ec2Instance web-remote ec2:RunInstances subnet-0123456789abcdef0"] {
		t.Fatalf("missing execution edges: %v", seen)
	}
	if code, again, diag := runCLI(args...); code != 0 || out != again {
		t.Fatalf("unstable trace: %d %s", code, diag)
	}
}
