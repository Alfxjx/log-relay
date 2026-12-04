package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"logrelay/internal/agent"
	"logrelay/internal/config"
)

const (
	agentServiceName = "logrelay-agent"
	maxLogRingLines  = 500
)

// AgentService manages agent.yaml editing/validation, foreground Runner lifecycle, live logs, and Windows Service.
type AgentService struct {
	configPath string
	platform   Platform

	mu         sync.Mutex
	running    bool
	cancel     context.CancelFunc
	done       chan struct{}
	startedAt  time.Time
	lastError  string
	runServer  string
	runAgentID string

	logMu   sync.Mutex
	logSeq  int64
	logs    []LogEntry
	logSubs map[chan LogEntry]struct{}
}

// NewAgentService creates an AgentService for the given agent.yaml path.
func NewAgentService(configPath string, platform Platform) *AgentService {
	if platform == nil {
		platform = defaultPlatform{}
	}
	return &AgentService{
		configPath: ResolveAgentConfigPath(configPath),
		platform:   platform,
		logSubs:    make(map[chan LogEntry]struct{}),
	}
}

// ConfigPath returns the resolved agent.yaml path.
func (s *AgentService) ConfigPath() string {
	return s.configPath
}

// ResolveAgentConfigPath picks explicit path, else <exeDir>/agent.yaml if present, else C:\logrelay\agent.yaml.
func ResolveAgentConfigPath(explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		abs, err := filepath.Abs(strings.TrimSpace(explicit))
		if err == nil {
			return abs
		}
		return strings.TrimSpace(explicit)
	}
	if exe, err := os.Executable(); err == nil {
		local := filepath.Join(filepath.Dir(exe), "agent.yaml")
		if _, statErr := os.Stat(local); statErr == nil {
			return local
		}
	}
	if _, err := os.Stat("agent.yaml"); err == nil {
		if abs, absErr := filepath.Abs("agent.yaml"); absErr == nil {
			return abs
		}
	}
	return `C:\logrelay\agent.yaml`
}

// LoadConfigView returns structured and raw YAML views plus validation status.
func (s *AgentService) LoadConfigView() AgentConfigView {
	view := AgentConfigView{
		Path: s.configPath,
		Config: AgentConfigDTO{
			Server:       "https://relay.example.com",
			AgentID:      "win01",
			PollInterval: "5s",
			WorkDir:      `C:\logrelay\work`,
			LogDir:       `C:\logrelay\logs`,
			LogLevel:     "info",
			MaxFileMB:    200,
			MaxUploadMB:  500,
			MaxTotalMB:   2000,
			AllowPaths:   []string{},
		},
	}
	rawBytes, err := os.ReadFile(s.configPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			view.ValidationError = err.Error()
		}
		if b, mErr := yaml.Marshal(dtoToAgentConfig(view.Config, "")); mErr == nil {
			view.RawYAML = string(b)
		}
		return view
	}
	view.Exists = true
	view.RawYAML = string(rawBytes)

	var parsed agent.Config
	if yErr := yaml.Unmarshal(rawBytes, &parsed); yErr == nil {
		view.Config = agentConfigToDTO(parsed)
	}
	if _, vErr := agent.LoadConfig(s.configPath); vErr != nil {
		view.ValidationError = vErr.Error()
	}
	return view
}

// SaveConfig validates a structured DTO via agent.LoadConfig on a temp file and atomically replaces agent.yaml.
func (s *AgentService) SaveConfig(in AgentConfigDTO) (AgentConfigView, error) {
	existingToken := ""
	if rawBytes, err := os.ReadFile(s.configPath); err == nil {
		var existing agent.Config
		if yaml.Unmarshal(rawBytes, &existing) == nil {
			existingToken = existing.Token
		}
	}
	token := strings.TrimSpace(in.Token)
	if token == "" {
		token = existingToken
	}
	cfg := dtoToAgentConfig(in, token)
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return AgentConfigView{}, err
	}
	return s.SaveRawYAML(string(raw))
}

// SaveRawYAML validates raw YAML via agent.LoadConfig on a temp file and atomically replaces agent.yaml.
func (s *AgentService) SaveRawYAML(rawYAML string) (AgentConfigView, error) {
	dir := filepath.Dir(s.configPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return AgentConfigView{}, err
	}
	tmp, err := os.CreateTemp(dir, ".agent-validate-*.yaml")
	if err != nil {
		return AgentConfigView{}, err
	}
	tmpPath := tmp.Name()
	_, writeErr := tmp.WriteString(rawYAML)
	closeErr := tmp.Close()
	defer os.Remove(tmpPath)
	if writeErr != nil {
		return AgentConfigView{}, writeErr
	}
	if closeErr != nil {
		return AgentConfigView{}, closeErr
	}
	if _, err := agent.LoadConfig(tmpPath); err != nil {
		return AgentConfigView{}, err
	}
	if err := os.Rename(tmpPath, s.configPath); err != nil {
		if err2 := os.WriteFile(s.configPath, []byte(rawYAML), 0600); err2 != nil {
			return AgentConfigView{}, err2
		}
	}
	return s.LoadConfigView(), nil
}

// TestRelay checks GET <server>/healthz connectivity.
func (s *AgentService) TestRelay(ctx context.Context, server string) error {
	if strings.TrimSpace(server) == "" {
		server = s.LoadConfigView().Config.Server
	}
	return checkRelayHealth(ctx, server)
}

// Start launches the foreground agent.Runner if not already running and Windows Service is not active.
func (s *AgentService) Start() error {
	svcStatus := s.platform.QueryService(agentServiceName)
	if svcStatus.Installed && (svcStatus.State == "running" || svcStatus.State == "start_pending") {
		return errors.New("logrelay-agent Windows service is currently running; stop the service before starting foreground mode")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return errors.New("foreground agent is already running")
	}
	cfg, err := agent.LoadConfig(s.configPath)
	if err != nil {
		return err
	}
	logPath := filepath.Join(cfg.Log.Dir, "agent.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	logger := &agentUILogger{service: s, file: logFile}
	runner := agent.NewRunner(cfg, logger)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.running = true
	s.cancel = cancel
	s.done = done
	s.startedAt = time.Now()
	s.lastError = ""
	s.runServer = cfg.Server
	s.runAgentID = cfg.AgentID

	s.appendLog(fmt.Sprintf("foreground agent starting (agent_id=%s, server=%s)", cfg.AgentID, cfg.Server))

	go func() {
		defer close(done)
		defer logFile.Close()
		err := runner.Run(ctx)
		s.mu.Lock()
		s.running = false
		s.cancel = nil
		if err != nil && !errors.Is(err, context.Canceled) {
			s.lastError = err.Error()
			s.appendLog("agent stopped with error: " + err.Error())
		} else {
			s.appendLog("foreground agent stopped")
		}
		s.mu.Unlock()
	}()
	return nil
}

// Stop stops the foreground agent.Runner and waits briefly for exit.
func (s *AgentService) Stop() error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	cancel := s.cancel
	done := s.done
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
	return nil
}

// IsRunning returns whether the foreground agent is active.
func (s *AgentService) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Status returns a complete Test Machine status snapshot.
func (s *AgentService) Status() AgentStatus {
	view := s.LoadConfigView()
	svcStatus := s.platform.QueryService(agentServiceName)
	auto, _ := s.platform.GetAutostart()

	s.mu.Lock()
	running := s.running
	lastErr := s.lastError
	startedAt := s.startedAt
	runServer := s.runServer
	runAgentID := s.runAgentID
	s.mu.Unlock()

	if !running {
		runServer = view.Config.Server
		runAgentID = view.Config.AgentID
	}

	return AgentStatus{
		ForegroundRunning: running,
		LastError:         lastErr,
		StartedAt:         startedAt,
		Server:            runServer,
		AgentID:           runAgentID,
		ConfigPath:        s.configPath,
		ConfigValid:       view.Exists && view.ValidationError == "",
		ConfigError:       view.ValidationError,
		Service:           svcStatus,
		Elevated:          s.platform.IsElevated(),
		Autostart:         auto,
		RecentLogs:        s.RecentLogs(),
	}
}

// RecentLogs returns buffered live logs, or falls back to tailing agent.log if buffer is empty.
func (s *AgentService) RecentLogs() []LogEntry {
	s.logMu.Lock()
	if len(s.logs) > 0 {
		out := append([]LogEntry(nil), s.logs...)
		s.logMu.Unlock()
		return out
	}
	s.logMu.Unlock()

	view := s.LoadConfigView()
	if view.Config.LogDir == "" {
		return []LogEntry{}
	}
	data, err := os.ReadFile(filepath.Join(view.Config.LogDir, "agent.log"))
	if err != nil {
		return []LogEntry{}
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(lines) > 100 {
		lines = lines[len(lines)-100:]
	}
	out := make([]LogEntry, 0, len(lines))
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out = append(out, LogEntry{Seq: int64(i + 1), Message: line})
	}
	return out
}

// SubscribeLogs subscribes to live agent log entries.
func (s *AgentService) SubscribeLogs() ([]LogEntry, <-chan LogEntry, func()) {
	ch := make(chan LogEntry, 64)
	s.logMu.Lock()
	initial := append([]LogEntry(nil), s.logs...)
	s.logSubs[ch] = struct{}{}
	s.logMu.Unlock()
	unsub := func() {
		s.logMu.Lock()
		delete(s.logSubs, ch)
		s.logMu.Unlock()
	}
	return initial, ch, unsub
}

// ServiceAction executes install/uninstall/start/stop on the logrelay-agent Windows service.
func (s *AgentService) ServiceAction(action string) error {
	switch action {
	case "install":
		if _, err := agent.LoadConfig(s.configPath); err != nil {
			return fmt.Errorf("agent.yaml must be valid before installing service: %w", err)
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		return s.platform.InstallService(agentServiceName, exe, s.configPath)
	case "uninstall":
		return s.platform.UninstallService(agentServiceName)
	case "start":
		if s.IsRunning() {
			return errors.New("foreground agent is running; stop foreground agent before starting Windows service")
		}
		return s.platform.StartService(agentServiceName)
	case "stop":
		return s.platform.StopService(agentServiceName)
	default:
		return fmt.Errorf("unknown service action: %s", action)
	}
}

func (s *AgentService) appendLog(msg string) {
	msg = strings.TrimRight(msg, "\r\n")
	if msg == "" {
		return
	}
	s.logMu.Lock()
	s.logSeq++
	entry := LogEntry{
		Seq:     s.logSeq,
		Time:    time.Now().Format("15:04:05"),
		Message: msg,
	}
	s.logs = append(s.logs, entry)
	if len(s.logs) > maxLogRingLines {
		s.logs = s.logs[len(s.logs)-maxLogRingLines:]
	}
	subs := make([]chan LogEntry, 0, len(s.logSubs))
	for ch := range s.logSubs {
		subs = append(subs, ch)
	}
	s.logMu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- entry:
		default:
		}
	}
}

type agentUILogger struct {
	service *AgentService
	file    *os.File
}

func (l *agentUILogger) Printf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if l.file != nil {
		_, _ = fmt.Fprintf(l.file, "%s %s\n", time.Now().Format("2006/01/02 15:04:05"), msg)
	}
	l.service.appendLog(msg)
}

func agentConfigToDTO(c agent.Config) AgentConfigDTO {
	targets := make([]DeployTargetDTO, 0, len(c.DeployTargets))
	names := make([]string, 0, len(c.DeployTargets))
	for name := range c.DeployTargets {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t := c.DeployTargets[name]
		timeout := "2m"
		if t.Timeout.Duration > 0 {
			timeout = t.Timeout.Duration.String()
		}
		targets = append(targets, DeployTargetDTO{
			Name:        name,
			Dir:         t.Dir,
			ServiceName: t.ServiceName,
			ProcessName: t.ProcessName,
			StartTask:   t.StartTask,
			BackupDir:   t.BackupDir,
			Preserve:    append([]string(nil), t.Preserve...),
			Timeout:     timeout,
		})
	}
	poll := "5s"
	if c.PollInterval.Duration > 0 {
		poll = c.PollInterval.Duration.String()
	}
	return AgentConfigDTO{
		Server:        c.Server,
		HasToken:      strings.TrimSpace(c.Token) != "",
		TokenPreview:  maskToken(c.Token),
		AgentID:       c.AgentID,
		PollInterval:  poll,
		WorkDir:       c.WorkDir,
		AllowPaths:    append([]string(nil), c.AllowPaths...),
		DeployTargets: targets,
		MaxFileMB:     c.MaxFileMB,
		MaxUploadMB:   c.MaxUploadMB,
		MaxTotalMB:    c.MaxTotalMB,
		LogDir:        c.Log.Dir,
		LogLevel:      c.Log.Level,
	}
}

func dtoToAgentConfig(d AgentConfigDTO, token string) agent.Config {
	pollDur, err := time.ParseDuration(strings.TrimSpace(d.PollInterval))
	if err != nil || pollDur <= 0 {
		pollDur = 5 * time.Second
	}
	cfg := agent.Config{
		Server:       strings.TrimSpace(d.Server),
		Token:        strings.TrimSpace(token),
		AgentID:      strings.TrimSpace(d.AgentID),
		PollInterval: config.Duration{Duration: pollDur},
		WorkDir:      strings.TrimSpace(d.WorkDir),
		AllowPaths:   cleanSlice(d.AllowPaths),
		MaxFileMB:    d.MaxFileMB,
		MaxUploadMB:  d.MaxUploadMB,
		MaxTotalMB:   d.MaxTotalMB,
		Log: agent.LogConfig{
			Dir:   strings.TrimSpace(d.LogDir),
			Level: strings.TrimSpace(d.LogLevel),
		},
	}
	if cfg.Log.Level == "" {
		cfg.Log.Level = "info"
	}
	if len(d.DeployTargets) > 0 {
		cfg.DeployTargets = make(map[string]agent.DeployTarget, len(d.DeployTargets))
		for _, t := range d.DeployTargets {
			name := strings.TrimSpace(t.Name)
			if name == "" {
				continue
			}
			td, err := time.ParseDuration(strings.TrimSpace(t.Timeout))
			if err != nil || td <= 0 {
				td = 2 * time.Minute
			}
			cfg.DeployTargets[name] = agent.DeployTarget{
				Dir:         strings.TrimSpace(t.Dir),
				ServiceName: strings.TrimSpace(t.ServiceName),
				ProcessName: strings.TrimSpace(t.ProcessName),
				StartTask:   strings.TrimSpace(t.StartTask),
				BackupDir:   strings.TrimSpace(t.BackupDir),
				Preserve:    cleanSlice(t.Preserve),
				Timeout:     config.Duration{Duration: td},
			}
		}
	}
	return cfg
}
