package multidirect

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// A multi-send receiver's croc 1-1 child whose sender dies mid-transfer
// (killed, machine off) must end by itself: multirecv then takes the
// receiver back to the hub (D22). It used to wait for the sender forever,
// so the receiver never finished and kept the whole room open.
func TestReceiverChildEndsWhenSenderDies(t *testing.T) {
	exe := crocBinary(t)
	relay := startRelay(t)
	t.Setenv("CROC_RECONNECT_PEER_TIMEOUT", "3s")
	src := filepath.Join(t.TempDir(), "big.bin")
	writeFile(t, src, string(randomBytes(t, 16<<20)))
	code := secret(t)

	// The sender is a plain croc, slowed down so it can be killed mid-way.
	sender := exec.Command(exe, "--yes", "--ignore-stdin", "--no-update-check", "--quiet",
		"--relay", relay, "--throttleUpload", "1M", "send", src)
	sender.Env = append(childEnv(os.Environ()), "CROC_SECRET="+code, "CROC_PASS="+relayPass,
		"CROC_CONFIG_DIR="+t.TempDir())
	if err := sender.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sender.Process.Kill(); _ = sender.Wait() }()
	time.Sleep(time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var written atomic.Int64
	done := make(chan error, 1)
	go func() {
		done <- runWith(ctx, exe, Options{Relay: relay, RelayPass: relayPass, Secret: code, OutDir: t.TempDir()},
			true, func(s Status) { written.Store(s.Bytes) })
	}()

	deadline := time.Now().Add(20 * time.Second)
	for written.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no data reached the receiver")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := sender.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	killed := time.Now()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("receiver child succeeded without its sender")
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			t.Fatalf("receiver child only ended when cancelled: %v", err)
		}
		t.Logf("receiver child ended %s after the sender died: %v", time.Since(killed).Round(time.Second), err)
	case <-time.After(30 * time.Second):
		t.Fatal("receiver child still waiting 30 s after its sender died")
	}
}
