package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"logrelay/internal/fetch"
	"logrelay/internal/push"
)

func main() {
	options := push.Options{Wait: 10 * time.Minute}
	flag.StringVar(&options.Server, "server", "http://127.0.0.1:8080", "relay server")
	token := flag.String("token", "", "client token")
	tokenFile := flag.String("token-file", filepath.Join(userHome(), ".logrelay", "token"), "client token file")
	agentsFile := flag.String("agents-file", filepath.Join(userHome(), ".logrelay", "agents.yaml"), "agent alias YAML file")
	flag.StringVar(&options.TargetAgentID, "agent", "", "target agent_id or alias (required)")
	flag.StringVar(&options.Target, "target", "", "deploy target name configured on the agent (required)")
	flag.StringVar(&options.FilePath, "file", "", "path to release .zip package (required)")
	flag.DurationVar(&options.Wait, "wait", options.Wait, "maximum task wait")
	flag.Parse()
	if *token == "" {
		value, err := fetch.ReadToken(*tokenFile)
		if err != nil {
			fatal(1, "read client token: %v", err)
		}
		options.Token = value
	} else {
		options.Token = *token
	}
	resolvedAgent, err := fetch.ResolveAgent(*agentsFile, options.TargetAgentID)
	if err != nil {
		fatal(1, "resolve agent alias: %v", err)
	}
	options.TargetAgentID = resolvedAgent
	_, err = push.Run(context.Background(), options, os.Stdout)
	if err == nil {
		return
	}
	var failure *fetch.TaskFailure
	if errors.As(err, &failure) {
		fatal(2, "deploy failed: %v", failure)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		fatal(3, "wait timed out; check whether the remote agent is online")
	}
	fatal(1, "%v", err)
}

func userHome() string {
	home, _ := os.UserHomeDir()
	return home
}

func fatal(code int, format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(code)
}
