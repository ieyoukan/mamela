package gitops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/ieyoukan/mamela/internal/api"
)

// Config is mamelacd's configuration (TOML; docs/gitops.md).
type Config struct {
	// Repo is the GitHub repository of the declarations ("owner/name"), Branch the branch whose
	// head is applied, Dirs the declarations (Pome directories) in it.
	Repo   string   `toml:"repo"`
	Branch string   `toml:"branch"`
	Dirs   []string `toml:"dirs"`
	// API is GitHub's API (default https://api.github.com); TokenFile holds a token limited to
	// the repository: contents read, pull requests and commit statuses read and write.
	API       string `toml:"api_url"`
	TokenFile string `toml:"token_file"`
	// Sync says what makes a head of the branch applied: "approval" (the default: a pull request's
	// plan, approved by an approver's comment) or "push" (ADR 0014: the head itself, from an author,
	// is the approval; a plan that deletes still needs the Control Plane's host).
	Sync string `toml:"sync"`
	// Authors are whose pull requests are planned (with sync = "push": whose commits are applied);
	// Approvers who may approve (GitHub logins). SelfApproval lets an author approve their own
	// pull request's plan.
	Authors      []string `toml:"authors"`
	Approvers    []string `toml:"approvers"`
	SelfApproval *bool    `toml:"self_approval"`
	// ApprovalTTL is how long an approval lasts (default 24h); Interval how often GitHub is
	// read (default 1m).
	ApprovalTTL string `toml:"approval_ttl"`
	Interval    string `toml:"interval"`
	// Resync is how often a declaration at the head that is in sync is planned again, to find drift
	// (the world changed under it: a service stopped, a binary replaced): default 10m, "0" never.
	// A drift is shown on the head's commit status. SelfHeal (only with sync = "push") approves the
	// plan that undoes the drift, as the head's author; without it, a drift waits for an approval
	// on the Control Plane's host. Planning only observes: nothing changes by itself.
	Resync   string `toml:"resync"`
	SelfHeal bool   `toml:"self_heal"`
	// ActiveInterval is how often GitHub is read while something is under way (a declaration waits
	// for what it depends on: a machine, an agent's report): default 10s, 5s or more, never more
	// than Interval. Idle, Interval applies.
	ActiveInterval string `toml:"active_interval"`
	// Retry is how long after a failed apply the head is planned (and, with sync = "push",
	// approved and applied) again, up to RetryMax times (default 3; 0 never): default 5m, 1m or
	// more, "0" never. A failed apply is safe to repeat: it observes first and continues. A new
	// commit starts over. Retry is also how long after the evaluator was unavailable (not the
	// declaration's fault) the declaration is evaluated again, with no limit; RetryMax also limits how
	// many times in a row the same change may come back (stale, or applied and still planned) before
	// a push stops approving it (MAM-GIT-0101).
	Retry    string `toml:"retry"`
	RetryMax *int   `toml:"retry_max"`
	// MamelaSocket is the Control Plane's local API (`mamela api`); StateDB mamelacd's own database.
	MamelaSocket string `toml:"mamela_socket"`
	StateDB      string `toml:"state_db"`
	// PullRequests = false (with sync = "push") never reads pull requests: no plan comment on
	// them, no approval by comment, and a merged pull request's head is only the push of its
	// author. The token then needs no Pull requests permission (Contents: read and Commit
	// statuses: read and write). Default true.
	PullRequests *bool `toml:"pull_requests"`
	// HealthInterval is how often the health of each declaration at the head is checked (ADR 0020;
	// default 10m, 1m or more, "0" never), and after each apply. Health is shown in a commit status
	// of its own (mamela/health: <dir>) and in the log when it changes; it approves, blocks and
	// applies nothing.
	HealthInterval string `toml:"health_interval"`
	// HealthStatus controls only the GitHub health status description.
	// "state" withholds diagnostics from this channel, "summary" is the default.
	HealthStatus string `toml:"health_status"`
	// NotifyWebhookFile is a file that holds a webhook's URL (a secret, like the token): a change of
	// a declaration's health is posted there as JSON (with content and text for Discord and Slack).
	// Empty: no notification (the commit status and the log only).
	NotifyWebhookFile string `toml:"notify_webhook_file"`
	// NotifySettle is how long a new state of health must last before it is notified (default 30m,
	// "0" at once): a health that goes back and forth around a limit (a host's free memory near a
	// guard's minimum) is not told at every turn. Unhealthy is notified without waiting. The commit
	// status and the log follow every check regardless.
	NotifySettle string `toml:"notify_settle"`
	// CapabilityExpansion says what approves a plan of the head whose capabilities (ADR 0021: what
	// the declaration can do, as the Control Plane computes them) expanded since the last applied
	// head: "push" (the default: as any other plan) or "host" (only with sync = "push": a push does
	// not approve it, a person does on the Control Plane's host, MAM-GIT-0702). Either way, a change
	// of capabilities is shown in a commit status of its own (mamela/capabilities: <dir>), in the log,
	// and, when they expanded, posted to notify_webhook_file.
	CapabilityExpansion string `toml:"capability_expansion"`
}

// The values of Config.CapabilityExpansion.
const (
	ExpansionPush = "push"
	ExpansionHost = "host"
)

// ExpansionNeedsHost says whether a plan whose capabilities expanded is approved only on the
// Control Plane's host.
func (c Config) ExpansionNeedsHost() bool { return c.CapabilityExpansion == ExpansionHost }

// UsesPullRequests says whether pull requests are read (the default).
func (c Config) UsesPullRequests() bool { return c.PullRequests == nil || *c.PullRequests }

// The values of Config.Sync.
const (
	SyncApproval = "approval"
	SyncPush     = "push"
)

// PushSync says whether a head of the branch from an author is applied without an approval comment.
func (c Config) PushSync() bool { return c.Sync == SyncPush }

var repoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// Check says what is wrong with the configuration.
func (c Config) Check() error {
	switch {
	case !repoRe.MatchString(c.Repo):
		return fmt.Errorf("repo %q: owner/name", c.Repo)
	case c.Branch == "":
		return fmt.Errorf("branch is required")
	case c.TokenFile == "":
		return fmt.Errorf("token_file is required (a token limited to %s)", c.Repo)
	case c.Sync != "" && c.Sync != SyncApproval && c.Sync != SyncPush:
		return fmt.Errorf("sync %q: %q or %q", c.Sync, SyncApproval, SyncPush)
	case len(c.Authors) == 0 || (len(c.Approvers) == 0 && !c.PushSync()):
		return fmt.Errorf("authors and approvers are required: whose pull requests are planned, and who approves (approvers may be empty with sync = %q)", SyncPush)
	case !c.UsesPullRequests() && !c.PushSync():
		return fmt.Errorf("pull_requests = false needs sync = %q: without pull requests only a push can approve", SyncPush)
	case c.SelfHeal && !c.PushSync():
		return fmt.Errorf("self_heal needs sync = %q (the author's push is what approves)", SyncPush)
	case c.CapabilityExpansion != "" && c.CapabilityExpansion != ExpansionPush && c.CapabilityExpansion != ExpansionHost:
		return fmt.Errorf("capability_expansion %q: %q (the default) or %q", c.CapabilityExpansion, ExpansionPush, ExpansionHost)
	case c.ExpansionNeedsHost() && !c.PushSync():
		return fmt.Errorf("capability_expansion = %q needs sync = %q (it says what a push does not approve; with approvals by comment, an approver reads the capabilities in the plan's comment)", ExpansionHost, SyncPush)
	case c.HealthStatus != "" && c.HealthStatus != "state" && c.HealthStatus != "summary":
		return fmt.Errorf("health_status %q: expected state or summary (the default)", c.HealthStatus)
	case c.MamelaSocket == "":
		return fmt.Errorf("mamela_socket is required (the Control Plane's local API, `mamela api --socket`)")
	case c.StateDB == "":
		return fmt.Errorf("state_db is required (mamelacd's own database)")
	}
	for _, d := range c.Dirs {
		if !localDir(d) {
			return fmt.Errorf("dir %q: a directory in the repository", d)
		}
	}
	if _, err := c.ttl(); err != nil {
		return err
	}
	if _, err := c.interval(); err != nil {
		return err
	}
	if _, err := c.resync(); err != nil {
		return err
	}
	if _, err := c.activeInterval(); err != nil {
		return err
	}
	if _, err := c.retry(); err != nil {
		return err
	}
	if c.RetryMax != nil && (*c.RetryMax < 0 || *c.RetryMax > 20) {
		return fmt.Errorf("retry_max %d: 0 to 20", *c.RetryMax)
	}
	if _, err := c.healthInterval(); err != nil {
		return err
	}
	if _, err := c.notifySettle(); err != nil {
		return err
	}
	if c.NotifyWebhookFile != "" && !path.IsAbs(c.NotifyWebhookFile) {
		return fmt.Errorf("notify_webhook_file %q: an absolute path (the file holds the webhook's URL, a secret)", c.NotifyWebhookFile)
	}
	return nil
}

// healthInterval is how often the health of the declarations is checked (0: never).
func (c Config) healthInterval() (time.Duration, error) {
	if c.HealthInterval == "" {
		return 10 * time.Minute, nil
	}
	d, err := time.ParseDuration(c.HealthInterval)
	if err != nil || (d != 0 && d < time.Minute) {
		return 0, fmt.Errorf("health_interval %q: 1m or more, or 0 for never", c.HealthInterval)
	}
	return d, nil
}

// HealthIntervalOrDefault is how often health is checked (0: never).
func (c Config) HealthIntervalOrDefault() time.Duration {
	d, _ := c.healthInterval()
	return d
}

// notifySettle is how long a new state of health lasts before it is notified (0: at once).
func (c Config) notifySettle() (time.Duration, error) {
	if c.NotifySettle == "" {
		return 30 * time.Minute, nil
	}
	d, err := time.ParseDuration(c.NotifySettle)
	if err != nil || d < 0 || d > 24*time.Hour {
		return 0, fmt.Errorf("notify_settle %q: a duration from 0 to 24h (how long a new state of health lasts before it is notified)", c.NotifySettle)
	}
	return d, nil
}

// NotifySettleOrDefault is how long a new state of health lasts before it is notified.
func (c Config) NotifySettleOrDefault() time.Duration {
	d, _ := c.notifySettle()
	return d
}

// activeInterval is how often GitHub is read while something is under way.
func (c Config) activeInterval() (time.Duration, error) {
	iv, err := c.interval()
	if err != nil {
		return 0, err
	}
	if c.ActiveInterval == "" {
		return min(10*time.Second, iv), nil
	}
	d, err := time.ParseDuration(c.ActiveInterval)
	if err != nil || d < 5*time.Second || d > iv {
		return 0, fmt.Errorf("active_interval %q: 5s or more, and not more than interval (%s)", c.ActiveInterval, iv)
	}
	return d, nil
}

// ActiveIntervalOrDefault is how often GitHub is read while something is under way.
func (c Config) ActiveIntervalOrDefault() time.Duration {
	d, _ := c.activeInterval()
	return d
}

// retry is how long after a failed apply the head is tried again (0: never).
func (c Config) retry() (time.Duration, error) {
	if c.Retry == "" {
		return 5 * time.Minute, nil
	}
	d, err := time.ParseDuration(c.Retry)
	if err != nil || (d != 0 && d < time.Minute) {
		return 0, fmt.Errorf("retry %q: 1m or more, or 0 for never", c.Retry)
	}
	return d, nil
}

// retryMax is how many times a failed head is tried again.
func (c Config) retryMax() int {
	if c.RetryMax == nil {
		return 3
	}
	return *c.RetryMax
}

// resync is how often drift is looked for (0: never).
func (c Config) resync() (time.Duration, error) {
	if c.Resync == "" {
		return 10 * time.Minute, nil
	}
	d, err := time.ParseDuration(c.Resync)
	if err != nil || (d != 0 && d < time.Minute) {
		return 0, fmt.Errorf("resync %q: 1m or more, or 0 for never", c.Resync)
	}
	return d, nil
}

func localDir(d string) bool {
	return d != "" && !path.IsAbs(d) && !strings.Contains(d, "\\") && path.Clean(d) == d && d != "." && d != ".." && !strings.HasPrefix(d, "../")
}

func (c Config) ttl() (time.Duration, error) {
	if c.ApprovalTTL == "" {
		return 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(c.ApprovalTTL)
	if err != nil || d <= 0 || d > api.MaxTTL {
		return 0, fmt.Errorf("approval_ttl %q: a duration up to %s", c.ApprovalTTL, api.MaxTTL)
	}
	return d, nil
}

func (c Config) interval() (time.Duration, error) {
	if c.Interval == "" {
		return time.Minute, nil
	}
	d, err := time.ParseDuration(c.Interval)
	if err != nil || d < 10*time.Second {
		return 0, fmt.Errorf("interval %q: 10s or more", c.Interval)
	}
	return d, nil
}

// IntervalOrDefault is how often GitHub is read.
func (c Config) IntervalOrDefault() time.Duration {
	d, _ := c.interval()
	return d
}

// LoadConfig reads and checks the configuration. It does not read the token or reach anything.
func LoadConfig(configPath string) (Config, error) {
	var cfg Config
	md, err := toml.DecodeFile(configPath, &cfg)
	if err != nil {
		return cfg, err
	}
	if un := md.Undecoded(); len(un) > 0 {
		return cfg, fmt.Errorf("%s: unknown keys %v", configPath, un)
	}
	if err := cfg.Check(); err != nil {
		return cfg, fmt.Errorf("%s: %w", configPath, err)
	}
	return cfg, nil
}

// apiStartWait is how long mamelacd waits at its start for the Control Plane's API to listen: at a
// boot both services start together, and the API's socket comes a moment later.
const apiStartWait = 2 * time.Minute

// waitForAPI asks the API for its version until it answers, while its socket is not there yet or
// refuses connections (the API is starting), for at most wait. Any other answer, such as an API of
// another version, is returned at once.
func waitForAPI(ctx context.Context, client *api.Client, wait time.Duration, sleep func(time.Duration), logf func(string, ...any)) error {
	const step = 2 * time.Second
	waited := time.Duration(0)
	for {
		_, err := client.Info(ctx)
		if err == nil || !(errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)) {
			return err
		}
		if waited >= wait || ctx.Err() != nil {
			return fmt.Errorf("%w (waited %s for it to start)", err, waited)
		}
		if waited == 0 && logf != nil {
			logf("mamelacd: waiting for the Control Plane's API (%s) to start", client.Socket)
		}
		sleep(step)
		waited += step
	}
}

// Open reads the configuration and the GitHub token, opens mamelacd's database, and checks that
// the Control Plane's API answers in this version.
func Open(ctx context.Context, configPath string, logf func(string, ...any)) (*Engine, func(), error) {
	cfg, err := LoadConfig(configPath)
	if err != nil {
		return nil, nil, err
	}
	token, err := os.ReadFile(cfg.TokenFile)
	if err != nil {
		return nil, nil, fmt.Errorf("the GitHub token: %w", err)
	}
	if strings.TrimSpace(string(token)) == "" {
		return nil, nil, errors.New("the GitHub token is empty")
	}
	ghAPI := cfg.API
	if ghAPI == "" {
		ghAPI = "https://api.github.com"
	}
	client := api.NewClient(cfg.MamelaSocket)
	if err := waitForAPI(ctx, client, apiStartWait, time.Sleep, logf); err != nil {
		return nil, nil, err
	}
	st, err := OpenStore(ctx, cfg.StateDB, time.Now)
	if err != nil {
		return nil, nil, err
	}
	e := &Engine{Config: cfg, Store: st, Mamela: client, Logf: logf, configPath: configPath, dirsFromAPI: len(cfg.Dirs) == 0,
		GitHub: &GitHub{API: ghAPI, Repo: cfg.Repo, Token: strings.TrimSpace(string(token)), TokenFile: cfg.TokenFile}}
	if e.dirsFromAPI {
		if err := e.refreshDirs(ctx); err != nil {
			st.Close()
			return nil, nil, fmt.Errorf("mamelacd: %w (set dirs in %s, or add dir to [[declaration]] in the site)", err, configPath)
		}
	}
	return e, func() { st.Close() }, nil
}
