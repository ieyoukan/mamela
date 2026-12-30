package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/api"
	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/state"
	"github.com/ieyoukan/mamela/internal/store"
)

// k3s applies a manifest with cluster-admin rights: GitHub's side cannot approve one, the Control
// Plane's host can.
func TestOnlyTheHostApprovesAK3sManifest(t *testing.T) {
	ctx, now := context.Background(), time.Now().UTC().Truncate(time.Second)
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "state.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	g, err := graph.Decode([]byte(`{"resources":[{"kind":"TestVM","name":"cp","provider":"test","spec":{}},` +
		`{"kind":"NodeK3s","name":"cp/k3s","spec":{"node":"cp","role":"server","version":"v1.37.4+k3s1","sha256":"` + strings.Repeat("ab", 32) + `"}},` +
		`{"kind":"NodeK3sManifest","name":"cp/manifest/app","spec":{"node":"cp","name":"app","content":"kind: Namespace\\n"}}],"schema":"mamela-graph/v2"}`))
	if err != nil {
		t.Fatal(err)
	}
	snap := state.Snapshot{AsOf: now, Stack: "home",
		Nodes:        map[string]state.Node{"cp": {Provider: "test", Kind: "TestVM", Managed: true, ID: 1, Running: true, ObservedAt: now}},
		K3sManifests: map[string]state.K3sManifest{"cp/manifest/app": {ObservedAt: now}}}
	p := plan.Build(g, snap, policy.Default)
	if err := st.SavePlan(ctx, g, snap, policy.Default, p); err != nil {
		t.Fatal(err)
	}
	if _, err := approvePlan(ctx, st, p.Digest, "push:alice", time.Hour, false); !errors.Is(err, api.ErrNeedsHost) || !strings.Contains(err.Error(), "NodeK3sManifest cp/manifest/app") {
		t.Fatalf("approved through the API: %v", err)
	}
	if a, err := st.ValidApproval(ctx, p.Digest); err != nil || a != nil {
		t.Fatalf("an approval was recorded: %+v (%v)", a, err)
	}
	if _, err := approvePlan(ctx, st, p.Digest, "host-admin", time.Hour, true); err != nil {
		t.Fatalf("on the host: %v", err)
	}
}
