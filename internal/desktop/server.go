package desktop

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"logrelay/internal/desktop/web"
)

// ServerOptions configures the desktop/web HTTP server.
type ServerOptions struct {
	ListenAddr string
	WebMode    bool
	InitialMode string
	Dev        *DevService
	Agent      *AgentService
	Auth       *AuthManager
	Platform   Platform
}

// Server exposes the local/web HTTP API and embedded static UI.
type Server struct {
	opts     ServerOptions
	dev      *DevService
	agent    *AgentService
	auth     *AuthManager
	platform Platform
	mux      *http.ServeMux

	modeMu sync.RWMutex
	mode   string
}

// NewServer constructs a configured HTTP handler for LogRelay UI.
func NewServer(opts ServerOptions) *Server {
	if opts.Dev == nil {
		opts.Dev = NewDevService("", nil)
	}
	if opts.Platform == nil {
		opts.Platform = defaultPlatform{}
	}
	if opts.Agent == nil {
		opts.Agent = NewAgentService("", opts.Platform)
	}
	if opts.Auth == nil {
		opts.Auth = NewAuthManager("")
	}
	mode := opts.InitialMode
	if mode == "" {
		mode = opts.Dev.LastMode()
	}
	s := &Server{
		opts:     opts,
		dev:      opts.Dev,
		agent:    opts.Agent,
		auth:     opts.Auth,
		platform: opts.Platform,
		mux:      http.NewServeMux(),
		mode:     mode,
	}
	s.registerRoutes()
	return s
}

// Handler returns the HTTP handler wrapped with authentication and CSRF middleware.
func (s *Server) Handler() http.Handler {
	return s.auth.Middleware(s.mux)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("POST /api/mode", s.handleSetMode)

	s.mux.HandleFunc("POST /api/local/pick-dir", s.requireLocal(s.handlePickDir))
	s.mux.HandleFunc("POST /api/local/pick-file", s.requireLocal(s.handlePickFile))
	s.mux.HandleFunc("POST /api/local/open-dir", s.requireLocal(s.handleOpenDir))
	s.mux.HandleFunc("POST /api/system/elevate", s.requireLocal(s.handleElevate))

	s.mux.HandleFunc("GET /api/dev/config", s.handleDevGetConfig)
	s.mux.HandleFunc("PUT /api/dev/config", s.handleDevSaveConfig)
	s.mux.HandleFunc("GET /api/dev/aliases", s.handleDevGetAliases)
	s.mux.HandleFunc("PUT /api/dev/aliases", s.handleDevSaveAliases)
	s.mux.HandleFunc("GET /api/dev/presets", s.handleDevGetPresets)
	s.mux.HandleFunc("PUT /api/dev/presets", s.handleDevSavePresets)
	s.mux.HandleFunc("POST /api/dev/test-relay", s.handleDevTestRelay)
	s.mux.HandleFunc("POST /api/dev/ping", s.handleDevPing)
	s.mux.HandleFunc("POST /api/dev/fetch", s.handleDevFetch)
	s.mux.HandleFunc("POST /api/dev/push", s.handleDevPush)
	s.mux.HandleFunc("GET /api/dev/jobs", s.handleDevListJobs)
	s.mux.HandleFunc("POST /api/dev/jobs/{id}/cancel", s.handleDevCancelJob)
	s.mux.HandleFunc("GET /api/dev/jobs/{id}/events", s.handleDevJobEvents)

	s.mux.HandleFunc("GET /api/agent/config", s.handleAgentGetConfig)
	s.mux.HandleFunc("PUT /api/agent/config", s.handleAgentSaveConfig)
	s.mux.HandleFunc("PUT /api/agent/config/raw", s.handleAgentSaveRaw)
	s.mux.HandleFunc("POST /api/agent/test-relay", s.handleAgentTestRelay)
	s.mux.HandleFunc("GET /api/agent/status", s.handleAgentStatus)
	s.mux.HandleFunc("POST /api/agent/start", s.handleAgentStart)
	s.mux.HandleFunc("POST /api/agent/stop", s.handleAgentStop)
	s.mux.HandleFunc("GET /api/agent/logs/stream", s.handleAgentLogStream)
	s.mux.HandleFunc("POST /api/agent/service/{action}", s.handleAgentService)
	s.mux.HandleFunc("GET /api/agent/autostart", s.handleAgentGetAutostart)
	s.mux.HandleFunc("PUT /api/agent/autostart", s.handleAgentSetAutostart)

	staticFS, _ := fs.Sub(web.FS, ".")
	s.mux.Handle("/", http.FileServer(http.FS(staticFS)))
}

func (s *Server) requireLocal(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !IsLoopbackRemote(r.RemoteAddr) {
			writeJSONError(w, http.StatusForbidden, "this action is only available from localhost")
			return
		}
		next(w, r)
	}
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	authed := s.auth.IsAuthenticated(r)
	if s.auth.AuthRequired() && !authed {
		writeJSON(w, http.StatusOK, AppState{
			AuthRequired:  true,
			Authenticated: false,
			LocalClient:   IsLoopbackRemote(r.RemoteAddr),
			WebMode:       s.opts.WebMode,
			Platform:      runtime.GOOS,
		})
		return
	}
	s.modeMu.RLock()
	mode := s.mode
	s.modeMu.RUnlock()

	writeJSON(w, http.StatusOK, AppState{
		AuthRequired:  s.auth.AuthRequired(),
		Authenticated: true,
		LocalClient:   IsLoopbackRemote(r.RemoteAddr),
		WebMode:       s.opts.WebMode,
		ListenAddr:    s.opts.ListenAddr,
		Mode:          mode,
		Platform:      runtime.GOOS,
		Elevated:      s.platform.IsElevated(),
		AgentPath:     s.agent.ConfigPath(),
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.auth.VerifyToken(body.Token) {
		writeJSONError(w, http.StatusUnauthorized, "invalid access token")
		return
	}
	sid, err := s.auth.CreateSession()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sid,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil {
		s.auth.DeleteSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSetMode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.dev.SetLastMode(body.Mode); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.modeMu.Lock()
	s.mode = body.Mode
	s.modeMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"mode": body.Mode})
}

func (s *Server) handlePickDir(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title string `json:"title"`
	}
	_ = decodeJSON(r, &body)
	path, err := s.platform.PickDirectory(body.Title)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": path})
}

func (s *Server) handlePickFile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title  string `json:"title"`
		Filter string `json:"filter"`
	}
	_ = decodeJSON(r, &body)
	path, err := s.platform.PickFile(body.Title, body.Filter)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": path})
}

func (s *Server) handleOpenDir(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.platform.OpenDirectory(body.Path); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleElevate(w http.ResponseWriter, r *http.Request) {
	args := os.Args[1:]
	if err := s.platform.RelaunchElevated(args); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDevGetConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.dev.GetConfig())
}

func (s *Server) handleDevSaveConfig(w http.ResponseWriter, r *http.Request) {
	var body DevConfig
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg, err := s.dev.SaveConfig(body)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleDevGetAliases(w http.ResponseWriter, _ *http.Request) {
	aliases, err := s.dev.GetAliases()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, aliases)
}

func (s *Server) handleDevSaveAliases(w http.ResponseWriter, r *http.Request) {
	var body AgentAliasesDTO
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	aliases, err := s.dev.SaveAliases(body)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, aliases)
}

func (s *Server) handleDevGetPresets(w http.ResponseWriter, _ *http.Request) {
	presets, err := s.dev.GetPresets()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, presets)
}

func (s *Server) handleDevSavePresets(w http.ResponseWriter, r *http.Request) {
	var body []FetchPreset
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	presets, err := s.dev.SavePresets(body)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, presets)
}

func (s *Server) handleDevTestRelay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Server string `json:"server"`
	}
	_ = decodeJSON(r, &body)
	if err := s.dev.TestRelay(r.Context(), body.Server); err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDevPing(w http.ResponseWriter, r *http.Request) {
	var body PingRequest
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, err := s.dev.StartPing(body)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleDevFetch(w http.ResponseWriter, r *http.Request) {
	var body FetchRequest
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, err := s.dev.StartFetch(body)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleDevPush(w http.ResponseWriter, r *http.Request) {
	var body PushRequest
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap, err := s.dev.StartPush(body)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleDevListJobs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.dev.Jobs().List())
}

func (s *Server) handleDevCancelJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.dev.Jobs().Cancel(id) {
		writeJSONError(w, http.StatusNotFound, "job not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDevJobEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	initial, ch, unsub, ok := s.dev.Jobs().Subscribe(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "job not found")
		return
	}
	defer unsub()

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	writeSSE(w, "snapshot", initial)
	flusher.Flush()
	if initial.Status != "running" {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			writeSSE(w, ev.Kind, ev)
			flusher.Flush()
			if ev.Kind == "snapshot" && ev.Job.Status != "running" {
				return
			}
		}
	}
}

func (s *Server) handleAgentGetConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.agent.LoadConfigView())
}

func (s *Server) handleAgentSaveConfig(w http.ResponseWriter, r *http.Request) {
	var body AgentConfigDTO
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	view, err := s.agent.SaveConfig(body)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleAgentSaveRaw(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RawYAML string `json:"rawYaml"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	view, err := s.agent.SaveRawYAML(body.RawYAML)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleAgentTestRelay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Server string `json:"server"`
	}
	_ = decodeJSON(r, &body)
	if err := s.agent.TestRelay(r.Context(), body.Server); err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAgentStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.agent.Status())
}

func (s *Server) handleAgentStart(w http.ResponseWriter, _ *http.Request) {
	if err := s.agent.Start(); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.agent.Status())
}

func (s *Server) handleAgentStop(w http.ResponseWriter, _ *http.Request) {
	if err := s.agent.Stop(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.agent.Status())
}

func (s *Server) handleAgentLogStream(w http.ResponseWriter, r *http.Request) {
	initial, ch, unsub := s.agent.SubscribeLogs()
	defer unsub()

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	writeSSE(w, "init", initial)
	flusher.Flush()

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case entry := <-ch:
			writeSSE(w, "log", entry)
			flusher.Flush()
		case <-heartbeat.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleAgentService(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if err := s.agent.ServiceAction(action); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.agent.Status())
}

func (s *Server) handleAgentGetAutostart(w http.ResponseWriter, _ *http.Request) {
	enabled, err := s.platform.GetAutostart()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": enabled})
}

func (s *Server) handleAgentSetAutostart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	exe, err := os.Executable()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.platform.SetAutostart(body.Enabled, exe, s.agent.ConfigPath()); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": body.Enabled})
}

func decodeJSON(r *http.Request, target any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 2*1024*1024))
	return dec.Decode(target)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": strings.TrimSpace(message)})
}

func writeSSE(w http.ResponseWriter, event string, payload any) {
	data, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
}
