package agent

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"logrelay/internal/proto"
)

func TestCollectFiltersAndLimits(t *testing.T) {
	root := t.TempDir()
	work := t.TempDir()
	now := time.Now()
	if err := os.WriteFile(filepath.Join(root, "upload.log"), []byte("written"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "state.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(root, "old.log")
	if err := os.WriteFile(old, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	past := now.Add(-100 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	cfg := Config{AllowPaths: []string{root}, WorkDir: work, MaxFileMB: 1, MaxUploadMB: 1}
	result, err := Collect(Params{Since: "72h"}, cfg, "task-1", now)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(result.FilePath)
	reader, err := zip.OpenReader(result.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if len(reader.File) != 2 || reader.File[0].Name != filepath.Base(root)+"/upload.log" || reader.File[1].Name != "logrelay-manifest.json" {
		t.Fatalf("unexpected files: %+v", reader.File)
	}
}

func TestSelectPathsRejectsAbsoluteAndEscapes(t *testing.T) {
	root := t.TempDir()
	cfg := Config{AllowPaths: []string{root}}
	for _, path := range []string{root, "../secret", "/absolute"} {
		if _, err := SelectPaths(cfg, []string{path}); err == nil {
			t.Fatalf("accepted path %s", path)
		}
	}
}

func TestCollectSyncIncremental(t *testing.T) {
	root := t.TempDir()
	work := t.TempDir()
	alias := filepath.Base(root)
	now := time.Now().Truncate(time.Second)

	unchangedPath := filepath.Join(root, "unchanged.log")
	appendPath := filepath.Join(root, "append.log")
	rotatedPath := filepath.Join(root, "rotated.log")

	if err := os.WriteFile(unchangedPath, []byte("stable-content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(appendPath, []byte("line-1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rotatedPath, []byte("original-data"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{unchangedPath, appendPath, rotatedPath} {
		if err := os.Chtimes(p, now, now); err != nil {
			t.Fatal(err)
		}
	}

	cfg := Config{AllowPaths: []string{root}, WorkDir: work, MaxFileMB: 10, MaxUploadMB: 10}
	emptySync, err := proto.EncodeSyncState(nil)
	if err != nil {
		t.Fatal(err)
	}

	// Round 1: initial full sync
	r1, err := Collect(Params{Since: "72h", SyncGZ: emptySync}, cfg, "sync-1", now)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(r1.FilePath)
	if r1.Meta.FilesCount != 3 || r1.Meta.UnchangedCount != 0 || r1.Meta.AppendedCount != 0 {
		t.Fatalf("round 1 meta mismatch: %+v", r1.Meta)
	}
	for _, rel := range []string{alias + "/unchanged.log", alias + "/append.log", alias + "/rotated.log"} {
		if r1.Meta.SyncEntries[rel].Mode != "full" {
			t.Fatalf("expected full mode for %s, got %+v", rel, r1.Meta.SyncEntries[rel])
		}
	}

	// Build known state from round 1
	var known []proto.SyncFileState
	for _, item := range []struct {
		rel  string
		full string
	}{
		{alias + "/unchanged.log", unchangedPath},
		{alias + "/append.log", appendPath},
		{alias + "/rotated.log", rotatedPath},
	} {
		sz, h, err := proto.ComputeFileAnchorHash(item.full)
		if err != nil {
			t.Fatal(err)
		}
		known = append(known, proto.SyncFileState{
			Path:        item.rel,
			Size:        sz,
			ModTimeUnix: now.Unix(),
			AnchorHash:  h,
		})
	}
	sync2, err := proto.EncodeSyncState(known)
	if err != nil {
		t.Fatal(err)
	}

	// Mutate files for round 2
	t2 := now.Add(10 * time.Second)
	fAppend, err := os.OpenFile(appendPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fAppend.WriteString("line-2\n"); err != nil {
		fAppend.Close()
		t.Fatal(err)
	}
	fAppend.Close()
	_ = os.Chtimes(appendPath, t2, t2)

	if err := os.WriteFile(rotatedPath, []byte("replaced-content-longer"), 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(rotatedPath, t2, t2)

	addedPath := filepath.Join(root, "added.log")
	if err := os.WriteFile(addedPath, []byte("brand-new"), 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(addedPath, t2, t2)

	// Round 2: unchanged skipped, append delta, rotated full, added full
	r2, err := Collect(Params{Since: "72h", SyncGZ: sync2}, cfg, "sync-2", t2)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(r2.FilePath)
	if r2.Meta.UnchangedCount != 1 || r2.Meta.AppendedCount != 1 || r2.Meta.FilesCount != 3 {
		t.Fatalf("round 2 meta mismatch: %+v", r2.Meta)
	}
	appendEntry := r2.Meta.SyncEntries[alias+"/append.log"]
	if appendEntry.Mode != "append" || appendEntry.Offset != int64(len("line-1\n")) {
		t.Fatalf("unexpected append entry: %+v", appendEntry)
	}
	if r2.Meta.SyncEntries[alias+"/rotated.log"].Mode != "full" || r2.Meta.SyncEntries[alias+"/added.log"].Mode != "full" {
		t.Fatalf("unexpected modes in round 2: %+v", r2.Meta.SyncEntries)
	}

	zr, err := zip.OpenReader(r2.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, zf := range zr.File {
		if zf.Name == alias+"/append.log" {
			rc, err := zf.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(rc)
			rc.Close()
			if !bytes.Equal(data, []byte("line-2\n")) {
				t.Fatalf("append zip content=%q, want %q", data, "line-2\n")
			}
		}
	}

	// Round 3: all unchanged -> manifest-only zip
	var known3 []proto.SyncFileState
	for _, item := range []struct {
		rel  string
		full string
		mt   time.Time
	}{
		{alias + "/unchanged.log", unchangedPath, now},
		{alias + "/append.log", appendPath, t2},
		{alias + "/rotated.log", rotatedPath, t2},
		{alias + "/added.log", addedPath, t2},
	} {
		sz, h, err := proto.ComputeFileAnchorHash(item.full)
		if err != nil {
			t.Fatal(err)
		}
		known3 = append(known3, proto.SyncFileState{
			Path:        item.rel,
			Size:        sz,
			ModTimeUnix: item.mt.Unix(),
			AnchorHash:  h,
		})
	}
	sync3, err := proto.EncodeSyncState(known3)
	if err != nil {
		t.Fatal(err)
	}
	r3, err := Collect(Params{Since: "72h", SyncGZ: sync3}, cfg, "sync-3", t2)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(r3.FilePath)
	if r3.Meta.FilesCount != 0 || r3.Meta.UnchangedCount != 4 {
		t.Fatalf("round 3 meta mismatch: %+v", r3.Meta)
	}
}
