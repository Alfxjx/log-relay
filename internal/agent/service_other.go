//go:build !windows

package agent

import "context"

func RunService(_ string, runner *Runner) error { return runner.Run(context.Background()) }
