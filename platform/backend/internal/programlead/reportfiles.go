package programlead

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pdfdoc"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// A report as a file: PDF, Excel or Word, each with the figures the page
// shows and what was written about them.

var reportFile = regexp.MustCompile(`^` + reportPage + `/([0-9a-f-]{36})/report\.(pdf|xlsx|docx)$`)

func (s *Service) reportFile(id, format string) func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error) {
	return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
		if p.InActingAppointment || p.UserID == "" {
			return "", nil, true, pagegate.ErrNotAvailable
		}
		r, err := open(ctx, s.db, p, s.region.Today())
		if err != nil {
			return "", nil, true, err
		}
		w, err := s.opened(ctx, r, id)
		if err != nil {
			return "", nil, true, err
		}
		title := r.reportName(w)
		var body []byte
		switch format {
		case "pdf":
			body = w.pdf(title)
		case "docx":
			body, err = w.word(title)
		default:
			body, err = w.workbook(ctx, title)
		}
		if err != nil {
			return "", nil, true, fail("writing a report's file", err)
		}
		name := w.Kind + "-report-" + w.Starts.Format("2006-01-02")
		if at, ok := r.placeOf(w.Country); ok {
			name = strings.ToLower(at.Code) + "-" + name
		}
		return name + "." + format, body, true, nil
	}
}

// written are the parts someone wrote, in the printed order.
func (w report) written() [][2]string {
	out := [][2]string{}
	for _, p := range partsOf(w.Kind) {
		if text := strings.TrimSpace(w.Parts[p[0]]); text != "" {
			out = append(out, [2]string{p[1], text})
		}
	}
	return out
}

const (
	pageWidth = 104 // Characters across a page in the figures' type.
	wordsWide = 108
)

func (w report) pdf(title string) []byte {
	d := &pdfdoc.Doc{}
	d.Title(title)
	d.Text(spanWords(w) + ". " + w.foot())
	for _, p := range w.written() {
		d.Heading(p[0])
		for _, line := range pdfdoc.Wrap(p[1], wordsWide) {
			d.Text(line)
		}
	}
	for _, x := range w.Figures {
		d.Heading(x.Title)
		if len(x.Rows) > 0 {
			widths := fitted(x)
			d.Mono(pdfdoc.Columns(widths, x.Columns...))
			for _, row := range x.Rows {
				for _, line := range folded(row, widths) {
					d.Mono(pdfdoc.Columns(widths, line...))
				}
			}
		}
		if x.Note != "" {
			for _, line := range pdfdoc.Wrap(x.Note, wordsWide) {
				d.Text(line)
			}
		}
	}
	return d.Bytes(title + ", " + spanWords(w))
}

// fitted shares a page's width among a table's columns by their longest
// words, none under 8 characters.
func fitted(x section) []int {
	want, sum := make([]int, len(x.Columns)), 0
	for i, c := range x.Columns {
		want[i] = len(c)
		for _, row := range x.Rows {
			want[i] = max(want[i], min(len(row[i]), 48))
		}
		want[i] = max(want[i], 8)
		sum += want[i] + 1
	}
	for sum > pageWidth {
		// The widest gives way first.
		i := slices.Index(want, slices.Max(want))
		if want[i] <= 8 {
			break
		}
		want[i]--
		sum--
	}
	return want
}

// folded is a row on as many lines as its longest cell needs.
func folded(row []string, widths []int) [][]string {
	cells, most := make([][]string, len(row)), 1
	for i, text := range row {
		cells[i] = pdfdoc.Wrap(text, widths[i])
		most = max(most, len(cells[i]))
	}
	out := make([][]string, most)
	for n := range out {
		out[n] = make([]string, len(row))
		for i := range row {
			if n < len(cells[i]) {
				out[n][i] = cells[i][n]
			}
		}
	}
	return out
}

func (w report) workbook(ctx context.Context, title string) ([]byte, error) {
	used := map[string]bool{}
	about := regional.Table("Report", "", nil, nil).GetTable()
	about.Columns = append(about.Columns, regional.Col("Part"), regional.Col("Text"))
	about.Rows = append(about.Rows, regional.RowOf(regional.Cell("Report"), regional.Cell(title)), regional.RowOf(regional.Cell("Period"), regional.Cell(spanWords(w))), regional.RowOf(regional.Cell("Figures"), regional.Cell(w.foot())))
	for _, p := range w.written() {
		about.Rows = append(about.Rows, regional.RowOf(regional.Cell(p[0]), regional.Cell(p[1])))
	}
	sheets := []workbook.Sheet{regional.SheetOf(about, used)}
	for _, x := range w.Figures {
		t := regional.Table(x.Title, "", nil, nil).GetTable()
		for _, c := range x.Columns {
			t.Columns = append(t.Columns, regional.Col(c))
		}
		for _, row := range x.Rows {
			line := regional.RowOf()
			for _, c := range row {
				line.Cells = append(line.Cells, regional.Cell(c))
			}
			t.Rows = append(t.Rows, line)
		}
		sheets = append(sheets, regional.SheetOf(t, used))
	}
	var b bytes.Buffer
	err := workbook.WriteIn(ctx, &b, sheets)
	return b.Bytes(), err
}

const (
	wordTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`
	wordRels  = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`
	wordHead  = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`
	wordTail  = `<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1134" w:right="1134" w:bottom="1134" w:left="1134" w:header="567" w:footer="567" w:gutter="0"/></w:sectPr></w:body></w:document>`
	wordGrid  = `<w:tbl><w:tblPr><w:tblW w:w="5000" w:type="pct"/><w:tblBorders><w:top w:val="single" w:sz="4" w:color="BFBFBF"/><w:bottom w:val="single" w:sz="4" w:color="BFBFBF"/><w:insideH w:val="single" w:sz="4" w:color="D9D9D9"/></w:tblBorders></w:tblPr><w:tblGrid>`
)

// word is the report as a Word document that can be edited.
func (w report) word(title string) ([]byte, error) {
	var b strings.Builder
	b.WriteString(wordHead)
	run := func(text, size string, bold bool) {
		b.WriteString(`<w:r><w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:cs="Calibri"/>`)
		if bold {
			b.WriteString(`<w:b/>`)
		}
		b.WriteString(`<w:sz w:val="` + size + `"/></w:rPr><w:t xml:space="preserve">`)
		_ = xml.EscapeText(&b, []byte(text)) // A string builder never fails.
		b.WriteString(`</w:t></w:r>`)
	}
	line := func(text, size, after string, bold bool) {
		b.WriteString(`<w:p><w:pPr>`)
		if bold {
			b.WriteString(`<w:keepNext/>`)
		}
		b.WriteString(`<w:spacing w:before="0" w:after="` + after + `"/></w:pPr>`)
		run(text, size, bold)
		b.WriteString(`</w:p>`)
	}
	line(title, "36", "60", true)
	line(spanWords(w)+". "+w.foot(), "20", "240", false)
	for _, p := range w.written() {
		line(p[0], "26", "60", true)
		for _, text := range strings.Split(p[1], "\n") {
			line(text, "22", "120", false)
		}
	}
	for _, x := range w.Figures {
		line("", "12", "0", false)
		line(x.Title, "26", "80", true)
		if len(x.Rows) > 0 {
			b.WriteString(wordGrid)
			for range x.Columns {
				b.WriteString(`<w:gridCol/>`)
			}
			b.WriteString(`</w:tblGrid>`)
			for i, row := range append([][]string{x.Columns}, x.Rows...) {
				b.WriteString(`<w:tr>`)
				if i == 0 {
					b.WriteString(`<w:trPr><w:tblHeader/></w:trPr>`)
				}
				for _, c := range row {
					b.WriteString(`<w:tc><w:tcPr><w:tcW w:w="0" w:type="auto"/></w:tcPr><w:p>`)
					run(c, "18", i == 0)
					b.WriteString(`</w:p></w:tc>`)
				}
				b.WriteString(`</w:tr>`)
			}
			b.WriteString(`</w:tbl>`)
		}
		if x.Note != "" {
			line(x.Note, "18", "120", false)
		}
	}
	b.WriteString(wordTail)
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range [][2]string{{"[Content_Types].xml", wordTypes}, {"_rels/.rels", wordRels}, {"word/document.xml", b.String()}} {
		e, err := z.Create(f[0])
		if err != nil {
			return nil, err
		}
		if _, err := e.Write([]byte(f[1])); err != nil {
			return nil, err
		}
	}
	err := z.Close()
	return out.Bytes(), err
}
