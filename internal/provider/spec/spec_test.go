package spec

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/provider/spec/spectest"
	"github.com/ieyoukan/mamela/provider/protocol"
)

func manifest() Manifest {
	return Manifest{Schema: Schema, Provider: "test", Version: "1.0.0",
		Observe: []Need{{Capability: "list", Target: Target{Type: "acl", Ref: "pool"}, Always: true}},
		Kinds: []Kind{{Kind: graph.KindNodePackage, Operations: []Operation{
			{Op: policy.OpInstallPackage, Support: Supported, Needs: []Need{
				{Capability: "apt.install", Target: Target{Type: "node", Ref: "{node}"}, Object: "{package}", Always: true},
				{Capability: "mirror.read", Target: Target{Type: "acl", Ref: "mirror"}},
			}},
		}}}}
}

type sites map[string]string

func (s sites) ResolveTarget(provider string, t Target) (string, bool) {
	v, ok := s[t.Ref]
	return v, ok
}

func TestCheckRejectsInconsistentManifests(t *testing.T) {
	for name, edit := range map[string]func(*Manifest){
		"no version":             func(m *Manifest) { m.Version = "" },
		"other schema":           func(m *Manifest) { m.Schema = "mamela-provider/v0" },
		"twice":                  func(m *Manifest) { m.Kinds[0].Operations = append(m.Kinds[0].Operations, m.Kinds[0].Operations[0]) },
		"unsupported with needs": func(m *Manifest) { m.Kinds[0].Operations[0].Support, m.Kinds[0].Operations[0].Why = Unsupported, "x" },
		"unknown support":        func(m *Manifest) { m.Kinds[0].Operations[0].Support = "maybe" },
		"need without target":    func(m *Manifest) { m.Kinds[0].Operations[0].Needs[0].Target = Target{} },
		"supported with why":     func(m *Manifest) { m.Kinds[0].Operations[0].Why = "because" },
	} {
		m := manifest()
		edit(&m)
		if m.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := manifest().Check(); err != nil {
		t.Fatal(err)
	}
	other := manifest()
	other.Provider = "other"
	if err := (Providers{manifest(), other}).Check(); err == nil || !strings.Contains(err.Error(), "both test and other") {
		t.Errorf("a kind with two providers: %v", err)
	}
}

func TestAnalyzeResolvesEachResource(t *testing.T) {
	g, err := graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[
{"kind":"TestVM","name":"a","provider":"vms","spec":{"cpu":1}},
{"kind":"TestVM","name":"b","provider":"vms","spec":{"cpu":1}},
{"kind":"NodePackage","name":"a/nginx","spec":{"node":"a","package":"nginx","state":"Present"}},
{"kind":"NodePackage","name":"b/curl","spec":{"node":"b","package":"curl","state":"Present"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	ps := Providers{manifest()}
	reqs := ps.Analyze(g, sites{"pool": "/pool/lab"})
	got := map[string]Requirement{}
	for _, q := range reqs {
		got[q.Resource+" "+q.Capability] = q
	}
	for _, want := range []Requirement{
		{Resource: "NodePackage a/nginx", Capability: "apt.install", Target: "a", Object: "nginx", Resolved: true, Always: true},
		{Resource: "NodePackage b/curl", Capability: "apt.install", Target: "b", Object: "curl", Resolved: true, Always: true},
		{Resource: "NodePackage b/curl", Capability: "mirror.read", Target: "<mirror>"}, // the site does not know it
	} {
		q := got[want.Resource+" "+want.Capability]
		if q.Target != want.Target || q.Object != want.Object || q.Resolved != want.Resolved || q.Always != want.Always ||
			q.Op != policy.OpInstallPackage || q.Provider != "test" {
			t.Errorf("%s %s: %+v", want.Resource, want.Capability, q)
		}
	}
	// The machines' provider is not among these: said so, once per machine.
	for _, id := range []string{"TestVM a", "TestVM b"} {
		if q := got[id+" "]; q.Support != Unsupported || !strings.Contains(q.Why, "no provider") {
			t.Errorf("%s: %+v", id, q)
		}
	}
	if obs := ps.Observation(sites{"pool": "/pool/lab"}); len(obs) != 1 || obs[0].Target != "/pool/lab" || !obs[0].Resolved {
		t.Errorf("observation: %+v", obs)
	}
	if q := ps.OperationRequirements(g.Resources[2], policy.OpEnableService, nil); len(q) != 1 || q[0].Support != Unsupported {
		t.Errorf("an operation the provider does not declare: %+v", q)
	}
}

// NodeOf and the template fields know every kind that lives on a node. A kind that is added to the
// graph and left out here fails this test (audit B17: NodeK3sManifest was left out of fields).
func TestEveryNodeKindIsOnItsNode(t *testing.T) {
	for _, r := range spectest.NodeResources(t) {
		if got := NodeOf(r); got != spectest.Node {
			t.Errorf("NodeOf(%s) = %q, want %q", r.Kind, got, spectest.Node)
		}
		if got := fields(r)["node"]; got != spectest.Node {
			t.Errorf("a template over a %s gets node %q, want %q", r.Kind, got, spectest.Node)
		}
	}
	if got := NodeOf(graph.Resource{Kind: "KVItem", Name: "web", Provided: &graph.ProvidedSpec{Provider: "kv"}}); got != "" {
		t.Errorf("a provider's own resource is on node %q", got)
	}
}

// What a template says of a manifest is the manifest's name.
func TestFieldsOfAManifestNameTheManifest(t *testing.T) {
	g, err := graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[{"kind":"TestVM","name":"app","provider":"test","spec":{}},` +
		`{"kind":"NodeK3s","name":"app/k3s","spec":{"node":"app","role":"server","sha256":"` + strings.Repeat("ab", 32) + `","version":"v1.37.2+k3s1"}},` +
		`{"kind":"NodeK3sManifest","name":"app/manifest/argocd","spec":{"node":"app","name":"argocd","content":"kind: Namespace\n"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	r := g.Sorted()[1]
	if f := fields(r); f["node"] != "app" || f["name"] != "argocd" {
		t.Fatalf("fields %v", f)
	}
}

// guests is a provider of adopted guests that manage only what their declaration gives, written with
// ADR 0021's when and cases.
func guests() Manifest {
	pool := func(capability string, when ...protocol.SpecTest) Need {
		return Need{Capability: capability, Always: true, When: when, Target: Target{Type: "acl", Ref: "/pool/{pool}",
			Cases: []protocol.TargetCase{{When: []protocol.SpecTest{{Field: "named", OneOf: []string{"true"}}}, Ref: "/vms/{vmid}"}}}}
	}
	return Manifest{Schema: Schema, Provider: "guests", Version: "1", Kinds: []Kind{{Kind: "Guest",
		Spec: []protocol.Field{{Name: "pool", Type: "string"}, {Name: "vmid", Type: "int"}, {Name: "named", Type: "bool", Optional: true},
			{Name: "cores", Type: "int", Optional: true}, {Name: "power", Type: "string", Optional: true}},
		Operations: []Operation{
			{Op: "configure", Support: Supported, Needs: []Need{pool("Config.Options"), pool("Config.CPU", protocol.SpecTest{Field: "cores"})}},
			{Op: "start", Support: Supported, When: []protocol.SpecTest{{Field: "power", OneOf: []string{"running"}}}, Needs: []Need{pool("PowerMgmt")}},
			{Op: "shrink", Support: Unsupported, Why: "never"},
		}}}}
}

// What a resource can lead to, and where its provider needs what, follow its declaration (ADR 0021):
// a guest that manages nothing is configured (its tag) and never started, a named one's permissions
// are on its own place; a provider that says nothing of it lists everything, at its widest.
func TestAnalyzeNarrowsByWhenAndCases(t *testing.T) {
	g, err := graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[
{"kind":"Guest","name":"bare","provider":"guests","spec":{"pool":"lab","vmid":7001}},
{"kind":"Guest","name":"named","provider":"guests","spec":{"pool":"lab","vmid":201,"named":true,"cores":4,"power":"running"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	lines := func(ps Providers) []string {
		var out []string
		for _, q := range ps.Analyze(g, nil) {
			if q.Support == Supported {
				out = append(out, fmt.Sprintf("%s %s %s on %s", q.Resource, q.Op, q.Capability, q.Target))
			} else {
				out = append(out, fmt.Sprintf("%s %s not carried out", q.Resource, q.Op))
			}
		}
		return out
	}
	want := []string{
		"Guest bare configure Config.Options on /pool/lab",
		"Guest bare shrink not carried out",
		"Guest named configure Config.Options on /vms/201",
		"Guest named configure Config.CPU on /vms/201",
		"Guest named start PowerMgmt on /vms/201",
		"Guest named shrink not carried out",
	}
	if got := lines(Providers{guests()}); !slices.Equal(got, want) {
		t.Errorf("narrowed:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The same manifest without what ADR 0021 added (an older provider): every operation, at the pool.
	wide := []string{
		"Guest bare configure Config.Options on /pool/lab",
		"Guest bare configure Config.CPU on /pool/lab",
		"Guest bare start PowerMgmt on /pool/lab",
		"Guest bare shrink not carried out",
		"Guest named configure Config.Options on /pool/lab",
		"Guest named configure Config.CPU on /pool/lab",
		"Guest named start PowerMgmt on /pool/lab",
		"Guest named shrink not carried out",
	}
	if got := lines(Providers{guests().WithoutWhen()}); !slices.Equal(got, wide) {
		t.Errorf("without when:\n%s", strings.Join(got, "\n"))
	}
	// A kind that does not declare its spec cannot narrow: the same as without when.
	bare := guests()
	bare.Kinds[0].Spec = nil
	if got := lines(Providers{bare}); !slices.Equal(got, wide) {
		t.Errorf("a kind without a spec:\n%s", strings.Join(got, "\n"))
	}
	// What a plan uses of an operation follows the same declaration.
	if qs := (Providers{guests()}).OperationRequirements(g.Resources[0], "configure", nil); len(qs) != 1 || qs[0].Capability != "Config.Options" {
		t.Errorf("a planned configure of a guest that manages nothing: %+v", qs)
	}
}
