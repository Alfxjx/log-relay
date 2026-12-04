package proto

import (
	"bytes"
	"fmt"
	"testing"
)

func TestComputeAnchorHash(t *testing.T) {
	if h, err := ComputeAnchorHash(bytes.NewReader(nil), 0); err != nil || h != "" {
		t.Fatalf("empty file: got (%q, %v), want (\"\", nil)", h, err)
	}

	small := []byte("hello world")
	hSmall, err := ComputeAnchorHash(bytes.NewReader(small), int64(len(small)))
	if err != nil || len(hSmall) != 16 {
		t.Fatalf("small file: got (%q, %v)", hSmall, err)
	}

	large := bytes.Repeat([]byte("A"), 16*1024)
	hLarge, err := ComputeAnchorHash(bytes.NewReader(large), int64(len(large)))
	if err != nil || len(hLarge) != 16 {
		t.Fatalf("large file: got (%q, %v)", hLarge, err)
	}

	headMut := append([]byte(nil), large...)
	headMut[100] = 'B'
	hHeadMut, err := ComputeAnchorHash(bytes.NewReader(headMut), int64(len(headMut)))
	if err != nil {
		t.Fatal(err)
	}
	if hHeadMut == hLarge {
		t.Fatal("head mutation did not change anchor hash")
	}

	tailMut := append([]byte(nil), large...)
	tailMut[len(tailMut)-100] = 'C'
	hTailMut, err := ComputeAnchorHash(bytes.NewReader(tailMut), int64(len(tailMut)))
	if err != nil {
		t.Fatal(err)
	}
	if hTailMut == hLarge {
		t.Fatal("tail mutation did not change anchor hash")
	}

	midMut := append([]byte(nil), large...)
	midMut[8192] = 'D'
	hMidMut, err := ComputeAnchorHash(bytes.NewReader(midMut), int64(len(midMut)))
	if err != nil {
		t.Fatal(err)
	}
	if hMidMut != hLarge {
		t.Fatal("middle mutation unexpectedly changed anchor hash")
	}
}

func TestEncodeDecodeSyncStateRoundtrip(t *testing.T) {
	emptyEncoded, err := EncodeSyncState(nil)
	if err != nil {
		t.Fatal(err)
	}
	emptyDecoded, err := DecodeSyncState(emptyEncoded)
	if err != nil || len(emptyDecoded) != 0 {
		t.Fatalf("empty roundtrip: got (%+v, %v)", emptyDecoded, err)
	}

	input := []SyncFileState{
		{Path: "Log/a.log", Size: 1234, ModTimeUnix: 1700000000, AnchorHash: "0123456789abcdef"},
		{Path: "Log/b.txt", Size: 0, ModTimeUnix: 1700000001},
	}
	encoded, err := EncodeSyncState(input)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeSyncState(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded) != len(input) || decoded[0] != input[0] || decoded[1] != input[1] {
		t.Fatalf("roundtrip mismatch: got %+v, want %+v", decoded, input)
	}
}

func TestEncodeSyncStateTrimsSmallestWhenOversized(t *testing.T) {
	var files []SyncFileState
	for i := 0; i < 3000; i++ {
		files = append(files, SyncFileState{
			Path:        fmt.Sprintf("Log/subdir-%02d/file-%04d-with-long-name.jsonl", i%50, i),
			Size:        int64(i + 1),
			ModTimeUnix: 1700000000 + int64(i),
			AnchorHash:  fmt.Sprintf("%016x", i),
		})
	}
	encoded, err := EncodeSyncState(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > MaxSyncPayloadBytes {
		t.Fatalf("encoded length %d exceeds MaxSyncPayloadBytes %d", len(encoded), MaxSyncPayloadBytes)
	}
	decoded, err := DecodeSyncState(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded) == 0 || len(decoded) >= len(files) {
		t.Fatalf("expected partial trimmed list, got %d of %d", len(decoded), len(files))
	}
	if decoded[0].Size != 3000 {
		t.Fatalf("expected largest file (size 3000) to be preserved first, got size %d", decoded[0].Size)
	}
}
