package main

import (
	"os"
	"time"

	"github.com/idsulik/venik/internal/render"
	"github.com/idsulik/venik/internal/store"
	"github.com/idsulik/venik/internal/suggest"
	"github.com/idsulik/venik/internal/system"
	"github.com/spf13/cobra"
)

// Private JSON interface for the paired menu app. Never run scans or rules here.
type menuData struct {
	Free, Total           int64
	LastScan, Errors      int64
	Baseline, Delta       int64
	ReportAt, Reclaimable int64
	Items                 []menuSuggestion
	Warning               string
}

type menuSuggestion struct {
	Title, Label, Safety, Why, How string
	Bytes                          int64
	Paths                          []string
	Partial                        bool
}

func (m *menuData) history(list []*store.Snapshot, now time.Time) {
	// List is oldest first. Prefer the most recent sample at least a day old.
	for i := len(list) - 1; i >= 0; i-- {
		s := list[i]
		if i == len(list)-1 {
			m.LastScan = s.CreatedAt.Unix()
			m.Errors = s.Errors
		}
		if s.FSTotal != m.Total {
			continue
		}
		m.Baseline = s.CreatedAt.Unix()
		m.Delta = m.Free - s.FSFree
		if now.Sub(s.CreatedAt) >= 24*time.Hour {
			break
		}
	}
}

func (m *menuData) suggestions(ls *lastSuggest) {
	m.ReportAt = ls.GeneratedAt.Unix()
	var all []suggest.Suggestion
	for _, it := range ls.Items {
		s := it.S
		all = append(all, s)
		m.Items = append(m.Items, menuSuggestion{Title: s.Title, Label: s.Label, Safety: s.Safety, Why: s.Why, How: s.How, Bytes: s.Effective(), Paths: s.Paths, Partial: s.Partial})
	}
	_, m.Reclaimable = suggest.Totals(all)
}

func newMenuCmd() *cobra.Command {
	return &cobra.Command{Use: "menu-data ROOT", Hidden: true, Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := resolveRoot(args[0])
			if err != nil {
				return err
			}
			vol, err := system.Statfs(root)
			if err != nil {
				return err
			}
			m := menuData{Total: vol.Total, Free: vol.Free}
			st, err := openStore()
			if err == nil {
				defer st.Close()
				var list []*store.Snapshot
				list, err = st.List(root, time.Time{})
				if err == nil {
					m.history(list, time.Now())
				}
			}
			if err != nil {
				m.Warning = err.Error()
			}
			if ls, err := loadLastSuggest(); err == nil {
				m.suggestions(ls)
			} else if p, e := lastSuggestPath(); e == nil {
				if _, e = os.Stat(p); !os.IsNotExist(e) {
					m.Warning += err.Error()
				}
			}
			return render.JSON(os.Stdout, m)
		}}
}
