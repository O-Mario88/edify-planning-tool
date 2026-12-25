//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectanalytics"
)

// projectAnalyticsTables is the order the golden's rows are filed in.
var projectAnalyticsTables = []string{
	"activity", "activity_schedule_cost_line", "ssa_record", "ssa_score", "activity_intervention_mapping",
}

type projectAnalyticsAnswer struct {
	Email       string            `json:"email"`
	Query       map[string]string `json:"query"`
	HasProjects bool              `json:"has_projects"`
	Kpis        [][]string        `json:"kpis"`
	Districts   []string          `json:"districts"`
	Partners    []string          `json:"partner_options"`
	PartnerRows [][]string        `json:"partners"`
	Matrix      [][]string        `json:"matrix"`
	Adoption    [][]string        `json:"adoption"`
	Classes     [][]string        `json:"classes"`
	Trend       [][]string        `json:"trend"`
	SSA         [][]string        `json:"interventions"`
	Best        [][]string        `json:"best_projects"`
	Review      [][]string        `json:"under_review"`
	Watch       [][]string        `json:"watchlist"`
	Insights    [][]string        `json:"insights"`
	Verdicts    [][]string        `json:"verdicts"`
	Reach       []string          `json:"reach"`
	Quality     []string          `json:"quality"`
	Files       map[string][]any  `json:"files"`
}

// The Special Project Analytics page and its files carry the figures
// apps.projects.impact_service.get_analytics computes, for each reader and
// filter, over project work and earlier SSA the seed lacks. Skipped unless
// EDIFY_PROJECT_ANALYTICS_GOLDEN names a file
// internal/projectanalytics/testdata/golden.py wrote.
func TestProjectAnalyticsMatchesTheExistingFigures(t *testing.T) {
	path := os.Getenv("EDIFY_PROJECT_ANALYTICS_GOLDEN")
	if path == "" {
		t.Skip("EDIFY_PROJECT_ANALYTICS_GOLDEN is not set")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Rows    map[string][]json.RawMessage `json:"rows"`
		Answers []projectAnalyticsAnswer     `json:"answers"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	unfile := func() {
		for i := len(projectAnalyticsTables) - 1; i >= 0; i-- {
			if _, err := admin.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id LIKE 'gpa%%'`, projectAnalyticsTables[i])); err != nil {
				t.Errorf("clearing %s: %v", projectAnalyticsTables[i], err)
			}
		}
	}
	unfile()
	t.Cleanup(unfile)
	for _, table := range projectAnalyticsTables {
		for _, row := range golden.Rows[table] {
			sql := fmt.Sprintf(`INSERT INTO %s SELECT * FROM json_populate_record(NULL::%s, $1::json)`, table, table)
			if _, err := admin.Exec(ctx, sql, string(row)); err != nil {
				t.Fatalf("filing a %s row: %v", table, err)
			}
		}
	}
	if len(golden.Answers) == 0 {
		t.Fatal("the golden asks nothing")
	}
	svc := projectanalytics.NewService(gateway, time.Now)
	for _, want := range golden.Answers {
		t.Run(fmt.Sprintf("%s %v", want.Email, want.Query), func(t *testing.T) {
			p := snoozer(t, want.Email)
			query := url.Values{}
			for k, v := range want.Query {
				query.Set(k, v)
			}
			page, served, err := svc.Build(ctx, p, projectanalytics.PagePath, query)
			if err != nil || !served {
				t.Fatalf("served %v: %v", served, err)
			}
			got := readProjectAnalytics(page)
			got.Email, got.Query, got.Files = want.Email, want.Query, want.Files
			if !want.HasProjects {
				if got.HasProjects {
					t.Fatal("the page shows projects the reader does not have")
				}
				return
			}
			if len(want.Matrix) == 0 {
				if len(got.Matrix) != 0 {
					t.Fatalf("the page shows projects the filter leaves out: %v", got.Matrix)
				}
				return
			}
			a, b := reflect.ValueOf(got), reflect.ValueOf(want)
			for i := range a.NumField() {
				if !reflect.DeepEqual(a.Field(i).Interface(), b.Field(i).Interface()) {
					t.Errorf("%s:\n got %v\nwant %v", a.Type().Field(i).Name, a.Field(i).Interface(), b.Field(i).Interface())
				}
			}
			for kind, file := range want.Files {
				query.Set("export", kind)
				_, body, handled, err := svc.Export(ctx, p, query)
				if !handled {
					t.Fatalf("the %s file is not written", kind)
				}
				if (err == nil) != (file[0] == float64(200)) {
					t.Errorf("the %s file: %v, want status %v", kind, err, file[0])
				}
				if string(body) != file[1] {
					t.Errorf("the %s file:\n got %q\nwant %q", kind, body, file[1])
				}
			}
		})
	}
}

// A role Project pages are not for is refused, not shown an empty page.
func TestProjectAnalyticsIsRefusedToOtherRoles(t *testing.T) {
	svc := projectanalytics.NewService(gateway, time.Now)
	for _, email := range []string{"accountant@edify.org", "partner@edify.org", "hr@edify.org"} {
		p := snoozer(t, email)
		if _, served, err := svc.Build(context.Background(), p, projectanalytics.PagePath, nil); !served || !errors.Is(err, pagegate.ErrNotAvailable) {
			t.Errorf("%s: served %v, %v", email, served, err)
		}
		if _, _, _, err := svc.Export(context.Background(), p, url.Values{"export": {"csv"}}); !errors.Is(err, pagegate.ErrNotAvailable) {
			t.Errorf("%s: the file: %v", email, err)
		}
	}
}

// readProjectAnalytics is the page's figures, as the golden lists them.
func readProjectAnalytics(page *screensv1.GetPageResponse) projectAnalyticsAnswer {
	out := projectAnalyticsAnswer{HasProjects: true, Districts: []string{}, Partners: []string{}, PartnerRows: [][]string{}, SSA: [][]string{},
		Matrix: [][]string{}, Adoption: [][]string{}, Best: [][]string{}, Review: [][]string{}, Watch: [][]string{}}
	cells := func(t *screensv1.PageTable, from int) [][]string {
		rows := [][]string{}
		for _, r := range t.GetRows() {
			row := []string{}
			for _, c := range r.GetCells()[from:] {
				row = append(row, c.GetText())
			}
			rows = append(rows, row)
		}
		return rows
	}
	dataRows := func(p *screensv1.PagePanel) []*screensv1.PageDataRow {
		for _, i := range p.GetItems() {
			if i.GetRows() != nil {
				return i.GetRows().GetRows()
			}
		}
		return nil
	}
	for _, b := range page.GetBlocks() {
		if s := b.GetStrip(); s != nil {
			for _, m := range s.GetMetrics() {
				out.Kpis = append(out.Kpis, []string{m.GetLabel(), m.GetValue(), m.GetHelper()})
			}
		}
		for _, f := range b.GetFilters().GetFilters() {
			for _, o := range f.GetOptions()[1:] {
				switch f.GetName() {
				case "district":
					out.Districts = append(out.Districts, o.GetLabel())
				case "partner":
					out.Partners = append(out.Partners, o.GetLabel())
				}
			}
		}
		if c := b.GetChart(); c != nil {
			for i, name := range c.GetCategories() {
				out.Trend = append(out.Trend, []string{name, fmt.Sprint(int(c.GetSeries()[0].GetValues()[i]))})
			}
		}
		if t := b.GetTable(); t != nil {
			switch t.GetTitle() {
			case "Partner Performance by Project":
				out.PartnerRows = cells(t, 0)
				slices.SortFunc(out.PartnerRows, slices.Compare)
			case "Project Impact Matrix":
				out.Matrix = cells(t, 0)
			case "School Delivery & Evidence Adoption":
				out.Adoption = cells(t, 1)
			}
		}
		if l := b.GetList(); l != nil {
			rows := [][]string{}
			for _, i := range l.GetItems() {
				last := i.GetLines()[len(i.GetLines())-1]
				rows = append(rows, []string{i.GetTitle(), strings.TrimPrefix(last, "Impact score ")})
			}
			switch l.GetTitle() {
			case "Best Performing Projects":
				out.Best = rows
			case "Projects Under Review":
				out.Review = rows
			case "Negative Impact Watchlist":
				out.Watch = rows
			default:
				out.Insights = rows
			}
		}
		if p := b.GetPanel(); p != nil {
			for _, r := range dataRows(p) {
				switch p.GetTitle() {
				case "Impact Classification":
					out.Classes = append(out.Classes, []string{r.GetLabel(), r.GetValue(), r.GetMeta()})
				case "Annual SSA Performance":
					_, name, _ := strings.Cut(r.GetLabel(), " · ")
					out.SSA = append(out.SSA, []string{name, r.GetMeta(), r.GetValue()})
				case "Recommendations":
					out.Verdicts = append(out.Verdicts, []string{r.GetLabel(), r.GetValue()})
				case "Verified Reach":
					out.Reach = append(out.Reach, r.GetValue())
				case "Impact Verification Readiness":
					out.Quality = append(out.Quality, r.GetValue())
				}
			}
			if p.GetTitle() == "No special projects are assigned to your role" {
				out.HasProjects = false
			}
		}
	}
	slices.SortFunc(out.SSA, slices.Compare)
	return out
}
