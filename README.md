# venik

Disk usage analyzer for macOS. Find large files and directories, get cleanup
suggestions, and track disk growth with snapshots.

venik never deletes files or runs cleanup commands. It shows what takes space,
why it might be removable, and how to clean it yourself.

## Install

Requires macOS. After the first stable release, install the prebuilt binary:

```sh
brew tap idsulik/venik https://github.com/idsulik/venik
brew install idsulik/venik/venik
```

Or build from source with Go 1.26.11 or later:

```sh
git clone https://github.com/idsulik/venik.git
cd venik
make install
```

This installs `venik` into `$(go env GOBIN)` or `$(go env GOPATH)/bin`
(usually `~/go/bin`). Add that directory to your `PATH`.
Use `make build` to build `./venik` instead.

## Quick start

```sh
venik status                              # Free space, common hot spots, Docker
venik scan ~ --min-size 1G                 # Large files and directories
venik suggest                             # Cleanup candidates grouped by safety
venik suggest show 1                       # Details and commands for an item
venik scan ~ --save                        # Save a snapshot
venik growth ~ --since 7d                  # Compare saved snapshots
```

Use `<command> --help` for all options. Scan, status, suggestions, snapshots,
growth, and monitoring reports support `--json`.

## Scan

```sh
venik scan ~/Development --min-size 500M --depth 3
venik scan ~/Development --older-than 180d --sort age
venik scan /private/tmp --exclude '*.iso' --json
```

The tree shows size, share of the parent, and time since the newest modification
inside each item. Smaller items are folded into an `other` row.

| Option | Default | Purpose |
| --- | --- | --- |
| `--min-size` | `100M` | Minimum displayed size |
| `--depth` | `6` | Display depth; `0` for unlimited |
| `--top` | `15` | Children per directory; `0` for unlimited |
| `--older-than` | None | Show untouched items and their ancestors |
| `--sort` | `size` | Order by `size` or `age` |
| `--exclude` | None | Skip a glob; repeatable |
| `--apparent` | Off | Show logical size instead of allocated blocks |
| `--no-reclaimable` | Off | Skip APFS private-size queries |
| `--save` | Off | Store a snapshot for growth reports |
| `--no-compare` | Off | Skip comparison with a previous snapshot |

Sizes such as `100M`, `1G`, and `500MiB` use binary units.
Durations accept `6h`, `90d`, `2w`, and `1d12h`.
Exclusions match names (`node_modules`), absolute paths (`/Volumes/*`), or trailing
path components (`build/cache`).

Symlinks are not followed. Hard links are counted once. Other filesystems are
skipped unless `--cross-fs` is set; macOS System/Data firmlinks are handled without
double counting. Unreadable directories are marked `partial`.

### Allocated and reclaimable space

Allocated size is similar to `du`. APFS clones can share blocks, so a large file
may free little space when deleted. `reclaimable` estimates private bytes;
`stats.reclaimable_known` indicates whether those measurements were available.
Without them, allocated size is used as the estimate.

Deleting several clones together may free more than their combined private size.
Time Machine retention is not measured, and other hard links can keep blocks
allocated. Directory inode sizes are omitted by the fast scanner.

### AI summary (optional)

```sh
venik scan ~ --explain
venik scan ~ --explain --deep
venik scan ~ --explain=codex
```

Requires an authenticated `claude` or `codex` CLI in `PATH`. Auto selection uses
`explain.client` from the config, otherwise Claude first, then Codex.
`--model` selects a model; `--deep` adds rule-checked cleanup suggestions.

This sends paths, sizes, ages, and system status through the selected AI client
to its provider. venik does not include file contents in the payload. Summaries
are in English. `--explain` cannot be combined with `--json`.

## Cleanup suggestions

```sh
venik suggest --min-size 1G
venik suggest --safety safe,review
venik suggest --list-rules
venik suggest --rule docker --json
venik suggest --commands                   # Print commands for review
```

Rules cover package caches, build artifacts, simulators, app leftovers, Docker,
project dependencies, Git worktrees, editor storage, and old AI CLI sessions.
Missing tools are skipped; failed or timed-out checks are included in JSON.

- `safe`: regenerable caches or leftovers.
- `review`: inspect before removing.
- `risky`: may contain personal data, databases, or uncommitted work.

`venik suggest show <number-or-id>` reads the last saved run. Commands printed by
`--commands` are never executed by venik. Review each item before cleaning.

Custom rules go in `suggest.rules` in the config. See
[built-in rules](internal/suggest/builtin_rules.json) for the format. A matching
rule ID replaces the built-in rule; `suggest.disable` disables rules by ID.

## Snapshots and growth

```sh
venik scan ~ --save --save-threshold 50M
venik snapshots
venik growth ~ --since 7d
venik growth --from 3 --to 9 --json
venik snapshots prune --dry-run
```

Snapshots store paths and sizes above `--save-threshold` (default `50M`). Scans
compare with the latest snapshot of the same root or nearest saved ancestor,
using the same size mode. Growth reports compare saved snapshots and include
removed paths. `new` and `gone` can mean a path crossed the storage threshold.

Pruning keeps all snapshots for 30 days, then the newest per ISO week per root.
Use `--keep` or `--older-than` to override that policy.

## Monitoring

```sh
venik watch check --threshold 10G --print-only
venik schedule run --root ~ --print-only
venik watch install --dry-run
```

`watch check` sends a macOS notification when free space is low. `--on-low scan`
saves a snapshot instead; `--on-low both` scans and notifies. The default
notification cooldown is six hours.

`schedule run` saves snapshots, alerts on growth of at least `5G` per day, and
prunes old snapshots. Its default roots are `~`, `/private/tmp`, and
`/private/var/folders`. `--print-only` suppresses notifications and state updates;
scans still save snapshots, and scheduled runs still prune them.

After installing a stable binary with `make install`, use `venik watch install`
to write launchd agents: free-space checks every 30 minutes and snapshots daily
at 03:00. Review and run the printed `launchctl` commands to load them.
`venik watch uninstall` removes the plist files and prints unload commands.

For complete scans, grant Full Disk Access in **System Settings > Privacy &
Security > Full Disk Access** to your terminal, or to the installed `venik` binary
for background jobs. Otherwise, protected paths have incomplete sizes.

## Configuration

Optional file: `~/Library/Application Support/venik/config.json`.
Command-line flags override its defaults.

```json
{
  "min_size": "100M",
  "save_threshold": "50M",
  "excludes": [".git"],
  "always_save": false,
  "suggest": {
    "disable": [],
    "project_roots": ["~/Development"],
    "worktree_roots": ["~/Development", "/private/tmp"]
  },
  "watch": {"threshold": "10G", "cooldown": "6h"},
  "schedule": {"roots": ["~"], "at": "03:00", "grow_alert": "5G"},
  "explain": {"client": "auto", "model": ""}
}
```

See [config.go](internal/config/config.go) for all settings.

| Variable | Purpose |
| --- | --- |
| `VENIK_CONFIG` | Override the config file path |
| `VENIK_DB` | Override the SQLite snapshot database path |
| `NO_COLOR` | Disable terminal colors when non-empty |

The database defaults to `~/Library/Application Support/venik/venik.db`.
Notification state and the last suggestion report are stored beside it.
Background logs go to `~/Library/Logs/venik/`.

## Agent integration

Use `--json` for programmatic analysis. The
[venik skill](skills/venik/SKILL.md) describes the workflow and output fields.
To install it for Claude Code, run from the repository directory:

```sh
mkdir -p ~/.claude/skills
ln -s "$(pwd)/skills/venik" ~/.claude/skills/venik
```

## Development

```sh
make lint test
go build ./...
```

Tests use temporary files and fake command runners. Do not send real
notifications, install launchd agents, or run suggested cleanup commands while
testing. `make cover` reports coverage; `make clean` removes build outputs.
GitHub Actions checks formatting, vet, race tests, builds, and module tidiness
on macOS, and validates the release configuration.

### Releases

Push a version tag to run the checks and publish macOS arm64 and amd64 archives:

```sh
git tag v0.1.0
git push origin v0.1.0
```

The release workflow uses the built-in `GITHUB_TOKEN` to publish the release and
commit `Formula/venik.rb` to this repository's default branch. The formula uses
the release archives and their SHA-256 checksums. No separate tap or token is
needed. Branch rules must allow the release workflow to update `Formula/`.
Pull the default branch after a release to get the generated formula.
Prereleases publish archives but do not update Homebrew.

To build release archives locally without publishing, use GoReleaser 2.20.0:

```sh
goreleaser release --snapshot --clean
```
