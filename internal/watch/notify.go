package watch

import (
	"context"
	"os/exec"
	"time"
)

// Notify shows a macOS notification via osascript. Text is passed as argv,
// not interpolated into the script, so no AppleScript escaping is needed.
func Notify(title, message string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	script := []string{
		"-e", "on run argv",
		"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run",
		title, message,
	}
	return exec.CommandContext(ctx, "osascript", script...).Run()
}
