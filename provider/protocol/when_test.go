package protocol

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"
	"testing"
)

// guestKind is a kind like an adopted guest that manages only what its declaration gives (ADR 0021):
// start only when declared running, the CPU permission only when the cores are managed, and the
// guest's own place instead of the pool's when it is named outside the pool.
func guestKind() Kind {
	atPool := func(capability string, when ...SpecTest) Need {
		return Need{Capability: capability, Always: true, When: when, Target: Target{Type: "acl", Ref: "/pool/{pool}",
			Cases: []TargetCase{{When: []SpecTest{{Field: "named", OneOf: []string{"true"}}}, Ref: "/vms/{vmid}"}}}}
	}
	return Kind{Kind: "Guest",
		Spec: []Field{{Name: "pool", Type: FieldString}, {Name: "vmid", Type: FieldInt}, {Name: "named", Type: FieldBool, Optional: true},
			{Name: "cores", Type: FieldInt, Optional: true}, {Name: "power", Type: FieldString, Optional: true}},
		Operations: []Operation{
			{Op: "configure", Support: Supported, Needs: []Need{atPool("Config.Options"), atPool("Config.CPU", SpecTest{Field: "cores"})}},
			{Op: "start", Support: Supported, When: []SpecTest{{Field: "power", OneOf: []string{"running"}}}, Needs: []Need{atPool("PowerMgmt")}},
			{Op: "delete", Support: Supported, Explicit: true, When: []SpecTest{{Field: "named", OneOf: []string{"false", "null"}}}},
		}}
}

func TestSpecTestPasses(t *testing.T) {
	members := SpecMembers(jsontext.Value(`{"cores":4,"power":"running","named":true,"nothing":null,"list":[1, 2]}`))
	for _, c := range []struct {
		test SpecTest
		want bool
	}{
		{SpecTest{Field: "cores"}, true},
		{SpecTest{Field: "memory"}, false},  // not there
		{SpecTest{Field: "nothing"}, false}, // null
		{SpecTest{Field: "cores", OneOf: []string{"4"}}, true},
		{SpecTest{Field: "cores", OneOf: []string{"3", "5"}}, false},
		{SpecTest{Field: "power", OneOf: []string{"running"}}, true}, // a string's text, without quotes
		{SpecTest{Field: "power", OneOf: []string{`"running"`}}, false},
		{SpecTest{Field: "named", OneOf: []string{"true"}}, true},
		{SpecTest{Field: "memory", OneOf: []string{"null"}}, true},
		{SpecTest{Field: "nothing", OneOf: []string{"null"}}, true},
		{SpecTest{Field: "list", OneOf: []string{"[1,2]"}}, true}, // compact JSON
	} {
		if got := c.test.Passes(members); got != c.want {
			t.Errorf("%+v: %v, want %v", c.test, got, c.want)
		}
	}
}

func TestReachesNarrowsByTheDeclaredSpec(t *testing.T) {
	k := guestKind()
	ops := map[Op]Operation{}
	for _, o := range k.Operations {
		ops[o.Op] = o
	}
	for _, c := range []struct {
		spec string
		op   Op
		want bool
	}{
		{`{"pool":"lab","vmid":150}`, "start", false}, // manages nothing: never started
		{`{"pool":"lab","vmid":150,"power":"stopped"}`, "start", false},
		{`{"pool":"lab","vmid":150,"power":"running"}`, "start", true},
		{`{"pool":"lab","vmid":150}`, "configure", true}, // no when: always
		{`{"pool":"lab","vmid":150}`, "delete", true},
		{`{"pool":"lab","vmid":150,"named":false}`, "delete", true},
		{`{"pool":"lab","vmid":150,"named":true}`, "delete", false},
		// What Mamela cannot tell is not narrowed.
		{`[1]`, "start", true},
		{`not json`, "start", true},
	} {
		if got := k.Reaches(ops[c.op], jsontext.Value(c.spec)); got != c.want {
			t.Errorf("%s with %s: %v, want %v", c.op, c.spec, got, c.want)
		}
	}
	// A kind that does not declare its spec cannot decide a test: every operation is reached.
	bare := k
	bare.Spec = nil
	if !bare.Reaches(ops["start"], jsontext.Value(`{}`)) {
		t.Error("a kind without a spec narrowed an operation")
	}
	// A test of a field the kind does not declare is not decided either.
	odd := ops["start"]
	odd.When = []SpecTest{{Field: "powr", OneOf: []string{"running"}}}
	if !k.Reaches(odd, jsontext.Value(`{}`)) {
		t.Error("a test of an undeclared field narrowed an operation")
	}
}

func TestNeedsAndTargetsByTheDeclaredSpec(t *testing.T) {
	k := guestKind()
	configure := k.Operations[0]
	cpu := configure.Needs[1]
	if k.Uses(cpu, jsontext.Value(`{"pool":"lab","vmid":150}`)) {
		t.Error("the CPU permission is used for a guest whose cores are not managed")
	}
	if !k.Uses(cpu, jsontext.Value(`{"pool":"lab","vmid":150,"cores":2}`)) {
		t.Error("the CPU permission is not used for a guest whose cores are managed")
	}
	for spec, want := range map[string]string{
		`{"pool":"lab","vmid":150}`:               "/pool/{pool}",
		`{"pool":"lab","vmid":150,"named":false}`: "/pool/{pool}",
		`{"pool":"lab","vmid":150,"named":true}`:  "/vms/{vmid}",
		`"not an object"`:                         "/pool/{pool}", // unknown: the widest place
	} {
		if got := k.TargetRef(cpu.Target, jsontext.Value(spec)); got != want {
			t.Errorf("%s: %s, want %s", spec, got, want)
		}
	}
	bare := k
	bare.Spec = nil
	if got := bare.TargetRef(cpu.Target, jsontext.Value(`{"named":true}`)); got != "/pool/{pool}" {
		t.Errorf("a kind without a spec took a case: %s", got)
	}
}

func TestCheckRefusesWhenItCannotDecide(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(*Manifest)
		want string
	}{
		"no spec":            {func(m *Manifest) { m.Kinds[0].Spec = nil }, "declare its spec"},
		"unknown field":      {func(m *Manifest) { m.Kinds[0].Operations[1].When[0].Field = "powr" }, `"powr", which is not a field`},
		"need unknown field": {func(m *Manifest) { m.Kinds[0].Operations[0].Needs[1].When[0].Field = "cpus" }, `"cpus"`},
		"case unknown field": {func(m *Manifest) { m.Kinds[0].Operations[0].Needs[0].Target.Cases[0].When[0].Field = "nameed" }, `"nameed"`},
		"case without ref":   {func(m *Manifest) { m.Kinds[0].Operations[0].Needs[0].Target.Cases[0].Ref = "" }, "has a when and a ref"},
		"case without when":  {func(m *Manifest) { m.Kinds[0].Operations[0].Needs[0].Target.Cases[0].When = nil }, "has a when and a ref"},
		"unsupported with when": {func(m *Manifest) {
			m.Kinds[0].Operations = append(m.Kinds[0].Operations, Operation{Op: "shrink", Support: Unsupported, Why: "never",
				When: []SpecTest{{Field: "cores"}}})
		}, "has no when"},
		"observing with when": {func(m *Manifest) {
			m.Observe = []Need{{Capability: "Audit", Target: Target{Type: "acl", Ref: "/"}, When: []SpecTest{{Field: "cores"}}}}
		}, "observing needs Audit"},
	} {
		m := Manifest{Schema: Schema, Provider: "p", Version: "1", Kinds: []Kind{guestKind()}}
		if err := m.Check(); err != nil {
			t.Fatal(err)
		}
		c.edit(&m)
		if err := m.Check(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// A host that does not say it reads when is given the manifest without it (ADR 0021): it lists
// every operation, as before, and reads no member it does not know.
func TestWithoutWhen(t *testing.T) {
	m := Manifest{Schema: Schema, Provider: "p", Version: "1", Kinds: []Kind{guestKind()}}
	old := m.WithoutWhen()
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{`"when"`, `"cases"`} {
		if strings.Contains(string(data), member) {
			t.Errorf("the manifest for an older host has %s: %s", member, data)
		}
	}
	// The original is untouched.
	if len(m.Kinds[0].Operations[1].When) == 0 || len(m.Kinds[0].Operations[0].Needs[0].Target.Cases) == 0 {
		t.Error("WithoutWhen changed the manifest it was given")
	}
}

func TestFillInFieldOrder(t *testing.T) {
	q := Requirement{Conditions: []Condition{{Values: []string{"path/{a}/{b}", "{b}"}}}}
	q.Fill(map[string][]string{"a": {"{b}"}, "b": {"web", "db"}})
	if got := strings.Join(q.Conditions[0].Values, ","); got != "path/web/web,web,db" {
		t.Fatal(got)
	}
}
