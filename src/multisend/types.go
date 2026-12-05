package multisend

import "time"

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
}

// PeerProgress is one event for the CLI's progress display, reported through
// SendOptions.Progress. The session coordinator serializes callbacks before Send returns.
//
// Per-receiver states (ID ≥ 2):
//
//	joined     the hub let it in; Addr is its IP (Name not known yet)
//	rejected   admission failed; Reason says why
//	ready      authenticated and ready; Name is its sanitized --name
//	started    START sent for this connection, Route and Total set
//	receiving  Bytes = plaintext bytes it has written so far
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
	Route      string    // hub for V1c
	Reason     string
}
