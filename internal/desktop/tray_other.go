//go:build !windows

package desktop

import "context"

// RunTray is a no-op on non-Windows platforms.
func RunTray(ctx context.Context, _ TrayCallbacks) {
	<-ctx.Done()
}
