package k3sexisting

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/ieyoukan/mamela/internal/noderev"
)

// What mamelet does with the CLI links of k3s (ADR 0019, addendum). It reads, never following a
// link: what is at /usr/local/bin/<name> for each link the revision names, where else on PATH a
// missing one's command is, and the versioned copies of k3s in /usr/local/bin. Under a grant it
// writes only symbolic links in /usr/local/bin whose target is "k3s": a missing link with symlink(2)
// (which fails rather than replace anything), and a link that points elsewhere with a new symbolic
// link next to it renamed over it (atomic). It never replaces or removes a regular file, a directory
// or anything else, never removes the file a link pointed at, and restarts nothing.

// pathDirs are the directories of PATH besides /usr/local/bin (systemd's default PATH, and snap's):
// a command there is shadowed by a link in /usr/local/bin, which the install script does not make.
var pathDirs = []string{"/usr/local/sbin", "/usr/sbin", "/usr/bin", "/sbin", "/bin", "/snap/bin"}

// renameLink renames the new symbolic link over a link (a test seam: tests look at the node at that
// moment).
var renameLink = os.Rename

// maxLinkFile is the largest regular file at a link's path mamelet hashes (a copy of k3s is ~70 MiB).
const maxLinkFile = 512 << 20

// observeLinks is what is at the path of each link in names, and the versioned copies of k3s next
// to them (leftovers), read-only.
func (s system) observeLinks(names []string) ([]LinkState, []string) {
	var out []LinkState
	for _, n := range names {
		out = append(out, s.linkState(n))
	}
	var left []string
	entries, err := os.ReadDir(s.Path(binDir))
	if err == nil {
		for _, e := range entries {
			if e.Type().IsRegular() && leftoverRe.MatchString(e.Name()) && len(left) < maxLeftovers {
				left = append(left, e.Name())
			}
		}
	}
	return out, left
}

// linkState reads what is at /usr/local/bin/<name>, without following it.
func (s system) linkState(name string) LinkState {
	l := LinkState{Name: name}
	p := s.Path(binDir + "/" + name)
	fi, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		l.Type, l.Elsewhere = LinkAbsent, s.elsewhere(name)
		return l
	case err != nil:
		l.Type, l.Error = LinkOther, "it cannot be read: "+redact(err.Error())
		return l
	}
	switch m := fi.Mode(); {
	case m&fs.ModeSymlink != 0:
		l.Type = LinkSymlink
		t, err := os.Readlink(p)
		switch {
		case err != nil:
			l.Error = "its target cannot be read: " + redact(err.Error())
		case !linkTargetRe.MatchString(t) || redact(t) != t:
			l.Error = "it is a symbolic link whose target is not a plain path (mamelet does not report it)"
		default:
			l.Target = t
		}
	case m.IsRegular():
		l.Type = LinkFile
		sum, err := regularSHA256(p, fi)
		if err != nil {
			l.Error = "it is a regular file that cannot be read: " + redact(err.Error())
		}
		l.SHA256 = sum
	case m.IsDir():
		l.Type = LinkDirectory
	default:
		l.Type = LinkOther
	}
	return l
}

// regularSHA256 is the sha256 of the regular file at p that Lstat found as fi (not one put there
// since), if it is not too large to hash every round.
func regularSHA256(p string, fi fs.FileInfo) (string, error) {
	if fi.Size() > maxLinkFile {
		return "", fmt.Errorf("it is larger than %d MiB", maxLinkFile>>20)
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if now, err := f.Stat(); err != nil || !os.SameFile(fi, now) || !now.Mode().IsRegular() {
		return "", errors.New("it changed while mamelet read it")
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, maxLinkFile)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// elsewhere is the first path of the command name in the other directories of PATH ("" none): an
// executable that is not a directory.
func (s system) elsewhere(name string) string {
	for _, d := range pathDirs {
		fi, err := os.Stat(s.Path(d + "/" + name))
		if err == nil && !fi.IsDir() && fi.Mode().Perm()&0o111 != 0 {
			return d + "/" + name
		}
	}
	return ""
}

// relinkTmp is the new symbolic link that replaces the link name: in the same directory, so that the
// rename is atomic. A leftover of an interrupted change (a symbolic link) is replaced.
func relinkTmp(name string) string { return binDir + "/." + name + ".mamela-new" }

// relink carries out an approved change of CLI links: it changes nothing until every link's path is
// what the approved plan saw (or points at k3s already), then makes each link, and says what it did.
func (s system) relink(node string, m Member) (outcome, detail string, changed bool) {
	c := *m.Relink
	refused := func(why string) (string, string, bool) {
		return noderev.OutcomeRefused, why + "; nothing was changed", false
	}
	if m.Held {
		return refused("the node is observe-only or protected")
	}
	if dir := s.stateDir(); dir != "" {
		rec, err := loadUpgradeRecord(dir)
		switch {
		case err != nil:
			return refused(redact(err.Error()))
		case rec != nil && rec.State == RecordUpgrading:
			return refused("an upgrade of k3s to " + rec.Version + " is under way on " + node)
		}
	}
	if fi, err := os.Lstat(s.Path(k3sBinary)); err != nil || !fi.Mode().IsRegular() {
		return refused(k3sBinary + " is not a regular file: a link to it would run nothing")
	}
	var todo []LinkFrom
	var stale []string
	for _, f := range c.Links {
		l := s.linkState(f.Name)
		switch {
		case l.LinkOK():
			// Someone pointed it at k3s since the plan: nothing to do.
		case f.Target == "" && l.Type == LinkAbsent && l.Elsewhere == "":
			todo = append(todo, f)
		case f.Target != "" && l.Type == LinkSymlink && l.Error == "" && l.Target == f.Target:
			todo = append(todo, f)
		default:
			was := "nothing"
			if f.Target != "" {
				was = "a symbolic link to " + f.Target
			}
			stale = append(stale, fmt.Sprintf("%s is now %s, and the approved plan saw %s", linkField(f.Name), describeLink(l), was))
		}
	}
	if len(stale) > 0 {
		return refused(strings.Join(stale, "; ") + " (plan again)")
	}
	var done []string
	for _, f := range todo {
		if err := s.makeLink(f); err != nil {
			what := "nothing was changed"
			if len(done) > 0 {
				what = "changed before it: " + strings.Join(done, "; ")
			}
			return noderev.OutcomeFailed, fmt.Sprintf("making %s a symbolic link to k3s failed: %s; %s", linkField(f.Name), redact(err.Error()), what), len(done) > 0
		}
		was := "was absent"
		if f.Target != "" {
			was = "pointed at " + f.Target
		}
		done = append(done, linkField(f.Name)+" ("+was+")")
	}
	if len(done) == 0 {
		return noderev.OutcomeDone, "the CLI links of k3s on " + node + " point at k3s already; nothing was changed", false
	}
	return noderev.OutcomeDone, fmt.Sprintf("pointed at k3s on %s: %s; the files they pointed at are kept, and nothing was restarted", node, strings.Join(done, ", ")), true
}

// describeLink is what is at a link's path, for a message.
func describeLink(l LinkState) string {
	switch {
	case l.Error != "":
		return "unreadable (" + l.Error + ")"
	case l.Type == LinkAbsent && l.Elsewhere != "":
		return "absent with " + l.Name + " at " + l.Elsewhere
	case l.Type == LinkAbsent:
		return "absent"
	case l.Type == LinkSymlink:
		return "a symbolic link to " + l.Target
	case l.Type == LinkFile:
		return "a regular file"
	}
	return "a " + l.Type
}

// makeLink makes /usr/local/bin/<f.Name> a symbolic link to k3s, if its path is still what f says.
func (s system) makeLink(f LinkFrom) error {
	p := s.Path(linkField(f.Name))
	if f.Target == "" {
		// symlink(2) fails if anything is there now: it replaces nothing.
		return os.Symlink(LinkTarget, p)
	}
	tmp := s.Path(relinkTmp(f.Name))
	if fi, err := os.Lstat(tmp); err == nil {
		if fi.Mode()&fs.ModeSymlink == 0 {
			return fmt.Errorf("%s is there and is not mamelet's symbolic link: a person looks at it", relinkTmp(f.Name))
		}
		if err := os.Remove(tmp); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Symlink(LinkTarget, tmp); err != nil {
		return err
	}
	// Once more, just before: still the symbolic link the plan saw.
	if l := s.linkState(f.Name); l.Type != LinkSymlink || l.Error != "" || l.Target != f.Target {
		os.Remove(tmp)
		return fmt.Errorf("%s changed just before it was replaced (it is %s)", linkField(f.Name), describeLink(l))
	}
	if err := renameLink(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	if t, err := os.Readlink(p); err != nil || t != LinkTarget {
		return fmt.Errorf("%s is not a symbolic link to k3s after the rename", linkField(f.Name))
	}
	return nil
}
