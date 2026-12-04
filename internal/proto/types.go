package proto

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	TypeCollect = "collect_logs"
	TypePing    = "ping"
	TypeDeploy  = "deploy_package"

	Pending = "pending"
	Claimed = "claimed"
	Done    = "done"
	Failed  = "failed"
	Expired = "expired"

	PrefixClient = "lr_cli_"
	PrefixAgent  = "lr_agt_"
)

var (
	hex64Pattern       = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
	prefixedHexPattern = regexp.MustCompile(`^lr_(cli|agt)_[a-fA-F0-9]{64}$`)
)

// IsValidToken accepts either prefixed SaaS tokens (lr_cli_/lr_agt_ + 64 hex) or legacy 64-hex tokens.
func IsValidToken(token, prefix string) bool {
	if hex64Pattern.MatchString(token) {
		return true
	}
	if prefix != "" && strings.HasPrefix(token, prefix) {
		return hex64Pattern.MatchString(strings.TrimPrefix(token, prefix))
	}
	return prefixedHexPattern.MatchString(token)
}

type Task struct {
	ID            string          `json:"task_id"`
	Type          string          `json:"type"`
	Params        json.RawMessage `json:"params"`
	TargetAgentID string          `json:"target_agent_id,omitempty"`
	Status        string          `json:"status"`
	Error         string          `json:"error,omitempty"`
	FileID        string          `json:"file_id,omitempty"`
	FileSize      int64           `json:"file_size,omitempty"`
	SHA256        string          `json:"sha256,omitempty"`
	FilesCount    int             `json:"files_count,omitempty"`
	SkippedCount  int             `json:"skipped_count,omitempty"`
	ClaimedBy     string          `json:"claimed_by,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	FinishedAt    *time.Time      `json:"finished_at,omitempty"`
}

type CreateTask struct {
	Type          string          `json:"type"`
	Params        json.RawMessage `json:"params,omitempty"`
	TargetAgentID string          `json:"target_agent_id,omitempty"`
	ClientNonce   string          `json:"client_nonce"`
}

type Lease struct {
	TaskID     string          `json:"task_id"`
	Type       string          `json:"type"`
	Params     json.RawMessage `json:"params"`
	ClaimToken string          `json:"claim_token"`
	LeaseUntil time.Time       `json:"lease_until"`
}

type NextTask struct {
	Task *Lease `json:"task"`
}

type ResultMeta struct {
	Error        string `json:"error,omitempty"`
	AgentVersion string `json:"agent_version,omitempty"`
	FilesCount   int    `json:"files_count,omitempty"`
	SkippedCount int    `json:"skipped_count,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
}

type DeployParams struct {
	FileID string `json:"file_id"`
	SHA256 string `json:"sha256"`
	Target string `json:"target"`
}

type UploadedFile struct {
	FileID string `json:"file_id"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Result struct {
	FileID string `json:"file_id,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

type ErrorResponse struct {
	Error string `json:"error"`
}

func WriteJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func WriteError(w http.ResponseWriter, status int, message string) {
	WriteJSON(w, status, ErrorResponse{Error: message})
}

func Wait(value string, maximum time.Duration) time.Duration {
	if value == "" {
		return 25 * time.Second
	}
	seconds, err := strconv.Atoi(strings.TrimSuffix(value, "s"))
	if err != nil || seconds < 0 {
		return 25 * time.Second
	}
	d := time.Duration(seconds) * time.Second
	if d > maximum {
		return maximum
	}
	return d
}

func CheckCreate(task CreateTask) error {
	if task.Type != TypePing && task.Type != TypeCollect && task.Type != TypeDeploy {
		return errors.New("type must be ping, collect_logs, or deploy_package")
	}
	if len(task.ClientNonce) < 16 || len(task.ClientNonce) > 128 {
		return errors.New("client_nonce must contain 16 to 128 characters")
	}
	if len(strings.TrimSpace(task.TargetAgentID)) > 64 {
		return errors.New("target_agent_id must be at most 64 characters")
	}
	if task.Type == TypePing && len(task.Params) != 0 && string(task.Params) != "{}" {
		return errors.New("ping does not accept params")
	}
	if len(task.Params) > 64*1024 {
		return fmt.Errorf("params exceeds 64 KiB")
	}
	if task.Type == TypeDeploy {
		if strings.TrimSpace(task.TargetAgentID) == "" {
			return errors.New("deploy_package requires target_agent_id")
		}
		if len(task.Params) == 0 {
			return errors.New("deploy_package requires params")
		}
		var dp DeployParams
		if err := json.Unmarshal(task.Params, &dp); err != nil {
			return fmt.Errorf("invalid deploy_package params: %w", err)
		}
		dp.FileID = strings.TrimSpace(dp.FileID)
		dp.Target = strings.TrimSpace(dp.Target)
		if dp.FileID == "" || len(dp.FileID) > 64 {
			return errors.New("deploy_package file_id must be 1 to 64 characters")
		}
		if !hex64Pattern.MatchString(dp.SHA256) {
			return errors.New("deploy_package sha256 must be 64 hexadecimal characters")
		}
		if dp.Target == "" || len(dp.Target) > 64 || strings.ContainsAny(dp.Target, "/\\") || strings.Contains(dp.Target, "..") {
			return errors.New("deploy_package target is invalid")
		}
	}
	return nil
}
