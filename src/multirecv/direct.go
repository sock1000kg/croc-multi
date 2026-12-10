// V1f: the receiver's side of the croc 1-1 route (D20, D22, D25;
// phan-cong-v2.md §3.5 and §3.6).
//
// On direct{secret} the receiver stops taking DATA, saves its sidecar and runs
// croc 1-1 into the same --out folder; croc resumes from the same partial
// files (D7). Exit 0 → every file is verified (D9) and "done" goes over the
// hub. A child that fails is retried 3 times, 2 s apart; then the receiver
// goes back to the hub with ready{Reason: direct-failed}. On "hub" (D25) it
// cancels the child and goes back the same way, without a reason.
//
// The child itself is started by src/multidirect (T). This package only gets
// a DirectFunc, so it never builds a croc command line itself.
package multirecv

import (
	"context"
	"errors"
	"sync/atomic"
	"time"
)

// DirectFunc runs croc 1-1 as a receiver with secret into outDir and returns
// when the child exits (nil only for exit 0) or ctx is cancelled. onStatus
// gets the child's path (lan, direct, derp, relay; "" while croc negotiates)
// and the file bytes it has written so far, from its status file: for the
// receiver's output and the bench line of a run that ends while croc 1-1
// runs. The CLI passes multidirect.Receive; tests pass a fake.
type DirectFunc func(ctx context.Context, secret, outDir string, onStatus func(path string, bytes int64)) error

// Retries of a failed croc 1-1 child before going back to the hub (D22).
const (
	directRetries    = 3
	directRetryDelay = 2 * time.Second
	// directProgressEvery is how often the receiver reports progress while
	// croc 1-1 runs: multidirect reads the child's status file every second.
	directProgressEvery = time.Second
)

// errNoDirect is the result of a "direct" when no DirectFunc is set: the
// receiver goes straight back to the hub as if croc 1-1 had failed.
var errNoDirect = errors.New("croc 1-1 is not available in this build")

// directRun is one running croc 1-1 attempt series.
type directRun struct {
	cancel context.CancelFunc
	done   chan struct{} // closed when the run has ended; err is then set
	err    error
	bytes  atomic.Int64 // file bytes written by every attempt so far
	paths  chan string  // each new path the child reports (dropped if nobody reads)
}

// startDirect runs run in the background, retrying a failure up to retries
// times, delay apart. The partial files are kept between attempts, so each
// retry continues where the last one stopped. Cancelling ctx (or stop) ends
// it; the result is then ctx's error.
func startDirect(ctx context.Context, run DirectFunc, secret, outDir string, retries int, delay time.Duration) *directRun {
	ctx, cancel := context.WithCancel(ctx)
	d := &directRun{cancel: cancel, done: make(chan struct{}), paths: make(chan string, 4)}
	go func() {
		defer close(d.done)
		if run == nil {
			d.err = errNoDirect
			return
		}
		var err error
		lastPath := ""
		for attempt := 0; ; attempt++ {
			// Each retry resumes, so its child counts only new bytes.
			before := d.bytes.Load()
			onStatus := func(path string, n int64) {
				d.bytes.Store(before + n)
				if path != "" && path != lastPath {
					lastPath = path
					select {
					case d.paths <- path:
					default:
					}
				}
			}
			if err = run(ctx, secret, outDir, onStatus); err == nil || ctx.Err() != nil || attempt == retries {
				break
			}
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
			}
			if ctx.Err() != nil {
				break
			}
		}
		if err != nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		d.err = err
	}()
	return d
}

// stop cancels the child and waits for it to exit (D22: the child never
// outlives the hub link). Safe on nil.
func (d *directRun) stop() {
	if d == nil {
		return
	}
	d.cancel()
	<-d.done
}
