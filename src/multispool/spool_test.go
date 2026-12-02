package multispool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// newTestManager returns a Manager in a fresh temp dir with no free-space
// minimum, so tests don't depend on the machine's disk.
func newTestManager(t *testing.T, cfg Config) *Manager {
	t.Helper()
	if cfg.Dir == "" {
		cfg.Dir = t.TempDir()
	}
	if cfg.MinFreeBytes == 0 {
		cfg.MinFreeBytes = -1
	}
	m, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func record(i int) []byte { return bytes.Repeat([]byte{byte(i)}, 100+i) }

func TestAppendAndReadFromAnyRecord(t *testing.T) {
	m := newTestManager(t, Config{})
	s, err := m.Open("room", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := range 10 {
		if err := s.Append(record(i)); err != nil {
			t.Fatal(err)
		}
	}
	if s.Len() != 10 {
		t.Fatalf("Len = %d, want 10", s.Len())
	}
	for _, from := range []uint64{0, 3, 9} {
		r := s.NewReader(from)
		for i := int(from); i < 10; i++ {
			got, err := r.Next(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, record(i)) {
				t.Fatalf("from %d: record %d differs", from, i)
			}
		}
		if r.Position() != 10 {
			t.Fatalf("Position = %d, want 10", r.Position())
		}
	}
}

func TestReaderWaitsForNextRecord(t *testing.T) {
	m := newTestManager(t, Config{})
	s, _ := m.Open("room", 1<<20)
	defer s.Close()
	r := s.NewReader(0)
	got := make(chan []byte, 1)
	go func() {
		b, err := r.Next(context.Background())
		if err != nil {
			t.Error(err)
		}
		got <- b
	}()
	select {
	case <-got:
		t.Fatal("Next returned before any Append")
	case <-time.After(50 * time.Millisecond):
	}
	if err := s.Append(record(1)); err != nil {
		t.Fatal(err)
	}
	select {
	case b := <-got:
		if !bytes.Equal(b, record(1)) {
			t.Fatal("wrong record")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Next did not wake up after Append")
	}
}

func TestReaderStopsOnContext(t *testing.T) {
	m := newTestManager(t, Config{})
	s, _ := m.Open("room", 1<<20)
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.NewReader(0).Next(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
}

func TestCloseWakesReadersAndDeletesFile(t *testing.T) {
	dir := t.TempDir()
	m := newTestManager(t, Config{Dir: dir})
	s, _ := m.Open("room", 1<<20)
	_ = s.Append(record(0))
	errs := make(chan error, 1)
	go func() {
		_, err := s.NewReader(1).Next(context.Background())
		errs <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errs:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("err = %v, want ErrClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiting Reader not woken by Close")
	}
	if _, err := s.NewReader(0).Next(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("read after Close: %v", err)
	}
	if err := s.Append(record(1)); !errors.Is(err, ErrClosed) {
		t.Fatalf("Append after Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) != 0 {
		t.Fatalf("files left after Close: %v", left)
	}
}

func TestFileNameDoesNotRevealRoom(t *testing.T) {
	dir := t.TempDir()
	m := newTestManager(t, Config{Dir: dir})
	a, _ := m.Open("secret-room-name", 0)
	b, err := m.Open("secret-room-name", 0)
	if err != nil {
		t.Fatalf("second spool for the same room: %v", err)
	}
	defer a.Close()
	defer b.Close()
	for _, s := range []*Spool{a, b} {
		if bytes.Contains([]byte(s.path), []byte("secret")) {
			t.Fatalf("file name %q contains the room name", s.path)
		}
	}
	if a.path == b.path {
		t.Fatal("two spools share a file")
	}
}

func TestLimits(t *testing.T) {
	room := Reservation(10 << 20)
	m := newTestManager(t, Config{MaxRoomBytes: room, MaxTotalBytes: room + room/2})

	if _, err := m.Open("big", 11<<20); !errors.Is(err, ErrRoomTooLarge) {
		t.Fatalf("oversize room: %v, want ErrRoomTooLarge", err)
	}
	a, err := m.Open("a", 10<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open("b", 10<<20); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("second room: %v, want ErrSpoolFull", err)
	}
	a.Close() // gives its reservation back
	b, err := m.Open("b", 10<<20)
	if err != nil {
		t.Fatalf("after Close: %v", err)
	}
	defer b.Close()
}

func TestAppendPastReservation(t *testing.T) {
	m := newTestManager(t, Config{})
	s, _ := m.Open("room", 0) // reserves only the 1 MiB overhead
	defer s.Close()
	if err := s.Append(make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(make([]byte, 1)); !errors.Is(err, ErrRoomTooLarge) {
		t.Fatalf("err = %v, want ErrRoomTooLarge", err)
	}
}

func TestMinFreeSpace(t *testing.T) {
	// No disk has an exabyte free, so every Open must fail.
	m := newTestManager(t, Config{MinFreeBytes: 1 << 60, MaxTotalBytes: 1 << 62})
	if _, err := m.Open("room", 0); !errors.Is(err, ErrSpoolFull) {
		t.Fatalf("err = %v, want ErrSpoolFull", err)
	}
}

func TestNewManagerSweepsOnlySpoolFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"old-a.spool", "old-b.spool", "keep.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	newTestManager(t, Config{Dir: dir})
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(left) != 1 || filepath.Base(left[0]) != "keep.txt" {
		t.Fatalf("left after sweep: %v", left)
	}
}

// TestConcurrentReaders runs one writer and several readers at once; run
// with -race.
func TestConcurrentReaders(t *testing.T) {
	m := newTestManager(t, Config{})
	s, _ := m.Open("room", 8<<20)
	defer s.Close()
	const n = 500
	var wg sync.WaitGroup
	for k := range 4 {
		wg.Go(func() {
			r := s.NewReader(0)
			for i := range n {
				b, err := r.Next(context.Background())
				if err != nil {
					t.Error(err)
					return
				}
				if !bytes.Equal(b, record(i%200)) {
					t.Errorf("reader %d: record %d differs", k, i)
					return
				}
			}
		})
	}
	for i := range n {
		if err := s.Append(record(i % 200)); err != nil {
			t.Fatal(fmt.Errorf("append %d: %w", i, err))
		}
	}
	wg.Wait()
	if s.Size() == 0 {
		t.Fatal("Size is zero")
	}
}

func TestSharedDirIsNotSwept(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "other-relay.spool")
	if err := os.WriteFile(live, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	newTestManager(t, Config{Dir: dir, Shared: true})
	if _, err := os.Stat(live); err != nil {
		t.Fatalf("shared dir was swept: %v", err)
	}
}

func TestMissingDirIsNotReportedAsFull(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "spool")
	m := newTestManager(t, Config{Dir: dir})
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open("room", 0); err == nil || errors.Is(err, ErrSpoolFull) {
		t.Fatalf("err = %v, want a non-full error", err)
	}
}
