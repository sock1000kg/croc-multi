// Receiver authentication and slot admission for multi-send (D2-D6).
package multisend

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/schollz/croc/v11/src/multisession"
	"github.com/schollz/croc/v11/src/multiwire"
)

type guessLimiter struct {
	tokens float64
	last   time.Time
	now    func() time.Time
}

// Defaults for guessLimiter; variables so tests can shorten the refill.
var (
	guessBurst  = 10
	guessRefill = 30 * time.Second
)

func newGuessLimiter() *guessLimiter {
	return &guessLimiter{tokens: float64(guessBurst), last: time.Now(), now: time.Now}
}

// allow reports whether a new joiner may try the code now.
func (g *guessLimiter) allow() bool {
	now := g.now()
	g.tokens = min(float64(guessBurst), g.tokens+float64(now.Sub(g.last))/float64(guessRefill))
	g.last = now
	return g.tokens >= 1
}

// fail spends one token for a wrong code. It may go below zero: PAKEs that
// were already running when the bucket emptied still count.
func (g *guessLimiter) fail() {
	g.allow() // refill up to now first
	g.tokens--
}

// rejectReason is a short reason for a join rejection, shown by the CLI.
func rejectReason(err error) string {
	switch {
	case errors.Is(err, multisession.ErrAuthFailed):
		return "wrong code"
	case errors.Is(err, multisession.ErrRefused):
		return "refused"
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	default:
		return err.Error()
	}
}

// parseMemberJoined reads a MEMBER_JOINED payload (memberID u16 | addrLen u8 |
// addr) and returns the member ID and the host part of its address. The port
// is dropped: a receiver that reconnects gets a new one, and approval
// remembers refusals by host.
func parseMemberJoined(p []byte) (id uint16, host string, err error) {
	if len(p) < 3 || len(p) != 3+int(p[2]) {
		return 0, "", errors.New("invalid member joined")
	}
	addr := string(p[3:])
	host, _, err = net.SplitHostPort(addr)
	if err != nil {
		host = addr // no port (e.g. an in-memory pipe)
	}
	return binary.LittleEndian.Uint16(p), host, nil
}

// kick tells the hub to close receiver id and free its slot.
// KICK payload: memberID u16 | reason u8
func kick(link *multisession.Link, id uint16) {
	payload := binary.LittleEndian.AppendUint16(nil, id)
	payload = append(payload, 0)
	_ = link.Send(multiwire.Frame{Type: multiwire.TypeKick, Payload: payload})
}

const authTimeout = 10 * time.Second

type peerEvent struct {
	id      uint16
	name    string
	host    string // public IP from MEMBER_JOINED; set on the first event only
	control multiwire.Control
	err     error
}

var errPeerLeft = errors.New("disconnected")

func readControl(ctx context.Context, link *multisession.Link, id uint16) (multiwire.Control, error) {
	var msg multiwire.Control
	f, err := link.RecvPeer(ctx, id)
	if err != nil {
		return msg, err
	}
	if f.Type == multiwire.TypeMemberLeft {
		return msg, errPeerLeft
	}
	err = json.Unmarshal(f.Payload, &msg)
	return msg, err
}

func authorizeReceiver(ctx context.Context, link *multisession.Link, code string, id uint16, session multisession.Session, approve func(multisession.ReceiverInfo) bool) (multiwire.Control, error) {
	auth, cancel := context.WithTimeout(ctx, authTimeout)
	defer cancel()
	if err := multisession.AuthorizeReceiver(auth, link, code, id, session, approve); err != nil {
		return multiwire.Control{}, err
	}
	ready, cancelReady := context.WithTimeout(ctx, authTimeout)
	defer cancelReady()
	msg, err := readControl(ready, link, id)
	if err == nil && msg.Type != multiwire.ControlReady {
		err = errors.New("receiver did not become ready")
	}
	return msg, err
}

// Authentication reads through ready before handing the peer queue to watchPeer.
func (s *sendCoordinator) authenticate(id uint16, host string) {
	var name string
	msg, err := authorizeReceiver(s.ctx, s.link, s.code, id, s.session, func(info multisession.ReceiverInfo) bool {
		name = info.Name
		info.Addr = host
		return s.approver == nil || s.approver.approve(info)
	})
	select {
	case s.peers <- peerEvent{id: id, name: name, host: host, control: msg, err: err}:
	case <-s.ctx.Done():
	}
}

func (s *sendCoordinator) watchPeer(ctx context.Context, id uint16) {
	for {
		msg, err := readControl(ctx, s.link, id)
		select {
		case s.peers <- peerEvent{id: id, control: msg, err: err}:
		case <-ctx.Done():
			return
		}
		if err != nil || msg.Type == multiwire.ControlDone || msg.Type == multiwire.ControlFail {
			return
		}
	}
}

func (s *sendCoordinator) handleJoin(payload []byte) error {
	id, host, err := parseMemberJoined(payload)
	if err != nil {
		return err
	}
	s.report(PeerProgress{ID: id, Addr: host, State: "joined"})
	if !s.guesses.allow() {
		return s.reject(id, "busy")
	}
	s.pending[id] = true
	s.workers.Go(func() { s.authenticate(id, host) })
	return nil
}

func (s *sendCoordinator) reject(id uint16, reason string) error {
	if err := multisession.Reject(s.link, id, reason); err != nil {
		return err
	}
	kick(s.link, id)
	s.report(PeerProgress{ID: id, State: "rejected", Reason: reason})
	return nil
}

func resumeRecord(sizes []int64, points []multiwire.FileResume) (uint64, error) {
	if len(points) == 0 {
		return 0, nil
	}
	if len(points) != len(sizes) {
		return 0, errors.New("incomplete resume manifest")
	}
	for i, p := range points {
		if p.Idx != i {
			return 0, errors.New("resume manifest out of order")
		}
		if !p.Verified {
			return multiwire.RecordIndex(sizes, i, p.FirstGap)
		}
	}
	return 0, nil
}

// assignSlot is owned by the coordinator. Only a previously unseen identity
// consumes capacity, even after earlier connections have left.
func assignSlot(slots map[string]*slot, rid string, limit int) (*slot, bool) {
	if sl := slots[rid]; sl != nil {
		return sl, true
	}
	if len(slots) >= limit {
		return nil, false
	}
	sl := new(slot)
	slots[rid] = sl
	return sl, true
}

func (s *sendCoordinator) startPeer(e peerEvent) error {
	rid := strings.ToLower(e.control.ReceiverID)
	if rid == "" && len(e.control.Resume) == 0 {
		// The pre-V1e receiver has no sidecar. It can take a fresh slot only.
		rid = fmt.Sprintf("member-%d", e.id)
	} else if raw, err := hex.DecodeString(rid); err != nil || len(raw) != 16 {
		return s.reject(e.id, "invalid receiver ID")
	}
	k, err := resumeRecord(s.sizes, e.control.Resume)
	if err != nil {
		return s.reject(e.id, err.Error())
	}
	sl, ok := assignSlot(s.slots, rid, s.opts.Receivers)
	if !ok {
		return s.reject(e.id, "locked")
	}
	if sl.member != 0 {
		// A reconnect can win the race with the previous reader's leave.
		oldMember := sl.member
		s.detachMember(sl)
		kick(s.link, oldMember)
	}
	sl.member = e.id
	s.members[e.id] = sl
	s.report(PeerProgress{ID: e.id, Name: e.name, ReceiverID: rid, State: "ready"})
	if sl.started.IsZero() {
		sl.started = time.Now()
	}
	sl.hubMeter = rateMeter{} // STATS count per connection
	peerCtx, cancel := context.WithCancel(s.ctx)
	sl.cancel = cancel
	s.workers.Go(func() { s.watchPeer(peerCtx, e.id) })
	// A slot already on 1-1 comes back to a fresh croc child with a new
	// secret (D22); --route direct moves everyone right away (D23).
	if s.plan.ok && (sl.route == RouteDirect || s.mode == RouteModeDirect) {
		return s.enqueueOrMoveDirect(sl, moveFixed)
	}
	// D26: behind the sender's router, croc 1-1 should find the LAN.
	if s.plan.ok && s.mode == RouteModeAuto && !sl.lanTried && sameNetwork(s.opts.publicHost, e.host) {
		return s.enqueueOrMoveDirect(sl, moveLAN)
	}
	sl.route = RouteHub
	if err := s.link.Send(multiwire.Frame{Type: multiwire.TypeStart, Payload: multiwire.StartPayload(e.id, k)}); err != nil {
		return err
	}
	s.report(PeerProgress{ID: e.id, State: "started", Route: RouteHub, Total: s.session.TotalSize, Started: sl.started})
	return s.drainDirectQueue()
}
