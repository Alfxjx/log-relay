//go:build windows

package desktop

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	autostartRegPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	autostartRegName = "LogRelayUI"
)

var (
	shell32           = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteW = shell32.NewProc("ShellExecuteW")
)

func (defaultPlatform) LaunchAppWindow(targetURL string) error {
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("LocalAppData"), "Google", "Chrome", "Application", "chrome.exe"),
	}
	for _, bin := range candidates {
		if strings.TrimSpace(bin) == "" {
			continue
		}
		if _, err := os.Stat(bin); err == nil {
			cmd := exec.Command(bin, "--app="+targetURL, "--new-window")
			if err := cmd.Start(); err == nil {
				return nil
			}
		}
	}
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", targetURL)
	return cmd.Start()
}

func (defaultPlatform) PickDirectory(title string) (string, error) {
	if strings.TrimSpace(title) == "" {
		title = "选择文件夹"
	}
	script := `Add-Type -AssemblyName System.Windows.Forms
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = $env:LR_DIALOG_TITLE
$d.UseDescriptionForTitle = $true
if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.SelectedPath) }`
	return runPowerShellDialog(script, map[string]string{
		"LR_DIALOG_TITLE": title,
	})
}

func (defaultPlatform) PickFile(title, filter string) (string, error) {
	if strings.TrimSpace(title) == "" {
		title = "选择文件"
	}
	if strings.TrimSpace(filter) == "" {
		filter = "Zip Archives (*.zip)|*.zip|All Files (*.*)|*.*"
	}
	script := `Add-Type -AssemblyName System.Windows.Forms
$d = New-Object System.Windows.Forms.OpenFileDialog
$d.Title = $env:LR_DIALOG_TITLE
$d.Filter = $env:LR_DIALOG_FILTER
if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.FileName) }`
	return runPowerShellDialog(script, map[string]string{
		"LR_DIALOG_TITLE":  title,
		"LR_DIALOG_FILTER": filter,
	})
}

func runPowerShellDialog(script string, extraEnv map[string]string) (string, error) {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-STA", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	env := os.Environ()
	for k, v := range extraEnv {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("open dialog: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (defaultPlatform) OpenDirectory(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("path is empty")
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	cmd := exec.Command("explorer.exe", path)
	return cmd.Start()
}

func (defaultPlatform) IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func (defaultPlatform) RelaunchElevated(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verbPtr, _ := windows.UTF16PtrFromString("runas")
	filePtr, _ := windows.UTF16PtrFromString(exe)
	paramStr := quoteWindowsArgs(args)
	var paramPtr *uint16
	if paramStr != "" {
		paramPtr, _ = windows.UTF16PtrFromString(paramStr)
	}
	dirPtr, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(filePtr)),
		uintptr(unsafe.Pointer(paramPtr)),
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(windows.SW_SHOWNORMAL),
	)
	if ret <= 32 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("ShellExecute runas failed: %w", callErr)
		}
		return fmt.Errorf("ShellExecute runas failed with code %d", ret)
	}
	return nil
}

func quoteWindowsArgs(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, a := range args {
		quoted = append(quoted, syscall.EscapeArg(a))
	}
	return strings.Join(quoted, " ")
}

func (defaultPlatform) QueryService(name string) ServiceStatus {
	st := ServiceStatus{Supported: true, State: "unknown"}
	m, err := mgr.Connect()
	if err != nil {
		st.Error = err.Error()
		return st
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		st.Installed = false
		st.State = "not_installed"
		return st
	}
	defer s.Close()
	st.Installed = true
	if cfg, cErr := s.Config(); cErr == nil {
		st.Executable = cfg.BinaryPathName
	}
	status, err := s.Query()
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.State = serviceStateString(status.State)
	return st
}

func (defaultPlatform) InstallService(name, exePath, configPath string) error {
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		return err
	}
	absCfg, err := filepath.Abs(configPath)
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect service manager (admin required): %w", err)
	}
	defer m.Disconnect()
	if existing, err := m.OpenService(name); err == nil {
		existing.Close()
		return fmt.Errorf("service %s is already installed", name)
	}
	s, err := m.CreateService(name, absExe, mgr.Config{
		DisplayName: "LogRelay Agent",
		Description: "LogRelay remote log collection and deployment agent",
		StartType:   mgr.StartAutomatic,
	}, "--service", "-c", absCfg)
	if err != nil {
		return fmt.Errorf("create service %s: %w", name, err)
	}
	s.Close()
	return nil
}

func (defaultPlatform) UninstallService(name string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect service manager (admin required): %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return fmt.Errorf("open service %s: %w", name, err)
	}
	defer s.Close()
	if status, qErr := s.Query(); qErr == nil && status.State != svc.Stopped {
		if status.State != svc.StopPending {
			_, _ = s.Control(svc.Stop)
		}
		_ = waitServiceState(s, svc.Stopped, 15*time.Second)
	}
	if err := s.Delete(); err != nil {
		return fmt.Errorf("delete service %s: %w", name, err)
	}
	return nil
}

func (defaultPlatform) StartService(name string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect service manager (admin required): %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return fmt.Errorf("open service %s: %w", name, err)
	}
	defer s.Close()
	if status, err := s.Query(); err == nil && status.State == svc.Running {
		return nil
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("start service %s: %w", name, err)
	}
	return waitServiceState(s, svc.Running, 20*time.Second)
}

func (defaultPlatform) StopService(name string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect service manager (admin required): %w", err)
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
			return fmt.Errorf("stop service %s: %w", name, err)
		}
	}
	return waitServiceState(s, svc.Stopped, 20*time.Second)
}

func waitServiceState(s *mgr.Service, desired svc.State, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == desired {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for service state %s", serviceStateString(desired))
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func serviceStateString(state svc.State) string {
	switch state {
	case svc.Stopped:
		return "stopped"
	case svc.StartPending:
		return "start_pending"
	case svc.StopPending:
		return "stop_pending"
	case svc.Running:
		return "running"
	default:
		return "unknown"
	}
}

func (defaultPlatform) GetAutostart() (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, autostartRegPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer k.Close()
	val, _, err := k.GetStringValue(autostartRegName)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(val) != "", nil
}

func (defaultPlatform) SetAutostart(enabled bool, exePath, configPath string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, autostartRegPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !enabled {
		err := k.DeleteValue(autostartRegName)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		return err
	}
	absCfg, err := filepath.Abs(configPath)
	if err != nil {
		return err
	}
	cmdLine := fmt.Sprintf(`"%s" --mode=agent --tray --autostart-agent -c "%s"`, absExe, absCfg)
	return k.SetStringValue(autostartRegName, cmdLine)
}
