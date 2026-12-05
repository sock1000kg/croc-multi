package multisend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/schollz/croc/v11/src/croc"
	"github.com/schollz/croc/v11/src/multisession"
)

// maxFiles is the most files one session can carry: a DATA record stores the
// file index as a u16, so Idx must stay within 0..65535.
const maxFiles = 65536

// buildManifest expands the files and folders given on the command line into
// the manifest the receivers get, plus the local path of every entry.
//
// sources[i] is the file on disk for files[i], and files[i].Idx == i, because
// StreamFiles uses the position in sources as the fileIdx of each record.
//
// The folder walk itself is croc's own (the one 1-1 `croc send` uses), so a
// folder arrives with the same layout as in 1-1 mode. On top of it this adds
// the checks multi-send needs: only regular files, no two entries with the
// same path, and at most maxFiles files. Skipped entries are reported on warn.
func buildManifest(ctx context.Context, paths []string, warn io.Writer) (files []multisession.FileEntry, sources []string, emptyDirs []string, total int64, err error) {
	m, err := buildManifestFull(ctx, paths, warn)
	return m.files, m.sources, m.emptyDirs, m.total, err
}

// manifest is buildManifest's result plus exclusions (D10): the path of
// every skipped entry relative to the folder argument it was found in
// ("sub/fifo" for share/sub/fifo), or its name for a skipped argument, the
// form croc's --exclude-file takes.
type manifest struct {
	files      []multisession.FileEntry
	sources    []string
	emptyDirs  []string
	total      int64
	exclusions []string
}

func buildManifestFull(ctx context.Context, paths []string, warn io.Writer) (m manifest, err error) {
	var files []multisession.FileEntry
	var sources, emptyDirs, exclusions []string
	var total int64
	// zipfolder=false: send the tree as it is (no temp zip file).
	// ignoreGit=false, no exclusions: multi-send has no such flags yet.
	infos, emptyFolders, _, err := croc.GetFilesInfoContext(ctx, paths, false, false, nil)
	if err != nil {
		return m, err
	}

	seen := map[string]bool{} // manifest paths so far, to catch duplicates
	for _, fi := range infos {
		// FolderRemote is the folder relative to what the user gave, always
		// with "/" and a trailing "/" ("./" for a file given directly), so
		// path (not filepath) builds the manifest path on every OS.
		rel := path.Join(fi.FolderRemote, fi.Name)
		src := filepath.Join(fi.FolderSource, fi.Name)

		size, ok := regularSize(fi, src)
		if !ok {
			// Symlinks inside a folder, sockets, devices...: StreamFiles
			// could not send them as plain bytes (a symlink's Lstat size is
			// the length of the link, not of its target). Skip, don't fail
			// the whole send over one odd entry.
			fmt.Fprintf(warn, "skipped (not a regular file): %s\n", src)
			exclusions = append(exclusions, exclusionPath(rel, fi.FolderRemote))
			continue
		}

		// Two inputs can map to the same path, e.g. `a/x.txt b/x.txt` both
		// become "x.txt". The receiver would reject the manifest only after
		// PAKE; fail here, before connecting.
		if seen[rel] {
			return m, fmt.Errorf("two files would be saved as %q; send them from different folders", rel)
		}
		seen[rel] = true

		files = append(files, multisession.FileEntry{Idx: len(files), Path: rel, Size: size})
		sources = append(sources, src)
		total += size
	}

	// Checked after the expansion: one folder can hold far more files than
	// there were arguments.
	if len(files) > maxFiles {
		return m, fmt.Errorf("too many files: %d (max %d)", len(files), maxFiles)
	}

	for _, ef := range emptyFolders {
		// "photos/empty/" -> "photos/empty"; the receiver creates it.
		emptyDirs = append(emptyDirs, path.Clean(ef.FolderRemote))
	}

	if len(files) == 0 && len(emptyDirs) == 0 {
		return m, errors.New("nothing to send")
	}
	return manifest{files, sources, emptyDirs, total, exclusions}, nil
}

// regularSize returns the number of bytes StreamFiles will read from src, and
// false if the entry cannot be sent as a plain file.
//
// croc's walk uses Lstat, so a symlink shows up with ModeSymlink. A symlink
// the user named directly on the command line (FolderRemote "./") is followed,
// as before folders were supported: it is sent as the file it points to,
// under the link's name. A symlink found inside a folder is skipped, so a walk
// can never escape the folder or loop.
func regularSize(fi croc.FileInfo, src string) (int64, bool) {
	if fi.Mode.IsRegular() {
		return fi.Size, true
	}
	if fi.Mode&os.ModeSymlink != 0 && fi.FolderRemote == "./" {
		if st, err := os.Stat(src); err == nil && st.Mode().IsRegular() {
			return st.Size(), true
		}
	}
	return 0, false
}

// exclusionPath turns a manifest path into croc's --exclude-file form:
// relative to the folder argument ("share/sub/fifo" -> "sub/fifo"), or the
// name itself for an entry given on the command line (FolderRemote "./").
func exclusionPath(rel, folderRemote string) string {
	if folderRemote == "./" {
		return rel
	}
	if _, after, ok := strings.Cut(rel, "/"); ok {
		return after
	}
	return rel
}

// maxExcludeArg keeps the child's --exclude-file value under the Windows
// command-line limit (D21 (3)).
const maxExcludeArg = 30000

// directEligible reports whether this send may use croc 1-1 (D21): the croc
// child, walking paths with exclusions itself, must see exactly the
// manifest. It returns why not otherwise.
func directEligible(ctx context.Context, paths []string, m manifest) (bool, string) {
	for _, p := range paths {
		if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return false, "an argument is a symlink: " + p
		}
	}
	for _, e := range m.exclusions {
		if strings.Contains(e, ",") || strings.TrimSpace(e) != e {
			return false, fmt.Sprintf("a skipped path has a comma or edge spaces: %q", e)
		}
	}
	if len(strings.Join(m.exclusions, ",")) >= maxExcludeArg {
		return false, "too many skipped paths for croc --exclude-file"
	}
	infos, empty, _, err := croc.GetFilesInfoWithExactExclusionsContext(ctx, paths, false, false, nil, m.exclusions)
	if err != nil {
		return false, "croc cannot list the files: " + err.Error()
	}
	if !sameFileSet(m.files, m.emptyDirs, infos, empty) {
		return false, "croc 1-1 would see a different set of files"
	}
	return true, ""
}

// sameFileSet (D21 (4)) compares the manifest with what croc's own walk
// returns: the same (path, size) set and the same empty folders.
func sameFileSet(files []multisession.FileEntry, emptyDirs []string, crocInfos, crocEmpty []croc.FileInfo) bool {
	if len(files) != len(crocInfos) || len(emptyDirs) != len(crocEmpty) {
		return false
	}
	want := make(map[string]int64, len(files))
	for _, f := range files {
		want[f.Path] = f.Size
	}
	for _, fi := range crocInfos {
		size, ok := want[path.Join(fi.FolderRemote, fi.Name)]
		if !ok || size != fi.Size {
			return false
		}
	}
	dirs := make(map[string]bool, len(emptyDirs))
	for _, d := range emptyDirs {
		dirs[d] = true
	}
	for _, ef := range crocEmpty {
		if !dirs[path.Clean(ef.FolderRemote)] {
			return false
		}
	}
	return true
}
