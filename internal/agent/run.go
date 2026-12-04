package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"logrelay/internal/proto"
)

const Version = "0.1.0"

type Logger interface {
	Printf(format string, args ...any)
}

type Runner struct {
	Config    Config
	Client    *proto.Client
	Log       Logger
	Services  ServiceController
	Processes ProcessController
}

func NewRunner(cfg Config, log Logger) *Runner {
	return &Runner{
		Config:    cfg,
		Client:    proto.NewClient(cfg.Server, cfg.Token, 2*time.Minute),
		Log:       log,
		Services:  newServiceController(),
		Processes: newProcessController(),
	}
}

func (r *Runner) Run(ctx context.Context) error {
	hostname, _ := os.Hostname()
	headers := map[string]string{
		"X-Agent-Hostname": hostname,
		"X-Agent-Version":  Version,
		"X-Agent-Platform": runtime.GOOS + "/" + runtime.GOARCH,
	}
	for {
		var answer proto.NextTask
		err := r.Client.RequestJSONWithHeaders(ctx, http.MethodGet, "/v1/tasks/next?wait=25s", nil, "", headers, &answer)
		if err != nil {
			r.Log.Printf("poll: %v", err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(r.Config.PollInterval.Duration):
				continue
			}
		}
		if answer.Task == nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(r.Config.PollInterval.Duration):
				continue
			}
		}
		lease := answer.Task
		r.Log.Printf("task %s claimed: %s", lease.TaskID, lease.Type)
		if err := r.Handle(ctx, *lease); err != nil {
			r.Log.Printf("task %s: %v", lease.TaskID, err)
		}
	}
}

func (r *Runner) Handle(ctx context.Context, lease proto.Lease) error {
	if lease.Type == proto.TypePing {
		return r.reportWithRetry(ctx, lease, proto.ResultMeta{AgentVersion: Version}, "")
	}
	if lease.Type == proto.TypeDeploy {
		var params proto.DeployParams
		if len(lease.Params) == 0 || string(lease.Params) == "null" {
			return r.reportWithRetry(ctx, lease, proto.ResultMeta{Error: "missing deploy_package params", AgentVersion: Version}, "")
		}
		if err := json.Unmarshal(lease.Params, &params); err != nil {
			return r.reportWithRetry(ctx, lease, proto.ResultMeta{Error: fmt.Sprintf("invalid deploy_package params: %v", err), AgentVersion: Version}, "")
		}
		if err := r.Deploy(ctx, params, lease.TaskID); err != nil {
			return r.reportWithRetry(ctx, lease, proto.ResultMeta{Error: err.Error(), AgentVersion: Version}, "")
		}
		return r.reportWithRetry(ctx, lease, proto.ResultMeta{AgentVersion: Version}, "")
	}
	if lease.Type != proto.TypeCollect {
		return r.reportWithRetry(ctx, lease, proto.ResultMeta{Error: "unknown task type", AgentVersion: Version}, "")
	}
	var params Params
	if len(lease.Params) == 0 || string(lease.Params) == "null" {
		lease.Params = []byte("{}")
	}
	if err := json.Unmarshal(lease.Params, &params); err != nil {
		return r.reportWithRetry(ctx, lease, proto.ResultMeta{Error: fmt.Sprintf("invalid collect_logs params: %v", err), AgentVersion: Version}, "")
	}
	collection, err := Collect(params, r.Config, lease.TaskID, time.Now())
	if err != nil {
		return r.reportWithRetry(ctx, lease, proto.ResultMeta{Error: err.Error(), AgentVersion: Version}, "")
	}
	defer os.Remove(collection.FilePath)
	meta := proto.ResultMeta{AgentVersion: Version, FilesCount: collection.Meta.FilesCount, SkippedCount: collection.Meta.SkippedCount, SHA256: collection.SHA256}
	return r.reportWithRetry(ctx, lease, meta, collection.FilePath)
}

func (r *Runner) reportWithRetry(ctx context.Context, lease proto.Lease, meta proto.ResultMeta, path string) error {
	var last error
	for attempt := 0; attempt < 4; attempt++ {
		if time.Now().After(lease.LeaseUntil) {
			return fmt.Errorf("lease expired before reporting result")
		}
		last = r.report(ctx, lease, meta, path)
		if last == nil {
			r.Log.Printf("task %s reported", lease.TaskID)
			return nil
		}
		r.Log.Printf("report attempt %d: %v", attempt+1, last)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(1<<attempt) * time.Second):
		}
	}
	return last
}

func (r *Runner) report(ctx context.Context, lease proto.Lease, meta proto.ResultMeta, path string) error {
	pipeReader, pipeWriter := io.Pipe()
	writer := multipart.NewWriter(pipeWriter)
	done := make(chan error, 1)
	go func() {
		defer pipeWriter.Close()
		defer writer.Close()
		data, _ := json.Marshal(meta)
		metaPart, err := writer.CreateFormField("meta")
		if err == nil {
			_, err = metaPart.Write(data)
		}
		if err == nil && path != "" {
			var file *os.File
			file, err = os.Open(path)
			if err == nil {
				defer file.Close()
				var part io.Writer
				part, err = writer.CreateFormFile("file", filepath.Base(path))
				if err == nil {
					_, err = io.Copy(part, file)
				}
			}
		}
		done <- err
	}()
	uploadCtx, cancel := context.WithDeadline(ctx, lease.LeaseUntil)
	defer cancel()
	req, err := http.NewRequestWithContext(uploadCtx, http.MethodPost, r.Client.Server+"/v1/tasks/"+lease.TaskID+"/result", pipeReader)
	if err != nil {
		pipeReader.Close()
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.Client.Token)
	req.Header.Set("X-Claim-Token", lease.ClaimToken)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	httpClient := r.Client.TransferHTTP
	if httpClient == nil {
		httpClient = r.Client.HTTP
	}
	resp, err := httpClient.Do(req)
	pipeReader.Close()
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := <-done; err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return fmt.Errorf("result rejected: %s", bytes.TrimSpace(body))
	}
	if path == "" {
		return nil
	}
	var result proto.Result
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return err
	}
	if result.SHA256 != meta.SHA256 {
		return fmt.Errorf("result sha256 mismatch")
	}
	return nil
}
