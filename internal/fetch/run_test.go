package fetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"logrelay/internal/agent"
	"logrelay/internal/proto"
)

func TestDownloadValidationErrors(t *testing.T) {
	payload := []byte("hello-world")
	sum := sha256.Sum256(payload)
	validSHA := hex.EncodeToString(sum[:])

	tests := []struct {
		name     string
		fileSize int64
		sha256   string
		serve    func(w http.ResponseWriter, r *http.Request)
		wantErr  string
	}{
		{
			name:     "stream interrupted",
			fileSize: 100,
			sha256:   validSHA,
			serve: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "100")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("short"))
			},
			wantErr: "download interrupted after",
		},
		{
			name:     "size mismatch",
			fileSize: 100,
			sha256:   validSHA,
			serve: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
			},
			wantErr: "download size mismatch:",
		},
		{
			name:     "sha256 mismatch",
			fileSize: int64(len(payload)),
			sha256:   strings.Repeat("0", 64),
			serve: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
			},
			wantErr: "download sha256 mismatch:",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/v1/tasks":
					proto.WriteJSON(w, http.StatusAccepted, proto.Task{ID: "t1", Type: proto.TypeCollect, Status: proto.Pending})
				case r.Method == http.MethodGet && r.URL.Path == "/v1/tasks/t1":
					proto.WriteJSON(w, http.StatusOK, proto.Task{
						ID:       "t1",
						Type:     proto.TypeCollect,
						Status:   proto.Done,
						FileID:   "f1",
						FileSize: tc.fileSize,
						SHA256:   tc.sha256,
					})
				case r.Method == http.MethodGet && r.URL.Path == "/v1/files/f1":
					tc.serve(w, r)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			_, err := Run(context.Background(), Options{
				Server: srv.URL,
				Token:  strings.Repeat("1", 64),
				Type:   proto.TypeCollect,
				Out:    t.TempDir(),
				Wait:   5 * time.Second,
			}, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got err=%v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestRunSyncIncremental(t *testing.T) {
	remoteRoot := t.TempDir()
	agentWork := t.TempDir()
	localOut := t.TempDir()
	alias := filepath.Base(remoteRoot)
	t1 := time.Now().Truncate(time.Second)

	unchangedFile := filepath.Join(remoteRoot, "old.log")
	appendFile := filepath.Join(remoteRoot, "app.log")
	rotatedFile := filepath.Join(remoteRoot, "rotate.log")

	if err := os.WriteFile(unchangedFile, []byte("same-data\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(appendFile, []byte("part1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rotatedFile, []byte("before-rotate\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{unchangedFile, appendFile, rotatedFile} {
		_ = os.Chtimes(p, t1, t1)
	}

	var currentTime = t1
	taskSeq := 0
	var collections []agent.Collection

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/tasks":
			var req proto.CreateTask
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			var params agent.Params
			if err := json.Unmarshal(req.Params, &params); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			taskSeq++
			taskID := fmt.Sprintf("task-%d", taskSeq)
			col, err := agent.Collect(params, agent.Config{
				AllowPaths:  []string{remoteRoot},
				WorkDir:     agentWork,
				MaxFileMB:   10,
				MaxUploadMB: 10,
			}, taskID, currentTime)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			collections = append(collections, col)
			proto.WriteJSON(w, http.StatusAccepted, proto.Task{ID: taskID, Type: proto.TypeCollect, Status: proto.Pending})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/tasks/"):
			idx := len(collections) - 1
			col := collections[idx]
			proto.WriteJSON(w, http.StatusOK, proto.Task{
				ID:       fmt.Sprintf("task-%d", idx+1),
				Type:     proto.TypeCollect,
				Status:   proto.Done,
				FileID:   fmt.Sprintf("file-%d", idx+1),
				FileSize: col.Size,
				SHA256:   col.SHA256,
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/files/"):
			col := collections[len(collections)-1]
			http.ServeFile(w, r, col.FilePath)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	runSync := func() (Output, string) {
		var buf bytes.Buffer
		out, err := Run(context.Background(), Options{
			Server: srv.URL,
			Token:  strings.Repeat("1", 64),
			Type:   proto.TypeCollect,
			Out:    localOut,
			Wait:   5 * time.Second,
			Sync:   true,
		}, &buf)
		if err != nil {
			t.Fatalf("Run sync failed: %v\noutput:\n%s", err, buf.String())
		}
		return out, buf.String()
	}

	// Round 1: full sync
	_, out1 := runSync()
	if !strings.Contains(out1, "full: 3, appended: 0, unchanged: 0") {
		t.Fatalf("unexpected round 1 summary: %s", out1)
	}

	// Round 2: mutate remote files
	t2 := t1.Add(30 * time.Second)
	currentTime = t2
	f, err := os.OpenFile(appendFile, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("part2\n")
	f.Close()
	_ = os.Chtimes(appendFile, t2, t2)

	if err := os.WriteFile(rotatedFile, []byte("after-rotate-content\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(rotatedFile, t2, t2)

	addedFile := filepath.Join(remoteRoot, "new.log")
	if err := os.WriteFile(addedFile, []byte("new-file\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(addedFile, t2, t2)

	_, out2 := runSync()
	if !strings.Contains(out2, "full: 2, appended: 1, unchanged: 1") {
		t.Fatalf("unexpected round 2 summary: %s", out2)
	}

	// Round 3: no changes
	_, out3 := runSync()
	if !strings.Contains(out3, "full: 0, appended: 0, unchanged: 4") {
		t.Fatalf("unexpected round 3 summary: %s", out3)
	}

	// Verify byte-for-byte equality between remoteRoot and localOut/<alias>
	for _, name := range []string{"old.log", "app.log", "rotate.log", "new.log"} {
		want, err := os.ReadFile(filepath.Join(remoteRoot, name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(localOut, alias, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("file %s mismatch: got %q, want %q", name, got, want)
		}
	}
}
