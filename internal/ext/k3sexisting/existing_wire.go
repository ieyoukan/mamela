package k3sexisting

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ieyoukan/mamela/internal/names"
	"github.com/ieyoukan/mamela/internal/noderev"
)

// ExistingWire is the version of the k3s-existing part of a revision this Control Plane writes and
// this mamelet reads (noderev's ext.go).
const ExistingWire = 1

// ExistingRelease is the mamelet release that brought ExistingWire: the plan names it to a node whose
// mamelet is older (MAM-PLAN-0122).
const ExistingRelease = "0.12.0"

// ActionUpgradeExisting is the action of the one-time grant of an upgrade.
const ActionUpgradeExisting = "upgrade-existing"

// LinksWire is the version of the part a mamelet that knows the CLI links of k3s reads (Member.Links
// and Member.Relink), and lists in its reports; LinksRelease is the mamelet release that brought it.
// The Control Plane still writes the part at ExistingWire: a mamelet of ExistingWire takes it, and
// gets no member of LinksWire (it would refuse the part for a member it does not know), so a node
// whose declaration has no CLI links works with either. Only a node that declares them needs
// LinksRelease (MAM-PLAN-0122 says so).
const (
	LinksWire    = 2
	LinksRelease = "0.12.2"
)

// ActionLinksExisting is the action of the one-time grant that points the CLI links at k3s.
const ActionLinksExisting = "links-existing"

// ExistingPart is the k3s-existing part of a node's revision (Revision.Ext["k3s-existing"]): what
// mamelet observes of the member, and the one-time grant of its upgrade, if any.
type ExistingPart struct {
	// Member is the node as a member of an existing cluster: mamelet observes it as one of this role.
	// The Kubernetes node is the one named as the node (the revision's node).
	Member *Member `json:"member,omitempty"`
}

// Member is what mamelet observes of a member, and the upgrade it may make.
type Member struct {
	Role    string           `json:"role"` // server or agent
	Upgrade *ExistingUpgrade `json:"upgrade,omitempty"`
	// Held: the node is observe-only or protected. It has no upgrade, and mamelet's Recover restarts
	// nothing on it (it keeps this in its record of an upgrade under way).
	Held bool `json:"held,omitzero"`
	// Links are the CLI links of k3s (CLILinks: names in /usr/local/bin, sorted) the declaration says
	// are Mamela's: mamelet observes them (ExistingObserved.Links). Only for a mamelet of LinksWire.
	Links []string `json:"links,omitempty"`
	// Relink is the one-time grant to point links at k3s (none on a held node).
	Relink *LinksChange `json:"relink,omitempty"`
}

// CLILinks are the programs k3s is, besides itself, that the upstream install script links to it in
// /usr/local/bin (`ln -sf k3s /usr/local/bin/<name>`), sorted.
var CLILinks = []string{"crictl", "ctr", "kubectl"}

// binDir is where k3s and its CLI links are.
const binDir = "/usr/local/bin"

// LinkTarget is what mamelet writes as the target of a CLI link: k3s, relative to the link, as the
// install script does. A link whose target is LinkTarget or k3sBinary points at k3s (LinkOK).
const LinkTarget = "k3s"

// LinksChange is an approved, one-time change of CLI links: each points at k3s afterwards, and only
// if its path is still what the plan saw (LinkFrom). Mamelet changes none of them while any is not.
type LinksChange struct {
	Links []LinkFrom   `json:"links"`
	Grant noderev.Once `json:"grant"`
}

// LinkFrom is a CLI link to point at k3s, and what the plan saw at its path: nothing (Target ""),
// or a symbolic link to Target (as written). Mamelet never replaces anything else.
type LinkFrom struct {
	Name   string `json:"name"`
	Target string `json:"target,omitempty"`
}

// ExistingUpgrade is an approved, one-time upgrade of a member: replace the binary whose sha256 is
// Replaces (the one the plan saw) with the release Version whose binary has SHA256, keep the one it
// replaces, restart Unit, and wait for the node to be Ready at Version (and, on a server, for etcd's
// members to be exactly the declared Servers, all healthy). A server first takes the etcd snapshot
// Snapshot. Mamelet checks again, just before, everything the plan's gates checked that it can see
// from the node, and changes nothing while any of it does not hold.
type ExistingUpgrade struct {
	Version  string `json:"version"`
	SHA256   string `json:"sha256"`
	Replaces string `json:"replaces"`
	Unit     string `json:"unit"`
	Snapshot string `json:"snapshot,omitempty"`
	// Servers are the cluster's declared servers (node names, sorted): etcd's whole membership.
	Servers []string `json:"servers,omitempty"`
	// Grant is the core's one-time permission (its deadline is the Control Plane's bookkeeping).
	Grant noderev.Once `json:"grant"`
}

// ExistingObserved is what mamelet reports of a member (Report.Ext["k3s-existing"]). It never has
// the cluster's token, a file's content or an address: the binary and the release it says it is,
// which unit runs k3s and in what mode, whether the unit is the install script's, the join URL and
// cluster-init of the unit and config.yaml, whether k3s runs (and runs the binary on disk), the
// Kubernetes nodes a server sees, etcd's members a server sees, and what mamelet recorded of an
// upgrade it began.
type ExistingObserved struct {
	Binary BinaryState `json:"binary"`
	// Previous is the sha256 of the binary an upgrade kept for a rollback ("" none).
	Previous string      `json:"previous,omitempty"`
	Unit     UnitState   `json:"unit"`
	Config   ConfigState `json:"config"`
	Running  bool        `json:"running,omitzero"`
	// Stale: the process started before the binary on disk was written (it runs another release).
	Stale bool `json:"stale,omitzero"`
	// Nodes are the Kubernetes nodes a running server sees (an agent: its own node, if it can read it).
	Nodes      []NodeState `json:"nodes,omitempty"`
	NodesError string      `json:"nodesError,omitempty"`
	// Etcd is what a running server sees of etcd (nil on an agent).
	Etcd *EtcdState `json:"etcd,omitempty"`
	// Record is an upgrade mamelet began and has not finished (upgrading), or that failed (failed).
	Record *UpgradeRecord `json:"record,omitempty"`
	Error  string         `json:"error,omitempty"`
	// Links are the CLI links the revision names (Member.Links), in its order: what is at each path.
	// Leftovers are the versioned copies of k3s in /usr/local/bin ("k3s-v1.33.6+k3s1"): another
	// installer's, which a link may point at. Mamela never removes them. Both only from a mamelet of
	// LinksWire, and only when the revision names links.
	Links     []LinkState `json:"links,omitempty"`
	Leftovers []string    `json:"leftovers,omitempty"`
}

// What is at the path of a CLI link (LinkState.Type).
const (
	LinkAbsent    = "absent"
	LinkSymlink   = "symlink"
	LinkFile      = "file"
	LinkDirectory = "directory"
	LinkOther     = "other"
)

// LinkState is what is at /usr/local/bin/<Name>: nothing, a symbolic link (its target as written,
// never resolved), a regular file (its sha256), a directory, or something else.
type LinkState struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Target string `json:"target,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	// Elsewhere: nothing is at the path, and the command is at this path of PATH (the install script
	// does not link it then: the link would shadow it).
	Elsewhere string `json:"elsewhere,omitempty"`
	// Error: what is there cannot be read, or a symbolic link's target is not one mamelet reports.
	Error string `json:"error,omitempty"`
}

// LinkOK is whether the path is a symbolic link to k3s.
func (l LinkState) LinkOK() bool {
	return l.Type == LinkSymlink && l.Error == "" && (l.Target == LinkTarget || l.Target == k3sBinary)
}

// linkTargetRe is a symbolic link's target mamelet reports and acts on: a path of plain characters.
// Another target is not reported (it might say anything), and its link is left to a person.
var linkTargetRe = regexp.MustCompile(`^[A-Za-z0-9._+@/-]{1,255}$`)

// leftoverRe is the name of a versioned copy of k3s in /usr/local/bin.
var leftoverRe = regexp.MustCompile(`^k3s-v[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}(\+k3s[0-9]{1,4})?$`)

// maxLeftovers bounds how many leftovers a report lists.
const maxLeftovers = 16

// validLinks is whether names are 1 to 3 CLI links, sorted, each once.
func validLinks(names []string) bool {
	if len(names) < 1 || len(names) > len(CLILinks) || !slices.IsSorted(names) {
		return false
	}
	for i, n := range names {
		if !slices.Contains(CLILinks, n) || (i > 0 && names[i-1] == n) {
			return false
		}
	}
	return true
}

// BinaryState is /usr/local/bin/k3s.
type BinaryState struct {
	SHA256  string `json:"sha256,omitempty"`  // "" when there is none
	Version string `json:"version,omitempty"` // what `k3s --version` says ("v1.33.6+k3s1")
	Error   string `json:"error,omitempty"`
}

// UnitState is the systemd unit that runs k3s.
type UnitState struct {
	Name string `json:"name,omitempty"` // "k3s" or "k3s-agent" ("" none)
	Mode string `json:"mode,omitempty"` // server or agent, from ExecStart
	// Origin says who wrote the unit, as far as its text says: install-script (the upstream install
	// script's form), mamelet (NodeK3s's), or other. Reported, not judged.
	Origin string `json:"origin,omitempty"`
	// JoinSHA256 is JoinDigest of its --server: the plan compares it with the declared join URL's, and
	// never shows a URL the node has (it may have an address).
	JoinSHA256  string `json:"joinSHA256,omitempty"`
	ClusterInit bool   `json:"clusterInit,omitzero"`
}

// ConfigState is /etc/rancher/k3s/config.yaml: only whether it exists, JoinDigest of its top-level
// server, and its cluster-init (never its token, nor anything else).
type ConfigState struct {
	Exists      bool   `json:"exists,omitzero"`
	JoinSHA256  string `json:"joinSHA256,omitempty"`
	ClusterInit bool   `json:"clusterInit,omitzero"`
	Error       string `json:"error,omitempty"`
}

// NodeState is a Kubernetes node.
type NodeState struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Ready   bool   `json:"ready,omitzero"`
}

// EtcdState is etcd as a server sees it: its members and whether each answers healthy.
type EtcdState struct {
	Members []EtcdMember `json:"members,omitempty"`
	Error   string       `json:"error,omitempty"`
}

// EtcdMember is one member of etcd (its name only: not its addresses).
type EtcdMember struct {
	Name    string `json:"name"`
	Healthy bool   `json:"healthy,omitzero"`
	Learner bool   `json:"learner,omitzero"`
	// why it is not healthy, for mamelet's own messages (not reported: no field of the wire).
	why string
}

// Healthy is whether etcd's members are exactly the servers (node names), none a learner, all
// healthy.
func (e *EtcdState) Healthy(servers []string) bool {
	if e == nil || e.Error != "" || len(servers) == 0 || e.Membership(servers) != "" {
		return false
	}
	return e.HealthyCount() == len(e.Members)
}

// memberSuffixRe is what k3s adds to a node's name to name its etcd member ("server-1-1a2b3c4d").
var memberSuffixRe = regexp.MustCompile(`^[0-9a-f]{8}$`)

// MemberOf is whether the etcd member called name is the one of the node: k3s names a member after
// its node (the part of the name before the first dot) and a suffix of 8 hexadecimal digits.
func MemberOf(name, node string) bool {
	short, _, _ := strings.Cut(node, ".")
	rest, ok := strings.CutPrefix(name, short+"-")
	return ok && memberSuffixRe.MatchString(rest)
}

// Membership says how etcd's members are not exactly the servers ("" when they are): every server
// has exactly one member, every member is a server's, and none is a learner.
func (e *EtcdState) Membership(servers []string) string {
	if e == nil || e.Error != "" {
		return "etcd's members are not known"
	}
	var problems []string
	for _, s := range servers {
		n := 0
		for _, m := range e.Members {
			if MemberOf(m.Name, s) {
				n++
			}
		}
		switch {
		case n == 0:
			problems = append(problems, "no member is the server "+s+"'s")
		case n > 1:
			problems = append(problems, fmt.Sprintf("%d members are the server %s's", n, s))
		}
	}
	for _, m := range e.Members {
		if !slices.ContainsFunc(servers, func(s string) bool { return MemberOf(m.Name, s) }) {
			problems = append(problems, "member "+m.Name+" is no declared server's")
		}
		if m.Learner {
			problems = append(problems, "member "+m.Name+" is a learner")
		}
	}
	return strings.Join(problems, "; ")
}

// Names are the members' names, as a list for a person.
func (e *EtcdState) Names() string {
	var ns []string
	if e != nil {
		for _, m := range e.Members {
			ns = append(ns, m.Name)
		}
	}
	if len(ns) == 0 {
		return "none"
	}
	return strings.Join(ns, ", ")
}

// HealthyCount is how many members answer healthy.
func (e *EtcdState) HealthyCount() int {
	n := 0
	if e != nil {
		for _, m := range e.Members {
			if m.Healthy && !m.Learner {
				n++
			}
		}
	}
	return n
}

// UpgradeRecord is what mamelet keeps of an upgrade it began (in its state directory), and reports.
type UpgradeRecord struct {
	State    string `json:"state"` // upgrading or failed
	Version  string `json:"version"`
	SHA256   string `json:"sha256"`
	Replaces string `json:"replaces"`
	Detail   string `json:"detail,omitempty"`
}

// The states of an upgrade record.
const (
	RecordUpgrading = "upgrading"
	RecordFailed    = "failed"
)

// Unit names and origins mamelet knows.
const (
	unitK3s         = "k3s"
	unitK3sAgent    = "k3s-agent"
	originInstall   = "install-script"
	originMamelet   = "mamelet"
	originOther     = "other"
	maxExistingPart = 16 << 10
)

// JoinDigest is what a report says of a join URL: the hex sha256 of the URL without a trailing "/"
// ("" for none). The URL a node joins at may be an address, which a report does not carry.
func JoinDigest(url string) string {
	url = strings.TrimSuffix(url, "/")
	if url == "" {
		return ""
	}
	h := sha256.Sum256([]byte(url))
	return hex.EncodeToString(h[:])
}

// snapshotRe is the name of a snapshot mamelet takes (SnapshotName).
var snapshotRe = regexp.MustCompile(`^mamela-pre-upgrade-v[0-9]{1,4}-[0-9]{1,4}-[0-9]{1,4}(-k3s[0-9]{1,4})?$`)

// SnapshotName is the name of the etcd snapshot a server takes before it is upgraded to version
// (k3s adds the node's name and the time).
func SnapshotName(version string) string {
	r, _ := ParseRelease(version)
	s := fmt.Sprintf("mamela-pre-upgrade-v%d-%d-%d", r.Major, r.Minor, r.Patch)
	if r.HasK3s {
		s += fmt.Sprintf("-k3s%d", r.K3s)
	}
	return s
}

func encodeExisting(v any) jsontext.Value {
	out, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		panic("k3s: encoding failed: " + err.Error())
	}
	return out
}

func decodeExistingStrict(data jsontext.Value, v any) error {
	return json.Unmarshal(data, v, json.RejectUnknownMembers(true))
}

// existingPartOf is the part of a revision (empty when it has none, or one this Control Plane cannot
// read: what replaces it then has no grant of the old one).
func existingPartOf(r *noderev.Revision) ExistingPart {
	var p ExistingPart
	if raw, ok := r.Ext[ExistingName]; ok && decodeExistingStrict(raw, &p) != nil {
		return ExistingPart{}
	}
	return p
}

// setExistingPart puts the part into the revision (and takes it out when it is empty).
func setExistingPart(r *noderev.Revision, p ExistingPart) {
	ext := maps.Clone(r.Ext)
	if ext == nil {
		ext = map[string]jsontext.Value{}
	}
	if p.Member == nil {
		delete(ext, ExistingName)
	} else {
		ext[ExistingName] = encodeExisting(p)
	}
	r.Ext = ext
	if len(ext) == 0 {
		r.Ext = nil
	}
}

func existingGrants(raw jsontext.Value) ([]noderev.Grant, error) {
	var p ExistingPart
	if err := decodeExistingStrict(raw, &p); err != nil {
		return nil, err
	}
	if p.Member == nil {
		return nil, nil
	}
	var out []noderev.Grant
	if u := p.Member.Upgrade; u != nil {
		out = append(out, noderev.Grant{Operation: u.Grant.Operation, Attempt: u.Grant.Attempt, Action: u.Grant.Action, Expires: u.Grant.Expires})
	}
	if l := p.Member.Relink; l != nil {
		out = append(out, noderev.Grant{Operation: l.Grant.Operation, Attempt: l.Grant.Attempt, Action: l.Grant.Action, Expires: l.Grant.Expires})
	}
	return out, nil
}

// existingForMamelet is the part as mamelet gets it at now: an upgrade whose grant has ended is not
// handed out, and no deadline is sent.
func existingForMamelet(raw jsontext.Value, now time.Time) (jsontext.Value, error) {
	var p ExistingPart
	if err := decodeExistingStrict(raw, &p); err != nil {
		return nil, err
	}
	if p.Member != nil && p.Member.Upgrade != nil {
		m := *p.Member
		if g := noderev.HandOut(&m.Upgrade.Grant, now); g != nil {
			u := *m.Upgrade
			u.Grant = *g
			m.Upgrade = &u
		} else {
			m.Upgrade = nil
		}
		p.Member = &m
	}
	if p.Member != nil && p.Member.Relink != nil {
		m := *p.Member
		if g := noderev.HandOut(&m.Relink.Grant, now); g != nil {
			l := *m.Relink
			l.Grant = *g
			m.Relink = &l
		} else {
			m.Relink = nil
		}
		p.Member = &m
	}
	return encodeExisting(p), nil
}

// checkExistingPart is mamelet's check of the part of a verified revision: it refuses a part it
// cannot read, or whose values are not ones it acts on.
func checkExistingPart(raw jsontext.Value) error {
	if len(raw) > maxExistingPart {
		return fmt.Errorf("the k3s-existing part is %d bytes, more than %d", len(raw), maxExistingPart)
	}
	var p ExistingPart
	if err := decodeExistingStrict(raw, &p); err != nil {
		return fmt.Errorf("the k3s-existing part of the revision cannot be read: %w", err)
	}
	if p.Member == nil {
		return errors.New("the k3s-existing part has no member")
	}
	m := p.Member
	if m.Role != noderev.K3sServer && m.Role != noderev.K3sAgent {
		return fmt.Errorf("k3s-existing: role %q is not server or agent", m.Role)
	}
	if m.Held && (m.Upgrade != nil || m.Relink != nil) {
		return errors.New("k3s-existing: a held node has an upgrade or a change of its CLI links")
	}
	if m.Links != nil && !validLinks(m.Links) {
		return fmt.Errorf("k3s-existing: the CLI links %q are not 1 to 3 of %s, sorted, each once", m.Links, strings.Join(CLILinks, ", "))
	}
	if l := m.Relink; l != nil {
		var names []string
		for _, f := range l.Links {
			names = append(names, f.Name)
			if f.Target != "" && !linkTargetRe.MatchString(f.Target) {
				return fmt.Errorf("k3s-existing: the target the plan saw of the CLI link %s is not a plain path", f.Name)
			}
		}
		switch {
		case !validLinks(names):
			return errors.New("k3s-existing: the change of CLI links names 1 to 3 of " + strings.Join(CLILinks, ", ") + ", sorted, each once")
		case slices.ContainsFunc(names, func(n string) bool { return !slices.Contains(m.Links, n) }):
			return errors.New("k3s-existing: the change of CLI links names a link the member does not declare")
		case !noderev.ValidOnce(l.Grant, ActionLinksExisting):
			return errors.New("k3s-existing: the change of CLI links has a grant that is not one for it")
		}
	}
	if u := m.Upgrade; u != nil {
		switch {
		case !names.K3sVersion(u.Version):
			return fmt.Errorf("k3s-existing: %q is not a k3s release", u.Version)
		case !names.SHA256(u.SHA256) || !names.SHA256(u.Replaces):
			return errors.New("k3s-existing: the upgrade's sha256 values are not sha256s")
		case u.SHA256 == u.Replaces:
			return errors.New("k3s-existing: the upgrade replaces a binary with itself")
		case u.Unit != unitK3s && u.Unit != unitK3sAgent:
			return fmt.Errorf("k3s-existing: %q is not a unit of k3s", u.Unit)
		case m.Role == noderev.K3sServer && (!snapshotRe.MatchString(u.Snapshot) || !validServers(u.Servers)):
			return errors.New("k3s-existing: a server's upgrade needs a snapshot name and 1 to 9 servers (node names, sorted, each once)")
		case m.Role == noderev.K3sAgent && (u.Snapshot != "" || len(u.Servers) != 0):
			return errors.New("k3s-existing: an agent's upgrade has no snapshot and no servers")
		case !noderev.ValidOnce(u.Grant, ActionUpgradeExisting):
			return errors.New("k3s-existing: the upgrade's grant is not one for an upgrade")
		}
	}
	return nil
}

// validServers is whether servers are 1 to 9 node names, sorted, each once.
func validServers(servers []string) bool {
	if len(servers) < 1 || len(servers) > 9 || !slices.IsSorted(servers) {
		return false
	}
	for i, s := range servers {
		if !noderev.ValidNode(s) || (i > 0 && servers[i-1] == s) {
			return false
		}
	}
	return true
}
