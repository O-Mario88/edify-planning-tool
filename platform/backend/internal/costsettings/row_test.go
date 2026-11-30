package costsettings

import (
	"testing"
	"time"
)

func TestACostIsReadAsPythonsIntReadsIt(t *testing.T) {
	for text, want := range map[string]int64{"13000": 13000, " 13500 ": 13500, "+7": 7, "-5": -5, "1_000": 1000, "007": 7} {
		got, ok := pyInt(text)
		if !ok || got != want {
			t.Errorf("%q: %d %v, want %d", text, got, ok, want)
		}
	}
	for _, text := range []string{"", "abc", "12k", "1 000", "_1", "1_", "1__0", "1.5", "+", "--1"} {
		if _, ok := pyInt(text); ok {
			t.Errorf("%q was read as a whole number", text)
		}
	}
}

func TestARatesHistoryReadsAsTheDrawerWritesIt(t *testing.T) {
	old, minimum, name, why := int64(40000), int64(40000), "Sarah Okello", "The partner rate rose"
	table := historyTable([]change{
		{at: time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC), oldCost: &old, newCost: 47000, oldMinimum: &minimum,
			newMinimum: &minimum, version: 2, by: &name, reason: &why},
		{at: time.Date(2026, 11, 1, 23, 30, 0, 0, time.UTC), newCost: 1200, version: 1},
	})
	want := [][]string{
		{"2026-11-30", "40,000 → 47,000 v2 Minimum: 40,000 → 40,000", "Sarah Okello", "The partner rate rose"},
		{"2026-11-01", "1,200 v1 Minimum: Not set → Not set", "—", "—"},
	}
	for i, row := range table.GetRows() {
		for j, cell := range row.GetCells() {
			if cell.GetText() != want[i][j] {
				t.Errorf("row %d cell %d: %q, want %q", i, j, cell.GetText(), want[i][j])
			}
		}
	}
}
