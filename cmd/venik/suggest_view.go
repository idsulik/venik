package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/size"
	"github.com/idsulik/venik/internal/store"
	"github.com/idsulik/venik/internal/suggest"
)

// The human view of `venik suggest`: one line per suggestion, suggestions of
// one rule grouped under a header, numbered so `venik suggest show <#>` can
// print the full why/how/evidence/commands of one item from the last run.

var safetyBlurb = map[string]string{
	suggest.Safe:   "regenerated automatically, nothing important is lost",
	suggest.Review: "probably unneeded: look before deleting",
	suggest.Risky:  "may lose data; not counted in the total",
}

type viewItem struct {
	N int                `json:"n"`
	S suggest.Suggestion `json:"suggestion"`
}

type viewGroup struct {
	Rule, Title, Safety string
	Items               []viewItem
	Total               int64
}

// buildView groups suggestions by safety, then by rule (biggest group first,
// biggest item first) and numbers them in display order.
func buildView(rep *suggest.Report, titles map[string]string) []viewGroup {
	var out []viewGroup
	n := 0
	for _, safety := range suggest.SafetyOrder {
		idx := map[string]int{}
		var groups []viewGroup
		for _, s := range rep.Suggestions {
			if s.Safety != safety {
				continue
			}
			i, ok := idx[s.Rule]
			if !ok {
				t := titles[s.Rule]
				if t == "" {
					t = s.Title
				}
				i = len(groups)
				idx[s.Rule] = i
				groups = append(groups, viewGroup{Rule: s.Rule, Title: t, Safety: safety})
			}
			groups[i].Items = append(groups[i].Items, viewItem{S: s})
			groups[i].Total += s.Effective()
		}
		sort.SliceStable(groups, func(a, b int) bool { return groups[a].Total > groups[b].Total })
		for gi := range groups {
			items := groups[gi].Items
			sort.SliceStable(items, func(a, b int) bool { return items[a].S.Effective() > items[b].S.Effective() })
			for ii := range items {
				n++
				items[ii].N = n
			}
		}
		out = append(out, groups...)
	}
	return out
}

func termWidth(f *os.File) int {
	if w, _, err := term.GetSize(int(f.Fd())); err == nil && w > 40 {
		return w
	}
	return 0 // not a terminal: no truncation
}

func vlen(s string) int { return utf8.RuneCountInString(s) }

// truncMiddle shortens s to w runes keeping both ends ("~/Lib…/Profile 1").
func truncMiddle(s string, w int) string {
	if w <= 0 || vlen(s) <= w {
		return s
	}
	if w < 5 {
		return string([]rune(s)[:w])
	}
	r := []rune(s)
	head := (w - 1) / 3
	tail := w - 1 - head
	return string(r[:head]) + "…" + string(r[len(r)-tail:])
}

func truncEnd(s string, w int) string {
	if w <= 0 || vlen(s) <= w {
		return s
	}
	return string([]rune(s)[:w-1]) + "…"
}

func pad(s string, w int) string {
	if n := vlen(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

func padLeft(s string, w int) string {
	if n := vlen(s); n < w {
		return strings.Repeat(" ", w-n) + s
	}
	return s
}

func compactSize(b int64) string { return strings.ReplaceAll(size.Format(b), " ", "") }

func itemSize(s *suggest.Suggestion) string {
	t := compactSize(s.Effective())
	if s.Partial {
		t = "≥" + t
	}
	return t
}

func itemAge(s *suggest.Suggestion, now time.Time) string {
	if s.NewestMtime <= 0 {
		return ""
	}
	return render.Age(now.Sub(time.Unix(int64(s.NewestMtime), 0)))
}

func itemPath(s *suggest.Suggestion) string {
	if len(s.Paths) == 0 {
		return ""
	}
	p := shortPath(s.Paths[0])
	if len(s.Paths) > 1 {
		p += fmt.Sprintf("  +%d more", len(s.Paths)-1)
	}
	return p
}

func itemName(s *suggest.Suggestion, grouped bool) string {
	if !grouped {
		return s.Title
	}
	if s.Label != "" {
		return s.Label
	}
	if len(s.Paths) > 0 {
		return filepath.Base(s.Paths[0])
	}
	return s.Title
}

const (
	nameMax = 40
	factMax = 30
)

// printSuggestions renders the grouped one-line-per-item view.
func printSuggestions(w io.Writer, st render.Style, groups []viewGroup, rep *suggest.Report, minSize int64, width int, now time.Time) {
	if len(groups) == 0 {
		fmt.Fprintf(w, "No suggestions above %s.\n", size.Format(minSize))
	}
	// Columns shared by all rows: number, size, age.
	numW, sizeW, ageW := 2, 4, 3
	for _, g := range groups {
		for _, it := range g.Items {
			numW = max(numW, vlen(strconv.Itoa(it.N))+1)
			sizeW = max(sizeW, vlen(itemSize(&it.S)))
			ageW = max(ageW, vlen(itemAge(&it.S, now)))
		}
	}

	for si, safety := range suggest.SafetyOrder {
		var sec []viewGroup
		var total int64
		count := 0
		for _, g := range groups {
			if g.Safety == safety {
				sec = append(sec, g)
				total += g.Total
				count += len(g.Items)
			}
		}
		if len(sec) == 0 {
			continue
		}
		head := strings.ToUpper(safety)
		switch safety {
		case suggest.Safe:
			head = st.Green(head)
		case suggest.Review:
			head = st.Yellow(head)
		default:
			head = st.Red(head)
		}
		if si > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "%s  %s  %s\n", st.Bold(head), st.Dim(safetyBlurb[safety]),
			st.Bold(fmt.Sprintf("%s · %s", render.Plural(int64(count), "item"), size.Format(total))))

		// Single-item groups without facts are plain rows; the rest get a
		// header and rows named by label.
		var plain []viewItem
		for _, g := range sec {
			if len(g.Items) == 1 && len(g.Items[0].S.Facts) == 0 {
				plain = append(plain, g.Items[0])
			}
		}
		nameW := 0
		for _, it := range plain {
			nameW = max(nameW, min(nameMax, vlen(itemName(&it.S, false))))
		}
		printedPlain := false
		for _, g := range sec {
			if len(g.Items) == 1 && len(g.Items[0].S.Facts) == 0 {
				if !printedPlain {
					fmt.Fprintln(w)
				}
				printedPlain = true
				printRow(w, st, g.Items[0], false, nameW, nil, numW, sizeW, ageW, width, now)
				continue
			}
			printedPlain = false
			fmt.Fprintln(w)
			// Fact columns come from the first item's keys; a fact with the
			// same value on every item moves into the group header.
			var keys, shared []string
			for _, f := range g.Items[0].S.Facts {
				same := len(g.Items) > 1
				for _, it := range g.Items[1:] {
					if factValue(&it.S, f.Key) != f.Value {
						same = false
					}
				}
				if same {
					shared = append(shared, f.Key+": "+f.Value)
				} else {
					keys = append(keys, f.Key)
				}
			}
			info := fmt.Sprintf("%s · %s", render.Plural(int64(len(g.Items)), "item"), size.Format(g.Total))
			if len(shared) > 0 {
				info = strings.Join(shared, " · ") + " · " + info
			}
			fmt.Fprintf(w, "  %s  %s\n", st.Bold(g.Title), st.Dim(info))
			gw := 0
			for _, it := range g.Items {
				gw = max(gw, min(nameMax, vlen(itemName(&it.S, true))))
			}
			factW := make([]int, len(keys))
			for i, k := range keys {
				factW[i] = vlen(k)
				for _, it := range g.Items {
					factW[i] = max(factW[i], min(factMax, vlen(factValue(&it.S, k))))
				}
			}
			if len(keys) > 0 {
				var b strings.Builder
				b.WriteString("  " + strings.Repeat(" ", numW) + "  " + padLeft("SIZE", sizeW) + "  " + pad("AGE", ageW) + "  " + pad("NAME", gw))
				for i, k := range keys {
					b.WriteString("  " + pad(strings.ToUpper(k), factW[i]))
				}
				b.WriteString("  PATH")
				fmt.Fprintln(w, st.Dim(b.String()))
			}
			for _, it := range g.Items {
				printRow(w, st, it, true, gw, &factCols{keys, factW}, numW, sizeW, ageW, width, now)
			}
			if why := commonWhy(g.Items); why != "" {
				fmt.Fprintln(w, st.Dim(indentWrap(why, strings.Repeat(" ", numW+4), width)))
			}
		}
	}

	fmt.Fprintln(w)
	fmt.Fprintf(w, "%s %s reclaimable from safe and review items", st.Bold("Total:"), st.Bold(size.Format(rep.TotalReclaimable)))
	if rep.TotalSize != rep.TotalReclaimable {
		fmt.Fprintf(w, " (%s on disk)", size.Format(rep.TotalSize))
	}
	if rep.RiskySize > 0 {
		fmt.Fprintf(w, " · risky: %s more", size.Format(rep.RiskySize))
	}
	fmt.Fprintln(w)
	var bad []string
	for _, r := range rep.Rules {
		if r.Status != "ok" {
			bad = append(bad, fmt.Sprintf("%s: %s", r.ID, r.Error))
		}
	}
	if len(bad) > 0 {
		fmt.Fprintln(w, st.Yellow("Rules with problems: ")+strings.Join(bad, "; "))
	}
	fmt.Fprintln(w, st.Dim("Details: venik suggest show <#> · commands: venik suggest --commands · venik never deletes anything"))
}

type factCols struct {
	keys  []string
	width []int
}

func factValue(s *suggest.Suggestion, key string) string {
	for _, f := range s.Facts {
		if f.Key == key {
			return f.Value
		}
	}
	return ""
}

// commonWhy returns the Why shared by all items of a multi-item group.
func commonWhy(items []viewItem) string {
	if len(items) < 2 {
		return ""
	}
	why := items[0].S.Why
	for _, it := range items[1:] {
		if it.S.Why != why {
			return ""
		}
	}
	return why
}

func printRow(w io.Writer, st render.Style, it viewItem, grouped bool, nameW int, fc *factCols, numW, sizeW, ageW, width int, now time.Time) {
	s := &it.S
	num := padLeft("#"+strconv.Itoa(it.N), numW)
	sz := padLeft(itemSize(s), sizeW)
	age := pad(itemAge(s, now), ageW)
	name := pad(truncEnd(itemName(s, grouped), nameW), nameW)

	used := 2 + numW + 2 + sizeW + 2 + ageW + 2 + nameW
	var facts strings.Builder
	if fc != nil {
		for i, k := range fc.keys {
			v := truncEnd(factValue(s, k), fc.width[i])
			cell := pad(v, fc.width[i])
			switch {
			case k == "merged" && v == "no", k == "dirty" && v != "no" && v != "":
				cell = st.Yellow(cell)
			}
			facts.WriteString("  " + cell)
			used += 2 + fc.width[i]
		}
	}
	note := ""
	if s.Reclaimable == nil {
		note = "size only, reclaimable unknown"
	} else if render.ReclaimDiffers(s.Size, *s.Reclaimable) {
		note = "of " + compactSize(s.Size) + " on disk"
	}
	path := itemPath(s)
	if width > 0 {
		room := width - used - 2
		if note != "" {
			room -= vlen(note) + 2
		}
		path = truncMiddle(path, max(room, 12))
	}
	switch e := s.Effective(); {
	case e >= 10*size.GiB:
		sz = st.Red(sz)
	case e >= size.GiB:
		sz = st.Yellow(sz)
	}
	line := "  " + st.Dim(num) + "  " + sz + "  " + st.Dim(age) + "  " + name + facts.String() + "  " + st.Dim(path)
	if note != "" {
		line += "  " + st.Dim("("+note+")")
	}
	fmt.Fprintln(w, line)
}

// indentWrap wraps text to width (0 = no wrapping) with every line indented.
func indentWrap(text, indent string, width int) string {
	if width <= 0 {
		return indent + text
	}
	limit := max(width-vlen(indent), 30)
	var lines []string
	var cur strings.Builder
	for _, word := range strings.Fields(text) {
		if cur.Len() > 0 && vlen(cur.String())+1+vlen(word) > limit {
			lines = append(lines, indent+cur.String())
			cur.Reset()
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(word)
	}
	if cur.Len() > 0 {
		lines = append(lines, indent+cur.String())
	}
	return strings.Join(lines, "\n")
}

// printShow prints everything known about the selected items.
func printShow(w io.Writer, st render.Style, items []viewItem, width int, now time.Time) {
	label := func(k string) string { return st.Dim(pad(k, 10)) }
	cont := strings.Repeat(" ", 15)
	for i, it := range items {
		s := &it.S
		if i > 0 {
			fmt.Fprintln(w)
		}
		safety := strings.ToUpper(s.Safety)
		switch s.Safety {
		case suggest.Safe:
			safety = st.Green(safety)
		case suggest.Review:
			safety = st.Yellow(safety)
		default:
			safety = st.Red(safety)
		}
		fmt.Fprintf(w, "%s  %s  %s\n", st.Bold(fmt.Sprintf("#%d", it.N)), st.Bold(s.Title), safety)
		sz := size.Format(s.Size) + " on disk"
		if s.Reclaimable != nil {
			sz = size.Format(*s.Reclaimable) + " reclaimable, " + sz
		} else {
			sz += ", reclaimable unknown"
		}
		if s.Partial {
			sz += " (partial: lower bound)"
		}
		if a := itemAge(s, now); a != "" {
			sz += " · last change " + a + " ago"
		}
		fmt.Fprintf(w, "     %s%s\n", label("size"), sz)
		for j, p := range s.Paths {
			k := "path"
			if j > 0 {
				k = ""
			}
			fmt.Fprintf(w, "     %s%s\n", label(k), p)
		}
		for _, f := range s.Facts {
			fmt.Fprintf(w, "     %s%s\n", label(f.Key), f.Value)
		}
		if s.Why != "" {
			fmt.Fprintf(w, "     %s%s\n", label("why"), strings.TrimPrefix(indentWrap(s.Why, cont, width), cont))
		}
		fmt.Fprintf(w, "     %s%s\n", label("how"), strings.TrimPrefix(indentWrap(s.How, cont, width), cont))
		for j, e := range s.Evidence {
			k := "evidence"
			if j > 0 {
				k = ""
			}
			fmt.Fprintf(w, "     %s%s\n", label(k), e)
		}
		for j, c := range s.Commands {
			k := "commands"
			if j > 0 {
				k = ""
			}
			fmt.Fprintf(w, "     %s%s\n", label(k), st.Cyan(c))
		}
		fmt.Fprintf(w, "     %s%s\n", label("id"), st.Dim(s.ID))
	}
}

// printCommands prints the cleanup commands as a reviewable script: every
// command is preceded by a comment; items without a command get their how
// as a comment; commands of risky items are commented out so running the
// whole output never touches them. Nothing is executed.
func printCommands(w io.Writer, groups []viewGroup) {
	fmt.Fprintln(w, "# Cleanup commands from `venik suggest`. Review each one; venik never runs them.")
	cur := ""
	for _, g := range groups {
		if g.Safety != cur {
			cur = g.Safety
			fmt.Fprintf(w, "\n# ===== %s: %s\n", strings.ToUpper(cur), safetyBlurb[cur])
			if cur == suggest.Risky {
				fmt.Fprintln(w, "# Commented out: check each item (venik suggest show <#>) and uncomment deliberately.")
			}
		}
		for _, it := range g.Items {
			s := &it.S
			fmt.Fprintf(w, "\n# #%d  %s  %s\n", it.N, compactSize(s.Effective()), s.Title)
			if len(s.Commands) == 0 {
				fmt.Fprintf(w, "#   (no command) %s\n", s.How)
				continue
			}
			for _, c := range s.Commands {
				if s.Safety == suggest.Risky {
					c = "# " + c
				}
				fmt.Fprintln(w, c)
			}
		}
	}
}

// lastSuggest is the cache of the last run used by `suggest show`.
type lastSuggest struct {
	GeneratedAt time.Time  `json:"generated_at"`
	Items       []viewItem `json:"items"`
}

func lastSuggestPath() (string, error) {
	db, err := store.DefaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(db), "last-suggest.json"), nil
}

func saveLastSuggest(groups []viewGroup, at time.Time) error {
	p, err := lastSuggestPath()
	if err != nil {
		return err
	}
	ls := lastSuggest{GeneratedAt: at, Items: []viewItem{}}
	for _, g := range groups {
		ls.Items = append(ls.Items, g.Items...)
	}
	b, err := json.Marshal(ls)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func loadLastSuggest() (*lastSuggest, error) {
	p, err := lastSuggestPath()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("no saved suggestions: run `venik suggest` first")
	}
	if err != nil {
		return nil, err
	}
	var ls lastSuggest
	if err := json.Unmarshal(b, &ls); err != nil {
		return nil, fmt.Errorf("%s: %w (run `venik suggest` again)", p, err)
	}
	return &ls, nil
}

// selectItems resolves "#13", "13" or a suggestion id against the cache.
func selectItems(ls *lastSuggest, args []string) ([]viewItem, error) {
	var out []viewItem
	for _, a := range args {
		key := strings.TrimPrefix(a, "#")
		found := false
		for _, it := range ls.Items {
			if strconv.Itoa(it.N) == key || it.S.ID == a {
				out = append(out, it)
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("no suggestion %q in the last run (%d items; run `venik suggest` to refresh)", a, len(ls.Items))
		}
	}
	return out, nil
}
