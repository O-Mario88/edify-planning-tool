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
// it and the Director reads who holds it.
func (sel selection) rowActions(ws *workspace, r *row) []*screensv1.PageAction {
	base := Path + "/milestones/" + url.PathEscape(r.id) + "/"
	switch {
	case sel.divides && ws.published && r.method == fieldCascade && !r.needsConfirmation:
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
	case sel.role.Director && ws.published && r.method == fieldCascade && r.state != nil && len(r.state.rows) > 0:
		return []*screensv1.PageAction{desk.Button("Holders", base+"holders", false)}
	case sel.role.Director && !ws.published:
		return []*screensv1.PageAction{desk.Button("Confirm source figure", base+"confirm", r.needsConfirmation)}
	}
	return nil
}

// headerActions are the page's: publishing the master, and staging a file.
func headerActions(sel selection, ws *workspace, fy string) []*screensv1.PageAction {
	out := []*screensv1.PageAction{}
	if sel.publishes && ws != nil && !ws.published && ws.agreed != nil && ws.agreed.Agreed() {
		out = append(out, desk.Button("Publish and lock master", Path+"/publish/"+url.PathEscape(fy), true))
	}
	if sel.role.Import {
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
