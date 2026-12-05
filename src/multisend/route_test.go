// V1d: table tests for the route rule (D23, D25), the rate meter and D21's
// file-set proof.
package multisend

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/schollz/croc/v11/src/croc"
	"github.com/schollz/croc/v11/src/multisession"
)

func TestPickMove(t *testing.T) {
	const mb = 1 << 20
	for _, tc := range []struct {
		name   string
		peers  []HubPeer
		x      float64
		direct int
		done   bool
		want   uint16
		ok     bool
	}{
		{"nobody", nil, 100 * mb, 0, false, 0, false},
		{"no x yet", []HubPeer{{2, 1 * mb, 100 * mb}}, 0, 0, false, 0, false},
		// x/(0+2) = 50 MB/s; 10 × 1.5 = 15 < 50, 100 MB left at 10 MB/s = 10 s < 30 s.
		{"too little left", []HubPeer{{2, 10 * mb, 100 * mb}}, 100 * mb, 0, false, 0, false},
		{"slowest moves", []HubPeer{{2, 20 * mb, 2000 * mb}, {3, 10 * mb, 2000 * mb}}, 100 * mb, 0, false, 3, true},
		// x/(1+2) = 33.3; 25 × 1.5 = 37.5: no longer pays while uploading...
		{"balance while uploading", []HubPeer{{2, 25 * mb, 2000 * mb}}, 100 * mb, 1, false, 0, false},
		// ...but x/(1+1) = 50 after the upload: it does.
		{"after upload", []HubPeer{{2, 25 * mb, 2000 * mb}}, 100 * mb, 1, true, 2, true},
		{"unmeasured peer skipped", []HubPeer{{2, 0, 2000 * mb}, {3, 5 * mb, 2000 * mb}}, 100 * mb, 0, false, 3, true},
		{"finished peer skipped", []HubPeer{{2, 5 * mb, 0}}, 100 * mb, 0, false, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, ok := pickMove(tc.peers, tc.x, tc.direct, tc.done)
			if id != tc.want || ok != tc.ok {
				t.Fatalf("pickMove = %d, %v; want %d, %v", id, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestKeepDirect(t *testing.T) {
	for _, tc := range []struct {
		direct, hub float64
		keep        bool
	}{
		{105, 100, true}, {104.9, 100, false}, {0, 100, false}, {1, 0, true},
	} {
		if got := keepDirect(tc.direct, tc.hub); got != tc.keep {
			t.Fatalf("keepDirect(%v, %v) = %v", tc.direct, tc.hub, got)
		}
	}
}

func TestRateMeter(t *testing.T) {
	var m rateMeter
	t0 := time.Unix(1000, 0)
	if _, ok := m.rate(); ok {
		t.Fatal("rate without samples")
	}
	m.add(t0, 0)
	m.add(t0.Add(2*time.Second), 200)
	if _, ok := m.rate(); ok {
		t.Fatal("2 s of a 10 s window is too little")
	}
	for i := 2; i <= 10; i++ {
		m.add(t0.Add(time.Duration(2*i)*time.Second), int64(200*i))
	}
	// Samples every 2 s at 100 B/s, then the rate drops to 0 for 10 s.
	if r, ok := m.rate(); !ok || r != 100 {
		t.Fatalf("rate = %v, %v", r, ok)
	}
	for i := 11; i <= 16; i++ {
		m.add(t0.Add(time.Duration(2*i)*time.Second), 2000)
	}
	if r, ok := m.rate(); !ok || r != 0 {
		t.Fatalf("old samples were not dropped: rate = %v, %v (%d samples)", r, ok, len(m.samples))
	}
}

func TestExclusionPath(t *testing.T) {
	for _, tc := range []struct{ rel, remote, want string }{
		{"share/sub/fifo", "share/sub/", "sub/fifo"},
		{"share/link", "share/", "link"},
		{"fifo", "./", "fifo"},
	} {
		if got := exclusionPath(tc.rel, tc.remote); got != tc.want {
			t.Fatalf("exclusionPath(%q, %q) = %q, want %q", tc.rel, tc.remote, got, tc.want)
		}
	}
}

func TestSameFileSet(t *testing.T) {
	files := []multisession.FileEntry{{Path: "a.txt", Size: 3}, {Path: "d/b.txt", Size: 5}}
	empty := []string{"d/e"}
	infos := func(sizeB int64) []croc.FileInfo {
		return []croc.FileInfo{{Name: "a.txt", FolderRemote: "./", Size: 3}, {Name: "b.txt", FolderRemote: "d/", Size: sizeB}}
	}
	crocEmpty := []croc.FileInfo{{FolderRemote: "d/e/"}}
	if !sameFileSet(files, empty, infos(5), crocEmpty) {
		t.Fatal("same set reported different")
	}
	if sameFileSet(files, empty, infos(6), crocEmpty) {
		t.Fatal("size difference missed")
	}
	if sameFileSet(files, empty, infos(5)[:1], crocEmpty) {
		t.Fatal("missing file missed")
	}
	if sameFileSet(files, empty, infos(5), nil) {
		t.Fatal("missing empty folder missed")
	}
	if sameFileSet(files, empty, infos(5), []croc.FileInfo{{FolderRemote: "x/"}}) {
		t.Fatal("other empty folder missed")
	}
}

// D21 end to end on real files: a plain folder is eligible; a symlink
// argument is not.
func TestDirectEligible(t *testing.T) {
	dir := t.TempDir()
	share := filepath.Join(dir, "share")
	for _, p := range []string{filepath.Join(share, "sub"), filepath.Join(share, "empty")} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(share, "sub", "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := buildManifestFull(t.Context(), []string{share}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if ok, why := directEligible(t.Context(), []string{share}, m); !ok {
		t.Fatalf("plain folder not eligible: %s", why)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(filepath.Join(share, "sub", "a.txt"), link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	m, err = buildManifestFull(t.Context(), []string{link}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := directEligible(t.Context(), []string{link}, m); ok {
		t.Fatal("symlink argument was eligible")
	}
}
