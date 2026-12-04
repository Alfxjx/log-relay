//go:build windows

package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type windowsServiceController struct{}

func newServiceController() ServiceController {
	return windowsServiceController{}
}

func (windowsServiceController) Stop(ctx context.Context, name string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect scm: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return fmt.Errorf("open service %s: %w", name, err)
	}
	defer s.Close()
	status, err := s.Query()
	if err != nil {
		return fmt.Errorf("query service %s: %w", name, err)
	}
	if status.State == svc.Stopped {
		return nil
	}
	if status.State != svc.StopPending {
		if _, err := s.Control(svc.Stop); err != nil {
			return fmt.Errorf("send stop to %s: %w", name, err)
		}
	}
	return waitForServiceState(ctx, s, name, svc.Stopped)
}

func (windowsServiceController) Start(ctx context.Context, name string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect scm: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return fmt.Errorf("open service %s: %w", name, err)
	}
	defer s.Close()
	status, err := s.Query()
	if err != nil {
		return fmt.Errorf("query service %s: %w", name, err)
	}
	if status.State == svc.Running {
		return nil
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("start service %s: %w", name, err)
	}
	return waitForServiceState(ctx, s, name, svc.Running)
}

func waitForServiceState(ctx context.Context, s *mgr.Service, name string, desired svc.State) error {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := s.Query()
		if err != nil {
			return fmt.Errorf("query service %s: %w", name, err)
		}
		if status.State == desired {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for service %s state %d: %w", name, desired, ctx.Err())
		case <-ticker.C:
		}
	}
}

type windowsProcessController struct{}

func newProcessController() ProcessController {
	return windowsProcessController{}
}

func (windowsProcessController) StopProcess(ctx context.Context, imageName string) error {
	out, err := exec.CommandContext(ctx, "taskkill.exe", "/IM", imageName, "/F", "/T").CombinedOutput()
	if err == nil {
		time.Sleep(500 * time.Millisecond)
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 128 {
		return nil
	}
	return fmt.Errorf("taskkill %s: %v (%s)", imageName, err, strings.TrimSpace(string(out)))
}

func (windowsProcessController) RunScheduledTask(ctx context.Context, taskName string) error {
	out, err := exec.CommandContext(ctx, "schtasks.exe", "/Run", "/TN", taskName).CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks /Run /TN %s: %v (%s)", taskName, err, strings.TrimSpace(string(out)))
	}
	return nil
}
