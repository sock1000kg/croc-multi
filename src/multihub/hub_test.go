package multihub_test

// Behavior tests for the hub (milestone M1a, docs/phan-cong.md; disk buffer,
// START/STOP and no room lock from plan-v2, phan-cong-v2.md §3.3). They use only
// the public API from docs/contracts.md §5.2 (New, Serve, Pipe, Conn) and the
// wire format from §2, so they keep passing however the hub is built inside.

import (
	"bytes"
	"encoding/binary"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/multihub"
	"github.com/schollz/croc/v11/src/multispool"
	"github.com/schollz/croc/v11/src/multiwire"
)

// Short names for the src/multiwire contract values, to keep the tests terse.
const (
	tJoin         = multiwire.TypeJoin
	tJoinAck      = multiwire.TypeJoinAck
	tMemberJoined = multiwire.TypeMemberJoined
	tMemberLeft   = multiwire.TypeMemberLeft
	tDirect       = multiwire.TypeDirect
	tData         = multiwire.TypeData
	tPing         = multiwire.TypePing
	tError        = multiwire.TypeError
	tKick         = multiwire.TypeKick
	tStart        = multiwire.TypeStart
	tStop         = multiwire.TypeStop

	errRoomFull   = multiwire.ErrRoomFull
	errNoSender   = multiwire.ErrNoSender
	errBadFrame   = multiwire.ErrBadFrame
	errSenderGone = multiwire.ErrSenderGone

	roleSender   = uint8(multiwire.RoleSender)
	roleReceiver = uint8(multiwire.RoleReceiver)
	senderID     = multiwire.SenderID
)

const wait = 2 * time.Second

// frame is the hub header (type u8 | flags u8 | from u16 | to u16) + payload,
// with short field names for the tests.
type frame struct {
	typ      uint8
	from, to uint16
	payload  []byte
}

func encode(f frame) []byte {
	b, err := multiwire.Encode(multiwire.Frame{Type: f.typ, From: f.from, To: f.to, Payload: f.payload})
	if err != nil {
		panic(err)
	}
	return b
}

func decode(b []byte) frame {
	f, err := multiwire.Decode(b)
	if err != nil {
		return frame{} // typ 0: never valid, so any expect() on it fails
	}
	return frame{typ: f.Type, from: f.From, to: f.To, payload: f.Payload}
}

// defaultConfig keeps each test's spool files in its own temp dir, so a
// test can check that they are deleted.
func defaultConfig(t *testing.T) multihub.Config {
	return multihub.Config{
		MaxReceivers: 16, StallTimeout: 30 * time.Second,
		// STATS would interleave with the frames the tests expect; only the
		// STATS test turns it on.
		StatsInterval: time.Hour,
		Spool:         multispool.Config{Dir: t.TempDir(), MinFreeBytes: -1},
	}
}

// client is one well-behaved participant: its frames are read in the
// background, so the hub never sees it as a slow reader, and it answers every
// PING with a PING, as contracts.md §2.3 requires.
type client struct {
	t      *testing.T
	conn   multihub.Conn
	frames chan frame // closed when the hub closes the connection
}

// dial connects a raw Conn to the hub. Nothing reads from it.
func dial(t *testing.T, h *multihub.Hub, room string) multihub.Conn {
	t.Helper()
	clientSide, hubSide := multihub.Pipe()
	go h.Serve(room, hubSide)
	t.Cleanup(func() { clientSide.Close() })
	return clientSide
}

func connect(t *testing.T, h *multihub.Hub, room string) *client {
	t.Helper()
	c := &client{t: t, conn: dial(t, h, room), frames: make(chan frame, 4096)}
	go func() {
		defer close(c.frames)
		for {
			raw, err := c.conn.Receive()
			if err != nil {
				return
			}
			f := decode(raw)
			if f.typ == tPing {
				_ = c.conn.Send(encode(frame{typ: tPing}))
				continue
			}
			c.frames <- f
		}
	}()
	return c
}

func (c *client) send(f frame) {
	c.t.Helper()
	if err := c.conn.Send(encode(f)); err != nil {
		c.t.Fatalf("send type %d: %v", f.typ, err)
	}
}

func (c *client) expect(typ uint8) frame {
	c.t.Helper()
	select {
	case f, ok := <-c.frames:
		if !ok {
			c.t.Fatalf("connection closed while waiting for frame type %d", typ)
		}
		if f.typ != typ {
			c.t.Fatalf("got frame type %d (payload %x), want %d", f.typ, f.payload, typ)
		}
		return f
	case <-time.After(wait):
		c.t.Fatalf("timed out waiting for frame type %d", typ)
	}
	return frame{}
}

func (c *client) expectError(code uint8) {
	c.t.Helper()
	if f := c.expect(tError); len(f.payload) == 0 || f.payload[0] != code {
		c.t.Fatalf("got ERROR %x, want code %d", f.payload, code)
	}
}

// expectClosed waits for the hub to close this connection, ignoring frames
// that were already in flight.
func (c *client) expectClosed() {
	c.t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case _, ok := <-c.frames:
			if !ok {
				return
			}
		case <-deadline:
			c.t.Fatal("hub did not close the connection")
		}
	}
}

// joinPayload builds a JOIN the way real clients do (multiwire/join.go).
func joinPayload(role, maxReceivers uint8) []byte {
	if multiwire.Role(role) == multiwire.RoleSender {
		return multiwire.JoinSenderPayload(maxReceivers, 0)
	}
	return multiwire.JoinReceiverPayload()
}

func joinSender(t *testing.T, h *multihub.Hub, room string, maxReceivers uint8) *client {
	t.Helper()
	c := connect(t, h, room)
	c.send(frame{typ: tJoin, payload: joinPayload(roleSender, maxReceivers)})
	if id := ackID(t, c.expect(tJoinAck)); id != senderID {
		t.Fatalf("sender got member ID %d, want %d", id, senderID)
	}
	return c
}

func joinReceiver(t *testing.T, h *multihub.Hub, room string) (*client, uint16) {
	t.Helper()
	c := connect(t, h, room)
	c.send(frame{typ: tJoin, payload: joinPayload(roleReceiver, 0)})
	return c, ackID(t, c.expect(tJoinAck))
}

// ackID reads memberID from a JOIN_ACK payload: version u8 | memberID u16 | max u8.
func ackID(t *testing.T, f frame) uint16 {
	t.Helper()
	if len(f.payload) < 4 {
		t.Fatalf("JOIN_ACK payload too short: %x", f.payload)
	}
	return binary.LittleEndian.Uint16(f.payload[1:3])
}

func u16(id uint16) []byte { return binary.LittleEndian.AppendUint16(nil, id) }

// start asks the hub to stream the room's DATA to member id from record k.
func (c *client) start(id uint16, k uint64) {
	c.t.Helper()
	c.send(frame{typ: tStart, payload: multiwire.StartPayload(id, k)})
}

// expectNothing checks that no frame arrives for a short while.
func (c *client) expectNothing() {
	c.t.Helper()
	select {
	case f, ok := <-c.frames:
		if ok {
			c.t.Fatalf("unexpected frame type %d (payload %q)", f.typ, f.payload)
		}
	case <-time.After(100 * time.Millisecond):
	}
}

func roomName(t *testing.T) string { return "multi:" + t.Name() }

func TestDataReachesEveryReceiver(t *testing.T) {
	h := multihub.New(defaultConfig(t))
	room := roomName(t)
	sender := joinSender(t, h, room, 3)

	var receivers []*client
	for range 3 {
		r, id := joinReceiver(t, h, room)
		if id == senderID {
			t.Fatalf("receiver got the sender's member ID")
		}
		joined := sender.expect(tMemberJoined)
		if got := binary.LittleEndian.Uint16(joined.payload[:2]); got != id {
			t.Fatalf("MEMBER_JOINED for %d, want %d", got, id)
		}
		receivers = append(receivers, r)
		sender.start(id, 0)
	}

	payload := []byte("ciphertext the hub must not touch")
	sender.send(frame{typ: tData, payload: payload})
	for i, r := range receivers {
		f := r.expect(tData)
		if f.from != senderID || !bytes.Equal(f.payload, payload) {
			t.Fatalf("receiver %d got from=%d payload=%q", i, f.from, f.payload)
		}
	}
}

func TestDirectGoesOnlyToItsTarget(t *testing.T) {
	h := multihub.New(defaultConfig(t))
	room := roomName(t)
	sender := joinSender(t, h, room, 2)
	a, aID := joinReceiver(t, h, room)
	b, bID := joinReceiver(t, h, room)
	sender.expect(tMemberJoined)
	sender.expect(tMemberJoined)

	// Receiver -> sender: the hub fills in from, and to is always the sender.
	a.send(frame{typ: tDirect, to: bID, payload: []byte("done")}) // tries to reach b; must not
	if f := sender.expect(tDirect); f.from != aID || string(f.payload) != "done" {
		t.Fatalf("sender got DIRECT from=%d payload=%q", f.from, f.payload)
	}

	// Sender -> one receiver.
	sender.send(frame{typ: tDirect, to: bID, payload: []byte("session")})
	if f := b.expect(tDirect); string(f.payload) != "session" {
		t.Fatalf("b got DIRECT %q", f.payload)
	}

	// a must see neither DIRECT: its next frame is the DATA sent after them.
	sender.start(aID, 0)
	sender.start(bID, 0)
	sender.send(frame{typ: tData, payload: []byte("x")})
	a.expect(tData)
	b.expect(tData)
}

func TestReceiverBeforeSenderGetsNoSender(t *testing.T) {
	h := multihub.New(defaultConfig(t))
	r := connect(t, h, roomName(t))
	r.send(frame{typ: tJoin, payload: joinPayload(roleReceiver, 0)})
	r.expectError(errNoSender)
}

// heldFirstSend holds the hub's first Send on a connection (a sender's
// JOIN_ACK) until release is closed, as a slow spool or network would.
type heldFirstSend struct {
	multihub.Conn
	once    sync.Once
	release chan struct{}
}

func (c *heldFirstSend) Send(b []byte) error {
	c.once.Do(func() { <-c.release })
	return c.Conn.Send(b)
}

// A receiver that joins before the sender has its JOIN_ACK must not reach the
// sender first: a sender whose first frame is MEMBER_JOINED instead of
// JOIN_ACK quits ("relay does not support multi-send").
func TestReceiverJoiningBeforeSenderAck(t *testing.T) {
	h := multihub.New(defaultConfig(t))
	room := roomName(t)
	sender, hubSide := multihub.Pipe()
	t.Cleanup(func() { sender.Close() })
	held := &heldFirstSend{Conn: hubSide, release: make(chan struct{})}
	go h.Serve(room, held)
	if err := sender.Send(encode(frame{typ: tJoin, payload: joinPayload(roleSender, 2)})); err != nil {
		t.Fatal(err)
	}

	// The receiver gets in, or gets no-sender and retries, as a real one does.
	var id uint16
	for id == 0 {
		r := connect(t, h, room)
		r.send(frame{typ: tJoin, payload: joinPayload(roleReceiver, 0)})
		select {
		case f := <-r.frames:
			switch {
			case f.typ == tJoinAck:
				id = ackID(t, f)
			case f.typ != tError || f.payload[0] != errNoSender:
				t.Fatalf("receiver got frame type %d (payload %x)", f.typ, f.payload)
			}
		case <-time.After(wait):
			t.Fatal("no answer to the receiver's JOIN")
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(held.release)

	for _, want := range []uint8{tJoinAck, tMemberJoined} {
		raw, err := sender.Receive()
		if err != nil {
			t.Fatal(err)
		}
		f := decode(raw)
		if f.typ != want {
			t.Fatalf("sender got frame type %d, want %d", f.typ, want)
		}
		if want == tMemberJoined && binary.LittleEndian.Uint16(f.payload) != id {
			t.Fatalf("MEMBER_JOINED for %x, want %d", f.payload, id)
		}
	}
}

func TestRoomFull(t *testing.T) {
	cfg := defaultConfig(t)
	cfg.MaxReceivers = 2
	h := multihub.New(cfg)
	room := roomName(t)
	joinSender(t, h, room, 2)
	joinReceiver(t, h, room)
	joinReceiver(t, h, room)

	extra := connect(t, h, room)
	extra.send(frame{typ: tJoin, payload: joinPayload(roleReceiver, 0)})
	extra.expectError(errRoomFull)
}

// plan-v2 D1/D15: no room lock. A receiver that joins after DATA started is
// served from the spool, from the record the sender STARTs it at, and then
// gets live records as they arrive.
func TestLateReceiverIsServedFromItsStartRecord(t *testing.T) {
	h := multihub.New(defaultConfig(t))
	room := roomName(t)
	sender := joinSender(t, h, room, 3)
	for i := range 3 {
		sender.send(frame{typ: tData, payload: []byte{byte(i)}})
	}

	late, id := joinReceiver(t, h, room)
	sender.expect(tMemberJoined)
	sender.start(id, 1)
	for _, want := range []byte{1, 2} {
		if f := late.expect(tData); !bytes.Equal(f.payload, []byte{want}) || f.from != senderID {
			t.Fatalf("got record %x from %d, want %x", f.payload, f.from, want)
		}
	}
	sender.send(frame{typ: tData, payload: []byte{3}})
	if f := late.expect(tData); !bytes.Equal(f.payload, []byte{3}) {
		t.Fatalf("live record %x, want 03", f.payload)
	}
}

func TestReceiverGetsNoDataUntilStarted(t *testing.T) {
	h := multihub.New(defaultConfig(t))
	room := roomName(t)
	sender := joinSender(t, h, room, 2)
	r, id := joinReceiver(t, h, room)
	sender.expect(tMemberJoined)
	sender.send(frame{typ: tData, payload: []byte("a")})
	r.expectNothing()

	// Control frames still flow to a receiver that is not started.
	sender.send(frame{typ: tDirect, to: id, payload: []byte("pake")})
	r.expect(tDirect)

	sender.start(id, 0)
	r.expect(tData)
}

func TestStopThenStartAgain(t *testing.T) {
	h := multihub.New(defaultConfig(t))
	room := roomName(t)
	sender := joinSender(t, h, room, 1)
	r, id := joinReceiver(t, h, room)
	sender.expect(tMemberJoined)
	sender.start(id, 0)
	sender.send(frame{typ: tData, payload: []byte{0}})
	r.expect(tData)

	sender.send(frame{typ: tStop, payload: multiwire.StopPayload(id)})
	// Make sure the hub handled STOP before more DATA: the DIRECT goes
	// through the same queue as STOP.
	sender.send(frame{typ: tDirect, to: id, payload: []byte("sync")})
	r.expect(tDirect)
	sender.send(frame{typ: tData, payload: []byte{1}})
	sender.send(frame{typ: tData, payload: []byte{2}})
	r.expectNothing()

	// START again replays from the given record.
	sender.start(id, 1)
	for _, want := range []byte{1, 2} {
		if f := r.expect(tData); !bytes.Equal(f.payload, []byte{want}) {
			t.Fatalf("after re-START got %x, want %x", f.payload, want)
		}
	}
}

func TestSenderGetsStatsFromTheStart(t *testing.T) {
	cfg := defaultConfig(t)
	cfg.StatsInterval = 30 * time.Millisecond
	h := multihub.New(cfg)
	room := roomName(t)
	sender := joinSender(t, h, room, 2)
	data := encode(frame{typ: tData, from: senderID, payload: []byte("12345")}) // as stored and delivered
	sender.send(frame{typ: tData, payload: []byte("12345")})

	// No receivers yet: STATS still comes, with the upload counted (D24).
	stats := sender.nextStats(func(s multiwire.Stats) bool { return s.Ingest == uint64(len(data)) })
	if len(stats.Delivered) != 0 {
		t.Fatalf("STATS %+v before anyone joined, want no receivers", stats)
	}

	r, id := joinReceiver(t, h, room)
	sender.expectSkippingStats(tMemberJoined)
	_, idleID := joinReceiver(t, h, room)
	sender.expectSkippingStats(tMemberJoined)
	sender.start(id, 0)
	r.expect(tData)

	stats = sender.nextStats(func(s multiwire.Stats) bool { return s.Delivered[id] == uint64(len(data)) })
	if stats.Ingest != uint64(len(data)) || stats.Delivered[idleID] != 0 {
		t.Fatalf("STATS %+v, want ingest %d and nothing for the unstarted receiver", stats, len(data))
	}
}

// expectSkippingStats is expect for a sender that also gets STATS.
func (c *client) expectSkippingStats(typ uint8) frame {
	c.t.Helper()
	timeout := time.After(wait)
	for {
		select {
		case f, ok := <-c.frames:
			if !ok {
				c.t.Fatalf("connection closed while waiting for frame type %d", typ)
			}
			if f.typ == multiwire.TypeStats {
				continue
			}
			if f.typ != typ {
				c.t.Fatalf("got frame type %d (payload %x), want %d", f.typ, f.payload, typ)
			}
			return f
		case <-timeout:
			c.t.Fatalf("timed out waiting for frame type %d", typ)
		}
	}
}

// nextStats reads STATS until one satisfies ok. Counters only grow, so
// earlier reports may not have caught up yet.
func (c *client) nextStats(ok func(multiwire.Stats) bool) multiwire.Stats {
	c.t.Helper()
	deadline := time.After(wait)
	for {
		stats, err := multiwire.ParseStats(c.expect(multiwire.TypeStats).payload)
		if err != nil {
			c.t.Fatal(err)
		}
		if ok(stats) {
			return stats
		}
		select {
		case <-deadline:
			c.t.Fatalf("no matching STATS; last %+v", stats)
		default:
		}
	}
}

func TestBadStartIsRefusedRoomStays(t *testing.T) {
	h := multihub.New(defaultConfig(t))
	room := roomName(t)
	sender := joinSender(t, h, room, 1)
	r, id := joinReceiver(t, h, room)
	sender.expect(tMemberJoined)
	sender.send(frame{typ: tStart, payload: []byte{1}})
	sender.expectError(errBadFrame)
	sender.start(99, 0) // unknown member: ignored
	sender.start(id, 0)
	sender.send(frame{typ: tData, payload: []byte("x")})
	r.expect(tData)
}

func TestSpoolDeletedWhenSenderLeaves(t *testing.T) {
	cfg := defaultConfig(t)
	h := multihub.New(cfg)
	room := roomName(t)
	sender := joinSender(t, h, room, 1)
	sender.send(frame{typ: tData, payload: []byte("x")})
	r, id := joinReceiver(t, h, room)
	sender.start(id, 0)
	r.expect(tData)
	if files, _ := filepath.Glob(filepath.Join(cfg.Spool.Dir, "*")); len(files) != 1 {
		t.Fatalf("spool files while the room is open: %v", files)
	}
	sender.conn.Close()
	r.expectError(errSenderGone)
	r.expectClosed()
	if files, _ := filepath.Glob(filepath.Join(cfg.Spool.Dir, "*")); len(files) != 0 {
		t.Fatalf("spool files left after the sender left: %v", files)
	}
}

func TestOversizeJoinIsRefused(t *testing.T) {
	cfg := defaultConfig(t)
	cfg.Spool.MaxRoomBytes = multispool.Reservation(1 << 20)
	h := multihub.New(cfg)
	room := roomName(t)
	c := connect(t, h, room)
	c.send(frame{typ: tJoin, payload: multiwire.JoinSenderPayload(1, 2<<20)})
	if f := c.expect(tError); f.payload[0] != errBadFrame || !strings.Contains(string(f.payload[1:]), "larger than this relay's buffer") {
		t.Fatalf("got ERROR %q", f.payload)
	}
	c.expectClosed()

	// The room name is free again, and a JOIN that fits gets in.
	ok := connect(t, h, room)
	ok.send(frame{typ: tJoin, payload: multiwire.JoinSenderPayload(1, 1<<20)})
	ok.expect(tJoinAck)
}

func TestDataBeyondJoinSizeClosesRoom(t *testing.T) {
	h := multihub.New(defaultConfig(t))
	room := roomName(t)
	sender := joinSender(t, h, room, 1) // announces 0 bytes: 1 MiB of overhead allowed
	chunk := make([]byte, 60<<10)
	for range 20 {
		if err := sender.conn.Send(encode(frame{typ: tData, payload: chunk})); err != nil {
			break
		}
	}
	sender.expectError(errBadFrame)
	sender.expectClosed()
}

func TestKickClosesConnectionAndFreesSlot(t *testing.T) {
	cfg := defaultConfig(t)
	cfg.MaxReceivers = 1
	h := multihub.New(cfg)
	room := roomName(t)
	sender := joinSender(t, h, room, 1)
	r, id := joinReceiver(t, h, room)
	sender.expect(tMemberJoined)

	// KICK payload: memberID u16 | reason u8 (0 = refused).
	sender.send(frame{typ: tKick, payload: append(u16(id), 0)})
	r.expectClosed()

	// The only slot is free again, and the new member's DATA arrives normally.
	// (All Pipe connections share one "address", like users behind one NAT.)
	again, againID := joinReceiver(t, h, room)
	sender.start(againID, 0)
	sender.send(frame{typ: tData, payload: []byte("x")})
	again.expect(tData)
}

func TestReceiverCannotActAsSender(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    frame
	}{
		{"DATA", frame{typ: tData, payload: []byte("x")}},
		{"KICK", frame{typ: tKick, payload: append(u16(senderID), 0)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := multihub.New(defaultConfig(t))
			room := roomName(t)
			joinSender(t, h, room, 2)
			r, _ := joinReceiver(t, h, room)
			r.send(tc.f)
			r.expectError(errBadFrame)
		})
	}
}

func TestSenderLeavingClosesRoom(t *testing.T) {
	h := multihub.New(defaultConfig(t))
	room := roomName(t)
	sender := joinSender(t, h, room, 2)
	r, _ := joinReceiver(t, h, room)
	sender.expect(tMemberJoined)

	sender.conn.Close()
	r.expectError(errSenderGone)
	r.expectClosed()
}

// A receiver that stops reading never slows the sender or the others: the
// sender's DATA goes to the spool, and only the stuck receiver's own Send
// blocks, until StallTimeout drops it.
func TestStalledReceiverIsDroppedOthersFinish(t *testing.T) {
	cfg := defaultConfig(t)
	cfg.StallTimeout = 300 * time.Millisecond
	h := multihub.New(cfg)
	room := roomName(t)
	sender := joinSender(t, h, room, 3)
	good1, id1 := joinReceiver(t, h, room)
	good2, id2 := joinReceiver(t, h, room)

	// The stalled receiver reads its JOIN_ACK and then never reads again.
	stuck := dial(t, h, room)
	if err := stuck.Send(encode(frame{typ: tJoin, payload: joinPayload(roleReceiver, 0)})); err != nil {
		t.Fatal(err)
	}
	raw, err := stuck.Receive()
	if err != nil {
		t.Fatal(err)
	}
	stuckID := ackID(t, decode(raw))
	for range 3 {
		sender.expect(tMemberJoined)
	}
	for _, id := range []uint16{id1, id2, stuckID} {
		sender.start(id, 0)
	}

	const n = 200
	start := time.Now()
	chunk := make([]byte, 1024)
	for range n {
		sender.send(frame{typ: tData, payload: chunk})
	}
	if d := time.Since(start); d > cfg.StallTimeout {
		t.Fatalf("the sender was held back by the stuck receiver (%v)", d)
	}
	for _, r := range []*client{good1, good2} {
		for range n {
			r.expect(tData)
		}
	}

	// MEMBER_LEFT payload: memberID u16 | reason u8 (1 = kicked for being slow).
	left := sender.expect(tMemberLeft)
	if want := append(u16(stuckID), 1); !bytes.Equal(left.payload, want) {
		t.Fatalf("MEMBER_LEFT payload %x, want %x", left.payload, want)
	}
}

func TestSilentClientIsDroppedAnsweringClientStays(t *testing.T) {
	cfg := defaultConfig(t)
	cfg.PingInterval = 50 * time.Millisecond
	cfg.IdleTimeout = 300 * time.Millisecond
	h := multihub.New(cfg)
	room := roomName(t)
	sender := joinSender(t, h, room, 2)
	good, goodID := joinReceiver(t, h, room)
	sender.expect(tMemberJoined)
	sender.start(goodID, 0)

	// The silent receiver reads everything (so it is not "slow") but never
	// sends anything back, like a client that ignores PING or has gone dead.
	silent := dial(t, h, room)
	if err := silent.Send(encode(frame{typ: tJoin, payload: joinPayload(roleReceiver, 0)})); err != nil {
		t.Fatal(err)
	}
	raw, err := silent.Receive()
	if err != nil {
		t.Fatal(err)
	}
	silentID := ackID(t, decode(raw))
	sender.expect(tMemberJoined)
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			if _, err := silent.Receive(); err != nil {
				return
			}
		}
	}()

	// MEMBER_LEFT payload: memberID u16 | reason u8 (0 = left or connection lost).
	left := sender.expect(tMemberLeft)
	if want := append(u16(silentID), 0); !bytes.Equal(left.payload, want) {
		t.Fatalf("MEMBER_LEFT payload %x, want %x", left.payload, want)
	}
	select {
	case <-closed:
	case <-time.After(wait):
		t.Fatal("hub did not close the silent connection")
	}

	// Several idle timeouts have passed, yet the sender and the receiver that
	// answer PINGs are still connected.
	time.Sleep(2 * cfg.IdleTimeout)
	sender.send(frame{typ: tData, payload: []byte("still here")})
	good.expect(tData)
}

func TestReceiverTakingDataIsNotIdle(t *testing.T) {
	cfg := defaultConfig(t)
	cfg.PingInterval = 50 * time.Millisecond
	cfg.IdleTimeout = 300 * time.Millisecond
	h := multihub.New(cfg)
	room := roomName(t)
	sender := joinSender(t, h, room, 1)

	// This receiver reads everything but never sends a byte back, not even
	// PING replies. While DATA keeps reaching it, it is clearly alive.
	r := dial(t, h, room)
	if err := r.Send(encode(frame{typ: tJoin, payload: joinPayload(roleReceiver, 0)})); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			if _, err := r.Receive(); err != nil {
				return
			}
		}
	}()
	joined := sender.expect(tMemberJoined)
	sender.start(binary.LittleEndian.Uint16(joined.payload), 0)

	// Stream DATA for several idle timeouts.
	for end := time.Now().Add(4 * cfg.IdleTimeout); time.Now().Before(end); {
		sender.send(frame{typ: tData, payload: []byte("chunk")})
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case f := <-sender.frames:
		t.Fatalf("receiver taking DATA was treated as idle: sender got frame type %d", f.typ)
	default:
	}
}

// A frame whose size multiwire.Decode rejects (over 64 KB, or shorter than
// the 6-byte header) is answered with ERROR bad-frame, then the connection is
// closed. src/comm itself accepts frames of several MB, so the hub is the
// only place that enforces the limit.
func TestSenderBadSizeFrameGetsErrorAndClose(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"too large", make([]byte, 1<<20)},
		{"too short", []byte{tData, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := multihub.New(defaultConfig(t))
			room := roomName(t)
			sender := joinSender(t, h, room, 2)
			r, _ := joinReceiver(t, h, room)
			sender.expect(tMemberJoined)

			if err := sender.conn.Send(tc.raw); err != nil {
				t.Fatal(err)
			}
			sender.expectError(errBadFrame)
			sender.expectClosed()

			// The room ends with its sender.
			r.expectError(errSenderGone)
			r.expectClosed()
		})
	}
}

func TestReceiverBadSizeFrameGetsErrorAndIsDropped(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"too large", make([]byte, 1<<20)},
		{"too short", []byte{tDirect, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := multihub.New(defaultConfig(t))
			room := roomName(t)
			sender := joinSender(t, h, room, 2)
			bad, badID := joinReceiver(t, h, room)
			sender.expect(tMemberJoined)
			good, goodID := joinReceiver(t, h, room)
			sender.expect(tMemberJoined)
			sender.start(goodID, 0)

			if err := bad.conn.Send(tc.raw); err != nil {
				t.Fatal(err)
			}
			bad.expectError(errBadFrame)
			bad.expectClosed()

			// MEMBER_LEFT payload: memberID u16 | reason u8.
			left := sender.expect(tMemberLeft)
			if len(left.payload) < 3 || binary.LittleEndian.Uint16(left.payload) != badID {
				t.Fatalf("MEMBER_LEFT %x, want member %d", left.payload, badID)
			}
			if left.payload[2] != multiwire.LeftNetwork {
				t.Fatalf("MEMBER_LEFT reason %d, want LeftNetwork (%d)", left.payload[2], multiwire.LeftNetwork)
			}

			// The other receiver is unaffected.
			sender.send(frame{typ: tData, payload: []byte("x")})
			good.expect(tData)
		})
	}
}
