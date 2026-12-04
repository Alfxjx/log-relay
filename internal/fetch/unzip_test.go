package fetch

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestUnzipAndRejectTraversal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "good.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	entry, _ := writer.Create("logs/upload.log")
	_, _ = entry.Write([]byte("written"))
	_ = writer.Close()
	_ = file.Close()
	if err := Unzip(path, filepath.Join(dir, "out"), 100); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "out", "logs", "upload.log"))
	if err != nil || string(data) != "written" {
		t.Fatal("content mismatch")
	}
	file, _ = os.Create(filepath.Join(dir, "bad.zip"))
	writer = zip.NewWriter(file)
	_, _ = writer.Create("../escape")
	_ = writer.Close()
	_ = file.Close()
	if err := Unzip(filepath.Join(dir, "bad.zip"), filepath.Join(dir, "bad"), 100); err == nil {
		t.Fatal("accepted unsafe archive")
	}
}

func TestReadToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("1111111111111111111111111111111111111111111111111111111111111111\n"), 0600); err != nil {
		t.Fatal(err)
	}
	token, err := ReadToken(path)
	if err != nil || len(token) != 64 {
		t.Fatal("token not read")
	}
}
