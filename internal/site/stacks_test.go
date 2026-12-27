package site

import (
	"slices"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/graph"
)

func minimalSite() *Site {
	dhcp := true
	return &Site{
		Schema:  Schema,
		Guest:   GuestInit{User: "ubuntu"},
		Budget:  Budget{MaxVCPUPerVM: 2, MaxMemoryMiBPerVM: 1024, MaxDiskGiBPerVM: 10},
		Network: Network{DHCP: &dhcp},
	}
}

func TestDeclarationDirValidationAndStacks(t *testing.T) {
	req := graph.Requirements{{Provider: "example", Kind: "ExampleMachine", Names: []string{"web"}, Fields: []string{"profile"}}}
	s := minimalSite()
	s.Declarations = []Declaration{
		{Stack: "web", Dir: "stacks/web", Require: req},
		{Stack: "api", Dir: "stacks/api", Require: req},
		{Stack: "manual", Require: req},
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("valid site: %v", err)
	}
	got := s.Stacks()
	want := []StackEntry{{Stack: "api", Dir: "stacks/api"}, {Stack: "web", Dir: "stacks/web"}}
	if !slices.Equal(got, want) {
		t.Fatalf("Stacks() = %+v, want %+v", got, want)
	}

	for name, decls := range map[string][]Declaration{
		"absolute":  {{Stack: "a", Dir: "/etc/mamela", Require: req}},
		"escape":    {{Stack: "a", Dir: "../outside", Require: req}},
		"dot":       {{Stack: "a", Dir: ".", Require: req}},
		"backslash": {{Stack: "a", Dir: `a\b`, Require: req}},
		"unclean":   {{Stack: "a", Dir: "a/../b", Require: req}},
		"duplicate": {{Stack: "a", Dir: "same", Require: req}, {Stack: "b", Dir: "same", Require: req}},
	} {
		bad := minimalSite()
		bad.Declarations = decls
		if err := bad.Validate(); err == nil {
			t.Errorf("%s: expected validation error", name)
		} else if !strings.Contains(err.Error(), "dir") {
			t.Errorf("%s: error %q should mention dir", name, err.Error())
		}
	}
}
