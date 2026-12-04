package agent

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"logrelay/internal/config"
	"logrelay/internal/proto"
)

type LogConfig struct {
	Dir   string `yaml:"dir"`
	Level string `yaml:"level"`
}

type DeployTarget struct {
	Dir         string          `yaml:"dir"`
	ServiceName string          `yaml:"service_name"`
	ProcessName string          `yaml:"process_name"`
	StartTask   string          `yaml:"start_task"`
	BackupDir   string          `yaml:"backup_dir"`
	Preserve    []string        `yaml:"preserve"`
	Timeout     config.Duration `yaml:"timeout"`
}

type Config struct {
	Server        string                  `yaml:"server"`
	Token         string                  `yaml:"token"`
	AgentID       string                  `yaml:"agent_id"`
	PollInterval  config.Duration         `yaml:"poll_interval"`
	WorkDir       string                  `yaml:"work_dir"`
	AllowPaths    []string                `yaml:"allow_paths"`
	DeployTargets map[string]DeployTarget `yaml:"deploy_targets"`
	MaxFileMB     int64                   `yaml:"max_file_mb"`
	MaxUploadMB   int64                   `yaml:"max_upload_mb"`
	MaxTotalMB    int64                   `yaml:"max_total_mb"`
	Log           LogConfig               `yaml:"log"`
}

func LoadConfig(path string) (Config, error) {
	cfg := Config{AgentID: "win01", PollInterval: config.Duration{Duration: 5 * time.Second}, WorkDir: "C:\\logrelay\\work",
		MaxFileMB: 200, MaxUploadMB: 500, MaxTotalMB: 2000, Log: LogConfig{Dir: "C:\\logrelay\\logs", Level: "info"}}
	if err := config.Load(path, &cfg); err != nil {
		return cfg, err
	}
	if _, err := url.ParseRequestURI(cfg.Server); err != nil {
		return cfg, fmt.Errorf("invalid server: %w", err)
	}
	if !proto.IsValidToken(cfg.Token, proto.PrefixAgent) {
		return cfg, errors.New("token must be a valid 64-hex or lr_agt_ token")
	}
	if (len(cfg.AllowPaths) == 0 && len(cfg.DeployTargets) == 0) || cfg.MaxFileMB <= 0 || cfg.MaxUploadMB <= 0 || cfg.MaxTotalMB <= 0 {
		return cfg, errors.New("allow_paths (or deploy_targets) and positive file size limits are required")
	}
	for _, dir := range []string{cfg.WorkDir, cfg.Log.Dir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return cfg, err
		}
		probe, err := os.CreateTemp(dir, ".write-test-")
		if err != nil {
			return cfg, err
		}
		name := probe.Name()
		if err := probe.Close(); err != nil {
			return cfg, err
		}
		_ = os.Remove(name)
	}
	for i, root := range cfg.AllowPaths {
		root, err := filepath.Abs(root)
		if err != nil {
			return cfg, err
		}
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			return cfg, fmt.Errorf("allow path is not a directory: %s", root)
		}
		cfg.AllowPaths[i] = filepath.Clean(root)
	}
	for name, target := range cfg.DeployTargets {
		if strings.TrimSpace(target.Dir) == "" {
			return cfg, fmt.Errorf("deploy_targets.%s.dir is required", name)
		}
		absDir, err := filepath.Abs(target.Dir)
		if err != nil {
			return cfg, fmt.Errorf("deploy_targets.%s.dir: %w", name, err)
		}
		target.Dir = filepath.Clean(absDir)
		if target.Timeout.Duration <= 0 {
			target.Timeout = config.Duration{Duration: 2 * time.Minute}
		}
		if strings.TrimSpace(target.BackupDir) == "" {
			target.BackupDir = filepath.Join(cfg.WorkDir, "backups", name)
		} else {
			absBackup, err := filepath.Abs(target.BackupDir)
			if err != nil {
				return cfg, fmt.Errorf("deploy_targets.%s.backup_dir: %w", name, err)
			}
			target.BackupDir = filepath.Clean(absBackup)
		}
		target.ProcessName = strings.TrimSpace(target.ProcessName)
		if target.ProcessName != "" && (strings.ContainsAny(target.ProcessName, "/\\ \t\r\n")) {
			return cfg, fmt.Errorf("deploy_targets.%s.process_name must be an executable name without paths or whitespace", name)
		}
		target.StartTask = strings.TrimSpace(target.StartTask)
		if target.StartTask != "" && (len(target.StartTask) > 128 || strings.ContainsAny(target.StartTask, "\"'\r\n\t")) {
			return cfg, fmt.Errorf("deploy_targets.%s.start_task is invalid", name)
		}
		cfg.DeployTargets[name] = target
	}
	return cfg, nil
}

type SelectedPath struct {
	Path  string
	Alias string
}

func SelectPaths(cfg Config, paths []string) ([]SelectedPath, error) {
	if len(paths) == 0 {
		selected := make([]SelectedPath, 0, len(cfg.AllowPaths))
		for _, root := range cfg.AllowPaths {
			selected = append(selected, SelectedPath{Path: root, Alias: filepath.Base(root)})
		}
		return selected, nil
	}
	selected := make([]SelectedPath, 0, len(paths))
	for _, request := range paths {
		if filepath.IsAbs(request) {
			return nil, fmt.Errorf("absolute path is not allowed: %s", request)
		}
		request = filepath.Clean(filepath.FromSlash(strings.ReplaceAll(request, "\\", "/")))
		for _, root := range cfg.AllowPaths {
			candidate := root
			if request != "." && !strings.EqualFold(request, filepath.Base(root)) {
				candidate = filepath.Join(root, request)
			}
			inside, err := filepath.Rel(root, candidate)
			if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
				continue
			}
			resolved, err := filepath.EvalSymlinks(candidate)
			if err != nil {
				return nil, fmt.Errorf("resolve %s: %w", candidate, err)
			}
			resolvedRoot, err := filepath.EvalSymlinks(root)
			if err != nil {
				return nil, err
			}
			inside, err = filepath.Rel(resolvedRoot, resolved)
			if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
				return nil, fmt.Errorf("path escapes allowed root: %s", request)
			}
			selected = append(selected, SelectedPath{Path: resolved, Alias: request})
			break
		}
	}
	if len(selected) == 0 {
		return nil, errors.New("requested paths do not match allow_paths")
	}
	return selected, nil
}
