//go:build windows

package agent

import (
	"context"

	"golang.org/x/sys/windows/svc"
)

type serviceHandler struct {
	runner *Runner
	cancel context.CancelFunc
	done   chan struct{}
}

func (h *serviceHandler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() {
		_ = h.runner.Run(ctx)
		close(h.done)
	}()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for request := range requests {
		switch request.Cmd {
		case svc.Stop, svc.Shutdown:
			status <- svc.Status{State: svc.StopPending}
			cancel()
			<-h.done
			return false, 0
		case svc.Interrogate:
			status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
		}
	}
	return false, 0
}

func RunService(name string, runner *Runner) error {
	interactive, err := svc.IsAnInteractiveSession()
	if err == nil && interactive {
		return runner.Run(context.Background())
	}
	return svc.Run(name, &serviceHandler{runner: runner, done: make(chan struct{})})
}
