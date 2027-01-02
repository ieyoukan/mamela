package linux

import (
	"context"
	"encoding/json/jsontext"
	"fmt"

	"github.com/ieyoukan/mamela/internal/mamelet"
	"github.com/ieyoukan/mamela/internal/noderev"
)

func (a aptRule) check(raw jsontext.Value) error {
	var p aptPolicyPart
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if p.Managed != nil || p.Unsettled != nil {
		return fmt.Errorf("unexpected ownership record")
	}
	c := p.Change
	if c == nil {
		return nil
	}
	text, err := a.render(c.Entries)
	if err != nil || !noderev.ValidOnce(c.Grant, string(a.op)) || c.SHA256 != ContentSHA256(text) || c.Before.Large || c.Before.check() != "" {
		return fmt.Errorf("invalid %s grant or policy", a.op)
	}
	if c.Release && (!c.Before.Exists || c.Before.SHA256 != c.SHA256) {
		return fmt.Errorf("release must match the managed %s content", a.name)
	}
	return nil
}

func (a aptRule) observe(_ context.Context, s *mamelet.System, r *noderev.Revision, rep *noderev.Report) {
	if r.Ext[a.name] == nil {
		return
	}
	var o aptObservation
	root, err := openTree(s)
	if err != nil {
		o.File.Error = err.Error()
	} else {
		defer root.Close()
		o.File = inspect(root, a.path, readAccounts(root))
	}
	if rep.Ext == nil {
		rep.Ext = map[string]jsontext.Value{}
	}
	rep.Ext[a.name] = encode(o)
}

func (a aptRule) act(ctx context.Context, x *mamelet.Act, phase mamelet.Phase) bool {
	if phase != mamelet.BeforeUpdate || !x.Online || ctx.Err() != nil {
		return false
	}
	c := a.part(x.Revision).Change
	if c == nil || x.Done(c.Grant.Operation, c.Grant.Attempt) {
		return false
	}
	record := func(outcome, detail string) { x.Record(c.Grant.Operation, c.Grant.Attempt, outcome, detail) }
	if x.StateDir != "" && (Under(a.path, x.StateDir) || Under(x.StateDir, a.path)) {
		record(noderev.OutcomeRefused, "path overlaps mamelet state")
		return false
	}
	root, err := openTree(x.System)
	if err != nil {
		record(noderev.OutcomeFailed, err.Error())
		return false
	}
	defer root.Close()
	outcome, detail, changed := a.applyFile(root, *c)
	record(outcome, detail)
	return changed
}

func (a aptRule) results(r *noderev.Revision, phase mamelet.Phase, known func(string, int) (noderev.Result, bool)) []noderev.Result {
	if c := a.part(r).Change; phase == mamelet.BeforeUpdate && c != nil {
		if v, ok := known(c.Grant.Operation, c.Grant.Attempt); ok {
			return []noderev.Result{v}
		}
	}
	return nil
}
