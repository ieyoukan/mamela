package accessprovider

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ieyoukan/mamela/provider/kit"
	"github.com/ieyoukan/mamela/provider/protocol"
)

func TestGuardAndBinding(t *testing.T) {
	for _, tc := range []struct {
		p   *Provider
		g   Grant
		bad string
	}{
		{IAM(), Grant{"mamela-app-example", "arn:aws:iam::111122223333:policy/mamela-app-example"}, "arn:aws:iam::aws:policy/AdministratorAccess"},
		{ACL(), Grant{"mamela-app-example@pve", "/pool/mamela-example"}, "/"},
	} {
		k, g := tc.p.adapter, tc.g
		raw, _ := json.Marshal(g)
		r := protocol.Resource{Kind: k.kind, ID: "example", Name: "example", Spec: raw}
		changes, err := k.Diff(kit.Desired{Resource: r})
		if err != nil || len(changes) != 1 {
			t.Fatal(err)
		}
		guard := func(controller string, allow Grant) error {
			settings, _ := json.Marshal(map[string]any{"controller": controller, "allow": []Grant{allow}})
			_, err := k.guard(nil, protocol.GuardParams{Stage: protocol.GuardBefore, Changes: changes, Settings: settings})
			return err
		}
		if err := guard("controller", g); err != nil {
			t.Fatal(err)
		}
		if guard(g.Principal, g) == nil {
			t.Fatal("self grant")
		}
		other := g
		other.Target += "-other"
		if guard("controller", other) == nil {
			t.Fatal("unlisted grant")
		}
		changes[0].Requests[0].Params[k.targetKey] = []string{other.Target}
		if guard("controller", g) == nil {
			t.Fatal("changed request")
		}
		g.Target = tc.bad
		r.Spec, _ = json.Marshal(g)
		if _, err = k.Diff(kit.Desired{Resource: r}); err == nil {
			t.Fatal("broader grant")
		}
	}
}

func TestRefuseUnknownAndConflictingAccess(t *testing.T) {
	for _, s := range []string{`<error/>`, `<ListAttachedRolePoliciesResponse><ListAttachedRolePoliciesResult><AttachedPolicies/><IsTruncated>true</IsTruncated></ListAttachedRolePoliciesResult></ListAttachedRolePoliciesResponse>`} {
		if _, err := attached([]byte(s), "target"); err == nil {
			t.Fatal(s)
		}
	}
	for _, s := range []string{`{}`, `{"data":null}`, `{"data":[{}]}`, `{"data":[{"type":"user","ugid":"web","path":"/pool/example","roleid":"PVEAuditor","propagate":1}]}`, `{"data":[{"type":"user","ugid":"web","path":"/pool/example","roleid":"NoAccess","propagate":0}]}`} {
		if _, err := auditor([]byte(s), Grant{"web", "/pool/example"}); err == nil {
			t.Fatal(s)
		}
	}
}

func TestReproduciblePrograms(t *testing.T) {
	for _, name := range []string{"iam", "acl"} {
		path := filepath.Join("..", name)
		out := filepath.Join(t.TempDir(), "provider.wasm")
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", out, "./"+path)
		cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		a, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(path, "pome", "provider.wasm"))
		if err != nil || !bytes.Equal(a, b) {
			t.Fatalf("rebuild %s with examples/accessprovider/build.sh", name)
		}
	}
}

func TestUncertainGrantIsObservedBeforeRetry(t *testing.T) {
	k := ACL().adapter
	g := Grant{"mamela-app-example@pve", "/pool/mamela-example"}
	raw, _ := json.Marshal(g)
	changes, err := k.Diff(kit.Desired{Resource: protocol.Resource{ID: "PoolAuditor web", Kind: k.kind, Name: "web", Spec: raw}})
	if err != nil {
		t.Fatal(err)
	}
	ch := changes[0]
	visible := false
	k.present = func(_ *kit.Client, got Grant) (bool, error) {
		if got != g {
			t.Fatal("read back a different target")
		}
		return visible, nil
	}
	if k.confirm(nil, ch, ch.Requests[0], nil) == nil {
		t.Fatal("assumed a write had taken effect")
	}
	visible = true
	if done, err := k.Done(nil, ch, ch.Requests[0]); err != nil || !done {
		t.Fatalf("retry would write again: %v", err)
	}
}
