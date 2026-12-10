package linux

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ieyoukan/mamela/internal/graph"
	"github.com/ieyoukan/mamela/internal/names"
	"github.com/ieyoukan/mamela/internal/safetext"
)

// KindFile is a file on a node, with exactly the declared content, mode, owner and group.
const KindFile graph.Kind = "NodeFile"

// FileSpec says a node has a file at Path with exactly Content (text), Mode, Owner and Group, and
// that the services of Restart are restarted (if they run) and those of Reload reloaded (if they are
// active) after it changes, once the program of Check (one of mamelet's validators: file_check.go)
// accepts it. The resource's name is "<node>/file<path>". The plan shows the whole content; writing
// it needs an approval.
type FileSpec struct {
	Node    string
	Path    string
	Content string
	Mode    string   // four octal digits, "0644" by default
	Owner   string   // a user's name, "root" by default
	Group   string   // a group's name, "root" by default
	Restart []string // services on the node, restarted after a change (systemctl try-restart)
	// Check names the validator mamelet runs once the file is written ("" none: validators): if it
	// fails, the file is put back as it was, and nothing is reloaded or restarted.
	Check string
	// Reload are services on the node, reloaded after a change if they are active (systemctl reload),
	// none of them in Restart.
	Reload []string
}

// Defaults of a file's optional members.
const (
	DefaultMode  = "0644"
	DefaultOwner = "root"
	DefaultGroup = "root"
)

// FileOf is the file a resource declares (nil for a resource of another kind).
func FileOf(r graph.Resource) *FileSpec { s, _ := r.Ext.(*FileSpec); return s }

// FileName is the name of the resource of the file at path on node.
func FileName(node, path string) string { return node + "/file" + path }

type wireFile struct {
	Node    *string `json:"node"`
	Path    *string `json:"path"`
	Content *string `json:"content"`
	// ContentFrom names the file of the declaration's Pome that has the content, instead of content
	// (graph.SpecDecoder.Text): the graph then has the content, as if it had been written in.
	ContentFrom jsontext.Value `json:"contentFrom"`
	Mode        jsontext.Value `json:"mode"`    // optional
	Owner       jsontext.Value `json:"owner"`   // optional
	Group       jsontext.Value `json:"group"`   // optional
	Restart     jsontext.Value `json:"restart"` // optional
	Check       jsontext.Value `json:"check"`   // optional
	Reload      jsontext.Value `json:"reload"`  // optional
}

type canonFile struct {
	Check   string   `json:"check,omitempty"`
	Content string   `json:"content"`
	Group   string   `json:"group"`
	Mode    string   `json:"mode"`
	Node    string   `json:"node"`
	Owner   string   `json:"owner"`
	Path    string   `json:"path"`
	Reload  []string `json:"reload,omitempty"`
	Restart []string `json:"restart,omitempty"`
}

// fileKind is NodeFile in every layer.
var fileKind = kind{
	def: graph.KindDef{
		Kind: KindFile, Order: 9,
		New:      func() any { return &FileSpec{} },
		Decode:   decodeFile,
		Validate: validateFile,
		Canonical: func(spec any) any {
			s := spec.(*FileSpec)
			return canonFile{Check: s.Check, Content: s.Content, Group: s.Group, Mode: s.Mode, Node: s.Node, Owner: s.Owner, Path: s.Path,
				Reload: s.Reload, Restart: s.Restart}
		},
		Node: func(spec any) string { return spec.(*FileSpec).Node },
		Services: func(spec any) []string {
			s := spec.(*FileSpec)
			return append(slices.Clone(s.Restart), s.Reload...)
		},
		Fields: func(spec any) map[string]string {
			s := spec.(*FileSpec)
			return map[string]string{"path": s.Path, "sha256": ContentSHA256(s.Content)}
		},
		Describe: func(spec any) string {
			s := spec.(*FileSpec)
			return fmt.Sprintf("file %s (%d bytes, %s %s:%s) on %s%s", s.Path, len(s.Content), s.Mode, s.Owner, s.Group, s.Node,
				summaryAfterWrite(s.Check, s.Reload, s.Restart))
		},
	},
	claims:       func(r graph.Resource) (string, string, bool) { f := FileOf(r); return f.Node, f.Path, true },
	content:      func(r graph.Resource) int { return len(FileOf(r).Content) },
	warningCodes: []graph.Code{CodeSecret, CodeRestartUndeclared},
	programs:     validatorPrograms(), // its checks (file_check.go)
	codes:        filePlanCodes,
	planner:      filePlanner,
	ops:          []operation{writeFileOp},
	manifest:     fileManifest,
	publish:      publishFiles,
	prune:        pruneFiles,
	protect:      protectFiles,
	observe:      observeFiles,
	act:          actFiles,
	results:      fileResults,
	startGate:    fileStartGate,
	undeclared:   undeclaredFiles,
}

func decodeFile(d *graph.SpecDecoder) any {
	var s wireFile
	if !d.Strict(&s) {
		return nil
	}
	d.Need(s.Node != nil, "node")
	d.Need(s.Path != nil, "path")
	content := d.Text("content", s.Content, s.ContentFrom, MaxContent)
	mode := d.OptionalString(s.Mode, "mode")
	owner := d.OptionalString(s.Owner, "owner")
	group := d.OptionalString(s.Group, "group")
	check := d.OptionalString(s.Check, "check")
	var restart, reload []string
	if s.Restart != nil {
		if string(s.Restart) == "null" || json.Unmarshal(s.Restart, &restart) != nil {
			d.Invalid(graph.CodeWrongType, "restart", "restart is not a list of service names",
				`leave the member out (nothing is restarted), or write a list such as ["nginx"]`)
		}
	}
	if s.Reload != nil {
		if string(s.Reload) == "null" || json.Unmarshal(s.Reload, &reload) != nil {
			d.Invalid(graph.CodeWrongType, "reload", "reload is not a list of service names",
				`leave the member out (nothing is reloaded), or write a list such as ["nginx"]`)
		}
	}
	if !d.OK() {
		return nil
	}
	f := &FileSpec{Node: *s.Node, Path: *s.Path, Content: *content, Mode: DefaultMode, Owner: DefaultOwner, Group: DefaultGroup, Restart: restart, Reload: reload}
	if check != nil {
		if *check == "" {
			d.Invalid(graph.CodeInvalidValue, "check", "check is empty", checkHint())
			return nil
		}
		f.Check = *check
	}
	if mode != nil {
		f.Mode = *mode
	}
	if owner != nil {
		f.Owner = *owner
	}
	if group != nil {
		f.Group = *group
	}
	return f
}

func validateFile(v *graph.Validator, r graph.Resource) {
	s := FileOf(r)
	v.NodeRef(r, s.Node)
	if err := CheckPath(s.Path); err != nil {
		v.Problem(r, graph.CodeInvalidValue, "spec.path", err.Message, err.Hint)
	} else if want := FileName(s.Node, s.Path); r.Name != want {
		v.Problem(r, graph.CodeNameMismatch, "name", fmt.Sprintf("the name should be %q (node/file/path)", want), "")
	}
	switch {
	case len(s.Content) > MaxContent:
		v.Problem(r, graph.CodeInvalidValue, "spec.content", fmt.Sprintf("the content is %d bytes; at most %d", len(s.Content), MaxContent),
			"a larger file is a download pinned by its sha256 (NodeArtifact), not text in the declaration")
	case !utf8.ValidString(s.Content) || strings.ContainsRune(s.Content, 0):
		v.Problem(r, graph.CodeInvalidValue, "spec.content", "the content is not text (UTF-8 without NUL)",
			"a binary file is a download pinned by its sha256 (NodeArtifact)")
	default:
		// The plan shows the whole content, and it is approved as shown: it must show as what it is.
		if f, bad := safetext.Find(s.Content, true); bad {
			v.Problem(r, graph.CodeUnsafeText, "spec.content", "the content has "+f.String(), graph.UnsafeTextHint)
		}
	}
	if _, err := ParseMode(s.Mode); err != nil {
		v.Problem(r, graph.CodeInvalidValue, "spec.mode", err.Error(), `write four octal digits without the special bits, such as "0644" or "0640"`)
	}
	if !ValidAccount(s.Owner) {
		v.Problem(r, graph.CodeInvalidValue, "spec.owner", fmt.Sprintf("%q is not a user's name", s.Owner), `a user's name, such as "root" or "www-data"`)
	}
	if !ValidAccount(s.Group) {
		v.Problem(r, graph.CodeInvalidValue, "spec.group", fmt.Sprintf("%q is not a group's name", s.Group), `a group's name, such as "root" or "www-data"`)
	}
	validateServices(v, r, "spec.restart", s.Restart)
	validateServices(v, r, "spec.reload", s.Reload)
	if why := overlapProblem(s.Restart, s.Reload); why != "" {
		v.Problem(r, graph.CodeInvalidValue, "spec.reload", why,
			"name the service in one of them: reload when the service reads its configuration again on a reload (nginx), restart otherwise")
	}
	if why := checkProblem(s.Check); why != "" {
		v.Problem(r, graph.CodeInvalidValue, "spec.check", why, checkHint())
	}
}

// validateServices checks the services a file restarts or reloads (field): service names, each once,
// and not mamelet.
func validateServices(v *graph.Validator, r graph.Resource, field string, services []string) {
	seen := map[string]bool{}
	for _, svc := range services {
		unit := strings.TrimSuffix(svc, ".service")
		switch {
		case !names.Service(svc):
			v.Problem(r, graph.CodeInvalidValue, field, fmt.Sprintf("%q is not a valid systemd service name", svc),
				`write the unit name without ".service", for example "nginx"`)
		case seen[unit]:
			v.Problem(r, graph.CodeInvalidValue, field, fmt.Sprintf("service %s is named twice", svc), "name each service once")
		case CheckRestart(svc) != "":
			v.Problem(r, graph.CodeInvalidValue, field, CheckRestart(svc),
				"take mamelet out of "+strings.TrimPrefix(field, "spec.")+": mamelet is updated with NodeMamelet (m.mamelet on the node's machine), and reads its configuration when it starts")
		}
		seen[unit] = true
	}
}

// summaryAfterWrite says what happens on the node once a file is written: the check that may put it back,
// and the services reloaded and restarted ("" when nothing does), so that reading a declaration's
// evaluation tells what it touches beyond the file.
func summaryAfterWrite(check string, reload, restart []string) string {
	var parts []string
	if check != "" {
		parts = append(parts, "checked by "+check)
	}
	if len(reload) > 0 {
		parts = append(parts, "reloads "+strings.Join(reload, ", "))
	}
	if len(restart) > 0 {
		parts = append(parts, "restarts "+strings.Join(restart, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return "; " + strings.Join(parts, "; ")
}
