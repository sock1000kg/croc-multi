// V1d: the sender moving receivers between the hub and croc 1-1, with the
// real in-memory hub and authenticated links, and a fake croc child.
package multisend

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/crypt"
	"github.com/schollz/croc/v11/src/multidirect"
	"github.com/schollz/croc/v11/src/multihub"
	"github.com/schollz/croc/v11/src/multisession"
	"github.com/schollz/croc/v11/src/multispool"
	"github.com/schollz/croc/v11/src/multiwire"
)

// fakeChild replaces directSend: it records each start and reports status
// bytes from its rate until ctx ends.
type fakeChild struct {
	mu       sync.Mutex
	secrets  []string
	rate     int64 // bytes per status line
	stopped  chan string
	statusAt time.Duration
	path     string // the path it reports
}

func newFakeChild(t *testing.T, rate int64) *fakeChild {
	f := &fakeChild{rate: rate, stopped: make(chan string, 8), statusAt: 20 * time.Millisecond, path: "lan"}
	old := directSend
	directSend = f.send
	t.Cleanup(func() { directSend = old })
	return f
}

func (f *fakeChild) send(ctx context.Context, o multidirect.Options, onStatus func(multidirect.Status)) error {
	f.mu.Lock()
	f.secrets = append(f.secrets, o.Secret)
	f.mu.Unlock()
	var sent int64
	tick := time.NewTicker(f.statusAt)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			f.stopped <- o.Secret
			return ctx.Err()
		case <-tick.C:
			sent += f.rate
			onStatus(multidirect.Status{Path: f.path, Bytes: sent})
		}
	}
}

// waitSecret waits until the child has been started with secret ("": any):
// the sender starts it in a goroutine, so "direct" can reach the receiver
// first.
func (f *fakeChild) waitSecret(t *testing.T, secret string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for got := f.lastSecret(); got == "" || secret != "" && got != secret; got = f.lastSecret() {
		if time.Now().After(deadline) {
			t.Fatalf("secret %q, child got %q", secret, f.lastSecret())
		}
		time.Sleep(time.Millisecond)
	}
}

func (f *fakeChild) lastSecret() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.secrets) == 0 {
		return ""
	}
	return f.secrets[len(f.secrets)-1]
}

// addrConn is a hub-side Conn that reports addr as the client's address, as
// a relay socket reports the client's public IP.
type addrConn struct {
	multiwire.Conn
	addr string
}

func (c addrConn) RemoteAddr() string { return c.addr }

// directRoom is memoryRoom with STATS every statsEvery. A client connected
// with a non-empty addr shows that address to the hub.
func directRoom(t *testing.T, ctx context.Context, maxReceivers int, total int64, statsEvery time.Duration) func(multiwire.Role, string) *multisession.Link {
	hub := multihub.New(multihub.Config{MaxReceivers: maxReceivers, StallTimeout: 5 * time.Second, StatsInterval: statsEvery, Spool: multispool.Config{Dir: t.TempDir()}})
	return func(role multiwire.Role, addr string) *multisession.Link {
		t.Helper()
		c, s := multihub.Pipe()
		if addr != "" {
			s = addrConn{s, addr}
		}
		go hub.Serve("multi:test", s)
		size := int64(0)
		if role == multiwire.RoleSender {
			size = total
		}
		l, err := multisession.NewLink(ctx, c, role, maxReceivers, size)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
}

// directFixture is one sender session plus helpers to play receivers.
type directFixture struct {
	t       *testing.T
	ctx     context.Context
	connect func(multiwire.Role, string) *multisession.Link
	data    []byte
	key     []byte
	events  chan PeerProgress
	sent    chan error
}

const directCode = "room-correct-words"

func startDirectSession(t *testing.T, ctx context.Context, receivers int, mode string, size int, statsEvery time.Duration, with ...func(*SendOptions)) *directFixture {
	t.Helper()
	f := &directFixture{t: t, ctx: ctx, connect: directRoom(t, ctx, receivers, int64(size), statsEvery),
		data: make([]byte, size), key: bytes.Repeat([]byte{5}, 32), events: make(chan PeerProgress, 4096), sent: make(chan error, 1)}
	if _, err := rand.Read(f.data); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(source, f.data, 0o600); err != nil {
		t.Fatal(err)
	}
	session := multisession.Session{DataKey: f.key, ChunkSize: multiwire.ChunkSize, TotalSize: int64(size),
		Files: []multisession.FileEntry{{Idx: 0, Path: "file", Size: int64(size)}}}
	sender := f.connect(multiwire.RoleSender, "")
	opts := SendOptions{Files: []string{source}, Receivers: receivers, RouteMode: mode,
		Progress: func(p PeerProgress) { f.events <- p },
		direct:   directPlan{ok: true, paths: []string{source}}}
	for _, w := range with {
		w(&opts)
	}
	go func() { f.sent <- sendSession(ctx, sender, directCode, session, opts) }()
	return f
}

// wait returns the next event with this state and member (0: any member).
func (f *directFixture) wait(state string, id uint16) PeerProgress {
	f.t.Helper()
	for {
		select {
		case p := <-f.events:
			if p.State == state && (id == 0 || p.ID == id) {
				return p
			}
		case err := <-f.sent:
			f.t.Fatalf("sender exited before %s: %v", state, err)
		case <-f.ctx.Done():
			f.t.Fatalf("timed out waiting for %s (member %d)", state, id)
		}
	}
}

// fakeReceiver speaks the receiver's side of the protocol by hand.
type fakeReceiver struct {
	f     *directFixture
	link  *multisession.Link
	token []byte
	ctrl  chan multiwire.Control
	data  chan *multiwire.ChunkRecord // nil record: file end
}

func (f *directFixture) join(rid int) *fakeReceiver {
	f.t.Helper()
	return f.joinFrom(rid, "")
}

// joinFrom joins with addr as the receiver's public address ("": none).
func (f *directFixture) joinFrom(rid int, addr string) *fakeReceiver {
	f.t.Helper()
	l := f.connect(multiwire.RoleReceiver, addr)
	s, err := multisession.JoinSession(f.ctx, l, directCode, fmt.Sprint("peer", rid))
	if err != nil {
		f.t.Fatal(err)
	}
	r := &fakeReceiver{f: f, link: l, token: s.DoneToken, ctrl: make(chan multiwire.Control, 16), data: make(chan *multiwire.ChunkRecord)}
	aead, err := crypt.NewAESGCM(f.key)
	if err != nil {
		f.t.Fatal(err)
	}
	go func() {
		for {
			fr, err := l.RecvContext(f.ctx)
			if err != nil {
				return
			}
			if fr.Type != multiwire.TypeData {
				continue
			}
			b, err := crypt.DecryptAEAD(fr.Payload, aead)
			if err != nil {
				return
			}
			_, chunk, _, err := multiwire.DecodeRecord(b)
			if err != nil {
				return
			}
			select {
			case r.data <- chunk:
			case <-f.ctx.Done():
				return
			}
		}
	}()
	go func() {
		for {
			fr, err := l.RecvPeer(f.ctx, multiwire.SenderID)
			if err != nil {
				return
			}
			var c multiwire.Control
			if json.Unmarshal(fr.Payload, &c) == nil {
				r.ctrl <- c
			}
		}
	}()
	r.send(multiwire.Control{Type: multiwire.ControlReady, ReceiverID: fmt.Sprintf("%032x", rid)})
	return r
}

func (r *fakeReceiver) send(c multiwire.Control) {
	r.f.t.Helper()
	b, _ := json.Marshal(c)
	if err := r.link.Send(multiwire.Frame{Type: multiwire.TypeDirect, To: multiwire.SenderID, Payload: b}); err != nil {
		r.f.t.Fatal(err)
	}
}

func (r *fakeReceiver) expect(typ string) multiwire.Control {
	r.f.t.Helper()
	select {
	case c := <-r.ctrl:
		if c.Type != typ {
			r.f.t.Fatalf("got control %+v, want %s", c, typ)
		}
		return c
	case <-r.f.ctx.Done():
		r.f.t.Fatalf("no %s control", typ)
	}
	return multiwire.Control{}
}

// readAll reads DATA until the file end, checking every chunk, with delay
// between chunks (a slow receiver).
func (r *fakeReceiver) readAll(delay time.Duration) {
	r.f.t.Helper()
	for {
		select {
		case c := <-r.data:
			if c == nil {
				return
			}
			end := int(c.Offset) + len(c.Data)
			if !bytes.Equal(c.Data, r.f.data[c.Offset:end]) {
				r.f.t.Fatalf("wrong chunk at %d", c.Offset)
			}
			if end == len(r.f.data) {
				return
			}
			time.Sleep(delay)
		case <-r.f.ctx.Done():
			r.f.t.Fatal("DATA stopped")
		}
	}
}

func (r *fakeReceiver) done() {
	ok := true
	r.send(multiwire.Control{Type: multiwire.ControlDone, OK: &ok, Token: r.token})
}

// --route direct: everyone moves right after ready (no START, so no DATA),
// the croc child is started before "direct" arrives, and the result comes
// over the hub as done with a token. The child is stopped after done.
func TestRouteDirectMovesEveryone(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	child := newFakeChild(t, 1000)
	f := startDirectSession(t, ctx, 2, RouteModeDirect, 3*multiwire.ChunkSize, time.Second)
	for i := range 2 {
		r := f.join(i + 1)
		started := f.wait("started", r.link.MemberID())
		if started.Route != RouteDirect {
			t.Fatalf("route %q, want 1-1", started.Route)
		}
		if started.Reason != ReasonRouteDirect {
			t.Fatalf("reason %q, want %q", started.Reason, ReasonRouteDirect)
		}
		c := r.expect(multiwire.ControlDirect)
		if c.Secret == "" {
			t.Fatal("direct without a secret")
		}
		child.waitSecret(t, c.Secret)
		if p := f.wait("receiving", r.link.MemberID()); p.Path != "lan" || p.Bytes <= 0 {
			t.Fatalf("1-1 progress %+v", p)
		}
		r.done()
		f.wait("done", r.link.MemberID())
		select {
		case s := <-child.stopped:
			if s != c.Secret {
				t.Fatal("another child was stopped")
			}
		case <-ctx.Done():
			t.Fatal("croc child not stopped after done")
		}
		select {
		case <-r.data:
			t.Fatal("DATA reached a receiver on 1-1")
		default:
		}
	}
	if err := <-f.sent; err != nil {
		t.Fatal(err)
	}
}

// ready{direct-failed} (D22): the sender stops the child and STARTs the hub
// from the receiver's resume point; the slot stays on the hub.
func TestDirectFailedBackToHub(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	child := newFakeChild(t, 1000)
	f := startDirectSession(t, ctx, 1, RouteModeAuto, 4*multiwire.ChunkSize, time.Second, func(o *SendOptions) {
		o.publicHost = "203.0.113.7"
	})
	r := f.joinFrom(1, "203.0.113.7:51000")
	id := r.link.MemberID()
	f.wait("started", id)
	r.expect(multiwire.ControlDirect)
	r.send(multiwire.Control{Type: multiwire.ControlReady, ReceiverID: fmt.Sprintf("%032x", 1), Reason: multiwire.ReasonDirectFailed,
		Resume: []multiwire.FileResume{{Idx: 0, FirstGap: 2 * multiwire.ChunkSize}}})
	if p := f.wait("started", id); p.Route != RouteHub || p.Reason != ReasonFailed {
		t.Fatalf("route %q after direct-failed (reason %q)", p.Route, p.Reason)
	}
	<-child.stopped
	c := <-r.data
	if c == nil || c.Offset != 2*multiwire.ChunkSize {
		t.Fatalf("hub did not resume at the first gap: %+v", c)
	}
	r.readAll(0)
	r.done()
	if err := <-f.sent; err != nil {
		t.Fatal(err)
	}
}

// --route auto (D23-D25), with the timings shrunk: a slow receiver on a
// fast upload is moved to 1-1; its child makes no progress, so 15 s (here
// checkAfter) later it is moved back, resumes on the hub and stays there.
func TestAutoMovesSlowReceiverAndBack(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for _, v := range []struct {
		p   *time.Duration
		val time.Duration
	}{{&rateWindow, 300 * time.Millisecond}, {&decideEvery, 100 * time.Millisecond}, {&checkAfter, 400 * time.Millisecond}, {&minHubLeft, 0}} {
		old := *v.p
		*v.p = v.val
		t.Cleanup(func() { *v.p = old })
	}
	child := newFakeChild(t, 0) // 1-1 gets nowhere: keepDirect says no
	f := startDirectSession(t, ctx, 1, RouteModeAuto, 400*multiwire.ChunkSize, 50*time.Millisecond)
	f.wait("uploaded", 0)
	r := f.join(1)
	id := r.link.MemberID()
	if p := f.wait("started", id); p.Route != RouteHub {
		t.Fatalf("first route %q", p.Route)
	}
	moved := make(chan struct{})
	go func() {
		defer close(moved)
		for {
			select {
			case c := <-r.data:
				if c == nil {
					return
				}
				time.Sleep(5 * time.Millisecond) // ~6 MB/s, far below the in-memory upload
			case <-ctx.Done():
				return
			}
			select {
			case <-r.ctrl:
				return // put back below
			default:
			}
		}
	}()
	if p := f.wait("started", id); p.Route != RouteDirect || p.Reason != ReasonFaster {
		t.Fatalf("second route %q, want 1-1 (reason %q)", p.Route, p.Reason)
	}
	<-moved
	child.waitSecret(t, "")
	r.expect(multiwire.ControlHub)
	<-child.stopped
	r.send(multiwire.Control{Type: multiwire.ControlReady, ReceiverID: fmt.Sprintf("%032x", 1)})
	if p := f.wait("started", id); p.Route != RouteHub || p.Reason != ReasonSlower {
		t.Fatalf("route after the check %q, want hub (reason %q)", p.Route, p.Reason)
	}
	// Drain what was queued before the move, then read the restart from 0.
	for c := range r.data {
		if c != nil && c.Offset == 0 {
			break
		}
	}
	r.readAll(0)
	r.done()
	if err := <-f.sent; err != nil {
		t.Fatal(err)
	}
	child.mu.Lock()
	defer child.mu.Unlock()
	if len(child.secrets) != 1 {
		t.Fatalf("moved %d times, want once", len(child.secrets))
	}
}

// The croc 1-1 child gets its code from SendOptions.DirectCode (the CLI
// makes one that maps to croc's fastest public relay, like croc send), and a
// random code if DirectCode fails.
func TestDirectCodeFromOptions(t *testing.T) {
	for name, v := range map[string]struct {
		code func(context.Context) (string, error)
		want string // "": any non-empty code
	}{
		"fastest relay": {func(context.Context) (string, error) { return "tiger-lamp-orbit", nil }, "tiger-lamp-orbit"},
		"probe failed":  {func(context.Context) (string, error) { return "", errors.New("no relay answered") }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			child := newFakeChild(t, 1000)
			f := startDirectSession(t, ctx, 1, RouteModeDirect, 3*multiwire.ChunkSize, time.Second,
				func(o *SendOptions) { o.DirectCode = v.code })
			r := f.join(1)
			c := r.expect(multiwire.ControlDirect)
			if c.Secret == "" || v.want != "" && c.Secret != v.want {
				t.Fatalf("direct secret %q, want %q", c.Secret, v.want)
			}
			child.waitSecret(t, c.Secret)
		})
	}
}

func TestSameNetwork(t *testing.T) {
	for _, v := range []struct {
		a, b string
		want bool
	}{
		{"203.0.113.7", "203.0.113.7", true},
		{"203.0.113.7", "203.0.113.8", false},
		{"::ffff:203.0.113.7", "203.0.113.7", true},
		{"2001:db8:1:2::10", "2001:db8:1:2:abcd::1", true}, // same /64
		{"2001:db8:1:2::10", "2001:db8:1:3::10", false},
		{"2001:db8:1:2::10", "203.0.113.7", false},
		{"127.0.0.1", "127.0.0.1", false}, // a relay on this machine
		{"::1", "::1", false},
		{"", "", false},
		{"203.0.113.7", "", false},
		{"pipe", "pipe", false},
	} {
		if got := sameNetwork(v.a, v.b); got != v.want {
			t.Errorf("sameNetwork(%q, %q) = %v, want %v", v.a, v.b, got, v.want)
		}
	}
}

// sameNetSession is an auto session whose sender the relay saw at
// 203.0.113.7, with short rate windows and the D26 check after 400 ms.
func sameNetSession(t *testing.T, ctx context.Context, receivers int) *directFixture {
	for _, v := range []struct {
		p   *time.Duration
		val time.Duration
	}{{&rateWindow, 300 * time.Millisecond}, {&checkAfter, 400 * time.Millisecond}, {&decideEvery, time.Hour}} {
		old := *v.p
		*v.p = v.val
		t.Cleanup(func() { *v.p = old })
	}
	return startDirectSession(t, ctx, receivers, RouteModeAuto, 400*multiwire.ChunkSize, 50*time.Millisecond,
		func(o *SendOptions) { o.publicHost = "203.0.113.7" })
}

// D26: a receiver with the sender's public IP goes to croc 1-1 at once, with
// no hub rate to compare, and stays there because the child took the LAN at
// a speed the hub cannot beat. A receiver elsewhere stays on the hub.
func TestSameNetworkMovesToLAN(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	child := newFakeChild(t, 1<<30) // far above anything the in-memory hub does
	f := sameNetSession(t, ctx, 2)

	far := f.joinFrom(2, "198.51.100.9:40000")
	if p := f.wait("started", far.link.MemberID()); p.Route != RouteHub {
		t.Fatalf("receiver on another network: route %q, want hub", p.Route)
	}
	near := f.joinFrom(1, "203.0.113.7:51000")
	if p := f.wait("started", near.link.MemberID()); p.Route != RouteDirect || p.Reason != ReasonSameNetwork {
		t.Fatalf("receiver on the sender's network: route %q, want 1-1 (reason %q)", p.Route, p.Reason)
	}
	c := near.expect(multiwire.ControlDirect)
	child.waitSecret(t, c.Secret)
	// Past the check (400 ms, and the sender ticks every second): still 1-1.
	select {
	case c := <-near.ctrl:
		t.Fatalf("got %+v: a LAN child was moved back", c)
	case <-time.After(2 * time.Second):
	}
	near.done()
	far.readAll(0)
	far.done()
	if err := <-f.sent; err != nil {
		t.Fatal(err)
	}
	select {
	case <-near.data:
		t.Fatal("DATA reached the receiver on 1-1")
	default:
	}
}

// D26: when the child did not take the LAN (a shared public IP that is not
// one network, such as carrier-grade NAT), the receiver goes back to the
// hub after the check, from where it stopped, and is not moved there again.
func TestSameNetworkWrongGuessBackToHub(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	child := newFakeChild(t, 1000)
	child.path = "relay"
	f := sameNetSession(t, ctx, 1)

	r := f.joinFrom(1, "203.0.113.7:51000")
	id := r.link.MemberID()
	if p := f.wait("started", id); p.Route != RouteDirect || p.Reason != ReasonSameNetwork {
		t.Fatalf("route %q, want 1-1 (reason %q)", p.Route, p.Reason)
	}
	r.expect(multiwire.ControlDirect)
	r.expect(multiwire.ControlHub)
	<-child.stopped
	r.send(multiwire.Control{Type: multiwire.ControlReady, ReceiverID: fmt.Sprintf("%032x", 1)})
	if p := f.wait("started", id); p.Route != RouteHub || p.Reason != ReasonNotLAN {
		t.Fatalf("route after the check %q, want hub (reason %q)", p.Route, p.Reason)
	}
	r.readAll(0)
	r.done()
	if err := <-f.sent; err != nil {
		t.Fatal(err)
	}
	child.mu.Lock()
	defer child.mu.Unlock()
	if len(child.secrets) != 1 {
		t.Fatalf("moved %d times, want once", len(child.secrets))
	}
}

// D26: a child that took the LAN but is clearly slower than the hub (busy
// Wi-Fi) goes back. With nobody else on the hub the reference is x.
func TestSameNetworkSlowLANBackToHub(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	child := newFakeChild(t, 1000) // 50 kB/s on the LAN
	f := sameNetSession(t, ctx, 1)
	f.wait("uploaded", 0) // x is measured during the upload

	r := f.joinFrom(1, "203.0.113.7:51000")
	id := r.link.MemberID()
	if p := f.wait("started", id); p.Route != RouteDirect || p.Reason != ReasonSameNetwork {
		t.Fatalf("route %q, want 1-1 (reason %q)", p.Route, p.Reason)
	}
	r.expect(multiwire.ControlDirect)
	r.expect(multiwire.ControlHub)
	<-child.stopped
	r.send(multiwire.Control{Type: multiwire.ControlReady, ReceiverID: fmt.Sprintf("%032x", 1)})
	if p := f.wait("started", id); p.Route != RouteHub || p.Reason != ReasonSlower {
		t.Fatalf("route after the check %q, want hub (reason %q)", p.Route, p.Reason)
	}
	r.readAll(0)
	r.done()
	if err := <-f.sent; err != nil {
		t.Fatal(err)
	}
}

func TestKeepLAN(t *testing.T) {
	for _, v := range []struct {
		lan, hub float64
		want     bool
	}{
		{100, 100, true}, // equal speed stays
		{70, 100, true},  // a little slower stays (1.5 × 70 ≥ 100)
		{60, 100, false}, // clearly slower goes back
		{100, 0, true},   // nothing to compare with
	} {
		if got := keepLAN(v.lan, v.hub); got != v.want {
			t.Errorf("keepLAN(%v, %v) = %v, want %v", v.lan, v.hub, got, v.want)
		}
	}
}

// D26: when every LAN child of a class is slower than the hub, they go back
// one at a time, checkAfter apart, not all at once.
func TestSameNetworkReturnsOneAtATime(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	newFakeChild(t, 1000) // 50 kB/s each: all below x
	f := sameNetSession(t, ctx, 3)
	f.wait("uploaded", 0)

	type back struct {
		rid int
		at  time.Time
	}
	backs := make(chan back, 3)
	for rid := 1; rid <= 3; rid++ {
		r := f.joinFrom(rid, fmt.Sprintf("203.0.113.7:%d", 51000+rid))
		r.expect(multiwire.ControlDirect)
		go func() {
			select {
			case c := <-r.ctrl:
				if c.Type == multiwire.ControlHub {
					backs <- back{rid, time.Now()}
				}
			case <-ctx.Done():
			}
		}()
	}
	first := <-backs
	select {
	case b := <-backs:
		t.Fatalf("receivers %d and %d went back together", first.rid, b.rid)
	case <-time.After(checkAfter / 2):
	}
	select {
	case b := <-backs:
		if gap := b.at.Sub(first.at); gap < checkAfter {
			t.Fatalf("second return %v after the first, want at least %v", gap, checkAfter)
		}
	case <-ctx.Done():
		t.Fatal("the next slow LAN child never went back")
	}
}
