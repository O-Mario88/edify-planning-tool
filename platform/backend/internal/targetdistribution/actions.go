package targetdistribution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

// The page's own controls (internal/targetdesk saves them), drawn only when
// no other application keeps the page.

// rowActions are the milestone's button: the Director confirms its source
// figure until the master is published, then Impact Assessment distributes
// it.
func (sel selection) rowActions(ws *workspace, r *row) []*screensv1.PageAction {
	base := Path + "/milestones/" + url.PathEscape(r.id) + "/"
	switch {
	case sel.role.Distributor && ws.published && r.method == fieldCascade && !r.needsConfirmation:
		label := "Distribute"
		switch r.status {
		case "Distributed":
			label = "Review"
		case "Ready to approve":
			label = "Approve"
		case "Balance open":
			label = "Continue"
		}
		return []*screensv1.PageAction{desk.Button(label, base+"distribute", r.status != "Distributed")}
	case sel.role.Director && !ws.published:
		return []*screensv1.PageAction{desk.Button("Confirm source figure", base+"confirm", r.needsConfirmation)}
	}
	return nil
}

// headerActions are the page's: publishing the master, and staging a file.
func headerActions(role door, ws *workspace, fy string) []*screensv1.PageAction {
	out := []*screensv1.PageAction{}
	if role.Director && ws != nil && !ws.published {
		out = append(out, desk.Button("Publish and lock master", Path+"/publish/"+url.PathEscape(fy), true))
	}
	if role.Import {
		out = append(out, desk.Button("Import country priorities", Path+"/import?fy="+url.QueryEscape(fy), false))
	}
	return out
}

var (
	batchWords = map[string]string{"validated": "Validated", "needs_correction": "Needs correction", "committed": "Committed", "rejected": "Rejected"}
	rowWords   = map[string][2]string{"ready": {"Ready", "success"}, "review": {"Review required", "warning"}, "blocked": {"Blocked", "danger"}, "imported": {"Imported", "success"}}
)

// previewLimit is how many staged rows the page shows.
const previewLimit = 200

// stagedImport is partials/hr/priority_import.html's body: the staged file
// asked for, with its checked rows, else the most recent one's link.
func (s *Service) stagedImport(ctx context.Context, fy, asked string) ([]*screensv1.PageBlock, error) {
	links := []*screensv1.PageLink{{Text: "Download template", Href: Path + "/import/template"}}
	var id, name, status string
	var total, valid, invalid int
	err := s.db.QueryRow(ctx, `SELECT id, original_file_name, status, total_rows, valid_rows, invalid_rows FROM hr_priority_import_batch
 WHERE fy = $1 AND country_id = $2 AND ($3 = '' OR id = $3) ORDER BY created_at DESC LIMIT 1`, fy, country, asked).
		Scan(&id, &name, &status, &total, &valid, &invalid)
	intro := text("Impact Assessment stages and validates; the Country Director still confirms and publishes.")
	if errors.Is(err, pgx.ErrNoRows) {
		return []*screensv1.PageBlock{panel("Import country priorities", intro, linksItem(links...))}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("targetdistribution: reading the staged import: %w", err)
	}
	word := batchWords[status]
	if word == "" {
		word = status
	}
	if asked == "" {
		links = append(links, &screensv1.PageLink{Text: "Most recent: " + name + " · " + word, Href: Path + "?" + url.Values{"fy": {fy}, "import": {id}}.Encode()})
		return []*screensv1.PageBlock{panel("Import country priorities", intro, linksItem(links...))}, nil
	}
	t := &screensv1.PageTable{Title: name, Subtitle: fmt.Sprintf("%d rows · %d valid · %d blocked · status %s", total, valid, invalid, word)}
	for _, c := range []string{"Row", "Priority", "Milestone", "Target", "Method", "Validation"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: c})
	}
	rows, err := s.db.Query(ctx, `SELECT row_number, priority_code, priority_title, milestone_code, milestone_title, trim_scale(target_value)::text, target_unit,
  allocation_method, status, validation_errors FROM hr_priority_import_row WHERE batch_id = $1 ORDER BY row_number LIMIT $2`, id, previewLimit)
	if err != nil {
		return nil, fmt.Errorf("targetdistribution: reading the staged rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var line int
		var pCode, pTitle, mCode, mTitle, unit, method, state string
		var target *string
		var raw []byte
		if err := rows.Scan(&line, &pCode, &pTitle, &mCode, &mTitle, &target, &unit, &method, &state, &raw); err != nil {
			return nil, fmt.Errorf("targetdistribution: reading a staged row: %w", err)
		}
		var wrong []string
		_ = json.Unmarshal(raw, &wrong)
		figure := "—"
		if target != nil {
			figure = *target
		}
		said := rowWords[state]
		if said[0] == "" {
			said[0] = state
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: strconv.Itoa(line)}, {Text: pCode + " · " + pTitle}, {Text: mCode + " · " + mTitle, Strong: true},
			{Text: strings.TrimSpace(figure + " " + unit)}, {Text: method}, {Text: strings.Join(append([]string{said[0]}, wrong...), ". "), Tone: said[1]}}})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("targetdistribution: reading the staged rows: %w", err)
	}
	if total > previewLimit {
		t.Footnote = fmt.Sprintf("Showing the first %d of %d rows.", previewLimit, total)
	}
	out := []*screensv1.PageBlock{panel("Import country priorities", intro, linksItem(links...))}
	if status == "validated" {
		commit := &screensv1.PageTable{Title: "Ready to commit", Columns: []*screensv1.PageColumn{{Label: "File"}, {Label: ""}}}
		row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: name, Strong: true}}}
		desk.Act(row, desk.Button("Commit draft master", Path+"/import/"+url.PathEscape(id)+"/commit", true))
		commit.Rows = append(commit.Rows, row)
		out = append(out, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: commit}})
	}
	return append(out, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}), nil
}

// memberSpreads are the officers' own shares still waiting for their
// quarterly spread to be approved.
func (s *Service) memberSpreads(ctx context.Context, lead, fy string) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT a.id, COALESCE(m.title, 'Milestone'), COALESCE(u.name, ''), COALESCE(trim_scale(a.allocated_target)::text, '0'), COALESCE(m.target_unit, ''),
  COALESCE(a.quarter_status, '') FROM hr_milestone_allocation a JOIN hr_milestone_allocation t ON t.id = a.parent_id
 JOIN hr_priority_milestone m ON m.id = a.milestone_id JOIN hr_strategic_priority sp ON sp.id = m.priority_id
 LEFT JOIN staff_profile s ON s.id = a.employee_id LEFT JOIN "user" u ON u.id = s.user_id
 WHERE sp.fy = $1 AND a.allocated_to_type = 'employee' AND a.status = 'approved' AND t.team_id = $2
 ORDER BY sp.sequence, m.source_order, u.name`, fy, lead)
	if err != nil {
		return nil, fmt.Errorf("targetdistribution: reading the officers' shares: %w", err)
	}
	defer rows.Close()
	t := &screensv1.PageTable{Title: "Officer allocations"}
	for _, c := range []string{"Milestone", "Officer", "Annual target", "Quarterly spread"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: c})
	}
	for rows.Next() {
		var id, title, name, target, unit, spread string
		if err := rows.Scan(&id, &title, &name, &target, &unit, &spread); err != nil {
			return nil, fmt.Errorf("targetdistribution: reading an officer's share: %w", err)
		}
		row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: title}, {Text: name, Strong: true}, {Text: strings.TrimSpace(target + " " + unit)}}}
		if spread == "approved" {
			row.Cells = append(row.Cells, &screensv1.PageCell{Text: "Approved", Tone: "success"})
			desk.Act(row)
		} else {
			row.Cells = append(row.Cells, &screensv1.PageCell{Text: "Awaiting approval", Tone: "warning"})
			desk.Act(row, desk.Button("Approve spread", TeamPath+"/"+url.PathEscape(id)+"/quarters", true))
		}
		t.Rows = append(t.Rows, row)
	}
	if err := rows.Err(); err != nil || len(t.Rows) == 0 {
		return nil, err
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}, nil
}
