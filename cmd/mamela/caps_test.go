package main

import (
	"bytes"
	"encoding/json/v2"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/examples/kv/kvapi"
	"github.com/ieyoukan/mamela/internal/caps"
)

// kvDeclaration writes the kv demo into dir, declaring the items given (name=value), with its
// [replace] paths pointing at this repository.
func kvDeclaration(t *testing.T, dir string, items ...string) {
	t.Helper()
	repo, _ := filepath.Abs("../..")
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Pome.toml", "Pome.lock"} {
		b := mustRead(t, filepath.Join(repo, "examples/kv-demo", f))
		b = bytes.ReplaceAll(b, []byte(`"../../pome/mamela"`), []byte(`"`+filepath.Join(repo, "pome/mamela")+`"`))
		b = bytes.ReplaceAll(b, []byte(`"../kv/pome"`), []byte(`"`+filepath.Join(repo, "examples/kv/pome")+`"`))
		os.WriteFile(filepath.Join(dir, f), b, 0o644)
	}
	var decl []string
	for _, it := range items {
		name, value, _ := strings.Cut(it, "=")
		decl = append(decl, `kv.kv_item(KvItem(name: "`+name+`", value: "`+value+`", labels: []))`)
	}
	os.WriteFile(filepath.Join(dir, "src/main.emel"), []byte(`import Mamela
import Kv.{KvItem}

fn main() {
  Mamela.run(|_nodes, providers| {
    Kv.provider(providers, |kv| {
      `+strings.Join(decl, "\n      ")+`
      ()
    })
  })
}
`), 0o644)
}

// The lock: `mamela caps` prints it, --write writes it, --check compares; a plan refuses a
// declaration that can do more than it lists (MAM-CAPS-0101), and one it cannot read (0103), warns
// of one that lists more (0102) and of none (0104).
func TestCapabilityLock(t *testing.T) {
	tools := toolchainDir(t)
	api := kvapi.New()
	srv := httptest.NewServer(kvapi.RequireToken("s3cret", api))
	defer srv.Close()
	work := t.TempDir()
	os.WriteFile(filepath.Join(work, "token"), []byte("s3cret\n"), 0o600)
	catalog, _ := filepath.Abs("../../examples/kv-demo/kv-catalog.json")
	config := filepath.Join(work, "mamela.providers.toml")
	os.WriteFile(config, []byte(`[provider.kv-example]
api_url = "`+srv.URL+`"
token_file = "token"
catalog = "`+catalog+`"
`), 0o600)
	db := filepath.Join(work, "state.db")
	decl := filepath.Join(work, "decl")
	kvDeclaration(t, decl, "web=v1", "db=v1")
	plan := func() (int, string, string) {
		t.Helper()
		return runCLI("plan", "--db", db, "--providers", config, "--toolchain", tools, decl)
	}

	code, out, stderr := runCLI("caps", "--toolchain", tools, decl)
	if code != 0 || !strings.HasPrefix(out, caps.Header[0]) || !strings.Contains(out, "\nresource KVItem web (kv-example)\n") ||
		!strings.Contains(out, "\npermission KVItem web: update-item: kv-example kv:Write web on kv-namespace <items>\n") {
		t.Fatalf("caps: %d\n%s%s", code, out, stderr)
	}
	if _, err := os.Stat(filepath.Join(decl, caps.Name)); err == nil {
		t.Fatal("mamela caps without --write wrote the lock")
	}
	if code, out, _ := runCLI("check", "--toolchain", tools, decl); code != 0 || !strings.Contains(out, "mamela.caps: none") {
		t.Errorf("check without a lock: %d\n%s", code, out)
	}
	if code, _, stderr := runCLI("caps", "--check", "--toolchain", tools, decl); code != 1 || !strings.Contains(stderr, "MAM-CAPS-0104") {
		t.Errorf("caps --check without a lock: %d %s", code, stderr)
	}
	if code, _, stderr := plan(); code != 0 || !strings.Contains(stderr, "MAM-CAPS-0104") {
		t.Fatalf("plan without a lock: %d\n%s", code, stderr)
	}

	if code, out, stderr := runCLI("caps", "--write", "--toolchain", tools, decl); code != 0 || !strings.Contains(out, "added, 0 removed") {
		t.Fatalf("caps --write: %d %s%s", code, out, stderr)
	}
	written := mustRead(t, filepath.Join(decl, caps.Name))
	if string(written) != out[strings.Index(out, "\n")+1:] && !bytes.Contains(written, []byte("resource KVItem db (kv-example)\n")) {
		t.Errorf("the lock:\n%s", written)
	}
	if code, out, _ := runCLI("caps", "--check", "--toolchain", tools, decl); code != 0 || !strings.Contains(out, "exactly") {
		t.Errorf("caps --check of the lock just written: %d %s", code, out)
	}
	if code, _, stderr := plan(); code != 0 || strings.Contains(stderr, "MAM-CAPS") {
		t.Fatalf("plan within the lock: %d\n%s", code, stderr)
	}
	before := filepath.Join(work, "before")
	if err := os.CopyFS(before, os.DirFS(decl)); err != nil {
		t.Fatal(err)
	}

	// Exceeded: one more item. Nothing is planned; the message says what, and how to resolve it.
	kvDeclaration(t, decl, "web=v1", "db=v1", "cache=v1")
	code, _, stderr = plan()
	if code == 0 || !strings.Contains(stderr, "MAM-CAPS-0101") || !strings.Contains(stderr, "+ resource KVItem cache (kv-example)") ||
		!strings.Contains(stderr, "+ operation KVItem cache: create-item") || !strings.Contains(stderr, "git diff mamela.caps") || !strings.Contains(stderr, "nothing was planned") {
		t.Fatalf("plan beyond the lock: %d\n%s", code, stderr)
	}
	if code, out, _ := runCLI("check", "--toolchain", tools, decl); code != 0 || !strings.Contains(out, "does not list 9 things the declaration can do") {
		t.Errorf("check beyond the lock: %d\n%s", code, out)
	}
	if code, _, stderr := runCLI("caps", "--check", "--toolchain", tools, decl); code != 1 || !strings.Contains(stderr, "MAM-CAPS-0101") {
		t.Errorf("caps --check beyond the lock: %d %s", code, stderr)
	}

	// --diff against the declaration as it was (a directory), as text and as JSON.
	code, out, stderr = runCLI("check", "--diff", before, "--toolchain", tools, decl)
	if code != 1 || !strings.Contains(out, "9 capabilities added, 0 removed") || !strings.Contains(out, "\n+ resource KVItem cache (kv-example)\n") ||
		!strings.Contains(out, "\n+ permission KVItem cache: create-item: kv-example kv:Write cache on kv-namespace <items>\n") {
		t.Errorf("check --diff: %d\n%s%s", code, out, stderr)
	}
	code, out, _ = runCLI("check", "--diff", before, "--json", "--toolchain", tools, decl)
	var d CapsDiff
	if err := json.Unmarshal([]byte(out), &d, json.RejectUnknownMembers(true)); code != 1 || err != nil || d.Schema != CapsDiffSchema ||
		len(d.Added) != 9 || len(d.Removed) != 0 || d.Added[0].Line != "resource KVItem cache (kv-example)" || d.Added[0].Section != caps.Resource {
		t.Errorf("check --diff --json: %d %v %+v", code, err, d)
	}
	if code, out, _ := runCLI("check", "--diff", before, "--toolchain", tools, before); code != 0 || !strings.Contains(out, "the same capabilities") {
		t.Errorf("check --diff of the same: %d %s", code, out)
	}

	// Stale: the lock lists an item no longer declared. Planned, with a warning.
	kvDeclaration(t, decl, "web=v1")
	if code, _, stderr := plan(); code != 0 || !strings.Contains(stderr, "MAM-CAPS-0102") || strings.Contains(stderr, "MAM-CAPS-0101") {
		t.Errorf("plan with a stale lock: %d\n%s", code, stderr)
	}

	// Malformed: edited by hand. Nothing is planned.
	os.WriteFile(filepath.Join(decl, caps.Name), append(bytes.Clone(written), "operation KVItem web: delete-everything\n"...), 0o644)
	if code, _, stderr := plan(); code == 0 || !strings.Contains(stderr, "MAM-CAPS-0103") || !strings.Contains(stderr, "nothing was planned") {
		t.Errorf("plan with a malformed lock: %d\n%s", code, stderr)
	}
}

// --diff takes a git revision of the repository the declaration is in: the tree at that revision
// is compared, whatever the working tree has.
func TestCheckDiffAgainstARevision(t *testing.T) {
	tools := toolchainDir(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	decl := filepath.Join(repo, "infra", "kv")
	kvDeclaration(t, decl, "web=v1")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=Example", "-c", "user.email=example@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "one item")
	if code, _, stderr := runCLI("check", "--same-as", "HEAD", "--toolchain", tools, decl); code != 0 {
		t.Fatalf("unchanged stack: %s", stderr)
	}
	kvDeclaration(t, decl, "web=v2")
	if code, _, stderr := runCLI("check", "--diff", "HEAD", "--toolchain", tools, decl); code != 0 {
		t.Fatalf("only the value changed: %s", stderr)
	}
	if code, _, stderr := runCLI("check", "--same-as", "HEAD", "--toolchain", tools, decl); code != 1 || !strings.Contains(stderr, "MAM-CAPS-0202") {
		t.Fatalf("missed graph-only change: %d %s", code, stderr)
	}
	kvDeclaration(t, decl, "web=v1")
	path := filepath.Join(decl, "Pome.toml")
	renamed := bytes.Replace(mustRead(t, path), []byte("/kv-demo"), []byte("/renamed"), 1)
	if err := os.WriteFile(path, renamed, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCLI("check", "--same-as", "HEAD", "--toolchain", tools, decl); code != 1 || !strings.Contains(stderr, "stack identity") {
		t.Fatalf("missed renamed stack: %d %s", code, stderr)
	}
	kvDeclaration(t, decl, "web=v1", "db=v1")
	code, out, stderr := runCLI("check", "--diff", "HEAD", "--toolchain", tools, decl)
	if code != 1 || !strings.Contains(out, "since HEAD") || !strings.Contains(out, "\n+ resource KVItem db (kv-example)\n") || strings.Contains(out, "\n- ") {
		t.Errorf("check --diff HEAD: %d\n%s%s", code, out, stderr)
	}
	if code, _, stderr := runCLI("check", "--diff", "no-such-revision", "--toolchain", tools, decl); code == 0 || !strings.Contains(stderr, "MAM-CAPS-0201") {
		t.Errorf("an unknown revision: %d %s", code, stderr)
	}
	if code, _, stderr := runCLI("check", "--diff", "--output=/tmp/x", "--toolchain", tools, decl); code == 0 || !strings.Contains(stderr, "MAM-CAPS-0201") {
		t.Errorf("an option as the revision: %d %s", code, stderr)
	}
}
