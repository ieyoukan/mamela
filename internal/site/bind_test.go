package site

import (
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/graph"
)

func TestSiteBinding(t *testing.T) {
	b := Binding{Kind: "ExampleMachine", Name: "web", Field: "profile", Value: "lab-west"}
	r := graph.Requirement{Provider: "example", Kind: b.Kind, Names: []string{"web"}, Fields: []string{"profile", "mode"}}
	d := Declaration{Stack: "app", Require: graph.Requirements{r}, Bind: []Binding{b}}
	if err := d.validateBindings(); err != nil {
		t.Fatal(err)
	}
	s := &Site{Declarations: []Declaration{d}}
	g, err := graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[{"kind":"ExampleMachine","name":"web","provider":"example","spec":{"profile":"site:web.profile","mode":"live"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	raw := g.Digest()
	if err := s.Resolve("other", g); err == nil || !strings.Contains(err.Error(), "0307") || g.Digest() != raw {
		t.Fatalf("unrelated binding: %v", err)
	}
	if err := s.Resolve("app", g); err != nil {
		t.Fatal(err)
	}
	digest := g.Digest()
	bindingDigest := s.BindingDigest("app")
	if digest == raw || string(g.Resources[0].Provided.Spec) != `{"mode":"live","profile":"lab-west"}` {
		t.Fatal(string(g.Canonical()))
	}
	if err := s.CheckResolved("app", g, bindingDigest); err != nil {
		t.Fatal(err)
	}
	if err := s.Resolve("app", g); err == nil {
		t.Fatal("accepted literal instead of reference")
	}
	s.Declarations[0].Bind[0].Value = "new-location"
	if err := s.CheckResolved("app", g, bindingDigest); err == nil || !strings.Contains(err.Error(), "0307") || strings.Contains(err.Error(), "new-location") || digest != g.Digest() {
		t.Fatalf("stale revision: %v", err)
	}
}

func TestBadBindings(t *testing.T) {
	b := Binding{"ExampleMachine", "web", "profile", "lab"}
	r := graph.Requirement{Kind: b.Kind, Names: []string{b.Name}, Fields: []string{b.Field}}
	for _, list := range [][]Binding{{b, b}, {{b.Kind, "db", b.Field, b.Value}}, {{b.Kind, b.Name, "other", b.Value}}, {{b.Kind, b.Name, b.Field, "\n"}}, {{b.Kind, b.Name, b.Field, "site:other.profile"}}} {
		if err := (Declaration{Require: graph.Requirements{r}, Bind: list}).validateBindings(); err == nil {
			t.Errorf("accepted %+v", list)
		}
	}
}

// An unconfigured site must not pass self-references to a provider that
// accepts arbitrary strings. Unrelated strings retain their literal meaning.
func TestUnboundReferences(t *testing.T) {
	var s *Site
	g, err := graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[{"kind":"ExampleMachine","name":"web","provider":"example","spec":{"z":"site:web.z","a":"site:web.a"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{s.Resolve("app", g), s.CheckResolved("app", g, "")} {
		if err == nil || !strings.Contains(err.Error(), "MAM-SITE-0307") || !strings.Contains(err.Error(), "spec.a") {
			t.Fatalf("expected the first unbound field: %v", err)
		}
	}

	g, err = graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[{"kind":"ExampleMachine","name":"web","provider":"example","spec":{"profile":"site:db.profile","other":"site:web.profile","text":"prefix site:web.text","nested":{"key":"site:web.key"}}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	before := g.Digest()
	if err := s.Resolve("app", g); err != nil || g.Digest() != before {
		t.Fatalf("unrelated literals: %v", err)
	}
}

func TestBindingDigestAndPartialResolution(t *testing.T) {
	a := Binding{"ExampleMachine", "web", "profile", "west"}
	b := Binding{"ExampleMachine", "web", "mode", "on"}
	r := graph.Requirement{Provider: "example", Kind: a.Kind, Names: []string{a.Name}, Fields: []string{a.Field, b.Field}}
	s := &Site{Declarations: []Declaration{{Stack: "app", Require: graph.Requirements{r}, Bind: []Binding{a}}}}
	d := &s.Declarations[0]
	g, err := graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[{"kind":"ExampleMachine","name":"web","provider":"example","spec":{"profile":"site:web.profile","mode":"site:web.mode"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	before := g.Digest()
	if err := s.Resolve("app", g); err == nil || !strings.Contains(err.Error(), "spec.mode") || before != g.Digest() {
		t.Fatalf("partially resolved graph: %v", err)
	}
	d.Bind = []Binding{a, b}
	if err := s.Resolve("app", g); err != nil {
		t.Fatal(err)
	}
	approved := s.BindingDigest("app")
	if approved == "" || s.BindingDigest("other") != "" {
		t.Fatal("digest must cover only the bound stack")
	}
	d.Bind = []Binding{b, a}
	if err := s.CheckResolved("app", g, approved); err != nil {
		t.Fatalf("reordering bindings: %v", err)
	}
	if err := s.CheckResolved("app", g, ""); err == nil {
		t.Fatal("accepted a plan made without bindings")
	}
	for _, bindings := range [][]Binding{{a}, nil} {
		d.Bind = bindings
		if err := s.CheckResolved("app", g, approved); err == nil || !strings.Contains(err.Error(), "0307") {
			t.Fatalf("accepted removed binding: %v", err)
		}
	}
}
