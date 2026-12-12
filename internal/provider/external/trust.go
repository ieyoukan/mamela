package external

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Trusted Pomes (ADR 0018). A declaration's capabilities (ADR 0017) mean what Mamela's Pome says
// they mean, and a Pome given a root capability (Mamela.AnyNode, Mamela.AnyProvider) may declare
// anything: a provider's Pome that opens its own provider, a role's Pome that opens its own kinds.
// The declaration's tree chooses its Pomes (Pome.toml, [replace], Pome.lock), so the operator pins
// the ones that are trusted with that, by the content hash Pome.lock gives them ("h1:...", which
// `emela pome verify` checks the Pome cache against), in mamela.providers.toml:
//
//	[trusted_pomes]
//	"github.com/ieyoukan/mamela/pome/mamela" = "h1:..."
//	"github.com/ieyoukan/mamela-proxmox/pome" = "h1:..."
//
// A trusted Pome comes from Pome.lock with exactly that hash, never from a [replace] directory. A
// Pome whose sources name a root capability is trusted, or it is refused (with strict_pins) or
// warned about (without): Mamela's own Pome is one of them, since it says what the effects mean.
// A Pome given only narrowed capabilities (Mamela.SomeNodes, which main opens with nodes.Nodes;
// Mamela.Provided; a machine's effects) needs no line (ADR 0022): what it may declare is what main
// gave it, which the declaration shows and the graph's check bounds. A line the operator keeps for
// one is still checked.
const (
	trustMismatch = "MAM-PRV-0013" // a trusted Pome is not the one the operator pinned
	trustMissing  = "MAM-PRV-0014" // a Pome that takes a root capability is not trusted
)

// Dependency is a Pome a declaration depends on, as Pome.toml and Pome.lock resolve it.
type Dependency struct {
	Source  string // its source path
	Version string // as Pome.lock has it, or "local" for a [replace] directory
	Hash    string // its content hash in Pome.lock ("h1:..."); empty for a [replace] directory
	Dir     string // where its files are: the Pome cache, or the [replace] directory
}

// Replaced says whether the dependency is a [replace] directory, which no lock pins.
func (d Dependency) Replaced() bool { return d.Version == "local" }

// Dependencies are the Pomes the declaration in dir depends on: its [replace] directories and the
// Pomes of its Pome.lock in the Pome cache (which the evaluation checked against the lock).
func Dependencies(dir, pomeCache string) ([]Dependency, error) {
	var manifest pomeToml
	if _, err := toml.DecodeFile(filepath.Join(dir, "Pome.toml"), &manifest); err != nil {
		return nil, fmt.Errorf("reading the Pome: %w", err)
	}
	var out []Dependency
	for _, src := range slices.Sorted(maps.Keys(manifest.Replace)) {
		p, ok := manifest.Replace[src]["path"].(string)
		if !ok {
			continue
		}
		d := filepath.FromSlash(p)
		if !filepath.IsAbs(d) {
			d = filepath.Join(dir, d)
		}
		out = append(out, Dependency{Source: src, Version: "local", Dir: d})
	}
	var lock struct {
		Pome []struct {
			Path    string `toml:"path"`
			Version string `toml:"version"`
			Hash    string `toml:"hash"`
		} `toml:"pome"`
	}
	if _, err := toml.DecodeFile(filepath.Join(dir, "Pome.lock"), &lock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("reading Pome.lock: %w", err)
	}
	for _, p := range lock.Pome {
		if _, replaced := manifest.Replace[p.Path]; replaced {
			continue
		}
		out = append(out, Dependency{Source: p.Path, Version: p.Version, Hash: p.Hash,
			Dir: filepath.Join(pomeCache, filepath.FromSlash(escape(p.Path))+"@"+p.Version)})
	}
	return out, nil
}

// rootName is a root capability's name in Emela source.
var rootName = regexp.MustCompile(`\bAny(Node|Provider)\b`)

// TakesRoot says whether the Pome in dir names a root capability in its sources (src/, outside
// comments): it declares a function or handler that takes one, as a provider's Pome that opens its
// own provider does. It reads names, not types: it is what a reviewer would look for first, and a
// trusted Pome is still read by a person before it is pinned.
func TakesRoot(dir string) (bool, error) {
	found := false
	err := filepath.WalkDir(filepath.Join(dir, "src"), func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if found || e.IsDir() || filepath.Ext(p) != ".emel" {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(data), "\n") {
			if i := strings.Index(line, "#"); i >= 0 {
				line = line[:i] // a comment ("#" or "##") to the end of the line
			}
			if rootName.MatchString(line) {
				found = true
				return nil
			}
		}
		return nil
	})
	return found, err
}

// CheckTrust checks the declaration's Pomes against the trusted ones of the configuration: a
// trusted Pome is exactly the pinned one, and a Pome that takes a root capability is trusted. It
// returns what is wrong as warnings, or, with strict_pins (or for a pinned Pome that differs), as an
// error. Nothing runs before this: it reads files.
func (c Config) CheckTrust(deps []Dependency) (warnings []string, err error) {
	var problems []string
	for _, d := range deps {
		pin, trusted := c.TrustedPomes[d.Source]
		switch {
		case trusted && d.Replaced():
			problems = append(problems, fmt.Sprintf("%s: %s is trusted as %s, but the declaration replaces it with the directory %s (a trusted Pome comes from Pome.lock)%s",
				trustMismatch, d.Source, pin, d.Dir, notNeeded(d)))
		case trusted && d.Hash != pin:
			problems = append(problems, fmt.Sprintf("%s: %s@%s is %s in Pome.lock, but the operator trusts %s%s",
				trustMismatch, d.Source, d.Version, d.Hash, pin, notNeeded(d)))
		case trusted:
		default:
			root, err := TakesRoot(d.Dir)
			if err != nil {
				return nil, fmt.Errorf("%s@%s: %w", d.Source, d.Version, err)
			}
			if !root {
				continue
			}
			msg := fmt.Sprintf("%s: %s@%s takes a root capability (Mamela.AnyNode or Mamela.AnyProvider), so it may declare anything, and the operator does not trust it", trustMissing, d.Source, d.Version)
			if d.Replaced() {
				msg += " (it is a [replace] directory, which cannot be trusted)"
			}
			if c.StrictPins {
				problems = append(problems, msg)
			} else {
				warnings = append(warnings, msg+"; with strict_pins = true it is refused")
			}
		}
	}
	if len(problems) > 0 {
		return warnings, fmt.Errorf("%s\n  hint: read the Pome, then pin what you trust in [trusted_pomes] of mamela.providers.toml (`mamela provider pin <declaration-dir>` prints the lines), or use the version that is pinned (ADR 0018)",
			strings.Join(problems, "\n"))
	}
	return warnings, nil
}

// notNeeded says, for a trusted Pome that takes no root capability, that its line may go (the line is
// still checked while it is there): what such a Pome declares is bounded by what main gives it.
func notNeeded(d Dependency) string {
	if root, err := TakesRoot(d.Dir); err != nil || root {
		return ""
	}
	return " (it takes no root capability, only what main gives it, such as Mamela.SomeNodes: its line in [trusted_pomes] is not needed, and may be removed instead; ADR 0022)"
}

// TrustLines are the lines of [trusted_pomes] for the declaration's Pomes that take a root
// capability, and for those the configuration trusts though they take none (whose line is not
// needed), with whether the configuration has each.
func (c Config) TrustLines(deps []Dependency) ([]PinLine, error) {
	var out []PinLine
	for _, d := range deps {
		root, err := TakesRoot(d.Dir)
		if err != nil {
			return nil, fmt.Errorf("%s@%s: %w", d.Source, d.Version, err)
		}
		if _, trusted := c.TrustedPomes[d.Source]; !root && !trusted {
			continue
		}
		want := d.Hash
		what := fmt.Sprintf("%s@%s, which takes a root capability", d.Source, d.Version)
		if !root {
			what = fmt.Sprintf("%s@%s, which takes no root capability (only what main gives it): this line is not needed, remove it or keep it to pin the Pome anyway", d.Source, d.Version)
		}
		if d.Replaced() {
			want, what = "", fmt.Sprintf("%s is a [replace] directory: take the published version (Pome.lock) to trust it", d.Source)
		}
		out = append(out, PinLine{Section: "[trusted_pomes]", Key: fmt.Sprintf("%q", d.Source), Want: want, Have: c.TrustedPomes[d.Source], What: what})
	}
	return out, nil
}
