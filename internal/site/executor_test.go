package site

import (
	"slices"
	"testing"
)

func TestExecutorRoutes(t *testing.T) {
	ssh := Executor{Node: "web", Kind: "ssh", User: "admin", Host: "web.example.invalid", IdentityFile: "/keys/id", KnownHostsFile: "/keys/hosts"}
	local := Executor{Node: "host", Kind: "local"}
	s := &Site{ControlPlane: ControlPlane{URL: "https://localhost:8443"}, Executors: []Executor{ssh, local}}
	if err := s.validateExecutors(); err != nil {
		t.Fatal(err)
	}
	digest := s.BindingDigest("demo")
	slices.Reverse(s.Executors)
	if digest == "" || s.BindingDigest("demo") != digest || s.Route("other").Kind != "mamelet" {
		t.Fatal("unstable dispatch")
	}
	s.Executors[1].Port = 2200
	if s.CheckResolved("demo", nil, digest) == nil {
		t.Fatal("reused plan with changed route")
	}
	for _, modify := range []func(*Executor){
		func(e *Executor) { e.Node = local.Node },
		func(e *Executor) { e.Host = "-proxycommand" },
		func(e *Executor) { e.User = "root@elsewhere" },
		func(e *Executor) { e.IdentityFile = "/tmp/%h" },
		func(e *Executor) { e.KnownHostsFile = "/dev/null" },
		func(e *Executor) { e.KnownHostsFile = "/keys/a b" },
		func(e *Executor) { e.Kind = "local" },
		func(e *Executor) { e.Port = -1 },
	} {
		e := ssh
		modify(&e)
		s.Executors = []Executor{e, local}
		if s.validateExecutors() == nil {
			t.Fatal(e)
		}
	}
}
