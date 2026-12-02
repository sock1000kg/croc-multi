// Package multihub is the relay side of croc's 1-to-N multi-send mode (owner:
// D, milestone M1a). The relay (src/tcp/multi_room.go) hands every connection
// that asked for a "multi:" room to Hub.Serve.
//
// A room holds one sender (member ID 1) and up to N receivers (IDs 2, 3, ...).
// The hub only routes; it never decrypts anything:
//
//	DATA        sender → the room's disk buffer → every started receiver
//	START/STOP  sender → hub        (stream the buffer to one receiver from record k / stop)
//	DIRECT      sender ↔ one receiver (PAKE, session key, ready/done/fail)
//	KICK        sender → hub        (close one receiver)
//	MEMBER_JOINED / MEMBER_LEFT     hub → sender
//
// plan-v2 (phan-cong-v2.md §3.3): DATA is appended to the room's spool
// (src/multispool) and never waits for receivers. Each receiver has its own
// writer goroutine that sends its control frames first and otherwise the next
// spool record from where the sender STARTed it, at that receiver's own pace.
// A receiver whose single Send blocks for StallTimeout is dropped; nobody else
// is slowed. The spool is deleted when the sender leaves. Frame layouts live
// in src/multiwire.
package multihub

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/multispool"
	"github.com/schollz/croc/v11/src/multiwire"
)

var (
	errStalled    = errors.New("member stalled")
	errMemberGone = errors.New("member gone")
)

// The hub's frame codec, frame types, error codes and roles all come from
// src/multiwire, the contract shared with the clients.

// encode wraps multiwire.Encode for frames the hub builds. Each one is either
// tiny (ACK, PING, ERROR, MEMBER_*) or re-wraps a payload that already passed
// multiwire.Decode's MaxFrame check with the same 6-byte header, so Encode
// cannot fail here and the error is safe to drop.
func encode(f multiwire.Frame) []byte {
	b, _ := multiwire.Encode(f)
	return b
}

// errorFrame builds an encoded ERROR frame: code u8 | message.
func errorFrame(code uint8, msg string) []byte {
	return encode(multiwire.ErrorFrame(code, msg))
}

// controlQueueLen is how many control items (ACK, DIRECT, PING, ERROR,
// START/STOP) may wait for one receiver's writer. DATA never goes through it.
const controlQueueLen = 64

// item is one entry of a member's control queue. Exactly one field is set,
// except the zero item, which means "close after this" (the sender-gone and
// KICK paths use it).
type item struct {
	frame []byte  // an encoded frame to send
	start *uint64 // START: stream the spool from this record, replacing any current stream
	stop  bool    // STOP: no more DATA until the next START
}

// One connected receiver
type member struct {
	id   uint16
	conn Conn

	// control is drained by the member's writer goroutine, the only place
	// that calls conn.Send. START and STOP travel through it too, so the
	// writer switches streams between two frames and never sends a stale
	// record after a STOP.
	control chan item

	// delivered counts DATA bytes written to this member (for STATS, V1b-2).
	delivered atomic.Uint64

	// closed when the writer goroutine exits, signaling that member is disconnected
	gone chan struct{}
}

type room struct {
	// Full room name ("multi:<hex>"); log only shortRoom(name).
	name string

	// The host
	sender Conn

	members map[uint16]*member

	// Sender alwasy has ID = 1, so this starts at 2
	nextID uint16

	maxReceivers uint8

	// spool holds every DATA frame of the room, encoded, for its whole life.
	spool *multispool.Spool
}

// Default limits, from docs/contracts.md §2.3. They become flags on
// `croc relay` in M2 (--multi-max-receivers, --multi-queue-mb, --multi-stall-timeout).
const (
	DefaultMaxReceivers = 16
	DefaultQueueBytes   = 8 << 20 // 8 MB
	DefaultStallTimeout = 30 * time.Second
	DefaultPingInterval = 15 * time.Second
	DefaultIdleTimeout  = 60 * time.Second
)

// Config holds the hub's limits. A zero field means "use the default".
type Config struct {
	// MaxReceivers caps receivers per room. A sender may ask for fewer in its
	// JOIN, never more. At most 255, because JOIN_ACK carries it in one byte.
	MaxReceivers int

	// Deprecated: ignored since the disk buffer (plan-v2). Removed with the
	// --multi-queue-mb flag in V1b-2.
	QueueBytes int

	// StallTimeout is how long one Send to a receiver may block before the
	// hub drops that receiver.
	StallTimeout time.Duration

	// Spool is where rooms buffer their DATA and how much they may use. An
	// empty Dir means DefaultSpoolDir, shared with other relays on the host.
	Spool multispool.Config

	// PingInterval is how often the hub sends PING to every client. Clients
	// answer each PING with a PING (contracts.md §2.3), which keeps idle
	// connections alive through NAT and proves the client is still there.
	PingInterval time.Duration

	// IdleTimeout closes a connection the hub has heard nothing from for this
	// long (laptop asleep, Wi-Fi gone: TCP often never reports these).
	// Must be longer than PingInterval.
	IdleTimeout time.Duration
}

// Hub is the set of live multi-send rooms on one relay. It is safe for
// concurrent use: the relay calls Serve once per connection, each in its own
// goroutine.
type Hub struct {
	cfg   Config
	mu    sync.Mutex
	rooms map[string]*room

	spoolOnce sync.Once
	spools    *multispool.Manager
	spoolErr  error
}

// DefaultSpoolDir is where rooms buffer DATA when Config.Spool.Dir is empty.
func DefaultSpoolDir() string { return filepath.Join(os.TempDir(), "croc-multi") }

// spoolManager creates the spool manager on first use, so New keeps its
// error-free signature; a failure refuses every sender with a clear error.
func (hub *Hub) spoolManager() (*multispool.Manager, error) {
	hub.spoolOnce.Do(func() {
		cfg := hub.cfg.Spool
		if cfg.Dir == "" {
			// Other relays and tests on this host may use it too, so no
			// startup sweep there (it would delete their live spools).
			cfg.Dir, cfg.Shared = DefaultSpoolDir(), true
		}
		hub.spools, hub.spoolErr = multispool.NewManager(cfg)
	})
	return hub.spools, hub.spoolErr
}

// New returns a hub with no rooms. Zero Config fields get the defaults above.
func New(cfg Config) *Hub {
	if cfg.MaxReceivers <= 0 {
		cfg.MaxReceivers = DefaultMaxReceivers
	}
	if cfg.MaxReceivers > 255 {
		cfg.MaxReceivers = 255
	}
	if cfg.QueueBytes <= 0 {
		cfg.QueueBytes = DefaultQueueBytes
	}
	if cfg.StallTimeout <= 0 {
		cfg.StallTimeout = DefaultStallTimeout
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = DefaultPingInterval
	}
	if cfg.PingInterval >= cfg.IdleTimeout {
		// Otherwise a client that answers every PING could still time out.
		cfg.PingInterval = cfg.IdleTimeout / 4
	}
	return &Hub{cfg: cfg, rooms: make(map[string]*room)}
}

// Serve runs one client connection until it disconnects. The first frame
// must be a JOIN: a sender creates roomName, a receiver joins it. Serve closes
// c before returning; the error says why the connection ended.
func (hub *Hub) Serve(roomName string, c Conn) error {
	// auto close Conn when Serve returns
	defer c.Close()

	// Idle timeout: close c if nothing arrives for IdleTimeout. idleConn
	// resets the timer on every successful Receive, and the close makes the
	// read loops below fail, so their normal cleanup runs.
	timer := time.AfterFunc(hub.cfg.IdleTimeout, func() { c.Close() })
	defer timer.Stop()
	c = idleConn{Conn: c, timer: timer, d: hub.cfg.IdleTimeout}

	// First frame must be JOIN
	raw, err := c.Receive()
	if err != nil {
		return err
	}

	joinFrame, err := multiwire.Decode(raw)
	if err != nil || joinFrame.Type != multiwire.TypeJoin {
		log.Debugf("multi room %s: join refused from %s: first frame is not a JOIN", shortRoom(roomName), c.RemoteAddr())
		_ = c.Send(errorFrame(multiwire.ErrBadFrame, "expected JOIN frame"))
		return errors.New("invalid initial frame")
	}
	join, err := multiwire.ParseJoin(joinFrame.Payload)
	if err != nil {
		log.Debugf("multi room %s: join refused from %s: %v", shortRoom(roomName), c.RemoteAddr(), err)
		_ = c.Send(errorFrame(multiwire.ErrBadFrame, "malformed JOIN"))
		return err
	}
	if join.Version != multiwire.Version {
		log.Debugf("multi room %s: join refused from %s: version %d", shortRoom(roomName), c.RemoteAddr(), join.Version)
		_ = c.Send(errorFrame(multiwire.ErrBadVersion, "version not supported"))
		return errors.New("invalid frame version")
	}

	role := join.Role
	switch role {
	case multiwire.RoleSender:
		// The sender's receiver count, capped by the hub's own limit (0 = the limit).
		// join.TotalSize sizes the room's disk buffer (V1b).
		var maxReceivers uint8 = uint8(hub.cfg.MaxReceivers)
		if join.MaxReceivers > 0 && int(join.MaxReceivers) < hub.cfg.MaxReceivers {
			maxReceivers = join.MaxReceivers
		}

		return hub.serveSender(roomName, c, maxReceivers, join.TotalSize)

	case multiwire.RoleReceiver:
		return hub.serveReceiver(roomName, c)

	default:
		log.Debugf("multi room %s: join refused from %s: unknown role %d", shortRoom(roomName), c.RemoteAddr(), role)
		_ = c.Send(errorFrame(multiwire.ErrBadFrame, "unknown role"))
		return errors.New("unknown role")
	}
}

// serveSender creates the room and its spool, ACKs the sender, then loops
// reading its frames: DATA goes to the spool, START/STOP steer one receiver's
// stream, DIRECT is forwarded to one receiver, KICK drops a receiver. When the
// sender leaves, the spool is deleted, every receiver gets ERROR sender-gone
// and the room is deleted.
func (hub *Hub) serveSender(roomName string, c Conn, maxReceivers uint8, total int64) error {
	hubRoom := &room{
		name:         roomName,
		sender:       c,
		members:      make(map[uint16]*member),
		nextID:       2,
		maxReceivers: maxReceivers,
	}

	// Update the hub's room state
	hub.mu.Lock()
	if _, exists := hub.rooms[roomName]; exists {
		hub.mu.Unlock()
		log.Debugf("multi room %s: join refused from %s: room already has a sender", shortRoom(roomName), c.RemoteAddr())
		_ = c.Send(errorFrame(multiwire.ErrBadFrame, "room already has a sender"))
		return errors.New("room already has a sender")
	}
	hub.rooms[roomName] = hubRoom
	hub.mu.Unlock()

	// The disk buffer, sized from the JOIN (D14). Opened after the room is
	// claimed, so two senders racing for one room never both reserve space.
	spool, err := hub.openSpool(roomName, total)
	if err != nil {
		hub.mu.Lock()
		delete(hub.rooms, roomName)
		hub.mu.Unlock()
		log.Infof("multi room %s refused for %s: %v", shortRoom(roomName), c.RemoteAddr(), err)
		_ = c.Send(errorFrame(multiwire.ErrBadFrame, err.Error()))
		return err
	}
	hubRoom.spool = spool
	log.Infof("multi room %s created by %s (max %d receivers, %d bytes)", shortRoom(roomName), c.RemoteAddr(), maxReceivers, total)

	// When sender leaves, notify all receivers and delete room
	defer func() {
		// Close the spool first: every receiver's stream ends here, so none
		// reads on after sender-gone, and the file is deleted.
		_ = spool.Close()
		hub.mu.Lock()
		delete(hub.rooms, roomName)
		log.Infof("multi room %s closed (sender left, %d receivers still connected)", shortRoom(roomName), len(hubRoom.members))

		// Copy current room localMembers to local slice
		localMembers := make([]*member, 0, len(hubRoom.members))
		for _, m := range hubRoom.members {
			localMembers = append(localMembers, m)
		}

		// delete all from hub
		hubRoom.members = nil
		hub.mu.Unlock()

		// send msg to room members before closing connection
		for _, m := range localMembers {
			_ = hub.enqueue(m, item{frame: errorFrame(multiwire.ErrSenderGone, "sender disconnected")})
			_ = hub.enqueue(m, item{}) // close after this
		}
	}()

	// Reply sender's JOIN_ACK
	ack := encode(multiwire.Frame{
		Type: multiwire.TypeJoinAck,

		// JOIN_ACK payload: version u8 | memberID u16 (= SenderID, little-endian) | maxReceivers u8
		Payload: []byte{multiwire.Version, byte(multiwire.SenderID), byte(multiwire.SenderID >> 8), maxReceivers},
	})
	if err := c.Send(ack); err != nil {
		return err
	}

	// PING the sender every PingInterval until serveSender returns.
	stopPing := make(chan struct{})
	defer close(stopPing)
	go func() {
		tick := time.NewTicker(hub.cfg.PingInterval)
		defer tick.Stop()
		ping := encode(multiwire.Frame{Type: multiwire.TypePing})
		for {
			select {
			case <-stopPing:
				return
			case <-tick.C:
				if c.Send(ping) != nil {
					return
				}
			}
		}
	}()

	// Read loop from Sender
	for {
		raw, err := c.Receive()
		if err != nil {
			return err
		}

		f, err := multiwire.Decode(raw)
		if err != nil {
			log.Debugf("multi room %s: bad frame from sender (%d bytes), closing room", shortRoom(roomName), len(raw))
			_ = c.Send(errorFrame(multiwire.ErrBadFrame, "invalid frame size"))
			return err
		}

		switch f.Type {
		case multiwire.TypeData:
			// Stored encoded, with From set, so a writer sends it as is.
			if err := spool.Append(encode(multiwire.Frame{Type: multiwire.TypeData, From: multiwire.SenderID, Payload: f.Payload})); err != nil {
				log.Infof("multi room %s: closing, buffer: %v", shortRoom(roomName), err)
				_ = c.Send(errorFrame(multiwire.ErrBadFrame, "more data than the JOIN announced"))
				return err
			}

		case multiwire.TypeStart, multiwire.TypeStop:
			var id uint16
			it := item{stop: true}
			if f.Type == multiwire.TypeStart {
				var k uint64
				id, k, err = multiwire.ParseStart(f.Payload)
				it = item{start: &k}
			} else {
				id, err = multiwire.ParseStop(f.Payload)
			}
			if err != nil {
				_ = c.Send(errorFrame(multiwire.ErrBadFrame, "bad-frame"))
				continue
			}
			hub.mu.Lock()
			m := hubRoom.members[id]
			hub.mu.Unlock()
			if m != nil { // a member that already left: nothing to steer
				_ = hub.enqueue(m, it)
			}

		case multiwire.TypeKick:
			// Payload: memberID u16 | reason u8
			if len(f.Payload) < 2 {
				_ = c.Send(errorFrame(multiwire.ErrBadFrame, "bad-frame"))
				continue
			}

			id := binary.LittleEndian.Uint16(f.Payload[:2])
			log.Debugf("multi room %s: sender kicked member %d", shortRoom(roomName), id)

			m := hub.removeMember(hubRoom, id)
			if m != nil {
				select {
				// let the receiver read its pending control frames, then close
				case m.control <- item{}:
				// if the queue is full, kick immediately
				default:
					m.conn.Close()
				}
			}

		case multiwire.TypeDirect:
			hub.mu.Lock()
			m := hubRoom.members[f.To]
			hub.mu.Unlock()

			if m != nil {
				direct := encode(multiwire.Frame{Type: multiwire.TypeDirect, From: multiwire.SenderID, To: m.id, Payload: f.Payload})
				if errors.Is(hub.enqueue(m, item{frame: direct}), errStalled) {
					hub.dropMember(hubRoom, m.id, multiwire.LeftSlow, true)
				}
			}

		case multiwire.TypePing:
			// ignore
		}
	}
}

// serveReceiver admits a receiver into an existing room, starts its writer
// and PING goroutines, tells the sender (MEMBER_JOINED), then forwards the
// receiver's DIRECT frames to the sender until it disconnects.
func (hub *Hub) serveReceiver(roomName string, c Conn) error {
	// Admission. Do every check AND the insert under ONE lock, so two
	// receivers racing for the last slot can't both get in, and the sender
	// can't leave halfway through.
	hub.mu.Lock()
	hubRoom := hub.rooms[roomName]

	switch {
	case hubRoom == nil:
		hub.mu.Unlock()
		log.Debugf("multi room %s: join refused from %s: no-sender", shortRoom(roomName), c.RemoteAddr())
		_ = c.Send(errorFrame(multiwire.ErrNoSender, "no sender in this room yet"))
		return errors.New("no-sender")
	case len(hubRoom.members) >= int(hubRoom.maxReceivers):
		hub.mu.Unlock()
		log.Debugf("multi room %s: join refused from %s: room-full", shortRoom(roomName), c.RemoteAddr())
		_ = c.Send(errorFrame(multiwire.ErrRoomFull, "the sender's receiver count is reached"))
		return errors.New("room-full")
	}

	m := &member{
		id:      hubRoom.nextID,
		conn:    c,
		control: make(chan item, controlQueueLen),
		gone:    make(chan struct{}),
	}
	hubRoom.nextID++
	hubRoom.members[m.id] = m
	hub.mu.Unlock()
	log.Debugf("multi room %s: member %d joined from %s", shortRoom(roomName), m.id, c.RemoteAddr())

	// A delivered DATA frame proves the receiver is alive (see idleConn.touch).
	// Only DATA counts: a dead peer's kernel buffer swallows tiny PINGs for a
	// long time, but DATA fills it quickly and then the stall check takes over.
	touch := func() {}
	if ic, ok := c.(idleConn); ok {
		touch = ic.touch
	}

	go hub.writer(hubRoom, m, touch)

	// JOIN_ACK goes through the queue too, so it always arrives before any
	// DATA/DIRECT. Payload: version u8 | memberID u16 | maxReceivers u8
	ack := []byte{multiwire.Version, 0, 0, hubRoom.maxReceivers}
	binary.LittleEndian.PutUint16(ack[1:3], m.id)
	_ = hub.enqueue(m, item{frame: encode(multiwire.Frame{Type: multiwire.TypeJoinAck, Payload: ack})})

	// PING this receiver every PingInterval through its control queue, until
	// its writer goroutine exits (m.gone). If the queue is full, frames are
	// flowing and a PING adds nothing, so skip it instead of blocking.
	go func() {
		tick := time.NewTicker(hub.cfg.PingInterval)
		defer tick.Stop()
		ping := encode(multiwire.Frame{Type: multiwire.TypePing})
		for {
			select {
			case <-m.gone:
				return
			case <-tick.C:
				select {
				case m.control <- item{frame: ping}: // try to put a PING in this receiver's queue
				default: // if the queue is full, give up right now
				}
			}
		}
	}()

	// Tell the sender. Payload: memberID u16 | addrLen u8 | addr
	addr := c.RemoteAddr()
	if len(addr) > 255 {
		addr = addr[:255] // length must fit in one byte
	}
	joined := binary.LittleEndian.AppendUint16(nil, m.id)
	joined = append(joined, byte(len(addr)))
	joined = append(joined, addr...)
	_ = hubRoom.sender.Send(encode(multiwire.Frame{Type: multiwire.TypeMemberJoined, To: multiwire.SenderID, Payload: joined}))

	// Read loop: receivers may only send DIRECT (to the sender) and PING.
	for {
		raw, err := c.Receive()
		if err != nil {
			// No-op if a KICK or a stall kick already dropped this member.
			hub.dropMember(hubRoom, m.id, multiwire.LeftQuit, true)
			// Wake the writer so it exits and closes m.gone. Without this, a
			// writer waiting on an empty queue would wait forever (goroutine
			// leak). If the queue is full, the writer is mid-Send on the
			// closed conn and exits on its own.
			select {
			case m.control <- item{}:
			default:
			}
			return err
		}
		f, err := multiwire.Decode(raw)
		if err != nil {
			log.Debugf("multi room %s: bad frame from member %d (%d bytes), dropping it", shortRoom(roomName), m.id, len(raw))
			_ = hub.enqueue(m, item{frame: errorFrame(multiwire.ErrBadFrame, "invalid frame size")})

			// We can't use dropMember here cus we want the receiver to receive their error reason first
			// dropMember is used for cases where the receiver is cut (KICK, STALL)
			// -> cant change its code to enqueue
			_ = hub.enqueue(m, item{})
			<-m.gone
			hub.dropMember(hubRoom, m.id, multiwire.LeftNetwork, true)
		}
		switch f.Type {
		case multiwire.TypeDirect:
			// The hub sets from/to itself and ignores what the client wrote,
			// so a receiver can't impersonate someone or message another receiver.
			_ = hubRoom.sender.Send(encode(multiwire.Frame{Type: multiwire.TypeDirect, From: m.id, To: multiwire.SenderID, Payload: f.Payload}))
		case multiwire.TypePing:
			// keep-alive, nothing to do
		default: // DATA, KICK, a second JOIN, unknown types
			_ = hub.enqueue(m, item{frame: errorFrame(multiwire.ErrBadFrame, "not allowed for receivers")})
		}
	}
}

// openSpool reserves a room's disk buffer and turns the spool's errors into
// the message the sender prints (D14).
func (hub *Hub) openSpool(room string, total int64) (*multispool.Spool, error) {
	spools, err := hub.spoolManager()
	if err != nil {
		return nil, fmt.Errorf("relay buffer unavailable: %w", err)
	}
	spool, err := spools.Open(room, total)
	switch {
	case errors.Is(err, multispool.ErrRoomTooLarge):
		return nil, fmt.Errorf("file larger than this relay's buffer (%.1f GB)", float64(spools.MaxRoomBytes())/1e9)
	case errors.Is(err, multispool.ErrSpoolFull):
		return nil, errors.New("relay buffer is full, try again later")
	}
	return spool, err
}

// writer is a member's only sender: it sends the member's control items
// first, and between them the next spool record of its current stream.
// It exits, closing m.gone and the connection, on a close item, a failed
// Send, or a Send that blocks for StallTimeout (then the member is dropped
// as slow).
func (hub *Hub) writer(r *room, m *member, touch func()) {
	defer close(m.gone)
	defer m.conn.Close()

	var data <-chan []byte // the current stream; nil = not started or STOPped
	stopStream := func() {}
	defer func() { stopStream() }()

	for {
		var it item
		select {
		case it = <-m.control: // control first, so a STOP takes effect before more DATA
		default:
			select {
			case it = <-m.control:
			case rec, ok := <-data:
				if !ok { // spool closed: sender-gone follows on control
					data = nil
					continue
				}
				if !hub.send(r, m, rec) {
					return
				}
				m.delivered.Add(uint64(len(rec)))
				// A delivered DATA frame proves the receiver is alive (see
				// idleConn.touch). Only DATA counts: a dead peer's kernel buffer
				// swallows tiny PINGs for a long time, but DATA fills it quickly
				// and then the stall check takes over.
				touch()
				continue
			}
		}
		switch {
		case it.frame != nil:
			if !hub.send(r, m, it.frame) {
				return
			}
		case it.start != nil:
			stopStream()
			data, stopStream = stream(r.spool, *it.start)
		case it.stop:
			stopStream()
			data, stopStream = nil, func() {}
		default: // close after this
			return
		}
	}
}

// send writes one frame to m, dropping m as slow if the write blocks for
// StallTimeout. A deadline would not work: src/comm clears it on every read.
func (hub *Hub) send(r *room, m *member, frame []byte) bool {
	// dropMember runs inside the timer, before anything else sees the
	// connection fail, so the sender learns "slow" and not "quit". It also
	// closes the connection, which unblocks the Send.
	stall := time.AfterFunc(hub.cfg.StallTimeout, func() { hub.dropMember(r, m.id, multiwire.LeftSlow, true) })
	err := m.conn.Send(frame)
	return stall.Stop() && err == nil
}

// stream reads spool records from k in its own goroutine and hands them over
// one at a time. stop ends the goroutine; the channel closes when the spool
// does.
func stream(spool *multispool.Spool, k uint64) (<-chan []byte, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan []byte)
	go func() {
		defer close(ch)
		r := spool.NewReader(k)
		for {
			rec, err := r.Next(ctx)
			if err != nil {
				return
			}
			select {
			case ch <- rec:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, cancel
}

// enqueue adds an item to a member's control queue, waiting at most
// StallTimeout when it is full.
func (hub *Hub) enqueue(member *member, it item) error {
	select {
	case member.control <- it:
		return nil
	case <-member.gone:
		return errMemberGone
	default:
		// If queue is full, make a timer for stall
		timer := time.NewTimer(hub.cfg.StallTimeout)

		defer timer.Stop()

		select {
		case member.control <- it:
			return nil
		case <-timer.C:
			return errStalled
		case <-member.gone:
			return errMemberGone
		}
	}
}

// notifySender = false for a sender's KICK: the sender already knows, so no MEMBER_LEFT goes back for it.
//
// For cases that requires forced removal of Conn: Slow/stalled (reason 1) nad Receiver disconnected on its own (reason 0)
// We notify the sender with a reason
//
// Deletes m from the room. Only the first caller for a given member gets past
// the check below; later callers return without doing anything.
func (hub *Hub) dropMember(r *room, id uint16, reason uint8, notifySender bool) {
	// remove member from the room on the hub
	m := hub.removeMember(r, id)
	if m == nil {
		return
	}

	if notifySender {
		log.Debugf("multi room %s: member %d left (%s)", shortRoom(r.name), id, leftReasonName(reason))
	} else {
		log.Debugf("multi room %s: member %d left (kicked)", shortRoom(r.name), id)
	}

	m.conn.Close() // makes a blocked m.conn.Send fail, so the writer goroutine exits and closes m.gone

	if !notifySender {
		return
	}
	payload := binary.LittleEndian.AppendUint16(nil, m.id)
	_ = r.sender.Send(encode(multiwire.Frame{Type: multiwire.TypeMemberLeft, To: multiwire.SenderID, Payload: append(payload, reason)}))
}

// helper func to remove the member from a room
func (hub *Hub) removeMember(r *room, id uint16) *member {
	hub.mu.Lock()
	m, ok := r.members[id]
	if !ok {
		// do nothing if member no longer exists
		hub.mu.Unlock()
		return nil
	}
	delete(r.members, id)
	hub.mu.Unlock()

	return m
}

// leftReasonName names a MEMBER_LEFT reason for the log.
func leftReasonName(reason uint8) string {
	switch reason {
	case multiwire.LeftQuit:
		return "quit"
	case multiwire.LeftSlow:
		return "slow: stall timeout"
	case multiwire.LeftNetwork:
		return "network"
	}
	return "unknown"
}

// shortRoom prints only the first 8 hex chars of "multi:<sha256>", so the
// relay log never holds the full room name.
func shortRoom(name string) string {
	name = strings.TrimPrefix(name, "multi:")
	if len(name) > 8 {
		name = name[:8]
	}
	return name
}
