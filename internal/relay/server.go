package relay

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"logrelay/internal/proto"
	"logrelay/internal/web"
)

type Server struct {
	store *Store
	cfg   Config
	blob  BlobStore
	wait  *tenantNotifier
	limit *rateLimiter
}

func NewServer(store *Store, cfg Config) *Server {
	return NewServerWithBlob(store, cfg, NewLocalBlobStore(filepath.Join(cfg.DataDir, "files")))
}

func NewServerWithBlob(store *Store, cfg Config, blob BlobStore) *Server {
	return &Server{
		store: store,
		cfg:   cfg,
		blob:  blob,
		wait:  newTenantNotifier(),
		limit: newRateLimiter(20),
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		proto.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	// Data-plane API (/v1/*)
	mux.HandleFunc("POST /v1/tasks", s.auth("client", s.createTask))
	mux.HandleFunc("GET /v1/tasks/{id}", s.auth("client", s.getTask))
	mux.HandleFunc("GET /v1/tasks/next", s.auth("agent", s.nextTask))
	mux.HandleFunc("POST /v1/tasks/{id}/result", s.auth("agent", s.result))
	mux.HandleFunc("POST /v1/files", s.auth("client", s.uploadPackage))
	mux.HandleFunc("GET /v1/files/{id}", s.auth("client", s.file))
	mux.HandleFunc("GET /v1/agent/files/{id}", s.auth("agent", s.agentFile))

	// Console & SaaS API (/api/*)
	s.registerConsoleRoutes(mux)

	// Embedded Web Console
	mux.Handle("/", web.Handler())
	return s.log(mux)
}

func (s *Server) log(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		fmt.Printf("%s %s %s\n", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}

type principalContextKey struct{}

func (s *Server) auth(role string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		parts := strings.SplitN(r.Header.Get("Authorization"), " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			proto.WriteError(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		rawToken := strings.TrimSpace(parts[1])
		principal, ok := s.resolveStaticToken(rawToken, role)
		if !ok {
			dbPrincipal, err := s.store.AuthenticateToken(r.Context(), rawToken, role)
			if err != nil {
				proto.WriteError(w, http.StatusUnauthorized, "invalid bearer token")
				return
			}
			principal = dbPrincipal
		}
		if !s.limit.Allow(principal.TokenTag) {
			proto.WriteError(w, http.StatusTooManyRequests, "request rate limit exceeded")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), principalContextKey{}, principal))
		next(w, r)
	}
}

func (s *Server) resolveStaticToken(rawToken, role string) (AuthPrincipal, bool) {
	tokens := s.cfg.ClientTokens
	if role == "agent" {
		tokens = s.cfg.AgentTokens
	}
	for _, token := range tokens {
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(token)), []byte(strings.ToLower(rawToken))) == 1 {
			tag := tokenTag(rawToken)
			agentID := ""
			if role == "agent" {
				agentID = tag[:16]
			}
			return AuthPrincipal{
				TenantID: "default",
				Role:     role,
				AgentID:  agentID,
				TokenTag: tag,
			}, true
		}
	}
	return AuthPrincipal{}, false
}

func principalFrom(r *http.Request) AuthPrincipal {
	return r.Context().Value(principalContextKey{}).(AuthPrincipal)
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var request proto.CreateTask
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 96*1024)).Decode(&request); err != nil {
		proto.WriteError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	if err := proto.CheckCreate(request); err != nil {
		proto.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	p := principalFrom(r)
	if request.TargetAgentID != "" {
		resolvedAgentID, err := s.store.ResolveAgentID(r.Context(), p.TenantID, request.TargetAgentID)
		if err != nil {
			proto.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		request.TargetAgentID = resolvedAgentID
	}
	if request.Type == proto.TypeDeploy {
		var dp proto.DeployParams
		if err := json.Unmarshal(request.Params, &dp); err != nil {
			proto.WriteError(w, http.StatusBadRequest, "invalid deploy_package params")
			return
		}
		if _, err := s.store.GetFile(r.Context(), p.TenantID, strings.TrimSpace(dp.FileID)); err != nil {
			if errors.Is(err, ErrNotFound) {
				proto.WriteError(w, http.StatusNotFound, "package file not found")
			} else {
				proto.WriteError(w, http.StatusInternalServerError, err.Error())
			}
			return
		}
	}
	if s.cfg.Billing.Enabled && request.Type == proto.TypeCollect {
		if err := s.store.CheckQuotaForTask(r.Context(), p.TenantID); errors.Is(err, ErrQuotaExceeded) {
			proto.WriteError(w, http.StatusPaymentRequired, "monthly traffic quota exceeded; redeem a plan or traffic pack")
			return
		} else if err != nil {
			proto.WriteError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	task, err := s.store.CreateTask(r.Context(), p.TenantID, request, p.TokenTag)
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.wait.Notify(p.TenantID)
	proto.WriteJSON(w, http.StatusAccepted, task)
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	task, err := s.store.GetTask(r.Context(), p.TenantID, r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		proto.WriteError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusOK, task)
}

func (s *Server) nextTask(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	agentID := p.AgentID
	if agentID == "" {
		agentID = p.TokenTag[:16]
	}
	s.store.TouchAgent(r.Context(), p.TenantID, agentID,
		r.Header.Get("X-Agent-Hostname"),
		r.Header.Get("X-Agent-Version"),
		r.Header.Get("X-Agent-Platform"),
	)

	ctx, cancel := context.WithTimeout(r.Context(), proto.Wait(r.URL.Query().Get("wait"), s.cfg.PollWaitMax.Duration)+5*time.Second)
	defer cancel()
	for {
		lease, err := s.store.Claim(ctx, p.TenantID, agentID)
		if err != nil {
			proto.WriteError(w, http.StatusConflict, err.Error())
			return
		}
		if lease.TaskID != "" {
			proto.WriteJSON(w, http.StatusOK, proto.NextTask{Task: &lease})
			return
		}
		select {
		case <-ctx.Done():
			if ctx.Err() == context.DeadlineExceeded {
				proto.WriteJSON(w, http.StatusOK, proto.NextTask{})
				return
			}
			return
		case <-s.wait.Wait(p.TenantID):
		}
	}
}

func (s *Server) effectiveMaxUploadMB(ctx context.Context, tenantID string) int64 {
	limit := s.cfg.MaxUploadMB
	if s.cfg.Billing.Enabled {
		if plan, err := s.store.EffectivePlan(ctx, tenantID); err == nil && plan.MaxUploadMB > 0 && plan.MaxUploadMB < limit {
			limit = plan.MaxUploadMB
		}
	}
	return limit
}

func (s *Server) result(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	maxMB := s.effectiveMaxUploadMB(r.Context(), p.TenantID)
	r.Body = http.MaxBytesReader(w, r.Body, (maxMB+1)*1024*1024)
	reader, err := r.MultipartReader()
	if err != nil {
		proto.WriteError(w, http.StatusBadRequest, "multipart form required")
		return
	}
	taskID := r.PathValue("id")
	var meta proto.ResultMeta
	var metaRead bool
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			proto.WriteError(w, http.StatusBadRequest, "invalid multipart form")
			return
		}
		switch part.FormName() {
		case "meta":
			if err := json.NewDecoder(io.LimitReader(part, 64*1024)).Decode(&meta); err != nil {
				proto.WriteError(w, http.StatusBadRequest, "invalid result metadata")
				return
			}
			metaRead = true
		case "file":
			if !metaRead {
				proto.WriteError(w, http.StatusBadRequest, "meta must precede file")
				return
			}
			s.resultFile(w, r, p, taskID, meta, part, maxMB)
			return
		}
	}
	if !metaRead {
		proto.WriteError(w, http.StatusBadRequest, "result metadata is required")
		return
	}
	s.resultFile(w, r, p, taskID, meta, nil, maxMB)
}

func (s *Server) resultFile(w http.ResponseWriter, r *http.Request, p AuthPrincipal, taskID string, meta proto.ResultMeta, file *multipart.Part, maxMB int64) {
	agentID := p.AgentID
	if agentID == "" {
		agentID = p.TokenTag[:16]
	}
	task, err := s.store.StartResult(r.Context(), p.TenantID, taskID, agentID, r.Header.Get("X-Claim-Token"))
	if err != nil {
		resultError(w, err)
		return
	}
	if task.Status == proto.Done {
		existing, err := s.store.ExistingResult(r.Context(), p.TenantID, taskID, agentID, r.Header.Get("X-Claim-Token"), meta.SHA256)
		if err == nil {
			proto.WriteJSON(w, http.StatusOK, existing)
			return
		}
	}
	if task.Status != proto.Claimed {
		proto.WriteError(w, http.StatusConflict, "task is already finished")
		return
	}
	if meta.Error != "" || task.Type == proto.TypePing || (task.Type == proto.TypeDeploy && file == nil) {
		if err := s.store.Complete(r.Context(), p.TenantID, taskID, agentID, r.Header.Get("X-Claim-Token"), meta.Error); err != nil {
			resultError(w, err)
			return
		}
		proto.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if file == nil {
		proto.WriteError(w, http.StatusBadRequest, "file is required")
		return
	}
	s.upload(w, r, p, agentID, taskID, meta, file, maxMB)
}

func resultError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		proto.WriteError(w, http.StatusNotFound, err.Error())
	} else if errors.Is(err, ErrClaim) || errors.Is(err, ErrTerminal) {
		proto.WriteError(w, http.StatusConflict, err.Error())
	} else {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request, p AuthPrincipal, agentID, taskID string, meta proto.ResultMeta, file *multipart.Part, maxMB int64) {
	id := ID()
	size, sha, err := s.blob.Put(r.Context(), id, file, maxMB*1024*1024)
	if err != nil {
		if errors.Is(err, ErrBlobTooLarge) {
			proto.WriteError(w, http.StatusRequestEntityTooLarge, "upload exceeds configured limit")
		} else {
			proto.WriteError(w, http.StatusInternalServerError, "failed to store upload")
		}
		return
	}
	if meta.SHA256 == "" || !strings.EqualFold(sha, meta.SHA256) {
		_ = s.blob.Delete(r.Context(), id)
		proto.WriteError(w, http.StatusBadRequest, "upload sha256 mismatch")
		return
	}
	record := File{ID: id, TenantID: p.TenantID, TaskID: taskID, SHA256: sha, Size: size, CreatedAt: time.Now()}
	if err := s.store.PublishResultAndBill(r.Context(), p.TenantID, taskID, agentID, r.Header.Get("X-Claim-Token"), meta, record, s.cfg.Billing.Enabled, s.cfg.Retention.FilesDays); err != nil {
		_ = s.blob.Delete(r.Context(), id)
		resultError(w, err)
		return
	}
	proto.WriteJSON(w, http.StatusOK, proto.Result{FileID: id, SHA256: sha})
}

func (s *Server) uploadPackage(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	maxMB := s.effectiveMaxUploadMB(r.Context(), p.TenantID)
	r.Body = http.MaxBytesReader(w, r.Body, (maxMB+1)*1024*1024)
	id := ID()
	size, sha, err := s.blob.Put(r.Context(), id, r.Body, maxMB*1024*1024)
	if err != nil {
		if errors.Is(err, ErrBlobTooLarge) {
			proto.WriteError(w, http.StatusRequestEntityTooLarge, "upload exceeds configured limit")
		} else {
			proto.WriteError(w, http.StatusInternalServerError, "failed to store upload")
		}
		return
	}
	if expected := strings.TrimSpace(r.Header.Get("X-Content-SHA256")); expected != "" && !strings.EqualFold(sha, expected) {
		_ = s.blob.Delete(r.Context(), id)
		proto.WriteError(w, http.StatusBadRequest, "upload sha256 mismatch")
		return
	}
	record := File{ID: id, TenantID: p.TenantID, SHA256: sha, Size: size, CreatedAt: time.Now()}
	if err := s.store.SaveUploadedFile(r.Context(), p.TenantID, record, s.cfg.Retention.FilesDays); err != nil {
		_ = s.blob.Delete(r.Context(), id)
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusCreated, proto.UploadedFile{FileID: id, Size: size, SHA256: sha})
}

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	s.serveTenantFile(w, r, p.TenantID, r.PathValue("id"))
}

func (s *Server) agentFile(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	s.serveTenantFile(w, r, p.TenantID, r.PathValue("id"))
}

func (s *Server) serveTenantFile(w http.ResponseWriter, r *http.Request, tenantID, fileID string) {
	record, err := s.store.GetFile(r.Context(), tenantID, fileID)
	if err != nil {
		proto.WriteError(w, http.StatusNotFound, "file not found")
		return
	}
	if s.cfg.Billing.Enabled {
		if err := s.store.IncrementFileDownload(r.Context(), tenantID, fileID, s.cfg.Billing.MaxDownloadsPerFile); err != nil {
			if errors.Is(err, ErrDownloadLimitReached) {
				proto.WriteError(w, http.StatusTooManyRequests, err.Error())
			} else {
				proto.WriteError(w, http.StatusInternalServerError, err.Error())
			}
			return
		}
	}
	content, size, modTime, err := s.blob.Open(r.Context(), record.ID)
	if err != nil {
		proto.WriteError(w, http.StatusNotFound, "file content not found")
		return
	}
	defer content.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("X-Content-SHA256", record.SHA256)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	http.ServeContent(w, r, "result.zip", modTime, content)
}

func (s *Server) Maintenance(ctx context.Context) {
	interval := time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ids, err := s.store.RunMaintenance(ctx, time.Duration(s.cfg.Retention.FilesDays)*24*time.Hour, time.Duration(s.cfg.Retention.TasksDays)*24*time.Hour)
			if err != nil {
				fmt.Printf("maintenance: %v\n", err)
				continue
			}
			for _, id := range ids {
				_ = s.blob.Delete(ctx, id)
			}
		}
	}
}
