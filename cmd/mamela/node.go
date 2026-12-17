package main

import (
	"context"
	"encoding/json/v2"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ieyoukan/mamela/internal/cp"
	"github.com/ieyoukan/mamela/internal/mamelet"
	"github.com/ieyoukan/mamela/internal/noderev"
	"golang.org/x/sys/unix"
)

const onceConfig = "/etc/mamela/node.json"
const onceState = "/var/lib/mamela-node"
const onceVersion = "+on-demand"

func nodeOnce(ctx context.Context, d noderev.Dispatch) error {
	return runOnceAt(ctx, d, onceConfig, onceState)
}

func runOnceAt(ctx context.Context, d noderev.Dispatch, configPath, stateDir string) error {
	cfg, err := mamelet.LoadConfig(configPath)
	if err != nil {
		return err
	}
	if !cfg.OnDemand || cfg.StateDir != stateDir {
		return fmt.Errorf("MAM-NODE-0106: enroll an on-demand node first")
	}
	f, err := os.Open(stateDir)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("MAM-NODE-0106: cannot lock node state. Check for another dispatch: %w", err)
	}
	cl, err := mamelet.NewClient(cfg)
	if err != nil {
		return err
	}
	a := mamelet.Agent{Config: cfg, CP: cl, System: &mamelet.System{Runner: mamelet.ExecRunner{}, AllowedOrigins: cfg.AllowedOrigins},
		State: mamelet.FileState{Path: filepath.Join(cfg.StateDir, "state.json")}, Now: time.Now, Version: mamelet.Release + onceVersion}
	if _, err = a.Once(ctx, d, cp.Registration(cl.Certificate())); err != nil {
		return err
	}
	_, err = cl.RenewIfDue(ctx, time.Now())
	return err
}

type enrollment struct {
	Config   mamelet.Config `json:"config"`
	Hostname string         `json:"hostname"`
	Token    string         `json:"token"`
}

func readNodeInput(in io.Reader, v any) error {
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(raw) > limit || json.Unmarshal(raw, v, json.RejectUnknownMembers(true)) != nil {
		return fmt.Errorf("MAM-NODE-0106: invalid node input. Use the complete generated JSON on stdin")
	}
	return nil
}

func enrollNode(ctx context.Context, in io.Reader) error {
	return enrollNodeAt(ctx, in, onceConfig, onceState)
}

func enrollNodeAt(ctx context.Context, in io.Reader, configPath, stateDir string) error {
	var e enrollment
	if err := readNodeInput(in, &e); err != nil {
		return err
	}
	h, err := os.Hostname()
	if err != nil || e.Hostname != h || !e.Config.OnDemand || e.Config.StateDir != stateDir || !noderev.ValidControlPlane(e.Config.Server) || strings.TrimSpace(e.Token) == "" || mamelet.Enrolled(e.Config) {
		return fmt.Errorf("MAM-NODE-0106: check hostname, enrollment file and existing registration. No token sent")
	}
	data, err := json.Marshal(e.Config)
	if err != nil {
		return err
	}
	for _, dir := range []string{filepath.Dir(configPath), stateDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	file, err := os.OpenFile(configPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		var cfg mamelet.Config
		cfg, err = mamelet.LoadConfig(configPath)
		if err == nil {
			err = mamelet.Enroll(ctx, cfg, e.Token)
		}
	}
	if err != nil {
		os.Remove(configPath)
	}
	return err
}

func runNode(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "once" || args[0] == "enroll") {
		var err error
		if args[0] == "once" {
			var d noderev.Dispatch
			if err = readNodeInput(os.Stdin, &d); err == nil {
				err = nodeOnce(ctx, d)
			}
		} else {
			err = enrollNode(ctx, os.Stdin)
		}
		if err != nil {
			return report(stderr, err)
		}
		return 0
	}
	fs := flag.NewFlagSet("mamela node observe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := addSiteFlag(fs)
	db := fs.String("db", envOr("MAMELA_DB", defaultDB), "state database")
	name := fs.String("node", "", "registered node")
	if len(args) == 0 || args[0] != "observe" || fs.Parse(args[1:]) != nil || fs.NArg() != 0 || !noderev.ValidNode(*name) {
		fmt.Fprintln(stderr, "Usage: mamela node observe --node NAME [--site FILE] [--db FILE] | mamela node enroll < FILE | mamela node once")
		return 2
	}
	s, err := loadSite(*path)
	if err != nil {
		return report(stderr, err)
	}
	st, err := openStore(ctx, *db)
	if err != nil {
		return report(stderr, err)
	}
	defer st.Close()
	a, ok, err := st.Agent(ctx, *name)
	if err != nil {
		return report(stderr, err)
	}
	rev, err := st.NodeRevision(ctx, *name)
	if err != nil {
		return report(stderr, err)
	}
	if !ok || rev == nil || a.VMID != rev.VMID {
		return report(stderr, fmt.Errorf("MAM-NODE-0106: plan and enroll %s first", *name))
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	err = dispatch(ctx, s.Route(*name), noderev.Dispatch{Node: *name, VMID: a.VMID, Registration: a.CertSerial, Serial: rev.Serial})
	if err != nil {
		return report(stderr, err)
	}
	fmt.Fprintf(stdout, "requested observation of %s revision %d. Plan again to use its authenticated report\n", *name, rev.Serial)
	return 0
}
