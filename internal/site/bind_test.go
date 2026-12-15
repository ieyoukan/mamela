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
	if err := s.Resolve("other", g); err != nil || g.Digest() != raw {
		t.Fatalf("unrelated binding: %v", err)
	}
	if err := s.Resolve("app", g); err != nil {
		t.Fatal(err)
	}
	digest := g.Digest()
	if digest == raw || string(g.Resources[0].Provided.Spec) != `{"mode":"live","profile":"lab-west"}` {
		t.Fatal(string(g.Canonical()))
	}
	if err := s.CheckResolved("app", g); err != nil {
		t.Fatal(err)
	}
	if err := s.Resolve("app", g); err == nil {
		t.Fatal("accepted literal instead of reference")
	}
	s.Declarations[0].Bind[0].Value = "new-location"
	if err := s.CheckResolved("app", g); err == nil || !strings.Contains(err.Error(), "0307") || strings.Contains(err.Error(), "new-location") || digest != g.Digest() {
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
