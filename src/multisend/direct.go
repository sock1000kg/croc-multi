// moving one receiver between the hub and a croc 1-1 child.
// Only the coordinator goroutine calls these methods; the croc child reports
// back through s.children.
package multisend

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/multidirect"
	"github.com/schollz/croc/v11/src/multiwire"
)

// Route modes of SendOptions.RouteMode (`croc send --route`).
const (
	RouteModeAuto   = "auto"   // D23: move receivers one at a time while it pays (default)
	RouteModeHub    = "hub"    // never move anyone
	RouteModeDirect = "direct" // move everyone right after ready, no D25 check
)

// ValidRouteMode reports whether m is a --route value ("" means auto).
func ValidRouteMode(m string) bool {
	return m == "" || m == RouteModeAuto || m == RouteModeHub || m == RouteModeDirect
}

// directSend runs the sender's croc child. Tests replace it.
var directSend = multidirect.Send

// directPlan is what the croc child needs, computed once by Send (D21).
type directPlan struct {
	ok               bool
	reason           string   // why not, when !ok
	paths            []string // the arguments the user gave
	exclusions       []string //  --exclude-file list
	relay, relayPass string   // empty: croc's public relay (D20); tests set a local one
}

// childEvent is one report from a slot's croc child.
type childEvent struct {
	slot   *slot
	gen    int
	status *multidirect.Status // nil when the child exited
	err    error
}

func (s *sendCoordinator) sendControl(id uint16, c multiwire.Control) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.link.Send(multiwire.Frame{Type: multiwire.TypeDirect, To: id, Payload: b})
}

// childCode is the code for a croc 1-1 child: SendOptions.DirectCode,
// unless a test relay is set (D20) or it fails; otherwise a random code.
func (s *sendCoordinator) childCode() (string, error) {
	if s.opts.DirectCode != nil && s.plan.relay == "" {
		if code, err := s.opts.DirectCode(s.ctx); err == nil && code != "" {
			return code, nil
		}
	}
	return codephrase.Generate()
}

// Kinds of move to croc 1-1.
type moveKind int

const (
	moveFixed moveKind = iota // --route direct, or a slot already on 1-1 that reconnected: no check
	moveRate                  // D23: keepDirect compares rates after checkAfter (D25)
	moveLAN                   // D26: same public IP as the sender; back to the hub unless it took the LAN
)

// Why a receiver changed route: PeerProgress.Reason on "started".
const (
	ReasonSameNetwork = "same-network"  // D26: to 1-1, it shares the sender's public IP
	ReasonFaster      = "faster"        // D23: to 1-1, predicted faster than the hub
	ReasonRouteDirect = "route-direct"  // to 1-1 because of --route direct
	ReasonSlower      = "slower"        // D25/D26: back to the hub, 1-1 measured slower
	ReasonNotLAN      = "not-lan"       // D26: back to the hub, the child did not take the LAN
	ReasonFailed      = "direct-failed" // D22: back to the hub, croc 1-1 failed
)

// moveDirect moves sl to croc 1-1: STOP its hub stream, start the croc child
// first (D22: a croc receiver without a sender gives up after ~5 s), then
// tell the receiver the secret.
func (s *sendCoordinator) moveDirect(sl *slot, kind moveKind) error {
	secret, err := s.childCode()
	if err != nil {
		return err
	}
	if err = s.link.Send(multiwire.Frame{Type: multiwire.TypeStop, Payload: multiwire.StopPayload(sl.member)}); err != nil {
		return err
	}
	sl.stopChild()
	childCtx, cancel := context.WithCancel(s.ctx)
	sl.childCancel = cancel
	sl.gen++
	gen := sl.gen
	opts := multidirect.Options{Relay: s.plan.relay, RelayPass: s.plan.relayPass, Secret: secret,
		Paths: s.plan.paths, Exclusions: s.plan.exclusions, Debug: s.opts.Debug}
	s.workers.Go(func() {
		post := func(e childEvent) {
			select {
			case s.children <- e:
			case <-s.ctx.Done():
			}
		}
		err := directSend(childCtx, opts, func(st multidirect.Status) {
			post(childEvent{slot: sl, gen: gen, status: &st})
		})
		post(childEvent{slot: sl, gen: gen, err: err})
	})
	if err = s.sendControl(sl.member, multiwire.Control{Type: multiwire.ControlDirect, Secret: secret}); err != nil {
		return err
	}
	if kind == moveLAN {
		sl.sameNet, sl.lanTried = true, true
		sl.lanCheckAt = time.Now().Add(checkAfter)
	} else if !sl.sameNet {
		s.xFrozen = true // D24: after the first child the hub only gets part of x
	}
	sl.route, sl.moved, sl.path = RouteDirect, true, ""
	sl.directMeter = rateMeter{}
	sl.bytesAtMove = sl.bytes
	if kind == moveRate {
		rate, _ := sl.hubMeter.rate()
		sl.hubRateBefore = rate
		s.checking, s.checkAt = sl, time.Now().Add(checkAfter)
	}
	reason := map[moveKind]string{moveLAN: ReasonSameNetwork, moveRate: ReasonFaster}[kind]
	if kind == moveFixed && s.mode == RouteModeDirect {
		reason = ReasonRouteDirect
	}
	s.report(PeerProgress{ID: sl.member, State: "started", Route: RouteDirect, Total: s.session.TotalSize, Started: sl.started, Reason: reason})
	return nil
}

// activeDirect counts slots that currently have a running croc 1-1 child.
func (s *sendCoordinator) activeDirect() int {
	n := 0
	for _, sl := range s.slots {
		if sl.childCancel != nil {
			n++
		}
	}
	return n
}

// internetDirect counts non-LAN slots currently on croc 1-1 (m in D23).
func (s *sendCoordinator) internetDirect() int {
	n := 0
	for _, sl := range s.slots {
		if sl.route == RouteDirect && !sl.sameNet && !sl.done && sl.member != 0 {
			n++
		}
	}
	return n
}

// enqueueOrMoveDirect starts a croc 1-1 child immediately if under maxDirect,
// or queues sl in FIFO order until an active child finishes.
func (s *sendCoordinator) enqueueOrMoveDirect(sl *slot, kind moveKind) error {
	if s.maxDirect > 0 && s.activeDirect() >= s.maxDirect {
		sl.queuedKind = kind
		if !slices.Contains(s.directQueue, sl) {
			s.directQueue = append(s.directQueue, sl)
		}
		return nil
	}
	return s.moveDirect(sl, kind)
}

// drainDirectQueue starts waiting slots in FIFO order while activeDirect < maxDirect.
func (s *sendCoordinator) drainDirectQueue() error {
	for len(s.directQueue) > 0 && (s.maxDirect <= 0 || s.activeDirect() < s.maxDirect) {
		sl := s.directQueue[0]
		s.directQueue = s.directQueue[1:]
		if sl.done || sl.member == 0 {
			continue
		}
		if err := s.moveDirect(sl, sl.queuedKind); err != nil {
			return err
		}
	}
	return nil
}

// onChild handles a status line or the exit of a slot's croc child.
func (s *sendCoordinator) onChild(e childEvent) error {
	sl := e.slot
	if e.gen != sl.gen || sl.route != RouteDirect {
		return nil // a child that was already replaced or cancelled
	}
	if e.status != nil {
		sl.directMeter.add(time.Now(), e.status.Bytes)
		sl.path = e.status.Path
		if sl.member != 0 && !sl.done {
			s.report(PeerProgress{ID: sl.member, State: "receiving", Bytes: min(sl.bytesAtMove+e.status.Bytes, s.session.TotalSize), Path: sl.path})
		}
		return nil
	}
	// The child exited. Success or not, the result comes from the receiver
	// over the hub: done (with token) or ready{direct-failed} after its own
	// retries (D22).
	sl.childCancel = nil
	return s.drainDirectQueue()
}

// moveBack (D25) cancels the croc child and tells the receiver to come back;
// its ready{resume} then restarts the hub stream (backToHub).
func (s *sendCoordinator) moveBack(sl *slot, reason string) error {
	sl.stopChild()
	sl.backReason = reason
	if sl.member == 0 {
		return nil // it left; a rejoin is handled as a new join
	}
	return s.sendControl(sl.member, multiwire.Control{Type: multiwire.ControlHub})
}

// backToHub handles a "ready" from a receiver that is already started: after
// moveBack, or after its croc 1-1 failed (ready{direct-failed}, D22). The
// slot stays on the hub for good.
func (s *sendCoordinator) backToHub(id uint16, sl *slot, msg multiwire.Control) error {
	if sl.route != RouteDirect {
		return nil
	}
	sl.stopChild()
	sl.route = RouteHub
	if sl.sameNet {
		// The LAN guess was wrong (D26): D23 may still move it later.
		sl.sameNet, sl.moved, sl.lanCheckAt = false, false, time.Time{}
	}
	if s.checking == sl {
		s.checking = nil
	}
	k, err := resumeRecord(s.sizes, msg.Resume)
	if err != nil {
		k = 0 // resend everything rather than drop the receiver
	}
	sl.hubMeter = rateMeter{}
	if err = s.link.Send(multiwire.Frame{Type: multiwire.TypeStart, Payload: multiwire.StartPayload(id, k)}); err != nil {
		return err
	}
	reason := sl.backReason
	if msg.Reason == multiwire.ReasonDirectFailed {
		reason = ReasonFailed
	}
	sl.backReason = ""
	s.report(PeerProgress{ID: id, State: "started", Route: RouteHub, Total: s.session.TotalSize, Started: sl.started, Reason: reason})
	return s.drainDirectQueue()
}

// onStats records one STATS report: x while it may still be measured (D24)
// and each hub receiver's delivered bytes.
func (s *sendCoordinator) onStats(st multiwire.Stats, now time.Time) {
	if !s.xFrozen && !s.uploaded {
		s.ingest.add(now, int64(st.Ingest))
		if r, ok := s.ingest.rate(); ok {
			s.x = r
		}
	}
	for id, delivered := range st.Delivered {
		if sl := s.members[id]; sl != nil && sl.route == RouteHub {
			sl.hubMeter.add(now, int64(delivered))
		}
	}
}

// checkLAN runs the D26 checks that are due. A child that did not stay local
// ("lan", or "direct": a hairpin through the shared router) was a wrong
// guess and goes back at once. Among local children clearly slower than the
// hub, only the slowest goes back, and the next one no sooner than
// checkAfter later: the LAN children share one link, so one leaving speeds
// up the rest, and its hub rate becomes the reference for the next check.
// Returning them all at once would put the whole class on the hub, each
// judged against a rate meant for one receiver.
func (s *sendCoordinator) checkLAN(now time.Time) error {
	var slowest *slot
	var slowestRate float64
	var waiting []*slot
	for _, sl := range s.slots {
		if sl.lanCheckAt.IsZero() || now.Before(sl.lanCheckAt) {
			continue
		}
		sl.lanCheckAt = time.Time{}
		if sl.route != RouteDirect || sl.done {
			continue
		}
		if sl.path != "lan" && sl.path != "direct" {
			if err := s.moveBack(sl, ReasonNotLAN); err != nil {
				return err
			}
			continue
		}
		rate, ok := sl.directMeter.rate()
		if !ok || keepLAN(rate, s.lanReference()) {
			continue // kept for good
		}
		waiting = append(waiting, sl)
		if slowest == nil || rate < slowestRate {
			slowest, slowestRate = sl, rate
		}
	}
	returned := false
	if slowest != nil && !now.Before(s.nextLANReturn) {
		slowest.lanBack = true
		s.nextLANReturn = now.Add(checkAfter)
		if err := s.moveBack(slowest, ReasonSlower); err != nil {
			return err
		}
		returned = true
	}
	for _, sl := range waiting {
		if !(returned && sl == slowest) {
			sl.lanCheckAt = s.nextLANReturn // checked again once the last return settles
		}
	}
	return nil
}

// lanReference (D26) is what a receiver on the sender's network could get
// from the hub: the best hub rate among receivers that came back from the
// LAN (they share the same links), or x before any has. Receivers on other
// networks say nothing about the sender's network.
func (s *sendCoordinator) lanReference() float64 {
	best := 0.0
	for _, sl := range s.members {
		if sl.route != RouteHub || sl.done || !sl.lanBack {
			continue
		}
		if r, ok := sl.hubMeter.rate(); ok && r > best {
			best = r
		}
	}
	if best == 0 {
		return s.x
	}
	return best
}

// tick runs the D25 and D26 checks that are due and, every decideEvery, D23.
func (s *sendCoordinator) tick(now time.Time) error {
	if err := s.checkLAN(now); err != nil {
		return err
	}
	if sl := s.checking; sl != nil && !now.Before(s.checkAt) {
		s.checking = nil
		rate, _ := sl.directMeter.rate()
		if sl.route == RouteDirect && !sl.done && !keepDirect(rate, sl.hubRateBefore) {
			if err := s.moveBack(sl, ReasonSlower); err != nil {
				return err
			}
		}
	}
	if s.mode != RouteModeAuto || !s.plan.ok || s.checking != nil || now.Before(s.nextDecide) || (s.maxDirect > 0 && s.activeDirect() >= s.maxDirect) {
		return nil
	}
	s.nextDecide = now.Add(decideEvery)
	var peers []HubPeer
	for id, sl := range s.members {
		if sl.route != RouteHub || sl.moved || sl.done {
			continue
		}
		rate, ok := sl.hubMeter.rate()
		if !ok {
			continue
		}
		peers = append(peers, HubPeer{ID: id, Rate: rate, Remaining: s.session.TotalSize - sl.bytes})
	}
	if id, ok := pickMove(peers, s.x, s.internetDirect(), s.uploaded); ok {
		return s.moveDirect(s.members[id], moveRate)
	}
	return nil
}
