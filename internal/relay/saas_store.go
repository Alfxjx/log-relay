package relay

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"logrelay/internal/proto"
)

var (
	ErrEmailExists          = errors.New("email already registered")
	ErrInvalidCredentials   = errors.New("invalid email or password")
	ErrQuotaExceeded        = errors.New("monthly traffic quota exceeded")
	ErrAgentLimitExceeded   = errors.New("agent limit reached for current plan")
	ErrDownloadLimitReached = errors.New("file download limit reached")
	ErrInvalidCode          = errors.New("invalid or already redeemed code")
	ErrInvalidPlan          = errors.New("invalid plan")
)

type User struct {
	ID        string    `json:"user_id"`
	Email     string    `json:"email"`
	IsAdmin   bool      `json:"is_admin"`
	TenantID  string    `json:"tenant_id"`
	CreatedAt time.Time `json:"created_at"`
}

type Plan struct {
	ID            string `json:"plan_id"`
	Name          string `json:"name"`
	MonthlyBytes  int64  `json:"monthly_bytes"`
	MaxAgents     int    `json:"max_agents"`
	MaxUploadMB   int64  `json:"max_upload_mb"`
	RetentionDays int    `json:"retention_days"`
	PriceFen      int    `json:"price_fen"`
}

type AgentInfo struct {
	ID        string     `json:"agent_id"`
	TenantID  string     `json:"tenant_id"`
	Name      string     `json:"name"`
	Hostname  string     `json:"hostname"`
	Version   string     `json:"agent_version"`
	Platform  string     `json:"os_arch"`
	LastSeen  *time.Time `json:"last_seen_at,omitempty"`
	Online    bool       `json:"online"`
	CreatedAt time.Time  `json:"created_at"`
}

type TokenInfo struct {
	ID        string     `json:"token_id"`
	Role      string     `json:"role"`
	Name      string     `json:"name"`
	Prefix    string     `json:"token_prefix"`
	AgentID   string     `json:"agent_id,omitempty"`
	LastUsed  *time.Time `json:"last_used_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type UsageLedgerEntry struct {
	ID        string    `json:"ledger_id"`
	TaskID    string    `json:"task_id"`
	FileID    string    `json:"file_id"`
	Bytes     int64     `json:"bytes"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
}

type BillingOverview struct {
	TenantID       string             `json:"tenant_id"`
	TenantName     string             `json:"tenant_name"`
	EffectivePlan  Plan               `json:"effective_plan"`
	PlanExpiresAt  *time.Time         `json:"plan_expires_at,omitempty"`
	Month          string             `json:"month"`
	UsedBytes      int64              `json:"used_bytes"`
	TasksCount     int                `json:"tasks_count"`
	BonusBytes     int64              `json:"bonus_bytes"`
	RemainingBytes int64              `json:"remaining_bytes"`
	ActiveAgents   int                `json:"active_agents"`
	Plans          []Plan             `json:"plans"`
	RecentLedger   []UsageLedgerEntry `json:"recent_ledger"`
}

type TenantSummary struct {
	TenantID      string     `json:"tenant_id"`
	Name          string     `json:"name"`
	OwnerEmail    string     `json:"owner_email"`
	PlanID        string     `json:"plan_id"`
	PlanExpiresAt *time.Time `json:"plan_expires_at,omitempty"`
	BonusBytes    int64      `json:"bonus_bytes"`
	UsedBytes     int64      `json:"used_bytes"`
	ActiveAgents  int        `json:"active_agents"`
	CreatedAt     time.Time  `json:"created_at"`
}

type RedemptionCode struct {
	Code             string     `json:"code"`
	Kind             string     `json:"kind"`
	PlanID           string     `json:"plan_id,omitempty"`
	DurationDays     int        `json:"duration_days,omitempty"`
	BonusBytes       int64      `json:"bonus_bytes,omitempty"`
	RedeemedByTenant string     `json:"redeemed_by_tenant,omitempty"`
	RedeemedAt       *time.Time `json:"redeemed_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

type AuthPrincipal struct {
	TenantID string
	Role     string
	AgentID  string
	TokenID  string
	TokenTag string
}

func (s *Store) initSaaSSchema() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS users (
 user_id TEXT PRIMARY KEY, email TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL,
 is_admin INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
 session_hash TEXT PRIMARY KEY, user_id TEXT NOT NULL, tenant_id TEXT NOT NULL,
 expires_at INTEGER NOT NULL, created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS plans (
 plan_id TEXT PRIMARY KEY, name TEXT NOT NULL, monthly_bytes INTEGER NOT NULL,
 max_agents INTEGER NOT NULL, max_upload_mb INTEGER NOT NULL, retention_days INTEGER NOT NULL, price_fen INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS tenants (
 tenant_id TEXT PRIMARY KEY, owner_user_id TEXT NOT NULL, name TEXT NOT NULL,
 plan_id TEXT NOT NULL DEFAULT 'free', plan_expires_at INTEGER NOT NULL DEFAULT 0,
 bonus_bytes INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS agents (
 agent_id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, name TEXT NOT NULL,
 hostname TEXT NOT NULL DEFAULT '', agent_version TEXT NOT NULL DEFAULT '', os_arch TEXT NOT NULL DEFAULT '',
 last_seen_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agents_tenant ON agents(tenant_id);
CREATE TABLE IF NOT EXISTS api_tokens (
 token_id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, role TEXT NOT NULL, name TEXT NOT NULL,
 token_prefix TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE, agent_id TEXT NOT NULL DEFAULT '',
 revoked_at INTEGER NOT NULL DEFAULT 0, last_used_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tokens_tenant ON api_tokens(tenant_id, role);
CREATE TABLE IF NOT EXISTS usage_monthly (
 tenant_id TEXT NOT NULL, month TEXT NOT NULL, used_bytes INTEGER NOT NULL DEFAULT 0,
 tasks_count INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(tenant_id, month)
);
CREATE TABLE IF NOT EXISTS usage_ledger (
 ledger_id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, task_id TEXT NOT NULL, file_id TEXT NOT NULL,
 bytes INTEGER NOT NULL, source TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ledger_tenant ON usage_ledger(tenant_id, created_at DESC);
CREATE TABLE IF NOT EXISTS redemption_codes (
 code TEXT PRIMARY KEY, kind TEXT NOT NULL, plan_id TEXT NOT NULL DEFAULT '',
 duration_days INTEGER NOT NULL DEFAULT 0, bonus_bytes INTEGER NOT NULL DEFAULT 0,
 redeemed_by_tenant TEXT NOT NULL DEFAULT '', redeemed_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL
);
`)
	if err != nil {
		return err
	}
	const gib int64 = 1024 * 1024 * 1024
	seedPlans := []Plan{
		{ID: "free", Name: "Free", MonthlyBytes: 1 * gib, MaxAgents: 2, MaxUploadMB: 100, RetentionDays: 1, PriceFen: 0},
		{ID: "pro", Name: "Pro", MonthlyBytes: 20 * gib, MaxAgents: 10, MaxUploadMB: 500, RetentionDays: 7, PriceFen: 2900},
		{ID: "team", Name: "Team", MonthlyBytes: 200 * gib, MaxAgents: 50, MaxUploadMB: 2048, RetentionDays: 30, PriceFen: 19900},
	}
	for _, p := range seedPlans {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO plans(plan_id,name,monthly_bytes,max_agents,max_upload_mb,retention_days,price_fen) VALUES(?,?,?,?,?,?,?)`,
			p.ID, p.Name, p.MonthlyBytes, p.MaxAgents, p.MaxUploadMB, p.RetentionDays, p.PriceFen); err != nil {
			return err
		}
	}
	_, err = s.db.Exec(`INSERT OR IGNORE INTO tenants(tenant_id,owner_user_id,name,plan_id,plan_expires_at,bonus_bytes,created_at) VALUES('default','system','Default Self-Host','free',0,0,?)`, time.Now().Unix())
	return err
}

func currentMonth(now time.Time) string {
	return now.UTC().Format("2006-01")
}

func (s *Store) RegisterUser(ctx context.Context, email, passwordHash, tenantName string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !strings.Contains(email, "@") {
		return User{}, errors.New("valid email is required")
	}
	if strings.TrimSpace(tenantName) == "" {
		tenantName = strings.Split(email, "@")[0] + "'s Workspace"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()

	var existing string
	if err := tx.QueryRowContext(ctx, "SELECT user_id FROM users WHERE email=?", email).Scan(&existing); err == nil {
		return User{}, ErrEmailExists
	} else if !errors.Is(err, sql.ErrNoRows) {
		return User{}, err
	}
	var userCount int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&userCount); err != nil {
		return User{}, err
	}
	isAdmin := userCount == 0
	now := time.Now().Unix()
	userID := ID()
	tenantID := ID()
	adminInt := 0
	if isAdmin {
		adminInt = 1
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO users(user_id,email,password_hash,is_admin,created_at) VALUES(?,?,?,?,?)",
		userID, email, passwordHash, adminInt, now); err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO tenants(tenant_id,owner_user_id,name,plan_id,plan_expires_at,bonus_bytes,created_at) VALUES(?,?,?,'free',0,0,?)",
		tenantID, userID, tenantName, now); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return User{ID: userID, Email: email, IsAdmin: isAdmin, TenantID: tenantID, CreatedAt: parseTime(now)}, nil
}

func (s *Store) AuthenticateUser(ctx context.Context, email, password string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var user User
	var hash string
	var adminInt int
	var created int64
	err := s.db.QueryRowContext(ctx, `SELECT u.user_id,u.email,u.password_hash,u.is_admin,u.created_at,t.tenant_id
 FROM users u JOIN tenants t ON t.owner_user_id=u.user_id WHERE u.email=? LIMIT 1`, email).
		Scan(&user.ID, &user.Email, &hash, &adminInt, &created, &user.TenantID)
	if errors.Is(err, sql.ErrNoRows) || !VerifyPassword(hash, password) {
		return User{}, ErrInvalidCredentials
	}
	if err != nil {
		return User{}, err
	}
	user.IsAdmin = adminInt == 1
	user.CreatedAt = parseTime(created)
	return user, nil
}

func (s *Store) CreateSession(ctx context.Context, userID, tenantID string) (string, error) {
	raw := randomToken()
	hash := tokenTag(raw)
	now := time.Now()
	_, err := s.db.ExecContext(ctx, "INSERT INTO sessions(session_hash,user_id,tenant_id,expires_at,created_at) VALUES(?,?,?,?,?)",
		hash, userID, tenantID, now.Add(sessionTTL).Unix(), now.Unix())
	return raw, err
}

func (s *Store) GetSessionUser(ctx context.Context, rawToken string) (User, error) {
	if rawToken == "" {
		return User{}, ErrNotFound
	}
	var user User
	var adminInt int
	var created, expires int64
	err := s.db.QueryRowContext(ctx, `SELECT u.user_id,u.email,u.is_admin,u.created_at,s.tenant_id,s.expires_at
 FROM sessions s JOIN users u ON u.user_id=s.user_id WHERE s.session_hash=?`, tokenTag(rawToken)).
		Scan(&user.ID, &user.Email, &adminInt, &created, &user.TenantID, &expires)
	if errors.Is(err, sql.ErrNoRows) || expires < time.Now().Unix() {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	user.IsAdmin = adminInt == 1
	user.CreatedAt = parseTime(created)
	return user, nil
}

func (s *Store) DeleteSession(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE session_hash=?", tokenTag(rawToken))
	return err
}

func (s *Store) AuthenticateToken(ctx context.Context, rawToken, role string) (AuthPrincipal, error) {
	tag := tokenTag(rawToken)
	var p AuthPrincipal
	err := s.db.QueryRowContext(ctx, `SELECT token_id,tenant_id,role,agent_id FROM api_tokens WHERE token_hash=? AND role=? AND revoked_at=0`,
		tag, role).Scan(&p.TokenID, &p.TenantID, &p.Role, &p.AgentID)
	if errors.Is(err, sql.ErrNoRows) {
		return AuthPrincipal{}, ErrNotFound
	}
	if err != nil {
		return AuthPrincipal{}, err
	}
	p.TokenTag = tag
	_, _ = s.db.ExecContext(ctx, "UPDATE api_tokens SET last_used_at=? WHERE token_id=?", time.Now().Unix(), p.TokenID)
	return p, nil
}

func (s *Store) CreateAgentWithToken(ctx context.Context, tenantID, name string, enforceBilling bool) (AgentInfo, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return AgentInfo{}, "", errors.New("agent name is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AgentInfo{}, "", err
	}
	defer tx.Rollback()

	if enforceBilling {
		plan, _, _, err := s.effectivePlanTx(ctx, tx, tenantID, time.Now())
		if err != nil {
			return AgentInfo{}, "", err
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM agents WHERE tenant_id=?", tenantID).Scan(&count); err != nil {
			return AgentInfo{}, "", err
		}
		if count >= plan.MaxAgents {
			return AgentInfo{}, "", ErrAgentLimitExceeded
		}
	}
	now := time.Now().Unix()
	agentID := ID()
	tokenID := ID()
	rawToken := proto.PrefixAgent + randomToken()
	prefix := rawToken[:14] + "..."
	if _, err := tx.ExecContext(ctx, `INSERT INTO agents(agent_id,tenant_id,name,created_at) VALUES(?,?,?,?)`,
		agentID, tenantID, name, now); err != nil {
		return AgentInfo{}, "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO api_tokens(token_id,tenant_id,role,name,token_prefix,token_hash,agent_id,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		tokenID, tenantID, "agent", "agent:"+name, prefix, tokenTag(rawToken), agentID, now); err != nil {
		return AgentInfo{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return AgentInfo{}, "", err
	}
	return AgentInfo{ID: agentID, TenantID: tenantID, Name: name, CreatedAt: parseTime(now)}, rawToken, nil
}

func (s *Store) ListAgents(ctx context.Context, tenantID string) ([]AgentInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT agent_id,tenant_id,name,hostname,agent_version,os_arch,last_seen_at,created_at FROM agents WHERE tenant_id=? ORDER BY created_at DESC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now()
	list := make([]AgentInfo, 0)
	for rows.Next() {
		var a AgentInfo
		var seen, created int64
		if err := rows.Scan(&a.ID, &a.TenantID, &a.Name, &a.Hostname, &a.Version, &a.Platform, &seen, &created); err != nil {
			return nil, err
		}
		a.CreatedAt = parseTime(created)
		if seen > 0 {
			t := parseTime(seen)
			a.LastSeen = &t
			a.Online = now.Sub(t) < 90*time.Second
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

func (s *Store) DeleteAgent(ctx context.Context, tenantID, agentID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "DELETE FROM agents WHERE tenant_id=? AND agent_id=?", tenantID, agentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "UPDATE api_tokens SET revoked_at=? WHERE tenant_id=? AND agent_id=? AND revoked_at=0",
		time.Now().Unix(), tenantID, agentID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) TouchAgent(ctx context.Context, tenantID, agentID, hostname, version, platform string) {
	if agentID == "" {
		return
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE agents SET last_seen_at=?,
 hostname=CASE WHEN ?!='' THEN ? ELSE hostname END,
 agent_version=CASE WHEN ?!='' THEN ? ELSE agent_version END,
 os_arch=CASE WHEN ?!='' THEN ? ELSE os_arch END
 WHERE tenant_id=? AND agent_id=?`,
		time.Now().Unix(), hostname, hostname, version, version, platform, platform, tenantID, agentID)
}

func (s *Store) CreateClientToken(ctx context.Context, tenantID, name string) (TokenInfo, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "cli-token"
	}
	now := time.Now().Unix()
	tokenID := ID()
	raw := proto.PrefixClient + randomToken()
	prefix := raw[:14] + "..."
	_, err := s.db.ExecContext(ctx, `INSERT INTO api_tokens(token_id,tenant_id,role,name,token_prefix,token_hash,created_at) VALUES(?,?,?,?,?,?,?)`,
		tokenID, tenantID, "client", name, prefix, tokenTag(raw), now)
	if err != nil {
		return TokenInfo{}, "", err
	}
	return TokenInfo{ID: tokenID, Role: "client", Name: name, Prefix: prefix, CreatedAt: parseTime(now)}, raw, nil
}

func (s *Store) ListClientTokens(ctx context.Context, tenantID string) ([]TokenInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT token_id,role,name,token_prefix,agent_id,last_used_at,created_at
 FROM api_tokens WHERE tenant_id=? AND role='client' AND revoked_at=0 ORDER BY created_at DESC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]TokenInfo, 0)
	for rows.Next() {
		var t TokenInfo
		var used, created int64
		if err := rows.Scan(&t.ID, &t.Role, &t.Name, &t.Prefix, &t.AgentID, &used, &created); err != nil {
			return nil, err
		}
		t.CreatedAt = parseTime(created)
		if used > 0 {
			u := parseTime(used)
			t.LastUsed = &u
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

func (s *Store) RevokeToken(ctx context.Context, tenantID, tokenID string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE api_tokens SET revoked_at=? WHERE tenant_id=? AND token_id=? AND revoked_at=0",
		time.Now().Unix(), tenantID, tokenID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) effectivePlanTx(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, tenantID string, now time.Time) (Plan, int64, int64, error) {
	var planID string
	var expiresAt, bonusBytes int64
	err := q.QueryRowContext(ctx, "SELECT plan_id,plan_expires_at,bonus_bytes FROM tenants WHERE tenant_id=?", tenantID).
		Scan(&planID, &expiresAt, &bonusBytes)
	if err != nil {
		return Plan{}, 0, 0, err
	}
	if planID != "free" && expiresAt > 0 && expiresAt < now.Unix() {
		planID = "free"
	}
	var p Plan
	err = q.QueryRowContext(ctx, "SELECT plan_id,name,monthly_bytes,max_agents,max_upload_mb,retention_days,price_fen FROM plans WHERE plan_id=?", planID).
		Scan(&p.ID, &p.Name, &p.MonthlyBytes, &p.MaxAgents, &p.MaxUploadMB, &p.RetentionDays, &p.PriceFen)
	return p, expiresAt, bonusBytes, err
}

func (s *Store) EffectivePlan(ctx context.Context, tenantID string) (Plan, error) {
	p, _, _, err := s.effectivePlanTx(ctx, s.db, tenantID, time.Now())
	return p, err
}

func (s *Store) CheckQuotaForTask(ctx context.Context, tenantID string) error {
	now := time.Now()
	plan, _, bonusBytes, err := s.effectivePlanTx(ctx, s.db, tenantID, now)
	if err != nil {
		return err
	}
	var used int64
	_ = s.db.QueryRowContext(ctx, "SELECT COALESCE(used_bytes,0) FROM usage_monthly WHERE tenant_id=? AND month=?", tenantID, currentMonth(now)).Scan(&used)
	planRemain := plan.MonthlyBytes - used
	if planRemain < 0 {
		planRemain = 0
	}
	if planRemain+bonusBytes <= 0 {
		return ErrQuotaExceeded
	}
	return nil
}

func (s *Store) PublishResultAndBill(ctx context.Context, tenantID, taskID, agentID, claimToken string, meta proto.ResultMeta, file File, enforceBilling bool, defaultRetentionDays int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now()
	nowUnix := now.Unix()
	result, err := tx.ExecContext(ctx, `UPDATE tasks SET status='done',file_id=?,error='',finished_at=?,files_count=?,skipped_count=?
 WHERE task_id=? AND tenant_id=? AND status='claimed' AND claimed_by=? AND claim_token=? AND lease_until>=?`,
		file.ID, nowUnix, meta.FilesCount, meta.SkippedCount, taskID, tenantID, agentID, claimToken, nowUnix)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrClaim
	}

	retentionDays := defaultRetentionDays
	if enforceBilling {
		plan, _, _, err := s.effectivePlanTx(ctx, tx, tenantID, now)
		if err == nil && plan.RetentionDays > 0 {
			retentionDays = plan.RetentionDays
		}
	}
	if retentionDays <= 0 {
		retentionDays = 7
	}
	expiresAt := now.Add(time.Duration(retentionDays) * 24 * time.Hour).Unix()

	if _, err := tx.ExecContext(ctx, "INSERT INTO files(file_id,tenant_id,task_id,sha256,size,created_at,expires_at,download_count) VALUES(?,?,?,?,?,?,?,0)",
		file.ID, tenantID, taskID, file.SHA256, file.Size, file.CreatedAt.Unix(), expiresAt); err != nil {
		return err
	}

	month := currentMonth(now)
	var prevUsed int64
	err = tx.QueryRowContext(ctx, "SELECT used_bytes FROM usage_monthly WHERE tenant_id=? AND month=?", tenantID, month).Scan(&prevUsed)
	if errors.Is(err, sql.ErrNoRows) {
		prevUsed = 0
	} else if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_monthly(tenant_id,month,used_bytes,tasks_count) VALUES(?,?,?,1)
 ON CONFLICT(tenant_id,month) DO UPDATE SET used_bytes=used_bytes+excluded.used_bytes, tasks_count=tasks_count+1`,
		tenantID, month, file.Size); err != nil {
		return err
	}

	if enforceBilling {
		plan, _, bonusBytes, err := s.effectivePlanTx(ctx, tx, tenantID, now)
		if err != nil {
			return err
		}
		planRemain := plan.MonthlyBytes - prevUsed
		if planRemain < 0 {
			planRemain = 0
		}
		source := "plan"
		if file.Size > planRemain {
			overflow := file.Size - planRemain
			deduct := overflow
			if deduct > bonusBytes {
				deduct = bonusBytes
			}
			if deduct > 0 {
				if _, err := tx.ExecContext(ctx, "UPDATE tenants SET bonus_bytes=bonus_bytes-? WHERE tenant_id=?", deduct, tenantID); err != nil {
					return err
				}
			}
			if planRemain == 0 {
				source = "bonus"
			} else {
				source = "plan+bonus"
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_ledger(ledger_id,tenant_id,task_id,file_id,bytes,source,created_at) VALUES(?,?,?,?,?,?,?)`,
			ID(), tenantID, taskID, file.ID, file.Size, source, nowUnix); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Store) GetTenantBilling(ctx context.Context, tenantID string) (BillingOverview, error) {
	now := time.Now()
	month := currentMonth(now)
	var out BillingOverview
	out.TenantID = tenantID
	out.Month = month

	if err := s.db.QueryRowContext(ctx, "SELECT name FROM tenants WHERE tenant_id=?", tenantID).Scan(&out.TenantName); err != nil {
		return out, err
	}
	plan, expiresAt, bonusBytes, err := s.effectivePlanTx(ctx, s.db, tenantID, now)
	if err != nil {
		return out, err
	}
	out.EffectivePlan = plan
	out.BonusBytes = bonusBytes
	if expiresAt > 0 {
		t := parseTime(expiresAt)
		out.PlanExpiresAt = &t
	}
	_ = s.db.QueryRowContext(ctx, "SELECT used_bytes,tasks_count FROM usage_monthly WHERE tenant_id=? AND month=?", tenantID, month).
		Scan(&out.UsedBytes, &out.TasksCount)
	planRemain := plan.MonthlyBytes - out.UsedBytes
	if planRemain < 0 {
		planRemain = 0
	}
	out.RemainingBytes = planRemain + bonusBytes
	_ = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM agents WHERE tenant_id=?", tenantID).Scan(&out.ActiveAgents)

	pRows, err := s.db.QueryContext(ctx, "SELECT plan_id,name,monthly_bytes,max_agents,max_upload_mb,retention_days,price_fen FROM plans ORDER BY price_fen ASC")
	if err != nil {
		return out, err
	}
	for pRows.Next() {
		var p Plan
		if err := pRows.Scan(&p.ID, &p.Name, &p.MonthlyBytes, &p.MaxAgents, &p.MaxUploadMB, &p.RetentionDays, &p.PriceFen); err == nil {
			out.Plans = append(out.Plans, p)
		}
	}
	pRows.Close()

	lRows, err := s.db.QueryContext(ctx, "SELECT ledger_id,task_id,file_id,bytes,source,created_at FROM usage_ledger WHERE tenant_id=? ORDER BY created_at DESC LIMIT 20", tenantID)
	if err != nil {
		return out, err
	}
	out.RecentLedger = make([]UsageLedgerEntry, 0)
	for lRows.Next() {
		var e UsageLedgerEntry
		var created int64
		if err := lRows.Scan(&e.ID, &e.TaskID, &e.FileID, &e.Bytes, &e.Source, &created); err == nil {
			e.CreatedAt = parseTime(created)
			out.RecentLedger = append(out.RecentLedger, e)
		}
	}
	lRows.Close()
	return out, nil
}

func (s *Store) RedeemCode(ctx context.Context, tenantID, code string) (RedemptionCode, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return RedemptionCode{}, ErrInvalidCode
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RedemptionCode{}, err
	}
	defer tx.Rollback()

	var c RedemptionCode
	var redeemedAt, created int64
	err = tx.QueryRowContext(ctx, `SELECT code,kind,plan_id,duration_days,bonus_bytes,redeemed_by_tenant,redeemed_at,created_at
 FROM redemption_codes WHERE code=?`, code).
		Scan(&c.Code, &c.Kind, &c.PlanID, &c.DurationDays, &c.BonusBytes, &c.RedeemedByTenant, &redeemedAt, &created)
	if errors.Is(err, sql.ErrNoRows) || c.RedeemedByTenant != "" {
		return RedemptionCode{}, ErrInvalidCode
	}
	if err != nil {
		return RedemptionCode{}, err
	}

	now := time.Now()
	switch c.Kind {
	case "plan":
		var curPlan string
		var curExp int64
		if err := tx.QueryRowContext(ctx, "SELECT plan_id,plan_expires_at FROM tenants WHERE tenant_id=?", tenantID).Scan(&curPlan, &curExp); err != nil {
			return RedemptionCode{}, err
		}
		base := now
		if curPlan == c.PlanID && curExp > now.Unix() {
			base = time.Unix(curExp, 0)
		}
		newExp := base.Add(time.Duration(c.DurationDays) * 24 * time.Hour).Unix()
		if _, err := tx.ExecContext(ctx, "UPDATE tenants SET plan_id=?,plan_expires_at=? WHERE tenant_id=?", c.PlanID, newExp, tenantID); err != nil {
			return RedemptionCode{}, err
		}
	case "traffic":
		if _, err := tx.ExecContext(ctx, "UPDATE tenants SET bonus_bytes=bonus_bytes+? WHERE tenant_id=?", c.BonusBytes, tenantID); err != nil {
			return RedemptionCode{}, err
		}
	default:
		return RedemptionCode{}, ErrInvalidCode
	}

	if _, err := tx.ExecContext(ctx, "UPDATE redemption_codes SET redeemed_by_tenant=?,redeemed_at=? WHERE code=?", tenantID, now.Unix(), c.Code); err != nil {
		return RedemptionCode{}, err
	}
	if err := tx.Commit(); err != nil {
		return RedemptionCode{}, err
	}
	nowUTC := now.UTC()
	c.RedeemedByTenant = tenantID
	c.RedeemedAt = &nowUTC
	c.CreatedAt = parseTime(created)
	return c, nil
}

func generateCodeString() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	h := strings.ToUpper(hex.EncodeToString(b[:]))
	return fmt.Sprintf("LR-%s-%s-%s", h[0:4], h[4:8], h[8:12])
}

func (s *Store) AdminCreateCodes(ctx context.Context, kind, planID string, durationDays int, bonusGB int64, count int) ([]RedemptionCode, error) {
	if count <= 0 || count > 100 {
		count = 1
	}
	if kind == "plan" {
		if planID != "pro" && planID != "team" {
			return nil, ErrInvalidPlan
		}
		if durationDays <= 0 {
			durationDays = 30
		}
		bonusGB = 0
	} else if kind == "traffic" {
		if bonusGB <= 0 {
			return nil, errors.New("bonus_gb must be positive")
		}
		planID = ""
		durationDays = 0
	} else {
		return nil, errors.New("kind must be plan or traffic")
	}

	bonusBytes := bonusGB * 1024 * 1024 * 1024
	now := time.Now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	codes := make([]RedemptionCode, 0, count)
	for range count {
		code := generateCodeString()
		if _, err := tx.ExecContext(ctx, `INSERT INTO redemption_codes(code,kind,plan_id,duration_days,bonus_bytes,created_at) VALUES(?,?,?,?,?,?)`,
			code, kind, planID, durationDays, bonusBytes, now); err != nil {
			return nil, err
		}
		codes = append(codes, RedemptionCode{
			Code:         code,
			Kind:         kind,
			PlanID:       planID,
			DurationDays: durationDays,
			BonusBytes:   bonusBytes,
			CreatedAt:    parseTime(now),
		})
	}
	return codes, tx.Commit()
}

func (s *Store) AdminListCodes(ctx context.Context, limit int) ([]RedemptionCode, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT code,kind,plan_id,duration_days,bonus_bytes,redeemed_by_tenant,redeemed_at,created_at
 FROM redemption_codes ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]RedemptionCode, 0)
	for rows.Next() {
		var c RedemptionCode
		var redeemedAt, created int64
		if err := rows.Scan(&c.Code, &c.Kind, &c.PlanID, &c.DurationDays, &c.BonusBytes, &c.RedeemedByTenant, &redeemedAt, &created); err != nil {
			return nil, err
		}
		c.CreatedAt = parseTime(created)
		if redeemedAt > 0 {
			t := parseTime(redeemedAt)
			c.RedeemedAt = &t
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *Store) AdminListTenants(ctx context.Context) ([]TenantSummary, error) {
	month := currentMonth(time.Now())
	rows, err := s.db.QueryContext(ctx, `SELECT t.tenant_id,t.name,COALESCE(u.email,'system'),t.plan_id,t.plan_expires_at,t.bonus_bytes,
 COALESCE(m.used_bytes,0),(SELECT COUNT(*) FROM agents a WHERE a.tenant_id=t.tenant_id),t.created_at
 FROM tenants t LEFT JOIN users u ON u.user_id=t.owner_user_id
 LEFT JOIN usage_monthly m ON m.tenant_id=t.tenant_id AND m.month=?
 ORDER BY t.created_at DESC`, month)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]TenantSummary, 0)
	for rows.Next() {
		var t TenantSummary
		var expires, created int64
		if err := rows.Scan(&t.TenantID, &t.Name, &t.OwnerEmail, &t.PlanID, &expires, &t.BonusBytes, &t.UsedBytes, &t.ActiveAgents, &created); err != nil {
			return nil, err
		}
		t.CreatedAt = parseTime(created)
		if expires > 0 {
			e := parseTime(expires)
			t.PlanExpiresAt = &e
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

func (s *Store) AdminGrantTenant(ctx context.Context, tenantID, planID string, durationDays int, addBonusGB int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists string
	if err := tx.QueryRowContext(ctx, "SELECT tenant_id FROM tenants WHERE tenant_id=?", tenantID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if planID != "" {
		if planID != "free" && planID != "pro" && planID != "team" {
			return ErrInvalidPlan
		}
		var exp int64
		if planID != "free" {
			if durationDays <= 0 {
				durationDays = 30
			}
			exp = time.Now().Add(time.Duration(durationDays) * 24 * time.Hour).Unix()
		}
		if _, err := tx.ExecContext(ctx, "UPDATE tenants SET plan_id=?,plan_expires_at=? WHERE tenant_id=?", planID, exp, tenantID); err != nil {
			return err
		}
	}
	if addBonusGB > 0 {
		if _, err := tx.ExecContext(ctx, "UPDATE tenants SET bonus_bytes=bonus_bytes+? WHERE tenant_id=?", addBonusGB*1024*1024*1024, tenantID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
