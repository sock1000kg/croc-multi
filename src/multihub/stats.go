// STATS: every StatsInterval the hub tells the sender how many bytes it has
// taken in and how many it has written to each receiver. Raw counters only;
// the sender turns them into rates for its route choice (plan-v2.md,
// route.go; contracts.md §2.1).
package multihub

import (
	"time"

	"github.com/schollz/croc/v11/src/multiwire"
)

// DefaultStatsInterval is how often a room's sender gets STATS.
const DefaultStatsInterval = 2 * time.Second

// sendStats reports r's counters to its sender every StatsInterval until stop
// is closed, from the moment the room opens: before anyone joins, the ingest
// counter alone is the sender's upload rate x (plan-v2 D24).
func (hub *Hub) sendStats(r *room, stop <-chan struct{}) {
	tick := time.NewTicker(hub.cfg.StatsInterval)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
		}
		stats := multiwire.Stats{Ingest: uint64(r.spool.Size()), Delivered: map[uint16]uint64{}}
		hub.mu.Lock()
		for id, m := range r.members {
			stats.Delivered[id] = m.delivered.Load()
		}
		hub.mu.Unlock()
		payload, err := multiwire.EncodeStats(stats) // fails only above 255 members; maxReceivers is a u8
		if err != nil {
			continue
		}
		if r.sender.Send(encode(multiwire.Frame{Type: multiwire.TypeStats, To: multiwire.SenderID, Payload: payload})) != nil {
			return
		}
	}
}
