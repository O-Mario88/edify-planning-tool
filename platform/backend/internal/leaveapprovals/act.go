package leaveapprovals

import (
	"net/url"
	"strconv"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// act turns the queue into a table that opens each request, and gives the
// chosen one its document and the buttons that decide it.
func act(page *screensv1.GetPageResponse, queue []leave, c selected, query url.Values) {
	page.Dialogs = nil
	open := func(id string) string {
		q := url.Values{}
		for _, k := range []string{"q", "type", "status"} {
			if v := query.Get(k); v != "" {
				q.Set(k, v)
			}
		}
		q.Set("id", id)
		return Path + "?" + q.Encode()
	}
	table := &screensv1.PageTable{Columns: []*screensv1.PageColumn{{Label: "Staff"}, {Label: "Role"}, {Label: "Leave"}, {Label: "Dates"}, {Label: "Working days"}, {Label: "Status"}}}
	for _, l := range queue {
		table.Rows = append(table.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: l.staffName, Href: open(l.id), Strong: l.id == c.leave.id}, {Text: l.staffRole + " · " + country(l.staffCountry)}, {Text: title(l.kind)},
			{Text: l.start + " → " + l.end}, {Text: charged(l.charged)}, {Text: title(l.status), Tone: "primary", Badge: true}}})
	}
	l := c.leave
	step := func(text, name string) *screensv1.PageLink {
		return &screensv1.PageLink{Text: text, Href: Path + "/" + l.id + "/" + name, Drawer: true}
	}
	steps := []*screensv1.PageLink{}
	if l.hasAttachment {
		steps = append(steps, &screensv1.PageLink{Text: "Open supporting document", Href: "/leave/" + l.id + "/attachment"})
	}
	if l.status == "pending" || l.status == "hr_review" {
		steps = append(steps, step("Approve leave", "approve"), step("Return for clarification", "return"))
		if l.status == "pending" && normalizeRole(l.staffRole) != "rvp" {
			steps = append(steps, step("Escalate to HR", "escalate"))
		}
		steps = append(steps, step("Reject", "reject"))
	}
	if len(c.cover) > 0 {
		steps = append(steps, step("Change assignee", "reassign"))
	}
	blocks := []*screensv1.PageBlock{}
	for i := 0; i < len(page.Blocks); i++ {
		b := page.Blocks[i]
		switch b.GetPanel().GetTitle() {
		case "Approval Queue (" + strconv.Itoa(len(queue)) + ")":
			// The cards under this heading give way to the table.
			blocks, i = append(blocks, b, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: table}}), i+1
			continue
		case "Leave Request Details":
			items := b.GetPanel().Items
			for n := len(items) - 1; n >= 0; n-- {
				if t := items[n].GetText(); t == "Return for Clarification" || t == "Reject" || t == "Change Assignee" {
					items = append(items[:n], items[n+1:]...)
				}
			}
			if len(steps) > 0 {
				items = append(items, links(steps...))
			}
			b.GetPanel().Items = items
		}
		blocks = append(blocks, b)
	}
	page.Blocks = blocks
}
