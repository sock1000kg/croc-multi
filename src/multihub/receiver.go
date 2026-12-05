// The receiver's side of a room: admission, the per-receiver writer that
// sends control frames and the receiver's stream of spool records, and
// dropping a receiver (phan-cong-v2.md §3.3).
package multihub

import (
	"context"
	"encoding/binary"
	"errors"
	"sync/atomic"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/multispool"
	"github.com/schollz/croc/v11/src/multiwire"
)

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
	case hubRoom == nil || !hubRoom.open: // no sender, or its room is still being set up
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

	// Tell the sender, but not before its own JOIN_ACK: a sender whose first
	// frame is not JOIN_ACK quits. If the sender fails first, its cleanup
	// closes this member.
	select {
	case <-hubRoom.ready:
	case <-m.gone:
		return errors.New("sender-gone")
	}
	// Payload: memberID u16 | addrLen u8 | addr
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
