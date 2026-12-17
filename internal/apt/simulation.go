package apt

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// The shapes of an upgrade's packages: a Debian package name with its architecture, if apt names one
// ("libc6:i386"), and a Debian version ("1:9.20.15-1~deb13u1").
var (
	qualifiedRe = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{1,127}(:[a-z0-9][a-z0-9-]{0,31})?$`)
	versionRe   = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+~:-]{0,127}$`)
)

// QualifiedPackage accepts a package name with an optional architecture.
func QualifiedPackage(name string) bool { return qualifiedRe.MatchString(name) }

// SplitPin is the package and version of "<package>=<version>", if it is one mamelet passes to
// apt-get (ok false otherwise).
func SplitPin(s string) (pkg, version string, ok bool) {
	pkg, version, ok = strings.Cut(s, "=")
	return pkg, version, ok && QualifiedPackage(pkg) && versionRe.MatchString(version)
}

// MatchesOrigin reports whether an origin of a version (apt's "Debian-Security:13/stable-security")
// is one of origins (each the whole origin, or its beginning), as the policy's allowedAptOrigins
// match.
func MatchesOrigin(origins []string, o string) bool {
	return slices.ContainsFunc(origins, func(p string) bool { return p != "" && strings.HasPrefix(o, p) })
}

// UpgradesFrom are the packages of a simulation's upgrades whose candidate comes from one of origins,
// each pinned to it ("<package>=<version>"), sorted.
func UpgradesFrom(sim []Change, origins []string) []string {
	var out []string
	for _, c := range sim {
		if c.Action != Upgrade || !slices.ContainsFunc(c.Origins, func(o string) bool { return MatchesOrigin(origins, o) }) {
			continue
		}
		out = append(out, c.Package+"="+c.Version)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// simLineRe is a line of apt-get -s that changes a package (pkgSimulate): "Inst <package> [<installed>]
// (<candidate> <origin>, <origin> [<arch>])", the [installed] left out for a new package, "Remv
// <package> [<installed>]" or "Purg ...", each followed by the packages the simulation finds broken at
// that step ("[libc6:i386 ]", "[a on b]"), which say nothing of the change.
var simLineRe = regexp.MustCompile(`^(Inst|Remv|Purg) (\S+)(?: \[([^\]]*)\])?(?: \(([^()]*)\))?((?: \[[^\]]*\])*)$`)

// ParseSimulation reads the Inst, Remv and Purg lines of apt-get -s (Conf lines and everything else
// say nothing more). A line of that kind it cannot read is an error: a change set is complete or it is
// not one.
func ParseSimulation(out string) ([]Change, error) {
	var changes []Change
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		action := line
		if i := strings.IndexAny(line, " \t"); i >= 0 {
			action = line[:i]
		}
		if action != "Inst" && action != "Remv" && action != "Purg" {
			continue
		}
		m := simLineRe.FindStringSubmatch(line)
		if m == nil || !QualifiedPackage(m[2]) {
			return nil, fmt.Errorf("unexpected apt-get -s line: %q", excerpt(line))
		}
		c := Change{Package: m[2], From: m[3]}
		switch {
		case m[1] != "Inst":
			c.Action = Remove
			if m[4] != "" {
				return nil, fmt.Errorf("unexpected apt-get -s line: %q", excerpt(line))
			}
		case m[4] == "":
			return nil, fmt.Errorf("apt-get -s line without the version it installs: %q", excerpt(line))
		case m[3] != "":
			c.Action = Upgrade
		default:
			c.Action = Install
		}
		if m[4] != "" {
			inside := m[4]
			if i := strings.LastIndex(inside, " ["); i >= 0 && strings.HasSuffix(inside, "]") {
				inside = inside[:i] // the architecture
			}
			ver, rest, _ := strings.Cut(inside, " ")
			if ver == "" {
				return nil, fmt.Errorf("apt-get -s line without the version it installs: %q", excerpt(line))
			}
			c.Version = ver
			for o := range strings.SplitSeq(rest, ",") {
				if o = strings.TrimSpace(o); o != "" {
					c.Origins = append(c.Origins, o)
				}
			}
		}
		for _, v := range []string{c.From, c.Version} {
			if v != "" && !versionRe.MatchString(v) {
				return nil, fmt.Errorf("apt-get -s line with a version mamelet does not read: %q", excerpt(line))
			}
		}
		changes = append(changes, c)
	}
	return changes, nil
}

// Bound diagnostics without splitting UTF-8.
func excerpt(line string) string {
	line = strings.ToValidUTF8(line, "\uFFFD")
	if len(line) <= 200 {
		return line
	}
	n := 200
	for n > 0 && !utf8.RuneStart(line[n]) {
		n--
	}
	return line[:n] + "..."
}
