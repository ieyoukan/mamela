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
	dir := lab.declaration("example.invalid/app", "web", "db")
	source := filepath.Join(dir, "src/main.emel")
	text := string(mustRead(t, source))
	for _, name := range []string{"web", "db"} {
		text = strings.Replace(text, `value: "v1"`, `value: "site:`+name+`.value"`, 1)
	}
	if err := os.WriteFile(source, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(lab.dir, "site.toml")
	base, _, _ := strings.Cut(string(mustRead(t, filepath.Join(lab.repo, "mamela.site.example.toml"))), "\n[controlplane]")
	required := strings.ReplaceAll(base, `"~/.ssh/id_ed25519.pub"`, `""`) + `
[[declaration]]
stack = "example.invalid/app"
[[declaration.require]]
provider = "kv-example"
kind = "KVItem"
names = ["web", "db"]
fields = ["value"]
`
	const web = `[[declaration.bind]]
kind = "KVItem"
name = "web"
field = "value"
value = "west"
`
	const db = `[[declaration.bind]]
kind = "KVItem"
name = "db"
field = "value"
value = "zone1"
`
	site := required + web + db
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
	backend := testBackend(t, lab.db, lab.providers)
	backend.sitePath = config
	plan, _, err := backend.st.LoadPlan(t.Context(), digest)
	if err != nil {
		t.Fatal(err)
	}
	rev, err := backend.Revision(t.Context(), dir)
	if err != nil || rev != plan.Inputs.RevisionDigest {
		t.Fatalf("API revision %q, planned %q: %v", rev, plan.Inputs.RevisionDigest, err)
	}
	write(strings.ReplaceAll(site, `"west"`, `"east"`))
	if changed, err := backend.Revision(t.Context(), dir); err != nil || changed == rev {
		t.Fatalf("revision missed changed binding: %q %v", changed, err)
	}
	checkRefusal := func(code int, output string) {
		t.Helper()
		if code == 0 || !strings.Contains(output, "MAM-SITE-0307") {
			t.Fatalf("expected binding refusal: %d %s", code, output)
		}
	}
	checkRefusal(lab.apply(digest, "--site", config))
	checkRefusal(lab.apply(digest, "--site", ""))
	for _, missing := range []string{required + web, required} {
		write(missing)
		checkRefusal(lab.apply(digest, "--site", config))
		if _, err := backend.Revision(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "MAM-SITE-0307") {
			t.Fatalf("API revision accepted an unbound reference: %v", err)
		}
	}
	for _, cmd := range []string{"plan", "claim"} {
		checkRefusal(lab.mamela(cmd, "--db", lab.db, "--providers", lab.providers, "--toolchain", lab.tools, "--site", config, dir))
	}
	if code, output := lab.mamela("plan", "--db", lab.db, "--replay", digest); code != 0 || !strings.Contains(output, "recomputes to the same digest") {
		t.Fatalf("replay should use only the saved inputs: %d %s", code, output)
	}
	write(required + db + web)
	if code, output := lab.apply(digest, "--site", config); code != 0 {
		t.Fatal(output)
	}
	if _, output := lab.plan(dir, "--site", config); !strings.Contains(output, "in sync") {
		t.Fatal(output)
	}
}
