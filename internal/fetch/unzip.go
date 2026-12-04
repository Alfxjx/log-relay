package fetch

import "logrelay/internal/archive"

func Unzip(path, destination string, limit int64) error {
	return archive.Unzip(path, destination, limit)
}
