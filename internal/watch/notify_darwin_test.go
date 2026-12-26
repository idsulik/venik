package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotifyApp(t *testing.T) {
	helper := filepath.Join(t.TempDir(), "Test Venik")
	script := `#!/bin/sh
[ "$#" = 3 ] && [ "$1" = --notify ] && [ "$2" = 'Disk "A"' ] && [ "$3" = '-free $HOME' ] && exit 0
echo 'notification denied' >&2
exit 1
`
	if err := os.WriteFile(helper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := notifyApp(helper, `Disk "A"`, "-free $HOME"); err != nil {
		t.Fatal(err)
	}
	if err := notifyApp(helper, "other", "message"); err == nil || !strings.Contains(err.Error(), "notification denied") {
		t.Fatalf("expected helper error, got %v", err)
	}
}

func TestNotificationExecutable(t *testing.T) {
	for _, exe := range []string{"/Applications/venik", "/Applications/Venik.app/Contents/Helpers/venik"} {
		if got := notificationExecutable(exe, "Venik.app"); got != "/Applications/Venik.app/Contents/MacOS/Venik" {
			t.Errorf("%s: unexpected notifier %s", exe, got)
		}
	}
}
