// Status file for multi-send's 1-1 route (docs/plan-v2.md D25): when
// Options.StatusFile is set, Send writes {"path","bytes"} there every second,
// so the multi-send sender that started this croc as a child process can see
// which path the transfer took and how fast it goes, without parsing output.
package croc

import (
	"encoding/json"
	"os"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
)

// statusFileInterval is how often Send rewrites Options.StatusFile.
const statusFileInterval = time.Second

// Path values written to the status file.
const (
	StatusPathLAN    = "lan"    // relay transport over a peer-to-peer route (the sender's local relay)
	StatusPathRelay  = "relay"  // through the croc relay
	StatusPathDirect = "direct" // tailcat, direct
	StatusPathDERP   = "derp"   // tailcat, through a DERP server
)

// Status is the content of Options.StatusFile.
type Status struct {
	Path  string `json:"path"`  // one of the StatusPath values, or "" while not chosen yet
	Bytes int64  `json:"bytes"` // file data sent so far
}

// dataPathName names the data path this client uses now, or "" if none is
// chosen yet.
func (c *Client) dataPathName() string {
	switch c.selectedDataTransport.Load() {
	case selectedTransportRelay:
		if c.peerToPeerDataPath() {
			return StatusPathLAN
		}
		return StatusPathRelay
	case selectedTransportTailcat:
		if c.peerToPeerDataPath() {
			return StatusPathDirect
		}
		return StatusPathDERP
	default:
		return ""
	}
}

// writeStatusFile replaces Options.StatusFile with the current status. It
// writes a temporary file and renames it, so a reader never sees half a file.
func (c *Client) writeStatusFile() error {
	b, err := json.Marshal(Status{Path: c.dataPathName(), Bytes: c.statusBytes.Load()})
	if err != nil {
		return err
	}
	tmp := c.Options.StatusFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.Options.StatusFile)
}

// startStatusFile writes the status file every statusFileInterval until the
// returned stop is called; stop writes it one last time and waits.
func (c *Client) startStatusFile() (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	write := func() {
		if err := c.writeStatusFile(); err != nil {
			log.Debugf("status file: %v", err)
		}
	}
	go func() {
		defer close(finished)
		tick := time.NewTicker(statusFileInterval)
		defer tick.Stop()
		for {
			select {
			case <-done:
				write()
				return
			case <-tick.C:
				write()
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}
