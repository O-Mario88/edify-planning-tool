package screens

import (
	"testing"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

func TestAnEmptyTableSaysItsMessageOnce(t *testing.T) {
	table := func(message string, cells ...string) *screensv1.PageBlock {
		row := &screensv1.PageRow{}
		for _, c := range cells {
			row.Cells = append(row.Cells, &screensv1.PageCell{Text: c})
		}
		return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: &screensv1.PageTable{EmptyMessage: message,
			Columns: []*screensv1.PageColumn{{Label: "School ID"}, {Label: "School"}}, Rows: []*screensv1.PageRow{row}}}}
	}
	empty, inTab := table("No loans match.", "No loans found No loans match."), table("Nothing yet.", "Nothing yet.")
	kept := []*screensv1.PageBlock{table("No loans match.", "1501", "Koome"), table("No loans match.", "Koome"), table("", "Koome")}
	tabs := &screensv1.PageBlock{Kind: &screensv1.PageBlock_Segments{Segments: &screensv1.PageSegments{
		Segments: []*screensv1.PageSegment{{Blocks: []*screensv1.PageBlock{inTab}}}}}}
	untold := table("", "No champion schools in this portfolio.")
	nothing := &screensv1.PageBlock{Kind: &screensv1.PageBlock_Pager{Pager: &screensv1.PagePager{}}}
	left := tidyBlocks(append([]*screensv1.PageBlock{empty, tabs, untold, nothing}, kept...))
	if len(left) != 3+len(kept) {
		t.Errorf("%d blocks left: a pager with no pages is dropped, nothing else", len(left))
	}
	if len(untold.GetTable().Rows) != 0 || untold.GetTable().EmptyMessage != "No champion schools in this portfolio." {
		t.Errorf("the message row is the table's empty message: %v", untold.GetTable())
	}
	if len(empty.GetTable().Rows) != 0 || len(inTab.GetTable().Rows) != 0 {
		t.Error("an empty table keeps the row that repeats its message")
	}
	for i, b := range kept {
		if len(b.GetTable().Rows) != 1 {
			t.Errorf("table %d lost a real row", i)
		}
	}
}
