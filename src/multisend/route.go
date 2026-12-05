// D23-D25: when to move a receiver from the hub to croc 1-1 and whether to
// keep it there, see docs/plan-v2.md and docs/danh-doi.md §2 and §3.2.
//
// With the auto transport croc 1-1 tries a direct path only for transfers of
// at least 128 MiB (src/croc/tailcat_negotiation.go); below that it gets the
// LAN or croc's public relay, and keepDirect moves the receiver back if that
// is slower than the hub was.
package multisend

import (
	"net/netip"
	"time"
)

// Route rule constants (phan-cong-v2.md §3.4). Variables only so tests can
// shrink the timings.
var (
	rateWindow    = 10 * time.Second // rates are measured over this window
	decideEvery   = 10 * time.Second // how often pickMove runs
	checkAfter    = 15 * time.Second // keepDirect runs this long after a move
	minHubLeft    = 30 * time.Second // a receiver needs this long left on the hub to move
	moveFactor    = 1.5              // D23: r × 1.5 < x / (m + 2 or 1)
	keepFactor    = 1.05             // D25: keep 1-1 when at least 5 % faster than the hub
	minRateWindow = 0.8              // a rate needs samples spanning ≥ 80 % of rateWindow
)

// HubPeer is one receiver on the hub, as pickMove sees it.
type HubPeer struct {
	ID        uint16
	Rate      float64 // bytes/s delivered by the hub over the last rateWindow
	Remaining int64   // bytes it still lacks
}

// pickMove (D23) returns the slowest receiver on the hub when moving it to
// croc 1-1 still beats the hub for it: Rate × 1.5 < x / (direct + 2) while
// the hub is still taking in the upload, x / (direct + 1) after, and it has at
// least minHubLeft left at its hub rate. x is the sender's upload rate (D24),
// direct the number of receivers on 1-1 now.
func pickMove(peers []HubPeer, x float64, direct int, uploadDone bool) (id uint16, ok bool) {
	if x <= 0 || len(peers) == 0 {
		return 0, false
	}
	slowest := -1
	for i, p := range peers {
		if p.Rate <= 0 || p.Remaining <= 0 {
			continue // no measurement yet, or nothing left to gain
		}
		if slowest < 0 || p.Rate < peers[slowest].Rate {
			slowest = i
		}
	}
	if slowest < 0 {
		return 0, false
	}
	p := peers[slowest]
	streams := float64(direct + 2) // the hub counts as one stream on the upload
	if uploadDone {
		streams = float64(direct + 1)
	}
	if p.Rate*moveFactor >= x/streams {
		return 0, false
	}
	if float64(p.Remaining)/p.Rate < minHubLeft.Seconds() {
		return 0, false
	}
	return p.ID, true
}

// keepDirect (D25) keeps a receiver on croc 1-1 when its rate there is at
// least 5 % above its hub rate just before the move, whatever the path.
func keepDirect(directRate, hubRateBefore float64) bool {
	return directRate >= keepFactor*hubRateBefore
}

// keepLAN (D26) keeps a croc 1-1 child on the sender's network unless it is
// clearly slower than the hub: 1.5 × its rate < hubRate (lanReference). Equal speed stays: going back costs a switch and
// adds one more receiver to the hub's shared links, while the LAN costs the
// others nothing. The margin is D23's, so "clearly" means the same both ways.
func keepLAN(lanRate, hubRate float64) bool {
	return lanRate*moveFactor >= hubRate
}

// rateSample is one cumulative byte count at a point in time.
type rateSample struct {
	at    time.Time
	bytes int64
}

// rateMeter turns cumulative byte counts (STATS, the croc child's status
// file) into a rate over the last rateWindow.
type rateMeter struct{ samples []rateSample }

func (m *rateMeter) add(at time.Time, bytes int64) {
	m.samples = append(m.samples, rateSample{at, bytes})
	// Keep one sample at or before the window start, drop older ones.
	cut := 0
	for i := range m.samples {
		if at.Sub(m.samples[i].at) >= rateWindow {
			cut = i
		}
	}
	m.samples = m.samples[cut:]
}

// rate returns bytes/s over the last rateWindow, and false while the samples
// span too little of it to say.
func (m *rateMeter) rate() (float64, bool) {
	if len(m.samples) < 2 {
		return 0, false
	}
	first, last := m.samples[0], m.samples[len(m.samples)-1]
	span := last.at.Sub(first.at)
	if span < time.Duration(minRateWindow*float64(rateWindow)) {
		return 0, false
	}
	return float64(last.bytes-first.bytes) / span.Seconds(), true
}

// sameNetwork (D26) reports whether the sender and a receiver, by the public
// addresses the relay saw, are probably behind one router: the same IPv4
// address, or the same IPv6 /64. Loopback says nothing (a relay on this
// machine sees everyone there).
func sameNetwork(a, b string) bool {
	x, err := netip.ParseAddr(a)
	if err != nil {
		return false
	}
	y, err := netip.ParseAddr(b)
	if err != nil {
		return false
	}
	x, y = x.Unmap(), y.Unmap()
	if x.IsLoopback() || x.IsUnspecified() || x.Is4() != y.Is4() {
		return false
	}
	if x.Is4() {
		return x == y
	}
	px, _ := x.Prefix(64)
	py, _ := y.Prefix(64)
	return px == py
}
