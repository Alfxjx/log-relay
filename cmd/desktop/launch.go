package main

import (
	"os/exec"
	"runtime"
)

func launchDesktopWindow(targetURL string) error {
	if runtime.GOOS == "windows" {
		return launchWindowsApp(targetURL)
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("open", targetURL).Start()
	}
	return exec.Command("xdg-open", targetURL).Start()
}
