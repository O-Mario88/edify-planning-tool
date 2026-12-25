package myplan

import (
	"net/url"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// Asked is what a reader asked of the week and past-due tables, and whether
// Go is the only application there is. The existing page draws the pager, a
// pressed figure and the lead's buttons while it is up; Native draws them
// here.
type Asked struct {
	Native bool
	// Show is the figure whose records are listed (SHOW_FILTERS), "" for
	// the open work.
	Show string
	// Partners is the Partners tab, whose work the caller adds; Board the
	// officer's own week day by day.
	Partners, Board bool
	Query           url.Values
}

// AskedOf reads the query's picks for a page Go draws alone.
func AskedOf(native bool, query url.Values) Asked {
	a := Asked{Native: native, Query: query}
	if show := strings.TrimSpace(query.Get("show")); native && ShowFilter(show) {
		a.Show = show
	}
	if native {
		switch strings.TrimSpace(query.Get("who")) {
		case "partners":
			a.Partners, a.Show = true, ""
		case "everyone":
			a.Board = true
		}
	}
	return a
}

// showLabels are SHOW_FILTERS' names.
var showLabels = map[string]string{
	"planned":  "Planned this week",
	"verified": "Verified this week",
	"awaiting": "Awaiting your verification",
	"behind":   "Past their day, not completed",
}

// keeps is whether the week lists one activity: the figure's own records
// when one is pressed, else the work still open.
func (a Asked) keeps(s weekState, day *time.Time, today time.Time) bool {
	switch a.Show {
	case "planned":
		return true
	case "verified":
		return !s.open
	case "awaiting":
		return s.key == "awaiting_you"
	case "behind":
		return !s.done && day != nil && day.Before(today)
	}
	return s.open
}

// pressed is the figure a figure's link lists: itself, or nothing when it is
// the one listed already.
func (a Asked) pressed(figure string) string {
	if a.Show == figure {
		return ""
	}
	return figure
}

// pages cuts each table of blocks to the page asked for and puts its pager
// under it. The page's name is the existing pager's: prefix, the kind of
// work the table lists, "_page".
func (a Asked) pages(prefix string, size int, blocks []*screensv1.PageBlock) []*screensv1.PageBlock {
	if !a.Native {
		return blocks
	}
	var out []*screensv1.PageBlock
	for _, b := range blocks {
		out = append(out, b)
		t := b.GetTable()
		if t == nil || len(t.Rows) <= size {
			continue
		}
		param := prefix + tableKind(t) + "_page"
		total := len(t.Rows)
		shown := tablepager.Paginate(total, size, a.Query, param)
		t.Rows = t.Rows[shown.Start:shown.End]
		out = append(out, tablepager.Panel(total, size, a.Query, param))
	}
	return out
}

// tableKind names a table by the column only its kind of work has.
func tableKind(t *screensv1.PageTable) string {
	for _, c := range t.Columns {
		switch c.Label {
		case "Training Name":
			return "trainings"
		case "Purpose (Meeting Topic)":
			return "meetings"
		}
	}
	return "visits"
}

// rowButton is a row's one action, opening its drawer.
func rowButton(label, path string) *screensv1.PageCell {
	return &screensv1.PageCell{Actions: []*screensv1.PageAction{
		{Key: "button", Label: label, Enabled: true, Href: path, Drawer: true}}}
}

// boardRow is one piece of the officer's week on My week.
type boardRow struct {
	day          time.Time
	id, kind     string
	where, state string
}

// boardBlocks is My week (_week_everyone.html) for the officer alone: the
// week's work day by day, verified work included.
func (w Week) boardBlocks() []*screensv1.PageBlock {
	if len(w.board) == 0 {
		return []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Empty{Empty: "Nothing planned this week."}}}
	}
	table := &screensv1.PageTable{Columns: columns("Day", "Where", "Activity", "Status", "Actions")}
	for _, r := range w.board {
		table.Rows = append(table.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: weekDay(r.day)}, {Text: orDefault(r.where, dash), Strong: true}, {Text: r.kind}, badge(r.state, "primary"),
			rowButton("View Details", "/my-plan/"+r.id),
		}})
	}
	return []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Table{Table: table}}}
}
