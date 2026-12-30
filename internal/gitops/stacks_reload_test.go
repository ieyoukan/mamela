package gitops

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/api"
)

type stackMamela struct {
	fakeMamela
	stacks []api.StackEntry
	err    error
}

func (m *stackMamela) Stacks(context.Context) ([]api.StackEntry, error) {
	return m.stacks, m.err
}

func TestFetchDirsFromAPI(t *testing.T) {
	ctx := context.Background()
	m := &stackMamela{stacks: []api.StackEntry{
		{Stack: "web", Dir: "stacks/web"},
		{Stack: "api", Dir: "stacks/api"},
		{Stack: "dup", Dir: "stacks/web"},
	}}
	dirs, err := fetchDirsFromAPI(ctx, m)
	if err != nil {
		t.Fatalf("fetchDirsFromAPI: %v", err)
	}
	if want := []string{"stacks/api", "stacks/web"}; !slices.Equal(dirs, want) {
		t.Fatalf("dirs = %v, want %v", dirs, want)
	}

	if _, err := fetchDirsFromAPI(ctx, &stackMamela{}); err == nil {
		t.Fatal("expected error for empty list")
	}
	if _, err := fetchDirsFromAPI(ctx, &stackMamela{stacks: []api.StackEntry{{Stack: "x", Dir: "../bad"}}}); err == nil {
		t.Fatal("expected error for invalid dir")
	}
}

func TestReloadConfigFullAndRefusals(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	cfgFile := filepath.Join(dir, "mamelacd.toml")
	os.WriteFile(tokenFile, []byte("tok-1\n"), 0o600)
	writeCfg := func(body string) {
		t.Helper()
		if err := os.WriteFile(cfgFile, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeCfg(`repo = "me/infra"
branch = "main"
token_file = "` + tokenFile + `"
authors = ["alice"]
approvers = ["alice"]
interval = "1m"
mamela_socket = "/run/mamela/api.sock"
state_db = "/var/lib/mamelacd/state.db"
`)
	cfg, err := LoadConfig(cfgFile)
	if err != nil {
		t.Fatal(err)
	}
	m := &stackMamela{stacks: []api.StackEntry{{Stack: "web", Dir: "stacks/web"}}}
	cfg.Dirs = []string{"stacks/web"}
	e := &Engine{
		Config:      cfg,
		Mamela:      m,
		GitHub:      &GitHub{API: "https://api.github.com", Repo: cfg.Repo, Token: "tok-1", TokenFile: tokenFile},
		configPath:  cfgFile,
		dirsFromAPI: true,
	}

	// Valid reload: new token, new interval, new stack from API.
	os.WriteFile(tokenFile, []byte("tok-2\n"), 0o600)
	m.stacks = []api.StackEntry{{Stack: "web", Dir: "stacks/web"}, {Stack: "db", Dir: "stacks/db"}}
	writeCfg(`repo = "me/infra"
branch = "main"
token_file = "` + tokenFile + `"
authors = ["alice"]
approvers = ["alice"]
interval = "2m"
mamela_socket = "/run/mamela/api.sock"
state_db = "/var/lib/mamelacd/state.db"
`)
	changed, summary, err := e.ReloadConfig(ctx)
	if err != nil || !changed {
		t.Fatalf("reload: changed=%v summary=%q err=%v", changed, summary, err)
	}
	if e.GitHub.Token != "tok-2" || e.Config.Interval != "2m" || !slices.Equal(e.Config.Dirs, []string{"stacks/db", "stacks/web"}) {
		t.Fatalf("unexpected state after reload: token=%q interval=%q dirs=%v", e.GitHub.Token, e.Config.Interval, e.Config.Dirs)
	}

	// Refused reload (changed repo): keeps previous config and token.
	writeCfg(`repo = "me/other"
branch = "main"
token_file = "` + tokenFile + `"
authors = ["alice"]
approvers = ["alice"]
interval = "5m"
mamela_socket = "/run/mamela/api.sock"
state_db = "/var/lib/mamelacd/state.db"
`)
	os.WriteFile(tokenFile, []byte("tok-3\n"), 0o600)
	if _, _, err := e.ReloadConfig(ctx); err == nil || !strings.Contains(err.Error(), "restart mamelacd") {
		t.Fatalf("expected restart error, got %v", err)
	}
	if e.Config.Repo != "me/infra" || e.Config.Interval != "2m" || e.GitHub.Token != "tok-2" {
		t.Fatalf("config/token mutated on refused reload: %+v token=%q", e.Config, e.GitHub.Token)
	}

	// Refused reload (bad TOML): keeps previous config and token.
	writeCfg(`not valid toml ===`)
	if _, _, err := e.ReloadConfig(ctx); err == nil {
		t.Fatal("expected parse error")
	}
	if e.Config.Interval != "2m" || e.GitHub.Token != "tok-2" {
		t.Fatalf("config/token mutated on bad TOML")
	}
}

// Every setting that a reload applies is said to have changed, whichever it is.
func TestReloadConfigSaysWhatChanged(t *testing.T) {
	dir := t.TempDir()
	tokenFile, cfgFile := filepath.Join(dir, "token"), filepath.Join(dir, "mamelacd.toml")
	base := `repo = "me/infra"
branch = "main"
dirs = ["web"]
sync = "push"
token_file = "` + tokenFile + `"
authors = ["alice"]
mamela_socket = "/run/mamela/api.sock"
state_db = "/var/lib/mamelacd/state.db"
`
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(tokenFile, "tok")
	for extra, want := range map[string]bool{"": false, "retry_max = 0\n": true, "pull_requests = false\n": true, "self_approval = false\n": true} {
		write(cfgFile, base)
		cfg, err := LoadConfig(cfgFile)
		if err != nil {
			t.Fatal(err)
		}
		e := &Engine{Config: cfg, GitHub: &GitHub{API: "https://api.github.com", Token: "tok"}, configPath: cfgFile}
		write(cfgFile, base+extra)
		if changed, summary, err := e.ReloadConfig(context.Background()); err != nil || changed != want {
			t.Errorf("%q: changed=%v %q err=%v, want changed=%v", extra, changed, summary, err, want)
		}
	}
}
