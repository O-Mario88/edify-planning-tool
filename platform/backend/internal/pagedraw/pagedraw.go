// Package pagedraw holds the few drawings the record and upload pages share:
// a page from its header and blocks, a card of words and facts, a table of
// plain cells and the pager under it.
package pagedraw

import (
	"net/url"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// Rows is a table's page size.
const Rows = 50

// Page is a page at a path.
func Page(path string, header *screensv1.PageHeader, blocks ...*screensv1.PageBlock) *screensv1.GetPageResponse {
	return &screensv1.GetPageResponse{WebPath: path, Header: header, Blocks: blocks}
}

// Card is a titled card of details.
func Card(title, subtitle string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Subtitle: subtitle, Items: items}}}
}

// Text is a paragraph; a tone tints it.
func Text(words, tone string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: words}, Tone: tone}
}

// Facts are a card's facts, label then value; one without a value reads "—".
func Facts(pairs ...string) *screensv1.PagePanelItem {
	f := &screensv1.PageFacts{}
	for i := 0; i+1 < len(pairs); i += 2 {
		value := pairs[i+1]
		if value == "" {
			value = "—"
		}
		f.Facts = append(f.Facts, &screensv1.PageFact{Label: pairs[i], Value: value})
	}
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Fields{Fields: f}}
}

// Links are links in a card, words then address.
func Links(pairs ...string) *screensv1.PagePanelItem {
	l := &screensv1.PageLinks{}
	for i := 0; i+1 < len(pairs); i += 2 {
		l.Links = append(l.Links, &screensv1.PageLink{Text: pairs[i], Href: pairs[i+1]})
	}
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: l}}
}

// Strip is a row of figures.
func Strip(title string, metrics ...*screensv1.PageMetric) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Strip{Strip: &screensv1.PageStrip{Title: title, Metrics: metrics}}}
}

// Form is a form the page shows itself.
func Form(f *screensv1.PageForm) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: f}}
}

// Field is a field of a page's form.
func Field(f *screensv1.DrawerField) *screensv1.PageFormItem {
	return &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Field{Field: f}}
}

// Table is a table with these headings.
func Table(title, empty string, headings ...string) *screensv1.PageTable {
	t := &screensv1.PageTable{Title: title, EmptyMessage: empty}
	for _, h := range headings {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: h})
	}
	return t
}

// Row is a row of plain cells.
func Row(cells ...string) *screensv1.PageRow {
	r := &screensv1.PageRow{}
	for _, c := range cells {
		r.Cells = append(r.Cells, &screensv1.PageCell{Text: c})
	}
	return r
}

// Block is a table on a page.
func Block(t *screensv1.PageTable) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}
}

// Paged keeps the asked page of a table whose rows are all read.
func Paged(t *screensv1.PageTable, query url.Values, param string) *screensv1.PageBlock {
	shown := tablepager.Paginate(len(t.Rows), Rows, query, param)
	t.Rows, t.Pager = t.Rows[shown.Start:shown.End], shown.Pager
	return Block(t)
}

// Metric is a figure in a strip.
func Metric(label, value, tone string) *screensv1.PageMetric {
	return &screensv1.PageMetric{Label: label, Value: value, Tone: tone}
}
