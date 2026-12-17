package node

import (
	"testing"

	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/reconcile"
)

// Built-in operations share the extension dispatcher. None may issue a
// grant for a missing resource or be replaced by an extension.
func TestCoreGrantRegistration(t *testing.T) {
	for _, op := range []policy.Op{
		policy.OpInstallPackage, policy.OpUpdateMamelet, policy.OpConfigureService,
		policy.OpStartService, policy.OpStopService, policy.OpEnableService, policy.OpDisableService,
	} {
		t.Run(string(op), func(t *testing.T) {
			f := grants[op]
			if f == nil {
				t.Fatal("no grant function")
			}
			if g, ok, err := f(t.Context(), GrantRequest{Step: reconcile.Step{Op: op}}); ok || err != nil || g.Put != nil {
				t.Fatalf("missing resource: ok=%v, err=%v", ok, err)
			}
			defer func() {
				if recover() == nil {
					t.Fatal("extension replaced a built-in grant")
				}
			}()
			Register(Extension{Name: "test-collision", Grants: map[policy.Op]GrantFunc{op: f}})
		})
	}
}
