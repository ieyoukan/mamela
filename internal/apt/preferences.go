package apt

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/ieyoukan/mamela/internal/names"
)

// Preferences renders exact package=version pins for all architectures. APT takes
// the first matching specific record. Do not force downgrades or fall through to
// a newer version when the requested version disappears from the mirror.
func Preferences(pins []string) (string, error) {
	if len(pins) == 0 || len(pins) > 256 {
		return "", fmt.Errorf("expected 1–256 package=version pins")
	}
	var b strings.Builder
	seen := map[string]bool{}
	for _, item := range pins {
		name, v, ok := SplitPin(item)
		if !ok || !names.Package(name) || v[0] < '0' || v[0] > '9' || seen[name] {
			return "", fmt.Errorf("expected unique package names with exact versions")
		}
		seen[name] = true
		fmt.Fprintf(&b, "Package: %s:any\nPin: version %s\nPin-Priority: 990\n\nPackage: %s:any\nPin: version *\nPin-Priority: -1\n\n", name, v, name)
	}
	return b.String(), nil
}

// Accept literal package prefixes only, not regexps or apt.conf directives.
var packagePrefix = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,127}$`)

func UnattendedExclusions(prefixes []string) (string, error) {
	if len(prefixes) == 0 || len(prefixes) > 128 {
		return "", fmt.Errorf("expected 1–128 package prefixes")
	}
	var b strings.Builder
	seen := map[string]bool{}
	b.WriteString("Unattended-Upgrade::Package-Blacklist {\n")
	for _, prefix := range prefixes {
		if seen[prefix] || !packagePrefix.MatchString(prefix) {
			return "", fmt.Errorf("expected unique literal package prefixes (lowercase letters, digits and hyphens only)")
		}
		seen[prefix] = true
		fmt.Fprintf(&b, "  \"^%s\";\n", prefix)
	}
	b.WriteString("};\n")
	return b.String(), nil
}
