package multirecv

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Like croc 1-1, a missing --out folder fails at once, before the receiver
// joins a room: the sender never sees a receiver that cannot write.
func TestReceiveMissingOutDir(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{
		"missing":    filepath.Join(t.TempDir(), "nope"),
		"not folder": file,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			// Nothing listens on port 1: reaching the relay would fail differently.
			err := Receive(ctx, ReceiveOptions{Code: "apple-river-candle", OutDir: out, Relay: "127.0.0.1:1"})
			if err == nil || !strings.Contains(err.Error(), out) {
				t.Fatalf("got %v, want an error naming %s", err, out)
			}
			if _, statErr := os.Stat(filepath.Join(out, ".")); name == "missing" && statErr == nil {
				t.Fatal("the folder was created")
			}
		})
	}
}
