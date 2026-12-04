package multisend

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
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
	files, sources, emptyDirs, total, err := buildManifest(ctx, opts.Files, os.Stderr)
	if err != nil {
		return err
	}
	session.Files, session.EmptyDirs, session.TotalSize = files, emptyDirs, total
	// From here on opts.Files is the expanded list: sendSession hands it to
	// StreamFiles, whose fileIdx must be each file's Idx in the manifest.
	opts.Files = sources

	link, err := multisession.Dial(ctx, opts.Relay, opts.RelayPass, code, multiwire.RoleSender, opts.Receivers, session.TotalSize)
	if err != nil {
		return err
	}
	defer link.Close()

	return sendSession(ctx, link, code, session, opts)
}

// The coordinator alone owns membership and slot state. A slot survives the
// connection that first claimed it. members only indexes current connections.
type slot struct {
	cancel  context.CancelFunc
	member  uint16
	started time.Time
	done    bool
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
		s.report(PeerProgress{ID: e.id, State: "receiving", Bytes: *msg.Bytes})
	}
	if e.err == nil {
		switch msg.Type {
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
	sl.cancel()
	delete(s.members, e.id)
	sl.member = 0
	if e.err != nil {
		state := "failed"
		if errors.Is(e.err, errPeerLeft) {
			state = "left"
		} else {
			kick(s.link, e.id)
		}
		s.report(PeerProgress{ID: e.id, State: state, Reason: e.err.Error()})
	}
	return nil
}

type uploadResult struct {
	bytes int64
	err   error
}

func sendSession(ctx context.Context, link *multisession.Link, code string, session multisession.Session, opts SendOptions) error {
	ctx, cancel := context.WithCancel(ctx)
	s := sendCoordinator{ctx: ctx, link: link, code: code, session: session, opts: opts,
		slots: make(map[string]*slot), members: make(map[uint16]*slot), pending: make(map[uint16]bool),
		peers: make(chan peerEvent), guesses: newGuessLimiter()}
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

	upload := make(chan uploadResult, 1)
	s.report(PeerProgress{State: "sending", Total: session.TotalSize})
	s.workers.Go(func() {
		n, err := StreamFiles(ctx, opts.Files, session.DataKey, func(data []byte) error {
			return link.Send(multiwire.Frame{Type: multiwire.TypeData, Payload: data})
		})
		upload <- uploadResult{n, err}
	})
	joins := make(chan []byte)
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
			}
			// MEMBER_LEFT is consumed in order on the peer queue; V1d uses STATS.
		}
	})
	uploaded := false
	for !uploaded || s.done < opts.Receivers {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-linkErr:
			return err
		case r := <-upload:
			if r.err != nil {
				return r.err
			}
			uploaded = true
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
		}
	}
	return nil
}
