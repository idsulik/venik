package watch

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Only paired builds (make macos) launch a sibling application.
var companion string

// Notify passes both strings as arguments, never as script source.
func Notify(title, message string) error {
	if companion != "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		helper := notificationExecutable(exe, companion)
		return notifyApp(helper, title, message)
	}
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

// make macos ships the same binary next to the app and in Contents/Helpers.
func notificationExecutable(exe, app string) string {
	dir := filepath.Dir(exe)
	contents := filepath.Dir(dir)
	if filepath.Base(dir) == "Helpers" && filepath.Base(contents) == "Contents" {
		return filepath.Join(contents, "MacOS", "Venik")
	}
	return filepath.Join(dir, app, "Contents", "MacOS", "Venik")
}

// Allow time for the first macOS permission prompt.
func notifyApp(helper, title, message string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, helper, "--notify", title, message).CombinedOutput()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("Venik.app: %w %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
