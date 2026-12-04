package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"logrelay/internal/fetch"
	"logrelay/internal/proto"
)

type parameters map[string][]string

func (p parameters) String() string { return fmt.Sprint(map[string][]string(p)) }

func (p parameters) Set(value string) error {
	parts := strings.SplitN(value, "=", 2)
	if len(parts) != 2 || parts[0] == "" {
		return fmt.Errorf("parameter must be key=value")
	}
	p[parts[0]] = append(p[parts[0]], parts[1])
	return nil
}

func main() {
	params := parameters{}
	options := fetch.Options{Type: proto.TypeCollect, Out: "./remote-logs", Wait: 10 * time.Minute}
	flag.StringVar(&options.Server, "server", "http://127.0.0.1:8080", "relay server")
	token := flag.String("token", "", "client token")
	tokenFile := flag.String("token-file", filepath.Join(userHome(), ".logrelay", "token"), "client token file")
	agentsFile := flag.String("agents-file", filepath.Join(userHome(), ".logrelay", "agents.yaml"), "agent alias YAML file")
	flag.StringVar(&options.TargetAgentID, "agent", "", "target agent_id or alias (optional)")
	flag.StringVar(&options.Type, "type", proto.TypeCollect, "ping or collect_logs")
	flag.Var(params, "param", "task parameter key=value; repeat for arrays")
	flag.StringVar(&options.Out, "out", options.Out, "download directory")
	flag.DurationVar(&options.Wait, "wait", options.Wait, "maximum task wait")
	flag.BoolVar(&options.NoExtract, "no-extract", false, "keep zip without extracting")
	flag.BoolVar(&options.Sync, "sync", false, "incremental sync into --out (skip unchanged files, append growing logs)")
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
	options.Params = params
	_, err = fetch.Run(context.Background(), options, os.Stdout)
	if err == nil {
		return
	}
	var failure *fetch.TaskFailure
	if errors.As(err, &failure) {
		fatal(2, "task failed: %v", failure)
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
