//go:build !windows

package desktop

import (
	"errors"
	"os/exec"
	"runtime"
)

func (defaultPlatform) LaunchAppWindow(targetURL string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", targetURL).Start()
	default:
		return exec.Command("xdg-open", targetURL).Start()
	}
}

func (defaultPlatform) PickDirectory(string) (string, error) {
	return "", errors.New("native directory picker is only supported on Windows")
}

func (defaultPlatform) PickFile(string, string) (string, error) {
	return "", errors.New("native file picker is only supported on Windows")
}

func (defaultPlatform) OpenDirectory(string) error {
	return errors.New("open directory is only supported on Windows")
}

func (defaultPlatform) IsElevated() bool {
	return false
}

func (defaultPlatform) RelaunchElevated([]string) error {
	return errors.New("elevation is only supported on Windows")
}

func (defaultPlatform) QueryService(string) ServiceStatus {
	return ServiceStatus{Supported: false, State: "unsupported"}
}

func (defaultPlatform) InstallService(string, string, string) error {
	return errors.New("windows service control is only supported on Windows")
}

func (defaultPlatform) UninstallService(string) error {
	return errors.New("windows service control is only supported on Windows")
}

func (defaultPlatform) StartService(string) error {
	return errors.New("windows service control is only supported on Windows")
}

func (defaultPlatform) StopService(string) error {
	return errors.New("windows service control is only supported on Windows")
}

func (defaultPlatform) GetAutostart() (bool, error) {
	return false, nil
}

func (defaultPlatform) SetAutostart(bool, string, string) error {
	return errors.New("autostart registry configuration is only supported on Windows")
}
