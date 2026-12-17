package main

import (
	"slices"
	"testing"

	"github.com/ieyoukan/mamela/internal/caps"
	"github.com/ieyoukan/mamela/provider/protocol"
)

func sample() (caps.Trace, inventory) {
	const id = "Guest web"
	const path = "/pool/app"
	need := protocol.Requirement{Provider: "proxmox", Support: protocol.Supported, TargetType: "proxmox-acl", Target: "/pool/{pool}", Capability: "VM.Audit", Grant: protocol.Once}
	op := func(name protocol.Op, permission string, explicit, removes bool) caps.OperationTrace {
		q := need
		q.Op, q.Resource, q.Target, q.Resolved, q.Capability = name, id, path, true, permission
		return caps.OperationTrace{Op: name, Support: protocol.Supported, Explicit: explicit, Removes: removes, Needs: []protocol.Requirement{q}}
	}
	t := caps.Trace{Schema: "mamela-capabilities/v1", Stack: "example/app", GraphDigest: "sha256:example", Observation: []protocol.Requirement{need},
		Resources: []caps.ResourceTrace{{ID: id, Provider: "proxmox", Operations: []caps.OperationTrace{
			op("reboot", "VM.PowerMgmt", true, false), op("remove", "VM.Allocate", true, true), op("resize", "VM.Config.CPU", false, false),
		}}}}
	i := inventory{Stack: t.Stack, Pool: "app", ImageStorage: "images", Effective: acl{path: {"VM.Config.CPU", "VM.Migrate"}}}
	return t, i
}

func TestExactPathReview(t *testing.T) {
	trace, inv := sample()
	r, err := compare(trace, inv)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/pool/app"
	if !slices.Equal(r.Missing[path], []string{"VM.Allocate", "VM.Audit"}) || !slices.Equal(r.Extra[path], []string{"VM.Migrate"}) || !slices.Equal(r.ExplicitOnly[path], []string{"VM.PowerMgmt"}) {
		t.Fatalf("review: %+v", r)
	}
}

func TestNoGuessingPermissions(t *testing.T) {
	for _, bad := range []func(*caps.Trace, *inventory){
		func(_ *caps.Trace, i *inventory) { i.Stack = "other" },
		func(_ *caps.Trace, i *inventory) { i.Pool = "*" },
		func(_ *caps.Trace, i *inventory) { i.Effective = acl{"/pool": {"VM.Audit"}} },
		func(_ *caps.Trace, i *inventory) { i.Effective["/pool/app"] = nil },
		func(t *caps.Trace, _ *inventory) { t.Observation[0].Target = "/pool/{unknown}" },
		func(t *caps.Trace, _ *inventory) { t.Observation[0].Conditions = []protocol.Condition{{Key: "extra"}} },
		func(t *caps.Trace, _ *inventory) { t.Resources[0].Operations[0].Needs[0].Resolved = false },
		func(t *caps.Trace, _ *inventory) { t.Resources[0].Operations[0].Needs[0].Resource = "Guest other" },
		func(t *caps.Trace, _ *inventory) { t.Resources[0].Operations[0].Needs[0].Capability = "VM.*" },
	} {
		trace, inv := sample()
		bad(&trace, &inv)
		if _, err := compare(trace, inv); err == nil {
			t.Fatal("incomplete or unsafe review accepted")
		}
	}
}
