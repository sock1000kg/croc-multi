// Package multispool is the multi-send hub's disk buffer (plan-v2.md §1,
// phan-cong-v2.md §3.2).
//
// The hub appends every encrypted DATA frame of a room to that room's spool
// file. Each receiver reads it with its own Reader at its own pace, starting
// from any record (resume, START(k)), so a slow receiver no longer holds back
// the others. The spool lives exactly as long as the room: Close deletes the
// file, and NewManager deletes any file left behind by a crash.
//
// Records are stored back to back, with their offsets kept in memory (8 bytes
// per record, about 256 KB per GiB at multiwire.ChunkSize). The relay never
// sees plaintext: a record is the frame exactly as the sender sent it.
//
// The limit checks follow src/store's reserve(): a room reserves its whole
// size when it opens, against MaxTotalBytes and the disk's free space.
package multispool

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/schollz/croc/v11/src/diskusage"
)

// Defaults for zero Config fields, as in src/store (DefaultMaxTotal,
// DefaultMinFree).
const (
	DefaultMaxTotalBytes = int64(5 << 30)
	DefaultMinFreeBytes  = int64(512 << 20)
)

// fileSuffix marks spool files, so NewManager's sweep only deletes its own.
const fileSuffix = ".spool"

var (
	// ErrRoomTooLarge: the room's size is over MaxRoomBytes, or an Append
	// would go past what the room reserved.
	ErrRoomTooLarge = errors.New("room larger than this relay's buffer")
	// ErrSpoolFull: the room fits MaxRoomBytes, but not what is left of
	// MaxTotalBytes or of the disk right now.
	ErrSpoolFull = errors.New("relay buffer is full")
	// ErrClosed: the spool was closed (the sender left).
	ErrClosed = errors.New("spool closed")
)

// Config sets where spools live and how much they may use. Zero values take
// the defaults; MaxRoomBytes defaults to MaxTotalBytes.
type Config struct {
	Dir           string
	MaxRoomBytes  int64
	MaxTotalBytes int64
	MinFreeBytes  int64

	// Shared marks a Dir that other processes may use at the same time (the
	// default temp dir, tests): NewManager then skips its startup sweep,
	// which would delete their live spools. A relay's own --multi-spool-dir
	// is not shared, so leftovers of a crash are swept there.
	Shared bool
}

// Manager hands out spools and accounts for their reservations. One per relay.
type Manager struct {
	cfg Config

	mu       sync.Mutex
	reserved int64 // sum of every open spool's reservation
	written  int64 // bytes already on disk out of reserved
}

// NewManager creates cfg.Dir and, unless cfg.Shared, deletes every spool
// file in it: a spool left there belongs to a room that died with the
// previous relay process.
func NewManager(cfg Config) (*Manager, error) {
	if cfg.Dir == "" {
		return nil, errors.New("multispool: empty Dir")
	}
	if cfg.MaxTotalBytes <= 0 {
		cfg.MaxTotalBytes = DefaultMaxTotalBytes
	}
	if cfg.MaxRoomBytes <= 0 || cfg.MaxRoomBytes > cfg.MaxTotalBytes {
		cfg.MaxRoomBytes = cfg.MaxTotalBytes
	}
	if cfg.MinFreeBytes == 0 {
		cfg.MinFreeBytes = DefaultMinFreeBytes
	}
	if cfg.MinFreeBytes < 0 { // negative means "no minimum", as in src/store
		cfg.MinFreeBytes = 0
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, err
	}
	if cfg.Shared {
		return &Manager{cfg: cfg}, nil
	}
	entries, err := os.ReadDir(cfg.Dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), fileSuffix) {
			if err := os.Remove(filepath.Join(cfg.Dir, e.Name())); err != nil {
				return nil, err
			}
		}
	}
	return &Manager{cfg: cfg}, nil
}

// MaxRoomBytes is the largest reservation one room may make.
func (m *Manager) MaxRoomBytes() int64 { return m.cfg.MaxRoomBytes }

// Reservation returns how many bytes a room of total plaintext bytes
// reserves: the payload plus room for nonces, tags and frame headers
// (about 0.12 % in practice; phan-cong-v2.md §3.2).
func Reservation(total int64) int64 { return total + total/100 + 1<<20 }

// Open creates the spool for a room whose files hold total bytes, reserving
// Reservation(total) of the budget. The file name is a hash of the room name
// plus a random part, so it never reveals the room and two spools of the
// same room (one closing, one opening) never collide.
func (m *Manager) Open(room string, total int64) (*Spool, error) {
	if total < 0 {
		return nil, fmt.Errorf("multispool: negative size %d", total)
	}
	size := Reservation(total)
	if size > m.cfg.MaxRoomBytes {
		return nil, ErrRoomTooLarge
	}
	if err := m.reserve(size); err != nil {
		return nil, err
	}
	s, err := m.create(room, size)
	if err != nil {
		m.release(size, 0)
		return nil, err
	}
	return s, nil
}

func (m *Manager) reserve(size int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if size > m.cfg.MaxTotalBytes-m.reserved {
		return ErrSpoolFull
	}
	// The disk must also hold what open spools reserved but have not written
	// yet, or two big rooms could both pass this check and fill the disk.
	usage := diskusage.NewDiskUsage(m.cfg.Dir)
	if usage == nil { // the directory is gone or unreadable: not the same as full
		return fmt.Errorf("multispool: cannot read free space of %s", m.cfg.Dir)
	}
	pending := m.reserved - m.written
	if int64(usage.Available()) < size+pending+m.cfg.MinFreeBytes {
		return ErrSpoolFull
	}
	m.reserved += size
	return nil
}

// release gives back a closed spool's reservation; written is how much of it
// that spool had put on disk.
func (m *Manager) release(size, written int64) {
	m.mu.Lock()
	m.reserved -= size
	m.written -= written
	m.mu.Unlock()
}

func (m *Manager) addWritten(n int64) {
	m.mu.Lock()
	m.written += n
	m.mu.Unlock()
}

func (m *Manager) create(room string, size int64) (*Spool, error) {
	sum := sha256.Sum256([]byte(room))
	random := make([]byte, 4)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	path := filepath.Join(m.cfg.Dir, hex.EncodeToString(sum[:8])+"-"+hex.EncodeToString(random)+fileSuffix)
	w, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	// A separate read-only handle: ReadAt on it is safe from many Readers at
	// once while the sender's goroutine appends through w.
	r, err := os.Open(path)
	if err != nil {
		w.Close()
		os.Remove(path)
		return nil, err
	}
	return &Spool{m: m, path: path, w: w, r: r, limit: size, notify: make(chan struct{})}, nil
}

// Spool is one room's buffer. Append is called by one goroutine only (the
// hub's goroutine for the room's sender); Readers may run concurrently.
type Spool struct {
	m     *Manager
	path  string
	w, r  *os.File
	limit int64 // reserved bytes; Append refuses to go past it

	mu      sync.RWMutex
	offsets []int64       // offsets[i] = start of record i; record i ends at offsets[i+1] or size
	size    int64         // bytes written
	notify  chan struct{} // closed and replaced on every Append and on Close
	closed  bool
}

// Append stores one record. Readers waiting for it wake up once it is on
// disk. It writes straight to the file, without a buffer, so a record is
// readable as soon as Append returns: with a slow sender a buffer would hold
// records back from the receivers.
func (s *Spool) Append(record []byte) error {
	s.mu.RLock()
	closed, at := s.closed, s.size
	s.mu.RUnlock()
	if closed {
		return ErrClosed
	}
	if at+int64(len(record)) > s.limit {
		return ErrRoomTooLarge
	}
	if _, err := s.w.WriteAt(record, at); err != nil {
		if errors.Is(err, os.ErrClosed) {
			return ErrClosed
		}
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed { // closed while writing: the file is gone, nothing to count
		return ErrClosed
	}
	s.offsets = append(s.offsets, at)
	s.size = at + int64(len(record))
	s.m.addWritten(int64(len(record)))
	close(s.notify)
	s.notify = make(chan struct{})
	return nil
}

// Len is the number of records stored so far.
func (s *Spool) Len() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return uint64(len(s.offsets))
}

// Size is the number of bytes stored so far (the hub's ingest counter).
func (s *Spool) Size() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.size
}

// Close wakes every Reader with ErrClosed, deletes the file and returns the
// reservation. It is safe to call more than once.
func (s *Spool) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.notify)
	written := s.size
	s.mu.Unlock()

	errW := s.w.Close()
	errR := s.r.Close()
	errRm := os.Remove(s.path)
	// written is exactly what this spool added to the manager: Append counts
	// a record only after checking, under s.mu, that the spool is open.
	s.m.release(s.limit, written)
	return errors.Join(errW, errR, errRm)
}

// NewReader returns a Reader that starts at record from (0-based). from may
// be past Len(): Next then waits for that record.
func (s *Spool) NewReader(from uint64) *Reader { return &Reader{s: s, next: from} }

// Reader reads one receiver's records in order. Not safe for concurrent use.
type Reader struct {
	s    *Spool
	next uint64
}

// Next returns the next record, waiting until it is stored, the spool
// closes (ErrClosed) or ctx ends (ctx.Err()). The slice is the caller's.
func (r *Reader) Next(ctx context.Context) ([]byte, error) {
	for {
		s := r.s
		s.mu.RLock()
		if s.closed {
			s.mu.RUnlock()
			return nil, ErrClosed
		}
		if r.next < uint64(len(s.offsets)) {
			start := s.offsets[r.next]
			end := s.size
			if r.next+1 < uint64(len(s.offsets)) {
				end = s.offsets[r.next+1]
			}
			s.mu.RUnlock()
			buf := make([]byte, end-start)
			if _, err := s.r.ReadAt(buf, start); err != nil {
				if errors.Is(err, os.ErrClosed) {
					return nil, ErrClosed
				}
				return nil, err
			}
			r.next++
			return buf, nil
		}
		wait := s.notify
		s.mu.RUnlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Position is the index of the record Next returns next.
func (r *Reader) Position() uint64 { return r.next }
