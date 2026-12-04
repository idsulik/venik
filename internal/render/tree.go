package render

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/idsulik/venik/internal/scan"
	"github.com/idsulik/venik/internal/size"
)

const barWidth = 12

// ScanReport is the stable JSON document produced by `venik scan --json`.
type ScanReport struct {
	SchemaVersion int           `json:"schema_version"`
	Root          string        `json:"root"`
	MinSize       int64         `json:"min_size"`
	SizeMode      string        `json:"size_mode"`
	ScannedAt     time.Time     `json:"scanned_at"`
	Options       ReportOptions `json:"options"`
	Stats         scan.Stats    `json:"stats"`
	Errors        ReportErrors  `json:"errors"`
	SnapshotID    *int64        `json:"snapshot_id,omitempty"`
	ComparedWith  *Compared     `json:"compared_with,omitempty"`
	Tree          *scan.Node    `json:"tree"`
}

// Compared identifies the snapshot a scan was compared with.
type Compared struct {
	ID            int64     `json:"id"`
	CreatedAt     time.Time `json:"created_at"`
	Root          string    `json:"root"`
	SaveThreshold int64     `json:"save_threshold"`
}

// ComparedLine is the header shown above an annotated tree.
func ComparedLine(c *Compared, now time.Time) string {
	s := fmt.Sprintf("compared with snapshot #%d (%s ago", c.ID, Age(now.Sub(c.CreatedAt)))
	if c.Root != "" {
		s += ", root " + c.Root
	}
	return s + "; \"new\" = absent or below " + size.Format(c.SaveThreshold) + " then)"
}

// ReportOptions echoes the display options used.
type ReportOptions struct {
	Depth int    `json:"depth"`
	Top   int    `json:"top"`
	Sort  string `json:"sort"`
	// OlderThan is the --older-than cutoff: only items not modified since
	// then are shown (null = no filter).
	OlderThan scan.UnixTime `json:"older_than"`
	CrossFS   bool          `json:"cross_fs"`
	Excludes  []string      `json:"excludes"`
}

// ReportErrors summarizes filesystem errors.
type ReportErrors struct {
	Count   int64              `json:"count"`
	Samples []scan.ErrorSample `json:"samples"`
}

// TreeOptions controls the human tree output.
type TreeOptions struct {
	Now       time.Time // reference for ages (zero = time.Now())
	OlderThan time.Time // highlight items not modified since then
}

// Tree prints a pruned tree with sizes, percent of parent, bars and the age
// of the newest modification inside each item.
func Tree(w io.Writer, st Style, root *scan.Node, o TreeOptions) {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	age := func(n *scan.Node) string {
		if n == nil || n.NewestMtime <= 0 {
			return fmt.Sprintf("%4s", "")
		}
		t := fmt.Sprintf("%4s", Age(o.Now.Sub(n.NewestMtime.Time())))
		if !o.OlderThan.IsZero() && n.IsStale(o.OlderThan) {
			return st.Yellow(t)
		}
		return st.Dim(t)
	}
	line := func(n *scan.Node, sz, parent int64, prefix, label string) {
		frac := 1.0
		if parent > 0 {
			frac = float64(sz) / float64(parent)
		}
		fmt.Fprintf(w, "%s %s %s %s  %s%s\n", st.Size(sz), Pct(sz, parent), st.Dim(Bar(frac, barWidth)), age(n), st.Dim(prefix), label)
	}
	var rec func(n *scan.Node, prefix string)
	rec = func(n *scan.Node, prefix string) {
		hasOther := n.OtherSize > 0 && len(n.Children) > 0
		for i, c := range n.Children {
			last := i == len(n.Children)-1 && !hasOther
			branch, next := "├── ", "│   "
			if last {
				branch, next = "└── ", "    "
			}
			line(c, c.Size, n.Size, prefix+branch, label(st, c))
			rec(c, prefix+next)
		}
		if hasOther {
			parts := Plural(n.OtherCount, "file")
			if n.OtherDirs > 0 {
				parts += ", " + Plural(n.OtherDirs, "dir")
			}
			txt := fmt.Sprintf("(other: %s, %s)", parts, size.Format(n.OtherSize))
			line(nil, n.OtherSize, n.Size, prefix+"└── ", st.Dim(txt))
		}
	}
	line(root, root.Size, root.Size, "", label(st, root)+st.Dim(fmt.Sprintf("  (%s, %s)", Plural(root.Files, "file"), Plural(root.Dirs, "dir"))))
	rec(root, "")
}

func label(st Style, n *scan.Node) string {
	var b strings.Builder
	if n.Kind == scan.KindDir {
		name := n.Name
		if !strings.HasSuffix(name, "/") {
			name += "/"
		}
		b.WriteString(st.Blue(name))
	} else {
		b.WriteString(n.Name)
	}
	if n.Category != "" {
		b.WriteString(" " + st.Cyan("["+n.Category+"]"))
	}
	if n.Partial {
		b.WriteString(" " + st.Yellow("(partial)"))
	}
	switch {
	case n.Delta != nil && *n.Delta >= DeltaShown:
		b.WriteString(" " + st.Red("↑ "+size.FormatSigned(*n.Delta)))
	case n.Delta != nil && *n.Delta <= -DeltaShown:
		b.WriteString(" " + st.Green("↓ "+size.FormatSigned(*n.Delta)))
	case n.New:
		b.WriteString(" " + st.Magenta("new"))
	}
	if ReclaimDiffers(n.Size, n.Reclaimable) {
		b.WriteString(" " + st.Dim("≈ "+size.Format(n.Reclaimable)+" reclaimable"))
	}
	return b.String()
}

// DeltaShown is the smallest growth shown in the tree (JSON has all).
const DeltaShown = 10 * size.MiB

// ReclaimDiffers reports whether the reclaimable (private) size differs from
// the size enough to be worth showing: by at least 10% and 10 MiB.
func ReclaimDiffers(sz, reclaim int64) bool {
	d := sz - reclaim
	return d >= 10*size.MiB && d*10 >= sz
}

// Summary prints the one-line scan summary and error samples.
func Summary(w io.Writer, st Style, r *scan.Result, minSize int64) {
	s := r.Stats
	fmt.Fprintf(w, "\n%s %s in %d files, %d dirs; %.2fs (%s, min-size %s, %d workers)\n",
		st.Bold("Scanned"), st.Bold(size.Format(s.TotalSize)), s.Files, s.Dirs,
		float64(s.DurationMS)/1000, r.SizeMode, size.Format(minSize), s.Workers)
	switch {
	case !s.ReclaimableKnown:
		fmt.Fprintln(w, st.Dim("reclaimable size unknown for some files (--no-reclaimable, non-APFS or readdir fallback): counted at full size"))
	case ReclaimDiffers(s.TotalSize, s.Reclaimable):
		fmt.Fprintf(w, "%s %s %s\n", st.Bold("Reclaimable:"), size.Format(s.Reclaimable),
			st.Dim("(private bytes only: blocks shared via APFS clones or snapshots are not counted)"))
	}
	var extra []string
	if s.HardlinksSkipped > 0 {
		extra = append(extra, fmt.Sprintf("%d hard links counted once", s.HardlinksSkipped))
	}
	if s.SkippedMounts > 0 {
		extra = append(extra, fmt.Sprintf("%d mount points skipped (use --cross-fs)", s.SkippedMounts))
	}
	if s.Excluded > 0 {
		extra = append(extra, fmt.Sprintf("%d entries excluded", s.Excluded))
	}
	if len(extra) > 0 {
		fmt.Fprintln(w, st.Dim(strings.Join(extra, "; ")))
	}
	if s.Errors > 0 {
		fmt.Fprintf(w, "%s %d paths could not be read (sizes marked partial are lower bounds):\n", st.Yellow("Errors:"), s.Errors)
		for _, e := range r.Errors {
			fmt.Fprintf(w, "  %s: %s\n", e.Path, st.Dim(e.Error))
		}
		if s.Errors > int64(len(r.Errors)) {
			fmt.Fprintf(w, "  ... and %d more\n", s.Errors-int64(len(r.Errors)))
		}
	}
}

// ProgressLine shows a live status line on stderr while a scan runs.
// It is a no-op unless stderr is a terminal. Call the returned stop func
// when done; it clears the line.
func ProgressLine(sc *scan.Scanner) (stop func()) {
	if !term.IsTerminal(int(os.Stderr.Fd())) {
		return func() {}
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(120 * time.Millisecond)
		defer t.Stop()
		width := 100
		if w, _, err := term.GetSize(int(os.Stderr.Fd())); err == nil && w > 20 {
			width = w
		}
		for {
			select {
			case <-done:
				fmt.Fprint(os.Stderr, "\r\x1b[2K")
				return
			case <-t.C:
				p := sc.Progress()
				msg := fmt.Sprintf("scanning: %s, %d files, %d dirs  %s", size.Format(p.Bytes), p.Files, p.Dirs, p.Current)
				if r := []rune(msg); len(r) > width-1 {
					msg = string(r[:width-1])
				}
				fmt.Fprint(os.Stderr, "\r\x1b[2K"+msg)
			}
		}
	}()
	return func() { close(done); wg.Wait() }
}

// Age formats a duration compactly: "<1h", "5h", "3d", "8mo", "2y".
func Age(d time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case d < time.Hour:
		return "<1h"
	case d < day:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	case d < 30*day:
		return fmt.Sprintf("%dd", int(d/day))
	case d < 365*day:
		return fmt.Sprintf("%dmo", int(d/(30*day)))
	default:
		return fmt.Sprintf("%dy", int(d/(365*day)))
	}
}

// Spinner shows "<msg> (elapsed)" on stderr while something runs; no-op
// unless stderr is a terminal. Call the returned stop func when done.
func Spinner(msg string) (stop func()) {
	if !term.IsTerminal(int(os.Stderr.Fd())) {
		return func() {}
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		start := time.Now()
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-done:
				fmt.Fprint(os.Stderr, "\r\x1b[2K")
				return
			case <-t.C:
				fmt.Fprintf(os.Stderr, "\r\x1b[2K%s... %.0fs", msg, time.Since(start).Seconds())
			}
		}
	}()
	return func() { close(done); wg.Wait() }
}

// Plural formats "1 file" / "3 files".
func Plural(n int64, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
