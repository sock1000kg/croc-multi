// RecordIndex: the one place that maps a file position to a record number in
// the DATA stream (phan-cong-v2.md §3.1). The sender uses it to START a
// resuming receiver, and tests check it against the real StreamFiles output.
package multiwire

import "fmt"

// RecordIndex returns the position (0-based, counted over the whole DATA
// stream) of the record that carries byte offset of file fileIdx.
// offset must be a multiple of ChunkSize, or equal to sizes[fileIdx]
// (= that file's file-end record).
//
// The stream layout it assumes: file j is ceil(size_j / ChunkSize) chunk
// records followed by one file-end record (an empty file is only its
// file-end); one all-end record follows the last file. That holds only
// because the sender cuts every chunk but a file's last at exactly ChunkSize.
//
// fileIdx == len(sizes) with offset 0 is the all-end record.
func RecordIndex(sizes []int64, fileIdx int, offset int64) (uint64, error) {
	if fileIdx < 0 || fileIdx > len(sizes) {
		return 0, fmt.Errorf("record index: file %d out of range (%d files)", fileIdx, len(sizes))
	}
	var k uint64
	for j := range fileIdx {
		if sizes[j] < 0 {
			return 0, fmt.Errorf("record index: file %d has negative size", j)
		}
		k += chunks(sizes[j]) + 1
	}
	if fileIdx == len(sizes) {
		if offset != 0 {
			return 0, fmt.Errorf("record index: offset %d after the last file", offset)
		}
		return k, nil
	}
	size := sizes[fileIdx]
	switch {
	case offset == size:
		return k + chunks(size), nil // the file-end record
	case offset < 0 || offset > size || offset%ChunkSize != 0:
		return 0, fmt.Errorf("record index: offset %d of file %d (size %d) is not a chunk start", offset, fileIdx, size)
	}
	return k + uint64(offset/ChunkSize), nil
}

// chunks is how many chunk records a file of size bytes takes.
func chunks(size int64) uint64 { return uint64((size + ChunkSize - 1) / ChunkSize) }
