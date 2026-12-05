// V1d, D20-D25: moving one receiver between the hub and a croc 1-1 child.
// Only the coordinator goroutine calls these methods; the croc child reports
// back through s.children.
package multisend

import (
	"context"
	"encoding/json"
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
	exclusions       []string // D10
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

// moveDirect moves sl to croc 1-1: STOP its hub stream, start the croc child
// first (D22: a croc receiver without a sender gives up after ~5 s), then
// tell the receiver the secret. check runs keepDirect after checkAfter (D25).
func (s *sendCoordinator) moveDirect(sl *slot, check bool) error {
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
	if sl.route != RouteDirect {
		s.direct++
	}
	sl.route, sl.moved, sl.path = RouteDirect, true, ""
	sl.directMeter = rateMeter{}
	sl.bytesAtMove = sl.bytes
	s.xFrozen = true // D24: after the first child the hub only gets part of x
	if check {
		rate, _ := sl.hubMeter.rate()
		sl.hubRateBefore = rate
		s.checking, s.checkAt = sl, time.Now().Add(checkAfter)
	}
	s.report(PeerProgress{ID: sl.member, State: "started", Route: RouteDirect, Total: s.session.TotalSize, Started: sl.started})
	return nil
}

// onChild handles a status line or the exit of a slot's croc child.
func (s *sendCoordinator) onChild(e childEvent) {
	sl := e.slot
	if e.gen != sl.gen || sl.route != RouteDirect {
		return // a child that was already replaced or cancelled
	}
	if e.status != nil {
		sl.directMeter.add(time.Now(), e.status.Bytes)
		sl.path = e.status.Path
		if sl.member != 0 && !sl.done {
			s.report(PeerProgress{ID: sl.member, State: "receiving", Bytes: min(sl.bytesAtMove+e.status.Bytes, s.session.TotalSize), Path: sl.path})
		}
		return
	}
	// The child exited. Success or not, the result comes from the receiver
	// over the hub: done (with token) or ready{direct-failed} after its own
	// retries (D22).
	sl.childCancel = nil
}

// moveBack (D25) cancels the croc child and tells the receiver to come back;
// its ready{resume} then restarts the hub stream (backToHub).
func (s *sendCoordinator) moveBack(sl *slot) error {
	sl.stopChild()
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
	s.direct--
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
	s.report(PeerProgress{ID: id, State: "started", Route: RouteHub, Total: s.session.TotalSize, Started: sl.started})
	return nil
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

// tick runs the D25 check that is due and, every decideEvery, D23.
func (s *sendCoordinator) tick(now time.Time) error {
	if sl := s.checking; sl != nil && !now.Before(s.checkAt) {
		s.checking = nil
		rate, _ := sl.directMeter.rate()
		if sl.route == RouteDirect && !sl.done && !keepDirect(rate, sl.hubRateBefore) {
			if err := s.moveBack(sl); err != nil {
				return err
			}
		}
	}
	if s.mode != RouteModeAuto || !s.plan.ok || s.checking != nil || now.Before(s.nextDecide) {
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
	if id, ok := pickMove(peers, s.x, s.direct, s.uploaded); ok {
		return s.moveDirect(s.members[id], true)
	}
	return nil
}
