package mamelet

import (
	"context"
	"testing"

	"github.com/ieyoukan/mamela/internal/noderev"
)

func TestDispatchScopeAndReplay(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.os.services["nginx.service"] = &fakeService{exists: true}
	svc := noderev.Service{Name: "nginx.service", Enabled: true, Running: true, Repair: []string{noderev.ActionStart}, Once: []noderev.Once{{Operation: op1, Attempt: 1, Action: noderev.ActionEnable}}}
	e.publish(1, nil, []noderev.Service{svc})
	d := noderev.Dispatch{Node: "web", VMID: 7001, Registration: "registration", Serial: 1}
	run := func(d noderev.Dispatch, wantError bool) noderev.Report {
		t.Helper()
		r, err := e.a.Once(ctx, d, "registration")
		if (err != nil) != wantError {
			t.Fatalf("dispatch %+v: %v", d, err)
		}
		return r
	}
	run(d, true)
	e.a.Config.OnDemand = true
	if _, err := e.a.Round(ctx); err == nil {
		t.Fatal("accepted daemon round")
	}
	if r := run(d, false); len(r.Services) != 1 || len(r.Results) > 0 {
		t.Fatal(r)
	}
	d.Operation, d.Attempt = op1, 1
	for _, modify := range []func(*noderev.Dispatch){
		func(x *noderev.Dispatch) { x.Registration = "new" },
		func(x *noderev.Dispatch) { x.VMID++ },
		func(x *noderev.Dispatch) { x.Node = "other" },
		func(x *noderev.Dispatch) { x.Serial++ },
		func(x *noderev.Dispatch) { x.Operation = op2 },
		func(x *noderev.Dispatch) { x.Attempt++ },
	} {
		bad := d
		modify(&bad)
		run(bad, true)
	}
	e.cp.err = context.Canceled
	run(d, true)
	e.cp.err = nil
	if len(e.os.changes()) > 0 {
		t.Fatal(e.os.changes())
	}
	for range 2 {
		r := run(d, false)
		if len(r.Results) != 1 || r.Results[0].Operation != op1 || len(e.os.changes()) != 1 || e.os.services["nginx.service"].running {
			t.Fatalf("results %+v changes %v", r.Results, e.os.changes())
		}
	}
	svc.Once = []noderev.Once{{Operation: op2, Attempt: 1, Action: noderev.ActionStart}, {Operation: op3, Attempt: 1, Action: noderev.ActionEnable}}
	e.publish(2, nil, []noderev.Service{svc})
	d.Serial, d.Operation = 2, op2
	run(d, true)
	if len(e.os.changes()) != 1 {
		t.Fatal(e.os.changes())
	}
}
