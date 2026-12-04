package multirecv

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/schollz/croc/v11/src/crypt"
	"github.com/schollz/croc/v11/src/multiwire"
)

func TestReceiveRecords(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	data := []byte("multi-send payload")
	newSession := func(name string) Session {
		return Session{DataKey: key, ChunkSize: multiwire.ChunkSize, Files: []FileEntry{{Idx: 0, Path: name, Size: int64(len(data))}}, TotalSize: int64(len(data))}
	}
	encrypt := func(b []byte) []byte {
		t.Helper()
		result, err := crypt.Encrypt(b, key)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	chunk := make([]byte, 11+len(data))
	chunk[0] = 1
	copy(chunk[11:], data)
	hash := sha256.Sum256(data)
	end := append([]byte{2, 0, 0}, hash[:]...)
	t.Run("success", func(t *testing.T) {
		dir := t.TempDir()
		var progress int64
		r, err := New(dir, newSession("folder/file"), func(n, total int64) { progress = n })
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close(true)
		for _, record := range [][]byte{chunk, end, {3}} {
			done, err := r.Accept(encrypt(record))
			if err != nil {
				t.Fatal(err)
			}
			if done != (record[0] == 3) {
				t.Fatal("unexpected completion")
			}
		}
		got, err := os.ReadFile(filepath.Join(dir, "folder", "file"))
		if err != nil || !bytes.Equal(got, data) || progress != int64(len(data)) {
			t.Fatalf("data %q progress %d err %v", got, progress, err)
		}
	})
	t.Run("hash mismatch removes the file", func(t *testing.T) {
		dir := t.TempDir()
		r, err := New(dir, newSession("file"), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close(true)
		altered := append([]byte(nil), chunk...)
		altered[11] ^= 1
		if _, err = r.Accept(encrypt(altered)); err != nil {
			t.Fatal(err)
		}
		if _, err = r.Accept(encrypt(end)); err == nil || !strings.Contains(err.Error(), "hash-mismatch") {
			t.Fatalf("got %v", err)
		}
		if _, err = os.Stat(filepath.Join(dir, "file")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("file kept: %v", err)
		}
		if sc := readSidecar(t, dir); len(sc.Files) != 0 {
			t.Fatalf("sidecar still lists %+v", sc.Files)
		}
	})
	t.Run("unsafe paths", func(t *testing.T) {
		for _, name := range []string{"../x", "/absolute", "C:/escape", "CON"} {
			if r, err := New(t.TempDir(), newSession(name), nil); err == nil {
				r.Close(false)
				t.Fatalf("accepted %q", name)
			}
		}
	})
	t.Run("tampered ciphertext", func(t *testing.T) {
		dir := t.TempDir()
		r, err := New(dir, newSession("file"), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close(true)
		record := encrypt(chunk)
		record[len(record)-1] ^= 1
		if _, err = r.Accept(record); err == nil {
			t.Fatal("accepted tampered ciphertext")
		}
		if _, err = os.Stat(filepath.Join(dir, "file")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("created file")
		}
	})
	t.Run("gap", func(t *testing.T) {
		r, err := New(t.TempDir(), newSession("file"), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close(true)
		bad := append([]byte(nil), chunk...)
		binary.LittleEndian.PutUint64(bad[3:11], 1)
		if _, err = r.Accept(encrypt(bad)); err == nil {
			t.Fatal("accepted gap")
		}
	})
	t.Run("replayed chunk", func(t *testing.T) {
		r, err := New(t.TempDir(), newSession("file"), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close(true)
		for _, record := range [][]byte{chunk, chunk, end, {3}} {
			if _, err := r.Accept(encrypt(record)); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("unrelated existing file is refused", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "file"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if r, err := New(dir, newSession("file"), nil); err == nil || !strings.Contains(err.Error(), "destination already exists") {
			if r != nil {
				r.Close(true)
			}
			t.Fatalf("got %v", err)
		}
	})
	t.Run("empty file created at once", func(t *testing.T) {
		dir := t.TempDir()
		s := Session{DataKey: key, ChunkSize: multiwire.ChunkSize, Files: []FileEntry{{Idx: 0, Path: "empty", Size: 0}}}
		r, err := New(dir, s, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close(true)
		if info, err := os.Stat(filepath.Join(dir, "empty")); err != nil || info.Size() != 0 {
			t.Fatalf("empty file: %v", err)
		}
		empty := sha256.Sum256(nil)
		for _, record := range [][]byte{append([]byte{2, 0, 0}, empty[:]...), {3}} {
			if _, err := r.Accept(encrypt(record)); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// resumeFixture is a two-file session whose first file spans several chunks.
type resumeFixture struct {
	t       *testing.T
	key     []byte
	data    [][]byte
	session Session
}

func newResumeFixture(t *testing.T) *resumeFixture {
	f := &resumeFixture{t: t, key: bytes.Repeat([]byte{5}, 32)}
	big := make([]byte, 3*multiwire.ChunkSize+100)
	for i := range big {
		big[i] = byte(i%251 + 1) // never an all-zero chunk
	}
	f.data = [][]byte{big, []byte("second file")}
	f.session = Session{DataKey: f.key, ChunkSize: multiwire.ChunkSize, Files: []FileEntry{
		{Idx: 0, Path: "dir/big", Size: int64(len(big))},
		{Idx: 1, Path: "small", Size: int64(len(f.data[1]))},
	}, TotalSize: int64(len(big) + len(f.data[1]))}
	return f
}

// records is the encrypted DATA stream StreamFiles would send, in order.
func (f *resumeFixture) records() [][]byte {
	var out [][]byte
	add := func(b []byte) {
		v, err := crypt.Encrypt(b, f.key)
		if err != nil {
			f.t.Fatal(err)
		}
		out = append(out, v)
	}
	for i, d := range f.data {
		for off := 0; off < len(d); off += multiwire.ChunkSize {
			add(multiwire.EncodeChunk(uint16(i), uint64(off), d[off:min(off+multiwire.ChunkSize, len(d))]))
		}
		add(multiwire.EncodeFileEnd(uint16(i), sha256.Sum256(d)))
	}
	add(multiwire.EncodeAllEnd())
	return out
}

// startAt is the index of the record the sender would START from.
func (f *resumeFixture) startAt(resume []multiwire.FileResume) int {
	sizes := []int64{int64(len(f.data[0])), int64(len(f.data[1]))}
	for _, r := range resume {
		if !r.Verified {
			k, err := multiwire.RecordIndex(sizes, r.Idx, r.FirstGap)
			if err != nil {
				f.t.Fatal(err)
			}
			return int(k)
		}
	}
	k, _ := multiwire.RecordIndex(sizes, len(sizes), 0)
	return int(k)
}

func (f *resumeFixture) feed(r *Receiver, records [][]byte) bool {
	f.t.Helper()
	for _, rec := range records {
		done, err := r.Accept(rec)
		if err != nil {
			f.t.Fatal(err)
		}
		if done {
			return true
		}
	}
	return false
}

func (f *resumeFixture) check(dir string) {
	f.t.Helper()
	for i, file := range f.session.Files {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(file.Path)))
		if err != nil || !bytes.Equal(got, f.data[i]) {
			f.t.Fatalf("%s: %v", file.Path, err)
		}
	}
}

func readSidecar(t *testing.T, dir string) sidecar {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(dir, ".croc-multi-*.json"))
	if len(matches) != 1 {
		t.Fatalf("sidecars: %v", matches)
	}
	b, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	var sc sidecar
	if err = json.Unmarshal(b, &sc); err != nil {
		t.Fatal(err)
	}
	return sc
}

func TestResume(t *testing.T) {
	t.Run("interrupted mid-file resumes at the first gap", func(t *testing.T) {
		f := newResumeFixture(t)
		dir := t.TempDir()
		records := f.records()
		r, err := New(dir, f.session, nil)
		if err != nil {
			t.Fatal(err)
		}
		rid := r.ReceiverID()
		f.feed(r, records[:2]) // two full chunks of dir/big
		if err = r.Close(true); err != nil {
			t.Fatal(err)
		}
		// croc-style partial: full size on disk, the rest zero.
		if info, err := os.Stat(filepath.Join(dir, "dir", "big")); err != nil || info.Size() != int64(len(f.data[0])) {
			t.Fatalf("partial: %v", err)
		}

		r, err = New(dir, f.session, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close(true)
		resume := r.Resume()
		if r.ReceiverID() != rid || resume[0].Verified || resume[0].FirstGap != 2*multiwire.ChunkSize || resume[1].FirstGap != 0 {
			t.Fatalf("rid %s/%s resume %+v", r.ReceiverID(), rid, resume)
		}
		if r.resumed != 2*multiwire.ChunkSize {
			t.Fatalf("resumed %d", r.resumed)
		}
		if !f.feed(r, records[f.startAt(resume):]) {
			t.Fatal("not done")
		}
		f.check(dir)
	})
	t.Run("a sender streaming from record 0 still works", func(t *testing.T) {
		f := newResumeFixture(t)
		dir := t.TempDir()
		records := f.records()
		r, _ := New(dir, f.session, nil)
		f.feed(r, records[:2])
		r.Close(true)
		r, err := New(dir, f.session, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close(true)
		if !f.feed(r, records) {
			t.Fatal("not done")
		}
		f.check(dir)
	})
	t.Run("verified file is kept and its records ignored", func(t *testing.T) {
		f := newResumeFixture(t)
		dir := t.TempDir()
		records := f.records()
		r, _ := New(dir, f.session, nil)
		f.feed(r, records[:5]) // all of dir/big and its file-end
		r.Close(true)
		if sc := readSidecar(t, dir); !sc.Files[0].Verified || sc.Files[1].Verified {
			t.Fatalf("sidecar %+v", sc)
		}
		r, err := New(dir, f.session, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close(true)
		resume := r.Resume()
		if !resume[0].Verified || resume[1].Verified || f.startAt(resume) != 5 {
			t.Fatalf("resume %+v", resume)
		}
		if !f.feed(r, records) { // old hub: everything from 0
			t.Fatal("not done")
		}
		f.check(dir)
	})
	t.Run("written but unverified resumes at file-end", func(t *testing.T) {
		f := newResumeFixture(t)
		dir := t.TempDir()
		records := f.records()
		r, _ := New(dir, f.session, nil)
		f.feed(r, records[:4]) // every chunk, not the file-end
		r.Close(true)
		r, _ = New(dir, f.session, nil)
		defer r.Close(true)
		if resume := r.Resume(); resume[0].FirstGap != int64(len(f.data[0])) || f.startAt(resume) != 4 {
			t.Fatalf("resume %+v", resume)
		}
		if !f.feed(r, records[4:]) {
			t.Fatal("not done")
		}
		f.check(dir)
	})
	t.Run("corrupted partial fails its hash and is deleted", func(t *testing.T) {
		f := newResumeFixture(t)
		dir := t.TempDir()
		records := f.records()
		r, _ := New(dir, f.session, nil)
		f.feed(r, records[:2])
		r.Close(true)
		path := filepath.Join(dir, "dir", "big")
		b, _ := os.ReadFile(path)
		b[10] ^= 0xff
		os.WriteFile(path, b, 0600)

		r, _ = New(dir, f.session, nil)
		var err error
		for _, rec := range records[f.startAt(r.Resume()):] {
			if _, err = r.Accept(rec); err != nil {
				break
			}
		}
		if !errors.Is(err, ErrHashMismatch) {
			t.Fatalf("got %v", err)
		}
		r.Close(true)
		if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("corrupt file kept")
		}
		r, err = New(dir, f.session, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close(true)
		if resume := r.Resume(); resume[0].FirstGap != 0 {
			t.Fatalf("resume %+v", resume)
		}
		if !f.feed(r, records) {
			t.Fatal("not done")
		}
		f.check(dir)
	})
	t.Run("Close without keepPartial deletes partials and sidecar", func(t *testing.T) {
		f := newResumeFixture(t)
		dir := t.TempDir()
		r, _ := New(dir, f.session, nil)
		f.feed(r, f.records()[:2])
		if err := r.Close(false); err != nil {
			t.Fatal(err)
		}
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if !e.IsDir() {
				t.Fatalf("left %s", e.Name())
			}
		}
	})
}

func TestFirstGap(t *testing.T) {
	const cs = multiwire.ChunkSize
	for _, c := range []struct {
		ranges []int64
		size   int64
		want   int64
	}{
		{nil, 100, 100},
		{[]int64{cs, 0, 3}, 3 * cs, 0},
		{[]int64{cs, 2 * cs, 1, 5 * cs, 1}, 6 * cs, 2 * cs},
		{[]int64{cs, 2*cs + 7, 1}, 4 * cs, 2 * cs},
	} {
		if got := firstGap(c.ranges, c.size); got != c.want {
			t.Errorf("firstGap(%v, %d) = %d, want %d", c.ranges, c.size, got, c.want)
		}
	}
}

func TestManifestID(t *testing.T) {
	a := []FileEntry{{Idx: 0, Path: "a", Size: 1}, {Idx: 1, Path: "b", Size: 2}}
	b := []FileEntry{{Idx: 0, Path: "b", Size: 2}, {Idx: 1, Path: "a", Size: 1}}
	if manifestID(a) != manifestID(b) {
		t.Fatal("order changed the ID")
	}
	a[1].Size = 3
	if manifestID(a) == manifestID(b) {
		t.Fatal("size not in the ID")
	}
}
