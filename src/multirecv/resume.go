// D5, D7, D8: what a receiver keeps between runs so that re-running
// `croc --multi CODE` into the same --out folder continues where it stopped
// (docs/plan-v2.md "Resume mechanics", phan-cong-v2.md §3.5).
//
//   - The sidecar --out/.croc-multi-<manifestID[:16]>.json lists the files this
//     receiver created (so only those are adopted, never an unrelated file with
//     the same name), which of them passed their hash check, and the random
//     receiverID the sender maps to a slot.
//   - Partial files use croc 1-1's format: final path, full size, all-zero
//     chunks = missing. So the resume point of a file is read from disk
//     (utils.MissingChunks), not stored, and both routes share the same files.
package multirecv

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/schollz/croc/v11/src/multiwire"
	"github.com/schollz/croc/v11/src/receivefs"
	"github.com/schollz/croc/v11/src/utils"
)

// sidecar is the JSON receiver state file (D8).
type sidecar struct {
	ReceiverID string        `json:"rid"`      // 32 hex characters (16 random bytes, D5)
	ManifestID string        `json:"manifest"` // hex sha256 of the sorted (path, size) list
	Files      []sidecarFile `json:"files"`
}

type sidecarFile struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Verified bool   `json:"verified"` // complete and its SHA-256 matched
}

// manifestID identifies a set of files by (path, size) only, so a sender that
// restarts with the same files (and a new dataKey) gives the same ID (D8).
// Paths must already be cleaned by receivefs.ValidateEntries. Content changes
// of the same size are caught by the SHA-256 at each unverified file's end.
func manifestID(files []FileEntry) string {
	sorted := append([]FileEntry(nil), files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	h := sha256.New()
	for _, f := range sorted {
		// A cleaned path never contains NUL or newline, so this is unambiguous.
		io.WriteString(h, f.Path+"\x00"+strconv.FormatInt(f.Size, 10)+"\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sidecarName is the sidecar's path relative to --out.
func sidecarName(manifestID string) string { return ".croc-multi-" + manifestID[:16] + ".json" }

// newReceiverID returns 16 random bytes as hex (D5).
func newReceiverID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// loadSidecar reads the sidecar for manifestID. It returns nil, without an
// error, when there is none or it is not a valid sidecar for this manifest:
// then no existing file is adopted and the receiver starts afresh.
func loadSidecar(root *receivefs.Root, id string) (*sidecar, error) {
	f, err := root.Open(sidecarName(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var sc sidecar
	if err = json.NewDecoder(io.LimitReader(f, 64<<20)).Decode(&sc); err != nil {
		return nil, nil
	}
	if rid, e := hex.DecodeString(sc.ReceiverID); e != nil || len(rid) != 16 || sc.ManifestID != id {
		return nil, nil
	}
	return &sc, nil
}

// saveSidecar writes sc atomically (temp file, sync, rename).
func saveSidecar(root *receivefs.Root, sc *sidecar) error {
	b, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	return root.WriteFileAtomic(sidecarName(sc.ManifestID), b, 0600)
}

// partialGap is the resume offset of an adopted, unverified partial file of
// size bytes at rel (already checked: a regular file of exactly that size).
// utils.MissingChunks treats any all-zero chunk as missing; a real zero chunk
// is then downloaded again, which is harmless.
func partialGap(root *receivefs.Root, rel string, size int64) int64 {
	return firstGap(utils.MissingChunks(filepath.Join(root.Name(), filepath.FromSlash(rel)), size, multiwire.ChunkSize), size)
}

// firstGap turns utils.MissingChunks' result ([chunkSize, start, count, ...]
// or empty when nothing is missing) into the first missing offset, rounded
// down to multiwire.ChunkSize. Nothing missing gives size: the file resumes
// at its file-end record, so its hash is still checked.
func firstGap(ranges []int64, size int64) int64 {
	if len(ranges) < 3 {
		return size
	}
	gap := ranges[1] / multiwire.ChunkSize * multiwire.ChunkSize
	return min(max(gap, 0), size)
}

// markVerified records, after croc 1-1 exited 0, that every file of the
// session is complete: croc checked each file's hash itself (D9). It rewrites
// the sidecar rather than reopening a Receiver, which would re-scan every
// file for zero chunks.
func markVerified(outDir string, session Session) error {
	return withSidecar(outDir, session, func(root *receivefs.Root, sc *sidecar, files []FileEntry) error {
		sc.Files = sc.Files[:0]
		for _, f := range files {
			sc.Files = append(sc.Files, sidecarFile{Path: f.Path, Size: f.Size, Verified: true})
		}
		return saveSidecar(root, sc)
	})
}

// removeSidecar deletes the sidecar once "done" has been sent.
func removeSidecar(outDir string, session Session) error {
	return withSidecar(outDir, session, func(root *receivefs.Root, sc *sidecar, _ []FileEntry) error {
		return root.Remove(sidecarName(sc.ManifestID))
	})
}

// withSidecar runs fn on the session's sidecar, which must exist.
func withSidecar(outDir string, session Session, fn func(*receivefs.Root, *sidecar, []FileEntry) error) error {
	files, _, err := cleanManifest(session)
	if err != nil {
		return err
	}
	root, err := receivefs.OpenRoot(outDir)
	if err != nil {
		return err
	}
	defer root.Close()
	sc, err := loadSidecar(root, manifestID(files))
	if err != nil {
		return err
	}
	if sc == nil {
		return errors.New("resume state file is missing")
	}
	return fn(root, sc, files)
}
