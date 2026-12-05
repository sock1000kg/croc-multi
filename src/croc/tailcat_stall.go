package croc

import (
	"errors"
	"fmt"
	"os"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/termui"
)

// tailcatDataStallTimeout is how long one data send may stay blocked on a
// Tailcat path before an auto-transport sender gives Tailcat up. A path can
// finish setup (path=direct) and then carry nothing: a link MTU too small
// for Tailcat's UDP packets drops every data packet while the small setup
// packets get through. The 30 s setup limit no longer applies by then, so
// croc stayed on such a path and the transfer never moved.
//
// A blocked send is the signal, not slow progress: on a slow but working
// path each chunk's send still completes, while an idle sender, a receiver
// busy between files or one deciding whether to accept has no send pending.
var tailcatDataStallTimeout = 20 * time.Second

var errTailcatStalled = errors.New("Tailcat path carried no data")

// dataSendBegin and dataSendEnd bracket each file-data send, so
// watchTailcatDataStall can tell a send that never returns.
func (c *Client) dataSendBegin() {
	if c.dataSendsInFlight.Add(1) == 1 {
		c.dataSendProgress.Store(time.Now().UnixNano())
	}
}

func (c *Client) dataSendEnd() {
	c.dataSendProgress.Store(time.Now().UnixNano())
	c.dataSendsInFlight.Add(-1)
}

// tailcatGivenUp reports whether an earlier attempt of this transfer found
// Tailcat carrying no data: the reconnect, and any later one, use the relay.
func (c *Client) tailcatGivenUp() bool {
	return c.Options.Transport == TransportAuto && c.tailcatStalled.Load()
}

// watchTailcatDataStall ends the attempt when a send has been blocked on
// Tailcat for tailcatDataStallTimeout. The attempt then fails as a
// disconnect, so transferWithReconnect reconnects and resumes over the relay.
// Only an auto-transport sender gives Tailcat up: --transport derp asked for
// Tailcat alone.
func (c *Client) watchTailcatDataStall(attempt *transferAttemptState) {
	if attempt == nil || attempt.ctx == nil || !c.Options.IsSender || c.Options.Transport != TransportAuto ||
		c.selectedDataTransport.Load() != selectedTransportTailcat {
		return
	}
	attempt.tailcatStallWatch.Do(func() {
		tick := max(tailcatDataStallTimeout/10, 50*time.Millisecond)
		go func() {
			ticker := time.NewTicker(tick)
			defer ticker.Stop()
			for {
				select {
				case <-attempt.ctx.Done():
					return
				case <-ticker.C:
				}
				if c.dataSendsInFlight.Load() == 0 {
					continue
				}
				blocked := time.Since(time.Unix(0, c.dataSendProgress.Load()))
				if blocked < tailcatDataStallTimeout {
					continue
				}
				c.tailcatStalled.Store(true)
				log.Debugf("Tailcat send blocked for %s; reconnecting over the relay", blocked.Round(time.Second))
				output, colorEnabled := termui.Output(os.Stderr)
				fmt.Fprintf(output, "\n%s\n", termui.Warning("Tailcat stopped carrying data. Switching to the relay...", colorEnabled))
				attempt.report(transferDisconnectError{err: errTailcatStalled})
				return
			}
		}()
	})
}
