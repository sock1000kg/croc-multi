// Status file for multi-send's 1-1 route (docs/plan-v2.md D25): when
// Options.StatusFile is set, Send and Receive write {"path","bytes"} there
// every second, so the multi-send process that started this croc as a child
// can see which path the transfer took and how much it moved, without
// parsing output.
package croc

import (
	"encoding/json"
	"os"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
)

// statusFileInterval is how often Send and Receive rewrite Options.StatusFile.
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
	Bytes int64  `json:"bytes"` // file data sent (or, receiving, written) so far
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

// writeStatusFile overwrites Options.StatusFile in place with s. Not temp-file-and-rename: on Windows a rename over a file the parent
// is reading fails ("Access is denied"). A reader may instead catch the file
// empty or half written; neither parses as JSON (the object's closing brace
// is the last byte written), so readers skip a read that doesn't parse and
// keep the previous value.
func (c *Client) writeStatusFile(s Status) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return os.WriteFile(c.Options.StatusFile, b, 0o600)
}

// startStatusFile writes the status file every statusFileInterval until the
// returned stop is called; stop writes it one last time and waits. The last
// write keeps the path seen while sending: by then croc may have torn the
// data path down, and a closed tailcat bundle reports "derp" even for a
// transfer that ran direct (seen 2026-12-03).
func (c *Client) startStatusFile() (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	lastPath := ""
	write := func(final bool) {
		s := Status{Path: c.dataPathName(), Bytes: c.statusBytes.Load()}
		if final && lastPath != "" {
			s.Path = lastPath
		}
		if s.Path != "" {
			lastPath = s.Path
		}
		if err := c.writeStatusFile(s); err != nil {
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
				write(true)
				return
			case <-tick.C:
				write(false)
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}
