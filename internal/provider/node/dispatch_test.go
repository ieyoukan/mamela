package node_test

import (
	"context"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/plan"
	"github.com/ieyoukan/mamela/internal/provider/node"
)

func TestDispatchAfterApproval(t *testing.T) {
	for _, lost := range []bool{false, true} {
		e := newEnv(t)
		e.publish()
		token, err := e.st.IssueEnrollToken(e.ctx, "app", 7001, "", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if err = e.st.Enroll(e.ctx, token, "app", 7001, "current"); err != nil {
			t.Fatal(err)
		}
		e.agent.Config.OnDemand = true
		d := noderev.Dispatch{Node: "app", VMID: 7001, Registration: "current", Serial: 1}
		if _, err := e.agent.Once(e.ctx, d, "current"); err != nil {
			t.Fatal(err)
		}
		count := 0
		e.nodes.Dispatch = map[string]node.Trigger{"app": func(ctx context.Context, d noderev.Dispatch) error {
			count++
			if d.Registration != "current" || d.Operation == "" || d.Attempt != 1 {
				t.Fatalf("unbound grant %+v", d)
			}
			if lost {
				return context.DeadlineExceeded
			}
			_, err := e.agent.Once(ctx, d, "current")
			return err
		}}
		p := e.plan()
		if _, err := e.rec.Apply(e.ctx, p.Digest); err != nil || count != 0 {
			t.Fatalf("unapproved triggered dispatch: %v", err)
		}
		rep := e.applyApproved(p)
		if lost {
			if rep.Stopped == nil || rep.Stopped.Code != "MAM-REC-0003" || count != 1 || e.os.installs != 0 {
				t.Fatalf("unknown outcome %+v", rep)
			}
			continue
		}
		if rep.Stopped != nil || count != 1 || e.os.installs != 1 {
			t.Fatalf("install %+v", rep)
		}
		rep = e.applyApproved(e.plan())
		if rep.Stopped != nil || !e.os.enabled || !e.os.running || count != 3 {
			t.Fatalf("service %+v dispatches %d", rep, count)
		}
		for _, c := range e.plan().Changes {
			if c.Status != plan.StatusInSync {
				t.Fatal(c)
			}
		}
	}
}

func TestNoOnDemandGrantWithoutRegistration(t *testing.T) {
	e := newEnv(t)
	e.publish()
	e.round()
	e.nodes.Dispatch = map[string]node.Trigger{"app": func(context.Context, noderev.Dispatch) error {
		t.Fatal("dispatch without registration")
		return nil
	}}
	e.applyApproved(e.plan())
	rev, err := e.st.NodeRevision(e.ctx, "app")
	if err != nil || rev == nil || len(rev.Grants()) != 0 || e.os.installs != 0 {
		t.Fatal("unbound grant", err)
	}
}
