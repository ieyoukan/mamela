package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Tightening a site's rules must also stop an already approved plan.
// Neither changing the stack nor omitting its optional local file bypasses them.
func TestSiteRechecksApprovedDeclaration(t *testing.T) {
	lab := newKVLab(t)
	dir := lab.declaration("example.invalid/app", "web")
	digest, out := lab.plan(dir)
	if digest == "" {
		t.Fatal(out)
	}
	if code, out := lab.approve(digest); code != 0 {
		t.Fatal(out)
	}
	config := filepath.Join(lab.dir, "site.toml")
	site := mustRead(t, filepath.Join(lab.repo, "mamela.site.example.toml"))
	if err := os.WriteFile(config, append(site, `
[[declaration]]
stack = "example.invalid/app"
[[declaration.require]]
provider = "kv-example"
kind = "KVItem"
names = ["web", "db"]
fields = ["value"]
`...), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(code int, out string) {
		t.Helper()
		if code == 0 || !strings.Contains(out, "MAM-SITE-0306") || !strings.Contains(out, "KVItem db") {
			t.Fatalf("site did not stop the incomplete declaration: %d %s", code, out)
		}
	}
	check(lab.apply(digest, "--site", config))
	check(lab.mamela("plan", "--db", lab.db, "--providers", lab.providers, "--toolchain", lab.tools, "--site", config, dir))
	if _, out := lab.plan(lab.declaration("example.invalid/app", "web", "db"), "--site", config); !strings.Contains(out, "create-item") {
		t.Fatal(out)
	}
}

func TestApprovedSiteBinding(t *testing.T) {
	lab := newKVLab(t)
	dir := lab.declaration("example.invalid/app", "web")
	source := filepath.Join(dir, "src/main.emel")
	if err := os.WriteFile(source, []byte(strings.ReplaceAll(string(mustRead(t, source)), `value: "v1"`, `value: "site:web.value"`)), 0644); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(lab.dir, "site.toml")
	base, _, _ := strings.Cut(string(mustRead(t, filepath.Join(lab.repo, "mamela.site.example.toml"))), "\n[controlplane]")
	site := strings.ReplaceAll(base, `"~/.ssh/id_ed25519.pub"`, `""`) + `
[[declaration]]
stack = "example.invalid/app"
[[declaration.require]]
provider = "kv-example"
kind = "KVItem"
names = ["web"]
fields = ["value"]
[[declaration.bind]]
kind = "KVItem"
name = "web"
field = "value"
value = "west"
`
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(config, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(site)
	digest, out := lab.plan(dir, "--site", config)
	if digest == "" {
		t.Fatal(out)
	}
	if code, output := lab.approve(digest); code != 0 {
		t.Fatal(output)
	}
	write(strings.ReplaceAll(site, `"west"`, `"east"`))
	if code, output := lab.apply(digest, "--site", config); code == 0 || !strings.Contains(output, "MAM-SITE-0307") {
		t.Fatalf("saved plan used stale value: %d %s", code, output)
	}
	write(site)
	if code, output := lab.apply(digest, "--site", config); code != 0 {
		t.Fatal(output)
	}
	if _, output := lab.plan(dir, "--site", config); !strings.Contains(output, "in sync") {
		t.Fatal(output)
	}
}
