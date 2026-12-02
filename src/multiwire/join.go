// JOIN payloads (docs/contracts.md §2.1, plan-v2.md D14). One parser and one
// builder, so the hub and the clients never slice the bytes by hand.
package multiwire

import (
	"encoding/binary"
	"errors"
	"math"
)

const (
	joinReceiverSize = 2     // version | role
	joinSenderSize   = 3 + 8 // version | role | maxReceivers | totalSize u64
)

// Join is a decoded JOIN payload. MaxReceivers and TotalSize are zero for a
// receiver.
type Join struct {
	Version      uint8
	Role         Role
	MaxReceivers uint8 // 0 = the hub's own limit
	TotalSize    int64 // the sender's files in bytes; the hub reserves its buffer from it
}

// JoinReceiverPayload is a receiver's JOIN payload.
func JoinReceiverPayload() []byte { return []byte{Version, byte(RoleReceiver)} }

// JoinSenderPayload is a sender's JOIN payload.
func JoinSenderPayload(maxReceivers uint8, total int64) []byte {
	b := make([]byte, joinSenderSize)
	b[0], b[1], b[2] = Version, byte(RoleSender), maxReceivers
	binary.LittleEndian.PutUint64(b[3:], uint64(total))
	return b
}

// ErrBadJoin is a JOIN whose length does not match its role, or an unknown
// role. A wrong version is not an error here: check Join.Version.
var ErrBadJoin = errors.New("malformed JOIN")

// ParseJoin decodes a JOIN payload.
func ParseJoin(p []byte) (Join, error) {
	if len(p) < joinReceiverSize {
		return Join{}, ErrBadJoin
	}
	j := Join{Version: p[0], Role: Role(p[1])}
	if j.Version != Version {
		return j, nil // the caller answers bad-version; the rest may differ
	}
	switch j.Role {
	case RoleReceiver:
		if len(p) != joinReceiverSize {
			return Join{}, ErrBadJoin
		}
	case RoleSender:
		if len(p) != joinSenderSize {
			return Join{}, ErrBadJoin
		}
		total := binary.LittleEndian.Uint64(p[3:])
		if total > math.MaxInt64 {
			return Join{}, ErrBadJoin
		}
		j.MaxReceivers, j.TotalSize = p[2], int64(total)
	default:
		return Join{}, ErrBadJoin
	}
	return j, nil
}
