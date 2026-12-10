package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestUserDirectories(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tc := range []struct {
		key, fallback, darwin string
		get                   func() (string, error)
	}{
		{"XDG_CONFIG_HOME", ".config", "Library/Application Support", ConfigDir},
		{"XDG_DATA_HOME", ".local/share", "Library/Application Support", DataDir},
		{"XDG_STATE_HOME", ".local/state", "Library/Logs", LogDir},
	} {
		for _, override := range []string{"", "relative/invalid", filepath.Join(home, "custom path")} {
			t.Setenv(tc.key, override)
			want := filepath.Join(home, tc.fallback, "venik")
			if filepath.IsAbs(override) {
				want = filepath.Join(override, "venik")
			}
			if runtime.GOOS == "darwin" {
				want = filepath.Join(home, tc.darwin, "venik")
			}
			got, err := tc.get()
			if err != nil || got != want {
				t.Errorf("%s=%q: got %q, %v; want %q", tc.key, override, got, err, want)
			}
			if _, err := os.Stat(got); !os.IsNotExist(err) {
				t.Errorf("path lookup created %s", got)
			}
		}
	}
}
