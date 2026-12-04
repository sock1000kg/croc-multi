// Hub control frames added by plan-v2 (docs/contracts.md §2.1): START, STOP
// and STATS. The sender drives the hub's per-receiver stream with START and
// STOP; the hub reports raw byte counters with STATS and the sender computes
// rates from them (plan-v2.md, route.go).
package multiwire

import (
	"encoding/binary"
	"errors"
	"slices"
)

var errBadControl = errors.New("malformed hub control frame")

// StartPayload asks the hub to stream the room's spool to member id,
// beginning with record k (RecordIndex). A START for a member already
// streaming restarts it at k.
func StartPayload(id uint16, k uint64) []byte {
	b := make([]byte, 10)
	binary.LittleEndian.PutUint16(b, id)
	binary.LittleEndian.PutUint64(b[2:], k)
	return b
}

// ParseStart decodes a START payload.
func ParseStart(p []byte) (id uint16, k uint64, err error) {
	if len(p) != 10 {
		return 0, 0, errBadControl
	}
	return binary.LittleEndian.Uint16(p), binary.LittleEndian.Uint64(p[2:]), nil
}

// StopPayload asks the hub to stop sending DATA to member id (it moves to the
// croc 1-1 route). Its DIRECT frames keep flowing.
func StopPayload(id uint16) []byte {
	b := make([]byte, 2)
	binary.LittleEndian.PutUint16(b, id)
	return b
}

// ParseStop decodes a STOP payload.
func ParseStop(p []byte) (id uint16, err error) {
	if len(p) != 2 {
		return 0, errBadControl
	}
	return binary.LittleEndian.Uint16(p), nil
}

// Stats is one STATS report: bytes the hub has taken from the sender, and
// bytes it has written to each started receiver, since the room opened.
type Stats struct {
	Ingest    uint64
	Delivered map[uint16]uint64
}

// statsEntry is one member's part of a STATS payload: memberID u16 | delivered u64.
const statsEntry = 2 + 8

// MaxStatsMembers is how many receivers one STATS frame can list (count is a u8).
const MaxStatsMembers = 255

// EncodeStats builds a STATS payload, members in increasing ID order so the
// bytes are deterministic. It fails for more than MaxStatsMembers members.
func EncodeStats(s Stats) ([]byte, error) {
	if len(s.Delivered) > MaxStatsMembers {
		return nil, errBadControl
	}
	ids := make([]uint16, 0, len(s.Delivered))
	for id := range s.Delivered {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	b := make([]byte, 9, 9+statsEntry*len(ids))
	binary.LittleEndian.PutUint64(b, s.Ingest)
	b[8] = byte(len(ids))
	for _, id := range ids {
		b = binary.LittleEndian.AppendUint16(b, id)
		b = binary.LittleEndian.AppendUint64(b, s.Delivered[id])
	}
	return b, nil
}

// ParseStats decodes a STATS payload.
func ParseStats(p []byte) (Stats, error) {
	if len(p) < 9 || len(p) != 9+statsEntry*int(p[8]) {
		return Stats{}, errBadControl
	}
	s := Stats{Ingest: binary.LittleEndian.Uint64(p), Delivered: make(map[uint16]uint64, p[8])}
	for e := p[9:]; len(e) > 0; e = e[statsEntry:] {
		s.Delivered[binary.LittleEndian.Uint16(e)] = binary.LittleEndian.Uint64(e[2:])
	}
	return s, nil
}
