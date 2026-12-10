package rules

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/suggest"
)

// EditorState covers VS Code-family editors (VS Code, Cursor, Windsurf, ...):
// a bloated state.vscdb, CachedData of old versions and workspaceStorage of
// projects not opened for a long time. Profiles are found in
// ~/Library/Application Support/<Editor> and in custom user-data dirs such
// as ~/.cursor_personal (any ~/.<dir> with User/globalStorage/state.vscdb).
type EditorState struct{}

// ID implements suggest.Rule.
func (EditorState) ID() string { return "editor-state" }

// Title implements suggest.Titled.
func (EditorState) Title() string {
	return "VS Code-family editor data (Cursor, VS Code, Windsurf, ...)"
}

// vscodeFamily are Application Support folder names of VS Code forks.
var vscodeFamily = []string{"Code", "Code - Insiders", "Cursor", "Windsurf", "VSCodium", "Kiro", "Trae", "Void", "Positron"}

// stateDBBig: a state.vscdb above this is reported (it is a few MB normally).
var stateDBBig int64 = 1 << 30

// vacuumMin: VACUUM is suggested when it frees at least this much (and at
// least a tenth of the file).
var vacuumMin int64 = 200 << 20

// dbFree returns the bytes of free pages inside a SQLite file, read without
// writing anything (immutable URI: no -wal/-shm files are created).
func dbFree(ctx context.Context, env *suggest.Env, path string) (int64, bool) {
	out := lines(env.Output(ctx, "sqlite3", "file:"+path+"?immutable=1", "PRAGMA page_size; PRAGMA freelist_count;"))
	if len(out) != 2 {
		return 0, false
	}
	ps, err1 := strconv.ParseInt(out[0], 10, 64)
	fl, err2 := strconv.ParseInt(out[1], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return ps * fl, true
}

// dbChats counts AI chats (composerData entries) in a VS Code-family state
// database; 0 if unknown.
func dbChats(ctx context.Context, env *suggest.Env, path string) int {
	n, _ := strconv.Atoi(env.Output(ctx, "sqlite3", "file:"+path+"?immutable=1",
		"SELECT count(*) FROM cursorDiskKV WHERE key >= 'composerData:' AND key < 'composerData;';"))
	return n
}

// workspaceIdle: workspaceStorage entries untouched this long are reported.
const workspaceIdle = 60 * 24 * time.Hour

func hasStateDB(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "User", "globalStorage", "state.vscdb"))
	return err == nil
}

// editorProfiles returns user-data dirs with their display name.
func editorProfiles(env *suggest.Env) (dirs, names []string) {
	for _, n := range vscodeFamily {
		d := env.Path("~/Library/Application Support/" + n)
		if env.OS() == "linux" {
			d = filepath.Join(env.Path("$XDG_CONFIG_HOME"), n)
		}
		if isDir(d) {
			dirs, names = append(dirs, d), append(names, n)
		}
	}
	for _, n := range listDir(env.Home) {
		d := filepath.Join(env.Home, n)
		if strings.HasPrefix(n, ".") && isDir(d) && hasStateDB(d) {
			dirs, names = append(dirs, d), append(names, "~/"+n)
		}
	}
	return dirs, names
}

// Check implements suggest.Rule.
func (EditorState) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	dirs, names := editorProfiles(env)
	now := env.Now()
	var res []suggest.Suggestion
	for i, dir := range dirs {
		if ctxDone(ctx) {
			return res, ctx.Err()
		}
		name := names[i]
		quit := "quit " + strings.TrimPrefix(name, "~/.") + " first"

		// state.vscdb (+ its backup copy): a SQLite database that grows with
		// chat history and extension state.
		var dbs []string
		var db suggest.Suggestion
		for _, f := range []string{"state.vscdb", "state.vscdb.backup"} {
			p := filepath.Join(dir, "User", "globalStorage", f)
			if m, err := env.Measure(p); err == nil && m.Size > 0 {
				dbs = append(dbs, p)
				db.AddMeasure(m)
			}
		}
		if len(dbs) > 0 && db.Size >= max(stateDBBig, env.MinSize) {
			db.ID, db.Label, db.Safety = "editor-state:db:"+name, name, suggest.Review
			db.Title = name + " state database (state.vscdb)"
			db.Paths = dbs
			free, freeOK := dbFree(ctx, env, dbs[0])
			chats := dbChats(ctx, env, dbs[0])
			what := "state.vscdb"
			if chats > 0 {
				what += fmt.Sprintf(", %d chats", chats)
			}
			db.Facts = []suggest.Fact{{Key: "what", Value: what}}
			db.Why = "The editor's global state database. Normally a few MB; it grows with AI chat history (messages, agent state, checkpoints) and never shrinks by itself."
			db.Evidence = []string{"normal size is a few MB"}
			switch {
			case freeOK && free >= max(vacuumMin, db.Size/10):
				db.Facts = append(db.Facts, suggest.Fact{Key: "vacuum", Value: "frees ~" + size.Format(free)})
				db.How = quit + ", then run the VACUUM command (no data is lost)"
				for _, p := range dbs {
					db.Commands = append(db.Commands, "sqlite3 "+suggest.ShellQuote(p)+" 'VACUUM'")
				}
			case freeOK:
				db.Facts = append(db.Facts, suggest.Fact{Key: "vacuum", Value: "would free only " + size.Format(free)})
				db.How = "the space is live chat history: delete old chats in the editor (then VACUUM frees it), or, " + quit +
					", rename the file to reset all editor state, chat history included"
			default:
				db.How = quit + ", then VACUUM (helps only if chats were deleted); otherwise delete old chats in the editor"
			}
			if freeOK {
				db.Evidence = append(db.Evidence, size.Format(free)+" of free pages inside (PRAGMA freelist_count)")
			}
			res = append(res, db)
		}

		// CachedData: compiled code caches, one folder per editor version.
		cd := filepath.Join(dir, "CachedData")
		if s, ok := measured(env, suggest.Suggestion{
			ID: "editor-state:cached-data:" + name, Label: name, Title: name + " CachedData", Safety: suggest.Safe,
			Facts:    []suggest.Fact{{Key: "what", Value: "CachedData"}},
			Why:      "Compiled JavaScript caches, one folder per editor version (old versions stay behind). The editor rebuilds what it needs on the next start.",
			How:      quit + ", then rm -rf " + suggest.ShellQuote(cd),
			Commands: []string{"rm -rf " + suggest.ShellQuote(cd)},
		}, cd); ok {
			res = append(res, s)
		}

		// workspaceStorage: per-project state; old entries belong to projects
		// that were not opened for a long time (or no longer exist).
		ws := filepath.Join(dir, "User", "workspaceStorage")
		agg := suggest.Suggestion{
			ID: "editor-state:workspaces:" + name, Label: name, Title: name + " storage of projects not opened for " + suggest.Age(workspaceIdle),
			Safety: suggest.Review, Paths: []string{},
		}
		for _, n := range listDir(ws) {
			p := filepath.Join(ws, n)
			if !isDir(p) {
				continue
			}
			m, err := env.Measure(p)
			if err != nil || m.Size == 0 || m.Newest.IsZero() || now.Sub(m.Newest) < workspaceIdle {
				continue
			}
			agg.Paths = append(agg.Paths, p)
			agg.Commands = append(agg.Commands, "rm -rf "+suggest.ShellQuote(p))
			agg.AddMeasure(m)
		}
		if len(agg.Paths) > 0 && agg.Effective() >= env.MinSize {
			agg.Facts = []suggest.Fact{{Key: "what", Value: fmt.Sprintf("workspaceStorage, %d projects", len(agg.Paths))}}
			agg.Why = "Per-project editor state (open tabs, local history, AI chat of that project, extension caches). These projects were not opened for " +
				suggest.Age(workspaceIdle) + " or longer; the editor recreates the folder when a project is opened again."
			agg.How = quit + ", then rm -rf each folder; reopening such a project loses its tabs, local history and per-project chats"
			agg.Evidence = []string{fmt.Sprintf("%d of %d folders in %s untouched for %s+ (%s)", len(agg.Paths), len(listDir(ws)), ws, suggest.Age(workspaceIdle), size.Format(agg.Size))}
			res = append(res, agg)
		}
	}
	return res, nil
}
