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

// Stats is the timing of one received session (phan-cong.md, "Định dạng
// chung"): the clock starts at the first DATA frame of this run and stops
// once all-end has been accepted (every hash matched), just before "done" is
// sent. On failure it stops at the error.
type Stats struct {
	Bytes   int64         // plaintext file bytes written in this run
	Resumed int64         // bytes already on disk from an earlier run
	Elapsed time.Duration // 0 if no DATA arrived
	kept    bool          // partial files and sidecar kept: re-running resumes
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
	_, err := receiveStream(ctx, stream, outDir, session, progress)
	return err
}

// receiveStream is ReceiveStream that also reports the timing.
func receiveStream(ctx context.Context, stream Stream, outDir string, session Session, progress func(int64, int64)) (stats Stats, result error) {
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
	defer func() {
		stop()
		stats.Bytes = max(receiver.received-receiver.resumed, 0)
		stats.kept = !receiver.finished
		result = errors.Join(result, receiver.Close(true))
	}()
	ready := multiwire.Control{Type: multiwire.ControlReady, ReceiverID: receiver.ReceiverID(), Resume: receiver.Resume()}
	if err = send(ready); err != nil {
		return stats, fmt.Errorf("send ready: %w", err)
	}
	if progress != nil && receiver.resumed > 0 {
		progress(receiver.received, receiver.total)
	}
	lastProgress := time.Time{}
	for {
		if err = ctx.Err(); err != nil {
			return stats, err
		}
		payload, err := stream.ReceiveData(ctx)
		if err != nil {
			return stats, fmt.Errorf("receive data: %w", err)
		}
		if started.IsZero() {
			started = time.Now()
		}
		before := receiver.received
		done, err := receiver.Accept(payload)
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
			return stats, receiver.finish()
		}
		// Bytes include what an earlier run wrote, so the sender's % is right.
		if receiver.received != before && time.Since(lastProgress) >= 500*time.Millisecond {
			total := receiver.received
			if err = send(multiwire.Control{Type: multiwire.ControlProgress, Bytes: &total}); err != nil {
				return stats, fmt.Errorf("send progress: %w", err)
			}
			lastProgress = time.Now()
		}
	}
}
