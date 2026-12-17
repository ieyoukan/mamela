package linux

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/policy"
	"github.com/ieyoukan/mamela/internal/provider/node"
	"github.com/ieyoukan/mamela/internal/reconcile"
)

func upgradesRes(spec string) string {
	return `{"kind":"NodeAptUpgrades","name":"web/apt-upgrades","spec":` + spec + `}`
}

var securityUpgrades = upgradesRes(`{"node":"web","origins":["Debian-Security:"]}`)

// The origins are a set: their order is not the graph's. The kind sorts after NodeFile.
func TestAptUpgradesCanonicalForm(t *testing.T) {
	a, err := decodeGraph(upgradesRes(`{"node":"web","origins":["Debian-Security:","Debian:"]}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := decodeGraph(upgradesRes(`{"node":"web","origins":["Debian:","Debian-Security:"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if a.Digest() != b.Digest() {
		t.Errorf("the order of the origins makes another graph:\n%s\n%s", a.Canonical(), b.Canonical())
	}
	want := `{"kind":"NodeAptUpgrades","name":"web/apt-upgrades","spec":{"node":"web","origins":["Debian-Security:","Debian:"]}}`
	if !strings.Contains(string(a.Canonical()), want) {
		t.Errorf("canonical %s", a.Canonical())
	}
	g, err := decodeGraph(securityUpgrades, fileRes("web/file/etc/motd", `{"node":"web","path":"/etc/motd","content":"hi\n"}`))
	if err != nil {
		t.Fatal(err)
	}
	if s := g.Sorted(); s[1].Kind != KindFile || s[2].Kind != KindAptUpgrades {
		t.Errorf("order %v", s)
	}
	if d, _ := graph.KindOf(KindAptUpgrades); d.Order != 10 {
		t.Errorf("NodeAptUpgrades is at %d", d.Order)
	}
}

func TestAptUpgradesRejections(t *testing.T) {
	for _, c := range []struct {
		name, res string
		code      graph.Code
		says      string
	}{
		{"no origins member", upgradesRes(`{"node":"web"}`), graph.CodeMissingField, "origins"},
		{"no origin", upgradesRes(`{"node":"web","origins":[]}`), graph.CodeInvalidValue, "there is no origin"},
		{"empty origin", upgradesRes(`{"node":"web","origins":[""]}`), graph.CodeInvalidValue, "not an APT origin"},
		// A beginning shorter than the label and its ":" would take any label that starts so.
		{"no label", upgradesRes(`{"node":"web","origins":["Debian"]}`), graph.CodeInvalidValue, "not an APT origin"},
		{"just a colon", upgradesRes(`{"node":"web","origins":[":13/stable"]}`), graph.CodeInvalidValue, "not an APT origin"},
		{"newline", upgradesRes(`{"node":"web","origins":["Debian:\nx"]}`), graph.CodeInvalidValue, "not an APT origin"},
		{"space after the colon", upgradesRes(`{"node":"web","origins":["Debian: 13"]}`), graph.CodeInvalidValue, "not an APT origin"},
		{"twice", upgradesRes(`{"node":"web","origins":["Debian:","Debian:"]}`), graph.CodeInvalidValue, "named twice"},
		{"nine", upgradesRes(`{"node":"web","origins":["a:","b:","c:","d:","e:","f:","g:","h:","i:"]}`), graph.CodeInvalidValue, "at most 8"},
		{"unknown member", upgradesRes(`{"node":"web","origins":["Debian:"],"all":true}`), graph.CodeUnknownField, "all"},
		{"name", `{"kind":"NodeAptUpgrades","name":"web/upgrades","spec":{"node":"web","origins":["Debian:"]}}`, graph.CodeNameMismatch, `"web/apt-upgrades"`},
		{"node", `{"kind":"NodeAptUpgrades","name":"db/apt-upgrades","spec":{"node":"db","origins":["Debian:"]}}`, graph.CodeDanglingNode, "db"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := decodeGraph(c.res)
			var ge *graph.Error
			if !errors.As(err, &ge) {
				t.Fatalf("accepted (%v)", err)
			}
			for _, p := range ge.Problems {
				if p.Code == c.code && strings.Contains(p.Path+" "+p.Message+" "+p.Hint, c.says) {
					return
				}
			}
			t.Errorf("no %s saying %q in %v", c.code, c.says, err)
		})
	}
	// One a node: the name is the node's.
	if _, err := decodeGraph(securityUpgrades, upgradesRes(`{"node":"web","origins":["Debian:"]}`)); err == nil {
		t.Error("two upgrades of one node")
	}
	for _, ok := range []string{"Debian-Security:", "Debian-Security:13/stable-security", "Debian:13.6/stable", "Ubuntu:24.04/noble-security", "Docker CE:noble"} {
		if !ValidAptOrigin(ok) {
			t.Errorf("%q refused", ok)
		}
	}
}

// What Mamela's Pome writes (pome/mamela/test/graph_test.emel) is the canonical form, byte for byte.
func TestAptUpgradesFromThePome(t *testing.T) {
	pome := `{"kind":"NodeAptUpgrades","name":"web/apt-upgrades","spec":{"node":"web","origins":["Debian-Security:","Debian:"]}}`
	g, err := decodeGraph(pome)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(g.Canonical()), pome) {
		t.Errorf("%s is not canonical: %s", pome, g.Canonical())
	}
}

// What mamelet refuses of an approved upgrade in its revision.
func TestAptUpgradeChecks(t *testing.T) {
	good := AptUpgrade{Origins: []string{"Debian-Security:"}, Packages: []string{"bind9-libs=1:9.20.15-1~deb13u1"}, ChangeSet: "sha256:" + sumA,
		Grant: noderev.Once{Operation: opA, Attempt: 1, Action: ActionUpgradePackages}}
	if err := checkAptUpgrade(good); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]func(u *AptUpgrade){
		"another action":   func(u *AptUpgrade) { u.Grant.Action = ActionWrite },
		"no packages":      func(u *AptUpgrade) { u.Packages = nil },
		"no version":       func(u *AptUpgrade) { u.Packages = []string{"bind9-libs"} },
		"an option":        func(u *AptUpgrade) { u.Packages = []string{"-oDebug::X=1=1"} },
		"a space":          func(u *AptUpgrade) { u.Packages = []string{"bind9-libs=1 2"} },
		"twice":            func(u *AptUpgrade) { u.Packages = []string{"a1=1", "a1=2"} },
		"no change set":    func(u *AptUpgrade) { u.ChangeSet = sumA },
		"no origin":        func(u *AptUpgrade) { u.Origins = nil },
		"an origin refuse": func(u *AptUpgrade) { u.Origins = []string{"D"} },
	} {
		u := good
		u.Packages = slices.Clone(good.Packages)
		f(&u)
		if err := checkAptUpgrade(u); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A valid-looking digest on a different list must never reach approval.
func TestUpgradesBlockAnInconsistentReport(t *testing.T) {
	g, err := decodeGraph(securityUpgrades)
	if err != nil {
		t.Fatal(err)
	}
	for _, tamper := range []func(*AptUpgradeSet){
		func(s *AptUpgradeSet) { s.Changes[0].Version = "999" },
		func(s *AptUpgradeSet) { s.Changes = nil },
		func(s *AptUpgradeSet) { s.Digest = "" },
	} {
		set := pendingSet()
		tamper(&set)
		st := AptUpgradesState{ListsAt: gt0, Sets: []AptUpgradeSet{set}}
		w := world{mamelet: Release, accepts: Version, observed: &Observed{AptUpgrades: &st}}
		c := findChange(t, plan.Build(g, w.snapshot(g), policy.Default), "NodeAptUpgrades web/apt-upgrades")
		if c.Status != plan.StatusBlocked || c.Note == nil || c.Note.Code != codeUpgradesUnobserved || len(c.Operations) != 0 {
			t.Fatalf("inconsistent upgrade report: %+v", c)
		}
	}
}

// An unchanged digest in the stored report is insufficient if its lines
// no longer describe the change set the approved plan showed.
func TestUpgradeGrantChecksTheApprovedChanges(t *testing.T) {
	g, err := decodeGraph(securityUpgrades)
	if err != nil {
		t.Fatal(err)
	}
	st := AptUpgradesState{ListsAt: gt0, Sets: []AptUpgradeSet{pendingSet()}}
	w := world{mamelet: Release, accepts: Version, observed: &Observed{AptUpgrades: &st}}
	snap := w.snapshot(g)
	pol := policy.Default
	pol.AllowedAptOrigins = []string{"Debian-Security:", "Debian:"}
	c := findChange(t, plan.Build(g, snap, pol), "NodeAptUpgrades web/apt-upgrades")
	if c.Status != plan.StatusChange || c.Verdict != policy.ApprovalRequired {
		t.Fatalf("expected an approvable change, got %+v", c)
	}
	q := node.GrantRequest{Step: reconcile.Step{Op: OpUpgradePackages, Resource: g.Resources[1], Approved: c}, Observed: snap}
	if grant, ok, err := grantUpgradePackages(t.Context(), q); err != nil || !ok || grant.Put == nil {
		t.Fatalf("unchanged report: ok=%v, err=%v", ok, err)
	}
	st.Sets[0].Changes[0].From = "999"
	q.Observed = w.snapshot(g)
	if grant, _, err := grantUpgradePackages(t.Context(), q); err == nil || grant.Put != nil {
		t.Fatalf("granted an upgrade after the reported changes were altered: %v", err)
	}
}
