package k3sexisting

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/caps"
	"github.com/ieyoukan/mamela/internal/ext/k3s"
	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/provider/spec"
	"github.com/ieyoukan/mamela/internal/state"
)

const manifestContent = "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: example\n"

func manifestResource(n string) string {
	return fmt.Sprintf(`{"kind":"NodeK3sManifest","name":"%[1]s/manifest/example","spec":{"node":"%[1]s","name":"example","content":%[2]q}}`, n, manifestContent)
}

func TestExistingServerManifestPlanAndCapabilities(t *testing.T) {
	const name = "k3s-1/manifest/example"
	var members []string
	for _, n := range nodes {
		members = append(members, memberRes(n, oldVer, oldSum))
	}
	g, err := decode(append(members, manifestResource("k3s-1"))...)
	if err != nil {
		t.Fatal(err)
	}
	s := newWorld().snapshot(g)
	s.K3sManifests = map[string]state.K3sManifest{name: {ObservedAt: pt0}}
	p := plan.Build(g, s, policy.Default)
	found := false
	for _, c := range p.Changes {
		if c.Kind != k3s.KindManifest || c.Name != name {
			if len(c.Operations) != 0 {
				t.Errorf("unexpected operations on %s: %+v", c.Name, c.Operations)
			}
			continue
		}
		found = true
		if c.Status != plan.StatusChange || c.Verdict != policy.ApprovalRequired || len(c.Operations) != 1 ||
			c.Operations[0].Op != k3s.OpWriteManifest || c.Operations[0].Decision.Code != "MAM-POL-0213" || c.Deletes() ||
			!slices.ContainsFunc(c.Diffs, func(d plan.Diff) bool { return d.Field == "content" && d.To == manifestContent }) {
			t.Errorf("unexpected manifest change: %+v", c)
		}
	}
	if !found {
		t.Fatal("no manifest change")
	}

	ps := spec.Providers{node.Manifest()}
	base := clusterAt(t, oldVer, oldSum)
	d := caps.Compare(caps.Of(base, ps), caps.Of(g, ps))
	want := []string{
		"resource NodeK3sManifest " + name + " (mamelet)",
		"operation NodeK3sManifest " + name + ": write-k3s-manifest",
		"action NodeK3sManifest " + name + ": write-k3s-manifest: k3s.manifest example on node k3s-1",
	}
	if got := caps.NewSet(d.Added).Lines(); !slices.Equal(got, want) || len(d.Removed) != 0 {
		t.Errorf("capability diff: added %v, removed %v", got, d.Removed)
	}
}

func TestExistingManifestDoesNotRelaxOtherServerChecks(t *testing.T) {
	for _, tc := range []struct {
		name, resource string
	}{
		{"existing agent", manifestResource("k3s-4")},
		{"machine without k3s", manifestResource("k3s-2")},
		{"managed agent joining existing server", fmt.Sprintf(`{"kind":"NodeK3s","name":"k3s-3/k3s","spec":{"node":"k3s-3","role":"agent","server":"k3s-1","version":%q,"sha256":%q}}`, oldVer, oldSum)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decode(memberRes("k3s-1", oldVer, oldSum), memberRes("k3s-4", oldVer, oldSum), tc.resource)
			if err == nil || !strings.Contains(err.Error(), string(graph.CodeDanglingNode)) {
				t.Fatalf("want a dangling k3s server reference, got %v", err)
			}
		})
	}
}
