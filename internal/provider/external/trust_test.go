package external

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// trustTree writes a declaration whose Pome depends on a provider Pome (in the cache, from
// Pome.lock), a recipe Pome (likewise) and a role Pome (a [replace] directory). The provider's and
// the role's sources take a root capability; the recipe's only mention one in a comment.
func trustTree(t *testing.T) (decl, cache string) {
	t.Helper()
	root := t.TempDir()
	decl, cache = filepath.Join(root, "decl"), filepath.Join(root, "cache")
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(decl, "Pome.toml"), `[pome]
name = "example.invalid/decl"
version = "0.1.0"

[dependencies]
"example.invalid/prov" = "v1.0.0"
"example.invalid/recipes" = "v0.1.0"
"example.invalid/role" = "v0.1.0"

[replace]
"example.invalid/role" = { path = "../role" }
`)
	write(filepath.Join(decl, "Pome.lock"), `version = 1

[[pome]]
path = "example.invalid/prov"
version = "v1.0.0"
hash = "h1:prov"

[[pome]]
path = "example.invalid/recipes"
version = "v0.1.0"
hash = "h1:recipes"
`)
	write(filepath.Join(cache, "example.invalid", "prov@v1.0.0", "src", "lib.emel"),
		"pub fn site[A](providers: use Mamela.AnyProvider, body: fn() -> A) -> A {\n  body()\n}\n")
	write(filepath.Join(cache, "example.invalid", "recipes@v0.1.0", "src", "lib.emel"),
		"## Takes no root: main keeps Mamela.AnyNode.\npub fn web(m: use Mamela.Packages) {\n  m.package(\"nginx\") # not Mamela.AnyProvider\n}\n")
	write(filepath.Join(root, "role", "src", "lib.emel"),
		"import Mamela.{AnyNode}\npub fn machine(nodes: use AnyNode) {}\n")
	return decl, cache
}

func TestDependenciesAndRoots(t *testing.T) {
	decl, cache := trustTree(t)
	deps, err := Dependencies(decl, cache)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Dependency{}
	for _, d := range deps {
		got[d.Source] = d
	}
	if d := got["example.invalid/prov"]; d.Hash != "h1:prov" || d.Replaced() {
		t.Errorf("prov: %+v", d)
	}
	if d := got["example.invalid/role"]; !d.Replaced() || d.Hash != "" {
		t.Errorf("role: %+v", d)
	}
	for src, want := range map[string]bool{"example.invalid/prov": true, "example.invalid/recipes": false, "example.invalid/role": true} {
		root, err := TakesRoot(got[src].Dir)
		if err != nil || root != want {
			t.Errorf("%s takes a root: %v, %v; want %v", src, root, err, want)
		}
	}
}

func TestCheckTrust(t *testing.T) {
	decl, cache := trustTree(t)
	deps, err := Dependencies(decl, cache)
	if err != nil {
		t.Fatal(err)
	}

	// Nothing trusted, not strict: the two Pomes that take a root are warned about; the recipes
	// Pome, which only names one in comments, is not.
	ws, err := Config{}.CheckTrust(deps)
	if err != nil || len(ws) != 2 || !strings.Contains(strings.Join(ws, "\n"), "MAM-PRV-0014: example.invalid/prov@v1.0.0 takes a root capability") ||
		!strings.Contains(strings.Join(ws, "\n"), "it is a [replace] directory") || strings.Contains(strings.Join(ws, "\n"), "recipes") {
		t.Fatalf("not strict: %v, %v", ws, err)
	}

	// Strict: refused, saying how to trust them.
	if _, err := (Config{StrictPins: true}).CheckTrust(deps); err == nil || !strings.Contains(err.Error(), "MAM-PRV-0014") || !strings.Contains(err.Error(), "mamela provider pin") {
		t.Fatalf("strict: %v", err)
	}

	// The provider trusted by its hash; the role, replaced by a directory, cannot be trusted.
	c := Config{StrictPins: true, TrustedPomes: map[string]string{"example.invalid/prov": "h1:prov", "example.invalid/role": "h1:role"}}
	if _, err := c.CheckTrust(deps); err == nil || !strings.Contains(err.Error(), "MAM-PRV-0013: example.invalid/role is trusted as h1:role, but the declaration replaces it") ||
		strings.Contains(err.Error(), "example.invalid/prov") {
		t.Fatalf("a trusted Pome replaced: %v", err)
	}

	// Another version (hash) of a trusted Pome is refused, strict or not.
	c = Config{TrustedPomes: map[string]string{"example.invalid/prov": "h1:other"}}
	if _, err := c.CheckTrust(deps); err == nil || !strings.Contains(err.Error(), "MAM-PRV-0013: example.invalid/prov@v1.0.0 is h1:prov in Pome.lock, but the operator trusts h1:other") {
		t.Fatalf("another hash: %v", err)
	}

	// Only what is trusted, as pinned, passes strict.
	deps = deps[:0:0]
	all, _ := Dependencies(decl, cache)
	for _, d := range all {
		if d.Source != "example.invalid/role" {
			deps = append(deps, d)
		}
	}
	c = Config{StrictPins: true, TrustedPomes: map[string]string{"example.invalid/prov": "h1:prov"}}
	if ws, err := c.CheckTrust(deps); err != nil || len(ws) != 0 {
		t.Fatalf("trusted as pinned: %v, %v", ws, err)
	}
}

func TestTrustLines(t *testing.T) {
	decl, cache := trustTree(t)
	deps, _ := Dependencies(decl, cache)
	c := Config{TrustedPomes: map[string]string{"example.invalid/prov": "h1:prov"}}
	lines, err := c.TrustLines(deps)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0].Key != `"example.invalid/role"` || lines[0].Want != "" ||
		lines[1].Key != `"example.invalid/prov"` || lines[1].State() != "pinned" {
		t.Fatalf("lines: %+v", lines)
	}
}

func TestTrustedPomesAreHashes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mamela.providers.toml")
	os.WriteFile(p, []byte("[trusted_pomes]\n\"example.invalid/prov\" = \"sha256:00\"\n"), 0o600)
	if _, err := LoadConfig(p); err == nil || !strings.Contains(err.Error(), "is not a content hash of Pome.lock") {
		t.Fatalf("a sha256 for a Pome: %v", err)
	}
	os.WriteFile(p, []byte("strict_pins = true\n[trusted_pomes]\n\"example.invalid/prov\" = \"h1:abc=\"\n"), 0o600)
	c, err := LoadConfig(p)
	if err != nil || c.TrustedPomes["example.invalid/prov"] != "h1:abc=" {
		t.Fatalf("a hash: %+v, %v", c, err)
	}
}
