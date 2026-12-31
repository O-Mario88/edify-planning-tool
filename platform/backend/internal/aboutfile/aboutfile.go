// Package aboutfile writes what a downloaded file says about itself: the
// report's title, its period and financial year, the country, whose view of
// the records it is, the choices it was made with, when, by whom, and its
// totals. A file is read long after the page it came from is closed, and by
// people who never saw the page.
//
// A workbook carries it as its last sheet and a CSV as its last lines, so
// the first row of either stays its column headings: people sort, filter and
// load these files, and the headings are where they were.
package aboutfile

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// SheetTitle is the workbook sheet's name.
const SheetTitle = "About this file"

// About is one file's own description.
type About struct {
	Title string
	// Query is the page's query the file was made with.
	Query url.Values
	By    auth.Principal
	At    time.Time
	// Cut is whether there were more records than one file holds.
	Cut bool
}

// unread are the query keys that say how the file is written, not what is in it.
var unread = []string{"export", "format", "page", "per_page", "target", "download", "view"}

// period are the keys the period lines are written from.
var period = []string{"fy", "month", "quarter"}

// labels are the choices whose key does not read as words.
var labels = map[string]string{"q": "Search", "pl": "Program Lead", "ssa": "SSA", "ia": "Impact Assessment", "ids": "Ticked records", "item": "Record"}

func label(key string) string {
	if l, ok := labels[key]; ok {
		return l
	}
	words := strings.TrimSuffix(strings.ReplaceAll(strings.ReplaceAll(key, "_", " "), "-", " "), " id")
	if words == "" {
		return key
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

func (a About) get(key string) string { return strings.TrimSpace(a.Query.Get(key)) }

// year is the financial year asked for, else the one running when the file
// was made, which is what a page with no year chosen shows.
func (a About) year() (int, bool) {
	fy := strings.TrimPrefix(strings.ToUpper(a.get("fy")), "FY")
	if n, err := strconv.Atoi(strings.TrimSpace(fy)); err == nil && n > 2000 && n < 2200 {
		return n, true
	}
	n, err := strconv.Atoi(schooldirectory.OperationalFY(a.At))
	return n, err == nil && fy == ""
}

// MonthName is a calendar month of a financial year with the calendar year
// it falls in: December of FY 2027 is December 2026.
func MonthName(fy string, month int) string {
	year, err := strconv.Atoi(fy)
	if err != nil || month < 1 || month > 12 {
		return ""
	}
	if month >= int(time.October) {
		year--
	}
	return time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC).Format("January 2006")
}

func (a About) period(fy int) string {
	if month, err := strconv.Atoi(a.get("month")); err == nil {
		if name := MonthName(strconv.Itoa(fy), month); name != "" {
			return name
		}
	}
	whole := "October " + strconv.Itoa(fy-1) + " to September " + strconv.Itoa(fy)
	if q := strings.TrimPrefix(strings.ToUpper(a.get("quarter")), "Q"); len(q) == 1 && q >= "1" && q <= "4" {
		first := time.Date(fy-1, time.October, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 3*(int(q[0]-'1')), 0)
		return first.Format("January 2006") + " to " + first.AddDate(0, 2, 0).Format("January 2006") + " (quarter " + q + ")"
	}
	return whole
}

// country is the country whose records the reader works in.
func (a About) country() string {
	switch {
	case homecountry.Set():
		return homecountry.Name
	case a.By.Country != nil && a.By.Country.Name != "":
		return a.By.Country.Name
	}
	return "Every country the reader works in"
}

// Lines are the description's rows, each a label and its value. totals are
// added after how many records the file lists.
func (a About) Lines(records int, totals [][]workbook.Cell) [][]workbook.Cell {
	out := [][]workbook.Cell{workbook.Texts(SheetTitle), workbook.Texts("Report", a.Title)}
	if fy, ok := a.year(); ok {
		out = append(out, workbook.Texts("Period", a.period(fy)), workbook.Texts("Financial year", "FY "+strconv.Itoa(fy)))
	} else {
		out = append(out, workbook.Texts("Financial year", a.get("fy")))
	}
	role := a.By.ActiveRole
	if a.By.InActingAppointment {
		role += " (acting)"
	}
	out = append(out, workbook.Texts("Country", a.country()),
		workbook.Texts("Covers", "What "+a.By.Name+" may read as "+spaced(role)))
	keys := make([]string, 0, len(a.Query))
	for key := range a.Query {
		if !slices.Contains(unread, key) && !slices.Contains(period, key) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		values := []string{}
		for _, v := range a.Query[key] {
			if v = strings.TrimSpace(v); v != "" {
				values = append(values, v)
			}
		}
		if len(values) > 3 {
			values = []string{strconv.Itoa(len(values)) + " chosen"}
		}
		if len(values) > 0 {
			out = append(out, workbook.Texts("Filter: "+label(key), strings.Join(values, ", ")))
		}
	}
	out = append(out, workbook.Texts("Downloaded", a.At.In(homecountry.Zone()).Format("2 January 2006, 15:04")+" ("+homecountry.ClockName()+" time)"))
	if records != unknown {
		out = append(out, append(workbook.Texts("Records in this file"), workbook.Int(int64(records))))
	}
	if a.Cut {
		out = append(out, workbook.Texts("Not complete", "There are more records than one file holds. Choose a year or a smaller area to get the rest."))
	}
	return append(out, totals...)
}

// Line is the description in one line, for a page that has room for no more.
func (a About) Line(records int) string {
	parts := []string{}
	for _, row := range a.Lines(records, nil)[2:] {
		name, value := row[0].String(), row[1].String()
		switch name {
		case "Period", "Financial year", "Country":
			parts = append(parts, value)
		case "Records in this file":
			parts = append(parts, value+" records")
		default:
			parts = append(parts, name+": "+value)
		}
	}
	return strings.Join(parts, " | ")
}

// spaced writes a role's key as words: CountryDirector, "Country Director".
func spaced(role string) string {
	var b strings.Builder
	for i, r := range role {
		if i > 0 && r >= 'A' && r <= 'Z' {
			if before := role[i-1]; before >= 'a' && before <= 'z' {
				b.WriteByte(' ')
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Sheets is a workbook with its description as the last sheet. A workbook of
// several sheets says how many records each one lists.
func (a About) Sheets(sheets []workbook.Sheet) []workbook.Sheet {
	if len(sheets) == 0 {
		return sheets
	}
	records, counts := len(sheets[0].Rows), [][]workbook.Cell{}
	if len(sheets) > 1 {
		records = unknown
		for _, sheet := range sheets {
			counts = append(counts, append(workbook.Texts("Records in "+sheet.Title), workbook.Int(int64(len(sheet.Rows)))))
		}
	}
	return append(slices.Clone(sheets), workbook.Sheet{Title: SheetTitle, Rows: a.Lines(records, append(counts, totalsOf(sheets[0])...)),
		Widths: []float64{34, 70}, NoFilter: true, NoFreeze: true, RowStyles: map[int]string{1: workbook.RowTitle}})
}

// CSV is a CSV file with its description after its last row, a blank line
// between. records is how many it lists.
func (a About) CSV(body []byte, records int, totals [][]workbook.Cell) ([]byte, error) {
	tail, err := workbook.CSV(append([][]workbook.Cell{{}}, a.Lines(records, totals)...)...)
	if err != nil {
		return nil, err
	}
	out := slices.Clone(body)
	if n := len(out); n > 0 && out[n-1] != '\n' {
		out = append(out, '\r', '\n')
	}
	return append(out, tail...), nil
}

// Whole is a CSV a page wrote itself with its description after it. Its rows
// are counted and its money added up only when it is one plain table; a file
// of several parts, such as a payment voucher, says its own totals.
func (a About) Whole(body []byte) ([]byte, error) {
	reader := csv.NewReader(bytes.NewReader(body))
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("aboutfile: reading the file to describe it: %w", err)
	}
	if len(rows) == 0 {
		return a.CSV(body, 0, nil)
	}
	sheet := workbook.Sheet{Headers: rows[0]}
	for _, row := range rows[1:] {
		if len(row) != len(rows[0]) {
			return a.CSV(body, unknown, nil)
		}
		line := make([]workbook.Cell, len(row))
		for i, v := range row {
			line[i] = workbook.Text(v)
			if n, err := strconv.ParseFloat(v, 64); err == nil {
				line[i] = workbook.Number(n)
			}
		}
		sheet.Rows = append(sheet.Rows, line)
	}
	return a.CSV(body, len(sheet.Rows), totalsOf(sheet))
}

// unknown is the number of records of a file that is not one plain table.
const unknown = -1

// SheetCSV is the workbook's first sheet as a CSV with its description.
func (a About) SheetCSV(sheets []workbook.Sheet) ([]byte, error) {
	body, err := workbook.FirstSheetCSV(sheets)
	if err != nil || len(sheets) == 0 {
		return body, err
	}
	return a.CSV(body, len(sheets[0].Rows), totalsOf(sheets[0]))
}

// totalsOf adds up the money columns of a sheet that does not add them up
// itself: a column whose heading names its currency in brackets and is an
// amount, not a rate.
func totalsOf(sheet workbook.Sheet) [][]workbook.Cell {
	if len(sheet.RowStyles) > 0 {
		return nil // A ledger writes its own totals.
	}
	out := [][]workbook.Cell{}
	for _, row := range sheet.Rows {
		if len(row) > 0 && strings.HasPrefix(strings.ToLower(strings.TrimSpace(row[0].String())), "total") {
			return nil
		}
	}
	for c, heading := range sheet.Headers {
		h := strings.ToLower(heading)
		if !strings.HasSuffix(h, "("+strings.ToLower(homecountry.Currency)+")") && !strings.HasSuffix(h, "(usd)") ||
			strings.Contains(h, "unit") || strings.Contains(h, "average") || strings.Contains(h, "rate") || strings.Contains(h, "per ") {
			continue
		}
		sum, any := 0.0, false
		for _, row := range sheet.Rows {
			if c < len(row) {
				if n, ok := row[c].NumberValue(); ok {
					sum, any = sum+n, true
				}
			}
		}
		if any {
			cell := workbook.Number(sum)
			if sum == float64(int64(sum)) {
				cell = workbook.Int(int64(sum))
			}
			out = append(out, append(workbook.Texts("Total: "+heading), cell))
		}
	}
	return out
}
