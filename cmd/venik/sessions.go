package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/transcript"
	"github.com/spf13/cobra"
)

func newSessionsCmd(agent string) *cobra.Command {
	parent := &cobra.Command{Use: agent, Short: "Inspect and optionally strip embedded images from " + agent + " sessions"}
	for _, action := range []string{"analyze", "strip-images"} {
		var apply, dry, jsonOut bool
		var root, age, backupDir string
		cmd := &cobra.Command{Use: action, Short: "Preview image removal and size changes", Args: cobra.NoArgs}
		if action == "strip-images" {
			cmd.Short = "Preview or replace image blocks with text, keeping original backups"
			cmd.Flags().BoolVar(&apply, "apply", false, "replace closed sessions and keep .venik.bak originals")
			cmd.Flags().StringVar(&backupDir, "backup-dir", "", "backup location for --apply (default next to each transcript)")
			cmd.Flags().BoolVar(&dry, "dry-run", false, "preview only (default)")
			cmd.MarkFlagsMutuallyExclusive("apply", "dry-run")
		}
		cmd.Flags().StringVar(&root, "sessions", "", "session directory or individual transcript")
		cmd.Flags().StringVar(&age, "older-than", "1d", "skip files modified within this duration")
		cmd.Flags().BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			d, err := parseDurFlag("older-than", age)
			if err != nil {
				return err
			}
			if d < 0 || apply && d < time.Hour {
				return fmt.Errorf("age must be nonnegative and at least 1h with --apply")
			}
			if root == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					return err
				}
				base, sub := os.Getenv("CODEX_HOME"), "sessions"
				if agent == "claude" {
					base, sub = os.Getenv("CLAUDE_CONFIG_DIR"), "projects"
				}
				if base == "" {
					base = filepath.Join(home, "."+agent)
				}
				root = filepath.Join(base, sub)
			}
			root, err = filepath.Abs(root)
			if err != nil {
				return err
			}
			cutoff := time.Now().Add(-d)
			report := struct {
				Apply     bool                `json:"apply"`
				Files     int                 `json:"files"`
				Skipped   int                 `json:"skipped"`
				Images    int                 `json:"image_blocks"`
				Reduction int64               `json:"reduction_before_backups"`
				Items     []transcript.Result `json:"items"`
			}{Apply: apply}
			err = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if cmd.Context().Err() != nil {
					return cmd.Context().Err()
				}
				if e.IsDir() {
					return nil
				}
				if !e.Type().IsRegular() || !(strings.HasSuffix(p, ".jsonl") || strings.HasSuffix(p, ".jsonl.zst")) {
					if p == root {
						return fmt.Errorf("expected a regular .jsonl or .jsonl.zst file")
					}
					return nil
				}
				var backup string
				if apply {
					backup = p + ".venik.bak"
					if backupDir != "" {
						rel, err := filepath.Rel(root, p)
						if err != nil {
							return err
						}
						if rel == "." {
							rel = filepath.Base(p)
						}
						backup = filepath.Join(backupDir, agent, rel+".venik.bak")
					}
				}
				r, err := transcript.Process(cmd.Context(), p, agent, cutoff, backup)
				if err != nil {
					return fmt.Errorf("%s: %w", p, err)
				}
				report.Files++
				if r.Skipped != "" {
					report.Skipped++
				}
				if r.Images > 0 || strings.HasPrefix(r.Skipped, "invalid") {
					report.Items = append(report.Items, r)
					report.Images += r.Images
					report.Reduction += r.Before - r.After
					if !jsonOut {
						fmt.Fprintf(cmd.OutOrStdout(), "%s -> %s  %d blocks  %s %s\n", size.Format(r.Before), size.Format(r.After), r.Images, p, r.Skipped)
						if r.Backup != "" {
							fmt.Fprintln(cmd.OutOrStdout(), "  Backup", r.Backup)
						}
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			if jsonOut {
				return render.JSON(cmd.OutOrStdout(), report)
			}
			mode := "Preview"
			if apply {
				mode = "Applied (originals kept in .venik.bak files)"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s · %d files · %d skipped · %d image blocks · %s smaller before backups\n", mode, report.Files, report.Skipped, report.Images, size.Format(report.Reduction))
			return nil
		}
		parent.AddCommand(cmd)
	}
	return parent
}
