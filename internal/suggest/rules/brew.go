package rules

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/idsulik/venik/internal/suggest"
)

// BrewOrphans finds data left in $(brew --prefix)/var by formulae that are
// no longer installed (e.g. var/mysql after `brew uninstall mysql`).
type BrewOrphans struct{}

// ID implements suggest.Rule.
func (BrewOrphans) ID() string { return "homebrew-orphan-data" }

// Title implements suggest.Titled.
func (BrewOrphans) Title() string { return "Homebrew var/ data of uninstalled formulae" }

// brewVarSkip are generic var/ entries that belong to no single formula.
var brewVarSkip = map[string]bool{
	"homebrew": true, "cache": true, "run": true, "tmp": true, "www": true,
	"spool": true, "locks": true, "lock": true, "db": true, "lib": true, "log": true,
}

// brewAliases maps data dir names to formula name prefixes that own them.
var brewAliases = map[string][]string{
	"postgres":      {"postgresql", "postgis"},
	"postgresql":    {"postgresql"},
	"mysql":         {"mysql", "mariadb", "percona-server"},
	"mongodb":       {"mongodb-community", "mongodb"},
	"redis":         {"redis", "valkey"},
	"elasticsearch": {"elasticsearch", "opensearch"},
	"php-fpm":       {"php"},
	"influxdb":      {"influxdb"},
	"clickhouse":    {"clickhouse"},
	"minio":         {"minio"},
	"rabbitmq":      {"rabbitmq"},
}

// dbNames hold databases: deleting them can lose data.
var dbNames = map[string]bool{
	"postgres": true, "postgresql": true, "mysql": true, "mongodb": true, "redis": true,
	"elasticsearch": true, "influxdb": true, "clickhouse": true, "minio": true, "rabbitmq": true,
	"couchdb": true, "cassandra": true, "neo4j": true, "mariadb": true,
}

// dataName normalizes a var entry name: "postgresql@14" stays, "php-fpm.log"
// becomes "php-fpm", "mysql.err" -> "mysql".
func dataName(n string) string {
	n = strings.ToLower(n)
	for _, ext := range []string{".log", ".err", ".pid", ".sock", ".conf"} {
		n = strings.TrimSuffix(n, ext)
	}
	return n
}

func formulaBase(f string) string {
	if i := strings.IndexByte(f, '@'); i >= 0 {
		return f[:i]
	}
	return f
}

// owned reports whether some installed formula plausibly owns var entry n.
func owned(n string, formulae []string) bool {
	if strings.Contains(n, "@") { // versioned data dir: only that exact version owns it
		for _, f := range formulae {
			if f == n {
				return true
			}
		}
		return false
	}
	nb := formulaBase(n)
	prefixes := append([]string{n, nb}, brewAliases[nb]...)
	for _, f := range formulae {
		fb := formulaBase(f)
		for _, p := range prefixes {
			if f == p || fb == p || strings.HasPrefix(f, p+"@") || strings.HasPrefix(f, p+"-") {
				return true
			}
		}
		// "php-fpm" belongs to "php", "redis-sentinel" to "redis".
		if len(fb) >= 3 && strings.HasPrefix(n, fb+"-") {
			return true
		}
	}
	return false
}

// Check implements suggest.Rule.
func (BrewOrphans) Check(ctx context.Context, env *suggest.Env) ([]suggest.Suggestion, error) {
	prefix := env.Output(ctx, "brew", "--prefix")
	if prefix == "" {
		return nil, nil
	}
	list, err := env.Run.Run(ctx, "brew", "list", "--formula", "-1")
	if err != nil {
		return nil, nil // cannot tell what is installed: be conservative
	}
	formulae := lines(string(list))
	if len(formulae) == 0 {
		return nil, nil
	}
	varDir := filepath.Join(prefix, "var")
	var cands []string
	for _, sub := range []string{"", "lib", "log", "db"} {
		dir := filepath.Join(varDir, sub)
		for _, n := range listDir(dir) {
			if sub == "" && brewVarSkip[n] || strings.HasPrefix(n, ".") {
				continue
			}
			cands = append(cands, filepath.Join(dir, n))
		}
	}
	var res []suggest.Suggestion
	for _, p := range cands {
		if ctxDone(ctx) {
			return res, ctx.Err()
		}
		n := dataName(base(p))
		if owned(n, formulae) {
			continue
		}
		safety, why := suggest.Review, "Data left behind in Homebrew's var directory by a formula that is no longer installed."
		if dbNames[formulaBase(n)] {
			safety = suggest.Risky
			why = "Database files left by an uninstalled formula: they may hold your data. To keep it, reinstall the formula and dump the databases first."
		}
		s := suggest.Suggestion{
			ID: "homebrew-orphan-data:" + strings.TrimPrefix(p, varDir+"/"), Title: "Homebrew data of uninstalled " + n, Label: n,
			Safety: safety, Why: why, How: "rm -rf " + suggest.ShellQuote(p) + "   (after checking it is not needed)",
			Evidence: []string{"no installed formula matches " + n + " (`brew list --formula`)"},
		}
		if s, ok := measured(env, s, p); ok {
			res = append(res, s)
		}
	}
	return res, nil
}
