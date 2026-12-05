// The control messages a receiver and the sender exchange as JSON inside
// DIRECT frames, after the receiver has the session (plan-v2.md "Protocol
// changes", phan-cong-v2.md §3.1). One type for both sides: multisend and
// multirecv used to keep their own copies.
package multiwire

// Control message types (Control.Type).
const (
	ControlReady    = "ready"    // receiver → sender: has the session; carries ReceiverID and Resume
	ControlProgress = "progress" // receiver → sender: Bytes received so far
	ControlDone     = "done"     // receiver → sender: OK, Bytes, Token (multisession.DoneToken)
	ControlFail     = "fail"     // receiver → sender: Reason
	ControlDirect   = "direct"   // sender → receiver: switch to croc 1-1 with Secret
	ControlHub      = "hub"      // sender → receiver: cancel the croc 1-1 child and resume on the hub (D25)
)

// Control is one DIRECT-frame JSON message. Fields are optional pointers
// where a zero value would be ambiguous (Bytes 0, OK false).
type Control struct {
	Type       string       `json:"t"`
	ReceiverID string       `json:"rid,omitempty"`    // ready: 32 hex characters (16 random bytes, D5)
	Resume     []FileResume `json:"resume,omitempty"` // ready
	Bytes      *int64       `json:"bytes,omitempty"`  // progress, done
	OK         *bool        `json:"ok,omitempty"`     // done
	Reason     string       `json:"reason,omitempty"` // fail; ready after a failed 1-1 ("direct-failed", D22)
	Token      []byte       `json:"token,omitempty"`  // done
	Secret     string       `json:"secret,omitempty"` // direct
}

// FileResume is what a resuming receiver already has of one file.
type FileResume struct {
	Idx      int   `json:"idx"`
	Verified bool  `json:"ok"`  // complete and its hash checked
	FirstGap int64 `json:"gap"` // multiple of ChunkSize, or the size if written but not verified
}

// ReasonDirectFailed is the Reason of a "ready" the receiver sends after its
// croc 1-1 child failed three times: the sender puts it back on the hub (D22).
const ReasonDirectFailed = "direct-failed"
