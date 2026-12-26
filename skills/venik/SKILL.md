---
name: venik
description: Find what takes disk space on macOS and Linux and propose cleanups with the venik CLI. Use for disk usage, low disk space, large caches, Docker.raw, simulators, forgotten git worktrees, and disk growth over time.
---

# venik: disk usage analysis and cleanup suggestions (macOS and Linux)

Scans and suggestions are read-only. Use `venik codex analyze` or
`venik claude analyze` to estimate inline image savings. The separate
`strip-images --apply` command rewrites transcripts and creates backups. Every command supports `--json`: prefer it and parse the
output instead of scraping text.

## Workflow

1. **Overview** — `venik status --json`
   - `volumes[]`: `free`, `total`, `used_pct` per volume (bytes).
   - On macOS, `full_disk_access.likely_missing`: if true, sizes under `~/Library`
     are lower bounds; tell the user to grant Full Disk Access to the terminal.
   - `time_machine_local_snapshots`, `locations[]` (tmp, caches, DerivedData,
     simulators, trash, downloads), `docker` (`system_df[]` with
     `reclaimable` when the daemon runs; `disk_images[]` allocated vs apparent).
2. **Suggestions** — `venik suggest --json [--min-size 500M]`
   - `suggestions[]`: `id`, `rule`, `title`, `label`, `paths`, `size`,
     `reclaimable` (null = unknown), `safety`, `why`, `how`, `commands`
     (exact commands when the cleanup is a command), `facts` (e.g. worktree
     branch/merged/dirty), `evidence`, `newest_mtime`.
   - `total_reclaimable` covers safe + review only; `risky_size` is separate.
   - `rules[]` with `status != "ok"` means a check failed or timed out.
   - `venik suggest --list-rules` / `--rule <id>` to run specific checks.
3. **Drill down** when the user wants to know what is inside a place:
   `venik scan <path> --json --min-size 1G --depth 3`
  (`~` is usually enough). Useful flags:
   `--older-than 180d` (only things untouched that long), `--sort age`,
   `--exclude <glob>`. Node fields: `size`, `reclaimable`, `files`,
   `partial`, `category`, `newest_mtime`, `worktree_of`, and when a previous
   snapshot exists: `delta`, `prev_size`, `new`.
4. **Growth** (if snapshots exist): `venik growth --json [--since 7d]`
   → `growth.changes[]` with `status` grew|shrank|new|gone, `delta`,
   `delta_per_day`. `venik snapshots --json` lists snapshots.

## Interpreting fields

- `size` is allocated bytes (like `du`). `reclaimable` estimates private
  bytes: deleting a "6 GiB" APFS clone may free ~0 because its blocks are
  shared. Quote `reclaimable` when it differs from `size`; check
  `stats.reclaimable_known` for scans and a non-null value for suggestions.
  On Linux, `stats.reclaimable_known` is always false: allocated size is an
  estimate, and reflinks/snapshots may retain blocks. macOS-only status fields
  are empty or unavailable on Linux.
  Directory estimates can undercount shared blocks freed by deleting all
  clones together. Time Machine retention is not measured and can delay
  space recovery; other hard links can also keep blocks allocated.
- `partial: true` — some subpaths were unreadable; the size is a lower bound.
- `newest_mtime` — newest modification anywhere inside; old means untouched.
- `safety`: `safe` (cache/leftover the owner regenerates), `review` (probably
  unneeded, look first), `risky` (may lose data: databases, volumes, iPhone
  backups, worktrees with uncommitted or unmerged work, Docker.raw).
- `category` hints: cache, dependencies, build, vcs, trash, logs, downloads,
  tmp, worktree.

## Rules

- **Never delete, prune or run a `how` command without explicit user
  confirmation** for that specific item. Show the list first: title, path,
  size, reclaimable, safety, why — grouped by safety, biggest first.
- Prefer the tool's own cleanup command from `how` (`go clean -cache`,
  `uv cache clean`, `brew cleanup -s`, `xcrun simctl runtime delete <id>`,
  `docker builder prune`, `git worktree remove`) over `rm -rf`.
- Beware APFS clones and hard links: judge by `reclaimable`, not `size`;
  re-run `venik status` / `df` after cleaning to report the real gain.
- `risky` items: explain the risk and suggest a backup/dump first; never
  include them in a bulk cleanup.
- Git worktrees: never use `--force` unless the user accepted losing
  uncommitted changes; `git worktree prune` only removes metadata of
  already-deleted worktrees.
- Do not touch system paths (`/System`, `/Library` other than caches named by
  venik) or anything venik did not report.
