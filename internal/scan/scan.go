// Package scan implements a parallel, lstat-based disk usage walker.
//
// The walker keeps only aggregate counters for directories that are still in
// progress. When a directory finishes, it either becomes a retained Node
// (total >= Threshold) attached to its parent, or it is folded into the
// parent's "other" bucket. This keeps memory proportional to the number of
// big items, not to the size of the filesystem.
package scan

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Options controls a scan.
type Options struct {
	Root      string   // directory to scan (symlinks in the root path itself are resolved)
	Threshold int64    // retain files/dirs whose size is >= Threshold
	Apparent  bool     // use st_size instead of allocated blocks
	CrossFS   bool     // descend into other filesystems
	Excludes  []string // glob patterns, see excluded()
	Workers   int      // max concurrent directory readers (0 = auto)
	MaxErrors int      // how many error samples to keep (0 = 20)
	NoBulk    bool     // disable getattrlistbulk(2), use readdir+lstat (debug/benchmark)
	// NoReclaim skips private (reclaimable) sizes: faster on clone-heavy
	// trees; Stats.ReclaimableKnown is then false.
	NoReclaim bool
	// FindRepos collects git repositories that have linked worktrees
	// (.git/worktrees exists) into Result.GitRepos. Costs one lstat per .git dir.
	FindRepos bool
}

// Stats are scan-wide counters.
type Stats struct {
	TotalSize int64 `json:"total_size"`
	// Reclaimable is the sum of private (unshared) bytes: what deleting
	// everything would free right away, given APFS clones and snapshots.
	// When ReclaimableKnown is false some files lacked the information
	// (readdir fallback, non-APFS) and were counted at their full size.
	Reclaimable      int64 `json:"reclaimable"`
	ReclaimableKnown bool  `json:"reclaimable_known"`
	Files            int64 `json:"files"`
	Dirs             int64 `json:"dirs"`
	HardlinksSkipped int64 `json:"hardlinks_skipped"`
	SkippedMounts    int64 `json:"skipped_mounts"`
	Excluded         int64 `json:"excluded"`
	Errors           int64 `json:"errors"`
	DurationMS       int64 `json:"duration_ms"`
	Workers          int   `json:"workers"`
}

// ErrorSample is one recorded filesystem error.
type ErrorSample struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// Result is the outcome of a scan.
type Result struct {
	Root      string        `json:"root"`
	SizeMode  string        `json:"size_mode"`
	StartedAt time.Time     `json:"scanned_at"`
	Stats     Stats         `json:"stats"`
	Errors    []ErrorSample `json:"error_samples"`
	Tree      *Node         `json:"tree"`
	GitRepos  []string      `json:"-"` // with Options.FindRepos
}

// Progress is a point-in-time view of a running scan.
type Progress struct {
	Files, Dirs, Bytes int64
	Current            string
}

// Scanner runs one scan. Create with New, then call Run. Progress may be
// called concurrently from another goroutine.
type Scanner struct {
	opt Options

	sem chan struct{}
	wg  sync.WaitGroup

	allowedDevs map[uint64]bool
	skipPaths   map[string]bool

	linksMu sync.Mutex
	links   map[[2]uint64]struct{}

	reposMu sync.Mutex
	repos   []string
	errMu   sync.Mutex
	errs    []ErrorSample
	nErrors atomic.Int64

	files, dirs, bytes atomic.Int64
	hardlinks, mounts  atomic.Int64
	excludedN          atomic.Int64
	privUnknown        atomic.Int64 // files whose private size was not available
	current            atomic.Pointer[string]
	root               *Node
}

// dir is the in-progress state of one directory.
type dir struct {
	path, name string
	parent     *dir
	pending    atomic.Int32 // 1 for its own listing + 1 per unfinished subdir

	mu         sync.Mutex
	size       int64  // totals including all descendants
	reclaim    int64  // private bytes including all descendants
	newest     int64  // newest mtime (unix seconds) in the subtree, the dir itself included
	worktreeOf string // main repository if this dir is a linked git worktree
	files      int64
	dirs       int64
	partial    bool
	kids       []*Node
	otherSize  int64
	otherCount int64
	otherDirs  int64
}

// New validates options and prepares a scanner.
func New(opt Options) (*Scanner, error) {
	root, err := filepath.Abs(opt.Root)
	if err != nil {
		return nil, err
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	opt.Root = root
	if opt.Workers <= 0 {
		opt.Workers = runtime.GOMAXPROCS(0) * 3
	}
	if opt.MaxErrors <= 0 {
		opt.MaxErrors = 20
	}
	s := &Scanner{
		opt:         opt,
		sem:         make(chan struct{}, opt.Workers),
		allowedDevs: map[uint64]bool{},
		skipPaths:   map[string]bool{"/dev": true, "/proc": true, "/sys": true},
		links:       map[[2]uint64]struct{}{},
	}
	var st unix.Stat_t
	if err := unix.Lstat(root, &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, &os.PathError{Op: "scan", Path: root, Err: syscall.ENOTDIR}
	}
	s.allowedDevs[uint64(st.Dev)] = true

	// macOS splits the boot volume into a read-only System volume ("/") and
	// a Data volume mounted at /System/Volumes/Data; firmlinks such as /Users
	// and /private cross between them. Treat the pair as one filesystem and
	// skip the Data mount point itself so nothing is counted twice.
	var sysSt, dataSt unix.Stat_t
	if unix.Lstat("/", &sysSt) == nil && unix.Lstat("/System/Volumes/Data", &dataSt) == nil {
		sd, dd := uint64(sysSt.Dev), uint64(dataSt.Dev)
		if s.allowedDevs[sd] || s.allowedDevs[dd] {
			s.allowedDevs[sd], s.allowedDevs[dd] = true, true
		}
		s.skipPaths["/System/Volumes/Data"] = true
	}
	empty := ""
	s.current.Store(&empty)
	return s, nil
}

// Progress returns live counters.
func (s *Scanner) Progress() Progress {
	return Progress{Files: s.files.Load(), Dirs: s.dirs.Load(), Bytes: s.bytes.Load(), Current: *s.current.Load()}
}

// Run performs the scan. Filesystem errors never abort it; they are counted
// and the affected directories (and their ancestors) are marked partial.
func (s *Scanner) Run() *Result {
	raiseFileLimit()
	start := time.Now()
	root := &dir{path: s.opt.Root, name: s.opt.Root}
	root.pending.Store(1)
	var st unix.Stat_t
	if unix.Lstat(root.path, &st) == nil {
		root.size = s.sizeOf(&st)
		root.reclaim = st.Blocks * 512
		root.newest = st.Mtim.Sec
		s.bytes.Add(root.size)
	}
	s.dirs.Add(1)
	s.walk(root)
	s.wg.Wait()

	mode := "allocated"
	if s.opt.Apparent {
		mode = "apparent"
	}
	res := &Result{
		Root:      s.opt.Root,
		SizeMode:  mode,
		StartedAt: start,
		Tree:      s.root,
		Errors:    s.errs,
		GitRepos:  s.repos,
		Stats: Stats{
			TotalSize:        s.root.Size,
			Reclaimable:      s.root.Reclaimable,
			ReclaimableKnown: s.privUnknown.Load() == 0,
			Files:            s.files.Load(),
			Dirs:             s.dirs.Load(),
			HardlinksSkipped: s.hardlinks.Load(),
			SkippedMounts:    s.mounts.Load(),
			Excluded:         s.excludedN.Load(),
			Errors:           s.nErrors.Load(),
			DurationMS:       time.Since(start).Milliseconds(),
			Workers:          s.opt.Workers,
		},
	}
	if res.Errors == nil {
		res.Errors = []ErrorSample{}
	}
	return res
}

func (s *Scanner) sizeOf(st *unix.Stat_t) int64 {
	if s.opt.Apparent {
		return st.Size
	}
	return st.Blocks * 512
}

func (s *Scanner) addErr(path string, err error) {
	s.nErrors.Add(1)
	var pe *os.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	s.errMu.Lock()
	if len(s.errs) < s.opt.MaxErrors {
		s.errs = append(s.errs, ErrorSample{Path: path, Error: err.Error()})
	}
	s.errMu.Unlock()
}

// seenLink reports whether this (dev, inode) was already counted.
func (s *Scanner) seenLink(dev, ino uint64) bool {
	k := [2]uint64{dev, ino}
	s.linksMu.Lock()
	defer s.linksMu.Unlock()
	if _, ok := s.links[k]; ok {
		return true
	}
	s.links[k] = struct{}{}
	return false
}

// walk lists one directory, accounts its files and schedules its subdirs.
// The directory fd is closed before recursing, so open fds are bounded by
// the number of concurrent walkers rather than by tree depth.
func (s *Scanner) walk(d *dir) {
	p := d.path
	s.current.Store(&p)

	subdirs := s.list(d)
	for _, c := range subdirs {
		select {
		case s.sem <- struct{}{}:
			s.wg.Add(1)
			go func(c *dir) {
				defer func() { <-s.sem; s.wg.Done() }()
				s.walk(c)
			}(c)
		default:
			s.walk(c) // pool is busy: do it inline
		}
	}
	s.release(d)
}

// listing accumulates the results of reading one directory.
type listing struct {
	worktreeOf                      string
	size, reclaim, files, otherSize int64
	newest                          int64
	otherCount                      int64
	kids                            []*Node
	subdirs                         []*dir
	partial                         bool
}

// entry is the filesystem-independent view of one directory entry.
type entry struct {
	name  string
	isDir bool
	isReg bool // regular file
	dev   uint64
	ino   uint64
	nlink uint64
	size  int64 // per selected size mode
	mtime int64 // unix seconds
	alloc int64 // allocated bytes
	priv  int64 // private bytes (valid if privKnown)
	// privKnown: priv came from ATTR_CMNEXT_PRIVATESIZE; otherwise the
	// file is assumed to own all its allocated blocks.
	privKnown bool
}

func (s *Scanner) list(d *dir) []*dir {
	fd, err := unix.Open(d.path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		s.addErr(d.path, err)
		d.mu.Lock()
		d.partial = true
		d.mu.Unlock()
		return nil
	}
	f := os.NewFile(uintptr(fd), d.path)
	defer f.Close()

	var l listing
	useBulk := !s.opt.NoBulk
	if useBulk {
		var e entry
		emit := func(b *bulkEntry) {
			if b.name == "" {
				return
			}
			full := joinPath(d.path, b.name)
			if b.err != 0 {
				if b.err != unix.ENOENT {
					s.addErr(full, b.err)
					l.partial = true
				}
				return
			}
			e = entry{name: b.name, isDir: b.objType == vDIR, isReg: b.objType == vREG, dev: b.dev, ino: b.ino, nlink: uint64(b.nlink),
				size: b.alloc, alloc: b.alloc, mtime: b.mtime}
			switch {
			case !b.hasExt:
				// unknown: counted at full size
			case b.extFlags&efMayShareBlocks == 0:
				e.priv, e.privKnown = b.alloc, true // owns all its blocks
			case b.objType == vREG:
				e.priv, e.privKnown = privateSizeAt(fd, b.name) // possible clone: one extra call
			default:
				e.priv, e.privKnown = b.alloc, true
			}
			if s.opt.Apparent {
				e.size = b.size
			}
			if e.isDir {
				// directory inodes: getattrlistbulk has no cheap size; negligible on APFS
				e.size, e.alloc, e.priv, e.privKnown = 0, 0, 0, true
			}
			s.add(d, &l, &e, full)
		}
		ext := !s.opt.NoReclaim
		err := readDirBulk(fd, ext, emit)
		if ext && (err == unix.EINVAL || err == unix.ENOTSUP) {
			// The filesystem rejects extended common attributes: retry plain.
			err = readDirBulk(fd, false, emit)
		}
		switch err {
		case nil:
		case unix.ENOTSUP, unix.EINVAL, unix.ENOSYS:
			// Not supported here (e.g. some network filesystems): fall back for
			// this directory. Nothing was emitted because the first call failed.
			useBulk = false
		default:
			s.addErr(d.path, err)
			l.partial = true
		}
	}
	if !useBulk {
		s.listSlow(d, f, fd, &l)
	}

	s.files.Add(l.files)
	s.bytes.Add(l.size)
	d.mu.Lock()
	d.size += l.size
	d.reclaim += l.reclaim
	d.newest = max(d.newest, l.newest)
	d.files += l.files
	d.otherSize += l.otherSize
	d.otherCount += l.otherCount
	d.kids = append(d.kids, l.kids...)
	d.partial = d.partial || l.partial
	if l.worktreeOf != "" {
		d.worktreeOf = l.worktreeOf
	}
	d.mu.Unlock()
	return l.subdirs
}

// listSlow is the portable readdir + fstatat path.
func (s *Scanner) listSlow(d *dir, f *os.File, fd int, l *listing) {
	names, err := f.Readdirnames(-1)
	if err != nil {
		s.addErr(d.path, err)
		l.partial = true
	}
	var st unix.Stat_t
	for _, name := range names {
		full := joinPath(d.path, name)
		if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if err != unix.ENOENT { // vanished during scan: not interesting
				s.addErr(full, err)
				l.partial = true
			}
			continue
		}
		e := entry{name: name, isDir: st.Mode&unix.S_IFMT == unix.S_IFDIR, isReg: st.Mode&unix.S_IFMT == unix.S_IFREG, dev: uint64(st.Dev),
			ino: st.Ino, nlink: uint64(st.Nlink), size: s.sizeOf(&st), alloc: st.Blocks * 512, mtime: st.Mtim.Sec}
		if e.isDir {
			e.priv, e.privKnown = e.alloc, true
		}
		s.add(d, l, &e, full)
	}
}

// add accounts one entry of directory d.
func (s *Scanner) add(d *dir, l *listing, e *entry, full string) {
	if e.name == ".git" { // before excludes: detection must survive --exclude .git
		s.gitEntry(d, l, e, full)
	}
	if s.excluded(e.name, full) {
		s.excludedN.Add(1)
		return
	}
	if e.isDir {
		if (!s.opt.CrossFS && !s.allowedDevs[e.dev]) || s.skipPaths[full] {
			s.mounts.Add(1)
			return
		}
		c := &dir{path: full, name: e.name, parent: d, size: e.size, reclaim: e.priv, newest: e.mtime}
		c.pending.Store(1)
		d.pending.Add(1)
		s.dirs.Add(1)
		s.bytes.Add(c.size)
		l.subdirs = append(l.subdirs, c)
		return
	}
	// Regular files, symlinks (the link itself), sockets, etc.
	if e.nlink > 1 && s.seenLink(e.dev, e.ino) {
		s.hardlinks.Add(1)
		return
	}
	priv := e.priv
	if !e.privKnown {
		priv = e.alloc
		s.privUnknown.Add(1)
	}
	l.size += e.size
	l.reclaim += priv
	l.newest = max(l.newest, e.mtime)
	l.files++
	if e.size >= s.opt.Threshold {
		n := newFileNode(full, e.name, e.size)
		n.Reclaimable = priv
		n.NewestMtime = UnixTime(e.mtime)
		l.kids = append(l.kids, n)
	} else {
		l.otherSize += e.size
		l.otherCount++
	}
}

// gitEntry inspects a ".git" entry of directory d. A regular file means a
// linked worktree or a submodule; only then the (tiny) file is read. A .git
// directory costs one lstat, and only with FindRepos.
func (s *Scanner) gitEntry(d *dir, l *listing, e *entry, full string) {
	switch {
	case e.isReg && e.size < 64<<10:
		data, err := os.ReadFile(full)
		if err != nil {
			return
		}
		l.worktreeOf = WorktreeOf(d.path, string(data))
	case e.isDir && s.opt.FindRepos:
		if fi, err := os.Lstat(full + "/worktrees"); err == nil && fi.IsDir() {
			s.reposMu.Lock()
			s.repos = append(s.repos, d.path)
			s.reposMu.Unlock()
		}
	}
}

// WorktreeOf parses the content of a ".git" file ("gitdir: <path>") found in
// dir and returns the main repository of a linked worktree, or "" (e.g. for
// submodules, whose gitdir is under .git/modules/).
func WorktreeOf(dir, content string) string {
	line, _, _ := strings.Cut(content, "\n")
	gd, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
	if !ok {
		return ""
	}
	gd = strings.TrimSpace(gd)
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(dir, gd)
	}
	i := strings.LastIndex(gd, "/worktrees/")
	if i < 0 {
		return ""
	}
	common := gd[:i] // <repo>/.git, or a bare repo
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common)
	}
	return common
}

// release drops one pending token of d. When a directory has no pending work
// left it is finalized and folded into its parent, possibly cascading upward.
func (s *Scanner) release(d *dir) {
	for d != nil && d.pending.Add(-1) == 0 {
		d.mu.Lock()
		n := &Node{
			Path:        d.path,
			Name:        d.name,
			Kind:        KindDir,
			Size:        d.size,
			Reclaimable: d.reclaim,
			NewestMtime: UnixTime(d.newest),
			Files:       d.files,
			Dirs:        d.dirs,
			Partial:     d.partial,
			Category:    Categorize(d.name, d.path, true),
			OtherSize:   d.otherSize,
			OtherCount:  d.otherCount,
			OtherDirs:   d.otherDirs,
			Children:    d.kids,
		}
		if d.worktreeOf != "" {
			n.Category, n.WorktreeOf = CatWorktree, d.worktreeOf
		}
		d.mu.Unlock()
		if n.Children == nil {
			n.Children = []*Node{}
		}

		p := d.parent
		if p == nil {
			s.root = n
			return
		}
		p.mu.Lock()
		p.size += n.Size
		p.reclaim += n.Reclaimable
		p.newest = max(p.newest, int64(n.NewestMtime))
		p.files += n.Files
		p.dirs += n.Dirs + 1
		p.partial = p.partial || n.Partial
		if n.Size >= s.opt.Threshold {
			p.kids = append(p.kids, n)
		} else {
			p.otherSize += n.Size
			p.otherCount += n.Files
			p.otherDirs += n.Dirs + 1
		}
		p.mu.Unlock()
		d = p
	}
}

// excluded reports whether an entry matches an --exclude glob:
//   - no "/" in pattern: matched against the base name ("node_modules", "*.iso")
//   - leading "/": matched against the full path ("/Volumes/*")
//   - otherwise: matched against the same number of trailing path
//     components ("a/deep", "*/build/cache")
func (s *Scanner) excluded(name, full string) bool {
	for _, pat := range s.opt.Excludes {
		target := name
		if strings.HasPrefix(pat, "/") {
			target = full
		} else if n := strings.Count(pat, "/"); n > 0 {
			target = lastComponents(full, n+1)
		}
		if ok, _ := filepath.Match(pat, target); ok {
			return true
		}
	}
	return false
}

// lastComponents returns the trailing n components of an absolute path.
func lastComponents(p string, n int) string {
	i := len(p)
	for ; n > 0 && i > 0; n-- {
		i = strings.LastIndexByte(p[:i], '/')
		if i < 0 {
			return p
		}
	}
	return p[i+1:]
}

func joinPath(dir, name string) string {
	if dir == "/" {
		return "/" + name
	}
	return dir + "/" + name
}

// raiseFileLimit lifts the soft RLIMIT_NOFILE (macOS defaults to 256).
func raiseFileLimit() {
	var rl unix.Rlimit
	if unix.Getrlimit(unix.RLIMIT_NOFILE, &rl) != nil {
		return
	}
	want := uint64(10240)
	if rl.Max < want {
		want = rl.Max
	}
	if rl.Cur < want {
		rl.Cur = want
		_ = unix.Setrlimit(unix.RLIMIT_NOFILE, &rl)
	}
}
