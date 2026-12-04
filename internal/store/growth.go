package store

import (
	"sort"
	"time"

	"github.com/idsulik/venik/internal/scan"
)

// Change statuses.
const (
	StatusGrew   = "grew"
	StatusShrank = "shrank"
	StatusNew    = "new"  // absent (or below save threshold) in the older snapshot
	StatusGone   = "gone" // absent (or below save threshold) in the newer snapshot
)

// Change describes how one path changed between two snapshots.
type Change struct {
	Path       string  `json:"path"`
	Kind       string  `json:"kind"`
	Status     string  `json:"status"`
	OldSize    int64   `json:"old_size"`
	NewSize    int64   `json:"new_size"`
	Delta      int64   `json:"delta"`
	PerDay     int64   `json:"delta_per_day"`
	OldMissing bool    `json:"old_missing"` // old_size is unknown: < old snapshot save_threshold
	NewMissing bool    `json:"new_missing"` // new_size is unknown: < new snapshot save_threshold
	Pct        float64 `json:"pct"`         // delta relative to old size (0 if unknown)
}

// Growth is a comparison of two snapshots of the same root.
type Growth struct {
	From       *Snapshot `json:"from"`
	To         *Snapshot `json:"to"`
	Days       float64   `json:"days"`
	TotalDelta int64     `json:"total_delta"`
	FreeDelta  int64     `json:"fs_free_delta"`
	Changes    []Change  `json:"changes"`
}

// Compare diffs two snapshots. Changes with |delta| < minDelta are dropped.
// Results are sorted by absolute delta, descending.
func (s *Store) Compare(from, to *Snapshot, minDelta int64) (*Growth, error) {
	a, err := s.Entries(from.ID)
	if err != nil {
		return nil, err
	}
	b, err := s.Entries(to.ID)
	if err != nil {
		return nil, err
	}
	days := to.CreatedAt.Sub(from.CreatedAt).Hours() / 24
	g := &Growth{From: from, To: to, Days: days, TotalDelta: to.TotalSize - from.TotalSize,
		FreeDelta: to.FSFree - from.FSFree, Changes: []Change{}}

	add := func(c Change) {
		c.Delta = c.NewSize - c.OldSize
		if abs(c.Delta) < minDelta || c.Delta == 0 {
			return
		}
		c.PerDay = PerDay(c.Delta, days)
		if !c.OldMissing && c.OldSize > 0 {
			c.Pct = float64(c.Delta) * 100 / float64(c.OldSize)
		}
		switch {
		case c.OldMissing:
			c.Status = StatusNew
		case c.NewMissing:
			c.Status = StatusGone
		case c.Delta > 0:
			c.Status = StatusGrew
		default:
			c.Status = StatusShrank
		}
		g.Changes = append(g.Changes, c)
	}
	for p, eb := range b {
		if ea, ok := a[p]; ok {
			add(Change{Path: p, Kind: eb.Kind, OldSize: ea.Size, NewSize: eb.Size})
		} else {
			add(Change{Path: p, Kind: eb.Kind, NewSize: eb.Size, OldMissing: true})
		}
	}
	for p, ea := range a {
		if _, ok := b[p]; !ok {
			add(Change{Path: p, Kind: ea.Kind, OldSize: ea.Size, NewMissing: true})
		}
	}
	sort.Slice(g.Changes, func(i, j int) bool {
		di, dj := abs(g.Changes[i].Delta), abs(g.Changes[j].Delta)
		if di != dj {
			return di > dj
		}
		return g.Changes[i].Path < g.Changes[j].Path
	})
	return g, nil
}

// MinRateDays is the shortest window for which a per-day rate is reported;
// extrapolating minutes or hours to a day produces misleading numbers.
const MinRateDays = 1.0

// PerDay returns delta normalized to one day, or 0 when the window is shorter
// than MinRateDays (callers should then show the rate as unavailable).
func PerDay(delta int64, days float64) int64 {
	if days < MinRateDays {
		return 0
	}
	return int64(float64(delta) / days)
}

func abs(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

// PrunePolicy selects snapshots to delete. Fields are combined: a snapshot is
// deleted if any active rule selects it.
type PrunePolicy struct {
	Keep      int           // keep only the newest N per root (0 = off)
	OlderThan time.Duration // delete everything older than this (0 = off)
	// Thinning: keep everything newer than DailyFor; older snapshots are
	// thinned to the newest one per ISO week per root (0 = off).
	DailyFor time.Duration
}

// DefaultPrunePolicy keeps 30 days of snapshots, then one per week.
var DefaultPrunePolicy = PrunePolicy{DailyFor: 30 * 24 * time.Hour}

// PlanPrune returns the snapshots the policy would delete.
func (s *Store) PlanPrune(p PrunePolicy, now time.Time) ([]*Snapshot, error) {
	all, err := s.List("", time.Time{})
	if err != nil {
		return nil, err
	}
	byRoot := map[string][]*Snapshot{}
	for _, sn := range all {
		byRoot[sn.Root] = append(byRoot[sn.Root], sn)
	}
	var del []*Snapshot
	for _, list := range byRoot {
		// newest first
		sort.Slice(list, func(i, j int) bool {
			return list[i].CreatedAt.After(list[j].CreatedAt) || (list[i].CreatedAt.Equal(list[j].CreatedAt) && list[i].ID > list[j].ID)
		})
		seenWeek := map[[2]int]bool{}
		for i, sn := range list {
			age := now.Sub(sn.CreatedAt)
			drop := false
			if p.Keep > 0 && i >= p.Keep {
				drop = true
			}
			if p.OlderThan > 0 && age > p.OlderThan {
				drop = true
			}
			if p.DailyFor > 0 && age > p.DailyFor {
				y, w := sn.CreatedAt.ISOWeek()
				k := [2]int{y, w}
				if seenWeek[k] {
					drop = true
				}
				seenWeek[k] = true
			}
			if drop {
				del = append(del, sn)
			}
		}
	}
	sort.Slice(del, func(i, j int) bool { return del[i].ID < del[j].ID })
	return del, nil
}

// Annotate sets PrevSize/Delta/New on the nodes of a (pruned) tree from the
// entries of snapshot prev. Nodes outside prev's root are left alone; a node
// missing from prev is New only if it is at least prev's save threshold
// (smaller items were never stored, so nothing can be said about them).
func Annotate(tree *scan.Node, prev *Snapshot, entries map[string]Entry) {
	tree.Walk(func(n *scan.Node) {
		if !covers(prev.Root, n.Path) {
			return
		}
		if e, ok := entries[n.Path]; ok {
			old, d := e.Size, n.Size-e.Size
			n.PrevSize, n.Delta = &old, &d
			return
		}
		n.New = n.Size >= prev.SaveThreshold
	})
}
