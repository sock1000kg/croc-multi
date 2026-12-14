package multisend

import (
	"context"
	"time"
)

// DefaultMaxDirect is the default limit on concurrent croc 1-1 child transfers
// in the CLI. SendOptions.MaxDirect == 0 means unlimited.
const DefaultMaxDirect = 4

// SendOptions is everything the CLI (`croc send --receivers N ...`) passes to
// Send. Shape is frozen in docs/contracts.md §5.4.
type SendOptions struct {
	Files         []string
	Receivers     int
	Approve       bool
	Pause, Resume func() // suspend and restore progress output around approval
	Relay         string
	RelayPass     string
	Code          string             // trống thì tự sinh
	ThrottleBps   int64              // 0 = không giới hạn
	Progress      func(PeerProgress) // gọi mỗi khi có thay đổi từ từng người nhận
	RouteMode     string             // --route: RouteModeAuto ("" too), RouteModeHub or RouteModeDirect (V1d)
	MaxDirect     int                // maximum concurrent croc 1-1 child transfers (0 = unlimited)
	Debug         bool               // keep the croc 1-1 child's output (multidirect.Options.Debug)
	// DirectCode makes the code for a croc 1-1 child. The CLI makes one that
	// maps to croc's fastest public relay, like `croc send`: on a slow relay
	// the receiver often misses croc's 500 ms budget for learning the
	// sender's LAN address and stays on the relay. nil or an error: a random
	// code (any public relay).
	DirectCode func(context.Context) (string, error)

	direct directPlan // set by Send (D21); sendSession tests set it directly
	// publicHost is the sender's IP as the relay saw it (D26); tests set it.
	publicHost string
}

// PeerProgress is one event for the CLI's progress display, reported through
// SendOptions.Progress. The session coordinator serializes callbacks before Send returns.
//
// Per-receiver states (ID ≥ 2):
//
//	joined     the hub let it in; Addr is its IP (Name not known yet)
//	rejected   admission failed; Reason says why
//	ready      authenticated and ready; Name is its sanitized --name
//	started    START sent for this connection, Route, Started and Total set;
//	           sent again with the new Route when the receiver moves between
//	           the hub and croc 1-1 (V1d, D23–D26); Reason says why
//	           (Reason* constants), "" when nothing moved it
//	receiving  Bytes = plaintext bytes it has written so far (on 1-1: what
//	           the croc child sent, multidirect.Status.Bytes, with Path)
//	done       finished, every hash matched
//	failed     reported an error or its link broke; Reason says why
//	left       disconnected (MEMBER_LEFT) before it was done
//
// Session-wide states (ID 0):
//
//	sending    the upload starts now (the timing clock starts); Total is
//	           the manifest's TotalSize, Bytes is 0
//	uploaded   the upload finished; Bytes = ciphertext bytes sent to the hub
//	           (must stay ≈ Total, whatever the number of receivers)
type PeerProgress struct {
	ID         uint16 // hub member ID: sender is always 1, receivers are 2, 3, 4, ...; 0 = whole session
	Name       string
	Addr       string
	Bytes      int64
	Total      int64
	State      string
	ReceiverID string    // stable slot identity, set on ready
	Started    time.Time // first START of the logical slot, preserved on reconnect
	Route      Route     // started; "" elsewhere
	Path       string    // on RouteDirect: multidirect.Status.Path (lan, direct, derp, relay), "" if not known
	Reason     string
}

// Route is how one receiver gets the data (slot.route, PeerProgress.Route).
type Route string

const (
	RouteHub    Route = "hub" // DATA from the relay's hub
	RouteDirect Route = "1-1" // a croc 1-1 child (src/multidirect, D20)
)
