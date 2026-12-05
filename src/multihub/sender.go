// The sender's side of a room: creating it with its disk buffer, the read
// loop for the sender's frames, and closing the room when the sender leaves
// (phan-cong-v2.md §3.3).
package multihub

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/multispool"
	"github.com/schollz/croc/v11/src/multiwire"
)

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
		ready:        make(chan struct{}),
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

	// From here the deferred cleanup closes every member, so receivers may
	// be admitted. Their MEMBER_JOINED waits for hubRoom.ready.
	hub.mu.Lock()
	hubRoom.open = true
	hub.mu.Unlock()

	// Reply sender's JOIN_ACK
	ack := encode(multiwire.Frame{
		Type: multiwire.TypeJoinAck,

		// JOIN_ACK payload: version u8 | memberID u16 (= SenderID, little-endian) | maxReceivers u8
		Payload: []byte{multiwire.Version, byte(multiwire.SenderID), byte(multiwire.SenderID >> 8), maxReceivers},
	})
	if err := c.Send(ack); err != nil {
		return err
	}
	close(hubRoom.ready)

	// PING the sender every PingInterval, and send it STATS, until
	// serveSender returns.
	stopPing := make(chan struct{})
	defer close(stopPing)
	go hub.sendStats(hubRoom, stopPing)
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
	case err != nil: // details (paths) stay in the relay log, not with the client
		log.Errorf("multi room: opening a disk buffer: %v", err)
		return nil, errors.New("relay buffer unavailable")
	}
	return spool, nil
}
