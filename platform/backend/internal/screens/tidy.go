package screens

import (
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// tidyBlocks takes out what the old pages drew for nothing to show. An empty
// table held its message as a row, which the apps drew as a heading in
// capitals, often saying the words twice; the message now stands on its own.
// A pager with no pages was an empty card.
func tidyBlocks(blocks []*screensv1.PageBlock) []*screensv1.PageBlock {
	kept := make([]*screensv1.PageBlock, 0, len(blocks))
	for _, b := range blocks {
		if p := b.GetPager(); p != nil && p.GetSummary() == "" && len(p.GetPages()) == 0 && p.GetSize() == nil {
			continue
		}
		if t := b.GetTable(); t != nil {
			tidyEmptyTable(t)
		}
		for _, s := range b.GetSegments().GetSegments() {
			s.Blocks = tidyBlocks(s.GetBlocks())
		}
		if r := b.GetRecord(); r != nil {
			r.Details = tidyBlocks(r.GetDetails())
		}
		kept = append(kept, b)
	}
	return kept
}

func tidyEmptyTable(t *screensv1.PageTable) {
	if len(t.Rows) != 1 || len(t.Columns) < 2 || len(t.Rows[0].GetCells()) != 1 {
		return
	}
	only := t.Rows[0].GetCells()[0]
	if len(only.GetActions()) > 0 || only.GetHref() != "" {
		return
	}
	switch said := only.GetText(); {
	case t.GetEmptyMessage() != "" && strings.HasSuffix(said, t.GetEmptyMessage()):
		t.Rows = nil
	case t.GetEmptyMessage() == "" && strings.HasPrefix(said, "No ") && strings.HasSuffix(said, "."):
		t.EmptyMessage, t.Rows = said, nil
	}
}
