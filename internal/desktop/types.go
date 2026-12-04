package desktop

import "time"

// AppState describes the runtime state returned by GET /api/state.
type AppState struct {
	AuthRequired  bool   `json:"authRequired"`
	Authenticated bool   `json:"authenticated"`
	LocalClient   bool   `json:"localClient"`
	WebMode       bool   `json:"webMode"`
	ListenAddr    string `json:"listenAddr"`
	Mode          string `json:"mode"`
	Platform      string `json:"platform"`
	Elevated      bool   `json:"elevated"`
	AgentPath     string `json:"agentConfigPath,omitempty"`
}

// DevConfig stores UI preferences and masked token state for Dev Mode.
type DevConfig struct {
	Server       string `json:"server"`
	HasToken     bool   `json:"hasToken"`
	TokenPreview string `json:"tokenPreview,omitempty"`
	Token        string `json:"token,omitempty"`
	DefaultOut   string `json:"defaultOut"`
	LastMode     string `json:"lastMode,omitempty"`
}

// AgentAliasesDTO mirrors fetch.AgentAliases for JSON transport.
type AgentAliasesDTO struct {
	Default string            `json:"default"`
	Agents  map[string]string `json:"agents"`
}

// FetchPreset saves reusable fetch parameters for Dev Mode.
type FetchPreset struct {
	Name      string   `json:"name"`
	Agent     string   `json:"agent"`
	Paths     []string `json:"paths"`
	Since     string   `json:"since"`
	Include   []string `json:"include"`
	Out       string   `json:"out"`
	Sync      bool     `json:"sync"`
	NoExtract bool     `json:"noExtract"`
}

// FetchRequest triggers an asynchronous fetch_logs or sync job.
type FetchRequest struct {
	Agent     string   `json:"agent"`
	Paths     []string `json:"paths"`
	Since     string   `json:"since"`
	Include   []string `json:"include"`
	Out       string   `json:"out"`
	Sync      bool     `json:"sync"`
	NoExtract bool     `json:"noExtract"`
	WaitSec   int      `json:"waitSec,omitempty"`
}

// PushRequest triggers an asynchronous deploy_package job.
type PushRequest struct {
	Agent    string `json:"agent"`
	Target   string `json:"target"`
	FilePath string `json:"filePath"`
	WaitSec  int    `json:"waitSec,omitempty"`
}

// PingRequest triggers a ping task against a target agent.
type PingRequest struct {
	Agent   string `json:"agent"`
	WaitSec int    `json:"waitSec,omitempty"`
}

// JobSnapshot represents the current state and logs of an async Dev job.
type JobSnapshot struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Status     string    `json:"status"` // running, done, failed, canceled
	Summary    string    `json:"summary"`
	OutputDir  string    `json:"outputDir,omitempty"`
	ZipPath    string    `json:"zipPath,omitempty"`
	TaskID     string    `json:"taskId,omitempty"`
	Error      string    `json:"error,omitempty"`
	Lines      []string  `json:"lines"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt,omitempty"`
}

// DeployTargetDTO mirrors agent.DeployTarget for JSON transport.
type DeployTargetDTO struct {
	Name        string   `json:"name"`
	Dir         string   `json:"dir"`
	ServiceName string   `json:"serviceName"`
	ProcessName string   `json:"processName"`
	StartTask   string   `json:"startTask"`
	BackupDir   string   `json:"backupDir"`
	Preserve    []string `json:"preserve"`
	Timeout     string   `json:"timeout"`
}

// AgentConfigDTO mirrors agent.Config for structured UI editing.
type AgentConfigDTO struct {
	Server        string            `json:"server"`
	Token         string            `json:"token,omitempty"`
	HasToken      bool              `json:"hasToken"`
	TokenPreview  string            `json:"tokenPreview,omitempty"`
	AgentID       string            `json:"agentId"`
	PollInterval  string            `json:"pollInterval"`
	WorkDir       string            `json:"workDir"`
	AllowPaths    []string          `json:"allowPaths"`
	DeployTargets []DeployTargetDTO `json:"deployTargets"`
	MaxFileMB     int64             `json:"maxFileMb"`
	MaxUploadMB   int64             `json:"maxUploadMb"`
	MaxTotalMB    int64             `json:"maxTotalMb"`
	LogDir        string            `json:"logDir"`
	LogLevel      string            `json:"logLevel"`
}

// AgentConfigView wraps both structured and raw YAML views of agent.yaml.
type AgentConfigView struct {
	Path            string         `json:"path"`
	Exists          bool           `json:"exists"`
	ValidationError string         `json:"validationError,omitempty"`
	Config          AgentConfigDTO `json:"config"`
	RawYAML         string         `json:"rawYaml"`
}

// ServiceStatus describes the Windows Service state for logrelay-agent.
type ServiceStatus struct {
	Supported  bool   `json:"supported"`
	Installed  bool   `json:"installed"`
	State      string `json:"state"` // not_installed, stopped, running, start_pending, stop_pending, unknown, unsupported
	Executable string `json:"executable,omitempty"`
	Error      string `json:"error,omitempty"`
}

// AgentStatus summarizes the Test Machine runtime status.
type AgentStatus struct {
	ForegroundRunning bool          `json:"foregroundRunning"`
	LastError         string        `json:"lastError,omitempty"`
	StartedAt         time.Time     `json:"startedAt,omitempty"`
	Server            string        `json:"server,omitempty"`
	AgentID           string        `json:"agentId,omitempty"`
	ConfigPath        string        `json:"configPath"`
	ConfigValid       bool          `json:"configValid"`
	ConfigError       string        `json:"configError,omitempty"`
	Service           ServiceStatus `json:"service"`
	Elevated          bool          `json:"elevated"`
	Autostart         bool          `json:"autostart"`
	RecentLogs        []LogEntry    `json:"recentLogs"`
}

// LogEntry represents a single timestamped log line for SSE streaming.
type LogEntry struct {
	Seq     int64  `json:"seq"`
	Time    string `json:"time"`
	Message string `json:"message"`
}
