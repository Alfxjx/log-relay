package desktop

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"logrelay/internal/config"
	"logrelay/internal/relay"
)

type fakePlatform struct {
	serviceStatus ServiceStatus
	elevated      bool
	autostart     bool
}

func (f *fakePlatform) LaunchAppWindow(string) error              { return nil }
func (f *fakePlatform) PickDirectory(string) (string, error)      { return `D:\picked`, nil }
func (f *fakePlatform) PickFile(string, string) (string, error)   { return `D:\pkg.zip`, nil }
func (f *fakePlatform) OpenDirectory(string) error                { return nil }
func (f *fakePlatform) IsElevated() bool                          { return f.elevated }
func (f *fakePlatform) RelaunchElevated([]string) error           { return nil }
func (f *fakePlatform) QueryService(string) ServiceStatus         { return f.serviceStatus }
func (f *fakePlatform) InstallService(string, string, string) error { return nil }
func (f *fakePlatform) UninstallService(string) error             { return nil }
func (f *fakePlatform) StartService(string) error                 { return nil }
func (f *fakePlatform) StopService(string) error                  { return nil }
func (f *fakePlatform) GetAutostart() (bool, error)               { return f.autostart, nil }
func (f *fakePlatform) SetAutostart(v bool, _, _ string) error    { f.autostart = v; return nil }

func TestAuthAndCSRFMiddleware(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(ServerOptions{
		ListenAddr: "0.0.0.0:17890",
		WebMode:    true,
		Dev:        NewDevService(dir, nil),
		Agent:      NewAgentService(filepath.Join(dir, "agent.yaml"), &fakePlatform{}),
		Auth:       NewAuthManager("secret-pass"),
		Platform:   &fakePlatform{},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Unauthenticated /api/state returns authRequired=true, authenticated=false.
	resp, err := http.Get(ts.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var st AppState
	_ = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if !st.AuthRequired || st.Authenticated {
		t.Fatalf("unexpected state: %+v", st)
	}

	// Protected route without cookie returns 401.
	resp, err = http.Get(ts.URL + "/api/dev/config")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// Cross-origin POST is rejected with 403.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/auth/login", strings.NewReader(`{"token":"secret-pass"}`))
	req.Header.Set("Origin", "http://evil.example.com")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin, got %d", resp.StatusCode)
	}

	// Valid login sets cookie and grants access.
	resp, err = http.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"token":"secret-pass"}`))
	if err != nil {
		t.Fatal(err)
	}
	cookies := resp.Cookies()
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(cookies) == 0 {
		t.Fatalf("login failed: status=%d cookies=%d", resp.StatusCode, len(cookies))
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/dev/config", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with session cookie, got %d", resp.StatusCode)
	}
}

func TestLocalOnlyEndpointsRejectRemote(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(ServerOptions{
		Dev:      NewDevService(dir, nil),
		Agent:    NewAgentService(filepath.Join(dir, "agent.yaml"), &fakePlatform{}),
		Auth:     NewAuthManager(""),
		Platform: &fakePlatform{},
	})

	req := httptest.NewRequest(http.MethodPost, "/api/local/pick-dir", strings.NewReader(`{}`))
	req.RemoteAddr = "192.168.1.50:54321"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for remote pick-dir, got %d", rec.Code)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/local/pick-dir", strings.NewReader(`{}`))
	req2.RemoteAddr = "127.0.0.1:54321"
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 for local pick-dir, got %d", rec2.Code)
	}
}

func TestDevPersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	dev := NewDevService(dir, nil)
	tok := "1111111111111111111111111111111111111111111111111111111111111111"

	cfg, err := dev.SaveConfig(DevConfig{
		Server:     "http://127.0.0.1:8080/",
		Token:      tok,
		DefaultOut: filepath.Join(dir, "out"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.HasToken || cfg.Server != "http://127.0.0.1:8080" {
		t.Fatalf("unexpected saved config: %+v", cfg)
	}

	// Saving again without Token preserves existing token.
	cfg2, err := dev.SaveConfig(DevConfig{
		Server:     "http://127.0.0.1:9090",
		DefaultOut: filepath.Join(dir, "out2"),
	})
	if err != nil || !cfg2.HasToken {
		t.Fatalf("expected preserved token, got %+v err=%v", cfg2, err)
	}

	al, err := dev.SaveAliases(AgentAliasesDTO{
		Default: "qa",
		Agents:  map[string]string{"qa": "win-qa-01"},
	})
	if err != nil || al.Default != "qa" || al.Agents["qa"] != "win-qa-01" {
		t.Fatalf("unexpected aliases: %+v err=%v", al, err)
	}

	pr, err := dev.SavePresets([]FetchPreset{{
		Name:      "daily",
		Agent:     "qa",
		Paths:     []string{"Log"},
		Since:     "24h",
		Sync:      true,
		NoExtract: true, // should be cleared when Sync is true
	}})
	if err != nil || len(pr) != 1 || pr[0].NoExtract {
		t.Fatalf("unexpected presets: %+v err=%v", pr, err)
	}
}

func TestAgentConfigValidationAndServiceConflict(t *testing.T) {
	dir := t.TempDir()
	allowDir := filepath.Join(dir, "logs")
	_ = os.MkdirAll(allowDir, 0700)
	plat := &fakePlatform{
		serviceStatus: ServiceStatus{Supported: true, Installed: true, State: "running"},
	}
	cfgPath := filepath.Join(dir, "agent.yaml")
	agentSvc := NewAgentService(cfgPath, plat)

	// Invalid token rejected before writing agent.yaml.
	_, err := agentSvc.SaveConfig(AgentConfigDTO{
		Server:      "http://127.0.0.1:8080",
		Token:       "bad-token",
		AgentID:     "win01",
		WorkDir:     filepath.Join(dir, "work"),
		LogDir:      filepath.Join(dir, "agent-logs"),
		MaxFileMB:   10,
		MaxUploadMB: 10,
		MaxTotalMB:  100,
		AllowPaths:  []string{allowDir},
	})
	if err == nil {
		t.Fatal("expected validation error for invalid token")
	}
	if _, statErr := os.Stat(cfgPath); !os.IsNotExist(statErr) {
		t.Fatal("invalid config should not be written to disk")
	}

	// Valid config saves cleanly.
	view, err := agentSvc.SaveConfig(AgentConfigDTO{
		Server:       "http://127.0.0.1:8080",
		Token:        "2222222222222222222222222222222222222222222222222222222222222222",
		AgentID:      "win01",
		PollInterval: "10ms",
		WorkDir:      filepath.Join(dir, "work"),
		LogDir:       filepath.Join(dir, "agent-logs"),
		MaxFileMB:    10,
		MaxUploadMB:  10,
		MaxTotalMB:   100,
		AllowPaths:   []string{allowDir},
	})
	if err != nil || !view.Exists || view.ValidationError != "" {
		t.Fatalf("expected valid config view, got %+v err=%v", view, err)
	}

	// Starting foreground while Windows service is running must fail.
	if err := agentSvc.Start(); err == nil {
		t.Fatal("expected foreground start to be blocked while Windows service is running")
	}
}

func TestDesktopEndToEndWithRelay(t *testing.T) {
	root := t.TempDir()
	relayDir := filepath.Join(root, "relay")
	if err := os.MkdirAll(filepath.Join(relayDir, "files"), 0700); err != nil {
		t.Fatal(err)
	}
	store, err := relay.OpenStore(filepath.Join(relayDir, "relay.db"), time.Minute, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	clientTok := "1111111111111111111111111111111111111111111111111111111111111111"
	agentTok := "2222222222222222222222222222222222222222222222222222222222222222"
	relaySrv := httptest.NewServer(relay.NewServer(store, relay.Config{
		DataDir:      relayDir,
		MaxUploadMB:  10,
		PollWaitMax:  config.Duration{Duration: time.Second},
		ClientTokens: []string{clientTok},
		AgentTokens:  []string{agentTok},
	}).Handler())
	defer relaySrv.Close()

	allowDir := filepath.Join(root, "app-logs")
	if err := os.MkdirAll(filepath.Join(allowDir, "Sub"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(allowDir, "Sub", "app.log"), []byte("hello desktop ui"), 0600); err != nil {
		t.Fatal(err)
	}

	devSvc := NewDevService(filepath.Join(root, "dev-home"), nil)
	if _, err := devSvc.SaveConfig(DevConfig{
		Server:     relaySrv.URL,
		Token:      clientTok,
		DefaultOut: filepath.Join(root, "downloads"),
	}); err != nil {
		t.Fatal(err)
	}

	agentSvc := NewAgentService(filepath.Join(root, "agent.yaml"), &fakePlatform{})
	if _, err := agentSvc.SaveConfig(AgentConfigDTO{
		Server:       relaySrv.URL,
		Token:        agentTok,
		AgentID:      "win01",
		PollInterval: "10ms",
		WorkDir:      filepath.Join(root, "work"),
		LogDir:       filepath.Join(root, "agent-logs"),
		MaxFileMB:    10,
		MaxUploadMB:  10,
		MaxTotalMB:   100,
		AllowPaths:   []string{allowDir},
	}); err != nil {
		t.Fatal(err)
	}

	uiSrv := httptest.NewServer(NewServer(ServerOptions{
		Dev:      devSvc,
		Agent:    agentSvc,
		Auth:     NewAuthManager(""),
		Platform: &fakePlatform{},
	}).Handler())
	defer uiSrv.Close()
	defer agentSvc.Stop()

	// Start foreground agent via API.
	resp, err := http.Post(uiSrv.URL+"/api/agent/start", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent start status: %d", resp.StatusCode)
	}

	// Trigger ping job and wait for SSE completion.
	resp, err = http.Post(uiSrv.URL+"/api/dev/ping", "application/json", strings.NewReader(`{"agent":"","waitSec":10}`))
	if err != nil {
		t.Fatal(err)
	}
	var pingJob JobSnapshot
	_ = json.NewDecoder(resp.Body).Decode(&pingJob)
	resp.Body.Close()
	if snap := waitSSEJobDone(t, uiSrv.URL+"/api/dev/jobs/"+pingJob.ID+"/events"); snap.Status != "done" {
		t.Fatalf("ping job failed: %+v", snap)
	}

	// Trigger fetch job and verify extracted file.
	outDir := filepath.Join(root, "fetched")
	body, _ := json.Marshal(FetchRequest{
		Agent:   "",
		Paths:   []string{"Sub"},
		Out:     outDir,
		WaitSec: 15,
	})
	resp, err = http.Post(uiSrv.URL+"/api/dev/fetch", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var fetchJob JobSnapshot
	_ = json.NewDecoder(resp.Body).Decode(&fetchJob)
	resp.Body.Close()
	snap := waitSSEJobDone(t, uiSrv.URL+"/api/dev/jobs/"+fetchJob.ID+"/events")
	if snap.Status != "done" || snap.OutputDir == "" {
		t.Fatalf("fetch job failed: %+v", snap)
	}
	got, err := os.ReadFile(filepath.Join(snap.OutputDir, "Sub", "app.log"))
	if err != nil || string(got) != "hello desktop ui" {
		t.Fatalf("unexpected fetched content: %q err=%v", got, err)
	}
}

func waitSSEJobDone(t *testing.T, url string) JobSnapshot {
	t.Helper()
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	var last JobSnapshot
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		var ev jobEvent
		if err := json.Unmarshal([]byte(payload), &ev); err == nil && ev.Job.ID != "" {
			last = ev.Job
			if last.Status != "running" {
				return last
			}
			continue
		}
		var snap JobSnapshot
		if err := json.Unmarshal([]byte(payload), &snap); err == nil && snap.ID != "" {
			last = snap
			if last.Status != "running" {
				return last
			}
		}
	}
	return last
}
