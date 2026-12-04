package fetch

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"logrelay/internal/proto"
)

type Options struct {
	Server        string
	Token         string
	TargetAgentID string
	Type          string
	Params        map[string][]string
	Out           string
	Wait          time.Duration
	NoExtract     bool
	Sync          bool
}

type Output struct {
	Task    proto.Task
	ZipPath string
	Dir     string
}

type TaskFailure struct{ Message string }

func (e *TaskFailure) Error() string { return e.Message }

func Run(ctx context.Context, options Options, output io.Writer) (Output, error) {
	if options.Sync && options.NoExtract {
		return Output{}, errors.New("--sync cannot be combined with --no-extract")
	}
	if options.Wait == 0 {
		options.Wait = 10 * time.Minute
	}
	client := proto.NewClient(options.Server, options.Token, 30*time.Second)
	params := map[string]any{}
	for key, values := range options.Params {
		if key == "paths" || key == "include" {
			params[key] = values
		} else if len(values) == 1 {
			params[key] = values[0]
		} else {
			params[key] = values
		}
	}
	if options.Sync && options.Type == proto.TypeCollect {
		syncGZ, err := BuildSyncParam(options.Out)
		if err != nil {
			return Output{}, fmt.Errorf("prepare sync state: %w", err)
		}
		params["sync_gz"] = syncGZ
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return Output{}, err
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	request := proto.CreateTask{Type: options.Type, TargetAgentID: options.TargetAgentID, ClientNonce: hex.EncodeToString(nonce[:])}
	if options.Type != proto.TypePing {
		request.Params = raw
	}
	task, err := client.CreateTask(ctx, request)
	if err != nil {
		return Output{}, err
	}
	fmt.Fprintf(output, "task %s created (%s)\n", task.ID, task.Type)
	deadline := time.Now().Add(options.Wait)
	lastStatus := ""
	for {
		task, err = client.GetTask(ctx, task.ID)
		if err != nil {
			return Output{}, err
		}
		if task.Status != lastStatus {
			fmt.Fprintf(output, "status: %s", task.Status)
			if task.ClaimedBy != "" {
				fmt.Fprintf(output, " (agent %s)", task.ClaimedBy)
			}
			fmt.Fprintln(output)
			lastStatus = task.Status
		}
		switch task.Status {
		case proto.Done:
			if options.Type == proto.TypePing {
				fmt.Fprintln(output, "ping completed")
				return Output{Task: task}, nil
			}
			return download(ctx, client, task, options, output)
		case proto.Failed:
			return Output{Task: task}, &TaskFailure{Message: task.Error}
		case proto.Expired:
			return Output{Task: task}, &TaskFailure{Message: "agent did not accept task before expiration"}
		}
		if time.Now().After(deadline) {
			return Output{Task: task}, context.DeadlineExceeded
		}
		select {
		case <-ctx.Done():
			return Output{Task: task}, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func download(ctx context.Context, client *proto.Client, task proto.Task, options Options, output io.Writer) (Output, error) {
	if task.FileID == "" {
		return Output{}, errors.New("task finished without a result file")
	}
	if err := os.MkdirAll(options.Out, 0700); err != nil {
		return Output{}, err
	}
	path := filepath.Join(options.Out, task.ID+".zip")
	if options.Sync {
		path = filepath.Join(options.Out, "."+task.ID+".zip")
	}
	temporary := path + ".part"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Output{}, err
	}
	resp, err := client.RequestTransfer(ctx, http.MethodGet, "/v1/files/"+url.PathEscape(task.FileID), nil, "")
	if err != nil {
		file.Close()
		os.Remove(temporary)
		return Output{}, err
	}
	hash := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(file, hash), resp.Body)
	closeErr := file.Close()
	resp.Body.Close()
	if copyErr != nil {
		os.Remove(temporary)
		return Output{}, fmt.Errorf("download interrupted after %d/%d bytes: %w", n, task.FileSize, copyErr)
	}
	if closeErr != nil {
		os.Remove(temporary)
		return Output{}, fmt.Errorf("close downloaded file: %w", closeErr)
	}
	if n != task.FileSize {
		os.Remove(temporary)
		return Output{}, fmt.Errorf("download size mismatch: got %d bytes, want %d bytes", n, task.FileSize)
	}
	if actualSHA := hex.EncodeToString(hash.Sum(nil)); actualSHA != task.SHA256 {
		os.Remove(temporary)
		return Output{}, fmt.Errorf("download sha256 mismatch: got %s, want %s", actualSHA, task.SHA256)
	}
	if err := os.Rename(temporary, path); err != nil {
		os.Remove(temporary)
		return Output{}, err
	}
	if options.Sync {
		summary, err := ApplySyncArchive(path, options.Out, 2*1024*1024*1024)
		if err != nil {
			return Output{Task: task, ZipPath: path}, err
		}
		_ = os.Remove(path)
		fmt.Fprintf(output, "synced → %s (full: %d, appended: %d, unchanged: %d, skipped: %d)\n",
			options.Out, summary.Full, summary.Appended, summary.Unchanged, summary.Skipped)
		return Output{Task: task, Dir: options.Out}, nil
	}
	fmt.Fprintf(output, "downloaded → %s (sha256 ok)\n", path)
	result := Output{Task: task, ZipPath: path}
	if !options.NoExtract {
		result.Dir = filepath.Join(options.Out, task.ID)
		if err := Unzip(path, result.Dir, 2*1024*1024*1024); err != nil {
			return result, err
		}
		fmt.Fprintf(output, "extracted → %s\n", result.Dir)
	}
	return result, nil
}

func ReadToken(path string) (string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(content))
	if !proto.IsValidToken(token, proto.PrefixClient) {
		return "", errors.New("client token file must contain a valid 64-hex or lr_cli_ token")
	}
	return token, nil
}
