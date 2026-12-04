package desktop

// Platform abstracts OS-specific desktop, dialog, service, and autostart operations.
type Platform interface {
	LaunchAppWindow(url string) error
	PickDirectory(title string) (string, error)
	PickFile(title, filter string) (string, error)
	OpenDirectory(path string) error
	IsElevated() bool
	RelaunchElevated(args []string) error
	QueryService(name string) ServiceStatus
	InstallService(name, exePath, configPath string) error
	UninstallService(name string) error
	StartService(name string) error
	StopService(name string) error
	GetAutostart() (bool, error)
	SetAutostart(enabled bool, exePath, configPath string) error
}

// TrayCallbacks defines actions triggered by the system tray menu.
type TrayCallbacks struct {
	OnOpen        func()
	OnToggleAgent func()
	IsAgentActive func() bool
	OnExit        func()
}

type defaultPlatform struct{}
