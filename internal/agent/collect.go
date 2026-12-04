package agent

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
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

type Params struct {
	Since   string   `json:"since"`
	Paths   []string `json:"paths"`
	Include []string `json:"include"`
	SyncGZ  string   `json:"sync_gz,omitempty"`
}

type Collection struct {
	Meta     Metadata
	SHA256   string
	Size     int64
	FilePath string
}

type Metadata struct {
	CollectedAt    time.Time                      `json:"collected_at"`
	WindowSince    string                         `json:"window_since"`
	Roots          []string                       `json:"roots"`
	FilesCount     int                            `json:"files_count"`
	SkippedCount   int                            `json:"skipped_count"`
	SyncVersion    int                            `json:"sync_version,omitempty"`
	UnchangedCount int                            `json:"unchanged_count,omitempty"`
	AppendedCount  int                            `json:"appended_count,omitempty"`
	SyncEntries    map[string]proto.SyncEntryMeta `json:"sync_entries,omitempty"`
}

func Collect(params Params, cfg Config, taskID string, now time.Time) (Collection, error) {
	if params.Since == "" {
		params.Since = "72h"
	}
	window, err := time.ParseDuration(params.Since)
	if err != nil || window < 0 {
		return Collection{}, fmt.Errorf("invalid since: %s", params.Since)
	}
	roots, err := SelectPaths(cfg, params.Paths)
	if err != nil {
		return Collection{}, err
	}
	if len(params.Include) == 0 {
		params.Include = []string{"*.log", "*.txt"}
	}
	var knownFiles map[string]proto.SyncFileState
	syncMode := params.SyncGZ != ""
	metadata := Metadata{CollectedAt: now.UTC(), WindowSince: params.Since}
	if syncMode {
		decoded, err := proto.DecodeSyncState(params.SyncGZ)
		if err != nil {
			return Collection{}, fmt.Errorf("invalid sync_gz: %w", err)
		}
		knownFiles = make(map[string]proto.SyncFileState, len(decoded))
		for _, item := range decoded {
			knownFiles[item.Path] = item
		}
		metadata.SyncVersion = proto.SyncProtocolVersion
		metadata.SyncEntries = make(map[string]proto.SyncEntryMeta)
	}
	if err := os.MkdirAll(cfg.WorkDir, 0700); err != nil {
		return Collection{}, err
	}
	zipPath := filepath.Join(cfg.WorkDir, taskID+".zip")
	file, err := os.OpenFile(zipPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Collection{}, err
	}
	hash := sha256.New()
	writer := zip.NewWriter(io.MultiWriter(file, hash))
	for _, selected := range roots {
		root, alias := selected.Path, selected.Alias
		rootInfo, err := os.Stat(root)
		if err != nil {
			return Collection{}, err
		}
		if rootInfo.Mode()&os.ModeSymlink != 0 {
			return Collection{}, fmt.Errorf("allowed root cannot be a symlink: %s", root)
		}
		metadata.Roots = append(metadata.Roots, alias)
		err = filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
			if walkErr != nil {
				metadata.SkippedCount++
				return nil
			}
			if info.IsDir() {
				if info.Mode()&os.ModeSymlink != 0 {
					return filepath.SkipDir
				}
				return nil
			}
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil {
				metadata.SkippedCount++
				return nil
			}
			lexical, err := filepath.Rel(root, path)
			relative, resolvedErr := filepath.Rel(root, resolved)
			if err != nil || resolvedErr != nil || lexical == ".." || strings.HasPrefix(lexical, ".."+string(filepath.Separator)) || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
				return fmt.Errorf("file escapes allowed root: %s", path)
			}
			if info.ModTime().Before(now.Add(-window)) || info.Size() > cfg.MaxFileMB*1024*1024 {
				return nil
			}
			if !included(info.Name(), params.Include) {
				return nil
			}
			name := filepath.ToSlash(filepath.Join(alias, relative))
			remoteSize := info.Size()
			remoteMtime := info.ModTime().Unix()

			var input *os.File
			if syncMode {
				if known, ok := knownFiles[name]; ok {
					if remoteSize == known.Size && remoteMtime == known.ModTimeUnix {
						metadata.UnchangedCount++
						return nil
					}
					if known.Size > 0 && remoteSize > known.Size && known.AnchorHash != "" {
						opened, err := os.Open(resolved)
						if err != nil {
							metadata.SkippedCount++
							return nil
						}
						anchor, anchorErr := proto.ComputeAnchorHash(opened, known.Size)
						if anchorErr == nil && anchor == known.AnchorHash {
							if _, seekErr := opened.Seek(known.Size, io.SeekStart); seekErr == nil {
								entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: info.ModTime()})
								if err == nil {
									_, err = io.Copy(entry, io.LimitReader(opened, remoteSize-known.Size))
								}
								closeErr := opened.Close()
								if err != nil {
									return err
								}
								if closeErr != nil {
									metadata.SkippedCount++
									return nil
								}
								metadata.SyncEntries[name] = proto.SyncEntryMeta{
									Mode:        "append",
									Offset:      known.Size,
									ModTimeUnix: remoteMtime,
								}
								metadata.FilesCount++
								metadata.AppendedCount++
								return nil
							}
						}
						if _, seekErr := opened.Seek(0, io.SeekStart); seekErr != nil {
							opened.Close()
							metadata.SkippedCount++
							return nil
						}
						input = opened
					}
				}
			}

			if input == nil {
				opened, err := os.Open(resolved)
				if err != nil {
					metadata.SkippedCount++
					return nil
				}
				input = opened
			}
			entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: info.ModTime()})
			if err == nil {
				if syncMode {
					_, err = io.Copy(entry, io.LimitReader(input, remoteSize))
				} else {
					_, err = io.Copy(entry, input)
				}
			}
			closeErr := input.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				metadata.SkippedCount++
				return nil
			}
			if syncMode {
				metadata.SyncEntries[name] = proto.SyncEntryMeta{
					Mode:        "full",
					ModTimeUnix: remoteMtime,
				}
			}
			metadata.FilesCount++
			return nil
		})
		if err != nil {
			file.Close()
			os.Remove(zipPath)
			return Collection{}, err
		}
	}
	if metadata.FilesCount == 0 && !(syncMode && metadata.UnchangedCount > 0) {
		writer.Close()
		file.Close()
		os.Remove(zipPath)
		return Collection{}, errors.New("no files matched the requested collection")
	}
	manifest, _ := json.MarshalIndent(metadata, "", "  ")
	entry, err := writer.Create("logrelay-manifest.json")
	if err == nil {
		_, err = entry.Write(manifest)
	}
	if closeErr := writer.Close(); err == nil {
		err = closeErr
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(zipPath)
		return Collection{}, err
	}
	info, err := os.Stat(zipPath)
	if err != nil {
		return Collection{}, err
	}
	if info.Size() > cfg.MaxUploadMB*1024*1024 {
		os.Remove(zipPath)
		return Collection{}, fmt.Errorf("archive exceeds maximum upload size of %d MB", cfg.MaxUploadMB)
	}
	return Collection{Meta: metadata, FilePath: zipPath, Size: info.Size(), SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func included(name string, patterns []string) bool {
	for _, pattern := range patterns {
		match, err := filepath.Match(pattern, name)
		if err == nil && match {
			return true
		}
	}
	return false
}
