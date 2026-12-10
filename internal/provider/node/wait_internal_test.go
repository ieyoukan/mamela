package node

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/reconcile"
	"github.com/ieyoukan/mamela/internal/store"
)

// An extension's grant may say its operation takes longer than the provider waits for any result
// (an upgrade that waits for the node to come back): the apply then waits that long before the
// outcome is unknown, and no longer than that.
func TestAwaitWaitsAsLongAsTheGrantSays(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"), clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	p := &Provider{Store: st, Clock: clock, Sleep: func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }}
	for _, wait := range []time.Duration{p.timeout(), 35 * time.Minute} {
		start := now
		err := p.await(context.Background(), "app", "upgrade", "op-aaaaaaaaaaaaaaaaaaaaaaaa", 1, wait)
		if !errors.Is(err, reconcile.ErrUnknownOutcome) {
			t.Fatalf("%s: %v", wait, err)
		}
		if waited := now.Sub(start); waited < wait || waited > wait+time.Minute {
			t.Errorf("waited %s for a wait of %s", waited, wait)
		}
	}
}
