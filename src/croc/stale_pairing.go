package croc

import (
	"errors"
	"io"
	"syscall"
	"time"
)

// A relay keeps a peer that waits alone in a room until a periodic check
// finds it gone, so for a second or two after a receiver gives up waiting
// (croc receive leaves after 5 s without a sender) the room still holds it.
// A sender that joins then is paired with that departed receiver and reads
// EOF before any handshake. The relay has closed the room by then, so the
// sender joins again and keeps waiting, as it would have if it had arrived a
// moment later. This happens when a receiver is started before the sender,
// as multi-send's croc 1-1 children and retrying scripts do.
const (
	stalePairingRejoins = 5
	stalePairingDelay   = 500 * time.Millisecond
)

// isStalePairing reports whether the wait for a receiver's handshake ended
// because the paired peer had already gone.
func isStalePairing(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET)
}
