package linux

import (
	"os"

	"github.com/ieyoukan/mamela/internal/noderev"
)

// The filesystem executor uses the same no-follow, compare-and-swap primitives
// as NodeFile. The policy does not authorize general file writes or unlinks.
func (a aptRule) applyFile(root *os.Root, c aptPolicyChange) (string, string, bool) {
	text, err := a.render(c.Entries)
	if err != nil || ContentSHA256(text) != c.SHA256 {
		return noderev.OutcomeRefused, "policy digest mismatch", false
	}
	w := Write{Content: text, SHA256: c.SHA256, Mode: DefaultMode, Owner: DefaultOwner, Group: DefaultGroup, Before: c.Before}
	pw, outcome, detail := prepareWrite(root, a.path, w)
	if outcome != "" {
		return outcome, detail, false
	}
	if len(pw.got.Exposed) > 0 || pw.uid != 0 || pw.gid != 0 || (pw.got.Exists && (pw.got.Mode != DefaultMode || pw.got.Owner != DefaultOwner || pw.got.Group != DefaultGroup)) {
		return noderev.OutcomeRefused, "unsafe ownership or permissions for " + a.path, false
	}
	if c.Release {
		if !c.Before.Is(pw.got) || pw.got.SHA256 != c.SHA256 {
			return noderev.OutcomeRefused, "managed policy has changed", false
		}
		if err := removeFile(root, a.path, pw.dirUID, pw.dirGID); err != nil {
			return noderev.OutcomeFailed, err.Error(), false
		}
		return noderev.OutcomeDone, "released " + a.path, true
	}
	if pw.write {
		if _, err := makeWrite(root, pw); err != nil {
			return noderev.OutcomeFailed, err.Error(), true
		}
	}
	return noderev.OutcomeDone, "approved policy in place at " + a.path, pw.write
}
