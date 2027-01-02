package exports

import (
	"archive/zip"
	"bytes"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/aboutfile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

func TestBuildPDFProducesValidMultiPagePDF14(t *testing.T) {
	rows := make([][]string, 45)
	for i := range rows {
		rows[i] = []string{"UG-0001", "Test School (Central)", "Kampala", "core"}
	}
	data, err := BuildPDF("Edify Schools Export", "FY 2027",
		[]string{"School ID", "School Name", "District", "Cohort"}, rows)
	if err != nil {
		t.Fatalf("BuildPDF failed: %v", err)
	}
	s := string(data)
	if !strings.HasPrefix(s, "%PDF-1.4\n") {
		t.Fatalf("missing PDF 1.4 header")
	}
	if !strings.Contains(s, "/Count 2") {
		t.Fatalf("expected 2 pages for 45 rows, got:\n%s", s[:min(len(s), 400)])
	}
	if !strings.HasSuffix(strings.TrimSpace(s), "%%EOF") {
		t.Fatalf("missing %%EOF trailer")
	}
}

func TestEachFormatSaysWhatItIs(t *testing.T) {
	at := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	about := aboutfile.About{Title: "School Directory", Query: url.Values{"fy": {"2027"}, "district": {"Mukono"}},
		By: auth.Principal{Account: auth.Account{Name: "Grace A.", ActiveRole: "CountryDirector"}}, At: at}
	list := table{headers: []string{"School ID", "School"}, rows: [][]workbook.Cell{workbook.Texts("UG-100", "Hope & Joy <Primary>")}}

	csv, err := write("School Directory", FormatCSV, about, list)
	if err != nil || !strings.HasPrefix(string(csv), "School ID,School\r\nUG-100,") {
		t.Fatalf("the CSV must open on its headings: %v\n%s", err, csv)
	}
	for _, want := range []string{"Report,School Directory", "Period,October 2026 to September 2027", "Financial year,FY 2027",
		"Covers,What Grace A. may read as Country Director", "Filter: District,Mukono", "Records in this file,1"} {
		if !strings.Contains(string(csv), want) {
			t.Errorf("the CSV does not say %q:\n%s", want, csv)
		}
	}
	xlsx, err := write("School Directory", FormatXLSX, about, list)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(xlsx), int64(len(xlsx)))
	if err != nil {
		t.Fatalf("the workbook is not a valid archive: %v", err)
	}
	seen := map[string]bool{}
	for _, f := range zr.File {
		seen[f.Name] = true
	}
	for _, want := range []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml", "xl/styles.xml", "xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml"} {
		if !seen[want] {
			t.Errorf("the workbook has no %s", want)
		}
	}
	pdf, err := write("School Directory", FormatPDF, about, list)
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-1.4")) || !strings.Contains(string(pdf), "FY 2027") {
		t.Fatalf("the PDF does not name its year: %v", err)
	}
}

// A workbook of several sheets says how many records each lists: one count
// for the whole would be its first sheet's only.
func TestAWorkbookOfSeveralSheetsCountsEach(t *testing.T) {
	about := aboutfile.About{Title: "Loans", At: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)}
	row := workbook.Texts("a")
	sheets := about.Sheets([]workbook.Sheet{{Title: "Summary", Rows: [][]workbook.Cell{row}}, {Title: "Loans", Rows: [][]workbook.Cell{row, row}}})
	said := map[string]string{}
	for _, line := range sheets[2].Rows {
		if len(line) > 1 {
			said[line[0].String()] = line[1].String()
		}
	}
	if said["Records in Summary"] != "1" || said["Records in Loans"] != "2" || said["Records in this file"] != "" {
		t.Errorf("the description says %v", said)
	}
}

// A list longer than a file holds is cut, and the file says that it is.
func TestAFileThatIsCutSaysSo(t *testing.T) {
	rows := [][]workbook.Cell{workbook.Texts("UG-1"), workbook.Texts("UG-2"), workbook.Texts("UG-3")}
	for most, want := range map[int]bool{2: true, 3: false} {
		got := cutAt(most, table{headers: []string{"School ID"}, rows: rows})
		csv, err := write("Schools", FormatCSV, aboutfile.About{Title: "Schools", At: time.Now(), Cut: got.cut}, got)
		if err != nil || len(got.rows) != most || strings.Contains(string(csv), "Not complete,") != want {
			t.Errorf("%d rows at most: %d rows, %v\n%s", most, len(got.rows), err, csv)
		}
	}
}
