package suggest_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/idsulik/venik/internal/suggest"
	st "github.com/idsulik/venik/internal/suggest/suggesttest"
)

func TestLinuxBuiltinPaths(t *testing.T) {
	for _, custom := range []bool{false, true} {
		env := st.Env(t, &st.Runner{})
		env.GOOS = "linux"
		cache := filepath.Join(env.Home, ".cache")
		if custom {
			cache = filepath.Join(env.Home, "custom cache")
			st.SetVar(env, "XDG_CACHE_HOME", cache)
		}
		st.File(t, filepath.Join(cache, "pip", "entry"), 5000)
		// Even an existing macOS path must not be suggested on Linux.
		st.File(t, filepath.Join(env.Home, "Library/Developer/Xcode/DerivedData/entry"), 5000)
		for _, r := range suggest.BuiltinRules() {
			if r.ID() != "pip-cache" && r.ID() != "xcode-derived-data" {
				continue
			}
			ss, err := r.Check(context.Background(), env)
			if err != nil {
				t.Fatal(err)
			}
			if r.ID() == "pip-cache" {
				if len(ss) != 1 || ss[0].Paths[0] != filepath.Join(cache, "pip") {
					t.Errorf("Linux cache: %+v", ss)
				}
			} else if len(ss) != 0 {
				t.Errorf("macOS-only rule ran on Linux: %+v", ss)
			}
		}
	}
}

func TestPlatformRuleValidation(t *testing.T) {
	for _, extra := range []string{`"platforms":["linxu"]`, `"paths_by_os":{"linux":["relative/path"]}`} {
		if _, err := suggest.ParseRules([]byte(`[{"id":"x","title":"x","paths":["~/x"],"safety":"review","how":"review",` + extra + `}]`)); err == nil {
			t.Errorf("invalid platform rule accepted: %s", extra)
		}
	}
}
