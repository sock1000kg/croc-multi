package multidirect

// End-to-end tests: a croc binary built from this repo, run through Send and
// Receive against a croc relay in this process (phan-cong-v2.md §3.6,
// "Kiểm chứng"). Skipped with -short.

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/codephrase"
	"github.com/schollz/croc/v11/src/tcp"
)

const relayPass = "pass123"

var (
	buildOnce sync.Once
	crocBin   string
	buildErr  error
)

// crocBinary builds croc once per test run.
func crocBinary(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds croc and runs real transfers")
	}
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "multidirect-croc-")
		if err != nil {
			buildErr = err
			return
		}
		crocBin = filepath.Join(dir, "croc")
		if runtime.GOOS == "windows" {
			crocBin += ".exe"
		}
		out, err := exec.Command("go", "build", "-o", crocBin, "github.com/schollz/croc/v11").CombinedOutput()
		if err != nil {
			buildErr = errors.New(string(out))
		}
	})
	if buildErr != nil {
		t.Fatalf("build croc: %v", buildErr)
	}
	return crocBin
}

// startRelay runs a croc relay on free ports below the ephemeral range and
// returns its address.
func startRelay(t *testing.T) string {
	t.Helper()
	const count = 5
	var ports []string
	for range 100 {
		n, _ := rand.Int(rand.Reader, big.NewInt(12000))
		base := 20000 + int(n.Int64())
		ports = ports[:0]
		var ls []net.Listener
		for i := range count {
			l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(base+i)))
			if err != nil {
				break
			}
			ls = append(ls, l)
			ports = append(ports, strconv.Itoa(base+i))
		}
		for _, l := range ls {
			l.Close()
		}
		if len(ports) == count {
			break
		}
	}
	if len(ports) != count {
		t.Fatal("no free relay ports")
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { _ = tcp.RunCtx(ctx, "warn", "127.0.0.1", ports[0], relayPass, strings.Join(ports[1:], ",")) })
	for _, p := range ports[1:] {
		wg.Go(func() { _ = tcp.RunCtx(ctx, "warn", "127.0.0.1", p, relayPass) })
	}
	t.Cleanup(func() { cancel(); wg.Wait() })
	deadline := time.Now().Add(5 * time.Second)
	for _, p := range ports {
		for {
			c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", p), 50*time.Millisecond)
			if err == nil {
				c.Close()
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("relay port %s: %v", p, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return net.JoinHostPort("127.0.0.1", ports[0])
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// transfer runs Send and, once it has started, Receive, and returns both
// results and the last status the sender and the receiver reported.
func transfer(t *testing.T, exe string, send, recv Options) (sendErr, recvErr error, last, lastRecv Status) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	var mu sync.Mutex
	sendDone := make(chan error, 1)
	go func() {
		sendDone <- runWith(ctx, exe, send, false, func(s Status) {
			mu.Lock()
			last = s
			mu.Unlock()
		})
	}()
	// The sender's child starts first (§3.6, step 1), but a busy sender may
	// not be in its relay room yet, and a croc receiver that finds no
	// sender exits 1 at once. Retry like multirecv does (3 times, 2 s apart).
	time.Sleep(time.Second)
	for attempt := 0; ; attempt++ {
		recvErr = runWith(ctx, exe, recv, true, func(s Status) {
			mu.Lock()
			lastRecv = s
			mu.Unlock()
		})
		if recvErr == nil || ctx.Err() != nil || attempt == 3 {
			break
		}
		time.Sleep(2 * time.Second)
	}
	if recvErr != nil {
		cancel()
	}
	sendErr = <-sendDone
	mu.Lock()
	defer mu.Unlock()
	return sendErr, recvErr, last, lastRecv
}

// secret is a fresh croc code. Not a made-up string: croc takes the room from
// the code's first word (or, for other strings, its first 4 bytes), so test
// codes sharing a prefix would meet in one room.
func secret(t *testing.T) string {
	t.Helper()
	code, err := codephrase.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// A receiver that already has the first half of a file (a croc partial: full
// size, the rest zero, as a killed croc 1-1 leaves it) gets only the rest.
func TestReceiveResumesPartial(t *testing.T) {
	exe := crocBinary(t)
	relay := startRelay(t)
	data := randomBytes(t, 8<<20)
	src := filepath.Join(t.TempDir(), "file.bin")
	writeFile(t, src, string(data))
	out := t.TempDir()
	partial := make([]byte, len(data))
	copy(partial, data[:len(data)/2])
	writeFile(t, filepath.Join(out, "file.bin"), string(partial))
	code := secret(t)
	sendErr, recvErr, last, lastRecv := transfer(t, exe,
		Options{Relay: relay, RelayPass: relayPass, Secret: code, Paths: []string{src}},
		Options{Relay: relay, RelayPass: relayPass, Secret: code, OutDir: out})
	if sendErr != nil || recvErr != nil {
		t.Fatalf("send %v, receive %v", sendErr, recvErr)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "file.bin")); !bytes.Equal(b, data) {
		t.Fatal("file differs after resume")
	}
	if last.Bytes > int64(len(data))*6/10 {
		t.Fatalf("sent %d of %d bytes: the half already there was sent again", last.Bytes, len(data))
	}
	// The receiving child counts what it wrote (multirecv's bench bytes=).
	if lastRecv.Bytes != last.Bytes {
		t.Fatalf("receiver reported %d bytes written, sender %d sent", lastRecv.Bytes, last.Bytes)
	}
}

// A croc sender with no receiver waits forever, and a receiver whose sender
// died hangs (plan-v2 "Spike results"): cancelling ctx must end both soon
// (D22), with ctx's error.
func TestCancelEndsChild(t *testing.T) {
	exe := crocBinary(t)
	relay := startRelay(t)
	src := filepath.Join(t.TempDir(), "x.txt")
	writeFile(t, src, "x")
	for _, receive := range []bool{false, true} {
		o := Options{Relay: relay, RelayPass: relayPass, Secret: secret(t)}
		if receive {
			o.OutDir = t.TempDir()
		} else {
			o.Paths = []string{src}
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- runWith(ctx, exe, o, receive, nil) }()
		// A receiver with no sender gives up by itself within about a
		// second here, so cancel it while it is still looking.
		wait := time.Second
		if receive {
			wait = 200 * time.Millisecond
		}
		time.Sleep(wait)
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("%s after cancel: %v", role(receive), err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s still running 5 s after cancel", role(receive))
		}
	}
}

// Several croc 1-1 transfers at once (only two were tried in the spike).
func TestConcurrentTransfers(t *testing.T) {
	exe := crocBinary(t)
	relay := startRelay(t)
	const n = 4
	var wg sync.WaitGroup
	errs := make([]error, n)
	outs := make([]string, n)
	data := randomBytes(t, 2<<20)
	src := filepath.Join(t.TempDir(), "same.bin")
	writeFile(t, src, string(data))
	for i := range n {
		outs[i] = t.TempDir()
		wg.Go(func() {
			code := secret(t)
			sendErr, recvErr, _, _ := transfer(t, exe,
				Options{Relay: relay, RelayPass: relayPass, Secret: code, Paths: []string{src}},
				Options{Relay: relay, RelayPass: relayPass, Secret: code, OutDir: outs[i]})
			errs[i] = errors.Join(sendErr, recvErr)
		})
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil {
			t.Errorf("transfer %d: %v", i, errs[i])
			continue
		}
		if b, _ := os.ReadFile(filepath.Join(outs[i], "same.bin")); !bytes.Equal(b, data) {
			t.Errorf("transfer %d: file differs", i)
		}
	}
}
