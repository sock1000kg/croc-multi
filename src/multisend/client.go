package multisend

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/multisession"
	"github.com/schollz/croc/v11/src/multiwire"
)

// Send is the whole sender flow behind `croc send --receivers N FILE...`:
// build the manifest and a fresh dataKey, join the relay's hub as sender,
// then hand over to sendSession. It returns nil only if all N receivers
// reported "done".
func Send(ctx context.Context, opts SendOptions) error {
	// 255: the receiver count travels as one byte in JOIN.
	// The file count limit is checked in buildManifest, after folders are
	// expanded.
	if opts.Receivers < 1 || opts.Receivers > 255 || len(opts.Files) == 0 {
		return errors.New("invalid files or receiver count")
	}
	if opts.MaxDirect < 0 {
		return fmt.Errorf("invalid max-direct %d", opts.MaxDirect)
	}

	if opts.ThrottleBps != 0 {
		return errors.New("multi throttling is not yet supported")
	}
	code := opts.Code
	var err error
	if code == "" {
		code, err = codephrase.Generate()
		if err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "Multi-send code: %s\n", code)
	// One random key for the whole session: every DATA record is encrypted
	// with it exactly once. Receivers get it only after authenticating.
	session := multisession.Session{DataKey: make([]byte, 32), ChunkSize: multiwire.ChunkSize}
	if _, err = rand.Read(session.DataKey); err != nil {
		return err
	}
	// The manifest (manifest.go): files and folders expanded into relative
	// paths like "photos/2024/a.jpg", plus the empty folders to create.
	// Built before connecting, so a bad path fails without touching the relay.
	if !ValidRouteMode(opts.RouteMode) {
		return fmt.Errorf("invalid route %q (auto, hub or direct)", opts.RouteMode)
	}
	m, err := buildManifestFull(ctx, opts.Files, os.Stderr)
	if err != nil {
		return err
	}
	session.Files, session.EmptyDirs, session.TotalSize = m.files, m.emptyDirs, m.total
	// D21, checked once before any route decision.
	opts.direct = directPlan{paths: opts.Files, exclusions: m.exclusions}
	if opts.RouteMode != RouteModeHub {
		opts.direct.ok, opts.direct.reason = directEligible(ctx, opts.Files, m)
		if !opts.direct.ok {
			if opts.RouteMode == RouteModeDirect {
				return fmt.Errorf("--route direct is not possible for these files: %s", opts.direct.reason)
			}
			fmt.Fprintf(os.Stderr, "croc 1-1 route off for this send: %s\n", opts.direct.reason)
		}
	}
	// From here on opts.Files is the expanded list: sendSession hands it to
	// StreamFiles, whose fileIdx must be each file's Idx in the manifest.
	opts.Files = m.sources

	spoolTotal := session.TotalSize
	if opts.RouteMode == RouteModeDirect {
		spoolTotal = 0
	}
	link, err := multisession.Dial(ctx, opts.Relay, opts.RelayPass, code, multiwire.RoleSender, opts.Receivers, spoolTotal)
	if err != nil {
		return err
	}
	defer link.Close()

	opts.publicHost = link.PublicHost()
	return sendSession(ctx, link, code, session, opts)
}

// The coordinator alone owns membership and slot state. A slot survives the
// connection that first claimed it. members only indexes current connections.
type slot struct {
	cancel  context.CancelFunc
	member  uint16
	started time.Time
	done    bool
	bytes   int64 // last progress from the receiver (includes resumed bytes)

	// Route state (V1d, direct.go).
	route         Route
	moved         bool // moved to 1-1 once already (D23: at most once)
	queuedKind    moveKind
	hubMeter      rateMeter
	hubRateBefore float64
	childCancel   context.CancelFunc // the croc child, while it runs
	gen           int                // child generation; older events are ignored
	directMeter   rateMeter
	bytesAtMove   int64
	path          string
	// D26: moved because it shares the sender's public IP. Such a move is
	// not counted in direct and does not freeze x: LAN traffic does not use
	// the sender's upload. lanCheckAt is when to check that it took the LAN.
	sameNet    bool
	lanTried   bool   // a same-network move was tried already (at most once)
	lanBack    bool   // came back from the LAN for speed: its hub rate is D26's reference
	backReason string // why moveBack sent it to the hub, reported on its next "started"
	lanCheckAt time.Time
}

// stopChild cancels the slot's croc child, if any (D22).
func (sl *slot) stopChild() {
	if sl.childCancel != nil {
		sl.childCancel()
		sl.childCancel = nil
	}
}

type sendCoordinator struct {
	ctx      context.Context
	link     *multisession.Link
	code     string
	session  multisession.Session
	opts     SendOptions
	slots    map[string]*slot
	members  map[uint16]*slot
	pending  map[uint16]bool
	sizes    []int64
	done     int
	peers    chan peerEvent
	workers  sync.WaitGroup
	guesses  *guessLimiter
	approver *approver

	// Route state (V1d, direct.go).
	mode       string
	plan       directPlan
	uploaded   bool
	x          float64 // the sender's upload rate (D24)
	xFrozen    bool
	ingest     rateMeter
	checking   *slot
	checkAt    time.Time
	nextDecide time.Time
	// D26: no LAN child goes back for speed before this (one at a time).
	nextLANReturn time.Time
	maxDirect     int
	directQueue   []*slot
	children      chan childEvent
}

// detachMember tears down sl's active connection, child and queue entry.
func (s *sendCoordinator) detachMember(sl *slot) {
	sl.cancel()
	sl.stopChild() // D22: no croc child outlives its receiver's hub link
	if s.checking == sl {
		s.checking = nil
	}
	s.directQueue = slices.DeleteFunc(s.directQueue, func(q *slot) bool { return q == sl })
	if sl.member != 0 {
		delete(s.members, sl.member)
		sl.member = 0
	}
}

func (s *sendCoordinator) report(p PeerProgress) {
	if s.opts.Progress != nil {
		s.opts.Progress(p)
	}
}

func (s *sendCoordinator) handlePeer(e peerEvent) error {
	if s.pending[e.id] {
		delete(s.pending, e.id)
		if e.err == nil {
			return s.startPeer(e)
		}
		if errors.Is(e.err, multisession.ErrAuthFailed) {
			s.guesses.fail()
		}
		kick(s.link, e.id)
		s.report(PeerProgress{ID: e.id, Name: e.name, State: "rejected", Reason: rejectReason(e.err)})
		return nil
	}
	sl := s.members[e.id]
	if sl == nil {
		return nil // event from a replaced or rejected connection
	}
	msg := e.control
	if e.err == nil && msg.Bytes != nil {
		sl.bytes = *msg.Bytes
		s.report(PeerProgress{ID: e.id, State: "receiving", Bytes: *msg.Bytes})
	}
	if e.err == nil {
		switch msg.Type {
		case multiwire.ControlReady:
			if s.mode == RouteModeDirect {
				e.err = errors.New(ReasonFailed)
				break
			}
			return s.backToHub(e.id, sl, msg)
		case multiwire.ControlDone:
			if msg.OK == nil || !*msg.OK || !multisession.CheckDoneToken(s.session.DataKey, e.id, msg.Token) {
				e.err = errors.New("done without a valid token")
				break
			}
			if !sl.done {
				sl.done = true
				s.done++
			}
			s.report(PeerProgress{ID: e.id, State: "done"})
		case multiwire.ControlFail:
			e.err = fmt.Errorf("receiver failed: %s", msg.Reason)
		default:
			return nil
		}
	}
	s.detachMember(sl)
	if e.err != nil {
		state := "failed"
		if errors.Is(e.err, errPeerLeft) {
			state = "left"
		} else {
			kick(s.link, e.id)
		}
		s.report(PeerProgress{ID: e.id, State: state, Reason: e.err.Error()})
	}
	return s.drainDirectQueue()
}

type uploadResult struct {
	bytes int64
	err   error
}

func sendSession(ctx context.Context, link *multisession.Link, code string, session multisession.Session, opts SendOptions) error {
	ctx, cancel := context.WithCancel(ctx)
	s := sendCoordinator{ctx: ctx, link: link, code: code, session: session, opts: opts,
		slots: make(map[string]*slot), members: make(map[uint16]*slot), pending: make(map[uint16]bool),
		peers: make(chan peerEvent), guesses: newGuessLimiter(), children: make(chan childEvent),
		mode: opts.RouteMode, plan: opts.direct, maxDirect: opts.MaxDirect}
	if s.mode == "" {
		s.mode = RouteModeAuto
	}
	// Closing the transport also releases blocked writes on cancellation.
	stop := context.AfterFunc(ctx, func() { link.Close() })
	defer func() {
		cancel()
		link.Close()
		stop()
		s.workers.Wait()
	}()
	if opts.Approve {
		s.approver = &approver{ctx: ctx, ask: askApproval, refused: map[string]bool{}, pause: opts.Pause, resume: opts.Resume}
	}
	for _, f := range session.Files {
		s.sizes = append(s.sizes, f.Size)
	}

	var upload chan uploadResult
	s.report(PeerProgress{State: "sending", Total: session.TotalSize})
	if s.mode == RouteModeDirect {
		s.uploaded = true
	} else {
		upload = make(chan uploadResult, 1)
		s.workers.Go(func() {
			n, err := StreamFiles(ctx, opts.Files, session.DataKey, func(data []byte) error {
				return link.Send(multiwire.Frame{Type: multiwire.TypeData, Payload: data})
			})
			upload <- uploadResult{n, err}
		})
	}
	joins := make(chan []byte)
	stats := make(chan multiwire.Stats, 4)
	linkErr := make(chan error, 1)
	s.workers.Go(func() {
		for {
			f, err := link.RecvContext(ctx)
			if err != nil {
				linkErr <- err
				return
			}
			switch f.Type {
			case multiwire.TypeError:
				linkErr <- multiwire.ParseError(f.Payload)
				return
			case multiwire.TypeMemberJoined:
				select {
				case joins <- f.Payload:
				case <-ctx.Done():
					return
				}
			case multiwire.TypeStats:
				if st, err := multiwire.ParseStats(f.Payload); err == nil {
					select {
					case stats <- st:
					default: // the coordinator is busy; the next report follows in 2 s
					}
				}
			}
			// MEMBER_LEFT is consumed in order on the peer queue.
		}
	})
	sendingSince := time.Now()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for !s.uploaded || s.done < opts.Receivers {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-linkErr:
			return err
		case r := <-upload:
			if r.err != nil {
				return r.err
			}
			s.uploaded = true
			if s.x == 0 {
				// D24: the upload ended before a full window; use its average.
				s.x = float64(r.bytes) / max(time.Since(sendingSince).Seconds(), 0.001)
			}
			s.report(PeerProgress{State: "uploaded", Bytes: r.bytes, Total: session.TotalSize})
			if opts.Progress == nil {
				fmt.Fprintf(os.Stderr, "Multi-send uploaded %d bytes\n", r.bytes)
			}
		case p := <-joins:
			if err := s.handleJoin(p); err != nil {
				return err
			}
		case e := <-s.peers:
			if err := s.handlePeer(e); err != nil {
				return err
			}
		case st := <-stats:
			s.onStats(st, time.Now())
		case e := <-s.children:
			if err := s.onChild(e); err != nil {
				return err
			}
		case now := <-ticker.C:
			if err := s.tick(now); err != nil {
				return err
			}
		}
	}
	return nil
}
