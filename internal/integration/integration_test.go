package integration

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"logrelay/internal/agent"
	"logrelay/internal/config"
	"logrelay/internal/fetch"
	"logrelay/internal/proto"
	"logrelay/internal/push"
	"logrelay/internal/relay"
)

func TestEndToEnd(t *testing.T) {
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
	cfg := relay.Config{DataDir: relayDir, MaxUploadMB: 10, PollWaitMax: config.Duration{Duration: time.Second},
		ClientTokens: []string{"1111111111111111111111111111111111111111111111111111111111111111"},
		AgentTokens:  []string{"2222222222222222222222222222222222222222222222222222222222222222"}}
	address := reserveAddress(t)
	httpServer := startRelay(t, address, cfg, store)
	logs := filepath.Join(root, "logs")
	if err := os.MkdirAll(filepath.Join(logs, "Upload"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logs, "Upload", "upload.txt"), []byte("remote upload failure"), 0600); err != nil {
		t.Fatal(err)
	}
	agentCfg := agent.Config{Server: "http://" + address, Token: cfg.AgentTokens[0], WorkDir: filepath.Join(root, "work"),
		AllowPaths: []string{logs}, MaxFileMB: 10, MaxUploadMB: 10, PollInterval: config.Duration{Duration: time.Millisecond}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- agent.NewRunner(agentCfg, log.New(io.Discard, "", 0)).Run(ctx) }()
	output := &bytes.Buffer{}
	result, err := fetch.Run(ctx, fetch.Options{Server: "http://" + address, Token: cfg.ClientTokens[0], Type: proto.TypePing,
		Out: filepath.Join(root, "download"), Wait: 10 * time.Second}, output)
	if err != nil {
		t.Fatalf("ping: %v %s", err, output)
	}
	result, err = fetch.Run(ctx, fetch.Options{Server: "http://" + address, Token: cfg.ClientTokens[0], Type: proto.TypeCollect,
		Params: map[string][]string{"since": {"72h"}, "paths": {"Upload"}}, Out: filepath.Join(root, "download"), Wait: 10 * time.Second}, output)
	if err != nil {
		t.Fatalf("collect: %v %s", err, output)
	}
	data, err := os.ReadFile(filepath.Join(result.Dir, "Upload", "upload.txt"))
	if err != nil || string(data) != "remote upload failure" {
		t.Fatalf("retrieved file: %q %v", data, err)
	}
	manifest, err := os.ReadFile(filepath.Join(result.Dir, "logrelay-manifest.json"))
	if err != nil || !bytes.Contains(manifest, []byte(`"files_count": 1`)) {
		t.Fatalf("manifest: %s %v", manifest, err)
	}
	archive, err := zip.OpenReader(result.ZipPath)
	if err != nil {
		t.Fatal(err)
	}
	archive.Close()
	cancel()
	<-done
	_ = httpServer
}

func TestEndToEndSaaSTargetedAgent(t *testing.T) {
	root := t.TempDir()
	relayDir := filepath.Join(root, "relay")
	cfg := relay.Config{DataDir: relayDir, MaxUploadMB: 10, PollWaitMax: config.Duration{Duration: time.Second}}
	if err := relay.Prepare(cfg); err != nil {
		t.Fatal(err)
	}
	store, err := relay.OpenStore(filepath.Join(relayDir, "relay.db"), time.Minute, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	hash, _ := relay.HashPassword("secret123")
	user, err := store.RegisterUser(ctx, "dev@example.com", hash, "Dev")
	if err != nil {
		t.Fatal(err)
	}
	agentInfo, agentTok, err := store.CreateAgentWithToken(ctx, user.TenantID, "win-box", false)
	if err != nil {
		t.Fatal(err)
	}
	_, cliTok, err := store.CreateClientToken(ctx, user.TenantID, "dev-cli")
	if err != nil {
		t.Fatal(err)
	}

	address := reserveAddress(t)
	httpServer := startRelay(t, address, cfg, store)
	defer httpServer.Close()

	logs := filepath.Join(root, "logs")
	_ = os.MkdirAll(logs, 0700)
	_ = os.WriteFile(filepath.Join(logs, "app.log"), []byte("saas ok"), 0600)

	agentCfg := agent.Config{Server: "http://" + address, Token: agentTok, AgentID: agentInfo.ID,
		WorkDir: filepath.Join(root, "work"), AllowPaths: []string{logs},
		MaxFileMB: 10, MaxUploadMB: 10, PollInterval: config.Duration{Duration: time.Millisecond}}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- agent.NewRunner(agentCfg, log.New(io.Discard, "", 0)).Run(runCtx) }()

	output := &bytes.Buffer{}
	res, err := fetch.Run(runCtx, fetch.Options{
		Server:        "http://" + address,
		Token:         cliTok,
		TargetAgentID: agentInfo.ID,
		Type:          proto.TypeCollect,
		Params:        map[string][]string{"since": {"24h"}},
		Out:           filepath.Join(root, "download"),
		Wait:          10 * time.Second,
	}, output)
	if err != nil {
		t.Fatalf("fetch saas: %v %s", err, output)
	}
	data, err := os.ReadFile(filepath.Join(res.Dir, "logs", "app.log"))
	if err != nil || string(data) != "saas ok" {
		t.Fatalf("unexpected saas file: %q %v", data, err)
	}

	// Verify agent name fallback resolves to the same SaaS agent_id.
	pingByName, err := fetch.Run(runCtx, fetch.Options{
		Server:        "http://" + address,
		Token:         cliTok,
		TargetAgentID: "win-box",
		Type:          proto.TypePing,
		Out:           filepath.Join(root, "download"),
		Wait:          10 * time.Second,
	}, output)
	if err != nil || pingByName.Task.ClaimedBy != agentInfo.ID {
		t.Fatalf("ping by agent name: err=%v claimed=%q want=%q", err, pingByName.Task.ClaimedBy, agentInfo.ID)
	}
	cancel()
	<-done
}

type mockServiceController struct {
	mu       sync.Mutex
	events   []string
	failNext bool
}

func (m *mockServiceController) Stop(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, "stop:"+name)
	return nil
}

func (m *mockServiceController) Start(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, "start:"+name)
	if m.failNext {
		m.failNext = false
		return errors.New("service failed to start")
	}
	return nil
}

func makeZipPackage(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestEndToEndDeployPackage(t *testing.T) {
	root := t.TempDir()
	relayDir := filepath.Join(root, "relay")
	cfg := relay.Config{DataDir: relayDir, MaxUploadMB: 10, PollWaitMax: config.Duration{Duration: time.Second}}
	if err := relay.Prepare(cfg); err != nil {
		t.Fatal(err)
	}
	store, err := relay.OpenStore(filepath.Join(relayDir, "relay.db"), time.Minute, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	hash, _ := relay.HashPassword("secret123")
	user, err := store.RegisterUser(ctx, "deploy@example.com", hash, "Deployer")
	if err != nil {
		t.Fatal(err)
	}
	agentInfo, agentTok, err := store.CreateAgentWithToken(ctx, user.TenantID, "win-svc-box", false)
	if err != nil {
		t.Fatal(err)
	}
	_, cliTok, err := store.CreateClientToken(ctx, user.TenantID, "deploy-cli")
	if err != nil {
		t.Fatal(err)
	}

	address := reserveAddress(t)
	httpServer := startRelay(t, address, cfg, store)
	defer httpServer.Close()

	deployDir := filepath.Join(root, "svc-app")
	if err := os.MkdirAll(deployDir, 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(deployDir, "app.exe"), []byte("v1"), 0644)
	_ = os.WriteFile(filepath.Join(deployDir, "appsettings.json"), []byte("keep-me"), 0644)

	agentCfg := agent.Config{
		Server:       "http://" + address,
		Token:        agentTok,
		AgentID:      agentInfo.ID,
		WorkDir:      filepath.Join(root, "work"),
		MaxFileMB:    10,
		MaxUploadMB:  10,
		PollInterval: config.Duration{Duration: time.Millisecond},
		DeployTargets: map[string]agent.DeployTarget{
			"my-svc": {
				Dir:         deployDir,
				ServiceName: "MyWinService",
				BackupDir:   filepath.Join(root, "backups"),
				Preserve:    []string{"appsettings.json"},
				Timeout:     config.Duration{Duration: 30 * time.Second},
			},
		},
	}
	runner := agent.NewRunner(agentCfg, log.New(io.Discard, "", 0))
	svcMock := &mockServiceController{}
	runner.Services = svcMock

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runner.Run(runCtx) }()

	// 1. Successful deploy with Preserve respected.
	pkgV2 := filepath.Join(root, "release-v2.zip")
	makeZipPackage(t, pkgV2, map[string]string{
		"app.exe":          "v2",
		"appsettings.json": "overwrite-attempt",
	})
	output := &bytes.Buffer{}
	task, err := push.Run(runCtx, push.Options{
		Server:        "http://" + address,
		Token:         cliTok,
		TargetAgentID: agentInfo.ID,
		Target:        "my-svc",
		FilePath:      pkgV2,
		Wait:          10 * time.Second,
	}, output)
	if err != nil {
		t.Fatalf("push v2: %v %s", err, output)
	}
	if task.Status != proto.Done {
		t.Fatalf("expected done, got %s", task.Status)
	}
	if got, _ := os.ReadFile(filepath.Join(deployDir, "app.exe")); string(got) != "v2" {
		t.Fatalf("app.exe=%q, want v2", got)
	}
	if got, _ := os.ReadFile(filepath.Join(deployDir, "appsettings.json")); string(got) != "keep-me" {
		t.Fatalf("appsettings.json=%q, want keep-me", got)
	}
	if len(svcMock.events) != 2 || svcMock.events[0] != "stop:MyWinService" || svcMock.events[1] != "start:MyWinService" {
		t.Fatalf("unexpected service events: %v", svcMock.events)
	}

	// 2. Unknown target is rejected by agent.
	_, err = push.Run(runCtx, push.Options{
		Server:        "http://" + address,
		Token:         cliTok,
		TargetAgentID: agentInfo.ID,
		Target:        "missing-target",
		FilePath:      pkgV2,
		Wait:          10 * time.Second,
	}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "unknown deploy target") {
		t.Fatalf("expected unknown deploy target error, got %v", err)
	}

	// 3. Failed Start triggers automatic rollback to v2.
	pkgV3 := filepath.Join(root, "release-v3.zip")
	makeZipPackage(t, pkgV3, map[string]string{"app.exe": "v3"})
	svcMock.mu.Lock()
	svcMock.failNext = true
	svcMock.mu.Unlock()

	_, err = push.Run(runCtx, push.Options{
		Server:        "http://" + address,
		Token:         cliTok,
		TargetAgentID: agentInfo.ID,
		Target:        "my-svc",
		FilePath:      pkgV3,
		Wait:          10 * time.Second,
	}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(deployDir, "app.exe")); string(got) != "v2" {
		t.Fatalf("after rollback app.exe=%q, want v2", got)
	}

	cancel()
	<-done
}

type mockProcessController struct {
	mu       sync.Mutex
	events   []string
	failNext bool
}

func (m *mockProcessController) StopProcess(_ context.Context, imageName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, "kill:"+imageName)
	return nil
}

func (m *mockProcessController) RunScheduledTask(_ context.Context, taskName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, "task:"+taskName)
	if m.failNext {
		m.failNext = false
		return errors.New("schtasks failed")
	}
	return nil
}

func TestEndToEndDeployForegroundProcess(t *testing.T) {
	root := t.TempDir()
	relayDir := filepath.Join(root, "relay")
	cfg := relay.Config{DataDir: relayDir, MaxUploadMB: 10, PollWaitMax: config.Duration{Duration: time.Second}}
	if err := relay.Prepare(cfg); err != nil {
		t.Fatal(err)
	}
	store, err := relay.OpenStore(filepath.Join(relayDir, "relay.db"), time.Minute, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	hash, _ := relay.HashPassword("secret123")
	user, err := store.RegisterUser(ctx, "fg@example.com", hash, "FG")
	if err != nil {
		t.Fatal(err)
	}
	agentInfo, agentTok, err := store.CreateAgentWithToken(ctx, user.TenantID, "win-fg-box", false)
	if err != nil {
		t.Fatal(err)
	}
	_, cliTok, err := store.CreateClientToken(ctx, user.TenantID, "fg-cli")
	if err != nil {
		t.Fatal(err)
	}

	address := reserveAddress(t)
	httpServer := startRelay(t, address, cfg, store)
	defer httpServer.Close()

	deployDir := filepath.Join(root, "fg-app")
	if err := os.MkdirAll(deployDir, 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(deployDir, "ExampleApp.exe"), []byte("v1"), 0644)
	_ = os.WriteFile(filepath.Join(deployDir, "settings.json"), []byte("keep-settings"), 0644)

	agentCfg := agent.Config{
		Server:       "http://" + address,
		Token:        agentTok,
		AgentID:      agentInfo.ID,
		WorkDir:      filepath.Join(root, "work"),
		MaxFileMB:    10,
		MaxUploadMB:  10,
		PollInterval: config.Duration{Duration: time.Millisecond},
		DeployTargets: map[string]agent.DeployTarget{
			"example-app": {
				Dir:         deployDir,
				ProcessName: "ExampleApp.exe",
				StartTask:   "StartExampleApp",
				BackupDir:   filepath.Join(root, "backups"),
				Preserve:    []string{"settings.json"},
				Timeout:     config.Duration{Duration: 30 * time.Second},
			},
		},
	}
	runner := agent.NewRunner(agentCfg, log.New(io.Discard, "", 0))
	procMock := &mockProcessController{}
	runner.Processes = procMock

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runner.Run(runCtx) }()

	pkgV2 := filepath.Join(root, "fg-v2.zip")
	makeZipPackage(t, pkgV2, map[string]string{
		"ExampleApp.exe": "v2",
		"settings.json":  "overwrite-attempt",
	})
	task, err := push.Run(runCtx, push.Options{
		Server:        "http://" + address,
		Token:         cliTok,
		TargetAgentID: agentInfo.ID,
		Target:        "example-app",
		FilePath:      pkgV2,
		Wait:          10 * time.Second,
	}, &bytes.Buffer{})
	if err != nil || task.Status != proto.Done {
		t.Fatalf("push fg v2: err=%v task=%+v", err, task)
	}
	if got, _ := os.ReadFile(filepath.Join(deployDir, "ExampleApp.exe")); string(got) != "v2" {
		t.Fatalf("exe=%q, want v2", got)
	}
	if got, _ := os.ReadFile(filepath.Join(deployDir, "settings.json")); string(got) != "keep-settings" {
		t.Fatalf("settings.json=%q, want keep-settings", got)
	}
	if len(procMock.events) != 2 || procMock.events[0] != "kill:ExampleApp.exe" || procMock.events[1] != "task:StartExampleApp" {
		t.Fatalf("unexpected process events: %v", procMock.events)
	}

	pkgV3 := filepath.Join(root, "fg-v3.zip")
	makeZipPackage(t, pkgV3, map[string]string{"ExampleApp.exe": "v3"})
	procMock.mu.Lock()
	procMock.failNext = true
	procMock.mu.Unlock()
	_, err = push.Run(runCtx, push.Options{
		Server:        "http://" + address,
		Token:         cliTok,
		TargetAgentID: agentInfo.ID,
		Target:        "example-app",
		FilePath:      pkgV3,
		Wait:          10 * time.Second,
	}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(deployDir, "ExampleApp.exe")); string(got) != "v2" {
		t.Fatalf("after rollback exe=%q, want v2", got)
	}

	cancel()
	<-done
}
