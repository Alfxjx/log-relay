package relay

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"logrelay/internal/proto"

	"github.com/oklog/ulid/v2"
	_ "modernc.org/sqlite"
)

type Store struct {
	db         *sql.DB
	lease      time.Duration
	maxPending time.Duration
}

type File struct {
	ID            string
	TenantID      string
	TaskID        string
	SHA256        string
	Size          int64
	CreatedAt     time.Time
	ExpiresAt     time.Time
	DownloadCount int
}

var (
	ErrNotFound  = errors.New("task not found")
	ErrClaim     = errors.New("task is not held by this agent")
	ErrTerminal  = errors.New("task is already finished")
	ErrAgentBusy = errors.New("agent already has a claimed task")
)

func OpenStore(path string, lease, maxPending time.Duration) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA journal_mode=WAL;
CREATE TABLE IF NOT EXISTS tasks (
 task_id TEXT PRIMARY KEY, type TEXT NOT NULL, params TEXT NOT NULL,
 status TEXT NOT NULL, claimed_by TEXT NOT NULL DEFAULT '', claim_token TEXT NOT NULL DEFAULT '',
 lease_until INTEGER NOT NULL DEFAULT 0, file_id TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '',
 client_nonce TEXT NOT NULL, client_tag TEXT NOT NULL,
 created_at INTEGER NOT NULL, pending_since INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
 finished_at INTEGER NOT NULL DEFAULT 0, files_count INTEGER NOT NULL DEFAULT 0, skipped_count INTEGER NOT NULL DEFAULT 0,
 tenant_id TEXT NOT NULL DEFAULT 'default', target_agent_id TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS uniq_nonce ON tasks(client_tag, client_nonce);
CREATE INDEX IF NOT EXISTS pending_order ON tasks(status, pending_since);
CREATE TABLE IF NOT EXISTS files (
 file_id TEXT PRIMARY KEY, task_id TEXT NOT NULL, sha256 TEXT NOT NULL,
 size INTEGER NOT NULL, created_at INTEGER NOT NULL,
 tenant_id TEXT NOT NULL DEFAULT 'default', expires_at INTEGER NOT NULL DEFAULT 0, download_count INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS file_age ON files(created_at);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	migrations := []struct {
		table string
		col   string
		ddl   string
	}{
		{"tasks", "tenant_id", "ALTER TABLE tasks ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'default'"},
		{"tasks", "target_agent_id", "ALTER TABLE tasks ADD COLUMN target_agent_id TEXT NOT NULL DEFAULT ''"},
		{"files", "tenant_id", "ALTER TABLE files ADD COLUMN tenant_id TEXT NOT NULL DEFAULT 'default'"},
		{"files", "expires_at", "ALTER TABLE files ADD COLUMN expires_at INTEGER NOT NULL DEFAULT 0"},
		{"files", "download_count", "ALTER TABLE files ADD COLUMN download_count INTEGER NOT NULL DEFAULT 0"},
	}
	for _, m := range migrations {
		if err := ensureColumn(db, m.table, m.col, m.ddl); err != nil {
			db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_tasks_tenant_pending ON tasks(tenant_id, status, pending_since);
CREATE INDEX IF NOT EXISTS idx_files_expires ON files(expires_at);`); err != nil {
		db.Close()
		return nil, err
	}
	store := &Store{db: db, lease: lease, maxPending: maxPending}
	if err := store.initSaaSSchema(); err != nil {
		db.Close()
		return nil, err
	}
	return store, nil
}

func ensureColumn(db *sql.DB, table, column, ddl string) error {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	_, err = db.Exec(ddl)
	return err
}

func (s *Store) Close() error { return s.db.Close() }

func ID() string { return ulid.MustNew(ulid.Now(), rand.Reader).String() }

func randomToken() string {
	var value [32]byte
	_, _ = rand.Read(value[:])
	return hex.EncodeToString(value[:])
}

func parseTime(value int64) time.Time { return time.Unix(value, 0).UTC() }

func scanTask(scanner interface{ Scan(...any) error }) (proto.Task, error) {
	var task proto.Task
	var created, finished int64
	if err := scanner.Scan(&task.ID, &task.Type, &task.Params, &task.TargetAgentID, &task.Status, &task.Error, &task.FileID,
		&task.ClaimedBy, &created, &finished, &task.FilesCount, &task.SkippedCount); err != nil {
		return task, err
	}
	task.CreatedAt = parseTime(created)
	if finished != 0 {
		value := parseTime(finished)
		task.FinishedAt = &value
	}
	return task, nil
}

const taskSelect = `SELECT t.task_id,t.type,t.params,t.target_agent_id,t.status,t.error,t.file_id,t.claimed_by,t.created_at,t.finished_at,
 t.files_count,t.skipped_count FROM tasks t WHERE t.tenant_id=? AND t.task_id=?`

func (s *Store) getTaskTx(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, tenantID, id string) (proto.Task, error) {
	task, err := scanTask(q.QueryRowContext(ctx, taskSelect, tenantID, id))
	if err == sql.ErrNoRows {
		return task, ErrNotFound
	}
	if err != nil {
		return task, err
	}
	if task.FileID != "" {
		var size int64
		var sha string
		if err := q.QueryRowContext(ctx, "SELECT size,sha256 FROM files WHERE tenant_id=? AND file_id=?", tenantID, task.FileID).Scan(&size, &sha); err == nil {
			task.FileSize, task.SHA256 = size, sha
		}
	}
	return task, nil
}

func (s *Store) GetTask(ctx context.Context, tenantID, id string) (proto.Task, error) {
	return s.getTaskTx(ctx, s.db, tenantID, id)
}

func (s *Store) ListTasks(ctx context.Context, tenantID string, limit int) ([]proto.Task, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.task_id,t.type,t.params,t.target_agent_id,t.status,t.error,t.file_id,t.claimed_by,t.created_at,t.finished_at,
 t.files_count,t.skipped_count,COALESCE(f.size,0),COALESCE(f.sha256,'')
 FROM tasks t LEFT JOIN files f ON f.file_id=t.file_id
 WHERE t.tenant_id=? ORDER BY t.created_at DESC LIMIT ?`, tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := make([]proto.Task, 0)
	for rows.Next() {
		var task proto.Task
		var created, finished int64
		if err := rows.Scan(&task.ID, &task.Type, &task.Params, &task.TargetAgentID, &task.Status, &task.Error, &task.FileID,
			&task.ClaimedBy, &created, &finished, &task.FilesCount, &task.SkippedCount, &task.FileSize, &task.SHA256); err != nil {
			return nil, err
		}
		task.CreatedAt = parseTime(created)
		if finished != 0 {
			v := parseTime(finished)
			task.FinishedAt = &v
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

// ResolveAgentID resolves a target_agent_id or unique agent name within the tenant.
func (s *Store) ResolveAgentID(ctx context.Context, tenantID, target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", nil
	}
	var existingID string
	err := s.db.QueryRowContext(ctx, "SELECT agent_id FROM agents WHERE tenant_id=? AND agent_id=? LIMIT 1", tenantID, target).Scan(&existingID)
	if err == nil {
		return existingID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT agent_id FROM agents WHERE tenant_id=? AND name=? LIMIT 2", tenantID, target)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var matches []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		matches = append(matches, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return "", errors.New("ambiguous agent name; use agent_id or local alias")
	}
	return target, nil
}

func (s *Store) CreateTask(ctx context.Context, tenantID string, request proto.CreateTask, clientTag string) (proto.Task, error) {
	id := ID()
	params := request.Params
	if len(params) == 0 {
		params = json.RawMessage("{}")
	}
	targetAgent := strings.TrimSpace(request.TargetAgentID)
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx, `INSERT INTO tasks(task_id,tenant_id,target_agent_id,type,params,status,client_nonce,client_tag,created_at,pending_since)
 VALUES(?,?,?,?,?,'pending',?,?,?,?)`, id, tenantID, targetAgent, request.Type, params, request.ClientNonce, clientTag, now, now)
	if err != nil {
		row := s.db.QueryRowContext(ctx, `SELECT task_id FROM tasks WHERE client_tag=? AND client_nonce=? AND tenant_id=?`, clientTag, request.ClientNonce, tenantID)
		if row.Scan(&id) == nil {
			return s.GetTask(ctx, tenantID, id)
		}
		return proto.Task{}, err
	}
	return s.GetTask(ctx, tenantID, id)
}

func (s *Store) Claim(ctx context.Context, tenantID, agentID string) (proto.Lease, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return proto.Lease{}, err
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRowContext(ctx, "SELECT COALESCE(task_id,'') FROM tasks WHERE tenant_id=? AND status='claimed' AND claimed_by=? LIMIT 1", tenantID, agentID).Scan(&id)
	if err == nil {
		return proto.Lease{}, ErrAgentBusy
	}
	if err != sql.ErrNoRows {
		return proto.Lease{}, err
	}
	now := time.Now()
	err = tx.QueryRowContext(ctx, `SELECT task_id FROM tasks WHERE tenant_id=? AND status='pending' AND (target_agent_id='' OR target_agent_id=?) ORDER BY pending_since,task_id LIMIT 1`,
		tenantID, agentID).Scan(&id)
	if err == sql.ErrNoRows {
		return proto.Lease{}, nil
	}
	if err != nil {
		return proto.Lease{}, err
	}
	claimToken := randomToken()
	until := now.Add(s.lease).Unix()
	result, err := tx.ExecContext(ctx, `UPDATE tasks SET status='claimed',claimed_by=?,claim_token=?,lease_until=?,attempts=attempts+1
 WHERE task_id=? AND tenant_id=? AND status='pending'`, agentID, claimToken, until, id, tenantID)
	if err != nil {
		return proto.Lease{}, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return proto.Lease{}, fmt.Errorf("claim task %s: %w", id, ErrClaim)
	}
	var lease proto.Lease
	lease.TaskID, lease.ClaimToken, lease.LeaseUntil = id, claimToken, parseTime(until)
	err = tx.QueryRowContext(ctx, "SELECT type,params FROM tasks WHERE task_id=?", id).Scan(&lease.Type, &lease.Params)
	if err != nil {
		return proto.Lease{}, err
	}
	return lease, tx.Commit()
}

func (s *Store) StartResult(ctx context.Context, tenantID, taskID, agentID, claimToken string) (proto.Task, error) {
	var status, owner, token, taskTenant string
	var leaseUntil int64
	err := s.db.QueryRowContext(ctx, "SELECT tenant_id,status,claimed_by,claim_token,lease_until FROM tasks WHERE task_id=?", taskID).
		Scan(&taskTenant, &status, &owner, &token, &leaseUntil)
	if errors.Is(err, sql.ErrNoRows) || taskTenant != tenantID {
		return proto.Task{}, ErrNotFound
	}
	if err != nil {
		return proto.Task{}, err
	}
	if status != proto.Claimed {
		return s.GetTask(ctx, tenantID, taskID)
	}
	if owner != agentID || token != claimToken || leaseUntil < time.Now().Unix() {
		return proto.Task{}, ErrClaim
	}
	return s.GetTask(ctx, tenantID, taskID)
}

func (s *Store) Complete(ctx context.Context, tenantID, taskID, agentID, claimToken, message string) error {
	now := time.Now().Unix()
	result, err := s.db.ExecContext(ctx, `UPDATE tasks SET status=?,error=?,finished_at=?
 WHERE task_id=? AND tenant_id=? AND status='claimed' AND claimed_by=? AND claim_token=? AND lease_until>=?`,
		map[bool]string{true: proto.Failed, false: proto.Done}[message != ""], message, now, taskID, tenantID, agentID, claimToken, now)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrClaim
	}
	return nil
}

func (s *Store) ExistingResult(ctx context.Context, tenantID, taskID, agentID, claimToken, sha256 string) (proto.Result, error) {
	var fileID, actualSHA, status, owner, token string
	err := s.db.QueryRowContext(ctx, `SELECT t.file_id,f.sha256,t.status,t.claimed_by,t.claim_token FROM tasks t JOIN files f ON f.file_id=t.file_id WHERE t.task_id=? AND t.tenant_id=?`,
		taskID, tenantID).Scan(&fileID, &actualSHA, &status, &owner, &token)
	if errors.Is(err, sql.ErrNoRows) {
		return proto.Result{}, ErrNotFound
	}
	if err != nil {
		return proto.Result{}, err
	}
	if status != proto.Done || owner != agentID || token != claimToken || actualSHA != sha256 {
		return proto.Result{}, ErrTerminal
	}
	return proto.Result{FileID: fileID, SHA256: actualSHA}, nil
}

func (s *Store) GetFile(ctx context.Context, tenantID, id string) (File, error) {
	var file File
	var created, expires int64
	err := s.db.QueryRowContext(ctx, "SELECT file_id,tenant_id,task_id,sha256,size,created_at,expires_at,download_count FROM files WHERE file_id=? AND tenant_id=?",
		id, tenantID).Scan(&file.ID, &file.TenantID, &file.TaskID, &file.SHA256, &file.Size, &created, &expires, &file.DownloadCount)
	if err == sql.ErrNoRows {
		return file, ErrNotFound
	}
	file.CreatedAt = parseTime(created)
	if expires > 0 {
		file.ExpiresAt = parseTime(expires)
	}
	return file, err
}

// SaveUploadedFile records a client-uploaded package blob so agents can fetch it by file_id.
func (s *Store) SaveUploadedFile(ctx context.Context, tenantID string, file File, retentionDays int) error {
	if retentionDays <= 0 {
		retentionDays = 7
	}
	expiresAt := file.CreatedAt.Add(time.Duration(retentionDays) * 24 * time.Hour).Unix()
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO files(file_id,tenant_id,task_id,sha256,size,created_at,expires_at,download_count) VALUES(?,?,?,?,?,?,?,0)",
		file.ID, tenantID, "", file.SHA256, file.Size, file.CreatedAt.Unix(), expiresAt,
	)
	return err
}

func (s *Store) IncrementFileDownload(ctx context.Context, tenantID, id string, maxDownloads int) error {
	if maxDownloads <= 0 {
		_, err := s.db.ExecContext(ctx, "UPDATE files SET download_count=download_count+1 WHERE file_id=? AND tenant_id=?", id, tenantID)
		return err
	}
	res, err := s.db.ExecContext(ctx, "UPDATE files SET download_count=download_count+1 WHERE file_id=? AND tenant_id=? AND download_count<?", id, tenantID, maxDownloads)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrDownloadLimitReached
	}
	return nil
}

func (s *Store) RunMaintenance(ctx context.Context, fileRetention, taskRetention time.Duration) ([]string, error) {
	var ids []string
	now := time.Now()
	_, err := s.db.ExecContext(ctx, `UPDATE tasks SET status='expired',error='task expired waiting for agent',finished_at=?
 WHERE status='pending' AND pending_since<?`, now.Unix(), now.Add(-s.maxPending).Unix())
	if err != nil {
		return ids, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT task_id,attempts FROM tasks WHERE status='claimed' AND lease_until<?", now.Unix())
	if err != nil {
		return ids, err
	}
	type expired struct {
		id       string
		attempts int
	}
	var expiredTasks []expired
	for rows.Next() {
		var value expired
		if err := rows.Scan(&value.id, &value.attempts); err == nil {
			expiredTasks = append(expiredTasks, value)
		}
	}
	rows.Close()
	for _, task := range expiredTasks {
		if task.attempts >= 3 {
			_, err = s.db.ExecContext(ctx, "UPDATE tasks SET status='failed',error='claim lease expired three times',finished_at=? WHERE task_id=?", now.Unix(), task.id)
		} else {
			_, err = s.db.ExecContext(ctx, `UPDATE tasks SET status='pending',claimed_by='',claim_token='',lease_until=0,pending_since=? WHERE task_id=?`, now.Unix(), task.id)
		}
		if err != nil {
			return ids, err
		}
	}
	rows, err = s.db.QueryContext(ctx, "SELECT file_id FROM files WHERE (expires_at>0 AND expires_at<?) OR (expires_at=0 AND created_at<?)",
		now.Unix(), now.Add(-fileRetention).Unix())
	if err != nil {
		return ids, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if _, err := s.db.ExecContext(ctx, "DELETE FROM files WHERE file_id=?", id); err != nil {
			return ids, err
		}
	}
	_, err = s.db.ExecContext(ctx, "DELETE FROM tasks WHERE finished_at>0 AND finished_at<? AND file_id=''", now.Add(-taskRetention).Unix())
	if err != nil {
		return ids, err
	}
	_, err = s.db.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at<?", now.Unix())
	return ids, err
}
