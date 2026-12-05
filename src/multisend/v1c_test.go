// Sender-side V1c checks using the hub's real spool and authenticated links.
package multisend

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/crypt"
	"github.com/schollz/croc/v11/src/multisession"
	"github.com/schollz/croc/v11/src/multiwire"
)

func TestStreamFilesRecordIndex(t *testing.T) {
	sizes := []int64{0, multiwire.ChunkSize, multiwire.ChunkSize + 7}
	var files []string
	for i, size := range sizes {
		path := filepath.Join(t.TempDir(), fmt.Sprint(i))
		if err := os.WriteFile(path, make([]byte, size), 0600); err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
	}
	key := bytes.Repeat([]byte{3}, 32)
	aead, err := crypt.NewAESGCM(key)
	if err != nil {
		t.Fatal(err)
	}
	var record uint64
	_, err = StreamFiles(t.Context(), files, key, func(ciphertext []byte) error {
		plain, err := crypt.DecryptAEAD(ciphertext, aead)
		if err != nil {
			return err
		}
		_, chunk, end, err := multiwire.DecodeRecord(plain)
		if err != nil {
			return err
		}
		idx, offset := len(files), int64(0)
		switch {
		case chunk != nil:
			idx, offset = int(chunk.FileIdx), int64(chunk.Offset)
		case end != nil:
			idx = int(end.FileIdx)
			offset = sizes[idx]
		}
		k, err := multiwire.RecordIndex(sizes, idx, offset)
		if err != nil || k != record {
			return fmt.Errorf("record %d: index(%d,%d)=%d, %v", record, idx, offset, k, err)
		}
		record++
		return nil
	})
	if err != nil || record != 7 {
		t.Fatalf("stream emitted %d records: %v", record, err)
	}
}

func TestLateJoinResumeAndLocked(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	connect := memoryRoom(t, ctx, 3)
	sender, err := connect(multiwire.RoleSender)
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("x"), multiwire.ChunkSize+10)
	source := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{9}, 32)
	session := multisession.Session{DataKey: key, ChunkSize: multiwire.ChunkSize, TotalSize: int64(len(data)),
		Files: []multisession.FileEntry{{Idx: 0, Path: "file", Size: int64(len(data))}}}
	events := make(chan PeerProgress, 64)
	sent := make(chan error, 1)
	const code = "room-correct-words"
	go func() {
		sent <- sendSession(ctx, sender, code, session, SendOptions{Files: []string{source}, Receivers: 3, Progress: func(p PeerProgress) { events <- p }})
	}()
	wait := func(state string, id uint16) PeerProgress {
		t.Helper()
		for {
			select {
			case p := <-events:
				if p.State == state && p.ID == id {
					return p
				}
			case err := <-sent:
				t.Fatalf("sender exited before %s: %v", state, err)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s, member %d", state, id)
			}
		}
	}
	send := func(l *multisession.Link, msg multiwire.Control) {
		t.Helper()
		b, err := json.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Send(multiwire.Frame{Type: multiwire.TypeDirect, To: multiwire.SenderID, Payload: b}); err != nil {
			t.Fatal(err)
		}
	}
	join := func(rid int, gap int64) (*multisession.Link, []byte) {
		t.Helper()
		l, err := connect(multiwire.RoleReceiver)
		if err != nil {
			t.Fatal(err)
		}
		got, err := multisession.JoinSession(ctx, l, code, "peer")
		if err != nil {
			t.Fatal(err)
		}
		send(l, multiwire.Control{Type: multiwire.ControlReady, ReceiverID: fmt.Sprintf("%032x", rid), Resume: []multiwire.FileResume{{Idx: 0, FirstGap: gap}}})
		return l, got.DoneToken
	}
	aead, err := crypt.NewAESGCM(key)
	if err != nil {
		t.Fatal(err)
	}
	readChunk := func(l *multisession.Link, offset uint64) {
		t.Helper()
		frame, err := l.RecvContext(ctx)
		if err != nil {
			t.Fatal(err)
		}
		b, err := crypt.DecryptAEAD(frame.Payload, aead)
		if err != nil {
			t.Fatal(err)
		}
		_, chunk, _, err := multiwire.DecodeRecord(b)
		if err != nil || chunk == nil || chunk.Offset != offset || !bytes.Equal(chunk.Data, data[offset:offset+uint64(len(chunk.Data))]) {
			t.Fatalf("wrong chunk at %d: %v", offset, err)
		}
	}
	done := func(l *multisession.Link, token []byte) {
		ok := true
		send(l, multiwire.Control{Type: multiwire.ControlDone, OK: &ok, Token: token})
	}
	wait("uploaded", 0) // nobody has joined
	first, token := join(1, 0)
	readChunk(first, 0)
	done(first, token)
	wait("done", first.MemberID()) // the remaining two slots are still free
	first.Close()
	second, _ := join(2, 0)
	original := wait("started", second.MemberID())
	readChunk(second, 0)
	second.Close()
	wait("left", second.MemberID())
	third, token3 := join(3, 0)
	readChunk(third, 0)
	stranger, _ := join(4, 0)
	reject, err := stranger.RecvPeer(ctx, multiwire.SenderID)
	var reply struct{ Reason string }
	if err != nil || json.Unmarshal(reject.Payload, &reply) != nil || reply.Reason != "locked" {
		t.Fatalf("expected locked: %s, %v", reject.Payload, err)
	}
	back, token2 := join(2, multiwire.ChunkSize)
	resumed := wait("started", back.MemberID())
	if resumed.Started != original.Started || back.MemberID() == second.MemberID() {
		t.Fatal("reconnect lost its slot")
	}
	readChunk(back, multiwire.ChunkSize)
	done(third, token3)
	done(back, token2)
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
}

func TestAssignSlot(t *testing.T) {
	slots := map[string]*slot{}
	for _, tc := range []struct {
		rid     string
		allowed bool
		count   int
	}{
		{"A", true, 1}, {"B", true, 2}, {"C", false, 2}, {"A", true, 2},
	} {
		before := slots[tc.rid]
		sl, ok := assignSlot(slots, tc.rid, 2)
		if ok != tc.allowed || len(slots) != tc.count || before != nil && sl != before {
			t.Fatalf("assign %s: ok=%v count=%d", tc.rid, ok, len(slots))
		}
	}
}

func TestResumeRecord(t *testing.T) {
	sizes := []int64{0, multiwire.ChunkSize + 1}
	for _, tc := range []struct {
		name   string
		points []multiwire.FileResume
		want   uint64
		bad    bool
	}{
		{"new", nil, 0, false},
		{"file-end", []multiwire.FileResume{{Verified: true}, {Idx: 1, FirstGap: sizes[1]}}, 3, false},
		{"all verified", []multiwire.FileResume{{Verified: true}, {Idx: 1, Verified: true}}, 0, false},
		{"invalid gap", []multiwire.FileResume{{Verified: true}, {Idx: 1, FirstGap: 1}}, 0, true},
		{"missing file", []multiwire.FileResume{{Verified: true}}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, err := resumeRecord(sizes, tc.points)
			if (err != nil) != tc.bad || k != tc.want {
				t.Fatalf("record=%d err=%v", k, err)
			}
		})
	}
}
