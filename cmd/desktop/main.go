package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"logrelay/internal/agent"
	"logrelay/internal/desktop"
)

func main() {
	mode := flag.String("mode", "", "UI mode: dev or agent")
	webMode := flag.Bool("web", false, "run headless web UI server without desktop window or tray")
	listen := flag.String("listen", "", "HTTP listen address (default 127.0.0.1:0 for desktop, 127.0.0.1:17890 for --web)")
	accessToken := flag.String("access-token", "", "access token required when binding non-loopback address")
	trayOnly := flag.Bool("tray", false, "start minimized in system tray without opening window")
	autostartAgent := flag.Bool("autostart-agent", false, "automatically start foreground agent on launch")
	serviceMode := flag.Bool("service", false, "run as logrelay-agent Windows service host")
	configPath := flag.String("c", "", "path to agent.yaml")
	noBrowser := flag.Bool("no-browser", false, "do not launch browser/app window on startup")
	flag.Parse()

	if *serviceMode {
		runWindowsService(*configPath)
		return
	}

	if *mode != "" && *mode != "dev" && *mode != "agent" {
		log.Fatalf("invalid --mode %q (must be dev or agent)", *mode)
	}

	listenAddr := strings.TrimSpace(*listen)
	if listenAddr == "" {
		if *webMode {
			listenAddr = "127.0.0.1:17890"
		} else {
			listenAddr = "127.0.0.1:0"
		}
	}

	token := strings.TrimSpace(*accessToken)
	if !desktop.IsLoopbackListen(listenAddr) && token == "" {
		generated, err := desktop.GenerateRandomToken()
		if err != nil {
			log.Fatalf("generate access token: %v", err)
		}
		token = generated
		fmt.Printf("Non-loopback listen detected (%s). Generated access token: %s\n", listenAddr, token)
	}

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		log.Fatalf("listen %s: %v", listenAddr, err)
	}
	actualAddr := ln.Addr().String()
	uiURL := formatBrowserURL(actualAddr)

	devSvc := desktop.NewDevService("", nil)
	agentSvc := desktop.NewAgentService(*configPath, nil)
	authMgr := desktop.NewAuthManager(token)

	srv := desktop.NewServer(desktop.ServerOptions{
		ListenAddr:  actualAddr,
		WebMode:     *webMode,
		InitialMode: *mode,
		Dev:         devSvc,
		Agent:       agentSvc,
		Auth:        authMgr,
	})

	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("http server error: %v", err)
		}
	}()

	if *autostartAgent {
		if err := agentSvc.Start(); err != nil {
			log.Printf("autostart foreground agent skipped: %v", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *webMode {
		fmt.Printf("LogRelay Web UI listening at %s\n", uiURL)
		if token != "" {
			fmt.Printf("Access Token: %s\n", token)
		}
		<-ctx.Done()
	} else {
		fmt.Printf("LogRelay UI listening at %s\n", uiURL)
		if !*trayOnly && !*noBrowser {
			_ = launchDesktopWindow(uiURL)
		}
		desktop.RunTray(ctx, desktop.TrayCallbacks{
			OnOpen: func() {
				_ = launchDesktopWindow(uiURL)
			},
			OnToggleAgent: func() {
				if agentSvc.IsRunning() {
					_ = agentSvc.Stop()
				} else {
					_ = agentSvc.Start()
				}
			},
			IsAgentActive: agentSvc.IsRunning,
			OnExit:        stop,
		})
	}

	_ = agentSvc.Stop()
	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutCtx)
}

func runWindowsService(explicitCfg string) {
	cfgPath := desktop.ResolveAgentConfigPath(explicitCfg)
	cfg, err := agent.LoadConfig(cfgPath)
	if err != nil {
		log.Fatal(err)
	}
	logFile, err := os.OpenFile(filepath.Join(cfg.Log.Dir, "agent.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		log.Fatal(err)
	}
	defer logFile.Close()
	logger := log.New(logFile, "", log.LstdFlags)
	runner := agent.NewRunner(cfg, logger)
	if err := agent.RunService("logrelay-agent", runner); err != nil {
		logger.Printf("service: %v", err)
		os.Exit(1)
	}
}

func formatBrowserURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%s", host, port)
}
