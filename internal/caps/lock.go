package caps

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ieyoukan/mamela/internal/safetext"
)

// Name is the lock's file name, at the root of the declaration's Pome (next to Pome.toml and
// mamela.sum).
const Name = "mamela.caps"

// Schema is the lock's format: its first line after the header.
const Schema = "mamela-caps/v1"

// MaxBytes bounds the lock.
const MaxBytes = 4 << 20

// Header is the lock's first lines (without their line feeds): what it is, and what its lines leave
// out because every one of them would say it.
var Header = []string{
	"# Written by `mamela caps --write`: what this declaration can do (ADR 0021). Do not edit.",
	"# `mamela plan` refuses a declaration that can do more. Review a change with `git diff " + Name + "`.",
	"# mamelet's actions hold only on their node, for one approved operation (unless a line says standing),",
	"# until the node's signed revision expires.",
}

// Format is the lock of the set: the header, the schema, then each section's lines, in order, one
// blank line before each section.
func Format(s Set) []byte {
	var b bytes.Buffer
	for _, h := range Header {
		b.WriteString(h + "\n")
	}
	b.WriteString(Schema + "\n")
	var last Section
	for _, it := range s.Items {
		if it.Section != last {
			b.WriteString("\n")
			last = it.Section
		}
		b.WriteString(it.Line + "\n")
	}
	return b.Bytes()
}

// Error is why a lock is refused: the line (0 for the whole file) and what is wrong with it.
type Error struct {
	Line    int
	Message string
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s, line %d: %s", Name, e.Line, e.Message)
	}
	return Name + ": " + e.Message
}

// Parse reads a lock strictly: it must be exactly what Format writes for its lines (the tool's
// file; a person reviews its changes, not its layout).
func Parse(data []byte) (Set, error) {
	if len(data) > MaxBytes {
		return Set{}, &Error{Message: fmt.Sprintf("the file is %d bytes, more than %d", len(data), MaxBytes)}
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return Set{}, &Error{Message: "the last line does not end with a line feed"}
	}
	lines := strings.Split(string(data[:len(data)-1]), "\n")
	n := len(Header)
	for i := 0; i <= n; i++ {
		want := Schema
		if i < n {
			want = Header[i]
		}
		if i >= len(lines) || lines[i] != want {
			return Set{}, &Error{Line: i + 1, Message: fmt.Sprintf("the line is not %q (the file starts with the header and the schema %s writes)", want, "`mamela caps --write`")}
		}
	}
	var items []Item
	for i := n + 1; i < len(lines); i++ {
		line := lines[i]
		switch {
		case line == "":
			continue
		case strings.HasSuffix(line, "\r"):
			return Set{}, &Error{Line: i + 1, Message: "the line ends with a carriage return (the file's lines end with a line feed only)"}
		}
		if f, hidden := safetext.Find(line, false); hidden {
			return Set{}, &Error{Line: i + 1, Message: "the line has a character that does not show as itself: " + f.String()}
		}
		if SectionOf(line) == "" {
			return Set{}, &Error{Line: i + 1, Message: fmt.Sprintf("%q does not start with a section (%s)", line, sectionList())}
		}
		items = append(items, ItemOf(line))
	}
	s := NewSet(items)
	if want := Format(s); !bytes.Equal(want, data) {
		got := lines
		exp := strings.Split(string(want[:len(want)-1]), "\n")
		i := 0
		for i < len(got) && i < len(exp) && got[i] == exp[i] {
			i++
		}
		what := "lines out of order, a line twice, or a blank line where there is none"
		if i < len(exp) && i < len(got) {
			what = fmt.Sprintf("%s writes %q there", "`mamela caps --write`", exp[i])
		}
		return Set{}, &Error{Line: i + 1, Message: "the file is not as `mamela caps --write` writes it: " + what +
			" (one line per capability, sorted by section and then line, one blank line before each section)"}
	}
	return s, nil
}

func sectionList() string {
	var out []string
	for _, s := range Sections {
		out = append(out, string(s))
	}
	return strings.Join(out, ", ")
}

// Read reads dir's lock. found is false when there is none. It must be a regular file (not a link)
// of at most MaxBytes.
func Read(dir string) (s Set, found bool, err error) {
	p := filepath.Join(dir, Name)
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Set{}, false, nil
	}
	if err != nil {
		return Set{}, false, err
	}
	if !fi.Mode().IsRegular() {
		return Set{}, true, &Error{Message: "it is not a regular file (a link, a directory): it must be the file `mamela caps --write` writes, in the declaration's own tree"}
	}
	f, err := os.OpenFile(p, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return Set{}, true, err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil {
		return Set{}, true, err
	} else if !os.SameFile(fi, opened) {
		return Set{}, true, &Error{Message: "it changed while it was read; read it again"}
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return Set{}, true, err
	}
	s, err = Parse(data)
	return s, true, err
}

// Write writes the lock of s into dir, replacing the one there at once (a reader sees the old file
// or the new one).
func Write(dir string, s Set) error {
	tmp, err := os.CreateTemp(dir, "."+Name+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // nothing once it is renamed
	if _, err := tmp.Write(Format(s)); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, Name))
}

// Coverage is how a declaration's capabilities compare with its lock: Exceeded are those the lock
// does not list (the plan is refused), Stale those it lists and the declaration no longer has.
type Coverage struct {
	Exceeded []Item
	Stale    []Item
}

// Covers is how the lock covers the set.
func Covers(lock, s Set) Coverage {
	d := Compare(lock, s)
	return Coverage{Exceeded: d.Added, Stale: d.Removed}
}
