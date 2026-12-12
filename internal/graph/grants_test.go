package graph

import (
	"errors"
	"strings"
	"testing"
)

// What main gave a role Pome (nodes.Nodes, ADR 0022) bounds what was declared through it: the graph
// records the grant, and every resource declared through it is checked against it, whatever the
// Pome that wrote the graph did. The grant is not part of the canonical form: the same resources
// opened another way are the same graph.
func TestGrants(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	k3s := func(node string) string {
		return `{"kind":"NodeK3s","name":"` + node + `/k3s","spec":{"node":"` + node + `","role":"server","sha256":"` + sha + `","version":"v1.37.2+k3s1"}}`
	}
	manifest := `{"kind":"NodeK3sManifest","name":"s1/manifest/x","spec":{"content":"kind: Namespace\n","name":"x","node":"s1"}}`
	doc := func(grants string, rs ...string) string {
		all := append([]string{machine("s1", dhcp), machine("s2", dhcp), machine("web", dhcp)}, rs...)
		g := ""
		if grants != "" {
			g = `,"grants":[` + grants + `]`
		}
		return `{"schema":"mamela-graph/v2","resources":[` + strings.Join(all, ",") + `]` + g + `}`
	}
	grant := func(nodes, kinds, resources string) string {
		return `{"kinds":[` + kinds + `],"nodes":[` + nodes + `],"resources":[` + resources + `]}`
	}

	ok := doc(grant(`"s1","s2"`, `"NodeK3s","NodeK3sManifest"`, `"NodeK3s s1/k3s","NodeK3s s2/k3s","NodeK3sManifest s1/manifest/x"`),
		k3s("s1"), k3s("s2"), manifest, k3s("web"))
	g, err := Decode([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Grants) != 1 || g.Grants[0].String() != "NodeK3s, NodeK3sManifest on s1, s2" || len(g.Grants[0].Resources) != 3 {
		t.Fatalf("grants: %+v", g.Grants)
	}
	without, err := Decode([]byte(doc("", k3s("s1"), k3s("s2"), manifest, k3s("web"))))
	if err != nil {
		t.Fatal(err)
	}
	if g.Digest() != without.Digest() || strings.Contains(string(g.Canonical()), "grants") {
		t.Errorf("the grant changes the canonical form: %s", g.Canonical())
	}
	back, err := Decode(g.Canonical())
	if err != nil || len(back.Grants) != 0 {
		t.Errorf("read back from the canonical form: %+v, %v", back, err)
	}
	// A grant through which nothing was declared, and a resource opened another way next to it.
	if _, err := Decode([]byte(doc(grant(`"s1"`, `"NodeK3s"`, ``), k3s("web")))); err != nil {
		t.Errorf("an unused grant: %v", err)
	}

	for name, tc := range map[string]struct {
		doc  string
		code Code
		says string
	}{
		"a kind not given": {doc(grant(`"s1"`, `"NodeK3s"`, `"NodeK3s s1/k3s","NodeK3sManifest s1/manifest/x"`), k3s("s1"), manifest),
			CodeOutsideGrant, "NodeK3sManifest s1/manifest/x was declared through what main gave (NodeK3s on s1), and its kind is not one of those"},
		"a node not given": {doc(grant(`"s1"`, `"NodeK3s"`, `"NodeK3s s1/k3s","NodeK3s s2/k3s"`), k3s("s1"), k3s("s2")),
			CodeOutsideGrant, "NodeK3s s2/k3s was declared through what main gave (NodeK3s on s1), on node s2, which is not one of those"},
		"a resource the graph does not have": {doc(grant(`"s1"`, `"NodeK3s"`, `"NodeK3s s1/k3s"`)),
			CodeOutsideGrant, "NodeK3s s1/k3s is recorded as declared through what main gave (NodeK3s on s1), but the graph has no such resource on a node"},
		"a provider's resource": {doc(grant(`"s1"`, `"NodeK3s"`, `"TestVM s1"`)),
			CodeOutsideGrant, "TestVM s1 is recorded as declared through what main gave"},
		"a machine's kind": {doc(grant(`"s1"`, `"NodePackage"`, ``)),
			CodeOutsideGrant, "main gives a role Pome NodePackage (nodes.Nodes), a kind a machine declares with its own effect"},
		"an unknown kind": {doc(grant(`"s1"`, `"NodeK3sExisitng"`, ``)),
			CodeUnknownKind, `main gives a role Pome the kind "NodeK3sExisitng" (nodes.Nodes), which is not a kind of a node extension this Mamela knows`},
		"a provider's kind": {doc(grant(`"s1"`, `"TestVM"`, ``)),
			CodeUnknownKind, `the kind "TestVM"`},
		"an undeclared node": {doc(grant(`"s3"`, `"NodeK3s"`, ``)),
			CodeDanglingNode, `main gives a role Pome node "s3" (nodes.Nodes), which is not declared in this graph`},
		"a grant without its resources": {doc(`{"kinds":["NodeK3s"],"nodes":["s1"]}`),
			CodeMissingField, `the grant has no "resources" member`},
		"a grant with another member": {doc(`{"kinds":["NodeK3s"],"nodes":["s1"],"resources":[],"by":"k3s"}`),
			CodeUnknownField, "by"},
		"a grant of numbers": {doc(`{"kinds":["NodeK3s"],"nodes":[1],"resources":[]}`),
			CodeWrongType, ""},
	} {
		_, err := Decode([]byte(tc.doc))
		var ge *Error
		if !errors.As(err, &ge) || !ge.Has(tc.code) || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: want %s saying %q, got %v", name, tc.code, tc.says, err)
		}
	}
}

// The core's kinds are a machine's own; a node extension's are not unless it says so.
func TestMachineKinds(t *testing.T) {
	for k, want := range map[Kind]bool{KindNodePackage: true, KindNodeService: true, KindNodeMamelet: true, "NodeK3s": false, "NodeK3sManifest": false, "TestVM": false} {
		if MachineKind(k) != want {
			t.Errorf("MachineKind(%s) = %t", k, !want)
		}
	}
}
