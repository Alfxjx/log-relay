package proto

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
)

const (
	SyncProtocolVersion = 1
	SyncSampleBytes     = 4096
	MaxSyncPayloadBytes = 48 * 1024
	maxSyncDecodedBytes = 4 * 1024 * 1024
)

type SyncFileState struct {
	Path        string `json:"p"`
	Size        int64  `json:"s"`
	ModTimeUnix int64  `json:"m"`
	AnchorHash  string `json:"h,omitempty"`
}

type SyncEntryMeta struct {
	Mode        string `json:"mode"`
	Offset      int64  `json:"offset,omitempty"`
	ModTimeUnix int64  `json:"mtime,omitempty"`
}

// ComputeAnchorHash hashes the first and last SyncSampleBytes of r[:size] to detect in-place overwrites or rotation.
func ComputeAnchorHash(r io.ReaderAt, size int64) (string, error) {
	if size <= 0 {
		return "", nil
	}
	headLen := size
	if headLen > SyncSampleBytes {
		headLen = SyncSampleBytes
	}
	head := make([]byte, headLen)
	if _, err := io.ReadFull(io.NewSectionReader(r, 0, headLen), head); err != nil {
		return "", err
	}

	tailOffset := size - SyncSampleBytes
	if tailOffset < 0 {
		tailOffset = 0
	}
	tailLen := size - tailOffset
	tail := make([]byte, tailLen)
	if _, err := io.ReadFull(io.NewSectionReader(r, tailOffset, tailLen), tail); err != nil {
		return "", err
	}

	sum := sha256.New()
	_, _ = sum.Write(head)
	_, _ = sum.Write(tail)
	return hex.EncodeToString(sum.Sum(nil))[:16], nil
}

// ComputeFileAnchorHash opens path, stats its size, and computes its anchor hash.
func ComputeFileAnchorHash(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, "", err
	}
	size := info.Size()
	hash, err := ComputeAnchorHash(f, size)
	if err != nil {
		return 0, "", err
	}
	return size, hash, nil
}

func encodeSyncSlice(files []SyncFileState) (string, error) {
	if files == nil {
		files = []SyncFileState{}
	}
	raw, err := json.Marshal(files)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err := gw.Write(raw); err != nil {
		gw.Close()
		return "", err
	}
	if err := gw.Close(); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// EncodeSyncState serializes, gzips, and base64-encodes file states, trimming smallest files if needed to stay under MaxSyncPayloadBytes.
func EncodeSyncState(files []SyncFileState) (string, error) {
	encoded, err := encodeSyncSlice(files)
	if err != nil {
		return "", err
	}
	if len(encoded) <= MaxSyncPayloadBytes {
		return encoded, nil
	}

	sorted := make([]SyncFileState, len(files))
	copy(sorted, files)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Size != sorted[j].Size {
			return sorted[i].Size > sorted[j].Size
		}
		return sorted[i].Path < sorted[j].Path
	})

	low, high := 0, len(sorted)
	best := ""
	for low <= high {
		mid := low + (high-low)/2
		candidate, err := encodeSyncSlice(sorted[:mid])
		if err != nil {
			return "", err
		}
		if len(candidate) <= MaxSyncPayloadBytes {
			best = candidate
			low = mid + 1
		} else {
			high = mid - 1
		}
	}
	return best, nil
}

// DecodeSyncState reverses EncodeSyncState into a slice of SyncFileState.
func DecodeSyncState(encoded string) ([]SyncFileState, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer gr.Close()

	data, err := io.ReadAll(io.LimitReader(gr, maxSyncDecodedBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSyncDecodedBytes {
		return nil, errors.New("sync state exceeds maximum decompressed size")
	}
	var files []SyncFileState
	if err := json.Unmarshal(data, &files); err != nil {
		return nil, err
	}
	return files, nil
}
