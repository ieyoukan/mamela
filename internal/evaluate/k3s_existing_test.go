package evaluate

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/ext/k3s"
	"github.com/ieyoukan/mamela/internal/ext/k3sexisting"
	"github.com/ieyoukan/mamela/internal/graph"
)

// The K3s Pome of this checkout (0.3.0), given the members and the kinds by main (nodes.Nodes):
// its graph passes the checks of the grant, and each member has its place in the declared order,
// which the plan follows (servers k3s-2, k3s-3, k3s-1, then the agent k3s-4; not their names').
func TestK3sExistingInTheDeclaredOrder(t *testing.T) {
	t.Parallel()
	requirePomeCache(t)
	e := testEvaluator(t)
	res, err := e.EvaluateTwice(context.Background(), filepath.Join("testdata", "k3s-existing"))
	if err != nil {
		t.Fatal(err)
	}
	gs := res.Graph.Grants
	if len(gs) != 2 || gs[0].String() != "NodeK3sExisting, NodeK3sExistingLinks on k3s-1, k3s-2, k3s-3, k3s-4" || len(gs[0].Resources) != 8 ||
		gs[1].String() != "NodeK3sManifest on k3s-2" || len(gs[1].Resources) != 1 {
		t.Fatalf("grants: %+v", gs)
	}
	var manifest *k3s.ManifestSpec
	members, declared := k3sexisting.UpgradeOrder(res.Graph.Resources, "home")
	var got []string
	for _, r := range members {
		got = append(got, r.Name)
	}
	if !declared || strings.Join(got, ",") != "k3s-2/k3s,k3s-3/k3s,k3s-1/k3s,k3s-4/k3s" {
		t.Errorf("order: %v (declared %v)", got, declared)
	}
	for _, r := range res.Graph.Resources {
		if r.Kind == k3s.KindK3s {
			t.Errorf("unexpected installation resource: %s", r.ID())
		}
		if r.Kind == k3s.KindManifest {
			manifest = k3s.ManifestOf(r)
		}
		if r.Kind == graph.Kind("NodeK3sExisting") && r.Name == "k3s-1/k3s" {
			if s := k3sexisting.ExistingOf(r); s == nil || s.Order != 3 || s.Role != k3sexisting.RoleServer {
				t.Errorf("k3s-1: %+v", r.Ext)
			}
		}
	}
	if manifest == nil || manifest.Node != "k3s-2" || manifest.Name != "test-addon" {
		t.Errorf("manifest: %+v", manifest)
	}
}
