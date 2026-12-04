package relay

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"logrelay/internal/proto"
)

type sessionContextKey struct{}

func (s *Server) registerConsoleRoutes(mux *http.ServeMux) {
	// Public config & auth
	mux.HandleFunc("GET /api/config", s.handlePublicConfig)
	mux.HandleFunc("POST /api/auth/register", s.handleRegister)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)

	// Authenticated tenant endpoints
	mux.HandleFunc("GET /api/auth/me", s.requireSession(s.handleMe))
	mux.HandleFunc("GET /api/agents", s.requireSession(s.handleListAgents))
	mux.HandleFunc("POST /api/agents", s.requireSession(s.handleCreateAgent))
	mux.HandleFunc("DELETE /api/agents/{id}", s.requireSession(s.handleDeleteAgent))
	mux.HandleFunc("GET /api/tokens", s.requireSession(s.handleListTokens))
	mux.HandleFunc("POST /api/tokens", s.requireSession(s.handleCreateToken))
	mux.HandleFunc("DELETE /api/tokens/{id}", s.requireSession(s.handleRevokeToken))
	mux.HandleFunc("GET /api/tasks", s.requireSession(s.handleListTasks))
	mux.HandleFunc("POST /api/tasks", s.requireSession(s.handleConsoleCreateTask))
	mux.HandleFunc("GET /api/files/{id}", s.requireSession(s.handleConsoleFile))
	mux.HandleFunc("GET /api/billing/overview", s.requireSession(s.handleBillingOverview))
	mux.HandleFunc("POST /api/billing/redeem", s.requireSession(s.handleRedeemCode))

	// Admin endpoints
	mux.HandleFunc("GET /api/admin/tenants", s.requireAdmin(s.handleAdminListTenants))
	mux.HandleFunc("POST /api/admin/tenants/{id}/grant", s.requireAdmin(s.handleAdminGrantTenant))
	mux.HandleFunc("GET /api/admin/codes", s.requireAdmin(s.handleAdminListCodes))
	mux.HandleFunc("POST /api/admin/codes", s.requireAdmin(s.handleAdminCreateCodes))
}

func (s *Server) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw := readSessionCookie(r)
		user, err := s.store.GetSessionUser(r.Context(), raw)
		if err != nil {
			proto.WriteError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, user))
		next(w, r)
	}
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.AdminToken != "" {
			parts := strings.SplitN(r.Header.Get("Authorization"), " ", 2)
			if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") &&
				subtle.ConstantTimeCompare([]byte(parts[1]), []byte(s.cfg.AdminToken)) == 1 {
				next(w, r)
				return
			}
		}
		raw := readSessionCookie(r)
		user, err := s.store.GetSessionUser(r.Context(), raw)
		if err != nil || !user.IsAdmin {
			proto.WriteError(w, http.StatusForbidden, "admin privileges required")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, user))
		next(w, r)
	}
}

func sessionUser(r *http.Request) User {
	return r.Context().Value(sessionContextKey{}).(User)
}

func (s *Server) effectivePublicURL(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		return s.cfg.PublicURL
	}
	scheme := "http"
	if isSecureRequest(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Server) handlePublicConfig(w http.ResponseWriter, r *http.Request) {
	proto.WriteJSON(w, http.StatusOK, map[string]any{
		"billing_enabled":    s.cfg.Billing.Enabled,
		"allow_registration": s.cfg.RegistrationAllowed(),
		"public_url":         s.effectivePublicURL(r),
		"max_upload_mb":      s.cfg.MaxUploadMB,
	})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.RegistrationAllowed() {
		proto.WriteError(w, http.StatusForbidden, "registration is disabled")
		return
	}
	var req struct {
		Email         string `json:"email"`
		Password      string `json:"password"`
		WorkspaceName string `json:"workspace_name"`
	}
	if err := json.NewDecoder(ioLimit(w, r)).Decode(&req); err != nil {
		proto.WriteError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	hash, err := HashPassword(req.Password)
	if err != nil {
		proto.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	user, err := s.store.RegisterUser(r.Context(), req.Email, hash, req.WorkspaceName)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrEmailExists) {
			status = http.StatusConflict
		}
		proto.WriteError(w, status, err.Error())
		return
	}
	raw, err := s.store.CreateSession(r.Context(), user.ID, user.TenantID)
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	setSessionCookie(w, raw, isSecureRequest(r))
	proto.WriteJSON(w, http.StatusCreated, user)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(ioLimit(w, r)).Decode(&req); err != nil {
		proto.WriteError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	user, err := s.store.AuthenticateUser(r.Context(), req.Email, req.Password)
	if err != nil {
		proto.WriteError(w, http.StatusUnauthorized, err.Error())
		return
	}
	raw, err := s.store.CreateSession(r.Context(), user.ID, user.TenantID)
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	setSessionCookie(w, raw, isSecureRequest(r))
	proto.WriteJSON(w, http.StatusOK, user)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	_ = s.store.DeleteSession(r.Context(), readSessionCookie(r))
	clearSessionCookie(w)
	proto.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	proto.WriteJSON(w, http.StatusOK, sessionUser(r))
}

func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	u := sessionUser(r)
	agents, err := s.store.ListAgents(r.Context(), u.TenantID)
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusOK, map[string]any{"agents": agents})
}

func (s *Server) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	u := sessionUser(r)
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(ioLimit(w, r)).Decode(&req); err != nil {
		proto.WriteError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	agent, rawToken, err := s.store.CreateAgentWithToken(r.Context(), u.TenantID, req.Name, s.cfg.Billing.Enabled)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrAgentLimitExceeded) {
			status = http.StatusPaymentRequired
		}
		proto.WriteError(w, status, err.Error())
		return
	}
	serverURL := s.effectivePublicURL(r)
	allowInsecure := ""
	if strings.HasPrefix(serverURL, "http://") {
		allowInsecure = " -AllowInsecure"
	}
	winCmd := fmt.Sprintf(`.\install-agent.ps1 -Server "%s" -AgentToken "%s" -AllowPath "D:\logs"%s`, serverURL, rawToken, allowInsecure)
	linuxCfg := fmt.Sprintf("server: %s\ntoken: %s\nagent_id: %s\nallow_paths:\n  - /var/log\n", serverURL, rawToken, agent.Name)
	proto.WriteJSON(w, http.StatusCreated, map[string]any{
		"agent":          agent,
		"token":          rawToken,
		"windows_cmd":    winCmd,
		"linux_yaml":     linuxCfg,
		"linux_run_hint": "./logrelay-agent -c agent.yaml --foreground",
	})
}

func (s *Server) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	u := sessionUser(r)
	if err := s.store.DeleteAgent(r.Context(), u.TenantID, r.PathValue("id")); err != nil {
		if errors.Is(err, ErrNotFound) {
			proto.WriteError(w, http.StatusNotFound, "agent not found")
			return
		}
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	u := sessionUser(r)
	tokens, err := s.store.ListClientTokens(r.Context(), u.TenantID)
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	u := sessionUser(r)
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(ioLimit(w, r)).Decode(&req); err != nil {
		proto.WriteError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	info, raw, err := s.store.CreateClientToken(r.Context(), u.TenantID, req.Name)
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusCreated, map[string]any{
		"token_info": info,
		"token":      raw,
	})
}

func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	u := sessionUser(r)
	if err := s.store.RevokeToken(r.Context(), u.TenantID, r.PathValue("id")); err != nil {
		if errors.Is(err, ErrNotFound) {
			proto.WriteError(w, http.StatusNotFound, "token not found")
			return
		}
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	u := sessionUser(r)
	tasks, err := s.store.ListTasks(r.Context(), u.TenantID, 50)
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (s *Server) handleConsoleCreateTask(w http.ResponseWriter, r *http.Request) {
	u := sessionUser(r)
	var request proto.CreateTask
	if err := json.NewDecoder(ioLimit(w, r)).Decode(&request); err != nil {
		proto.WriteError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	if request.ClientNonce == "" {
		request.ClientNonce = "web-" + ID()
	}
	if err := proto.CheckCreate(request); err != nil {
		proto.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.cfg.Billing.Enabled && request.Type == proto.TypeCollect {
		if err := s.store.CheckQuotaForTask(r.Context(), u.TenantID); errors.Is(err, ErrQuotaExceeded) {
			proto.WriteError(w, http.StatusPaymentRequired, "monthly traffic quota exceeded")
			return
		} else if err != nil {
			proto.WriteError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	task, err := s.store.CreateTask(r.Context(), u.TenantID, request, "web:"+u.ID)
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.wait.Notify(u.TenantID)
	proto.WriteJSON(w, http.StatusAccepted, task)
}

func (s *Server) handleConsoleFile(w http.ResponseWriter, r *http.Request) {
	u := sessionUser(r)
	s.serveTenantFile(w, r, u.TenantID, r.PathValue("id"))
}

func (s *Server) handleBillingOverview(w http.ResponseWriter, r *http.Request) {
	u := sessionUser(r)
	overview, err := s.store.GetTenantBilling(r.Context(), u.TenantID)
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusOK, overview)
}

func (s *Server) handleRedeemCode(w http.ResponseWriter, r *http.Request) {
	u := sessionUser(r)
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(ioLimit(w, r)).Decode(&req); err != nil {
		proto.WriteError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	redeemed, err := s.store.RedeemCode(r.Context(), u.TenantID, req.Code)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrInvalidCode) {
			status = http.StatusNotFound
		}
		proto.WriteError(w, status, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusOK, redeemed)
}

func (s *Server) handleAdminListTenants(w http.ResponseWriter, r *http.Request) {
	tenants, err := s.store.AdminListTenants(r.Context())
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusOK, map[string]any{"tenants": tenants})
}

func (s *Server) handleAdminGrantTenant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PlanID       string `json:"plan_id"`
		DurationDays int    `json:"duration_days"`
		AddBonusGB   int64  `json:"add_bonus_gb"`
	}
	if err := json.NewDecoder(ioLimit(w, r)).Decode(&req); err != nil {
		proto.WriteError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.store.AdminGrantTenant(r.Context(), r.PathValue("id"), req.PlanID, req.DurationDays, req.AddBonusGB); err != nil {
		if errors.Is(err, ErrNotFound) {
			proto.WriteError(w, http.StatusNotFound, "tenant not found")
			return
		}
		proto.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAdminListCodes(w http.ResponseWriter, r *http.Request) {
	codes, err := s.store.AdminListCodes(r.Context(), 100)
	if err != nil {
		proto.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusOK, map[string]any{"codes": codes})
}

func (s *Server) handleAdminCreateCodes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind         string `json:"kind"`
		PlanID       string `json:"plan_id"`
		DurationDays int    `json:"duration_days"`
		BonusGB      int64  `json:"bonus_gb"`
		Count        int    `json:"count"`
	}
	if err := json.NewDecoder(ioLimit(w, r)).Decode(&req); err != nil {
		proto.WriteError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	codes, err := s.store.AdminCreateCodes(r.Context(), req.Kind, req.PlanID, req.DurationDays, req.BonusGB, req.Count)
	if err != nil {
		proto.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	proto.WriteJSON(w, http.StatusCreated, map[string]any{"codes": codes})
}

func ioLimit(w http.ResponseWriter, r *http.Request) io.ReadCloser {
	return http.MaxBytesReader(w, r.Body, 128*1024)
}
