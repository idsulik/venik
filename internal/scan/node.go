package scan

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// Node kinds.
const (
	KindFile = "file"
	KindDir  = "dir"
)

// Node is a retained (big) file or directory. Sizes of directories include
// all descendants. Items under a directory that were not retained are
// summarized in OtherSize / OtherCount / OtherDirs: OtherCount is the number of
// files and OtherDirs the number of directories (at any depth) folded there.
type Node struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
	// Reclaimable is the sum of private (unshared) allocated bytes of the
	// files below: a lower bound of what deleting this item frees (clones
	// of each other inside the same subtree are each counted as shared).
	Reclaimable int64 `json:"reclaimable"`
	// NewestMtime is the newest modification time of anything in the
	// subtree (files and directories, the item itself included).
	NewestMtime UnixTime `json:"newest_mtime"`
	Files       int64    `json:"files"`
	Dirs        int64    `json:"dirs"`
	Partial     bool     `json:"partial"`
	Category    string   `json:"category,omitempty"`
	// WorktreeOf is the main repository when this dir is a linked git worktree.
	WorktreeOf string `json:"worktree_of,omitempty"`
	OtherSize  int64  `json:"other_size"`
	OtherCount int64  `json:"other_count"`
	OtherDirs  int64  `json:"other_dirs"`
	// Growth since a previous snapshot (scan compares unless --no-compare):
	// PrevSize/Delta when the path was stored, New when it was not (absent
	// or below that snapshot's save threshold).
	PrevSize *int64  `json:"prev_size,omitempty"`
	Delta    *int64  `json:"delta,omitempty"`
	New      bool    `json:"new,omitempty"`
	Children []*Node `json:"children"`
}

func newFileNode(path, name string, size int64) *Node {
	return &Node{
		Path:     path,
		Name:     name,
		Kind:     KindFile,
		Size:     size,
		Files:    1,
		Category: Categorize(name, path, false),
		Children: []*Node{},
	}
}

// Sort orders for Prune.
const (
	SortSize = "size" // biggest first
	SortAge  = "age"  // least recently modified first
)

// PruneOptions limits a tree for display.
type PruneOptions struct {
	MinSize  int64 // fold children smaller than this
	MaxDepth int   // fold children deeper than this (0 = unlimited)
	Top      int   // keep at most N children per directory (0 = unlimited)
	Sort     string
	// OlderThan, if non-zero, keeps only items not modified since this time
	// (NewestMtime before it) and the directories leading to them.
	OlderThan time.Time
}

// Prune returns a copy of the tree limited for display: children smaller than
// minSize, deeper than maxDepth (0 = unlimited) or beyond the top N (0 =
// unlimited) are folded into their parent's other_size/other_count.
// Children are sorted by size, descending.
func (n *Node) Prune(minSize int64, maxDepth, top int) *Node {
	return n.PruneWith(PruneOptions{MinSize: minSize, MaxDepth: maxDepth, Top: top})
}

// PruneWith is Prune with sorting and age filtering.
func (n *Node) PruneWith(o PruneOptions) *Node {
	p := pruner{o: o, stale: map[*Node]bool{}}
	return p.prune(n, 0)
}

type pruner struct {
	o     PruneOptions
	stale map[*Node]bool // memo: subtree has a displayable stale item
}

// IsStale reports whether nothing under n was modified since t.
func (n *Node) IsStale(t time.Time) bool {
	return n.NewestMtime > 0 && n.NewestMtime.Time().Before(t)
}

// hasStale reports whether n is stale or contains a stale item >= MinSize.
func (p *pruner) hasStale(n *Node) bool {
	if v, ok := p.stale[n]; ok {
		return v
	}
	v := n.IsStale(p.o.OlderThan)
	for _, c := range n.Children {
		if v {
			break
		}
		v = c.Size >= p.o.MinSize && p.hasStale(c)
	}
	p.stale[n] = v
	return v
}

func (p *pruner) prune(n *Node, depth int) *Node {
	o := p.o
	c := *n
	c.Children = []*Node{}
	kids := append([]*Node(nil), n.Children...)
	sort.Slice(kids, func(i, j int) bool {
		a, b := kids[i], kids[j]
		if o.Sort == SortAge && a.NewestMtime != b.NewestMtime {
			return a.NewestMtime < b.NewestMtime
		}
		if a.Size != b.Size {
			return a.Size > b.Size
		}
		return a.Name < b.Name
	})
	filter := !o.OlderThan.IsZero()
	for _, k := range kids {
		keep := k.Size >= o.MinSize &&
			(o.MaxDepth <= 0 || depth < o.MaxDepth) &&
			(o.Top <= 0 || len(c.Children) < o.Top) &&
			(!filter || p.hasStale(k))
		if keep {
			c.Children = append(c.Children, p.prune(k, depth+1))
		} else {
			c.OtherSize += k.Size
			c.OtherCount += k.Files
			if k.Kind == KindDir {
				c.OtherDirs += k.Dirs + 1
			}
		}
	}
	return &c
}

// UnixTime is a Unix timestamp in seconds; it marshals to RFC 3339 (or null
// when unknown).
type UnixTime int64

// Time converts to time.Time.
func (t UnixTime) Time() time.Time { return time.Unix(int64(t), 0) }

// MarshalJSON implements json.Marshaler.
func (t UnixTime) MarshalJSON() ([]byte, error) {
	if t <= 0 {
		return []byte("null"), nil
	}
	return []byte(`"` + t.Time().Format(time.RFC3339) + `"`), nil
}

// UnmarshalJSON implements json.Unmarshaler (RFC 3339 string or null).
func (t *UnixTime) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*t = 0
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return err
	}
	*t = UnixTime(v.Unix())
	return nil
}

// Walk calls fn for every node in the tree (pre-order).
func (n *Node) Walk(fn func(*Node)) {
	fn(n)
	for _, c := range n.Children {
		c.Walk(fn)
	}
}

// Category hints. They are labels only; venik never deletes anything.
const (
	CatCache        = "cache"
	CatDependencies = "dependencies"
	CatBuild        = "build"
	CatVCS          = "vcs"
	CatTrash        = "trash"
	CatLogs         = "logs"
	CatDownloads    = "downloads"
	CatTmp          = "tmp"
	CatWorktree     = "worktree" // linked git worktree (set by the scanner, not by name)
)

var dirCategories = map[string]string{
	// caches
	"Caches": CatCache, ".cache": CatCache, "cache": CatCache, "__pycache__": CatCache,
	".npm": CatCache, "go-build": CatCache, ".pnpm-store": CatCache, ".gradle": CatCache,
	".m2": CatCache, "pip": CatCache, "Homebrew": CatCache, ".yarn": CatCache,
	".mypy_cache": CatCache, ".pytest_cache": CatCache, ".ruff_cache": CatCache,
	".turbo": CatCache, ".parcel-cache": CatCache, "ModuleCache.noindex": CatCache,
	// dependencies
	"node_modules": CatDependencies, ".venv": CatDependencies, "venv": CatDependencies,
	"vendor": CatDependencies, "Pods": CatDependencies, "bower_components": CatDependencies,
	"site-packages": CatDependencies, ".bundle": CatDependencies, "Carthage": CatDependencies,
	// build outputs
	"DerivedData": CatBuild, ".next": CatBuild, ".nuxt": CatBuild, "target": CatBuild,
	"build": CatBuild, "dist": CatBuild, ".build": CatBuild, "Archives": CatBuild,
	".svelte-kit": CatBuild, ".output": CatBuild, "cmake-build-debug": CatBuild,
	// version control
	".git": CatVCS, ".hg": CatVCS, ".svn": CatVCS,
	// trash
	".Trash": CatTrash, ".Trashes": CatTrash,
	// logs
	"Logs": CatLogs, "logs": CatLogs, "log": CatLogs,
	// downloads
	"Downloads": CatDownloads,
	// tmp
	"tmp": CatTmp, "temp": CatTmp, "Temp": CatTmp, ".tmp": CatTmp,
}

// Categorize returns a hint label for well-known space consumers, or "".
func Categorize(name, path string, isDir bool) string {
	if isDir {
		if c, ok := dirCategories[name]; ok {
			return c
		}
		switch {
		case path == "/private/tmp" || path == "/private/var/tmp":
			return CatTmp
		case strings.HasPrefix(path, "/private/var/folders/") && (name == "T" || name == "C"):
			if name == "C" {
				return CatCache
			}
			return CatTmp
		case path == "/private/var/folders":
			return CatTmp
		}
		return ""
	}
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".log") || strings.Contains(lower, ".log."):
		return CatLogs
	case strings.HasSuffix(lower, ".tmp") || strings.HasSuffix(lower, ".temp"):
		return CatTmp
	}
	return ""
}
