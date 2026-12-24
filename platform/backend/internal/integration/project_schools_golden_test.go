//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningmonitor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// The consolidated Project Schools table is the existing one's over project
// work of every kind. Skipped unless EDIFY_PROJECT_SCHOOLS_GOLDEN names a file
// internal/projectmonitoring/testdata/work_golden.py wrote within the last
// half hour.
func TestTheProjectSchoolsTableIsTheExistingOne(t *testing.T) {
	path := os.Getenv("EDIFY_PROJECT_SCHOOLS_GOLDEN")
	if path == "" {
		t.Skip("EDIFY_PROJECT_SCHOOLS_GOLDEN is not set")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Written time.Time                    `json:"written"`
		Rows    map[string][]json.RawMessage `json:"rows"`
		Answers []struct {
			Email string            `json:"email"`
			Query map[string]string `json:"query"`
			Lines [][]string        `json:"lines"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	if time.Since(golden.Written) > 30*time.Minute {
		t.Skipf("the golden was written at %s; write it again", golden.Written)
	}
	ctx := context.Background()
	unfile := func() {
		for _, table := range []string{"activity_schedule_cost_line", "partner_assignment", "activity"} {
			if _, err := admin.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id LIKE 'gpw%%'`, table)); err != nil {
				t.Errorf("clearing %s: %v", table, err)
			}
		}
	}
	unfile()
	t.Cleanup(unfile)
	for _, table := range []string{"activity", "partner_assignment", "activity_schedule_cost_line"} {
		for _, row := range golden.Rows[table] {
			sql := fmt.Sprintf(`INSERT INTO %s SELECT * FROM json_populate_record(NULL::%s, $1::json)`, table, table)
			if _, err := admin.Exec(ctx, sql, string(row)); err != nil {
				t.Fatalf("filing a %s row: %v", table, err)
			}
		}
	}
	export, _ := planningmonitor.CountryTableExportRoute(admin, time.Now)("/country-planning-oversight/table-export/projects")
	for _, answer := range golden.Answers {
		var p auth.Principal
		if err := admin.QueryRow(ctx, `SELECT u.id, COALESCE(s.id, ''), u.active_role FROM "user" u LEFT JOIN staff_profile s ON s.user_id = u.id WHERE u.email = $1`,
			answer.Email).Scan(&p.UserID, &p.StaffProfileID, &p.ActiveRole); err != nil {
			t.Fatal(err)
		}
		query := url.Values{}
		for k, v := range answer.Query {
			query.Set(k, v)
		}
		_, sheets, served, err := export(ctx, p, query)
		if err != nil || !served || len(sheets) != 1 {
			t.Errorf("%s %v: %d sheets, served %v, %v", answer.Email, answer.Query, len(sheets), served, err)
			continue
		}
		got := [][]string{sheets[0].Headers}
		for _, row := range sheets[0].Rows {
			got = append(got, workbook.SafeCSVRow(row))
		}
		if len(got) != len(answer.Lines) {
			t.Errorf("%s %v: %d lines, want %d", answer.Email, answer.Query, len(got), len(answer.Lines))
			continue
		}
		for i, want := range answer.Lines {
			for c := range want {
				if c >= len(got[i]) || got[i][c] != want[c] {
					t.Errorf("%s %v line %d (%s), %s: %q, want %q", answer.Email, answer.Query, i, want[5], answer.Lines[0][c], got[i], want[c])
					break
				}
			}
		}
	}
	t.Logf("%d answers compared", len(golden.Answers))
}
