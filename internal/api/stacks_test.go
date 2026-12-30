package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
)

type stackFakeBackend struct {
	fakeBackend
	stacks []StackEntry
	err    error
}

func (b *stackFakeBackend) Stacks(context.Context) ([]StackEntry, error) {
	return b.stacks, b.err
}

func TestStacksEndpoint(t *testing.T) {
	ctx := context.Background()
	// Without StackLister: ErrNoStacks (404).
	srvNo := &Server{Backend: &fakeBackend{}, WorkDir: t.TempDir()}
	lNo, err := Listen(filepath.Join(t.TempDir(), "api.sock"), "")
	if err != nil {
		t.Fatal(err)
	}
	hsNo := srvNo.HTTPServer(nil)
	go hsNo.Serve(lNo)
	defer hsNo.Close()
	if _, err := NewClient(lNo.Addr().String()).Stacks(ctx); !errors.Is(err, ErrNoStacks) {
		t.Fatalf("without StackLister: got %v, want ErrNoStacks", err)
	}

	// With StackLister: returns entries without locking.
	want := []StackEntry{{Stack: "api", Dir: "stacks/api"}, {Stack: "web", Dir: "stacks/web"}}
	srv := &Server{Backend: &stackFakeBackend{stacks: want}, WorkDir: t.TempDir()}
	l, err := Listen(filepath.Join(t.TempDir(), "api.sock"), "")
	if err != nil {
		t.Fatal(err)
	}
	hs := srv.HTTPServer(nil)
	go hs.Serve(l)
	defer hs.Close()
	got, err := NewClient(l.Addr().String()).Stacks(ctx)
	if err != nil {
		t.Fatalf("Stacks: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	// Stopping returns 503.
	srv.Stop()
	req := httptest.NewRequest("GET", "/v1/stacks", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("stopping status = %d, want 503", rec.Code)
	}
}
