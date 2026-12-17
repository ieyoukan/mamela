package mamelet

import (
	"context"
	"fmt"

	"github.com/ieyoukan/mamela/internal/noderev"
)

// Once never uses an offline revision, does background repair or upgrades
// the binary. The caller serializes access to the enrolled node's state.
func (a *Agent) Once(ctx context.Context, d noderev.Dispatch, registration string) (noderev.Report, error) {
	if !a.Config.OnDemand || d.Node != a.Config.Node || d.VMID != a.Config.VMID || registration == "" || d.Registration != registration || d.Serial < 1 ||
		(d.Operation == "" && d.Attempt != 0) || (d.Operation != "" && d.Attempt < 1) {
		return noderev.Report{}, fmt.Errorf("MAM-NODE-0106: dispatch does not match the enrolled node. Check the site route and registration")
	}
	return a.round(ctx, &d)
}

func checkDispatch(d *noderev.Dispatch, r *noderev.Revision, st State) error {
	if r == nil || r.Serial != d.Serial {
		return fmt.Errorf("MAM-NODE-0106: no fresh signed revision matches the dispatch. Observe and plan again")
	}
	if d.Operation == "" {
		return nil
	}
	if r.Mamelet != nil {
		return fmt.Errorf("MAM-NODE-0106: updates need a pull agent. Check the active revision")
	}
	for i := range r.Services {
		r.Services[i].Repair = nil
	}
	matched := 0
	for _, g := range r.Grants() {
		if g.Operation == d.Operation && g.Attempt == d.Attempt {
			matched++
			continue
		}
		if _, done := st.Attempts[attemptKey(g.Operation, g.Attempt)]; !done {
			return fmt.Errorf("MAM-NODE-0106: another grant is pending. Reconcile or let it expire before dispatch")
		}
	}
	if matched != 1 {
		return fmt.Errorf("MAM-NODE-0106: expected one matching grant. Observe and plan again")
	}
	return nil
}
