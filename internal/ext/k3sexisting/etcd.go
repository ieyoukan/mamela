package k3sexisting

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// How mamelet reads etcd on a k3s server (ADR 0019). k3s's embedded etcd serves its client port
// (2379) to gRPC only, and its HTTP API (the gateway: JSON, and etcd's own /health) on a port of its
// own bound to the loopback, https://127.0.0.1:2382 (etcd's listen-client-http-urls). So mamelet
// reads the member list and the local member's health from the gateway, and asks each member,
// at the client URL the list gives (gRPC only, the other servers' gateways being bound to their own
// loopback), for its status with one unary gRPC call over HTTP/2: Maintenance/Status. Every call
// is bounded (EtcdCallTimeout), and whatever cannot be read is not healthy.

// etcdGatewayURL is where k3s serves the local member's HTTP API (k3s sets etcd's
// listen-client-http-urls to it). A k3s that sets listen-client-http-urls itself (etcd-arg) is not
// read: mamelet does not guess where it listens.
const etcdGatewayURL = "https://127.0.0.1:2382"

// etcdStatusMethod is the gRPC method mamelet calls on each member (etcd's api/etcdserverpb).
const etcdStatusMethod = "/etcdserverpb.Maintenance/Status"

// maxGRPCMessage is the largest StatusResponse mamelet reads (one is about a hundred bytes).
const maxGRPCMessage = 64 << 10

// EtcdPeer is an etcd member's client URL and its ID, as the local member listed it: kept in
// mamelet's record of an upgrade (never reported), to ask the members when the local one does not
// answer.
type EtcdPeer struct {
	URL string `json:"url"`
	ID  uint64 `json:"id"`
}

// etcdReader reads etcd as a k3s server sees it: the local member's gateway with http (HTTP/1.1),
// each member's client URL with grpc (HTTP/2 only). Both present the server's etcd client
// certificate and trust only etcd's server CA.
type etcdReader struct {
	gateway string // "" when it cannot be resolved (gatewayErr says why)
	// gatewayErr is why the gateway is not known.
	gatewayErr error
	http       *http.Client
	grpc       *http.Client
	timeout    time.Duration
}

// memberStatus is what a member says of itself (StatusResponse).
type memberStatus struct {
	id      uint64 // its member ID (the header's member_id)
	leader  uint64 // the leader it follows (0: none)
	learner bool
	errors  []string // its alarms, and "no leader"
}

// read reads etcd: the members (names, learners) and whether each is healthy. A member is healthy
// when its Status answers with its own ID as listed, no errors and the same leader as the local
// member's (a member of the list), and, for the local member, etcd's /health is true too. When the
// local member's list cannot be read and peers (an earlier look's) are known, it asks those instead:
// each is healthy when its Status answers with its ID and the leader every one that answers agrees
// on. It returns the members' client URLs and IDs as listed (or the peers it asked).
func (r etcdReader) read(ctx context.Context, peers map[string]EtcdPeer) (*EtcdState, map[string]EtcdPeer) {
	list, err := r.memberList(ctx)
	if err != nil {
		if len(peers) == 0 {
			return &EtcdState{Error: "the member list cannot be read: " + redact(err.Error())}, nil
		}
		return r.askPeers(ctx, peers), peers
	}
	if len(list.Members) == 0 {
		return &EtcdState{Error: "the member list has no member"}, nil
	}
	if len(list.Members) > MaxEtcdMembers {
		return &EtcdState{Error: fmt.Sprintf("etcd has %d members, more than the %d mamelet asks for their health", len(list.Members), MaxEtcdMembers)}, nil
	}
	local := uint64(list.Header.MemberID)
	if local == 0 {
		local = uint64(list.Header.MemberIDCamel)
	}
	ids := map[uint64]bool{}
	for _, m := range list.Members {
		if m.ID == 0 || ids[uint64(m.ID)] {
			return &EtcdState{Error: "the member list has a member without an ID, or two with the same"}, nil
		}
		ids[uint64(m.ID)] = true
	}
	if local == 0 || !ids[local] {
		return &EtcdState{Error: "the member list does not say which listed member answered it"}, nil
	}
	members := slices.Clone(list.Members)
	slices.SortFunc(members, func(a, b listedMember) int { return strings.Compare(a.Name, b.Name) })

	statuses := make([]memberStatus, len(members))
	why := make([]string, len(members))
	urls := map[string]EtcdPeer{}
	for i, m := range members {
		u := clientURL(m.ClientURLs)
		if u == "" {
			why[i] = "it lists no https client URL"
			continue
		}
		urls[m.Name] = EtcdPeer{URL: u, ID: uint64(m.ID)}
		st, err := r.status(ctx, u)
		switch {
		case err != nil:
			why[i] = "its status cannot be read: " + redact(err.Error())
		case st.id != uint64(m.ID):
			why[i] = fmt.Sprintf("its client URL answers as member %x, not %x", st.id, uint64(m.ID))
		case len(st.errors) > 0:
			why[i] = "it says: " + redact(strings.Join(st.errors, "; "))
		case st.leader == 0:
			why[i] = "it has no leader"
		default:
			statuses[i] = st
		}
	}
	// The leader: the local member's, else the one every other member that answers agrees on.
	var leader uint64
	for i, m := range members {
		if uint64(m.ID) == local && why[i] == "" {
			leader = statuses[i].leader
		}
	}
	if leader == 0 {
		leader = agreedLeader(statuses, why)
	}
	healthOK, healthWhy := r.health(ctx)
	e := &EtcdState{}
	for i, m := range members {
		em := EtcdMember{Name: m.Name, Learner: m.IsLearner}
		switch {
		case why[i] != "":
			em.why = why[i]
		case leader == 0:
			em.why = "the members do not agree on a leader"
		case !ids[leader]:
			em.why = fmt.Sprintf("the leader %x is not a listed member", leader)
		case statuses[i].leader != leader:
			em.why = fmt.Sprintf("it follows the leader %x, not %x", statuses[i].leader, leader)
		case uint64(m.ID) == local && !healthOK:
			em.why = "etcd's /health says it is not healthy: " + healthWhy
		default:
			em.Healthy = true
		}
		e.Members = append(e.Members, em)
	}
	return e, urls
}

// askPeers asks the members at peers (an earlier look's) for their status, when the local member's
// list cannot be read: each is healthy when it answers with its ID, no errors, and the leader every
// member that answers agrees on.
func (r etcdReader) askPeers(ctx context.Context, peers map[string]EtcdPeer) *EtcdState {
	names := slices.Sorted(maps.Keys(peers))
	if len(names) > MaxEtcdMembers {
		names = names[:MaxEtcdMembers]
	}
	statuses := make([]memberStatus, len(names))
	why := make([]string, len(names))
	for i, name := range names {
		p := peers[name]
		st, err := r.status(ctx, p.URL)
		switch {
		case err != nil:
			why[i] = "its status cannot be read: " + redact(err.Error())
		case p.ID != 0 && st.id != p.ID:
			why[i] = fmt.Sprintf("its client URL answers as member %x, not %x", st.id, p.ID)
		case len(st.errors) > 0:
			why[i] = "it says: " + redact(strings.Join(st.errors, "; "))
		case st.leader == 0:
			why[i] = "it has no leader"
		default:
			statuses[i] = st
		}
	}
	leader := agreedLeader(statuses, why)
	e := &EtcdState{}
	for i, name := range names {
		em := EtcdMember{Name: name}
		switch {
		case why[i] != "":
			em.why = why[i]
		case leader == 0:
			em.why = "the members do not agree on a leader"
		default:
			em.Healthy, em.Learner = true, statuses[i].learner
		}
		e.Members = append(e.Members, em)
	}
	return e
}

// agreedLeader is the leader every member that answered follows (0 when none answered, or they do
// not agree).
func agreedLeader(statuses []memberStatus, why []string) uint64 {
	var leader uint64
	for i, st := range statuses {
		if why[i] != "" {
			continue
		}
		switch {
		case leader == 0:
			leader = st.leader
		case st.leader != leader:
			return 0
		}
	}
	return leader
}

// clientURL is the first https client URL of a member, as a base URL (no path, query or user).
func clientURL(urls []string) string {
	for _, s := range urls {
		u, err := url.Parse(s)
		if err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" {
			return "https://" + u.Host
		}
	}
	return ""
}

// etcdUint is a uint64 of etcd's JSON gateway: a string of digits (as protobuf's JSON writes a
// uint64), or a number.
type etcdUint uint64

func (u *etcdUint) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return fmt.Errorf("%q is not an etcd ID", s)
	}
	*u = etcdUint(n)
	return nil
}

type listedMember struct {
	ID         etcdUint `json:"ID,case:ignore"`
	Name       string   `json:"name"`
	ClientURLs []string `json:"clientURLs"`
	IsLearner  bool     `json:"isLearner"`
}

type memberList struct {
	Header struct {
		MemberID      etcdUint `json:"member_id"`
		MemberIDCamel etcdUint `json:"memberId"`
	} `json:"header"`
	Members []listedMember `json:"members"`
}

// memberList asks the local member's gateway for the members.
func (r etcdReader) memberList(ctx context.Context) (memberList, error) {
	var list memberList
	if r.gateway == "" {
		if r.gatewayErr != nil {
			return list, r.gatewayErr
		}
		return list, errors.New("the local member's HTTP API is not known")
	}
	err := r.gatewayCall(ctx, http.MethodPost, "/v3/cluster/member/list", &list)
	return list, err
}

// health asks the local member's gateway for etcd's own /health (the member has a leader and
// answers a linearizable read): whether it is true, and why not.
func (r etcdReader) health(ctx context.Context) (bool, string) {
	if r.gateway == "" {
		return false, "the local member's HTTP API is not known"
	}
	var h struct {
		Health string `json:"health"`
		Reason string `json:"reason"`
	}
	if err := r.gatewayCall(ctx, http.MethodGet, "/health", &h); err != nil {
		return false, redact(err.Error())
	}
	if h.Health != "true" {
		if h.Reason == "" {
			h.Reason = "health " + strconv.Quote(h.Health)
		}
		return false, redact(h.Reason)
	}
	return true, ""
}

func (r etcdReader) gatewayCall(ctx context.Context, method, path string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader("{}")
	}
	req, err := http.NewRequestWithContext(ctx, method, r.gateway+path, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	// etcd's /health answers 503 with its JSON when the member is not healthy.
	if resp.StatusCode != http.StatusOK && !(path == "/health" && resp.StatusCode == http.StatusServiceUnavailable) {
		return fmt.Errorf("%s %s: HTTP status %d", method, path, resp.StatusCode)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s %s: the answer is not etcd's JSON: %w", method, path, err)
	}
	return nil
}

// status calls etcd's Maintenance/Status on the member at base (its client URL), as gRPC does: an
// HTTP/2 POST of one gRPC message (a 5-byte header, a zero flag and the length, then the empty
// StatusRequest), and an answer of HTTP 200, content-type application/grpc, one uncompressed
// message (the StatusResponse) and grpc-status 0 (in the trailers, or in the headers of an answer
// without a body).
func (r etcdReader) status(ctx context.Context, base string) (memberStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(base, "/")+etcdStatusMethod, bytes.NewReader(make([]byte, 5)))
	if err != nil {
		return memberStatus{}, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("Te", "trailers")
	resp, err := r.grpc.Do(req)
	if err != nil {
		return memberStatus{}, err
	}
	defer resp.Body.Close()
	if resp.ProtoMajor != 2 {
		return memberStatus{}, fmt.Errorf("it answered over %s, not HTTP/2", resp.Proto)
	}
	if resp.StatusCode != http.StatusOK {
		return memberStatus{}, fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !isGRPCContentType(ct) {
		return memberStatus{}, fmt.Errorf("content-type %q is not gRPC's", ct)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxGRPCMessage+6))
	if err != nil {
		return memberStatus{}, err
	}
	code, msg := resp.Trailer.Get("Grpc-Status"), resp.Trailer.Get("Grpc-Message")
	if code == "" {
		code, msg = resp.Header.Get("Grpc-Status"), resp.Header.Get("Grpc-Message")
	}
	switch {
	case code == "":
		return memberStatus{}, errors.New("the answer has no grpc-status")
	case code != "0":
		if m, err := url.PathUnescape(msg); err == nil {
			msg = m
		}
		if r := []rune(msg); len(r) > 200 {
			msg = string(r[:200]) + "…"
		}
		return memberStatus{}, fmt.Errorf("grpc-status %s: %s", code, msg)
	}
	m, err := grpcMessage(body)
	if err != nil {
		return memberStatus{}, err
	}
	return parseStatusResponse(m)
}

// isGRPCContentType is whether ct is gRPC's: application/grpc, or application/grpc+proto (or ;...).
func isGRPCContentType(ct string) bool {
	rest, ok := strings.CutPrefix(ct, "application/grpc")
	return ok && (rest == "" || rest == "+proto" || strings.HasPrefix(rest, ";") || strings.HasPrefix(rest, "+proto;"))
}

// grpcMessage is the one message of a gRPC body: the flag 0 (not compressed), a big-endian uint32
// length, and exactly that many bytes.
func grpcMessage(b []byte) ([]byte, error) {
	if len(b) < 5 {
		return nil, fmt.Errorf("the gRPC message is cut short (%d bytes)", len(b))
	}
	if b[0] != 0 {
		return nil, fmt.Errorf("the gRPC message has the flag %d (compressed?), not 0", b[0])
	}
	n := binary.BigEndian.Uint32(b[1:5])
	switch {
	case n > maxGRPCMessage:
		return nil, fmt.Errorf("the gRPC message says it has %d bytes, more than %d", n, maxGRPCMessage)
	case uint64(len(b)-5) < uint64(n):
		return nil, fmt.Errorf("the gRPC message is cut short (%d of %d bytes)", len(b)-5, n)
	case uint64(len(b)-5) > uint64(n):
		return nil, fmt.Errorf("the gRPC answer has %d bytes after its message", uint64(len(b)-5)-uint64(n))
	}
	return b[5:], nil
}

// The fields of etcd's StatusResponse and ResponseHeader mamelet reads (api/etcdserverpb/rpc.proto).
const (
	statusHeader   = 1  // ResponseHeader header
	statusLeader   = 4  // uint64 leader
	statusErrors   = 8  // repeated string errors
	statusLearner  = 10 // bool isLearner
	headerMemberID = 2  // uint64 member_id
)

// parseStatusResponse reads a StatusResponse: its header's member_id, leader, errors and isLearner.
// Other fields are skipped; one of these with another wire type is an error.
func parseStatusResponse(b []byte) (memberStatus, error) {
	var st memberStatus
	err := protoFields(b, func(f protoField) error {
		switch f.num {
		case statusHeader:
			if f.wire != wireBytes {
				return fmt.Errorf("field %d of StatusResponse has wire type %d", f.num, f.wire)
			}
			return protoFields(f.data, func(h protoField) error {
				if h.num != headerMemberID {
					return nil
				}
				if h.wire != wireVarint {
					return fmt.Errorf("member_id of ResponseHeader has wire type %d", h.wire)
				}
				st.id = h.varint
				return nil
			})
		case statusLeader, statusLearner:
			if f.wire != wireVarint {
				return fmt.Errorf("field %d of StatusResponse has wire type %d", f.num, f.wire)
			}
			if f.num == statusLeader {
				st.leader = f.varint
			} else {
				st.learner = f.varint != 0
			}
		case statusErrors:
			if f.wire != wireBytes {
				return fmt.Errorf("field %d of StatusResponse has wire type %d", f.num, f.wire)
			}
			st.errors = append(st.errors, string(f.data))
		}
		return nil
	})
	if err != nil {
		return memberStatus{}, fmt.Errorf("the StatusResponse cannot be read: %w", err)
	}
	if st.id == 0 {
		return memberStatus{}, errors.New("the StatusResponse has no member ID")
	}
	return st, nil
}

// Protocol buffers' wire types.
const (
	wireVarint = 0
	wireI64    = 1
	wireBytes  = 2
	wireI32    = 5
)

// protoField is one field of a protocol buffers message: its number and wire type, and its value
// (varint for a varint, data for bytes; the fixed-size values are skipped).
type protoField struct {
	num    uint64
	wire   int
	varint uint64
	data   []byte
}

// protoFields calls f with each field of the message b, in order. A truncated or malformed message
// (a varint over 10 bytes or 64 bits, a length past the end, field number 0, a group) is an error.
func protoFields(b []byte, f func(protoField) error) error {
	for len(b) > 0 {
		key, n, err := protoVarint(b)
		if err != nil {
			return err
		}
		b = b[n:]
		fld := protoField{num: key >> 3, wire: int(key & 7)}
		if fld.num == 0 || fld.num > 1<<29-1 {
			return fmt.Errorf("field number %d", fld.num)
		}
		switch fld.wire {
		case wireVarint:
			v, n, err := protoVarint(b)
			if err != nil {
				return err
			}
			fld.varint, b = v, b[n:]
		case wireI64, wireI32:
			size := 8
			if fld.wire == wireI32 {
				size = 4
			}
			if len(b) < size {
				return errors.New("a fixed-size field is cut short")
			}
			b = b[size:]
		case wireBytes:
			l, n, err := protoVarint(b)
			if err != nil {
				return err
			}
			b = b[n:]
			if l > uint64(len(b)) {
				return fmt.Errorf("a field of %d bytes has only %d left", l, len(b))
			}
			fld.data, b = b[:l], b[l:]
		default:
			return fmt.Errorf("wire type %d", fld.wire)
		}
		if err := f(fld); err != nil {
			return err
		}
	}
	return nil
}

// protoVarint reads a varint at the start of b: its value and its length.
func protoVarint(b []byte) (uint64, int, error) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		if i == 9 && c > 1 {
			return 0, 0, errors.New("a varint overflows 64 bits")
		}
		v |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, i + 1, nil
		}
	}
	if len(b) >= 10 {
		return 0, 0, errors.New("a varint is longer than 10 bytes")
	}
	return 0, 0, errors.New("a varint is cut short")
}
