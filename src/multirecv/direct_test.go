package multirecv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/multiwire"
)

// chanStream is a ControlStream driven by the test through channels.
type chanStream struct {
	data chan dataResult
	ctrl chan multiwire.Control
	sent chan multiwire.Control
}

func newChanStream() *chanStream {
	return &chanStream{data: make(chan dataResult, 64), ctrl: make(chan multiwire.Control, 8), sent: make(chan multiwire.Control, 64)}
}

func (s *chanStream) ReceiveData(ctx context.Context) ([]byte, error) {
	select {
	case d := <-s.data:
		return d.payload, d.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *chanStream) ReceiveControl(ctx context.Context) (multiwire.Control, error) {
	select {
	case c := <-s.ctrl:
		return c, nil
	case <-ctx.Done():
		return multiwire.Control{}, ctx.Err()
	}
}

func (s *chanStream) SendControl(_ context.Context, b []byte) error {
	var c multiwire.Control
	if err := json.Unmarshal(b, &c); err != nil {
		return err
	}
	s.sent <- c
	return nil
}

func (s *chanStream) feed(records [][]byte) {
	for _, r := range records {
		s.data <- dataResult{payload: r}
	}
}

// expect returns the next sent control message other than "progress".
func (s *chanStream) expect(t *testing.T, want string) multiwire.Control {
	t.Helper()
	for {
		select {
		case c := <-s.sent:
			if c.Type == multiwire.ControlProgress {
				continue
			}
			if c.Type != want {
				t.Fatalf("got %+v, want %s", c, want)
			}
			return c
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", want)
		}
	}
}

// directCase runs receiveStream in the background with fake croc 1-1.
type directCase struct {
	f      *resumeFixture
	dir    string
	stream *chanStream
	result chan error
	stats  Stats
}

func runDirectCase(t *testing.T, ctx context.Context, direct DirectFunc) *directCase {
	f := newResumeFixture(t)
	f.session.DoneToken = []byte("token")
	c := &directCase{f: f, dir: t.TempDir(), stream: newChanStream(), result: make(chan error, 1)}
	cfg := receiveConfig{direct: direct, retryDelay: time.Millisecond}
	go func() {
		var err error
		c.stats, err = receiveStream(ctx, c.stream, c.dir, f.session, nil, cfg)
		c.result <- err
	}()
	return c
}

func (c *directCase) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-c.result:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("receiveStream did not return")
		return nil
	}
}

// writeAll is what a successful croc 1-1 leaves in outDir.
func (c *directCase) writeAll(outDir string) error {
	for i, file := range c.f.session.Files {
		p := filepath.Join(outDir, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(p, c.f.data[i], 0600); err != nil {
			return err
		}
	}
	return nil
}

func sidecars(dir string) []string {
	m, _ := filepath.Glob(filepath.Join(dir, ".croc-multi-*.json"))
	return m
}

func TestDirectSucceeds(t *testing.T) {
	var c *directCase
	var gotSecret atomic.Value
	c = runDirectCase(t, context.Background(), func(ctx context.Context, secret, out string, onStatus func(string, int64)) error {
		gotSecret.Store(secret)
		return c.writeAll(out)
	})
	c.stream.expect(t, multiwire.ControlReady)
	records := c.f.records()
	c.stream.feed(records[:2])
	time.Sleep(50 * time.Millisecond) // let the two chunks land before the switch
	c.stream.ctrl <- multiwire.Control{Type: multiwire.ControlDirect, Secret: "s3cret"}
	done := c.stream.expect(t, multiwire.ControlDone)
	if err := c.wait(t); err != nil {
		t.Fatal(err)
	}
	if string(done.Token) != "token" || *done.Bytes != c.f.session.TotalSize || gotSecret.Load() != "s3cret" {
		t.Fatalf("done %+v secret %v", done, gotSecret.Load())
	}
	if !c.stats.Direct || c.stats.Bytes != c.f.session.TotalSize || c.stats.kept {
		t.Fatalf("stats %+v", c.stats)
	}
	c.f.check(c.dir)
	if m := sidecars(c.dir); len(m) != 0 {
		t.Fatalf("sidecar left: %v", m)
	}
}

func TestDirectFailsThenHub(t *testing.T) {
	var calls atomic.Int32
	c := runDirectCase(t, context.Background(), func(ctx context.Context, secret, out string, onStatus func(string, int64)) error {
		calls.Add(1)
		return errors.New("exit status 1")
	})
	ready := c.stream.expect(t, multiwire.ControlReady)
	records := c.f.records()
	c.stream.feed(records[:2])
	time.Sleep(50 * time.Millisecond)
	c.stream.ctrl <- multiwire.Control{Type: multiwire.ControlDirect, Secret: "s"}
	again := c.stream.expect(t, multiwire.ControlReady)
	if got := calls.Load(); got != 1+directRetries {
		t.Fatalf("croc 1-1 ran %d times, want %d", got, 1+directRetries)
	}
	if again.Reason != multiwire.ReasonDirectFailed || again.ReceiverID != ready.ReceiverID || again.Resume[0].FirstGap != 2*multiwire.ChunkSize {
		t.Fatalf("ready %+v", again)
	}
	c.stream.feed(records[c.f.startAt(again.Resume):])
	c.stream.expect(t, multiwire.ControlDone)
	if err := c.wait(t); err != nil {
		t.Fatal(err)
	}
	c.f.check(c.dir)
}

func TestDirectHubCommand(t *testing.T) {
	childCancelled := make(chan struct{})
	c := runDirectCase(t, context.Background(), func(ctx context.Context, secret, out string, onStatus func(string, int64)) error {
		<-ctx.Done() // a croc child still transferring
		close(childCancelled)
		return ctx.Err()
	})
	c.stream.expect(t, multiwire.ControlReady)
	records := c.f.records()
	c.stream.ctrl <- multiwire.Control{Type: multiwire.ControlDirect, Secret: "s"}
	time.Sleep(50 * time.Millisecond)
	// DATA sent before the switch arrives while croc 1-1 runs: dropped.
	c.stream.feed(records[2:3])
	time.Sleep(50 * time.Millisecond)
	c.stream.ctrl <- multiwire.Control{Type: multiwire.ControlHub}
	again := c.stream.expect(t, multiwire.ControlReady)
	select {
	case <-childCancelled:
	default:
		t.Fatal("croc child not cancelled before going back to the hub")
	}
	if again.Reason != "" || again.Resume[0].FirstGap != 0 {
		t.Fatalf("ready %+v", again)
	}
	c.stream.feed(records)
	c.stream.expect(t, multiwire.ControlDone)
	if err := c.wait(t); err != nil {
		t.Fatal(err)
	}
	c.f.check(c.dir)
}

func TestDirectSenderGone(t *testing.T) {
	childCancelled := make(chan struct{})
	c := runDirectCase(t, context.Background(), func(ctx context.Context, secret, out string, onStatus func(string, int64)) error {
		<-ctx.Done()
		close(childCancelled)
		return ctx.Err()
	})
	c.stream.expect(t, multiwire.ControlReady)
	c.stream.feed(c.f.records()[:2])
	time.Sleep(50 * time.Millisecond)
	c.stream.ctrl <- multiwire.Control{Type: multiwire.ControlDirect, Secret: "s"}
	time.Sleep(50 * time.Millisecond)
	gone := &multiwire.HubError{Code: multiwire.ErrSenderGone}
	c.stream.data <- dataResult{err: gone}
	err := c.wait(t)
	if !errors.As(err, new(*multiwire.HubError)) {
		t.Fatalf("got %v", err)
	}
	select {
	case <-childCancelled:
	default:
		t.Fatal("croc child outlived the hub link (D22)")
	}
	if !c.stats.kept || len(sidecars(c.dir)) != 1 {
		t.Fatalf("partials not kept: %+v", c.stats)
	}
	b, _ := os.ReadFile(filepath.Join(c.dir, "dir", "big"))
	if !bytes.Equal(b[:2*multiwire.ChunkSize], c.f.data[0][:2*multiwire.ChunkSize]) {
		t.Fatal("partial data lost")
	}
}

func TestDirectUnavailable(t *testing.T) {
	c := runDirectCase(t, context.Background(), nil)
	c.stream.expect(t, multiwire.ControlReady)
	c.stream.ctrl <- multiwire.Control{Type: multiwire.ControlDirect, Secret: "s"}
	if again := c.stream.expect(t, multiwire.ControlReady); again.Reason != multiwire.ReasonDirectFailed {
		t.Fatalf("ready %+v", again)
	}
	c.stream.feed(c.f.records())
	c.stream.expect(t, multiwire.ControlDone)
	if err := c.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestDirectCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	childCancelled := make(chan struct{})
	c := runDirectCase(t, ctx, func(ctx context.Context, secret, out string, onStatus func(string, int64)) error {
		<-ctx.Done()
		close(childCancelled)
		return ctx.Err()
	})
	c.stream.expect(t, multiwire.ControlReady)
	c.stream.ctrl <- multiwire.Control{Type: multiwire.ControlDirect, Secret: "s"}
	time.Sleep(50 * time.Millisecond)
	cancel() // Ctrl+C
	if err := c.wait(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	<-childCancelled
	if !c.stats.kept {
		t.Fatal("partials not kept")
	}
}

// A run killed while on croc 1-1 reports what its children wrote (from the
// children's status files), summed over a failed attempt and its retry: the
// next run's resumed= must add up with this run's bytes=.
func TestDirectCancelledReportsChildBytes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var attempts atomic.Int32
	running := make(chan struct{})
	c := runDirectCase(t, ctx, func(ctx context.Context, secret, out string, onStatus func(string, int64)) error {
		if attempts.Add(1) == 1 {
			onStatus("relay", 1000)
			onStatus("relay", 3000)
			return errors.New("croc 1-1 receiver: exit status 1")
		}
		onStatus("lan", 2000)
		close(running)
		<-ctx.Done()
		return ctx.Err()
	})
	c.stream.expect(t, multiwire.ControlReady)
	c.stream.ctrl <- multiwire.Control{Type: multiwire.ControlDirect, Secret: "s"}
	<-running
	cancel() // Ctrl+C
	if err := c.wait(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if c.stats.Bytes != 5000 || c.stats.Resumed != 0 {
		t.Fatalf("stats %+v, want bytes 5000", c.stats)
	}
}

// The child's path is shown once known (and again if it changes), and a run
// that finished on croc 1-1 reports route 1-1 and that path for its bench line.
func TestDirectReportsPath(t *testing.T) {
	f := newResumeFixture(t)
	f.session.DoneToken = []byte("token")
	dir := t.TempDir()
	stream := newChanStream()
	var lines []string
	var mu sync.Mutex
	cfg := receiveConfig{retryDelay: time.Millisecond, status: func(s string) {
		mu.Lock()
		lines = append(lines, s)
		mu.Unlock()
	}}
	pathShown := make(chan struct{})
	cfg.direct = func(ctx context.Context, secret, out string, onStatus func(string, int64)) error {
		onStatus("", 0) // croc still negotiating: nothing to show
		onStatus("lan", 100)
		onStatus("lan", 200) // same path: shown once
		for {
			mu.Lock()
			n := len(lines)
			mu.Unlock()
			if n >= 2 { // "Chuyển sang …" and the path line
				close(pathShown)
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		for i, file := range f.session.Files {
			p := filepath.Join(out, filepath.FromSlash(file.Path))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(p, f.data[i], 0o600); err != nil {
				return err
			}
		}
		return nil
	}
	result := make(chan Stats, 1)
	go func() {
		st, err := receiveStream(t.Context(), stream, dir, f.session, nil, cfg)
		if err != nil {
			t.Error(err)
		}
		result <- st
	}()
	stream.expect(t, multiwire.ControlReady)
	stream.ctrl <- multiwire.Control{Type: multiwire.ControlDirect, Secret: "s"}
	stream.expect(t, multiwire.ControlDone)
	st := <-result
	<-pathShown
	if st.Route != "1-1" || st.Path != "lan" {
		t.Fatalf("stats route %q path %q, want 1-1 lan", st.Route, st.Path)
	}
	if line := benchLine("an", st, "done"); !strings.Contains(line, " route=1-1 path=lan ") {
		t.Fatalf("bench line %q", line)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(lines, "|") != "Chuyển sang nhận qua croc 1-1|croc 1-1 đi qua LAN" {
		t.Fatalf("status lines %q", lines)
	}
}

// While croc 1-1 runs the receiver reports progress from the child's bytes,
// added to what the hub wrote before the switch, and 100% when it succeeds.
func TestDirectReportsProgress(t *testing.T) {
	f := newResumeFixture(t)
	f.session.DoneToken = []byte("token")
	dir := t.TempDir()
	stream := newChanStream()
	type point struct{ bytes, total int64 }
	points := make(chan point, 64)
	progress := func(b, total int64) { points <- point{b, total} }
	total := f.session.TotalSize
	mid := make(chan struct{})
	cfg := receiveConfig{retryDelay: time.Millisecond, progressEvery: 5 * time.Millisecond}
	cfg.direct = func(ctx context.Context, secret, out string, onStatus func(string, int64)) error {
		onStatus("lan", 7)
		<-mid
		for i, file := range f.session.Files {
			p := filepath.Join(out, filepath.FromSlash(file.Path))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(p, f.data[i], 0o600); err != nil {
				return err
			}
		}
		return nil
	}
	result := make(chan error, 1)
	go func() {
		_, err := receiveStream(t.Context(), stream, dir, f.session, progress, cfg)
		result <- err
	}()
	stream.expect(t, multiwire.ControlReady)
	records := f.records()
	stream.feed(records[:2])
	var hub int64
	for hub == 0 {
		select {
		case p := <-points:
			hub = p.bytes
		case <-time.After(5 * time.Second):
			t.Fatal("no progress from the hub")
		}
	}
	time.Sleep(50 * time.Millisecond) // let both chunks land before the switch
	for len(points) > 0 {
		hub = (<-points).bytes
	}
	stream.ctrl <- multiwire.Control{Type: multiwire.ControlDirect, Secret: "s"}
	want := hub + 7
	for {
		p := <-points
		if p.bytes == want && p.total == total {
			break
		}
		if p.bytes > want {
			t.Fatalf("progress %d, want %d (hub) + 7 (croc 1-1)", p.bytes, hub)
		}
	}
	close(mid)
	stream.expect(t, multiwire.ControlDone)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	var last point
	for len(points) > 0 {
		last = <-points
	}
	if last != (point{total, total}) {
		t.Fatalf("last progress %+v, want %d of %d", last, total, total)
	}
}

// A sender's reject after "ready" (all slots taken) ends the run with the
// reason, whether it arrives before or after the kick closes the link, and a
// receiver with nothing on disk leaves no placeholder or sidecar behind.
func TestRejectAfterReady(t *testing.T) {
	for _, linkFirst := range []bool{false, true} {
		c := runDirectCase(t, t.Context(), nil)
		c.stream.expect(t, multiwire.ControlReady)
		reject := multiwire.Control{Type: controlReject, Reason: "locked"}
		if linkFirst {
			c.stream.data <- dataResult{err: errors.New("EOF")}
			time.Sleep(20 * time.Millisecond)
			c.stream.ctrl <- reject
		} else {
			c.stream.ctrl <- reject
		}
		err := c.wait(t)
		if err == nil || err.Error() != "session rejected: locked" {
			t.Fatalf("linkFirst=%v: %v", linkFirst, err)
		}
		if c.stats.kept {
			t.Fatalf("linkFirst=%v: a refused receiver must not offer to resume", linkFirst)
		}
		if entries, _ := os.ReadDir(c.dir); len(entries) != 0 {
			t.Fatalf("linkFirst=%v: files left: %v", linkFirst, entries)
		}
	}
}
