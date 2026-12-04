package multirecv

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/schollz/croc/v11/src/crypt"
	"github.com/schollz/croc/v11/src/multiwire"
)

type testStream struct {
	data     [][]byte
	controls []multiwire.Control
}

func (s *testStream) ReceiveData(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(s.data) == 0 {
		return nil, io.EOF
	}
	data := s.data[0]
	s.data = s.data[1:]
	return data, nil
}
func (s *testStream) SendControl(ctx context.Context, b []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var message multiwire.Control
	if err := json.Unmarshal(b, &message); err != nil {
		return err
	}
	s.controls = append(s.controls, message)
	return nil
}
func TestReceiveStreamControls(t *testing.T) {
	key := bytes.Repeat([]byte{9}, 32)
	data := []byte("payload")
	sum := sha256.Sum256(data)
	chunk := append(make([]byte, 11), data...)
	chunk[0] = 1
	end := append([]byte{2, 0, 0}, sum[:]...)
	encrypt := func(b []byte) []byte {
		v, err := crypt.Encrypt(b, key)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	session := Session{DataKey: key, ChunkSize: multiwire.ChunkSize, Files: []FileEntry{{Path: "file", Size: int64(len(data))}}, TotalSize: int64(len(data))}
	t.Run("ready progress done", func(t *testing.T) {
		dir := t.TempDir()
		s := &testStream{data: [][]byte{encrypt(chunk), encrypt(end), encrypt([]byte{3})}}
		if err := ReceiveStream(context.Background(), s, dir, session, nil); err != nil {
			t.Fatal(err)
		}
		if len(s.controls) != 3 || s.controls[0].Type != "ready" || s.controls[1].Type != "progress" || s.controls[2].Type != "done" || s.controls[2].OK == nil || !*s.controls[2].OK || *s.controls[2].Bytes != int64(len(data)) {
			t.Fatalf("controls: %+v", s.controls)
		}
		ready := s.controls[0]
		if len(ready.ReceiverID) != 32 || len(ready.Resume) != 1 || ready.Resume[0].Verified || ready.Resume[0].FirstGap != 0 {
			t.Fatalf("ready: %+v", ready)
		}
		got, err := os.ReadFile(filepath.Join(dir, "file"))
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("got %q: %v", got, err)
		}
		// Nothing left to resume: the sidecar is gone after "done".
		if m, _ := filepath.Glob(filepath.Join(dir, ".croc-multi-*")); len(m) != 0 {
			t.Fatalf("left %v", m)
		}
	})
	t.Run("hash failure", func(t *testing.T) {
		dir := t.TempDir()
		wrong := append([]byte(nil), end...)
		wrong[3] ^= 1
		s := &testStream{data: [][]byte{encrypt(chunk), encrypt(wrong)}}
		err := ReceiveStream(context.Background(), s, dir, session, nil)
		if !errors.Is(err, ErrHashMismatch) {
			t.Fatalf("got %v", err)
		}
		last := s.controls[len(s.controls)-1]
		if last.Type != "fail" || last.Reason != "hash-mismatch" {
			t.Fatalf("control %+v", last)
		}
		if _, err = os.Stat(filepath.Join(dir, "file")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("bad file kept: %v", err)
		}
	})
	t.Run("interrupted then resumed", func(t *testing.T) {
		dir := t.TempDir()
		s := &testStream{data: [][]byte{encrypt(chunk)}} // then EOF, like a dropped link
		if err := ReceiveStream(context.Background(), s, dir, session, nil); err == nil {
			t.Fatal("no error")
		}
		rid := s.controls[0].ReceiverID
		s = &testStream{data: [][]byte{encrypt(end), encrypt([]byte{3})}}
		stats, err := receiveStream(context.Background(), s, dir, session, nil, receiveConfig{})
		if err != nil {
			t.Fatal(err)
		}
		ready := s.controls[0]
		if ready.ReceiverID != rid || ready.Resume[0].FirstGap != int64(len(data)) || stats.Resumed != int64(len(data)) || stats.Bytes != 0 {
			t.Fatalf("ready %+v stats %+v", ready, stats)
		}
		if last := s.controls[len(s.controls)-1]; last.Type != "done" || *last.Bytes != int64(len(data)) {
			t.Fatalf("done %+v", last)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s := &testStream{}
		if err := ReceiveStream(ctx, s, t.TempDir(), session, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	})
}
