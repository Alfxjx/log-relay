package push

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"logrelay/internal/fetch"
	"logrelay/internal/proto"
)

type Options struct {
	Server        string
	Token         string
	TargetAgentID string
	Target        string
	FilePath      string
	Wait          time.Duration
}

// Run validates a local zip package, uploads it to the relay, dispatches a deploy_package task, and waits for completion.
func Run(ctx context.Context, options Options, output io.Writer) (proto.Task, error) {
	if options.Wait == 0 {
		options.Wait = 10 * time.Minute
	}
	if strings.TrimSpace(options.TargetAgentID) == "" {
		return proto.Task{}, errors.New("agent is required")
	}
	if strings.TrimSpace(options.Target) == "" {
		return proto.Task{}, errors.New("target is required")
	}
	if strings.TrimSpace(options.FilePath) == "" {
		return proto.Task{}, errors.New("file is required")
	}

	zr, err := zip.OpenReader(options.FilePath)
	if err != nil {
		return proto.Task{}, fmt.Errorf("open zip package: %w", err)
	}
	zr.Close()

	shaHex, size, err := hashFile(options.FilePath)
	if err != nil {
		return proto.Task{}, err
	}

	client := proto.NewClient(options.Server, options.Token, 30*time.Second)
	file, err := os.Open(options.FilePath)
	if err != nil {
		return proto.Task{}, err
	}
	defer file.Close()

	resp, err := client.RequestTransferWithHeaders(ctx, http.MethodPost, "/v1/files", file, "application/zip", map[string]string{
		"X-Content-SHA256": shaHex,
	})
	if err != nil {
		return proto.Task{}, err
	}
	var uploaded proto.UploadedFile
	decodeErr := json.NewDecoder(resp.Body).Decode(&uploaded)
	resp.Body.Close()
	if decodeErr != nil {
		return proto.Task{}, decodeErr
	}
	if !strings.EqualFold(uploaded.SHA256, shaHex) {
		return proto.Task{}, fmt.Errorf("uploaded sha256 mismatch: got %s, want %s", uploaded.SHA256, shaHex)
	}
	fmt.Fprintf(output, "uploaded %d bytes → file %s\n", size, uploaded.FileID)

	rawParams, err := json.Marshal(proto.DeployParams{
		FileID: uploaded.FileID,
		SHA256: uploaded.SHA256,
		Target: options.Target,
	})
	if err != nil {
		return proto.Task{}, err
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	task, err := client.CreateTask(ctx, proto.CreateTask{
		Type:          proto.TypeDeploy,
		Params:        rawParams,
		TargetAgentID: options.TargetAgentID,
		ClientNonce:   hex.EncodeToString(nonce[:]),
	})
	if err != nil {
		return proto.Task{}, err
	}
	fmt.Fprintf(output, "task %s created (%s → %s)\n", task.ID, task.Type, options.Target)

	deadline := time.Now().Add(options.Wait)
	lastStatus := ""
	for {
		task, err = client.GetTask(ctx, task.ID)
		if err != nil {
			return proto.Task{}, err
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
			fmt.Fprintln(output, "deploy completed")
			return task, nil
		case proto.Failed:
			return task, &fetch.TaskFailure{Message: task.Error}
		case proto.Expired:
			return task, &fetch.TaskFailure{Message: "agent did not accept task before expiration"}
		}
		if time.Now().After(deadline) {
			return task, context.DeadlineExceeded
		}
		select {
		case <-ctx.Done():
			return task, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), n, nil
}
