package main

import (
	"testing"
	"time"

	"github.com/idsulik/venik/internal/store"
)

func TestMenuHistory(t *testing.T) {
	now := time.Unix(200000, 0)
	m := menuData{Total: 100, Free: 30}
	m.history([]*store.Snapshot{
		{CreatedAt: now.Add(-40 * time.Hour), FSTotal: 100, FSFree: 50},
		{CreatedAt: now.Add(-25 * time.Hour), FSTotal: 100, FSFree: 40},
		{CreatedAt: now.Add(-24 * time.Hour), FSTotal: 500, FSFree: 400},
		{CreatedAt: now.Add(-time.Hour), FSTotal: 100, FSFree: 25, Errors: 2},
	}, now)
	if m.Delta != -10 || m.Baseline != now.Add(-25*time.Hour).Unix() || m.Errors != 2 || m.LastScan != now.Add(-time.Hour).Unix() {
		t.Fatal(m)
	}
}

func TestMenuReport(t *testing.T) {
	rep := viewReport()
	m := menuData{}
	m.suggestions(&lastSuggest{Items: []viewItem{{S: rep.Suggestions[0]}, {S: rep.Suggestions[0]}}})
	if len(m.Items) != 2 || m.Reclaimable != rep.Suggestions[0].Effective() {
		t.Fatal(m)
	}
}
