package rules

import (
	"context"
	"path/filepath"
	"testing"

	st "github.com/idsulik/venik/internal/suggest/suggesttest"
)

func TestLinuxSkipsMacRules(t *testing.T) {
	runner := &st.Runner{}
	env := st.Env(t, runner)
	env.GOOS = "linux"
	for _, r := range All() {
		switch r.ID() {
		case "simulator-runtimes", "simulator-unavailable-devices", "app-leftovers", "code-sign-clones", "claude-desktop":
			ss, err := r.Check(context.Background(), env)
			if err != nil || len(ss) != 0 {
				t.Errorf("%s: %+v, %v", r.ID(), ss, err)
			}
		}
	}
	if len(runner.Calls) != 0 {
		t.Errorf("macOS commands invoked on Linux: %v", runner.Calls)
	}
}

func TestLinuxEditorAndAndroidPaths(t *testing.T) {
	env := st.Env(t, nil)
	env.GOOS = "linux"
	config := filepath.Join(env.Home, "config override")
	st.SetVar(env, "XDG_CONFIG_HOME", config)
	st.File(t, filepath.Join(config, "Cursor/User/globalStorage/state.vscdb"), 5000)
	dirs, names := editorProfiles(env)
	if len(dirs) != 1 || dirs[0] != filepath.Join(config, "Cursor") || names[0] != "Cursor" {
		t.Fatalf("profiles = %v, %v", dirs, names)
	}
	st.File(t, filepath.Join(env.Home, "Android/Sdk/system-images/android-35/google_apis/x86_64/image"), 5000)
	ss, err := (Android{}).Check(context.Background(), env)
	if err != nil || len(ss) != 1 {
		t.Fatalf("Android images = %+v, %v", ss, err)
	}
}
