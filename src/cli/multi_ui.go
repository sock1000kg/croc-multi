package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/schollz/croc/v11/src/multisend"
	"github.com/schollz/croc/v11/src/termui"
	"golang.org/x/term"
	"golang.org/x/text/width"
)

// sendUI draws the multi-send sender's output on stderr (phan-cong.md,
// "Giao diện terminal"; v2: phan-cong-v2.md §3.7): one event line per
// receiver event (joined, ready, left, done, ...), one live progress line for
// every receiver with its route (hub or 1-1), and at the end a summary plus
// the machine-readable "bench:" lines ("Định dạng chung").
//
// There is no lobby (D1): the upload starts at once, and each receiver has
// its own clock from its first START (D13), so one that joins mid-upload is
// timed from when it joined.
//
// multisend.Send calls update from several goroutines (serialized, but some
// may still arrive after Send returned), and the ticker redraws the progress
// line, so every field is guarded by mu.
type sendUI struct {
	mu    sync.Mutex
	w     io.Writer
	tty   bool             // progress line redrawn in place with \r
	width func() int       // terminal width; 0 = unknown
	now   func() time.Time // time.Now; tests replace it

	want  int // --receivers
	peers map[uint16]*peerView

	total      int64     // manifest TotalSize, known at "sending"
	start      time.Time // the upload began (the session's clock)
	uploaded   int64     // ciphertext bytes sent to the hub, known at "uploaded"
	uploadDone bool      // "uploaded" arrived

	paused        bool
	deferredLines []string
	lineOpen      bool      // the progress line is on screen, not ended by a newline
	lastPlain     time.Time // last plain progress line (no tty)
	stopped       bool      // finish ran; later events are ignored
	quit          chan struct{}
	ticker        sync.WaitGroup
}

// peerView is what the sender knows about one receiver.
type peerView struct {
	receiverID string
	id         uint16
	name       string // sanitized by multisession; "" until ready
	addr       string // IP from MEMBER_JOINED
	state      string // joined, ready, receiving, done, failed, left
	reason     string
	route      multisend.Route // from "started"; "" before it
	path       string          // 1-1 only: lan, direct, derp, relay; "" if not known

	ready   bool         // got the dataKey and said ready
	started time.Time    // first START of its slot: its clock (D13); zero before it
	bytes   int64        // plaintext bytes it reported written
	speed   float64      // bytes/s over the last speedWindow
	samples []rateSample // recent reports, for speed
	end     time.Time    // when it finished (done/failed/left)
}

// rateSample is one progress report: when it arrived and its byte count.
type rateSample struct {
	at    time.Time
	bytes int64
}

// Refresh periods for the progress line: in place on a terminal, a plain
// line now and then in a log (no \r, phan-cong.md step 6).
var sendUIPlainEvery = plainProgressEvery(5 * time.Second)

const (
	sendUITick = 500 * time.Millisecond
	// speedWindow is how far back the speed looks. speedMinSpan is the
	// shortest span it trusts; before that it uses the average since start.
	speedWindow  = 3 * time.Second
	speedMinSpan = time.Second
)

func newSendUI(want int) *sendUI {
	w, _ := termui.Output(os.Stderr)
	fd := int(os.Stderr.Fd())
	return &sendUI{
		w: w, tty: isTerminal(os.Stderr), want: want, now: time.Now,
		width: func() int {
			if cols, _, err := term.GetSize(fd); err == nil {
				return cols
			}
			return 0
		},
		peers: map[uint16]*peerView{},
	}
}

// startTicker launches the redraw ticker. finish stops it.
func (u *sendUI) startTicker() {
	u.quit = make(chan struct{})
	u.ticker.Go(func() {
		t := time.NewTicker(sendUITick)
		defer t.Stop()
		for {
			select {
			case <-u.quit:
				return
			case <-t.C:
				u.mu.Lock()
				u.drawProgress()
				u.mu.Unlock()
			}
		}
	})
}

// update is multisend.SendOptions.Progress.
func (u *sendUI) update(p multisend.PeerProgress) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.stopped {
		return
	}
	now := u.now()
	switch p.State {
	case "sending":
		u.start, u.total = now, p.Total
		u.event(fmt.Sprintf("Bắt đầu gửi %s cho %d người nhận", formatSize(p.Total), u.want))
		return
	case "uploaded":
		u.uploaded, u.uploadDone = p.Bytes, true
		return
	}

	v := u.peers[p.ID]
	if v == nil {
		if p.State != "joined" {
			return // an event for a receiver we never saw join; nothing to show
		}
		v = &peerView{id: p.ID}
		u.peers[p.ID] = v
	}
	if p.Name != "" {
		v.name = p.Name
	}
	if p.Addr != "" {
		v.addr = p.Addr
	}

	switch p.State {
	case "joined":
		v.state = "joined"
		u.event(fmt.Sprintf("[%d] %s đã vào, đang xác thực", v.id, v.addr))
	case "rejected":
		delete(u.peers, p.ID)
		u.event(fmt.Sprintf("[%d] %s bị loại: %s", v.id, v.label(), rejectReasonVI(p.Reason)))
	case "ready":
		if p.ReceiverID != "" {
			// A rejoin has a new hub member ID but contributes one summary row.
			for id, old := range u.peers {
				if id != p.ID && old.receiverID == p.ReceiverID {
					delete(u.peers, id)
				}
			}
			v.receiverID = p.ReceiverID
		}
		v.state, v.ready = "ready", true
		u.event(fmt.Sprintf("[%d] %s sẵn sàng (%d/%d)", v.id, v.label(), u.readyCount(), u.want))
	case "started":
		if v.started.IsZero() {
			// Started is the slot's first START, kept across reconnects.
			v.started = p.Started
			if v.started.IsZero() {
				v.started = now
			}
		}
		prev := v.route
		v.route, v.path = p.Route, p.Path
		switch {
		case prev != "" && prev != p.Route:
			v.samples = nil // the speed on the old route says nothing about the new one
			u.event(fmt.Sprintf("[%d] %s chuyển sang %s ở %s%s", v.id, v.label(), routeVI(p.Route), u.percent(v.bytes), reasonVI(p.Reason)))
		case prev == "" && p.Route == multisend.RouteDirect:
			// Straight to 1-1 on joining (D26, --route direct).
			u.event(fmt.Sprintf("[%d] %s nhận qua %s%s", v.id, v.label(), routeVI(p.Route), reasonVI(p.Reason)))
		}
	case "receiving":
		u.sample(v, p.Bytes, now)
		if p.Path != "" {
			v.path = p.Path
		}
		if v.state == "ready" {
			v.state = "receiving"
		}
	case "done":
		v.state, v.end = "done", now
		if u.total > 0 {
			v.bytes = u.total
		}
		s := u.peerSeconds(v)
		u.event(fmt.Sprintf("[%d] %s xong qua %s: %s trong %.2f s (%.1f Mbit/s)", v.id, v.label(), v.routeLabel(), formatSize(v.bytes), s, mbitPerSec(v.bytes, s)))
	case "failed", "left":
		if !v.ready {
			// Left while authenticating: it never had a slot.
			delete(u.peers, p.ID)
			u.event(fmt.Sprintf("[%d] %s rời đi trước khi sẵn sàng", v.id, v.label()))
			return
		}
		v.state, v.end, v.reason = p.State, now, p.Reason
		what := "lỗi: " + p.Reason
		if p.State == "left" {
			what = "mất kết nối"
		}
		u.event(fmt.Sprintf("[%d] %s %s ở %s", v.id, v.label(), what, u.percent(v.bytes)))
	}
}

// sample records a progress report and updates the speed.
//
// The speed is the bytes gained over the last speedWindow of reports, not
// the gap between two reports. Reports leave the receiver every 500 ms but
// can arrive together (one TCP read on the sender), and dividing by that
// microsecond gap showed thousands of MB/s for a receiver at KB/s. Over a
// 3 s span one bunched pair moves the result by a few percent at most.
func (u *sendUI) sample(v *peerView, bytes int64, now time.Time) {
	if n := len(v.samples); n > 0 && bytes < v.samples[n-1].bytes {
		v.samples = nil // a count going back is not a rate; start over
	}
	v.bytes = bytes
	v.samples = append(v.samples, rateSample{at: now, bytes: bytes})
	// Drop samples older than the window, but keep the newest of those as
	// the base, so the span covers the whole window.
	cut := now.Add(-speedWindow)
	i := 0
	for i+1 < len(v.samples) && !v.samples[i+1].at.After(cut) {
		i++
	}
	v.samples = v.samples[i:]
	if span := now.Sub(v.samples[0].at); span >= speedMinSpan {
		v.speed = float64(bytes-v.samples[0].bytes) / span.Seconds()
	} else if from := v.clockStart(u.start); !from.IsZero() {
		// Too few reports yet: average since its START, a local clock not
		// affected by bunching. A resumed receiver's bytes include what it
		// had before, so this can run high for its first second.
		if dt := now.Sub(from).Seconds(); dt > 0 {
			v.speed = float64(bytes) / dt
		}
	}
}

func (u *sendUI) pause() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.clearLine()
	u.paused = true
}

func (u *sendUI) resume() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.paused = false
	for _, line := range u.deferredLines {
		fmt.Fprintln(u.w, line)
	}
	u.deferredLines = nil
	u.drawProgress()
}

func (u *sendUI) event(line string) {
	if u.paused {
		u.deferredLines = append(u.deferredLines, line)
		return
	}
	u.clearLine()
	fmt.Fprintln(u.w, line)
	u.drawProgress()
}

// clearLine erases the progress line so an event line can take its place.
func (u *sendUI) clearLine() {
	if u.lineOpen {
		fmt.Fprint(u.w, "\r\x1b[K")
		u.lineOpen = false
	}
}

// drawProgress (re)draws the live line while the upload runs: in place on a
// terminal, every sendUIPlainEvery as its own line otherwise.
func (u *sendUI) drawProgress() {
	if u.start.IsZero() || u.stopped || u.paused {
		return
	}
	line := u.progressLine()
	if line == "" {
		return
	}
	if !u.tty {
		if now := u.now(); now.Sub(u.lastPlain) >= sendUIPlainEvery {
			u.lastPlain = now
			fmt.Fprintln(u.w, line)
		}
		return
	}
	if cols := u.width(); cols > 1 {
		line = truncateWidth(line, cols-1)
	}
	fmt.Fprint(u.w, "\r\x1b[K"+line)
	u.lineOpen = true
}

// progressLine is e.g.
//
//	[2] binh-laptop hub 64% 23.6 MB/s | [3] an-pc 1-1/lan 61% 23.1 MB/s | đã tải lên
//
// Each receiver shows its route. The upload no longer follows the receivers
// (the hub buffers it on disk, D4), so its speed is not any receiver's; the
// line only says when it is finished.
func (u *sendUI) progressLine() string {
	var parts []string
	for _, v := range u.sortedPeers() {
		if !v.ready {
			continue
		}
		switch v.state {
		case "done":
			parts = append(parts, fmt.Sprintf("[%d] %s xong", v.id, v.name))
		case "failed":
			parts = append(parts, fmt.Sprintf("[%d] %s lỗi", v.id, v.name))
		case "left":
			parts = append(parts, fmt.Sprintf("[%d] %s mất kết nối", v.id, v.name))
		default:
			if v.started.IsZero() {
				parts = append(parts, fmt.Sprintf("[%d] %s chờ bắt đầu", v.id, v.name))
				continue
			}
			parts = append(parts, fmt.Sprintf("[%d] %s %s %s %.1f MB/s", v.id, v.name, v.routeLabel(), u.percent(v.bytes), v.speed/1e6))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	line := strings.Join(parts, " | ")
	if u.uploadDone {
		line += " | đã tải lên"
	}
	return line
}

// finish stops the live line and prints the summary and the bench lines.
// sendErr is what multisend.Send returned. Nothing is printed for a session
// that never started uploading: there is nothing to measure, and Send's
// error says why. After Ctrl+C (sendErr wraps context.Canceled) the summary
// lists who was not done and how many never joined.
func (u *sendUI) finish(sendErr error) {
	u.mu.Lock()
	if u.quit != nil {
		close(u.quit)
	}
	u.mu.Unlock()
	u.ticker.Wait()

	u.mu.Lock()
	defer u.mu.Unlock()
	u.clearLine()
	u.stopped = true
	if u.start.IsZero() {
		return
	}
	end := u.now()
	var ended []*peerView
	for _, v := range u.sortedPeers() {
		if !v.ready {
			continue
		}
		if v.end.IsZero() { // Send gave up before this receiver finished
			v.state, v.end = "failed", end
			switch {
			case errors.Is(sendErr, context.Canceled):
				v.state, v.reason = "stopped", "Ctrl+C"
			case sendErr != nil:
				v.reason = sendErr.Error()
			}
		}
		ended = append(ended, v)
	}
	// Bench lines in the order receivers finished; the slowest is last.
	sort.SliceStable(ended, func(i, j int) bool { return ended[i].end.Before(ended[j].end) })

	done := 0
	last := u.start
	var slowest *peerView
	for _, v := range ended {
		if v.end.After(last) {
			last = v.end
		}
		if v.state == "done" {
			done++
			slowest = v
		}
	}
	if sendErr != nil {
		last = end
	}
	seconds := last.Sub(u.start).Seconds()
	ratio := 0.0
	if u.total > 0 {
		ratio = float64(u.uploaded) / float64(u.total)
	}
	summary := fmt.Sprintf("Tóm tắt: %d/%d xong. Tải lên %s (%.3fx) trong %.2f s (%.1f Mbit/s)",
		done, u.want, formatSize(u.uploaded), ratio, seconds, mbitPerSec(u.total, seconds))
	if slowest != nil && len(ended) > 1 {
		summary += fmt.Sprintf("; chậm nhất [%d]", slowest.id)
	}
	fmt.Fprintln(u.w, summary)
	for _, v := range ended {
		if v.state != "done" {
			fmt.Fprintf(u.w, "  [%d] %s: %s ở %s\n", v.id, v.label(), stateVI(v.state)+reasonSuffix(v.reason), u.percent(v.bytes))
		}
	}
	if missing := u.want - len(ended); missing > 0 {
		fmt.Fprintf(u.w, "  %d người nhận chưa vào\n", missing)
	}
	for _, v := range ended {
		s := u.peerSeconds(v)
		result := v.state
		if result != "done" && result != "left" {
			result = "failed"
		}
		fmt.Fprintf(u.w, "bench: role=send-peer id=%d name=%s route=%s path=%s bytes=%d seconds=%.2f mbps=%.1f result=%s\n",
			v.id, benchToken(v.name), v.benchRoute(), v.benchPath(), v.bytes, s, mbitPerSec(v.bytes, s), result)
	}
	fmt.Fprintf(u.w, "bench: role=send n=%d done=%d bytes=%d uploaded=%d ratio=%.3f seconds=%.2f mbps=%.1f\n",
		u.want, done, u.total, u.uploaded, ratio, seconds, mbitPerSec(u.total, seconds))
}

func (u *sendUI) readyCount() int {
	n := 0
	for _, v := range u.peers {
		if v.ready {
			n++
		}
	}
	return n
}

func (u *sendUI) sortedPeers() []*peerView {
	out := make([]*peerView, 0, len(u.peers))
	for _, v := range u.peers {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// peerSeconds is how long v took: from its first START to its end (D13).
func (u *sendUI) peerSeconds(v *peerView) float64 {
	from := v.clockStart(u.start)
	if from.IsZero() || v.end.Before(from) {
		return 0
	}
	return v.end.Sub(from).Seconds()
}

// clockStart is when v's clock starts: its first START, or the session's
// start if it was never started.
func (v *peerView) clockStart(session time.Time) time.Time {
	if !v.started.IsZero() {
		return v.started
	}
	return session
}

// routeLabel is "hub", "1-1" or "1-1/lan" (with the croc path once known).
func (v *peerView) routeLabel() string {
	switch {
	case v.route == "":
		return string(multisend.RouteHub)
	case v.route == multisend.RouteDirect && v.path != "":
		return string(v.route) + "/" + v.path
	}
	return string(v.route)
}

// benchRoute is the route on the bench line: hub or 1-1 (where it finished).
func (v *peerView) benchRoute() string {
	if v.route == "" {
		return string(multisend.RouteHub)
	}
	return string(v.route)
}

// benchPath is croc's path on 1-1 (lan, direct, derp, relay), or "-" on the
// hub or while it is not known.
func (v *peerView) benchPath() string {
	if v.route == multisend.RouteDirect && v.path != "" {
		return v.path
	}
	return "-"
}

// reasonVI is " (why)" for a route change, or "" without a reason.
func reasonVI(reason string) string {
	why := map[string]string{
		multisend.ReasonSameNetwork: "cùng mạng với người gửi",
		multisend.ReasonFaster:      "1-1 dự kiến nhanh hơn hub",
		multisend.ReasonRouteDirect: "--route direct",
		multisend.ReasonSlower:      "1-1 chậm hơn hub",
		multisend.ReasonNotLAN:      "1-1 không đi được LAN",
		multisend.ReasonFailed:      "croc 1-1 lỗi",
	}[reason]
	if why == "" {
		return ""
	}
	return " (" + why + ")"
}

func routeVI(r multisend.Route) string {
	if r == multisend.RouteDirect {
		return "croc 1-1"
	}
	return "hub"
}

func stateVI(state string) string {
	switch state {
	case "failed":
		return "lỗi"
	case "left":
		return "mất kết nối"
	case "stopped":
		return "bị dừng"
	}
	return state
}

func (u *sendUI) percent(bytes int64) string {
	if u.total <= 0 {
		return "100%"
	}
	return fmt.Sprintf("%.0f%%", float64(bytes)*100/float64(u.total))
}

// label is "name (ip)" once the name is known, else just the IP.
func (v *peerView) label() string {
	switch {
	case v.name != "" && v.addr != "":
		return fmt.Sprintf("%s (%s)", v.name, v.addr)
	case v.name != "":
		return v.name
	case v.addr != "":
		return v.addr
	}
	return "?"
}

// rejectReasonVI translates multisend's short rejection reasons.
func rejectReasonVI(reason string) string {
	switch reason {
	case "wrong code":
		return "sai code"
	case "refused":
		return "người gửi từ chối"
	case "timed out":
		return "quá hạn xác thực"
	case "locked":
		return "đã đủ người nhận"
	case "busy":
		return "sai code quá nhiều lần gần đây, tạm không nhận người mới"
	}
	return reason
}

func reasonSuffix(reason string) string {
	if reason == "" {
		return ""
	}
	return " (" + reason + ")"
}

// mbitPerSec is bytes × 8 / seconds / 1e6 ("Định dạng chung"), 0 for no time.
func mbitPerSec(bytes int64, seconds float64) float64 {
	if seconds <= 0 {
		return 0
	}
	return float64(bytes) * 8 / seconds / 1e6
}

// formatSize is a human size in binary units, e.g. "1.38 GiB".
func formatSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v, unit := float64(n)/1024, 0
	for v >= 1024 && unit < 3 {
		v /= 1024
		unit++
	}
	return fmt.Sprintf("%.2f %s", v, [...]string{"KiB", "MiB", "GiB", "TiB"}[unit])
}

// benchToken keeps a name to one key=value token, like the receiver's bench
// line: spaces, control characters and "=" become "_", "?" if empty.
func benchToken(name string) string {
	var b strings.Builder
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '=' {
			r = '_'
		}
		b.WriteRune(r)
	}
	if b.Len() == 0 {
		return "?"
	}
	return b.String()
}

// truncateWidth cuts s to at most cols terminal columns, so the progress
// line never wraps (a wrapped line cannot be redrawn with \r). East Asian
// wide and fullwidth runes take two columns.
func truncateWidth(s string, cols int) string {
	if displayWidth(s) <= cols {
		return s
	}
	var b strings.Builder
	used := 0
	for _, r := range s {
		w := runeWidth(r)
		if used+w > cols-1 { // keep one column for "…"
			break
		}
		b.WriteRune(r)
		used += w
	}
	return b.String() + "…"
}

func displayWidth(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

func runeWidth(r rune) int {
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}
