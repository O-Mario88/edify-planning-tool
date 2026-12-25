package myperformance

import (
	"testing"
	"time"
)

func TestTheGuidanceInboxListsWaitingFirstAndFlagsOverdueReviews(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	due, later, done := now.AddDate(0, 0, -1), now.AddDate(0, 1, 0), now.AddDate(0, 0, -3)
	list := []guidanceRow{
		{id: "a", title: "A", issued: done, review: &due},
		{id: "b", title: "B", issued: done, review: &later},
	}
	for range inboxLimit + 5 {
		list = append(list, guidanceRow{id: "c", title: "C", issued: done, acknowledged: &done})
	}
	blocks := inboxBlocks(list, now)
	if got := blocks[0].GetPanel().GetSubtitle(); got != "2 waiting for your acknowledgement" {
		t.Errorf("subtitle %q", got)
	}
	table := blocks[1].GetTable()
	if len(table.Rows) != inboxLimit || table.Footnote != "7 older acknowledged not shown." {
		t.Errorf("%d rows, footnote %q", len(table.Rows), table.Footnote)
	}
	for i, want := range []struct{ tone, action string }{{"danger", "Acknowledge"}, {"warning", "Acknowledge"}, {"success", "Open"}} {
		cells := table.Rows[i].Cells
		if cells[5].Tone != want.tone || cells[6].Actions[0].Label != want.action {
			t.Errorf("row %d: %q %q", i, cells[5].Tone, cells[6].Actions[0].Label)
		}
	}
}
