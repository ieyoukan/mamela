package node

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ieyoukan/mamela/internal/noderev"
	"github.com/ieyoukan/mamela/internal/reconcile"
)

// Trigger starts an on-demand node only after the bound grant is durable.
type Trigger func(context.Context, noderev.Dispatch) error

// execution is the result of checking a journalled step. The transport
// receives a bound grant, never a recipe, shell command or provider token.
type execution struct {
	grant        Grant
	operation    string
	attempt      int
	expires      time.Time
	registration string
	machineID    int64
	standing     bool
	wait         time.Duration
}

// executeMamelet delivers the grant via the registered agent's revision.
// Failure to receive a report leaves the outcome unknown. Do not fall
// through to a second transport or grant another attempt here.
func (p *Provider) executeMamelet(ctx context.Context, e execution) error {
	node := e.grant.Node
	trigger, onDemand := p.Dispatch[node]
	if onDemand && (trigger == nil || e.registration == "" || e.machineID < 1) {
		return fmt.Errorf("MAM-NODE-0106: %s has no bound registration or executor. Observe and plan again", node)
	}
	once := func(action string) noderev.Once {
		return noderev.Once{Operation: e.operation, Attempt: e.attempt, Action: action, Expires: e.expires}
	}
	rev, err := p.Store.PublishNodeRevisionForAgent(ctx, node, e.registration, func(prev *noderev.Revision) (noderev.Revision, error) {
		if prev == nil {
			return noderev.Revision{}, fmt.Errorf("node %s has no revision yet (plan with --site first)", node)
		}
		if expected := e.machineID; expected > 0 && int64(prev.VMID) != expected {
			return noderev.Revision{}, fmt.Errorf("MAM-NODE-0101: node %s is a different machine; plan again", node)
		}
		r := *prev
		r.Packages = slices.Clone(prev.Packages)
		r.Services = slices.Clone(prev.Services)
		err := e.grant.Put(&r, once)
		return r, err
	})
	if err != nil {
		return fmt.Errorf("%s on %s: %w", e.grant.What, node, err)
	}
	if e.standing {
		return nil
	}
	if onDemand {
		dispatchCtx, cancel := context.WithTimeout(ctx, e.wait)
		defer cancel()
		err := trigger(dispatchCtx, noderev.Dispatch{Node: node, VMID: rev.VMID, Serial: rev.Serial, Registration: e.registration, Operation: e.operation, Attempt: e.attempt})
		if err != nil {
			return fmt.Errorf("MAM-NODE-0105: dispatch to %s failed (%v). Observe the node before retrying: %w", node, err, reconcile.ErrUnknownOutcome)
		}
	}
	return p.await(ctx, node, e.grant.What, e.operation, e.attempt, e.wait)
}
