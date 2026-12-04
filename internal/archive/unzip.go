package archive

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Unzip extracts a zip archive into destination while rejecting path traversal, symlinks, and oversized payloads.
func Unzip(path, destination string, limit int64) error {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer reader.Close()
	if err := os.MkdirAll(destination, 0700); err != nil {
		return err
	}
	var size int64
	for _, file := range reader.File {
		name := filepath.Clean(filepath.FromSlash(file.Name))
		if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) || strings.Contains(file.Name, "\\") {
			return fmt.Errorf("archive contains unsafe path: %s", file.Name)
		}
		if file.FileInfo().Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive contains symlink: %s", file.Name)
		}
		if file.UncompressedSize64 > uint64(limit) || size > limit-int64(file.UncompressedSize64) {
			return fmt.Errorf("archive exceeds extraction limit of %d bytes", limit)
		}
		size += int64(file.UncompressedSize64)
		target := filepath.Join(destination, name)
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0700); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		input, err := file.Open()
		if err != nil {
			return err
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			input.Close()
			return err
		}
		_, err = io.Copy(output, io.LimitReader(input, int64(file.UncompressedSize64)+1))
		if closeErr := output.Close(); err == nil {
			err = closeErr
		}
		input.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
