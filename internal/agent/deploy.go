package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"logrelay/internal/archive"
	"logrelay/internal/proto"
)

const maxDeployExtractBytes int64 = 2 * 1024 * 1024 * 1024

// ServiceController abstracts Windows SCM stop/start operations for testability.
type ServiceController interface {
	Stop(ctx context.Context, name string) error
	Start(ctx context.Context, name string) error
}

// ProcessController abstracts foreground desktop process stop and scheduled-task launch for testability.
type ProcessController interface {
	StopProcess(ctx context.Context, imageName string) error
	RunScheduledTask(ctx context.Context, taskName string) error
}

// Deploy downloads, verifies, backs up, extracts, and restarts a configured Windows service or foreground target.
func (r *Runner) Deploy(ctx context.Context, params proto.DeployParams, taskID string) error {
	target, ok := r.Config.DeployTargets[params.Target]
	if !ok {
		return fmt.Errorf("unknown deploy target: %s", params.Target)
	}
	timeout := target.Timeout.Duration
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	svcCtrl := r.Services
	if svcCtrl == nil {
		svcCtrl = newServiceController()
	}
	procCtrl := r.Processes
	if procCtrl == nil {
		procCtrl = newProcessController()
	}

	zipPath := filepath.Join(r.Config.WorkDir, "deploy-"+taskID+".zip")
	if err := r.downloadPackage(ctx, params.FileID, params.SHA256, zipPath); err != nil {
		return err
	}
	defer os.Remove(zipPath)

	stageDir := filepath.Join(r.Config.WorkDir, "deploy-"+taskID+"-stage")
	_ = os.RemoveAll(stageDir)
	defer os.RemoveAll(stageDir)
	if err := archive.Unzip(zipPath, stageDir, maxDeployExtractBytes); err != nil {
		return fmt.Errorf("extract package: %w", err)
	}

	deployCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if target.ServiceName != "" {
		if err := svcCtrl.Stop(deployCtx, target.ServiceName); err != nil {
			return fmt.Errorf("stop service %s: %w", target.ServiceName, err)
		}
	}
	if target.ProcessName != "" {
		if err := procCtrl.StopProcess(deployCtx, target.ProcessName); err != nil {
			return fmt.Errorf("stop process %s: %w", target.ProcessName, err)
		}
	}
	if err := os.MkdirAll(target.Dir, 0755); err != nil {
		return fmt.Errorf("prepare target dir: %w", err)
	}

	backupDir := filepath.Join(target.BackupDir, time.Now().Format("20060102-150405")+"-"+taskID)
	if err := copyDir(target.Dir, backupDir, nil, false); err != nil {
		return fmt.Errorf("backup target dir: %w", err)
	}

	if err := copyDir(stageDir, target.Dir, target.Preserve, true); err != nil {
		return r.rollbackDeploy(deployCtx, svcCtrl, procCtrl, target, backupDir, fmt.Errorf("apply package files: %w", err))
	}
	if target.ServiceName != "" {
		if err := svcCtrl.Start(deployCtx, target.ServiceName); err != nil {
			return r.rollbackDeploy(deployCtx, svcCtrl, procCtrl, target, backupDir, fmt.Errorf("start service %s: %w", target.ServiceName, err))
		}
	}
	if target.StartTask != "" {
		if err := procCtrl.RunScheduledTask(deployCtx, target.StartTask); err != nil {
			return r.rollbackDeploy(deployCtx, svcCtrl, procCtrl, target, backupDir, fmt.Errorf("run scheduled task %s: %w", target.StartTask, err))
		}
	}
	return nil
}

func (r *Runner) rollbackDeploy(ctx context.Context, svcCtrl ServiceController, procCtrl ProcessController, target DeployTarget, backupDir string, cause error) error {
	restoreErr := copyDir(backupDir, target.Dir, nil, true)
	var startErr error
	if target.ServiceName != "" {
		startErr = svcCtrl.Start(ctx, target.ServiceName)
	}
	if target.StartTask != "" {
		if err := procCtrl.RunScheduledTask(ctx, target.StartTask); err != nil && startErr == nil {
			startErr = err
		}
	}
	if restoreErr != nil {
		return fmt.Errorf("%w (rollback failed: %v)", cause, restoreErr)
	}
	if startErr != nil {
		return fmt.Errorf("%w (files restored, but restart failed: %v)", cause, startErr)
	}
	return fmt.Errorf("%w (rolled back to backup)", cause)
}

func (r *Runner) downloadPackage(ctx context.Context, fileID, expectedSHA, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0700); err != nil {
		return err
	}
	partPath := destPath + ".part"
	_ = os.Remove(partPath)
	file, err := os.OpenFile(partPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	resp, err := r.Client.RequestTransfer(ctx, http.MethodGet, "/v1/agent/files/"+url.PathEscape(fileID), nil, "")
	if err != nil {
		file.Close()
		os.Remove(partPath)
		return err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(file, hash), resp.Body)
	closeErr := file.Close()
	resp.Body.Close()
	if copyErr != nil {
		os.Remove(partPath)
		return fmt.Errorf("download package: %w", copyErr)
	}
	if closeErr != nil {
		os.Remove(partPath)
		return fmt.Errorf("close package: %w", closeErr)
	}
	actualSHA := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(actualSHA, expectedSHA) {
		os.Remove(partPath)
		return fmt.Errorf("package sha256 mismatch: got %s, want %s", actualSHA, expectedSHA)
	}
	if err := os.Rename(partPath, destPath); err != nil {
		os.Remove(partPath)
		return err
	}
	return nil
}

func copyDir(src, dst string, preserve []string, retryOnLock bool) error {
	if err := os.MkdirAll(dst, 0755); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		targetPath := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(targetPath, 0755)
		}
		if shouldPreserve(rel, preserve) {
			if _, statErr := os.Stat(targetPath); statErr == nil {
				return nil
			}
		}
		return copyFileWithRetry(path, targetPath, retryOnLock)
	})
}

func shouldPreserve(rel string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	slashRel := filepath.ToSlash(rel)
	base := filepath.Base(rel)
	for _, pattern := range patterns {
		p := filepath.ToSlash(strings.TrimSpace(pattern))
		if p == "" {
			continue
		}
		if ok, _ := filepath.Match(p, slashRel); ok {
			return true
		}
		if ok, _ := filepath.Match(p, base); ok {
			return true
		}
	}
	return false
}

func copyFileWithRetry(src, dst string, retryOnLock bool) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	attempts := 1
	if retryOnLock {
		attempts = 5
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if err := copyFileOnce(src, dst); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if i+1 < attempts {
			time.Sleep(500 * time.Millisecond)
		}
	}
	return lastErr
}

func copyFileOnce(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}
