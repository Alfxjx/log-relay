package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"logrelay/internal/fetch"
	"logrelay/internal/proto"
	"logrelay/internal/push"
)

type uiConfigFile struct {
	Server     string `json:"server"`
	DefaultOut string `json:"defaultOut"`
	LastMode   string `json:"lastMode,omitempty"`
}

// DevService manages Dev Machine configuration, aliases, presets, and async fetch/push/ping jobs.
type DevService struct {
	baseDir string
	jobs    *JobManager
}

// NewDevService creates a DevService storing config under baseDir (defaults to ~/.logrelay).
func NewDevService(baseDir string, jobs *JobManager) *DevService {
	if strings.TrimSpace(baseDir) == "" {
		home, _ := os.UserHomeDir()
		baseDir = filepath.Join(home, ".logrelay")
	}
	if jobs == nil {
		jobs = NewJobManager()
	}
	return &DevService{baseDir: baseDir, jobs: jobs}
}

func (s *DevService) Jobs() *JobManager { return s.jobs }

func (s *DevService) tokenPath() string   { return filepath.Join(s.baseDir, "token") }
func (s *DevService) aliasesPath() string { return filepath.Join(s.baseDir, "agents.yaml") }
func (s *DevService) configPath() string  { return filepath.Join(s.baseDir, "ui-config.json") }
func (s *DevService) presetsPath() string { return filepath.Join(s.baseDir, "ui-presets.json") }

func (s *DevService) loadUIConfig() uiConfigFile {
	cfg := uiConfigFile{
		Server:     "http://127.0.0.1:8080",
		DefaultOut: "./remote-logs",
	}
	data, err := os.ReadFile(s.configPath())
	if err == nil {
		_ = json.Unmarshal(data, &cfg)
	}
	if strings.TrimSpace(cfg.Server) == "" {
		cfg.Server = "http://127.0.0.1:8080"
	}
	if strings.TrimSpace(cfg.DefaultOut) == "" {
		cfg.DefaultOut = "./remote-logs"
	}
	return cfg
}

func (s *DevService) saveUIConfig(cfg uiConfigFile) error {
	if err := os.MkdirAll(s.baseDir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.configPath(), data, 0600)
}

// LastMode returns the persisted UI mode ("dev", "agent", or "").
func (s *DevService) LastMode() string {
	return s.loadUIConfig().LastMode
}

// SetLastMode persists the last selected UI mode.
func (s *DevService) SetLastMode(mode string) error {
	if mode != "dev" && mode != "agent" && mode != "" {
		return fmt.Errorf("invalid mode: %s", mode)
	}
	cfg := s.loadUIConfig()
	cfg.LastMode = mode
	return s.saveUIConfig(cfg)
}

// GetConfig returns the Dev configuration with masked token preview.
func (s *DevService) GetConfig() DevConfig {
	cfg := s.loadUIConfig()
	tok, err := fetch.ReadToken(s.tokenPath())
	out := DevConfig{
		Server:     cfg.Server,
		DefaultOut: cfg.DefaultOut,
		LastMode:   cfg.LastMode,
		HasToken:   err == nil && tok != "",
	}
	if out.HasToken {
		out.TokenPreview = maskToken(tok)
	}
	return out
}

// SaveConfig validates and persists Dev configuration and optional new client token.
func (s *DevService) SaveConfig(in DevConfig) (DevConfig, error) {
	server := strings.TrimSpace(in.Server)
	if server == "" {
		return DevConfig{}, errors.New("relay server URL is required")
	}
	if !strings.HasPrefix(server, "http://") && !strings.HasPrefix(server, "https://") {
		return DevConfig{}, errors.New("relay server must start with http:// or https://")
	}
	if err := os.MkdirAll(s.baseDir, 0700); err != nil {
		return DevConfig{}, err
	}
	if tok := strings.TrimSpace(in.Token); tok != "" {
		if !proto.IsValidToken(tok, proto.PrefixClient) {
			return DevConfig{}, errors.New("client token must be a valid 64-hex or lr_cli_ token")
		}
		if err := os.WriteFile(s.tokenPath(), []byte(tok+"\n"), 0600); err != nil {
			return DevConfig{}, err
		}
	}
	cfg := s.loadUIConfig()
	cfg.Server = strings.TrimRight(server, "/")
	if strings.TrimSpace(in.DefaultOut) != "" {
		cfg.DefaultOut = strings.TrimSpace(in.DefaultOut)
	}
	if err := s.saveUIConfig(cfg); err != nil {
		return DevConfig{}, err
	}
	return s.GetConfig(), nil
}

// GetAliases loads ~/.logrelay/agents.yaml.
func (s *DevService) GetAliases() (AgentAliasesDTO, error) {
	out := AgentAliasesDTO{Agents: map[string]string{}}
	data, err := os.ReadFile(s.aliasesPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		return out, err
	}
	var raw fetch.AgentAliases
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return out, err
	}
	out.Default = strings.TrimSpace(raw.Default)
	for k, v := range raw.Agents {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			out.Agents[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out, nil
}

// SaveAliases persists ~/.logrelay/agents.yaml.
func (s *DevService) SaveAliases(in AgentAliasesDTO) (AgentAliasesDTO, error) {
	if err := os.MkdirAll(s.baseDir, 0700); err != nil {
		return AgentAliasesDTO{}, err
	}
	clean := fetch.AgentAliases{
		Default: strings.TrimSpace(in.Default),
		Agents:  map[string]string{},
	}
	for k, v := range in.Agents {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			clean.Agents[k] = v
		}
	}
	data, err := yaml.Marshal(clean)
	if err != nil {
		return AgentAliasesDTO{}, err
	}
	if err := os.WriteFile(s.aliasesPath(), data, 0600); err != nil {
		return AgentAliasesDTO{}, err
	}
	return s.GetAliases()
}

// GetPresets loads saved fetch presets from ~/.logrelay/ui-presets.json.
func (s *DevService) GetPresets() ([]FetchPreset, error) {
	data, err := os.ReadFile(s.presetsPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []FetchPreset{}, nil
		}
		return nil, err
	}
	var presets []FetchPreset
	if err := json.Unmarshal(data, &presets); err != nil {
		return nil, err
	}
	if presets == nil {
		presets = []FetchPreset{}
	}
	return presets, nil
}

// SavePresets persists fetch presets to ~/.logrelay/ui-presets.json.
func (s *DevService) SavePresets(presets []FetchPreset) ([]FetchPreset, error) {
	if err := os.MkdirAll(s.baseDir, 0700); err != nil {
		return nil, err
	}
	clean := make([]FetchPreset, 0, len(presets))
	for _, p := range presets {
		p.Name = strings.TrimSpace(p.Name)
		if p.Name == "" {
			continue
		}
		if p.Sync && p.NoExtract {
			p.NoExtract = false
		}
		clean = append(clean, p)
	}
	data, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(s.presetsPath(), data, 0600); err != nil {
		return nil, err
	}
	return clean, nil
}

// TestRelay checks GET <server>/healthz connectivity.
func (s *DevService) TestRelay(ctx context.Context, server string) error {
	if strings.TrimSpace(server) == "" {
		server = s.loadUIConfig().Server
	}
	return checkRelayHealth(ctx, server)
}

func (s *DevService) clientCredentials(agentInput string) (server, token, resolvedAgent string, err error) {
	cfg := s.loadUIConfig()
	tok, err := fetch.ReadToken(s.tokenPath())
	if err != nil {
		return "", "", "", fmt.Errorf("read client token: %w", err)
	}
	resolved, err := fetch.ResolveAgent(s.aliasesPath(), agentInput)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve agent alias: %w", err)
	}
	return cfg.Server, tok, resolved, nil
}

// StartPing launches an asynchronous ping task.
func (s *DevService) StartPing(req PingRequest) (JobSnapshot, error) {
	server, tok, resolvedAgent, err := s.clientCredentials(req.Agent)
	if err != nil {
		return JobSnapshot{}, err
	}
	wait := time.Duration(req.WaitSec) * time.Second
	if wait <= 0 {
		wait = 60 * time.Second
	}
	summary := "Ping"
	if resolvedAgent != "" {
		summary += " → " + resolvedAgent
	}
	id, ctx, writer := s.jobs.Start(context.Background(), "ping", summary)
	go func() {
		defer writer.Flush()
		out, err := fetch.Run(ctx, fetch.Options{
			Server:        server,
			Token:         tok,
			TargetAgentID: resolvedAgent,
			Type:          proto.TypePing,
			Wait:          wait,
		}, writer)
		finishJob(s.jobs, id, ctx, out.Task.ID, "", "", err)
	}()
	snap, _ := s.jobs.Get(id)
	return snap, nil
}

// StartFetch launches an asynchronous collect_logs / sync task.
func (s *DevService) StartFetch(req FetchRequest) (JobSnapshot, error) {
	if req.Sync && req.NoExtract {
		return JobSnapshot{}, errors.New("--sync cannot be combined with --no-extract")
	}
	server, tok, resolvedAgent, err := s.clientCredentials(req.Agent)
	if err != nil {
		return JobSnapshot{}, err
	}
	outDir := strings.TrimSpace(req.Out)
	if outDir == "" {
		outDir = s.loadUIConfig().DefaultOut
	}
	params := map[string][]string{}
	if paths := cleanSlice(req.Paths); len(paths) > 0 {
		params["paths"] = paths
	}
	if inc := cleanSlice(req.Include); len(inc) > 0 {
		params["include"] = inc
	}
	if since := strings.TrimSpace(req.Since); since != "" {
		params["since"] = []string{since}
	}
	wait := time.Duration(req.WaitSec) * time.Second
	if wait <= 0 {
		wait = 10 * time.Minute
	}
	summary := "拉取日志"
	if req.Sync {
		summary = "增量同步"
	}
	if resolvedAgent != "" {
		summary += " ← " + resolvedAgent
	}
	id, ctx, writer := s.jobs.Start(context.Background(), "fetch", summary)
	go func() {
		defer writer.Flush()
		out, err := fetch.Run(ctx, fetch.Options{
			Server:        server,
			Token:         tok,
			TargetAgentID: resolvedAgent,
			Type:          proto.TypeCollect,
			Params:        params,
			Out:           outDir,
			Wait:          wait,
			NoExtract:     req.NoExtract,
			Sync:          req.Sync,
		}, writer)
		finishJob(s.jobs, id, ctx, out.Task.ID, out.Dir, out.ZipPath, err)
	}()
	snap, _ := s.jobs.Get(id)
	return snap, nil
}

// StartPush launches an asynchronous deploy_package task.
func (s *DevService) StartPush(req PushRequest) (JobSnapshot, error) {
	server, tok, resolvedAgent, err := s.clientCredentials(req.Agent)
	if err != nil {
		return JobSnapshot{}, err
	}
	if strings.TrimSpace(resolvedAgent) == "" {
		return JobSnapshot{}, errors.New("agent is required for push")
	}
	target := strings.TrimSpace(req.Target)
	if target == "" {
		return JobSnapshot{}, errors.New("deploy target is required")
	}
	filePath := strings.TrimSpace(req.FilePath)
	if filePath == "" {
		return JobSnapshot{}, errors.New("zip package path is required")
	}
	wait := time.Duration(req.WaitSec) * time.Second
	if wait <= 0 {
		wait = 10 * time.Minute
	}
	summary := fmt.Sprintf("推送 %s → %s", target, resolvedAgent)
	id, ctx, writer := s.jobs.Start(context.Background(), "push", summary)
	go func() {
		defer writer.Flush()
		task, err := push.Run(ctx, push.Options{
			Server:        server,
			Token:         tok,
			TargetAgentID: resolvedAgent,
			Target:        target,
			FilePath:      filePath,
			Wait:          wait,
		}, writer)
		finishJob(s.jobs, id, ctx, task.ID, "", "", err)
	}()
	snap, _ := s.jobs.Get(id)
	return snap, nil
}

func finishJob(mgr *JobManager, id string, ctx context.Context, taskID, outputDir, zipPath string, err error) {
	if err == nil {
		mgr.Finish(id, "done", "", taskID, outputDir, zipPath)
		return
	}
	if errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled {
		mgr.AppendLine(id, "task canceled by user")
		mgr.Finish(id, "canceled", "canceled", taskID, outputDir, zipPath)
		return
	}
	mgr.AppendLine(id, "error: "+err.Error())
	mgr.Finish(id, "failed", err.Error(), taskID, outputDir, zipPath)
}

func cleanSlice(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func maskToken(tok string) string {
	if len(tok) <= 14 {
		return "****"
	}
	return tok[:10] + "..." + tok[len(tok)-4:]
}

func checkRelayHealth(ctx context.Context, server string) error {
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	if server == "" {
		return errors.New("relay server URL is required")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, server+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("relay /healthz returned HTTP %d", resp.StatusCode)
	}
	return nil
}
