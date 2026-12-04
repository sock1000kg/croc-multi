// Package multirecv is the RECEIVER side of croc's multi-send mode (owner: L).
//
//   - client.go:  Receive, the full flow behind `croc --multi CODE`: dial the
//     relay, authenticate (multisession.JoinSession), then ReceiveStream.
//   - stream.go:  ReceiveStream, the loop that reads DATA frames and reports
//     ready / progress / done / fail to the sender.
//   - receive.go: Receiver, which decrypts each DATA payload and writes it
//     straight into the final file, croc 1-1 style (D7), checking each file's
//     SHA-256 at its end.
//   - resume.go:  the sidecar state file and resume points (D5, D8).
//
// File names come only from the authenticated manifest and only go through
// src/receivefs, which rejects "..", absolute paths and symlinks.
package multirecv

import (
	"bytes"
	"crypto/cipher"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/schollz/croc/v11/src/crypt"
	"github.com/schollz/croc/v11/src/multisession"
	"github.com/schollz/croc/v11/src/multiwire"
	"github.com/schollz/croc/v11/src/receivefs"
)

// ErrHashMismatch indicates that received data does not match the sender's digest.
var ErrHashMismatch = errors.New("hash-mismatch")

// errConflict is a chunk that differs from what an earlier run already wrote
// at the same offset: the partial file belongs to other content.
var errConflict = errors.New("conflicting chunk")

// Session and FileEntry are the manifest multisession.JoinSession returns.
type (
	Session   = multisession.Session
	FileEntry = multisession.FileEntry
)

// fileState tracks one file of the manifest while it is being received.
type fileState struct {
	entry   FileEntry
	file    *os.File // open final file; nil before first use and after file-end
	written int64    // bytes [0, written) are on disk; chunks continue from here
	done    bool     // hash matched (in this run or an earlier one)
	dropped bool     // deleted after bad data; no longer listed in the sidecar
}

// Receiver processes DATA payloads after the session has been authenticated.
// It is not safe for concurrent use.
type Receiver struct {
	root     *receivefs.Root
	aead     cipher.AEAD
	files    map[uint16]*fileState
	order    []*fileState // manifest order, for the sidecar and Resume
	sc       sidecar      // ReceiverID and ManifestID; Files is rebuilt on save
	total    int64
	received int64 // bytes on disk, including resumed
	resumed  int64 // bytes already on disk when New returned
	progress func(int64, int64)
	ended    bool
	finished bool // sidecar deleted after "done": nothing left to resume
}

// New validates the manifest, adopts the partial files an earlier run left
// (only those its sidecar lists, D8), creates the empty directories and empty
// files, writes the sidecar, and returns a Receiver writing under outDir.
// Any other existing destination file is an error.
func New(outDir string, session Session, progress func(int64, int64)) (*Receiver, error) {
	files, dirs, err := cleanManifest(session)
	if err != nil {
		return nil, err
	}
	id := manifestID(files)
	total := session.TotalSize
	aead, err := crypt.NewAESGCM(session.DataKey)
	if err != nil {
		return nil, err
	}
	root, err := receivefs.OpenRoot(outDir)
	if err != nil {
		return nil, err
	}
	r := &Receiver{root: root, aead: aead, files: make(map[uint16]*fileState), total: total, progress: progress}
	fail := func(err error) (*Receiver, error) {
		r.closeFiles()
		return nil, errors.Join(err, r.root.Close())
	}
	sc, err := loadSidecar(root, id)
	if err != nil {
		return fail(err)
	}
	known := map[string]sidecarFile{}
	if sc != nil {
		r.sc.ReceiverID = sc.ReceiverID
		for _, f := range sc.Files {
			known[f.Path] = f
		}
	} else if r.sc.ReceiverID, err = newReceiverID(); err != nil {
		return fail(err)
	}
	r.sc.ManifestID = id
	for _, f := range files {
		if err = root.RejectSymlinkPath(f.Path); err != nil {
			return fail(err)
		}
		state := &fileState{entry: f}
		info, err := root.Lstat(f.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return fail(err)
		default:
			// Adopt only a regular file this receiver created for this manifest.
			k, ok := known[f.Path]
			if !ok || k.Size != f.Size || !info.Mode().IsRegular() {
				return fail(fmt.Errorf("destination already exists: %s", f.Path))
			}
			if info.Size() == f.Size {
				state.done = k.Verified
				if !state.done {
					state.written = partialGap(root, f.Path, f.Size)
				}
			}
		}
		if state.done {
			state.written = f.Size
		}
		r.resumed += state.written
		r.files[uint16(f.Idx)] = state
		r.order = append(r.order, state)
	}
	r.received = r.resumed
	for _, d := range dirs {
		if err = root.MkdirAll(d.Path, 0700); err != nil {
			return fail(err)
		}
	}
	// The sidecar lists every file before any is created, so a crash never
	// leaves a file the next run would refuse as "already exists".
	if err = r.saveSidecar(); err != nil {
		return fail(err)
	}
	for _, f := range r.order {
		if f.entry.Size == 0 && !f.done {
			if err = r.open(f); err != nil {
				return fail(err)
			}
		}
	}
	return r, nil
}

// cleanManifest checks the session and returns its files with paths cleaned
// by receivefs.ValidateEntries, and its empty directories.
func cleanManifest(session Session) ([]FileEntry, []receivefs.Entry, error) {
	if len(session.DataKey) != 32 || session.ChunkSize != multiwire.ChunkSize || session.TotalSize < 0 {
		return nil, nil, errors.New("invalid session parameters")
	}
	entries := make([]receivefs.Entry, 0, len(session.Files)+len(session.EmptyDirs))
	ids := map[int]bool{}
	var total int64
	for _, f := range session.Files {
		if f.Idx < 0 || f.Idx > 65535 || ids[f.Idx] || f.Size < 0 || f.Size > session.TotalSize-total {
			return nil, nil, errors.New("invalid file manifest")
		}
		ids[f.Idx] = true
		total += f.Size
		entries = append(entries, receivefs.Entry{Path: f.Path, Kind: receivefs.KindFile})
	}
	if total != session.TotalSize {
		return nil, nil, errors.New("invalid total size")
	}
	for _, d := range session.EmptyDirs {
		entries = append(entries, receivefs.Entry{Path: d, Kind: receivefs.KindDirectory})
	}
	clean, err := receivefs.ValidateEntries(entries)
	if err != nil {
		return nil, nil, err
	}
	files := make([]FileEntry, len(session.Files))
	for i, f := range session.Files {
		f.Path = clean[i].Path
		files[i] = f
	}
	id := manifestID(files)
	for _, f := range files {
		if strings.EqualFold(f.Path, sidecarName(id)) {
			return nil, nil, fmt.Errorf("file name reserved for the resume state: %s", f.Path)
		}
	}
	return files, clean[len(files):], nil
}

// ReceiverID is this receiver's slot identity, kept across runs (D5).
func (r *Receiver) ReceiverID() string { return r.sc.ReceiverID }

// Resume is what is already on disk, per file in manifest order, for the
// "ready" message: the sender STARTs at the first unverified file's FirstGap.
func (r *Receiver) Resume() []multiwire.FileResume {
	out := make([]multiwire.FileResume, len(r.order))
	for i, f := range r.order {
		out[i] = multiwire.FileResume{Idx: f.entry.Idx, Verified: f.done, FirstGap: f.written}
	}
	return out
}

// Accept decrypts and applies one DATA payload. It returns true only for a
// valid all-end record, i.e. every file arrived and matched its hash.
func (r *Receiver) Accept(payload []byte) (bool, error) {
	if r.ended {
		return false, errors.New("session already ended")
	}
	// Decryption also authenticates: a tampered or foreign payload fails here.
	b, err := crypt.DecryptAEAD(payload, r.aead)
	if err != nil {
		return false, fmt.Errorf("decrypt data: %w", err)
	}
	kind, chunk, fileEnd, err := multiwire.DecodeRecord(b)
	if err != nil {
		return false, err
	}
	switch kind {
	case multiwire.RecordKindChunk:
		return false, r.writeChunk(chunk)
	case multiwire.RecordKindFileEnd:
		return false, r.finishFile(fileEnd)
	default: // multiwire.RecordKindAllEnd
		for _, f := range r.files {
			if !f.done {
				return false, errors.New("incomplete session")
			}
		}
		r.ended = true
		return true, nil
	}
}

// writeChunk writes one chunk at its offset. Chunks must arrive in order from
// the file's resume point: an offset past what is written is a gap and an
// error. An offset before it (a replay, or a sender streaming the file from 0
// to a resumed receiver) is accepted only if the bytes are identical. Chunks
// of a file already verified are ignored: a resumed receiver may be sent them.
func (r *Receiver) writeChunk(c *multiwire.ChunkRecord) error {
	f := r.files[c.FileIdx]
	if f == nil || f.dropped {
		return errors.New("unknown file")
	}
	if f.done {
		return nil
	}
	offset, data := c.Offset, c.Data
	if offset > uint64(f.written) || offset > uint64(f.entry.Size) || uint64(len(data)) > uint64(f.entry.Size)-offset {
		return errors.New("invalid chunk offset or size")
	}
	if err := r.open(f); err != nil {
		return err
	}
	if offset < uint64(f.written) {
		if uint64(len(data)) > uint64(f.written)-offset {
			return errors.New("overlapping chunk")
		}
		previous := make([]byte, len(data))
		if _, err := f.file.ReadAt(previous, int64(offset)); err != nil {
			return err
		}
		if !bytes.Equal(previous, data) {
			// The partial is of other content (e.g. the sender's file changed):
			// drop it so the next run downloads it afresh.
			return errors.Join(errConflict, r.drop(f))
		}
		return nil
	}
	n, err := f.file.WriteAt(data, int64(offset))
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	f.written += int64(n)
	r.received += int64(n)
	if r.progress != nil {
		r.progress(r.received, r.total)
	}
	return nil
}

// finishFile re-hashes the file from disk and compares it with the sender's
// SHA-256. A match marks it verified in the sidecar; a mismatch deletes it
// and drops it from the sidecar, so a corrupt file never looks finished.
func (r *Receiver) finishFile(fe *multiwire.FileEndRecord) error {
	f := r.files[fe.FileIdx]
	if f == nil || f.dropped {
		return errors.New("unknown file")
	}
	if f.done {
		return nil // verified in an earlier run; see writeChunk
	}
	if f.written != f.entry.Size {
		return errors.New("incomplete file")
	}
	// open also covers an empty file and a resumed file with nothing missing.
	if err := r.open(f); err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(f.file, 0, f.entry.Size)); err != nil {
		return err
	}
	if !bytes.Equal(h.Sum(nil), fe.Hash[:]) {
		return errors.Join(ErrHashMismatch, r.drop(f))
	}
	err := f.file.Close()
	f.file = nil
	if err != nil {
		return err
	}
	f.done = true
	return r.saveSidecar()
}

// drop deletes f after bad data and removes it from the sidecar.
func (r *Receiver) drop(f *fileState) error {
	var err error
	if f.file != nil {
		err = f.file.Close()
		f.file = nil
	}
	if e := r.root.Remove(f.entry.Path); e != nil && !errors.Is(e, fs.ErrNotExist) {
		err = errors.Join(err, e)
	}
	r.received -= f.written
	f.written = 0
	f.dropped = true
	return errors.Join(err, r.saveSidecar())
}

// open opens f's final file, creating it and its folders on first use, and
// sizes it to the full length like croc 1-1 does (D7).
func (r *Receiver) open(f *fileState) error {
	if f.file != nil {
		return nil
	}
	if err := r.root.MkdirAll(path.Dir(f.entry.Path), 0700); err != nil {
		return err
	}
	file, err := r.root.OpenFile(f.entry.Path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err == nil && info.Size() != f.entry.Size {
		err = file.Truncate(f.entry.Size)
	}
	if err != nil {
		return errors.Join(err, file.Close())
	}
	f.file = file
	return nil
}

// saveSidecar writes the sidecar with every file not dropped.
//
// It is written when its content changes (start, a file verified or dropped)
// and on Close, not every 8 MiB: the resume point of a partial file is read
// from the file itself (zero chunks), so data progress never changes it.
func (r *Receiver) saveSidecar() error {
	r.sc.Files = r.sc.Files[:0]
	for _, f := range r.order {
		if !f.dropped {
			r.sc.Files = append(r.sc.Files, sidecarFile{Path: f.entry.Path, Size: f.entry.Size, Verified: f.done})
		}
	}
	return saveSidecar(r.root, &r.sc)
}

// finish deletes the sidecar once "done" has been sent: every file is
// verified and there is nothing left to resume.
func (r *Receiver) finish() error {
	err := r.root.Remove(sidecarName(r.sc.ManifestID))
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	r.finished = err == nil
	return err
}

func (r *Receiver) closeFiles() error {
	var result error
	for _, f := range r.order {
		if f.file != nil {
			result = errors.Join(result, f.file.Close())
			f.file = nil
		}
	}
	return result
}

// Close closes the files and the destination root. keepPartial keeps the
// unfinished files and saves the sidecar so the same command resumes (a
// network error, sender-gone, Ctrl+C: D16). Without it, the unfinished files
// and the sidecar are deleted.
func (r *Receiver) Close(keepPartial bool) error {
	if r.root == nil {
		return nil
	}
	result := r.closeFiles()
	switch {
	case keepPartial && !r.finished:
		result = errors.Join(result, r.saveSidecar())
	case !keepPartial:
		for _, f := range r.order {
			if !f.done && !f.dropped {
				if e := r.root.Remove(f.entry.Path); e != nil && !errors.Is(e, fs.ErrNotExist) {
					result = errors.Join(result, e)
				}
			}
		}
		result = errors.Join(result, r.finish())
	}
	result = errors.Join(result, r.root.Close())
	r.root = nil
	return result
}
