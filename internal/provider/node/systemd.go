package node

import (
	"context"
	"fmt"
	"slices"

	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/policy"
)

// serviceActions are the service operations mamelet carries out, as one-time grants.
var serviceActions = map[policy.Op]string{
	policy.OpEnableService:  noderev.ActionEnable,
	policy.OpStartService:   noderev.ActionStart,
	policy.OpDisableService: noderev.ActionDisable,
	policy.OpStopService:    noderev.ActionStop,
}

func findService(r *noderev.Revision, name string) *noderev.Service {
	for i := range r.Services {
		if r.Services[i].Name == name {
			return &r.Services[i]
		}
	}
	return nil
}

func grantService(_ context.Context, q GrantRequest) (Grant, bool, error) {
	spec := q.Step.Resource.NodeService
	action := serviceActions[q.Step.Op]
	configure := q.Step.Op == policy.OpConfigureService
	if spec == nil || (!configure && action == "") {
		return Grant{}, false, nil
	}
	want := *spec
	g := Grant{Node: want.Node, What: action + " " + want.Service}
	if configure {
		g.What = "configure automatic start repair for " + want.Service
	}
	g.Put = func(rev *noderev.Revision, once func(string) noderev.Once) error {
		sv := findService(rev, want.Service)
		if sv == nil {
			return fmt.Errorf("service %s is not in the revision of %s (plan again)", want.Service, want.Node)
		}
		if configure {
			sv.Repair = nil
			if want.Running && q.policy.Decide(policy.Subject{Op: policy.OpStartService, Service: sv.Name}).Verdict == policy.Auto {
				sv.Running = true
				sv.Repair = []string{noderev.ActionStart}
			}
			return nil
		}
		// Starting or stopping supersedes the previous running-state grant,
		// independently of the grant for enabling or disabling at boot.
		running := action == noderev.ActionStart || action == noderev.ActionStop
		if running {
			sv.Running = action == noderev.ActionStart
			if !sv.Running {
				sv.Repair = nil
			}
		} else {
			sv.Enabled = action == noderev.ActionEnable
		}
		sv.Once = slices.DeleteFunc(slices.Clone(sv.Once), func(o noderev.Once) bool {
			return (o.Action == noderev.ActionStart || o.Action == noderev.ActionStop) == running
		})
		sv.Once = append(sv.Once, once(action))
		return nil
	}
	return g, true, nil
}
