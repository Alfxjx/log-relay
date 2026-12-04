package relay

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"logrelay/internal/config"
	"logrelay/internal/proto"
)

type Retention struct {
	FilesDays int `yaml:"files_days"`
	TasksDays int `yaml:"tasks_days"`
}

type BillingConfig struct {
	Enabled             bool `yaml:"enabled"`
	MaxDownloadsPerFile int  `yaml:"max_downloads_per_file"`
}

type Config struct {
	Listen            string          `yaml:"listen"`
	DataDir           string          `yaml:"data_dir"`
	PublicURL         string          `yaml:"public_url"`
	AdminToken        string          `yaml:"admin_token"`
	AllowRegistration *bool           `yaml:"allow_registration"`
	Billing           BillingConfig   `yaml:"billing"`
	MaxUploadMB       int64           `yaml:"max_upload_mb"`
	MaxPending        config.Duration `yaml:"max_pending"`
	Lease             config.Duration `yaml:"lease"`
	PollWaitMax       config.Duration `yaml:"poll_wait_max"`
	ClientTokens      []string        `yaml:"client_tokens"`
	AgentTokens       []string        `yaml:"agent_tokens"`
	Retention         Retention       `yaml:"retention"`
}

func (c Config) RegistrationAllowed() bool {
	if c.AllowRegistration == nil {
		return true
	}
	return *c.AllowRegistration
}

func LoadConfig(path string) (Config, error) {
	allowReg := true
	cfg := Config{
		Listen:            "127.0.0.1:8080",
		DataDir:           "./relay-data",
		AllowRegistration: &allowReg,
		Billing:           BillingConfig{Enabled: false, MaxDownloadsPerFile: 20},
		MaxUploadMB:       500,
		MaxPending:        config.Duration{Duration: 30 * time.Minute},
		Lease:             config.Duration{Duration: 10 * time.Minute},
		PollWaitMax:       config.Duration{Duration: 60 * time.Second},
		Retention:         Retention{FilesDays: 7, TasksDays: 14},
	}
	if err := config.LoadOptional(path, &cfg); err != nil {
		return cfg, err
	}
	applyEnv(&cfg)
	if cfg.Billing.MaxDownloadsPerFile <= 0 {
		cfg.Billing.MaxDownloadsPerFile = 20
	}
	for _, token := range cfg.ClientTokens {
		if !proto.IsValidToken(token, proto.PrefixClient) {
			return cfg, errors.New("client_tokens must be valid 64-hex or lr_cli_ tokens")
		}
	}
	for _, token := range cfg.AgentTokens {
		if !proto.IsValidToken(token, proto.PrefixAgent) {
			return cfg, errors.New("agent_tokens must be valid 64-hex or lr_agt_ tokens")
		}
	}
	if cfg.MaxUploadMB <= 0 || cfg.Lease.Duration <= 0 || cfg.MaxPending.Duration <= 0 {
		return cfg, errors.New("upload size, lease and max_pending must be positive")
	}
	return cfg, nil
}

func applyEnv(cfg *Config) {
	if v := strings.TrimSpace(os.Getenv("LOGRELAY_LISTEN")); v != "" {
		cfg.Listen = v
	}
	if v := strings.TrimSpace(os.Getenv("LOGRELAY_DATA_DIR")); v != "" {
		cfg.DataDir = v
	}
	if v := strings.TrimSpace(os.Getenv("LOGRELAY_PUBLIC_URL")); v != "" {
		cfg.PublicURL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(os.Getenv("LOGRELAY_ADMIN_TOKEN")); v != "" {
		cfg.AdminToken = v
	}
	if v := strings.TrimSpace(os.Getenv("LOGRELAY_ALLOW_REGISTRATION")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.AllowRegistration = &b
		}
	}
	if v := strings.TrimSpace(os.Getenv("LOGRELAY_BILLING_ENABLED")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.Billing.Enabled = b
		}
	}
	if v := strings.TrimSpace(os.Getenv("LOGRELAY_MAX_UPLOAD_MB")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			cfg.MaxUploadMB = n
		}
	}
}

func Prepare(cfg Config) error {
	return os.MkdirAll(filepath.Join(cfg.DataDir, "files"), 0700)
}

func tokenTag(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}
