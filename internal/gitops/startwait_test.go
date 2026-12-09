package gitops

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/api"
)

// serveInfo listens on socket and answers /v1/info with the API version v.
func serveInfo(t *testing.T, socket, v string) {
	t.Helper()
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(api.Info{API: v})
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
}

// shortSocket is a socket path short enough for unix sockets on every platform.
func shortSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mcd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "api.sock")
}

func TestWaitForAPIWaitsForTheSocketAtStart(t *testing.T) {
	socket := shortSocket(t)
	client := api.NewClient(socket)
	sleeps := 0
	// The API starts after mamelacd: its socket appears during the third wait.
	sleep := func(time.Duration) {
		sleeps++
		if sleeps == 3 {
			serveInfo(t, socket, api.Version)
		}
	}
	var logged []string
	logf := func(f string, a ...any) { logged = append(logged, f) }
	if err := waitForAPI(context.Background(), client, time.Minute, sleep, logf); err != nil {
		t.Fatalf("waitForAPI: %v", err)
	}
	if sleeps != 3 || len(logged) != 1 {
		t.Fatalf("slept %d times and logged %d lines, want 3 and 1", sleeps, len(logged))
	}
}

func TestWaitForAPIGivesUp(t *testing.T) {
	client := api.NewClient(shortSocket(t))
	sleeps := 0
	err := waitForAPI(context.Background(), client, 10*time.Second, func(time.Duration) { sleeps++ }, nil)
	if err == nil || !strings.Contains(err.Error(), "waited 10s") {
		t.Fatalf("err = %v, want one that says it waited 10s", err)
	}
	if sleeps != 5 {
		t.Fatalf("slept %d times, want 5", sleeps)
	}
}

func TestWaitForAPIDoesNotWaitForAnotherVersion(t *testing.T) {
	socket := shortSocket(t)
	serveInfo(t, socket, "mamela-api/v0")
	sleeps := 0
	err := waitForAPI(context.Background(), api.NewClient(socket), time.Minute, func(time.Duration) { sleeps++ }, nil)
	if err == nil || !strings.Contains(err.Error(), "update mamela and mamelacd together") || sleeps != 0 {
		t.Fatalf("err = %v after %d sleeps, want the version mismatch at once", err, sleeps)
	}
}
