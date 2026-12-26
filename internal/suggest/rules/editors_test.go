package rules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idsulik/venik/internal/suggest"
	st "github.com/idsulik/venik/internal/suggest/suggesttest"
)

func TestEditorState(t *testing.T) {
	env := st.Env(t, nil)
	defer func(v int64) { stateDBBig = v }(stateDBBig)
	stateDBBig = 10_000
	cursor := filepath.Join(env.Home, "Library/Application Support/Cursor")
	st.File(t, filepath.Join(cursor, "User/globalStorage/state.vscdb"), 8_000)
	st.File(t, filepath.Join(cursor, "User/globalStorage/state.vscdb.backup"), 8_000)
	st.File(t, filepath.Join(cursor, "CachedData/abc/x"), 3000)
	st.File(t, filepath.Join(cursor, "User/workspaceStorage/old1/state"), 3000)
	st.File(t, filepath.Join(cursor, "User/workspaceStorage/old2/state"), 3000)
	st.Age(t, filepath.Join(cursor, "User/workspaceStorage/old1"), 90*day)
	st.Age(t, filepath.Join(cursor, "User/workspaceStorage/old2"), 90*day)
	st.File(t, filepath.Join(cursor, "User/workspaceStorage/fresh/state"), 3000)
	// a custom profile in a dot dir; small db: only CachedData reported
	custom := filepath.Join(env.Home, ".cursor_personal")
	st.File(t, filepath.Join(custom, "User/globalStorage/state.vscdb"), 100)
	st.File(t, filepath.Join(custom, "CachedData/v/x"), 3000)
	// a dot dir without state.vscdb is not an editor profile
	st.File(t, filepath.Join(env.Home, ".other/CachedData/x"), 3000)
	// VS Code: a big db that is all live data (VACUUM would not help)
	code := filepath.Join(env.Home, "Library/Application Support/Code")
	st.File(t, filepath.Join(code, "User/globalStorage/state.vscdb"), 20_000)
	q := func(db, sql string) string { return "sqlite3 file:" + db + "?immutable=1 " + sql }
	const pragma, chats = "PRAGMA page_size; PRAGMA freelist_count;", "SELECT count(*) FROM cursorDiskKV WHERE key >= 'composerData:' AND key < 'composerData;';"
	cursorDB, codeDB := filepath.Join(cursor, "User/globalStorage/state.vscdb"), filepath.Join(code, "User/globalStorage/state.vscdb")
	env.Run = &st.Runner{Script: map[string]st.Resp{
		q(cursorDB, pragma): {Out: "4096\n100000\n"}, q(cursorDB, chats): {Out: "42\n"},
		q(codeDB, pragma): {Out: "4096\n1\n"},
	}}

	got := check(t, EditorState{}, env)
	want := []string{
		"editor-state:db:Cursor", "editor-state:cached-data:Cursor", "editor-state:workspaces:Cursor",
		"editor-state:cached-data:~/.cursor_personal", "editor-state:db:Code",
	}
	if len(got) != len(want) {
		t.Errorf("got %v", keys(got))
	}
	for _, id := range want {
		if _, ok := got[id]; !ok {
			t.Errorf("missing %s (got %v)", id, keys(got))
		}
	}
	db := got["editor-state:db:Cursor"]
	if db.Safety != suggest.Review || len(db.Paths) != 2 || len(db.Commands) != 2 || !strings.Contains(db.Commands[0], "'VACUUM'") ||
		db.Facts[0].Value != "state.vscdb, 42 chats" || !strings.HasPrefix(db.Facts[1].Value, "frees ~") {
		t.Errorf("db: %+v", db)
	}
	// all live data: no VACUUM command, advice to delete chats
	if c := got["editor-state:db:Code"]; len(c.Commands) != 0 || !strings.Contains(c.How, "delete old chats") ||
		c.Facts[0].Value != "state.vscdb" || !strings.HasPrefix(c.Facts[1].Value, "would free only") {
		t.Errorf("live db: %+v", c)
	}
	if s := got["editor-state:cached-data:Cursor"]; s.Safety != suggest.Safe || !strings.HasPrefix(s.Commands[0], "rm -rf ") {
		t.Errorf("cached data: %+v", s)
	}
	if s := got["editor-state:workspaces:Cursor"]; s.Safety != suggest.Review || len(s.Paths) != 2 || strings.Contains(strings.Join(s.Paths, " "), "fresh") {
		t.Errorf("workspaces: %+v", s)
	}
}

func TestClaudeDesktop(t *testing.T) {
	env := st.Env(t, nil)
	if got := check(t, ClaudeDesktop{}, env); len(got) != 0 {
		t.Fatalf("no app dir: %v", keys(got))
	}
	dir := filepath.Join(env.Home, "Library/Application Support/Claude")
	st.File(t, filepath.Join(dir, "vm_bundles/claudevm.bundle/rootfs.img"), 5000)
	st.File(t, filepath.Join(dir, "Cache/Cache_Data/f"), 3000)
	got := check(t, ClaudeDesktop{}, env)
	if s := got["claude-desktop:vm-bundles"]; s.Safety != suggest.Review || len(s.Evidence) != 1 || len(s.Commands) != 1 {
		t.Errorf("vm: %+v", s)
	}
	if s := got["claude-desktop:cache"]; s.Safety != suggest.Safe {
		t.Errorf("cache: %+v", s)
	}
}

func TestAISessions(t *testing.T) {
	env := st.Env(t, nil)
	proj := filepath.Join(env.Home, ".claude/projects/-Users-x-repo")
	old := time.Now().Add(-40 * day)
	for _, p := range []string{"a.jsonl", "sess/subagents/b.jsonl", "memory/MEMORY.md", "new.jsonl"} {
		st.File(t, filepath.Join(proj, p), 5000)
		if p != "new.jsonl" {
			if err := os.Chtimes(filepath.Join(proj, p), old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	codex := filepath.Join(env.Home, ".codex/sessions/2026/10/01")
	st.File(t, filepath.Join(codex, "rollout-1.jsonl"), 5000)
	if err := os.Chtimes(filepath.Join(codex, "rollout-1.jsonl"), old, old); err != nil {
		t.Fatal(err)
	}
	compressed := filepath.Join(codex, "rollout-2.jsonl.zst")
	st.File(t, compressed, 5000)
	if err := os.Chtimes(compressed, old, old); err != nil {
		t.Fatal(err)
	}
	got := check(t, AISessions{}, env)
	cl, ok := got["ai-cli-sessions:claude-code"]
	if !ok || cl.Safety != suggest.Review || !strings.Contains(cl.Facts[0].Value, "2 transcripts") {
		t.Fatalf("claude: %v %+v", keys(got), cl)
	}
	if !strings.Contains(cl.Commands[0], "venik claude analyze --older-than 720h0m0s") || cl.Size <= 0 || cl.Reclaimable == nil {
		t.Errorf("claude command/size: %+v", cl)
	}
	if s, ok := got["ai-cli-sessions:codex"]; !ok || !strings.Contains(s.Facts[0].Value, "2 transcripts") || !strings.Contains(s.Commands[0], "venik codex analyze") {
		t.Errorf("codex: %+v", s)
	}
	// a longer threshold leaves nothing
	env.SessionsOlder = 60 * day
	if got := check(t, AISessions{}, env); len(got) != 0 {
		t.Errorf("60d: %v", keys(got))
	}
}
