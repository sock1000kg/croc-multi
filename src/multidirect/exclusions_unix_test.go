//go:build !windows

package multidirect

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A folder with odd entries: the exclusions (what multisend's buildManifest
// skips) keep croc from opening the FIFO (it would block) and from sending
// the absolute symlink (the receiver would refuse the whole transfer).
func TestSendFolderWithExclusions(t *testing.T) {
	exe := crocBinary(t)
	relay := startRelay(t)
	src := filepath.Join(t.TempDir(), "share")
	payload := randomBytes(t, 3<<20)
	writeFile(t, filepath.Join(src, "a.txt"), "hello")
	writeFile(t, filepath.Join(src, "sub", "big.bin"), string(payload))
	if err := os.Symlink("/etc/hostname", filepath.Join(src, "abs-link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(src, "sub", "fifo"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	code := secret(t)
	sendErr, recvErr, last, _ := transfer(t, exe,
		Options{Relay: relay, RelayPass: relayPass, Secret: code, Paths: []string{src},
			Exclusions: []string{"abs-link", "sub/fifo"}},
		Options{Relay: relay, RelayPass: relayPass, Secret: code, OutDir: out})
	if sendErr != nil || recvErr != nil {
		t.Fatalf("send %v, receive %v", sendErr, recvErr)
	}
	var got []string
	_ = filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err == nil && p != out {
			rel, _ := filepath.Rel(out, p)
			got = append(got, filepath.ToSlash(rel))
		}
		return nil
	})
	want := []string{"share", "share/a.txt", "share/sub", "share/sub/big.bin"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("received tree %q, want %q", got, want)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "share", "sub", "big.bin")); !bytes.Equal(b, payload) {
		t.Fatal("big.bin differs")
	}
	if last.Path == "" || last.Bytes != int64(len(payload))+5 {
		t.Fatalf("last status %+v, want a path and %d bytes", last, len(payload)+5)
	}
}
