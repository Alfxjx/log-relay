package main

import (
	"context"
	"flag"
	"log"
	"os"
	"path/filepath"

	"logrelay/internal/agent"
)

func main() {
	configPath := flag.String("c", "agent.yaml", "configuration file")
	foreground := flag.Bool("foreground", false, "run in the foreground")
	flag.Parse()
	cfg, err := agent.LoadConfig(*configPath)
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
	ctx := context.Background()
	if !*foreground {
		if err := agent.RunService("logrelay-agent", runner); err != nil {
			logger.Printf("service: %v", err)
			os.Exit(1)
		}
		return
	}
	if err := runner.Run(ctx); err != nil && err != context.Canceled {
		logger.Printf("stopped: %v", err)
	}
}
