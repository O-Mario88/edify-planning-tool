package exports

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/aboutfile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pdfdoc"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// Format identifies the output file format of an export job.
type Format string

const (
	FormatCSV  Format = "csv"
	FormatXLSX Format = "xlsx"
	FormatPDF  Format = "pdf"
)

// ParseFormat normalizes and validates an export format (empty defaults to csv).
func ParseFormat(raw string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "csv":
		return FormatCSV, nil
	case "xlsx", "excel":
		return FormatXLSX, nil
	case "pdf":
		return FormatPDF, nil
	default:
		return "", fmt.Errorf("exports: unsupported format %q (supported: csv, xlsx, pdf)", raw)
	}
}

// ContentType returns the HTTP MIME type for format.
func (f Format) ContentType() string {
	switch f {
	case FormatXLSX:
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case FormatPDF:
		return "application/pdf"
	default:
		return "text/csv; charset=utf-8"
	}
}

// Extension returns the file extension without leading dot.
func (f Format) Extension() string {
	switch f {
	case FormatXLSX:
		return "xlsx"
	case FormatPDF:
		return "pdf"
	default:
		return "csv"
	}
}

// write is the list in one format, each saying what it is: a CSV and a
// workbook through aboutfile, a PDF in the line under its title.
func write(title string, format Format, about aboutfile.About, t table) ([]byte, error) {
	sheets := []workbook.Sheet{{Title: title, Headers: t.headers, Rows: t.rows}}
	switch format {
	case FormatXLSX:
		var buf bytes.Buffer
		err := workbook.Write(&buf, about.Sheets(sheets))
		return buf.Bytes(), err
	case FormatPDF:
		return BuildPDF(title, about.Line(len(t.rows)), t.headers, t.texts())
	default:
		return about.SheetCSV(sheets)
	}
}

// columnStarts shares the page's width between the columns by the longest
// text each holds, so a name is not cut to make room for a number.
func columnStarts(headers []string, rows [][]string, columns, width int) []int {
	const least, most = 6, 44
	want, sum := make([]int, columns), 0
	for c := range want {
		want[c] = least
		if c < len(headers) {
			want[c] = max(want[c], len(headers[c]))
		}
		for _, row := range rows {
			if c < len(row) {
				want[c] = max(want[c], min(len(row[c]), most))
			}
		}
		want[c] += 2
		sum += want[c]
	}
	starts, at := make([]int, columns+1), 0
	for c := range want {
		starts[c] = width * at / sum
		at += want[c]
	}
	starts[columns] = width
	return starts
}

// BuildPDF produces a standards-compliant multi-page landscape PDF 1.4 tabular
// report using built-in Helvetica fonts and exact xref offsets.
func BuildPDF(title, subtitle string, headers []string, rows [][]string) ([]byte, error) {
	const (
		pageW       = 792 // Letter landscape width (11in * 72pt)
		pageH       = 612 // Letter landscape height (8.5in * 72pt)
		marginX     = 36
		rowsPerPage = 34
	)

	colCount := len(headers)
	if colCount == 0 && len(rows) > 0 {
		colCount = len(rows[0])
	}
	if colCount == 0 {
		colCount = 1
	}
	availW := pageW - 2*marginX
	starts := columnStarts(headers, rows, colCount, availW)
	// room is how many letters of 7.5 point Helvetica a column holds.
	room := func(c int) int { return max(3, (starts[c+1]-starts[c]-6)*10/41) }

	totalPages := 1
	if len(rows) > 0 {
		totalPages = (len(rows) + rowsPerPage - 1) / rowsPerPage
	}

	var pageStreams []string
	for p := 0; p < totalPages; p++ {
		var s strings.Builder
		// Brand header bar
		s.WriteString("0 0.357 0.549 rg\n")
		fmt.Fprintf(&s, "%d %d %d 28 re f\n", marginX, pageH-58, availW)
		s.WriteString("1 1 1 rg\n")
		fmt.Fprintf(&s, "BT /F2 12 Tf %d %d Td (%s) Tj ET\n", marginX+10, pageH-48, pdfEscape(fitted(title, 95)))

		// Subtitle & page number
		s.WriteString("0.25 0.3 0.36 rg\n")
		fmt.Fprintf(&s, "BT /F1 8 Tf %d %d Td (%s  |  Page %d of %d) Tj ET\n",
			marginX, pageH-72, pdfEscape(fitted(subtitle, 150)), p+1, totalPages)

		// Column header strip
		headerY := pageH - 94
		s.WriteString("0.92 0.95 0.98 rg\n")
		fmt.Fprintf(&s, "%d %d %d 16 re f\n", marginX, headerY-4, availW)
		s.WriteString("0.08 0.14 0.22 rg\n")
		for ci, h := range headers {
			x := marginX + starts[ci] + 3
			fmt.Fprintf(&s, "BT /F2 7.5 Tf %d %d Td (%s) Tj ET\n", x, headerY, pdfEscape(fitted(h, room(ci))))
		}

		// Data rows
		start := p * rowsPerPage
		end := min(len(rows), start+rowsPerPage)
		y := headerY - 18
		for ri := start; ri < end; ri++ {
			if (ri-start)%2 == 1 {
				s.WriteString("0.97 0.98 0.99 rg\n")
				fmt.Fprintf(&s, "%d %d %d 13 re f\n", marginX, y-3, availW)
			}
			s.WriteString("0.1 0.14 0.2 rg\n")
			row := rows[ri]
			for ci := 0; ci < colCount && ci < len(row); ci++ {
				x := marginX + starts[ci] + 3
				fmt.Fprintf(&s, "BT /F1 7.5 Tf %d %d Td (%s) Tj ET\n", x, y, pdfEscape(fitted(row[ci], room(ci))))
			}
			y -= 13
		}
		if len(rows) == 0 {
			s.WriteString("0.35 0.4 0.45 rg\n")
			fmt.Fprintf(&s, "BT /F1 9 Tf %d %d Td (No matching records for the selected filters.) Tj ET\n", marginX+4, headerY-24)
		}
		pageStreams = append(pageStreams, s.String())
	}

	// Assemble PDF objects:
	// 1: Catalog, 2: Pages, 3: Helvetica, 4: Helvetica-Bold,
	// then pairs (pageObj, contentObj) for each page.
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")
	offsets := []int{0}
	writeObj := func(id int, body string) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", id, body)
	}

	var kids []string
	for i := range pageStreams {
		kids = append(kids, fmt.Sprintf("%d 0 R", 5+i*2))
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, fmt.Sprintf(`<< /Type /Pages /Kids [%s] /Count %d >>`, strings.Join(kids, " "), len(pageStreams)))
	writeObj(3, `<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>`)
	for i, stream := range pageStreams {
		pageObj := 5 + i*2
		contentObj := pageObj + 1
		writeObj(pageObj, fmt.Sprintf(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %d %d] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>`,
			pageW, pageH, contentObj))
		writeObj(contentObj, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(stream), stream))
	}

	xrefPos := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, off := range offsets[1:] {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), xrefPos)
	return out.Bytes(), nil
}

// fitted is text in the letters the built-in fonts draw, cut to its column.
func fitted(s string, maxLen int) string {
	out := strings.TrimSpace(pdfdoc.Latin(s))
	if len(out) > maxLen && maxLen > 3 {
		return out[:maxLen-3] + "..."
	}
	return out
}

func pdfEscape(s string) string {
	repl := strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`)
	return repl.Replace(s)
}
