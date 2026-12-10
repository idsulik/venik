package watch

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

// Notify uses the desktop notification service. Servers without a desktop can
// use --print-only or --on-low scan instead.
func Notify(title, message string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "notify-send", "--app-name=venik", "--", title, message).Run(); err != nil {
		return fmt.Errorf("desktop notification failed (requires notify-send and a desktop session; use --print-only on servers): %w", err)
	}
	return nil
}
