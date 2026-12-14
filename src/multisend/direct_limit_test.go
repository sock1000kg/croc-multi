package multisend

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/multidirect"
	"github.com/schollz/croc/v11/src/multihub"
	"github.com/schollz/croc/v11/src/multisession"
	"github.com/schollz/croc/v11/src/multispool"
	"github.com/schollz/croc/v11/src/multiwire"
	"github.com/schollz/croc/v11/src/tcp"
)

// cappedChildTracker replaces directSend to track active, peak and total
// concurrent child starts until each child's context is cancelled.
type cappedChildTracker struct {
	mu      sync.Mutex
	active  int
	peak    int
	starts  int
	started chan string
}

func newCappedFakeChild(t *testing.T) *cappedChildTracker {
	t.Helper()
	tr := &cappedChildTracker{started: make(chan string, 16)}
	old := directSend
	directSend = func(ctx context.Context, o multidirect.Options, _ func(multidirect.Status)) error {
		tr.mu.Lock()
		tr.active++
		tr.starts++
		if tr.active > tr.peak {
			tr.peak = tr.active
		}
		tr.mu.Unlock()
		tr.started <- o.Secret
		<-ctx.Done()
		tr.mu.Lock()
		tr.active--
		tr.mu.Unlock()
		return ctx.Err()
	}
	t.Cleanup(func() { directSend = old })
	return tr
}

func (tr *cappedChildTracker) stats() (peak, starts int) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.peak, tr.starts
}

func TestSendRejectsNegativeMaxDirect(t *testing.T) {
	err := Send(t.Context(), SendOptions{
		Files:     []string{"unused"},
		Receivers: 1,
		MaxDirect: -1,
	})
	if err == nil || !strings.Contains(err.Error(), "invalid max-direct") {
		t.Fatalf("got err=%v, want invalid max-direct error", err)
	}
}

func completeDirectReceiver(t *testing.T, ctx context.Context, link *multisession.Link) {
	t.Helper()
	joined, err := multisession.JoinSession(ctx, link, directCode, "peer1")
	if err != nil {
		t.Fatal(err)
	}
	readyBytes, _ := json.Marshal(multiwire.Control{Type: multiwire.ControlReady, ReceiverID: fmt.Sprintf("%032x", 1)})
	if err := link.Send(multiwire.Frame{Type: multiwire.TypeDirect, To: multiwire.SenderID, Payload: readyBytes}); err != nil {
		t.Fatal(err)
	}
	ctrl, err := link.RecvPeer(ctx, multiwire.SenderID)
	if err != nil {
		t.Fatal(err)
	}
	var msg multiwire.Control
	if err := json.Unmarshal(ctrl.Payload, &msg); err != nil || msg.Type != multiwire.ControlDirect {
		t.Fatalf("got control %+v (err=%v), want direct", msg, err)
	}
	ok := true
	doneBytes, _ := json.Marshal(multiwire.Control{Type: multiwire.ControlDone, OK: &ok, Token: joined.DoneToken})
	if err := link.Send(multiwire.Frame{Type: multiwire.TypeDirect, To: multiwire.SenderID, Payload: doneBytes}); err != nil {
		t.Fatal(err)
	}
}

func TestRouteDirectSkipsSpool(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	newFakeChild(t, 1000)

	const fileSize = 4 << 20
	// MaxRoomBytes (2 MiB) is smaller than fileSize (4 MiB); --route direct
	// reserves 0 bytes and skips StreamFiles, so the room still opens and completes.
	hub := multihub.New(multihub.Config{
		MaxReceivers: 1,
		StallTimeout: 5 * time.Second,
		Spool:        multispool.Config{Dir: t.TempDir(), MaxRoomBytes: 2 << 20, MaxTotalBytes: 2 << 20, MinFreeBytes: -1},
	})
	connect := func(role multiwire.Role) *multisession.Link {
		t.Helper()
		c, s := multihub.Pipe()
		go hub.Serve("multi:test", s)
		l, err := multisession.NewLink(ctx, c, role, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}

	source := filepath.Join(t.TempDir(), "bigfile")
	if err := os.WriteFile(source, make([]byte, fileSize), 0o600); err != nil {
		t.Fatal(err)
	}
	session := multisession.Session{
		DataKey:   bytes.Repeat([]byte{7}, 32),
		ChunkSize: multiwire.ChunkSize,
		TotalSize: fileSize,
		Files:     []multisession.FileEntry{{Idx: 0, Path: "bigfile", Size: fileSize}},
	}
	events := make(chan PeerProgress, 64)
	sent := make(chan error, 1)
	sender := connect(multiwire.RoleSender)
	go func() {
		sent <- sendSession(ctx, sender, directCode, session, SendOptions{
			Files:     []string{source},
			Receivers: 1,
			RouteMode: RouteModeDirect,
			Progress:  func(p PeerProgress) { events <- p },
			direct:    directPlan{ok: true, paths: []string{source}},
		})
	}()

	completeDirectReceiver(t, ctx, connect(multiwire.RoleReceiver))
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	close(events)
	for p := range events {
		if p.State == "uploaded" {
			t.Fatalf("unexpected uploaded event on --route direct: %+v", p)
		}
	}
}

func TestRouteDirectFailedDoesNotHangOnEmptySpool(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	newFakeChild(t, 1000)

	f := startDirectSession(t, ctx, 1, RouteModeDirect, 4096, time.Second)
	r := f.join(1)
	r.expect(multiwire.ControlDirect)

	// In --route direct mode there is no spool, so direct-failed must fail and
	// kick the receiver instead of sending START on an empty spool.
	r.send(multiwire.Control{
		Type:       multiwire.ControlReady,
		ReceiverID: fmt.Sprintf("%032x", 1),
		Reason:     multiwire.ReasonDirectFailed,
	})
	p := f.wait("failed", r.link.MemberID())
	if p.Reason != ReasonFailed {
		t.Fatalf("failed reason %q, want %q", p.Reason, ReasonFailed)
	}
	if _, err := r.link.RecvContext(ctx); err == nil {
		t.Fatal("expected receiver link to be kicked/closed")
	}
}

func TestMaxDirectConcurrencyCapAndQueue(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tr := newCappedFakeChild(t)

	f := startDirectSession(t, ctx, 4, RouteModeDirect, 4096, time.Second, func(o *SendOptions) {
		o.MaxDirect = 2
	})

	r1 := f.join(1)
	r2 := f.join(2)
	r3 := f.join(3)
	r4 := f.join(4)

	<-tr.started
	<-tr.started
	select {
	case s := <-tr.started:
		t.Fatalf("third child started while MaxDirect=2: %s", s)
	case <-time.After(100 * time.Millisecond):
	}

	r1.expect(multiwire.ControlDirect)
	r2.expect(multiwire.ControlDirect)

	// Disconnect r3 while it is still queued; r4 should take the next freed slot.
	_ = r3.link.Close()
	f.wait("left", r3.link.MemberID())

	r1.done()
	f.wait("done", r1.link.MemberID())
	<-tr.started
	r4.expect(multiwire.ControlDirect)

	r2.done()
	f.wait("done", r2.link.MemberID())
	r4.done()
	f.wait("done", r4.link.MemberID())

	if peak, _ := tr.stats(); peak != 2 {
		t.Fatalf("peak concurrent croc 1-1 children = %d, want 2", peak)
	}
}

func TestMaxDirectCapsSameNetLANInAuto(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tr := newCappedFakeChild(t)

	f := startDirectSession(t, ctx, 4, RouteModeAuto, 4096, time.Second, func(o *SendOptions) {
		o.publicHost = "203.0.113.7"
		o.MaxDirect = 2
	})
	f.wait("uploaded", 0)

	receivers := make([]*fakeReceiver, 4)
	for i := range 4 {
		receivers[i] = f.joinFrom(i+1, fmt.Sprintf("203.0.113.7:%d", 51000+i))
	}

	<-tr.started
	<-tr.started
	select {
	case s := <-tr.started:
		t.Fatalf("third LAN child started while MaxDirect=2: %s", s)
	case <-time.After(100 * time.Millisecond):
	}

	for _, r := range receivers {
		r.expect(multiwire.ControlDirect)
		r.done()
		f.wait("done", r.link.MemberID())
	}
	if err := <-f.sent; err != nil {
		t.Fatal(err)
	}

	if peak, _ := tr.stats(); peak != 2 {
		t.Fatalf("peak concurrent LAN children = %d, want 2", peak)
	}
}

func TestMaxDirectQueuedReconnectNoDoubleStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tr := newCappedFakeChild(t)

	f := startDirectSession(t, ctx, 2, RouteModeDirect, 4096, time.Second, func(o *SendOptions) {
		o.MaxDirect = 1
	})

	r1 := f.join(1)
	<-tr.started
	r1.expect(multiwire.ControlDirect)

	// r2 queues behind r1, disconnects before its turn, then reconnects with the same rid.
	r2 := f.join(2)
	_ = r2.link.Close()
	f.wait("left", r2.link.MemberID())

	r2b := f.join(2)
	select {
	case s := <-tr.started:
		t.Fatalf("reconnected r2 started while r1 still active: %s", s)
	case <-time.After(80 * time.Millisecond):
	}

	r1.done()
	f.wait("done", r1.link.MemberID())

	<-tr.started
	r2b.expect(multiwire.ControlDirect)
	r2b.done()
	f.wait("done", r2b.link.MemberID())
	if err := <-f.sent; err != nil {
		t.Fatal(err)
	}

	if _, starts := tr.stats(); starts != 2 {
		t.Fatalf("total child starts = %d, want 2 (no double-start on reconnect)", starts)
	}
}

func TestSendRouteDirectSkipsSpoolOverTCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	newFakeChild(t, 1000)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	hub := multihub.New(multihub.Config{
		MaxReceivers: 1,
		StallTimeout: 5 * time.Second,
		Spool:        multispool.Config{Dir: t.TempDir(), MaxRoomBytes: 2 << 20, MaxTotalBytes: 2 << 20, MinFreeBytes: -1},
	})
	go func() {
		_ = tcp.RunWithListener(ln, "pass123", tcp.WithCtx(ctx), tcp.WithLogLevel("error"), tcp.WithMultiHub(hub))
	}()
	addr := ln.Addr().String()

	const fileSize = 4 << 20
	source := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(source, make([]byte, fileSize), 0o600); err != nil {
		t.Fatal(err)
	}

	sent := make(chan error, 1)
	go func() {
		sent <- Send(ctx, SendOptions{
			Files:     []string{source},
			Receivers: 1,
			Relay:     addr,
			RelayPass: "pass123",
			Code:      directCode,
			RouteMode: RouteModeDirect,
			MaxDirect: 1,
		})
	}()

	var recvLink *multisession.Link
	for range 20 {
		recvLink, err = multisession.Dial(ctx, addr, "pass123", directCode, multiwire.RoleReceiver, 0, 0)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("receiver dial: %v", err)
	}
	t.Cleanup(func() { recvLink.Close() })

	completeDirectReceiver(t, ctx, recvLink)
	if err := <-sent; err != nil {
		t.Fatalf("Send failed: %v", err)
	}
}
