package linux

import (
	"context"
	"encoding/json/jsontext"
	"fmt"

	"github.com/ieyoukan/mamela/internal/mamelet"
	"github.com/ieyoukan/mamela/internal/noderev"
)

func checkFreeze(raw jsontext.Value) error {
	var p freezePart
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	c := p.Configure
	if c == nil {
		return nil
	}
	if !noderev.ValidOnce(c.Grant, freezeAction) || !c.Policy.valid() {
		return fmt.Errorf("invalid APT freeze grant or policy")
	}
	for i, text := range c.Policy.contents() {
		if c.SHA256[i] != ContentSHA256(text) || c.Before[i].Large || c.Before[i].check() != "" {
			return fmt.Errorf("invalid APT freeze digest or precondition for %s", freezePaths[i])
		}
	}
	return nil
}

func readFreeze(r *noderev.Revision) *freezeGrant {
	var p freezePart
	if raw := r.Ext[freezeName]; raw == nil || decodeStrict(raw, &p) != nil {
		return nil
	}
	return p.Configure
}

func observeFreeze(_ context.Context, s *mamelet.System, r *noderev.Revision, rep *noderev.Report) {
	if r.Ext[freezeName] == nil {
		return
	}
	var o freezeObserved
	root, err := openTree(s)
	if err != nil {
		o.Files[0].Error = err.Error()
	} else {
		defer root.Close()
		a := readAccounts(root)
		for i, path := range freezePaths {
			o.Files[i] = inspect(root, path, a)
		}
	}
	if rep.Ext == nil {
		rep.Ext = map[string]jsontext.Value{}
	}
	rep.Ext[freezeName] = encode(o)
}

// Prepare both before replacing either. Each rename is atomic, the pair isn't:
// the pins go first and prepareWrite accepts an already completed first write.
func writeFreeze(x *mamelet.Act, c *freezeGrant) (string, string, bool) {
	root, err := openTree(x.System)
	if err != nil {
		return noderev.OutcomeFailed, err.Error(), false
	}
	defer root.Close()
	var files [2]prepared
	for i, text := range c.Policy.contents() {
		path := freezePaths[i]
		if x.StateDir != "" && (Under(path, x.StateDir) || Under(x.StateDir, path)) {
			return noderev.OutcomeRefused, "APT path overlaps mamelet state", false
		}
		w := Write{Content: text, SHA256: c.SHA256[i], Mode: DefaultMode, Owner: DefaultOwner, Group: DefaultGroup, Before: c.Before[i]}
		pw, outcome, detail := prepareWrite(root, path, w)
		if outcome != "" {
			return outcome, detail, false
		}
		if len(pw.got.Exposed) > 0 || pw.uid != 0 || pw.gid != 0 {
			return noderev.OutcomeRefused, "unsafe owner or parent directory of " + path, false
		}
		files[i] = pw
	}
	changed := false
	for _, pw := range files {
		if pw.write {
			if _, err := makeWrite(root, pw); err != nil {
				return noderev.OutcomeFailed, err.Error() + "; check both APT files and plan again", true
			}
			changed = true
		}
	}
	return noderev.OutcomeDone, "APT pins and unattended exclusions match the approved policy", changed
}

func actFreeze(ctx context.Context, x *mamelet.Act, phase mamelet.Phase) bool {
	if phase != mamelet.BeforeUpdate || !x.Online || ctx.Err() != nil {
		return false
	}
	c := readFreeze(x.Revision)
	if c == nil || x.Done(c.Grant.Operation, c.Grant.Attempt) {
		return false
	}
	outcome, detail, changed := writeFreeze(x, c)
	x.Record(c.Grant.Operation, c.Grant.Attempt, outcome, detail)
	return changed
}

func freezeResults(r *noderev.Revision, phase mamelet.Phase, known func(string, int) (noderev.Result, bool)) []noderev.Result {
	if c := readFreeze(r); phase == mamelet.BeforeUpdate && c != nil {
		if result, ok := known(c.Grant.Operation, c.Grant.Attempt); ok {
			return []noderev.Result{result}
		}
	}
	return nil
}

func init() {
	mamelet.Register(mamelet.Extension{Name: freezeName, Wire: 1, Check: checkFreeze, Observe: observeFreeze, Act: actFreeze, Results: freezeResults})
}
