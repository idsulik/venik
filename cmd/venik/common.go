package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/idsulik/venik/internal/config"
	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/store"
)

// cfg is loaded once in the root command's PersistentPreRunE.
var cfg = &config.Config{}

func loadConfig(*cobra.Command, []string) error {
	c, _, err := config.Load()
	if err != nil {
		return err
	}
	cfg = c
	return nil
}

func openStore() (*store.Store, error) {
	p, err := store.DefaultPath()
	if err != nil {
		return nil, err
	}
	return store.Open(p)
}

// pick returns the flag value if the user set it, else the config value (if
// any), else the flag's default.
func pick(cmd *cobra.Command, flag, flagVal, cfgVal string) string {
	if cmd.Flags().Changed(flag) || cfgVal == "" {
		return flagVal
	}
	return cfgVal
}

func parseSizeFlag(name, v string) (int64, error) {
	n, err := size.Parse(v)
	if err != nil {
		return 0, fmt.Errorf("--%s: %w", name, err)
	}
	return n, nil
}

func parseDurFlag(name, v string) (time.Duration, error) {
	d, err := size.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("--%s: %w", name, err)
	}
	return d, nil
}

// resolveRoot makes a path absolute and resolves symlinks, the same way the
// scanner does, so snapshot roots compare equal.
func resolveRoot(p string) (string, error) {
	abs, err := filepath.Abs(config.ExpandHome(p))
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		abs = r
	}
	return abs, nil
}

func warnf(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "venik: "+format+"\n", a...)
}
