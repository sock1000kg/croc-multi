// V2 integration tests (phan-cong-v2.md §4, tests 1, 2, 5, 6, 7): the real
// multisend.Send and multirecv.Receive through a croc relay in this process.
package multirecv_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/multihub"
	"github.com/schollz/croc/v11/src/multirecv"
	"github.com/schollz/croc/v11/src/multisend"
	"github.com/schollz/croc/v11/src/multisession"
	"github.com/schollz/croc/v11/src/multispool"
	"github.com/schollz/croc/v11/src/multiwire"
	"github.com/schollz/croc/v11/src/tcp"
)

const v2RelayPass = "pass123"

// startMultiRelay runs a croc relay on one free loopback port, with a hub
// whose spool is spoolDir, and returns its address.
func startMultiRelay(t *testing.T, spoolDir string) string {
	t.Helper()
	var port string
	for range 100 {
		n, _ := rand.Int(rand.Reader, big.NewInt(12000))
		p := strconv.Itoa(20000 + int(n.Int64()))
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", p))
		if err == nil {
			l.Close()
			port = p
			break
		}
	}
	if port == "" {
		t.Fatal("no free relay port")
	}
	hub := multihub.New(multihub.Config{MaxReceivers: 4, StallTimeout: 5 * time.Second, Spool: multispool.Config{Dir: spoolDir}})
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		_ = tcp.RunWithOptionsAsync("127.0.0.1", port, v2RelayPass, tcp.WithLogLevel("error"), tcp.WithCtx(ctx), tcp.WithMultiHub(hub))
	})
	t.Cleanup(func() { cancel(); wg.Wait() })
	addr := net.JoinHostPort("127.0.0.1", port)
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if err == nil {
			c.Close()
			return addr
		}
		if time.Now().After(deadline) {
			t.Fatalf("relay %s: %v", addr, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// v2Receiver is one `croc --multi CODE --out DIR` run.
type v2Receiver struct {
	out    string
	lines  chan string
	result chan error
	cancel context.CancelFunc
}

func runReceiver(ctx context.Context, relay, code, name, out string, onProgress func(written int64)) *v2Receiver {
	ctx, cancel := context.WithCancel(ctx)
	r := &v2Receiver{out: out, lines: make(chan string, 64), result: make(chan error, 1), cancel: cancel}
	go func() {
		defer cancel()
		r.result <- multirecv.Receive(ctx, multirecv.ReceiveOptions{
			Code: code, OutDir: out, Relay: relay, RelayPass: v2RelayPass, Name: name,
			Status: func(s string) {
				select {
				case r.lines <- s:
				default:
				}
			},
			Progress: func(written, _ int64) {
				if onProgress != nil {
					onProgress(written)
				}
			},
		})
	}()
	return r
}

// bench returns this run's "bench:" line.
func (r *v2Receiver) bench() string {
	for {
		select {
		case l := <-r.lines:
			if strings.HasPrefix(l, "bench:") {
				return l
			}
		default:
			return ""
		}
	}
}

func benchField(line, key string) int64 {
	m := regexp.MustCompile(`\b` + key + `=(\d+)`).FindStringSubmatch(line)
	if m == nil {
		return -1
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	return n
}

func TestV2FullInMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("relay test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	spool := t.TempDir()
	relay := startMultiRelay(t, spool)

	// 8 MiB of random data (256 records): big enough to stop a receiver in
	// the middle, small enough for CI.
	data := make([]byte, 8<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(data)
	code, err := codephrase.Generate()
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var events []multisend.PeerProgress
	sending := make(chan struct{})
	var once sync.Once
	sent := make(chan error, 1)
	go func() {
		sent <- multisend.Send(ctx, multisend.SendOptions{
			Files: []string{src}, Receivers: 3, Relay: relay, RelayPass: v2RelayPass, Code: code,
			Progress: func(p multisend.PeerProgress) {
				mu.Lock()
				events = append(events, p)
				mu.Unlock()
				if p.State == "sending" {
					once.Do(func() { close(sending) })
				}
			},
		})
	}()
	select {
	case <-sending:
	case err := <-sent:
		t.Fatalf("sender exited early: %v", err)
	case <-ctx.Done():
		t.Fatal("sender never started")
	}

	// Test 1: receivers join one after another (staggered, not all at once).
	// The third one is stopped (Ctrl+C) half way (test 2).
	half := int64(len(data) / 2)
	var stopOnce sync.Once
	var third *v2Receiver
	thirdOut := t.TempDir()
	r1 := runReceiver(ctx, relay, code, "r1", t.TempDir(), nil)
	time.Sleep(300 * time.Millisecond)
	r2 := runReceiver(ctx, relay, code, "r2", t.TempDir(), nil)
	time.Sleep(300 * time.Millisecond)
	third = runReceiver(ctx, relay, code, "r3", thirdOut, func(written int64) {
		if written >= half {
			stopOnce.Do(func() { third.cancel() })
		}
	})
	if err := <-third.result; err == nil {
		t.Fatal("third receiver finished although it was stopped half way")
	}
	firstBench := third.bench()
	kept := benchField(firstBench, "bytes")
	if kept <= 0 || kept >= int64(len(data)) {
		t.Fatalf("stopped receiver should have part of the file: %q", firstBench)
	}

	// Test 7: all three slots are taken (the stopped one keeps its slot), so
	// a fourth receiver is refused.
	r4 := runReceiver(ctx, relay, code, "r4", t.TempDir(), nil)
	select {
	case err := <-r4.result:
		if err == nil || !strings.Contains(err.Error(), "locked") {
			t.Fatalf("fourth receiver: want a locked error, got %v", err)
		}
	case <-ctx.Done():
		t.Fatal("fourth receiver never got an answer")
	}
	if entries, _ := os.ReadDir(r4.out); len(entries) != 0 {
		t.Fatalf("refused receiver left files: %v", entries)
	}

	// Test 2: the same command again resumes into the same slot.
	again := runReceiver(ctx, relay, code, "r3", thirdOut, nil)
	for _, r := range []*v2Receiver{r1, r2, again} {
		select {
		case err := <-r.result:
			if err != nil {
				t.Fatalf("receiver %s: %v", r.out, err)
			}
		case <-ctx.Done():
			t.Fatal("receivers did not finish")
		}
	}
	if err := <-sent; err != nil {
		t.Fatalf("sender: %v", err)
	}
	line := again.bench()
	if resumed := benchField(line, "resumed"); resumed < kept-int64(2*32*1024) || resumed > kept {
		t.Fatalf("resumed should be about the %d bytes kept: %q", kept, line)
	}
	if got := benchField(line, "bytes") + benchField(line, "resumed"); got != int64(len(data)) {
		t.Fatalf("bytes + resumed = %d, want %d: %q", got, len(data), line)
	}
	for _, r := range []*v2Receiver{r1, r2, again} {
		got, err := os.ReadFile(filepath.Join(r.out, "big.bin"))
		if err != nil || sha256.Sum256(got) != want {
			t.Fatalf("%s: file differs: %v", r.out, err)
		}
		entries, _ := os.ReadDir(r.out)
		if len(entries) != 1 {
			t.Fatalf("%s: sidecar or partial files left: %v", r.out, entries)
		}
	}

	// The sender's view: three slots done, the restart kept its slot (same
	// first START time), the fourth rejected as "locked", and the upload
	// sent the file once whatever the number of receivers (ratio ≈ 1.00).
	mu.Lock()
	defer mu.Unlock()
	started := map[string]time.Time{}
	slotOf := map[uint16]string{}
	var done, locked int
	var uploaded int64
	for _, p := range events {
		switch p.State {
		case "ready":
			slotOf[p.ID] = p.ReceiverID
		case "started":
			rid := slotOf[p.ID]
			if first, ok := started[rid]; ok && !first.Equal(p.Started) {
				t.Fatalf("slot %s restarted with a new clock", rid)
			}
			started[rid] = p.Started
		case "done":
			done++
		case "rejected":
			if p.Reason == "locked" {
				locked++
			}
		case "uploaded":
			uploaded = p.Bytes
		}
	}
	if done != 3 || len(started) != 3 || locked != 1 {
		t.Fatalf("done=%d slots=%d locked=%d", done, len(started), locked)
	}
	if ratio := float64(uploaded) / float64(len(data)); ratio < 1 || ratio > 1.01 {
		t.Fatalf("uploaded %d bytes for %d: ratio %.3f", uploaded, len(data), ratio)
	}

	// Test 6: the hub's spool is empty once the sender has left.
	deadline := time.Now().Add(5 * time.Second)
	for {
		entries, err := os.ReadDir(spool)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if len(entries) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("spool not empty: %v", entries)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// drain returns the status lines the receiver printed and nobody read yet.
func (r *v2Receiver) drain() []string {
	var lines []string
	for {
		select {
		case l := <-r.lines:
			lines = append(lines, l)
		default:
			return lines
		}
	}
}

// A receiver started before the sender waits for it, and test 5: the sender
// is killed half way and started again with the same file and code; the
// receiver runs the same command again and resumes.
func TestV2SenderRestart(t *testing.T) {
	if testing.Short() {
		t.Skip("relay test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	relay := startMultiRelay(t, t.TempDir())
	// 32 MiB, and the sender is killed at the first chunk: far more is left
	// than loopback socket buffers can hold, so the receiver cannot finish
	// from data already on its way.
	data := make([]byte, 32<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	code, err := codephrase.Generate()
	if err != nil {
		t.Fatal(err)
	}
	send := func() (context.CancelFunc, chan error) {
		sctx, scancel := context.WithCancel(ctx)
		sent := make(chan error, 1)
		go func() {
			sent <- multisend.Send(sctx, multisend.SendOptions{Files: []string{src}, Receivers: 1,
				Relay: relay, RelayPass: v2RelayPass, Code: code, Progress: func(multisend.PeerProgress) {}})
		}()
		return scancel, sent
	}

	// The receiver starts first; the sender comes a little later.
	out := t.TempDir()
	var killSender context.CancelFunc
	var firstSent chan error
	var killed sync.Once
	r := runReceiver(ctx, relay, code, "r", out, func(written int64) {
		if written > 0 {
			// Kill the sender, and hold the receiver until it has gone.
			killed.Do(func() {
				killSender()
				<-firstSent
			})
		}
	})
	time.Sleep(200 * time.Millisecond)
	killSender, firstSent = send()
	select {
	case err = <-r.result:
	case <-ctx.Done():
		t.Fatal("receiver did not end after the sender was killed")
	}
	lines := r.drain()
	joined := strings.Join(lines, "\n")
	if err == nil || !strings.Contains(joined, "Đang chờ người gửi") || !strings.Contains(joined, "Người gửi đã rời") {
		t.Fatalf("want a wait for the sender, then sender-gone; got %v, lines %q", err, lines)
	}
	var kept int64 = -1
	for _, l := range lines {
		if strings.HasPrefix(l, "bench:") {
			kept = benchField(l, "bytes")
		}
	}
	if kept <= 0 || kept >= int64(len(data)) {
		t.Fatalf("receiver should have part of the file: %q", lines)
	}

	// The sender starts again with the same file and code, then the receiver.
	_, sent := send()
	again := runReceiver(ctx, relay, code, "r", out, nil)
	select {
	case err := <-again.result:
		if err != nil {
			t.Fatalf("receiver again: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("receiver again did not finish")
	}
	if err := <-sent; err != nil {
		t.Fatalf("second sender: %v", err)
	}
	line := again.bench()
	if resumed := benchField(line, "resumed"); resumed < kept-int64(2*32*1024) || resumed > kept {
		t.Fatalf("resumed should be about the %d bytes kept: %q", kept, line)
	}
	got, err := os.ReadFile(filepath.Join(out, "big.bin"))
	if err != nil || sha256.Sum256(got) != sha256.Sum256(data) {
		t.Fatalf("file differs: %v", err)
	}
}

// The sender learns its own public address from the relay handshake (D26
// compares it with each receiver's): here, the loopback address it used.
func TestDialPublicHost(t *testing.T) {
	if testing.Short() {
		t.Skip("relay test")
	}
	relay := startMultiRelay(t, t.TempDir())
	code, err := codephrase.Generate()
	if err != nil {
		t.Fatal(err)
	}
	l, err := multisession.Dial(t.Context(), relay, v2RelayPass, code, multiwire.RoleSender, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if got := l.PublicHost(); got != "127.0.0.1" {
		t.Fatalf("PublicHost() = %q, want 127.0.0.1", got)
	}
}
