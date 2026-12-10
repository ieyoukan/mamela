package k3sexisting

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ieyoukan/mamela/internal/noderev"
)

// protobuf encoding, for the fake members.
func pbVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func pbUint(b []byte, num int, v uint64) []byte { return pbVarint(pbVarint(b, uint64(num)<<3), v) }

func pbBytes(b []byte, num int, d []byte) []byte {
	b = pbVarint(pbVarint(b, uint64(num)<<3|2), uint64(len(d)))
	return append(b, d...)
}

// statusResponse is a StatusResponse as etcd writes it, with fields mamelet skips (a string, an
// int64, a fixed64 and a fixed32 of unknown numbers).
func statusResponse(id, leader uint64, learner bool, errs ...string) []byte {
	h := pbUint(nil, 1, 0x1234)
	h = pbUint(h, 2, id)
	h = pbUint(h, 3, 42)
	h = pbUint(h, 4, 7)
	b := pbBytes(nil, 1, h)
	b = pbBytes(b, 2, []byte("3.5.21"))
	b = pbUint(b, 3, 1<<20)
	b = pbUint(b, 4, leader)
	b = pbUint(b, 5, 100)
	for _, e := range errs {
		b = pbBytes(b, 8, []byte(e))
	}
	if learner {
		b = pbUint(b, 10, 1)
	}
	b = append(pbVarint(b, 99<<3|1), 1, 2, 3, 4, 5, 6, 7, 8)
	b = append(pbVarint(b, 98<<3|5), 1, 2, 3, 4)
	return b
}

func grpcFrame(msg []byte) []byte {
	return append(binary.BigEndian.AppendUint32([]byte{0}, uint32(len(msg))), msg...)
}

// fakeMember is an etcd member's client port: gRPC only, over HTTP/2 with TLS.
type fakeMember struct {
	name     string
	id       uint64
	leader   uint64
	learner  bool
	errors   []string
	mode     string // how it answers ("": well)
	answerAs uint64 // the member ID its status says, if not its own
	srv      *httptest.Server
	mu       sync.Mutex
	bad      []string // what was wrong with the requests it got
	requests int
}

func newFakeMember(t *testing.T, name string, id, leader uint64) *fakeMember {
	m := &fakeMember{name: name, id: id, leader: leader}
	m.srv = httptest.NewUnstartedServer(http.HandlerFunc(m.serve))
	m.srv.EnableHTTP2 = true
	m.srv.StartTLS()
	t.Cleanup(m.srv.Close)
	return m
}

func (m *fakeMember) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.requests++
	if r.ProtoMajor != 2 || r.Method != http.MethodPost || r.URL.Path != etcdStatusMethod || r.Header.Get("Content-Type") != "application/grpc" ||
		r.Header.Get("Te") != "trailers" || string(body) != "\x00\x00\x00\x00\x00" {
		m.bad = append(m.bad, fmt.Sprintf("%s %s %s ct=%q te=%q body=%x", r.Proto, r.Method, r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("Te"), body))
	}
	mode := m.mode
	m.mu.Unlock()
	if r.ProtoMajor != 2 || r.Header.Get("Content-Type") != "application/grpc" {
		// What etcd's client port answers to anything but gRPC.
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Grpc-Status", "3")
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	id := m.id
	if m.answerAs != 0 {
		id = m.answerAs
	}
	msg := statusResponse(id, m.leader, m.learner, m.errors...)
	frame := grpcFrame(msg)
	switch mode {
	case "unavailable": // Trailers-Only
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Grpc-Status", "14")
		w.Header().Set("Grpc-Message", "etcdserver:%20not%20capable from 192.0.2.10")
		w.WriteHeader(http.StatusOK)
		return
	case "hang":
		<-r.Context().Done()
		return
	case "content-type":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"health":"true"}`))
		return
	case "http-415":
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Grpc-Status", "3")
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	case "truncated":
		frame = frame[:len(frame)-3]
	case "long-frame":
		frame = append(frame, 0, 0)
	case "compressed":
		frame[0] = 1
	case "bad-proto":
		frame = grpcFrame(append(msg, 0x22, 0x10, 0x01)) // field 4 (leader) as 16 bytes, of which 1
	}
	w.Header().Set("Content-Type", "application/grpc")
	w.Header().Set("Trailer", "Grpc-Status, Grpc-Message")
	w.WriteHeader(http.StatusOK)
	w.Write(frame)
	switch mode {
	case "status-trailer":
		w.Header().Set("Grpc-Status", "4")
		w.Header().Set("Grpc-Message", "context deadline exceeded")
	case "no-status":
	default:
		w.Header().Set("Grpc-Status", "0")
	}
}

// fakeGateway is the local member's HTTP API (k3s's 127.0.0.1:2382): the member list and /health.
type fakeGateway struct {
	srv     *httptest.Server
	mu      sync.Mutex
	local   uint64
	members []*fakeMember
	health  string // "" true
	down    bool
	extra   func(*strings.Builder) // more members
}

func newFakeGateway(t *testing.T, local uint64, members ...*fakeMember) *fakeGateway {
	g := &fakeGateway{local: local, members: members}
	g.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v3/cluster/member/list":
			var b strings.Builder
			fmt.Fprintf(&b, `{"header":{"cluster_id":"4660","member_id":"%d","raft_term":"7"},"members":[`, g.local)
			for i, m := range g.members {
				if i > 0 {
					b.WriteString(",")
				}
				learner := ""
				if m.learner {
					learner = `,"isLearner":true`
				}
				fmt.Fprintf(&b, `{"ID":"%d","name":%q,"peerURLs":["https://192.0.2.1%d:2380"],"clientURLs":[%q]%s}`, m.id, m.name, i, m.srv.URL, learner)
			}
			if g.extra != nil {
				g.extra(&b)
			}
			b.WriteString("]}")
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(b.String()))
		case r.Method == http.MethodGet && r.URL.Path == "/health":
			if g.health != "" {
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprintf(w, `{"health":"false","reason":%q}`, g.health)
				return
			}
			w.Write([]byte(`{"health":"true","reason":""}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(g.srv.Close)
	return g
}

// fakeEtcd is a cluster of three members, k3s-2's the local one, k3s-1 the leader.
type fakeEtcd struct {
	gw      *fakeGateway
	members []*fakeMember
	reader  etcdReader
}

func newFakeEtcd(t *testing.T) *fakeEtcd {
	names := []string{"k3s-1-1a2b3c4d", "k3s-2-2b3c4d5e", "k3s-3-3c4d5e6f"}
	var ms []*fakeMember
	for i, n := range names {
		ms = append(ms, newFakeMember(t, n, uint64(0xa1+i)<<56|uint64(i+1), 0xa1<<56|1))
	}
	gw := newFakeGateway(t, ms[1].id, ms...)
	pool := x509.NewCertPool()
	pool.AddCert(gw.srv.Certificate())
	for _, m := range ms {
		pool.AddCert(m.srv.Certificate())
	}
	r := newEtcdReader(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
	t.Cleanup(r.close)
	r.gateway = gw.srv.URL
	r.timeout = 2 * time.Second
	return &fakeEtcd{gw: gw, members: ms, reader: r}
}

func (f *fakeEtcd) read(t *testing.T, peers map[string]EtcdPeer) (*EtcdState, map[string]EtcdPeer) {
	t.Helper()
	e, urls := f.reader.read(context.Background(), peers)
	for _, m := range f.members {
		m.mu.Lock()
		if len(m.bad) > 0 {
			t.Errorf("%s got requests gRPC would not send: %v", m.name, m.bad)
		}
		m.mu.Unlock()
	}
	return e, urls
}

func memberWhy(e *EtcdState, name string) (EtcdMember, bool) {
	for _, m := range e.Members {
		if m.Name == name {
			return m, true
		}
	}
	return EtcdMember{}, false
}

func TestReadAHealthyEtcd(t *testing.T) {
	f := newFakeEtcd(t)
	e, urls := f.read(t, nil)
	if e.Error != "" || !e.Healthy(servers3) || len(e.Members) != 3 || e.Members[0].Name != "k3s-1-1a2b3c4d" {
		t.Fatalf("%+v", e)
	}
	for _, m := range f.members {
		if p := urls[m.name]; p.URL != m.srv.URL || p.ID != m.id || m.requests != 1 {
			t.Errorf("%s: %+v (%d requests)", m.name, p, m.requests)
		}
	}
	// The members' URLs are kept (in the record), never reported.
	if raw := string(encodeExisting(ExistingObserved{Etcd: e})); strings.Contains(raw, "127.0.0.1") || strings.Contains(raw, "https") {
		t.Errorf("the report has an address: %s", raw)
	}
}

// Each way a member's status may fail makes that member not healthy (and only that one), with a
// reason for a person, and no address in it.
func TestAMemberWhoseStatusFailsIsNotHealthy(t *testing.T) {
	for _, c := range []struct {
		mode string
		set  func(m *fakeMember)
		why  string
	}{
		{"unavailable", nil, "grpc-status 14: etcdserver: not capable from <address>"},
		{"status-trailer", nil, "grpc-status 4: context deadline exceeded"},
		{"no-status", nil, "no grpc-status"},
		{"hang", nil, "deadline exceeded"},
		{"content-type", nil, `content-type "application/json" is not gRPC's`},
		{"http-415", nil, "HTTP status 415"},
		{"truncated", nil, "cut short"},
		{"long-frame", nil, "bytes after its message"},
		{"compressed", nil, "flag 1"},
		{"bad-proto", nil, "StatusResponse cannot be read"},
		{"", func(m *fakeMember) { m.leader = 0 }, "it has no leader"},
		{"", func(m *fakeMember) { m.errors = []string{"etcdserver: mvcc: database space exceeded"} }, "database space exceeded"},
		{"", func(m *fakeMember) { m.leader = m.id }, "follows the leader"},
		{"", func(m *fakeMember) { m.answerAs = m.id + 1 }, "answers as member"},
		{"down", func(m *fakeMember) { m.srv.Close() }, "its status cannot be read"},
	} {
		t.Run(c.mode+c.why, func(t *testing.T) {
			f := newFakeEtcd(t)
			if c.mode == "hang" {
				f.reader.timeout = 200 * time.Millisecond
			}
			sick := f.members[2]
			sick.mode = c.mode
			if c.set != nil {
				c.set(sick)
			}
			e, _ := f.read(t, nil)
			if e.Error != "" || e.Healthy(servers3) || e.HealthyCount() != 2 {
				t.Fatalf("%+v", e)
			}
			m, _ := memberWhy(e, sick.name)
			if m.Healthy || !strings.Contains(m.why, c.why) || strings.Contains(m.why, "192.0.2") {
				t.Errorf("%+v: want %q", m, c.why)
			}
		})
	}
}

// The local member's leader is the one every member must follow; without it, the one they all agree
// on. A leader that is no listed member, or members that disagree, make none healthy.
func TestEveryMemberFollowsTheSameLeader(t *testing.T) {
	f := newFakeEtcd(t)
	f.members[1].mode = "unavailable" // the local member's status
	e, _ := f.read(t, nil)
	if e.HealthyCount() != 2 || e.Members[1].Healthy {
		t.Errorf("the others agree on a leader: %+v", e)
	}
	f = newFakeEtcd(t)
	f.members[1].mode = "unavailable"
	f.members[2].leader = f.members[2].id
	if e, _ := f.read(t, nil); e.HealthyCount() != 0 || !strings.Contains(e.Members[0].why, "do not agree") {
		t.Errorf("%+v", e)
	}
	f = newFakeEtcd(t)
	for _, m := range f.members {
		m.leader = 0xdead
	}
	if e, _ := f.read(t, nil); e.HealthyCount() != 0 || !strings.Contains(e.Members[0].why, "not a listed member") {
		t.Errorf("%+v", e)
	}
}

// etcd's own /health on the gateway (a linearizable read) is the local member's health too.
func TestTheLocalHealthCounts(t *testing.T) {
	f := newFakeEtcd(t)
	f.gw.health = "RAFT NO LEADER"
	e, _ := f.read(t, nil)
	if m := e.Members[1]; m.Healthy || !strings.Contains(m.why, "RAFT NO LEADER") || e.HealthyCount() != 2 {
		t.Errorf("%+v", e)
	}
}

func TestTheMemberListMustBeReadable(t *testing.T) {
	f := newFakeEtcd(t)
	f.gw.down = true
	if e, urls := f.read(t, nil); !strings.HasPrefix(e.Error, "the member list cannot be read") || urls != nil {
		t.Errorf("%+v", e)
	}
	// No ID for the answering member, or one that is not listed: not read.
	f = newFakeEtcd(t)
	f.gw.local = 77
	if e, _ := f.read(t, nil); !strings.Contains(e.Error, "which listed member") {
		t.Errorf("%+v", e)
	}
	// More than MaxEtcdMembers: not read (and nobody asked).
	f = newFakeEtcd(t)
	f.gw.extra = func(b *strings.Builder) {
		for i := range MaxEtcdMembers {
			fmt.Fprintf(b, `,{"ID":"%d","name":"k3s-x%d-0000000%d","clientURLs":["https://k3s.example.internal:2379"]}`, 900+i, i, i)
		}
	}
	if e, _ := f.read(t, nil); !strings.Contains(e.Error, "more than the 9") || f.members[0].requests != 0 {
		t.Errorf("%+v", e)
	}
	// No gateway known (its address is not k3s's own): not read, and why.
	f = newFakeEtcd(t)
	f.reader.gateway, f.reader.gatewayErr = "", fmt.Errorf("config.yaml sets etcd's listen-client-http-urls")
	if e, _ := f.read(t, nil); !strings.Contains(e.Error, "listen-client-http-urls") {
		t.Errorf("%+v", e)
	}
}

// When the local member does not answer, the members an earlier look found are asked directly.
func TestThePeersAreAskedWhenTheLocalMemberIsDown(t *testing.T) {
	f := newFakeEtcd(t)
	_, peers := f.read(t, nil)
	f.gw.down = true
	f.members[1].srv.Close() // this server's own member
	e, got := f.read(t, peers)
	if e.Error != "" || len(got) != 3 || e.HealthyCount() != 2 || e.Members[1].Healthy || !e.Members[0].Healthy || !e.Members[2].Healthy {
		t.Errorf("%+v", e)
	}
	// A peer that answers as another member, or peers that do not agree on the leader: not healthy.
	f.members[2].id++
	if e, _ := f.read(t, peers); e.Members[2].Healthy || !strings.Contains(e.Members[2].why, "answers as member") || !e.Members[0].Healthy {
		t.Errorf("%+v", e)
	}
	f.members[2].id--
	f.members[2].leader = 5
	if e, _ := f.read(t, peers); e.HealthyCount() != 0 {
		t.Errorf("%+v", e)
	}
}

func TestALearnerIsSeen(t *testing.T) {
	f := newFakeEtcd(t)
	f.members[2].learner = true
	e, _ := f.read(t, nil)
	if !e.Members[2].Learner || e.Healthy(servers3) || !strings.Contains(e.Membership(servers3), "is a learner") {
		t.Errorf("%+v", e)
	}
}

// The upgrade of a server, with etcd read as on a real k3s server (the gateway and gRPC): it goes on
// with a healthy etcd, and is refused, with nothing changed, when a member is down, when the members
// are not the declared servers, or when one is a learner.
func TestUpgradeWithEtcdReadOverGRPC(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(e *fakeEtcd)
		want string
	}{
		{"healthy", nil, ""},
		{"a member down", func(e *fakeEtcd) { e.members[0].srv.Close() }, "etcd members not healthy: k3s-1-1a2b3c4d (its status cannot be read"},
		{"a member without a leader", func(e *fakeEtcd) { e.members[2].leader = 0 }, "etcd members not healthy: k3s-3-3c4d5e6f (it has no leader)"},
		{"another member", func(e *fakeEtcd) { e.members[2].name = "k3s-9-3c4d5e6f" }, "no member is the server k3s-3's; member k3s-9-3c4d5e6f is no declared server's"},
		{"a learner", func(e *fakeEtcd) { e.members[2].learner = true }, "member k3s-3-3c4d5e6f is a learner"},
		{"local health", func(e *fakeEtcd) { e.gw.health = "RAFT NO LEADER" }, "its etcd member k3s-2-2b3c4d5e is not healthy (etcd's /health says it is not healthy: RAFT NO LEADER)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeNode(t, "k3s-2", "server")
			e := newFakeEtcd(t)
			if c.set != nil {
				c.set(e)
			}
			etcdProbe = func(ctx context.Context, _ system, peers map[string]EtcdPeer) (*EtcdState, map[string]EtcdPeer) {
				return e.reader.read(ctx, peers)
			}
			outcome, detail, changed := f.upgrade(op1)
			if c.want == "" {
				if outcome != noderev.OutcomeDone || !changed || f.onDisk() != newVer || f.restarts() != 1 {
					t.Fatalf("%s: %s", outcome, detail)
				}
				if r := f.record(); r != nil {
					t.Errorf("record %+v", r)
				}
				return
			}
			if outcome != noderev.OutcomeRefused || changed || !strings.Contains(detail, c.want) {
				t.Fatalf("%s %v: %s\nwant %s", outcome, changed, detail, c.want)
			}
			if f.onDisk() != oldVer || f.restarts() != 0 || f.did(progK3s+" etcd-snapshot") || f.record() != nil {
				t.Errorf("binary %s, %d restarts, commands %v", f.onDisk(), f.restarts(), f.commands)
			}
			if strings.Contains(detail, "192.0.2") {
				t.Errorf("the detail has an address: %s", detail)
			}
		})
	}
}

// The peers an upgrade records are the members' URLs and IDs, and a rollback asks them when the
// local member does not answer after the restart.
func TestTheRecordKeepsThePeersIDs(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	e := newFakeEtcd(t)
	etcdProbe = func(ctx context.Context, _ system, peers map[string]EtcdPeer) (*EtcdState, map[string]EtcdPeer) {
		return e.reader.read(ctx, peers)
	}
	var atRestart *upgradeFile
	f.onRestart = func(f *fakeNode) {
		if atRestart == nil {
			atRestart = f.record()
			e.gw.down = true // the local member is down on the new release
			e.members[1].mode = "unavailable"
		} else {
			e.gw.down = false
			e.members[1].mode = ""
		}
	}
	outcome, detail, _ := f.upgrade(op1)
	if atRestart == nil || len(atRestart.Peers) != 3 || atRestart.Peers["k3s-1-1a2b3c4d"].ID != e.members[0].id || atRestart.Peers["k3s-1-1a2b3c4d"].URL != e.members[0].srv.URL {
		t.Fatalf("the record at the restart: %+v", atRestart)
	}
	if outcome != noderev.OutcomeFailed || !strings.Contains(detail, "well again") || f.onDisk() != oldVer || f.restarts() != 2 {
		t.Errorf("%s: %s (binary %s, %d restarts)", outcome, detail, f.onDisk(), f.restarts())
	}
}

func TestProtoFields(t *testing.T) {
	for _, c := range []struct {
		in   []byte
		want uint64
		n    int
		err  string
	}{
		{[]byte{0}, 0, 1, ""},
		{[]byte{0x96, 0x01}, 150, 2, ""},
		{pbVarint(nil, math.MaxUint64), math.MaxUint64, 10, ""},
		{[]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x02}, 0, 0, "overflows"},
		{[]byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01}, 0, 0, "overflows"},
		{[]byte{0x80}, 0, 0, "cut short"},
		{nil, 0, 0, "cut short"},
	} {
		v, n, err := protoVarint(c.in)
		if v != c.want || n != c.n || (err == nil) != (c.err == "") || (err != nil && !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%x: %d %d %v", c.in, v, n, err)
		}
	}
	st, err := parseStatusResponse(statusResponse(0xa1<<56|2, 0xa1<<56|1, true, "a", "b"))
	if err != nil || st.id != 0xa1<<56|2 || st.leader != 0xa1<<56|1 || !st.learner || strings.Join(st.errors, ",") != "a,b" {
		t.Errorf("%+v %v", st, err)
	}
	for name, b := range map[string][]byte{
		"length past the end":   {0x12, 0x05, 'a'},
		"group":                 {0x0b},
		"field 0":               {0x00, 0x01},
		"leader as bytes":       pbBytes(pbBytes(nil, 1, pbUint(nil, 2, 9)), 4, []byte{1}),
		"header as varint":      pbUint(nil, 1, 9),
		"member_id as bytes":    pbBytes(nil, 1, pbBytes(nil, 2, []byte{1})),
		"no member ID":          pbUint(nil, 4, 1),
		"fixed64 cut short":     {0x09, 1, 2, 3},
		"errors as varint":      pbUint(pbBytes(nil, 1, pbUint(nil, 2, 9)), 8, 1),
		"truncated header":      {0x0a, 0x02, 0x10},
		"a varint in a header ": {0x0a, 0x01, 0x10},
	} {
		if _, err := parseStatusResponse(b); err == nil {
			t.Errorf("%s: %x read", name, b)
		}
	}
	if _, err := parseStatusResponse(nil); err == nil || !strings.Contains(err.Error(), "no member ID") {
		t.Errorf("an empty StatusResponse: %v", err)
	}
	for name, b := range map[string][]byte{
		"short header": {0, 0, 0},
		"compressed":   {1, 0, 0, 0, 0},
		"cut short":    {0, 0, 0, 0, 3, 1},
		"too large":    {0, 0, 2, 0, 0},
		"two messages": append(grpcFrame([]byte{1}), grpcFrame([]byte{1})...),
	} {
		if _, err := grpcMessage(b); err == nil {
			t.Errorf("%s: %x read", name, b)
		}
	}
	if m, err := grpcMessage(grpcFrame(nil)); err != nil || len(m) != 0 {
		t.Errorf("an empty message: %x %v", m, err)
	}
}

func TestGRPCContentType(t *testing.T) {
	for ct, ok := range map[string]bool{"application/grpc": true, "application/grpc+proto": true, "application/grpc; charset=utf-8": true,
		"application/grpc+json": false, "application/json": false, "": false, "application/grpcx": false} {
		if isGRPCContentType(ct) != ok {
			t.Errorf("%q", ct)
		}
	}
}

// The unit the install script writes on a joining server with a token file (as measured on a real
// cluster, with an example address), and an agent's of the same name.
const measuredServerUnit = `[Unit]
Description=Lightweight Kubernetes
Documentation=https://k3s.io
Wants=network-online.target
After=network-online.target

[Install]
WantedBy=multi-user.target

[Service]
Type=notify
ExecStartPre=/bin/sh -xc '! /usr/bin/systemctl is-enabled --quiet nm-cloud-setup.service'
ExecStartPre=-/sbin/modprobe br_netfilter
ExecStartPre=-/sbin/modprobe overlay
ExecStart=/usr/local/bin/k3s server --server https://192.0.2.10:6443 --config /etc/rancher/k3s/config.yaml --token-file /etc/rancher/k3s/cluster-token
KillMode=process
Delegate=yes
LimitNOFILE=1048576
LimitNPROC=infinity
LimitCORE=infinity
TasksMax=infinity
TimeoutStartSec=0
Restart=always
RestartSec=5s
`

func TestTheInstallScriptsUnitIsRecognised(t *testing.T) {
	u := ParseUnit(measuredServerUnit)
	if u.Origin != originInstall || u.Mode != "server" || u.JoinSHA256 != JoinDigest("https://192.0.2.10:6443") || u.ClusterInit {
		t.Errorf("%+v", u)
	}
	agent := strings.Replace(measuredServerUnit, "k3s server --server", "k3s agent --server", 1)
	if u := ParseUnit(agent); u.Origin != originInstall || u.Mode != "agent" {
		t.Errorf("%+v", u)
	}
	if u := ParseUnit(installServerUnit); u.Origin != originInstall {
		t.Errorf("the older install script's unit: %+v", u)
	}
	for name, text := range map[string]string{
		"another program":       strings.Replace(measuredServerUnit, "ExecStart=/usr/local/bin/k3s", "ExecStart=/opt/k3s", 1),
		"another description":   strings.Replace(measuredServerUnit, "Description=Lightweight Kubernetes", "Description=k3s", 1),
		"no documentation":      strings.Replace(measuredServerUnit, "Documentation=https://k3s.io\n", "", 1),
		"documentation in text": "[Service]\n# Description=Lightweight Kubernetes Documentation=https://k3s.io\nExecStart=/usr/local/bin/k3s server\n",
	} {
		if u := ParseUnit(text); u.Origin != originOther {
			t.Errorf("%s: %+v", name, u)
		}
	}
}

func TestWhereTheLocalEtcdIsRead(t *testing.T) {
	f := newFakeNode(t, "k3s-2", "server")
	s := system{f.sys}
	if u, err := s.etcdGateway(); u != "https://127.0.0.1:2382" || err != nil {
		t.Errorf("%s %v", u, err)
	}
	f.write(k3sUnit, []byte(measuredServerUnit), 0o644)
	if u, err := s.etcdGateway(); u != etcdGatewayURL || err != nil {
		t.Errorf("--config of the default file: %s %v", u, err)
	}
	f.write(k3sConfigDir+"/50-etcd.yaml", []byte("etcd-arg:\n  - \"listen-client-http-urls=https://127.0.0.1:2399\"\n"), 0o600)
	if u, err := s.etcdGateway(); u != "" || err == nil || !strings.Contains(err.Error(), k3sConfigDir+"/50-etcd.yaml sets etcd's listen-client-http-urls") {
		t.Errorf("%s %v", u, err)
	}
	g := newFakeNode(t, "k3s-2", "server")
	g.write(k3sUnit, []byte(strings.Replace(measuredServerUnit, "--config /etc/rancher/k3s/config.yaml", "--config /etc/k3s.yaml", 1)), 0o644)
	if _, err := (system{g.sys}).etcdGateway(); err == nil || !strings.Contains(err.Error(), "names the config file /etc/k3s.yaml") {
		t.Errorf("%v", err)
	}
	if _, err := (system{g.sys}).k3sDirs(unitK3s); err == nil {
		t.Errorf("the snapshots' place of another config file")
	}
	h := newFakeNode(t, "k3s-2", "server")
	h.write(k3sUnit, []byte(strings.Replace(measuredServerUnit, "--token-file", "--etcd-arg=listen-client-http-urls=https://127.0.0.1:2399 --token-file", 1)), 0o644)
	if _, err := (system{h.sys}).etcdGateway(); err == nil || !strings.Contains(err.Error(), "the unit k3s sets") {
		t.Errorf("%v", err)
	}
}
