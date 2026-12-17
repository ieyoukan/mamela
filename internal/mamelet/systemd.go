package mamelet

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ieyoukan/mamela/internal/noderev"
)

// Service observes a systemd service.
func (s *System) Service(ctx context.Context, name string) (noderev.ServiceState, error) {
	st := noderev.ServiceState{Name: name}
	if !noderev.ValidService(name) {
		return st, fmt.Errorf("invalid service name %q", name)
	}
	out, err := s.Run(ctx, progSystemctl, []string{"show", "--property=LoadState,UnitFileState,ActiveState", "--", name})
	if err != nil {
		return st, err
	}
	props := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			props[k] = v
		}
	}
	st.Exists = props["LoadState"] == "loaded"
	st.Enabled = props["UnitFileState"] == "enabled"
	st.Running = props["ActiveState"] == "active"
	return st, nil
}

// Enable enables a service (for the next boot; it does not start it).
func (s *System) Enable(ctx context.Context, name string) error {
	if !noderev.ValidService(name) {
		return fmt.Errorf("invalid service name %q", name)
	}
	_, err := s.Run(ctx, progSystemctl, []string{"enable", "--", name})
	return err
}

// StartTimeout bounds how long mamelet waits for a service to start. A service that waits for
// something else (a k3s agent for its server, with Type=notify) would otherwise hold mamelet, and
// with it every report, for as long as that takes. systemd keeps starting it after the deadline.
var StartTimeout = 2 * time.Minute

// Start starts a service.
func (s *System) Start(ctx context.Context, name string) error {
	return s.startService(ctx, "start", name)
}

// Restart restarts a service that runs (the new process starts from what is on disk). Like Start,
// it does not hold mamelet for longer than StartTimeout.
func (s *System) Restart(ctx context.Context, name string) error {
	return s.startService(ctx, "restart", name)
}

func (s *System) startService(ctx context.Context, verb, name string) error {
	if !noderev.ValidService(name) {
		return fmt.Errorf("invalid service name %q", name)
	}
	sctx, cancel := context.WithTimeout(ctx, StartTimeout)
	defer cancel()
	_, err := s.Run(sctx, progSystemctl, []string{verb, "--", name})
	if err != nil && sctx.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("%s did not finish %sing within %s (systemd keeps starting it; the next observation shows whether it runs)", name, verb, StartTimeout)
	}
	return err
}

// Disable disables a service (for the next boot; it does not stop it).
func (s *System) Disable(ctx context.Context, name string) error {
	if !noderev.ValidService(name) {
		return fmt.Errorf("invalid service name %q", name)
	}
	_, err := s.Run(ctx, progSystemctl, []string{"disable", "--", name})
	return err
}

// Stop stops a service.
func (s *System) Stop(ctx context.Context, name string) error {
	if !noderev.ValidService(name) {
		return fmt.Errorf("invalid service name %q", name)
	}
	_, err := s.Run(ctx, progSystemctl, []string{"stop", "--", name})
	return err
}

func (s *System) observeServices(ctx context.Context, services []noderev.Service) []noderev.ServiceState {
	svcs := []noderev.ServiceState{}
	for _, service := range services {
		ss, err := s.Service(ctx, service.Name)
		if err != nil {
			ss = noderev.ServiceState{Name: service.Name}
		}
		svcs = append(svcs, ss)
	}
	return svcs
}

func (x *Act) actServices(ctx context.Context, svcs []noderev.ServiceState, rep *noderev.Report) bool {
	changed := false
	for i, s := range x.Revision.Services {
		obs := svcs[i]
		if !obs.Exists {
			continue // not installed yet: nothing to enable or start
		}
		once := func(action, result string, run func(context.Context, string) error) {
			o, ok := x.pendingOnce(s, action)
			if !ok {
				return
			}
			changed = true
			if err := run(ctx, s.Name); err != nil {
				x.Record(o.Operation, o.Attempt, noderev.OutcomeFailed, err.Error())
			} else {
				x.Record(o.Operation, o.Attempt, noderev.OutcomeDone, result+" "+s.Name)
			}
		}
		if s.Enabled && !obs.Enabled {
			once(noderev.ActionEnable, "enabled", x.System.Enable)
		}
		if !s.Enabled && obs.Enabled {
			once(noderev.ActionDisable, "disabled", x.System.Disable)
		}
		if !s.Running && obs.Running {
			once(noderev.ActionStop, "stopped", x.System.Stop)
		}
		if s.Running && !obs.Running {
			if slices.Contains(s.Repair, noderev.ActionStart) {
				changed = true
				r := noderev.Result{Operation: "repair", Outcome: noderev.OutcomeDone, Detail: "started " + s.Name + " (drift repair)"}
				if err := x.System.Start(ctx, s.Name); err != nil {
					r.Outcome, r.Detail = noderev.OutcomeFailed, "start "+s.Name+": "+err.Error()
				}
				rep.Results = append(rep.Results, r)
			} else {
				once(noderev.ActionStart, "started", x.System.Start)
			}
		}
	}
	return changed
}

func (x *Act) pendingOnce(s noderev.Service, action string) (noderev.Once, bool) {
	if !x.Online {
		return noderev.Once{}, false
	}
	for _, o := range s.Once {
		if o.Action != action {
			continue
		}
		if !x.Done(o.Operation, o.Attempt) {
			return o, true
		}
	}
	return noderev.Once{}, false
}
