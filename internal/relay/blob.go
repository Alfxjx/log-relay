package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// ErrBlobTooLarge is returned when an uploaded blob exceeds maxBytes.
var ErrBlobTooLarge = errors.New("blob exceeds max allowed size")

// BlobStore abstracts binary file storage so local disk can later be swapped for S3/OSS/R2.
type BlobStore interface {
	Put(ctx context.Context, key string, r io.Reader, maxBytes int64) (size int64, sha256Hex string, err error)
	Open(ctx context.Context, key string) (io.ReadSeekCloser, int64, time.Time, error)
	Delete(ctx context.Context, key string) error
}

// LocalBlobStore stores blobs as flat files in a local directory with atomic writes.
type LocalBlobStore struct {
	dir string
}

func NewLocalBlobStore(dir string) *LocalBlobStore {
	return &LocalBlobStore{dir: dir}
}

func (s *LocalBlobStore) Put(_ context.Context, key string, r io.Reader, maxBytes int64) (int64, string, error) {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return 0, "", err
	}
	temporary := filepath.Join(s.dir, "."+key+".tmp")
	output, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, "", err
	}
	hash := sha256.New()
	limited := &io.LimitedReader{R: r, N: maxBytes + 1}
	n, copyErr := io.Copy(io.MultiWriter(output, hash), limited)
	closeErr := output.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(temporary)
		if copyErr != nil {
			return 0, "", copyErr
		}
		return 0, "", closeErr
	}
	if n > maxBytes {
		_ = os.Remove(temporary)
		return 0, "", ErrBlobTooLarge
	}
	target := filepath.Join(s.dir, key)
	if err := os.Rename(temporary, target); err != nil {
		_ = os.Remove(temporary)
		return 0, "", err
	}
	return n, hex.EncodeToString(hash.Sum(nil)), nil
}

func (s *LocalBlobStore) Open(_ context.Context, key string) (io.ReadSeekCloser, int64, time.Time, error) {
	file, err := os.Open(filepath.Join(s.dir, key))
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, 0, time.Time{}, err
	}
	return file, info.Size(), info.ModTime(), nil
}

func (s *LocalBlobStore) Delete(_ context.Context, key string) error {
	err := os.Remove(filepath.Join(s.dir, key))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
