package multirecv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/schollz/croc/v11/src/multiwire"
)

// Stream is an authenticated session's data and control transport. ReceiveData
// returns only DATA payloads; the transport handles PING and hub errors.
// The real one is sessionStream (client.go); tests feed recorded frames.
type Stream interface {
	ReceiveData(context.Context) ([]byte, error)
	SendControl(context.Context, []byte) error
}

// ControlStream is a Stream that also delivers the sender's control messages
// (direct, hub). A Stream without it never leaves the hub route; this keeps
// the test streams of other packages working unchanged.
type ControlStream interface {
	Stream
	ReceiveControl(context.Context) (multiwire.Control, error)
}

// Stats is the timing of one received session (phan-cong.md, "Định dạng
// chung"): the clock starts at the first DATA frame of this run and stops
// once all-end has been accepted (every hash matched), just before "done" is
// sent. On failure it stops at the error.
type Stats struct {
	Bytes   int64         // file bytes received in this run (either route)
	Resumed int64         // bytes already on disk from an earlier run
	Elapsed time.Duration // 0 if no DATA arrived
	Direct  bool          // finished over croc 1-1
	Route   string        // where the run ended: "hub" or "1-1" ("" = hub)
	Path    string        // on 1-1: the child's path (lan, direct, derp, relay), "" if not known
	kept    bool          // partial files and sidecar kept: re-running resumes
}

const (
	// controlReject is multisession.Reject's message type: the sender refuses
	// this receiver after its "ready" (e.g. "locked") and then kicks it.
	controlReject = "reject"
	// rejectGrace is how long a broken link waits for a reject that was sent
	// just before the kick.
	rejectGrace = 200 * time.Millisecond
)

// receiveConfig is what Receive adds to ReceiveStream: the 1-1 route.
type receiveConfig struct {
	direct     DirectFunc    // nil: a "direct" goes straight back to the hub
	retryDelay time.Duration // between croc 1-1 attempts; 0 = directRetryDelay
	status     func(string)  // optional; one line per route change
	// progressEvery is how often progress is reported while croc 1-1 runs;
	// 0 = directProgressEvery.
	progressEvery time.Duration
}

// ReceiveStream receives an already authenticated session. The stream adapter
// must direct control messages to the sender and unblock on context cancellation.
//
// Order: New (validate manifest, adopt partials) → send "ready" with the
// receiverID and resume points → Accept every DATA payload until all-end →
// send "done" → delete the sidecar. Any error sends "fail" (best effort) and
// is returned; the partial files and the sidecar are kept so the same command
// resumes, except a file whose data turned out wrong, which is deleted.
func ReceiveStream(ctx context.Context, stream Stream, outDir string, session Session, progress func(int64, int64)) error {
	_, err := receiveStream(ctx, stream, outDir, session, progress, receiveConfig{})
	return err
}

// dataResult is one ReceiveData result, passed from the reading goroutine.
type dataResult struct {
	payload []byte
	err     error
}

// receiveStream is ReceiveStream that also reports the timing and runs the
// croc 1-1 route when the sender asks for it (V1f).
//
// Two goroutines read the stream, one for DATA and one for control
// messages, so that a "direct" or "hub" is seen while no DATA flows (the hub
// STOPs a receiver before it is moved). DATA that arrives while croc 1-1 runs
// was sent before the switch and is dropped: after going back, the sender
// STARTs from the resume points in the new "ready".
func receiveStream(ctx context.Context, stream Stream, outDir string, session Session, progress func(int64, int64), cfg receiveConfig) (stats Stats, result error) {
	if cfg.retryDelay == 0 {
		cfg.retryDelay = directRetryDelay
	}
	if cfg.progressEvery == 0 {
		cfg.progressEvery = directProgressEvery
	}
	status := cfg.status
	if status == nil {
		status = func(string) {}
	}
	var started time.Time
	stop := func() {
		if !started.IsZero() && stats.Elapsed == 0 {
			stats.Elapsed = time.Since(started)
		}
	}
	send := func(message multiwire.Control) error {
		payload, err := json.Marshal(message)
		if err != nil {
			return err
		}
		return stream.SendControl(ctx, payload)
	}
	receiver, err := New(outDir, session, progress)
	if err != nil {
		_ = send(multiwire.Control{Type: multiwire.ControlFail, Reason: "write-error"})
		return stats, err
	}
	stats.Resumed, stats.kept = receiver.resumed, true
	written := receiver.resumed // on disk; kept up to date while the receiver is closed
	var child *directRun        // non-nil while croc 1-1 runs
	finished := false           // sidecar deleted after "done"
	defer func() {
		if child != nil {
			// Ended while croc 1-1 ran: add what its children wrote.
			child.stop()
			written += child.bytes.Load()
		}
		stop()
		if receiver != nil {
			written = receiver.received
			result = errors.Join(result, receiver.Close(true))
		}
		stats.Bytes = max(written-stats.Resumed, 0)
		stats.kept = !finished
	}()
	ready := func(reason string) error {
		message := multiwire.Control{Type: multiwire.ControlReady, ReceiverID: receiver.ReceiverID(), Resume: receiver.Resume(), Reason: reason}
		if err := send(message); err != nil {
			return fmt.Errorf("send ready: %w", err)
		}
		return nil
	}
	if err = ready(""); err != nil {
		return stats, err
	}
	if progress != nil && receiver.resumed > 0 {
		progress(receiver.received, receiver.total)
	}

	loopCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	dataCh := make(chan dataResult)
	go func() {
		for {
			payload, err := stream.ReceiveData(loopCtx)
			select {
			case dataCh <- dataResult{payload, err}:
			case <-loopCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	var controlCh chan multiwire.Control // nil (never ready) without a ControlStream
	if cs, ok := stream.(ControlStream); ok {
		controlCh = make(chan multiwire.Control)
		go func() {
			for {
				message, err := cs.ReceiveControl(loopCtx)
				if err != nil {
					return // the link is gone; the DATA reader reports why
				}
				select {
				case controlCh <- message:
				case <-loopCtx.Done():
					return
				}
			}
		}()
	}

	// toHub reopens the Receiver from the files on disk and the sidecar and
	// asks the sender to START it again (D22 direct-failed, D25 "hub").
	toHub := func(reason string) error {
		receiver, err = New(outDir, session, progress)
		if err != nil {
			_ = send(multiwire.Control{Type: multiwire.ControlFail, Reason: "write-error"})
			return err
		}
		written = receiver.received
		stats.Route, stats.Path = "hub", ""
		status("Quay lại nhận qua hub")
		return ready(reason)
	}
	// rejected handles the sender's refusal after "ready" (e.g. "locked": every
	// slot is taken). A receiver that has nothing on disk yet removes the
	// placeholders and the sidecar New created, so no resume hint is shown.
	rejected := func(c multiwire.Control) error {
		if receiver != nil && receiver.received == 0 {
			err := receiver.Close(false)
			receiver, finished = nil, err == nil
		}
		return fmt.Errorf("session rejected: %s", c.Reason)
	}
	var childDone <-chan struct{}  // child.done while croc 1-1 runs
	var childPaths <-chan string   // child.paths while croc 1-1 runs
	var childTick <-chan time.Time // directTicker.C while croc 1-1 runs
	directTicker := time.NewTicker(cfg.progressEvery)
	directTicker.Stop()
	defer directTicker.Stop()
	shownDirect := int64(-1) // last bytes reported while croc 1-1 runs
	// directProgress reports the bytes on disk while croc 1-1 writes them:
	// what the hub wrote before the switch plus what the children wrote.
	directProgress := func() {
		if progress == nil || child == nil {
			return
		}
		n := min(written+child.bytes.Load(), session.TotalSize)
		if n != shownDirect {
			shownDirect = n
			progress(n, session.TotalSize)
		}
	}
	lastProgress := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return stats, ctx.Err()

		case d := <-dataCh:
			if d.err != nil {
				// The sender kicks right after a reject; the reject may still
				// be on its way from the control reader.
				select {
				case c := <-controlCh:
					if c.Type == controlReject {
						return stats, rejected(c)
					}
				case <-time.After(rejectGrace):
				}
				return stats, fmt.Errorf("receive data: %w", d.err)
			}
			if receiver == nil {
				continue // sent before the switch to croc 1-1
			}
			if started.IsZero() {
				started = time.Now()
			}
			before := receiver.received
			done, err := receiver.Accept(d.payload)
			if err != nil {
				reason := "write-error"
				if errors.Is(err, ErrHashMismatch) {
					reason = "hash-mismatch"
				}
				_ = send(multiwire.Control{Type: multiwire.ControlFail, Reason: reason})
				return stats, err
			}
			if done {
				stop()
				ok, total := true, receiver.received
				if err = send(multiwire.Control{Type: multiwire.ControlDone, OK: &ok, Bytes: &total, Token: session.DoneToken}); err != nil {
					return stats, fmt.Errorf("send done: %w", err)
				}
				err = receiver.finish()
				finished = err == nil
				return stats, err
			}
			// Bytes include what an earlier run wrote, so the sender's % is right.
			if receiver.received != before && time.Since(lastProgress) >= 500*time.Millisecond {
				total := receiver.received
				if err = send(multiwire.Control{Type: multiwire.ControlProgress, Bytes: &total}); err != nil {
					return stats, fmt.Errorf("send progress: %w", err)
				}
				lastProgress = time.Now()
			}

		case c := <-controlCh:
			switch {
			case c.Type == controlReject:
				return stats, rejected(c)
			case c.Type == multiwire.ControlDirect && receiver != nil && c.Secret != "":
				// Stop taking DATA, save the sidecar, hand the files to croc.
				written = receiver.received
				err = receiver.Close(true)
				receiver = nil
				if err != nil {
					return stats, err
				}
				if started.IsZero() {
					started = time.Now()
				}
				stats.Route, stats.Path = "1-1", ""
				status("Chuyển sang nhận qua croc 1-1")
				child = startDirect(loopCtx, cfg.direct, c.Secret, outDir, directRetries, cfg.retryDelay)
				childDone, childPaths = child.done, child.paths
				directTicker.Reset(cfg.progressEvery)
				childTick, shownDirect = directTicker.C, -1
			case c.Type == multiwire.ControlHub && receiver == nil:
				child.stop()
				directTicker.Stop()
				child, childDone, childPaths, childTick = nil, nil, nil, nil
				if err = toHub(""); err != nil {
					return stats, err
				}
			}

		case <-childTick:
			directProgress()

		case path := <-childPaths:
			stats.Path = path
			status("croc 1-1 đi qua " + PathLabel(path))

		case <-childDone:
			if ctx.Err() != nil {
				// Ctrl+C ended the child too: not a croc 1-1 failure, so no
				// switch back to the hub. The deferred stats count its bytes.
				return stats, ctx.Err()
			}
			childErr := child.err
			if childErr == nil && progress != nil {
				progress(session.TotalSize, session.TotalSize) // croc 1-1 wrote it all
			} else {
				directProgress() // the bytes kept for the hub to resume from
			}
			directTicker.Stop()
			child, childDone, childPaths, childTick = nil, nil, nil, nil
			if childErr != nil {
				if err = toHub(multiwire.ReasonDirectFailed); err != nil {
					return stats, err
				}
				continue
			}
			// croc 1-1 checked every hash itself (D9).
			stop()
			if err = markVerified(outDir, session); err != nil {
				return stats, err
			}
			written, stats.Direct = session.TotalSize, true
			ok, total := true, session.TotalSize
			if err = send(multiwire.Control{Type: multiwire.ControlDone, OK: &ok, Bytes: &total, Token: session.DoneToken}); err != nil {
				return stats, fmt.Errorf("send done: %w", err)
			}
			err = removeSidecar(outDir, session)
			finished = err == nil
			return stats, err
		}
	}
}
