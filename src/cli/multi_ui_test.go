package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/multisend"
)

// fakeSendUI is a sendUI writing plain lines (no tty) with a settable clock.
func fakeSendUI(want int) (*sendUI, *bytes.Buffer, *time.Time) {
	var out bytes.Buffer
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	u := &sendUI{w: &out, want: want, peers: map[uint16]*peerView{}, width: func() int { return 0 }}
	u.now = func() time.Time { return now }
	return u, &out, &now
}

// started is the "started" event multisend sends after START.
func started(id uint16, at time.Time, route multisend.Route, total int64) multisend.PeerProgress {
	return multisend.PeerProgress{ID: id, State: "started", Route: route, Started: at, Total: total}
}

// The upload starts at once (no lobby, D1); a receiver that joins while it
// runs is timed from its own START (D13), and the bench lines carry route=.
func TestSendUIEventsAndBenchLines(t *testing.T) {
	u, out, now := fakeSendUI(2)
	const total = 1485169722
	at := func(d time.Duration) { *now = now.Add(d) }

	u.update(multisend.PeerProgress{State: "sending", Total: total})
	u.update(multisend.PeerProgress{ID: 2, Addr: "203.0.113.5", State: "joined"})
	u.update(multisend.PeerProgress{ID: 2, Name: "binh laptop", State: "ready"})
	u.update(started(2, *now, multisend.RouteHub, total))
	u.update(multisend.PeerProgress{ID: 4, Addr: "192.0.2.9", State: "joined"})
	u.update(multisend.PeerProgress{ID: 4, State: "rejected", Reason: "wrong code"})
	at(5 * time.Second) // an-pc joins 5 s into the upload
	u.update(multisend.PeerProgress{ID: 3, Addr: "198.51.100.7", State: "joined"})
	u.update(multisend.PeerProgress{ID: 3, Name: "an-pc", State: "ready"})
	u.update(started(3, *now, multisend.RouteHub, total))
	at(25 * time.Second)
	u.update(multisend.PeerProgress{ID: 2, Bytes: total / 2, State: "receiving"})
	u.update(multisend.PeerProgress{ID: 3, Bytes: total / 2, State: "receiving"})
	at(31840 * time.Millisecond)
	u.update(multisend.PeerProgress{ID: 3, State: "done"})
	u.update(multisend.PeerProgress{State: "uploaded", Bytes: 1486955012})
	if line := u.progressLine(); !strings.HasSuffix(line, " | [3] an-pc xong | đã tải lên") {
		t.Errorf("progress line after the upload: %q", line)
	}
	at(1280 * time.Millisecond)
	u.update(multisend.PeerProgress{ID: 2, State: "done"})
	u.finish(nil)
	// Late events (a watcher after Send returned) must not print.
	u.update(multisend.PeerProgress{ID: 2, State: "failed", Reason: "late"})

	got := out.String()
	for _, want := range []string{
		"Bắt đầu gửi 1.38 GiB cho 2 người nhận\n",
		"[2] 203.0.113.5 đã vào, đang xác thực\n",
		"[2] binh laptop (203.0.113.5) sẵn sàng (1/2)\n",
		"[4] 192.0.2.9 bị loại: sai code\n",
		"[3] an-pc (198.51.100.7) sẵn sàng (2/2)\n",
		"[2] binh laptop hub 50% 24.8 MB/s | [3] an-pc xong\n",
		"[3] an-pc (198.51.100.7) xong qua hub: 1.38 GiB trong 56.84 s (209.0 Mbit/s)\n",
		"[2] binh laptop (203.0.113.5) xong qua hub: 1.38 GiB trong 63.12 s (188.2 Mbit/s)\n",
		"Tóm tắt: 2/2 xong. Tải lên 1.38 GiB (1.001x) trong 63.12 s (188.2 Mbit/s); chậm nhất [2]\n",
		"bench: role=send-peer id=3 name=an-pc route=hub path=- bytes=1485169722 seconds=56.84 mbps=209.0 result=done\n" +
			"bench: role=send-peer id=2 name=binh_laptop route=hub path=- bytes=1485169722 seconds=63.12 mbps=188.2 result=done\n" +
			"bench: role=send n=2 done=2 bytes=1485169722 uploaded=1486955012 ratio=1.001 seconds=63.12 mbps=188.2\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q\n--- output ---\n%s", want, got)
		}
	}
	// A log file must stay readable: no carriage returns or escape codes.
	if strings.ContainsAny(got, "\r\x1b") || strings.Contains(got, "late") {
		t.Errorf("unexpected control characters or late event:\n%q", got)
	}
}

// A receiver moved to croc 1-1 (V1d) shows "1-1" and, once the child knows
// it, the path; its bytes come from the child's status (D17). One moved back
// shows "hub" again. The bench line has the route it finished on.
func TestSendUIRouteColumn(t *testing.T) {
	u, out, now := fakeSendUI(2)
	at := func(d time.Duration) { *now = now.Add(d) }
	u.update(multisend.PeerProgress{State: "sending", Total: 1000})
	for _, id := range []uint16{2, 3} {
		u.update(multisend.PeerProgress{ID: id, Addr: "10.0.0." + string(rune('0'+id)), State: "joined"})
		u.update(multisend.PeerProgress{ID: id, Name: "p" + string(rune('0'+id)), State: "ready"})
		u.update(started(id, *now, multisend.RouteHub, 1000))
	}
	at(10 * time.Second)
	u.update(multisend.PeerProgress{ID: 2, Bytes: 100, State: "receiving"})
	u.update(multisend.PeerProgress{ID: 3, Bytes: 200, State: "receiving"})
	u.update(started(2, *now, multisend.RouteDirect, 1000))
	if line := u.progressLine(); line != "[2] p2 1-1 10% 0.0 MB/s | [3] p3 hub 20% 0.0 MB/s" {
		t.Errorf("progress line after the move: %q", line)
	}
	at(time.Second)
	u.update(multisend.PeerProgress{ID: 2, Bytes: 300, Path: "lan", State: "receiving"})
	if line := u.progressLine(); !strings.HasPrefix(line, "[2] p2 1-1/lan 30% ") {
		t.Errorf("progress line with the path: %q", line)
	}
	moved := started(3, *now, multisend.RouteDirect, 1000)
	moved.Reason = multisend.ReasonFaster
	u.update(moved)
	back := started(3, *now, multisend.RouteHub, 1000) // keepDirect said no (D25)
	back.Reason = multisend.ReasonSlower
	u.update(back)
	at(time.Second)
	u.update(multisend.PeerProgress{ID: 2, State: "done"})
	u.update(multisend.PeerProgress{ID: 3, State: "done"})
	u.finish(nil)
	got := out.String()
	for _, want := range []string{
		"[2] p2 (10.0.0.2) chuyển sang croc 1-1 ở 10%\n",
		"[3] p3 (10.0.0.3) chuyển sang croc 1-1 ở 20% (1-1 dự kiến nhanh hơn hub)\n",
		"[3] p3 (10.0.0.3) chuyển sang hub ở 20% (1-1 chậm hơn hub)\n",
		"[2] p2 (10.0.0.2) xong qua 1-1/lan: ",
		"bench: role=send-peer id=2 name=p2 route=1-1 path=lan bytes=1000 seconds=12.00 ",
		"bench: role=send-peer id=3 name=p3 route=hub path=- bytes=1000 seconds=12.00 ",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q\n--- output ---\n%s", want, got)
		}
	}
}

// A receiver that drops and comes back (same ReceiverID, new member ID) keeps
// one row and its clock from the slot's first START (D2, D5).
func TestSendUIReconnectKeepsClock(t *testing.T) {
	u, out, now := fakeSendUI(1)
	at := func(d time.Duration) { *now = now.Add(d) }
	first := *now
	u.update(multisend.PeerProgress{State: "sending", Total: 1000})
	u.update(multisend.PeerProgress{ID: 2, Addr: "10.0.0.2", State: "joined"})
	u.update(multisend.PeerProgress{ID: 2, Name: "a", ReceiverID: "rid-a", State: "ready"})
	u.update(started(2, first, multisend.RouteHub, 1000))
	at(2 * time.Second)
	u.update(multisend.PeerProgress{ID: 2, Bytes: 400, State: "receiving"})
	u.update(multisend.PeerProgress{ID: 2, State: "left", Reason: "disconnected"})
	at(3 * time.Second)
	u.update(multisend.PeerProgress{ID: 5, Addr: "10.0.0.2", State: "joined"})
	u.update(multisend.PeerProgress{ID: 5, Name: "a", ReceiverID: "rid-a", State: "ready"})
	u.update(started(5, first, multisend.RouteHub, 1000))
	at(5 * time.Second)
	u.update(multisend.PeerProgress{ID: 5, State: "done"})
	u.finish(nil)
	got := out.String()
	for _, want := range []string{
		"[2] a (10.0.0.2) mất kết nối ở 40%\n",
		"[5] a (10.0.0.2) sẵn sàng (1/1)\n",
		"Tóm tắt: 1/1 xong.",
		"bench: role=send-peer id=5 name=a route=hub path=- bytes=1000 seconds=10.00 mbps=0.0 result=done\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q\n--- output ---\n%s", want, got)
		}
	}
	if strings.Contains(got, "id=2 ") {
		t.Errorf("the dropped connection kept its own bench line:\n%s", got)
	}
}

// Ctrl+C: the summary says k/N, lists who was not done and how far they got,
// and counts the receivers that never joined.
func TestSendUIInterrupted(t *testing.T) {
	u, out, now := fakeSendUI(3)
	u.update(multisend.PeerProgress{State: "sending", Total: 1000})
	for _, id := range []uint16{2, 3} {
		u.update(multisend.PeerProgress{ID: id, Addr: "10.0.0." + string(rune('0'+id)), State: "joined"})
		u.update(multisend.PeerProgress{ID: id, Name: "p" + string(rune('0'+id)), State: "ready"})
		u.update(started(id, *now, multisend.RouteHub, 1000))
	}
	u.update(multisend.PeerProgress{ID: 4, Addr: "10.0.0.4", State: "joined"})
	u.update(multisend.PeerProgress{ID: 4, State: "left"}) // never ready: no slot
	*now = now.Add(4 * time.Second)
	u.update(multisend.PeerProgress{ID: 2, State: "done"})
	u.update(multisend.PeerProgress{ID: 3, Bytes: 250, State: "receiving"})
	u.finish(fmt.Errorf("link closed: %w", context.Canceled))
	got := out.String()
	for _, want := range []string{
		"[4] 10.0.0.4 rời đi trước khi sẵn sàng\n",
		"Tóm tắt: 1/3 xong.",
		"  [3] p3 (10.0.0.3): bị dừng (Ctrl+C) ở 25%\n",
		"  1 người nhận chưa vào\n",
		"bench: role=send-peer id=3 name=p3 route=hub path=- bytes=250 seconds=4.00 mbps=0.0 result=failed\n",
		"bench: role=send n=3 done=1 ",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q\n--- output ---\n%s", want, got)
		}
	}
}

func TestSendUIReceiverLostMidTransfer(t *testing.T) {
	u, out, now := fakeSendUI(2)
	u.update(multisend.PeerProgress{State: "sending", Total: 1000})
	u.update(multisend.PeerProgress{ID: 2, Addr: "10.0.0.2", State: "joined"})
	u.update(multisend.PeerProgress{ID: 2, Name: "a", State: "ready"})
	u.update(started(2, *now, multisend.RouteHub, 1000))
	u.update(multisend.PeerProgress{ID: 3, Addr: "10.0.0.3", State: "joined"})
	u.update(multisend.PeerProgress{ID: 3, Name: "b", State: "ready"})
	u.update(started(3, *now, multisend.RouteHub, 1000))
	*now = now.Add(2 * time.Second)
	u.update(multisend.PeerProgress{ID: 3, Bytes: 400, State: "receiving"})
	u.update(multisend.PeerProgress{ID: 3, State: "left", Reason: "disconnected"})
	*now = now.Add(2 * time.Second)
	u.update(multisend.PeerProgress{ID: 2, State: "done"})
	u.update(multisend.PeerProgress{State: "uploaded", Bytes: 1100})
	u.finish(errors.New("receiver 3: disconnected"))

	got := out.String()
	for _, want := range []string{
		"[3] b (10.0.0.3) mất kết nối ở 40%\n",
		"Tóm tắt: 1/2 xong.",
		"  [3] b (10.0.0.3): mất kết nối (disconnected) ở 40%\n",
		"bench: role=send-peer id=3 name=b route=hub path=- bytes=400 seconds=2.00 mbps=0.0 result=left\n",
		"bench: role=send-peer id=2 name=a route=hub path=- bytes=1000 seconds=4.00 mbps=0.0 result=done\n",
		"bench: role=send n=2 done=1 bytes=1000 uploaded=1100 ratio=1.100 seconds=4.00 mbps=0.0\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q\n--- output ---\n%s", want, got)
		}
	}
}

// pause (an approval question, §3.7) hides the progress line and holds event
// lines; resume prints them and draws the line again.
func TestSendUIPauseResume(t *testing.T) {
	u, out, now := fakeSendUI(2)
	u.tty = true
	u.update(multisend.PeerProgress{State: "sending", Total: 1000})
	u.update(multisend.PeerProgress{ID: 2, Addr: "10.0.0.2", State: "joined"})
	u.update(multisend.PeerProgress{ID: 2, Name: "a", State: "ready"})
	u.update(started(2, *now, multisend.RouteHub, 1000))
	if !u.lineOpen {
		t.Fatal("no progress line before the pause")
	}
	u.pause()
	if u.lineOpen || !strings.HasSuffix(out.String(), "\r\x1b[K") {
		t.Fatalf("pause did not clear the progress line: %q", out.String())
	}
	before := out.Len()
	u.update(multisend.PeerProgress{ID: 3, Addr: "10.0.0.3", State: "joined"})
	u.drawProgress() // a ticker tick
	if out.Len() != before {
		t.Fatalf("drew while paused: %q", out.String()[before:])
	}
	u.resume()
	rest := out.String()[before:]
	if !strings.HasPrefix(rest, "[3] 10.0.0.3 đã vào, đang xác thực\n") || !strings.Contains(rest, "\r\x1b[K[2] a hub 0% ") {
		t.Fatalf("resume output: %q", rest)
	}
}

func TestTruncateWidth(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"tải lên 23.8 MB/s", "tải lê…"}, // Vietnamese letters are one column
		{"abc", "abc"},
		{"中文名字abc", "中文名…"}, // wide runes take two columns
	} {
		got := truncateWidth(tt.in, 7)
		if got != tt.want || displayWidth(got) > 7 {
			t.Errorf("truncateWidth(%q, 7) = %q (width %d), want %q", tt.in, got, displayWidth(got), tt.want)
		}
	}
}

// Two reports that arrive together (one TCP read on the sender) must not
// show a huge speed: the rate is taken over a time window, not per report.
func TestSendUISpeedIgnoresBunchedReports(t *testing.T) {
	u, _, now := fakeSendUI(1)
	at := func(d time.Duration) { *now = now.Add(d) }
	u.update(multisend.PeerProgress{ID: 2, Addr: "192.0.2.1", State: "joined"})
	u.update(multisend.PeerProgress{State: "sending", Total: 1 << 30})
	u.update(multisend.PeerProgress{ID: 2, Name: "slow", State: "ready"})
	u.update(started(2, *now, multisend.RouteHub, 1<<30))

	// The receiver writes 50 kB/s and reports every 500 ms, but every
	// second pair of reports arrives 1 µs apart.
	var bytes int64
	for i := range 20 {
		bytes += 25_000
		if i%2 == 0 {
			at(999 * time.Millisecond)
		} else {
			at(time.Microsecond)
		}
		u.update(multisend.PeerProgress{ID: 2, Bytes: bytes, State: "receiving"})
	}
	if got := u.peers[2].speed; got < 40_000 || got > 60_000 {
		t.Fatalf("speed = %.0f B/s, want about 50000", got)
	}
}

// A receiver sent straight to croc 1-1 on joining (D26) gets a line saying
// so and why, and its bench line names the path it took.
func TestSendUIStraightToLAN(t *testing.T) {
	u, out, now := fakeSendUI(1)
	u.update(multisend.PeerProgress{State: "sending", Total: 1000})
	u.update(multisend.PeerProgress{ID: 2, Addr: "203.0.113.7", State: "joined"})
	u.update(multisend.PeerProgress{ID: 2, Name: "an", State: "ready"})
	p := started(2, *now, multisend.RouteDirect, 1000)
	p.Reason = multisend.ReasonSameNetwork
	u.update(p)
	*now = now.Add(2 * time.Second)
	u.update(multisend.PeerProgress{ID: 2, Bytes: 1000, Path: "lan", State: "receiving"})
	u.update(multisend.PeerProgress{ID: 2, State: "done"})
	u.finish(nil)
	got := out.String()
	for _, want := range []string{
		"[2] an (203.0.113.7) nhận qua croc 1-1 (cùng mạng với người gửi)\n",
		"bench: role=send-peer id=2 name=an route=1-1 path=lan bytes=1000 ",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q\n--- output ---\n%s", want, got)
		}
	}
}
