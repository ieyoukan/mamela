// Command acl drafts a review table from the Proxmox part of a caps trace.
// It never opens a provider, writes a role or grants a privilege.
package main

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/ieyoukan/mamela/internal/caps"
	"github.com/ieyoukan/mamela/provider/protocol"
)

type acl map[string][]string

// Inventory is supplied independently. Each entry lists the effective
// privileges on that path after any inheritance or token restrictions.
type inventory struct {
	Stack        string `json:"stack"`
	Pool         string `json:"pool"`
	ImageStorage string `json:"imageStorage"`
	Effective    acl    `json:"effective"`
}

type review struct {
	Stack        string `json:"stack"`
	Digest       string `json:"graphDigest"`
	Required     acl    `json:"required"`
	ExplicitOnly acl    `json:"explicitOnly"`
	Missing      acl    `json:"missing"`
	Extra        acl    `json:"extra"`
}

var (
	segment   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	privilege = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*(\.[A-Za-z0-9]+)+$`)
)

func (a acl) add(path, name string) error {
	// A missing path must never turn into an ACL on '/'.
	if !strings.HasPrefix(path, "/") || !privilege.MatchString(name) {
		return fmt.Errorf("invalid ACL path or privilege %q %q", path, name)
	}
	for part := range strings.SplitSeq(path[1:], "/") {
		if !segment.MatchString(part) {
			return fmt.Errorf("invalid or unresolved ACL path %q", path)
		}
	}
	if !slices.Contains(a[path], name) {
		a[path] = append(a[path], name)
		slices.Sort(a[path])
	}
	return nil
}

func difference(a, b acl) acl {
	d := acl{}
	for path, names := range a {
		for _, n := range names {
			if !slices.Contains(b[path], n) {
				d[path] = append(d[path], n)
			}
		}
	}
	return d
}

func compare(t caps.Trace, i inventory) (review, error) {
	r := review{Stack: t.Stack, Digest: t.GraphDigest, Required: acl{}, ExplicitOnly: acl{}}
	if t.Schema != "mamela-capabilities/v1" || t.Stack == "" || t.Stack != i.Stack || t.GraphDigest == "" || !segment.MatchString(i.Pool) || !segment.MatchString(i.ImageStorage) || i.Effective == nil {
		return review{}, fmt.Errorf("expected a matching stack, graph digest, literal pool, imageStorage and effective path inventory")
	}
	add := func(a acl, q protocol.Requirement, observe bool) error {
		if q.Provider != "proxmox" || q.Support != protocol.Supported || q.TargetType != "proxmox-acl" || q.Object != "" || len(q.Conditions)+len(q.StandingIf) != 0 || q.Grant != protocol.Once {
			return fmt.Errorf("cannot represent the requirement for %q as a Proxmox privilege", q.Capability)
		}
		path := q.Target
		if !q.Resolved {
			if !observe {
				return fmt.Errorf("unresolved operation target %q", path)
			}
			switch path {
			case "/pool/{pool}":
				path = "/pool/" + i.Pool
			case "/storage/{imageStorage}":
				path = "/storage/" + i.ImageStorage
			default:
				return fmt.Errorf("unknown observation target %q", path)
			}
		}
		if _, ok := i.Effective[path]; !ok {
			return fmt.Errorf("no effective ACL inventory for %q. Supply the observed privileges on this exact path", path)
		}
		return a.add(path, q.Capability)
	}
	for _, q := range t.Observation {
		if q.Provider == "proxmox" {
			if err := add(r.Required, q, true); err != nil {
				return review{}, err
			}
		}
	}
	for _, res := range t.Resources {
		if res.Provider != "proxmox" {
			continue
		}
		for _, op := range res.Operations {
			if op.Support == protocol.Unsupported {
				continue
			}
			if op.Support != protocol.Supported {
				return review{}, fmt.Errorf("unknown support for %s", op.Op)
			}
			a := r.Required
			if op.Explicit && !op.Removes {
				a = r.ExplicitOnly
			}
			for _, q := range op.Needs {
				if q.Resource != res.ID || q.Op != op.Op {
					return review{}, fmt.Errorf("unbound requirement for %q", res.ID)
				}
				if err := add(a, q, false); err != nil {
					return review{}, err
				}
			}
		}
	}
	if len(r.Required) == 0 {
		return review{}, fmt.Errorf("no Proxmox requirements in this trace")
	}
	effective := acl{}
	for _, path := range slices.Sorted(maps.Keys(i.Effective)) {
		if i.Effective[path] == nil {
			return review{}, fmt.Errorf("unknown effective privileges on %q. Use [] only if there are none", path)
		}
		for _, name := range i.Effective[path] {
			if err := effective.add(path, name); err != nil {
				return review{}, err
			}
		}
	}
	r.ExplicitOnly = difference(r.ExplicitOnly, r.Required)
	r.Missing = difference(r.Required, effective)
	r.Extra = difference(effective, r.Required)
	return r, nil
}

func run(in io.Reader, path string, out io.Writer) error {
	const limit = 16 << 20
	var t caps.Trace
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return fmt.Errorf("trace exceeds 16 MiB")
	}
	if err = json.Unmarshal(data, &t, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	data, err = os.ReadFile(path)
	if err != nil {
		return err
	}
	var i inventory
	if err = json.Unmarshal(data, &i, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	r, err := compare(t, i)
	if err != nil {
		return err
	}
	return json.MarshalWrite(out, r, json.Deterministic(true))
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: acl INVENTORY.json < caps.json")
		os.Exit(2)
	}
	if err := run(os.Stdin, os.Args[1], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
