package mcp

import (
	"log/slog"
	"os"
	"os/exec"
	"runtime"
)

// OpenBrowser tries to open a page in the user's browser. The caller must show
// the URL as well, because there may be no browser on this machine.
func OpenBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("BROWSER") == "" {
			return // xdg-open might start a text browser in our terminal
		}
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		slog.Info("Failed to open the browser", slog.Any("error", err))
		return
	}
	go func() { _ = cmd.Wait() }()
}
