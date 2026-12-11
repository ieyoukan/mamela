package ext_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/graph"
)

// The linux extension's kinds are a machine's own, declared with nodes.Machine: main never gives one
// to a role Pome (nodes.Nodes, ADR 0022). The kinds of k3s and k3s-existing are a role's.
func TestMachineKindsOfTheExtensions(t *testing.T) {
	for k, want := range map[graph.Kind]bool{
		"NodeFile": true, "NodeUser": true, "NodeAptRepo": true, "NodeArtifact": true, "NodeAptUpgrades": true,
		"NodeK3s": false, "NodeK3sManifest": false, "NodeK3sExisting": false, "NodeK3sExistingLinks": false,
	} {
		if graph.MachineKind(k) != want {
			t.Errorf("MachineKind(%s) = %t", k, !want)
		}
	}
	_, err := graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[{"kind":"TestVM","name":"web","provider":"test","spec":{}},` +
		`{"kind":"NodeFile","name":"web/file/etc/x.conf","spec":{"node":"web","path":"/etc/x.conf","content":"x\n","mode":"0644","owner":"root","group":"root"}}],` +
		`"grants":[{"kinds":["NodeFile"],"nodes":["web"],"resources":["NodeFile web/file/etc/x.conf"]}]}`))
	var ge *graph.Error
	if !errors.As(err, &ge) || !ge.Has(graph.CodeOutsideGrant) || !strings.Contains(err.Error(), "main gives a role Pome NodeFile (nodes.Nodes), a kind a machine declares") {
		t.Fatalf("a machine's kind given to a role Pome: %v", err)
	}
}
