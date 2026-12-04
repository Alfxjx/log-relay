package fetch

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"logrelay/internal/proto"
)

const SyncStateFileName = ".logrelay-sync.json"

type LocalSyncState struct {
	Version   int                            `json:"version"`
	UpdatedAt time.Time                      `json:"updated_at"`
	Files     map[string]proto.SyncFileState `json:"files"`
}

type SyncSummary struct {
	Full      int
	Appended  int
	Unchanged int
	Skipped   int
}

type syncManifest struct {
	SyncVersion    int                            `json:"sync_version"`
	UnchangedCount int                            `json:"unchanged_count"`
	SkippedCount   int                            `json:"skipped_count"`
	SyncEntries    map[string]proto.SyncEntryMeta `json:"sync_entries"`
}

func LoadSyncState(dir string) (LocalSyncState, error) {
	path := filepath.Join(dir, SyncStateFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LocalSyncState{
				Version: proto.SyncProtocolVersion,
				Files:   make(map[string]proto.SyncFileState),
			}, nil
		}
		return LocalSyncState{}, err
	}
	var state LocalSyncState
	if err := json.Unmarshal(data, &state); err != nil {
		return LocalSyncState{}, fmt.Errorf("parse %s: %w", SyncStateFileName, err)
	}
	if state.Version == 0 {
		state.Version = proto.SyncProtocolVersion
	}
	if state.Files == nil {
		state.Files = make(map[string]proto.SyncFileState)
	}
	return state, nil
}

func SaveSyncState(dir string, state LocalSyncState) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if state.Version == 0 {
		state.Version = proto.SyncProtocolVersion
	}
	if state.Files == nil {
		state.Files = make(map[string]proto.SyncFileState)
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(dir, SyncStateFileName)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func BuildSyncParam(dir string) (string, error) {
	state, err := LoadSyncState(dir)
	if err != nil {
		return "", err
	}
	files := make([]proto.SyncFileState, 0, len(state.Files))
	for relPath, entry := range state.Files {
		localPath := filepath.Join(dir, filepath.FromSlash(relPath))
		info, err := os.Stat(localPath)
		if err != nil || info.IsDir() || info.Size() != entry.Size {
			continue
		}
		entry.Path = relPath
		files = append(files, entry)
	}
	return proto.EncodeSyncState(files)
}

func ApplySyncArchive(zipPath, dir string, limit int64) (SyncSummary, error) {
	state, err := LoadSyncState(dir)
	if err != nil {
		return SyncSummary{}, err
	}
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return SyncSummary{}, err
	}
	defer reader.Close()

	if err := os.MkdirAll(dir, 0700); err != nil {
		return SyncSummary{}, err
	}

	var manifest syncManifest
	for _, file := range reader.File {
		if file.Name != "logrelay-manifest.json" {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			return SyncSummary{}, err
		}
		err = json.NewDecoder(io.LimitReader(rc, 4*1024*1024)).Decode(&manifest)
		rc.Close()
		if err != nil {
			return SyncSummary{}, fmt.Errorf("parse logrelay-manifest.json: %w", err)
		}
		break
	}

	summary := SyncSummary{
		Unchanged: manifest.UnchangedCount,
		Skipped:   manifest.SkippedCount,
	}
	var totalSize int64

	for _, file := range reader.File {
		if file.Name == "logrelay-manifest.json" {
			continue
		}
		cleanName := filepath.Clean(filepath.FromSlash(file.Name))
		if filepath.IsAbs(cleanName) || cleanName == ".." || strings.HasPrefix(cleanName, ".."+string(filepath.Separator)) || strings.Contains(file.Name, "\\") {
			return SyncSummary{}, fmt.Errorf("archive contains unsafe path: %s", file.Name)
		}
		if file.FileInfo().Mode()&os.ModeSymlink != 0 {
			return SyncSummary{}, fmt.Errorf("archive contains symlink: %s", file.Name)
		}
		if file.UncompressedSize64 > uint64(limit) || totalSize > limit-int64(file.UncompressedSize64) {
			return SyncSummary{}, fmt.Errorf("archive exceeds extraction limit of %d bytes", limit)
		}
		totalSize += int64(file.UncompressedSize64)

		target := filepath.Join(dir, cleanName)
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0700); err != nil {
				return SyncSummary{}, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return SyncSummary{}, err
		}

		meta, hasMeta := manifest.SyncEntries[file.Name]
		if hasMeta && meta.Mode == "append" {
			if err := applyAppendEntry(file, target, meta); err != nil {
				return SyncSummary{}, err
			}
			size, hash, err := proto.ComputeFileAnchorHash(target)
			if err != nil {
				return SyncSummary{}, err
			}
			state.Files[file.Name] = proto.SyncFileState{
				Path:        file.Name,
				Size:        size,
				ModTimeUnix: meta.ModTimeUnix,
				AnchorHash:  hash,
			}
			summary.Appended++
			continue
		}

		if err := applyFullEntry(file, target, meta.ModTimeUnix); err != nil {
			return SyncSummary{}, err
		}
		mtime := meta.ModTimeUnix
		if mtime == 0 && !file.Modified.IsZero() {
			mtime = file.Modified.Unix()
		}
		size, hash, err := proto.ComputeFileAnchorHash(target)
		if err != nil {
			return SyncSummary{}, err
		}
		state.Files[file.Name] = proto.SyncFileState{
			Path:        file.Name,
			Size:        size,
			ModTimeUnix: mtime,
			AnchorHash:  hash,
		}
		summary.Full++
	}

	state.UpdatedAt = time.Now().UTC()
	if err := SaveSyncState(dir, state); err != nil {
		return SyncSummary{}, err
	}
	return summary, nil
}

func applyAppendEntry(file *zip.File, target string, meta proto.SyncEntryMeta) error {
	info, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("append target %s: %w", file.Name, err)
	}
	if info.Size() != meta.Offset {
		return fmt.Errorf("append target %s size mismatch: local=%d, expected=%d", file.Name, info.Size(), meta.Offset)
	}
	input, err := file.Open()
	if err != nil {
		return err
	}
	defer input.Close()

	output, err := os.OpenFile(target, os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := output.Seek(meta.Offset, io.SeekStart); err != nil {
		output.Close()
		return err
	}
	_, copyErr := io.Copy(output, io.LimitReader(input, int64(file.UncompressedSize64)+1))
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if meta.ModTimeUnix > 0 {
		t := time.Unix(meta.ModTimeUnix, 0)
		_ = os.Chtimes(target, t, t)
	}
	return nil
}

func applyFullEntry(file *zip.File, target string, mtimeUnix int64) error {
	input, err := file.Open()
	if err != nil {
		return err
	}
	defer input.Close()

	part := target + ".part"
	output, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, io.LimitReader(input, int64(file.UncompressedSize64)+1))
	closeErr := output.Close()
	if copyErr != nil {
		_ = os.Remove(part)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(part)
		return closeErr
	}
	if err := os.Rename(part, target); err != nil {
		_ = os.Remove(part)
		return err
	}
	if mtimeUnix == 0 && !file.Modified.IsZero() {
		mtimeUnix = file.Modified.Unix()
	}
	if mtimeUnix > 0 {
		t := time.Unix(mtimeUnix, 0)
		_ = os.Chtimes(target, t, t)
	}
	return nil
}
