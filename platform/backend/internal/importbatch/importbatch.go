// Package importbatch is the two uploads that bring records in from a
// spreadsheet, schools (/schools/upload) and SSA scores (/ssa/upload): the
// file is staged and checked row by row, its preview shows what each row
// would come to, and confirming it writes the rows that passed
// (apps.schools.upload_service, apps.ssa.upload_service and their pages).
//
// The existing upload imports as it stages and leaves its preview for a file
// it could not import. Here every file waits at its preview, so nothing is
// written before the person has seen what will be.
package importbatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	registry "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolimport"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// A batch's states, and its rows'.
const (
	staged    = "staged"
	imported  = "imported"
	cancelled = "cancelled"

	ready     = "ready"
	update    = "update"
	duplicate = "duplicate"
	unmatched = "unmatched"
	blocked   = "blocked"
)

const (
	mostBytes      = 5 << 20
	outsideCountry = "School is outside your country"
	stamp          = "2 Jan 2006, 15:04"
)

// Places puts a school whose place changed into the cluster its sub-county
// brings (internal/schooldesk).
type Places interface {
	Placed(c *desk.Call, id, wasSub string) error
}

// Service draws the uploads' pages.
type Service struct {
	db        schooldirectory.Querier
	now       func() time.Time
	zone      *time.Location
	countries Countries
}

// NewService is the pages over db.
func NewService(db schooldirectory.Querier, now func() time.Time, zone *time.Location, countries Countries) *Service {
	return &Service{db: db, now: now, zone: zone, countries: countries}
}

// Desk keeps what the uploads save.
type Desk struct {
	Files     desk.Files
	Places    Places
	Countries Countries
}

// Routes are the uploads' saves.
func (d *Desk) Routes() []desk.Route { return append(d.schoolRoutes(), d.scoreRoutes()...) }

// batch is one uploaded file.
type batch struct {
	id, file, by, status string
	total                int
	at                   time.Time
}

// Visible narrows batches b to those this person may open, with the query's
// arguments: an Admin every one, Impact Assessment their own and those
// uploaded in their country, anyone else their own
// (ssa_views._visible_batches).
func Visible(ctx context.Context, q schooldirectory.Querier, p auth.Principal, now time.Time, args ...any) (string, []any, error) {
	at := func(n int) string { return "$" + strconv.Itoa(len(args)+n) }
	switch p.ActiveRole {
	case "Admin":
		return "", args, nil
	case "ImpactAssessment":
		scope, err := schooldirectory.ResolveScope(ctx, q, p, now)
		if err != nil {
			return "", nil, err
		}
		if scope.Country == "" && scope.CountryScope {
			return "", args, nil
		}
		return " AND (b.uploaded_by = " + at(1) + " OR b.uploaded_by IN " + registry.UsersIn(at(2)+"::text") + ")", append(args, p.UserID, scope.CountryID), nil
	}
	return " AND b.uploaded_by = " + at(1), append(args, p.UserID), nil
}

// readBatch is a batch this person may open.
func readBatch(ctx context.Context, q schooldirectory.Querier, p auth.Principal, now time.Time, table, id, lock string) (batch, error) {
	where, args, err := Visible(ctx, q, p, now, id)
	if err != nil {
		return batch{}, err
	}
	var b batch
	err = q.QueryRow(ctx, `SELECT b.id, COALESCE(b.file_name, ''), COALESCE(b.uploaded_by, ''), COALESCE(b.status, ''), COALESCE(b.total_rows, 0), b.created_at
 FROM `+table+` b WHERE b.id = $1`+where+lock, args...).Scan(&b.id, &b.file, &b.by, &b.status, &b.total, &b.at)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, pagegate.ErrNotAvailable
	}
	if err != nil {
		return b, fmt.Errorf("importbatch: reading a batch: %w", err)
	}
	return b, nil
}

// waiting is a batch still staged, kept to this save.
func waiting(c *desk.Call, table string) (batch, error) {
	lock := ""
	if c.Tx() != nil {
		lock = " FOR UPDATE OF b"
	}
	b, err := readBatch(c, c.Q, c.Person, c.Now, table, c.Args[0], lock)
	if errors.Is(err, pagegate.ErrNotAvailable) {
		return b, desk.Refuse("This upload was not found.")
	}
	if err != nil {
		return b, err
	}
	if b.status != staged {
		return b, desk.Refuse("This upload is already %s.", b.status)
	}
	return b, nil
}

// counted is how many of a batch's rows stand at each status.
func counted(ctx context.Context, q schooldirectory.Querier, table, id string) (map[string]int, error) {
	rows, err := q.Query(ctx, `SELECT status, count(*) FROM `+table+` WHERE batch_id = $1 GROUP BY status`, id)
	if err != nil {
		return nil, fmt.Errorf("importbatch: counting rows: %w", err)
	}
	out := map[string]int{}
	var status string
	var n int
	_, err = pgx.ForEachRow(rows, []any{&status, &n}, func() error {
		out[status] = n
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("importbatch: counting rows: %w", err)
	}
	return out, nil
}

func (s *Service) about(ctx context.Context, b batch) (string, error) {
	var by string
	err := s.db.QueryRow(ctx, `SELECT COALESCE(name, '') FROM "user" WHERE id = $1`, b.by).Scan(&by)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("importbatch: who uploaded: %w", err)
	}
	file := b.file
	if file == "" {
		file = "Uploaded file"
	}
	if by == "" {
		by = "an unknown user"
	}
	return file + ", uploaded by " + by + " on " + b.at.In(s.zone).Format(stamp) + ".", nil
}

// notes are a row's messages, stored as a list.
func notes(raw []byte) string {
	var list []string
	_ = json.Unmarshal(raw, &list)
	return strings.Join(list, "; ")
}

// listed is a page of a batch's rows at some statuses.
func (s *Service) listed(ctx context.Context, sql, id string, statuses []string, total int, table *screensv1.PageTable, query url.Values, param string,
	draw func(pgx.CollectableRow) (*screensv1.PageRow, error)) (*screensv1.PageBlock, error) {
	shown := tablepager.Paginate(total, pagedraw.Rows, query, param)
	rows, err := s.db.Query(ctx, sql+` WHERE r.batch_id = $1 AND r.status = ANY ($2) ORDER BY r.row_number, r.id OFFSET $3 LIMIT $4`,
		id, statuses, shown.Start, pagedraw.Rows)
	if err != nil {
		return nil, fmt.Errorf("importbatch: reading rows: %w", err)
	}
	if table.Rows, err = pgx.CollectRows(rows, draw); err != nil {
		return nil, fmt.Errorf("importbatch: reading rows: %w", err)
	}
	table.Pager = shown.Pager
	return pagedraw.Block(table), nil
}

// tabbed says which tab of a preview is open, and draws them all.
func tabbed(query url.Values, tabs [][2]string, counts map[string]int) (string, []*screensv1.PageTab) {
	open := tabs[0][0]
	for _, t := range tabs {
		if query.Get("tab") == t[0] {
			open = t[0]
		}
	}
	out := make([]*screensv1.PageTab, 0, len(tabs))
	for _, t := range tabs {
		out = append(out, &screensv1.PageTab{Key: t[0], Label: t[1] + " (" + strconv.Itoa(counts[t[0]]) + ")", Active: t[0] == open})
	}
	return open, out
}

// ── The file ────────────────────────────────────────────────────────────────

// sheet is a file's rows with the column each field is read from.
type sheet struct {
	name    string
	columns map[string]int
	heads   []string
	rows    []sourceRow
}

type sourceRow struct {
	line  int
	cells []string
}

func (s sheet) cell(r sourceRow, field string) string {
	at, ok := s.columns[field]
	if !ok || at >= len(r.cells) {
		return ""
	}
	return strings.TrimSpace(r.cells[at])
}

var spaced = regexp.MustCompile(`[\s_\-]+`)

// Heading is upload_mapping.normalize_header.
func Heading(raw string) string {
	h := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "\uFEFF", "")))
	return strings.TrimSpace(spaced.ReplaceAllString(strings.ReplaceAll(h, "&", " and "), " "))
}

// File is a spreadsheet a form sent.
type File struct {
	Name    string
	Body    []byte
	Records [][]string
}

// Read takes the staged file a form's field names, and its records. The
// staged copy goes once the save is kept.
func Read(c *desk.Call, files desk.Files, field, choose string) (File, error) {
	fail := func(err error) (File, error) { return File{}, err }
	sent := c.Values.Text(field)
	if sent == "" {
		return fail(desk.Refuse("%s", choose))
	}
	file, err := evidence.Take(c, c.Tx(), sent, c.Person.UserID, c.Now)
	var gone *evidence.Refusal
	if errors.As(err, &gone) {
		return fail(desk.Refuse("%s", gone.Message))
	}
	if err != nil {
		return fail(err)
	}
	body, err := files.Get(c, evidence.Namespace, file.Stored)
	if err != nil {
		return fail(err)
	}
	c.AfterCommit(func(ctx context.Context) {
		if err := files.Delete(ctx, evidence.Namespace, file.Stored); err != nil {
			c.Logger().WarnContext(ctx, "the staged copy of a file was not removed", "error", err.Error())
		}
	})
	switch ext := strings.ToLower(path.Ext(file.Name)); {
	case len(body) > mostBytes:
		return fail(desk.Refuse("The file is larger than 5 MB. Split it and upload each part."))
	case !desk.Among(ext, ".csv", ".xlsx", ".xlsm"):
		return fail(desk.Refuse("Upload a CSV or XLSX file."))
	}
	records, err := schoolimport.Records(file.Name, body)
	var wrong schoolimport.ErrFile
	if errors.As(err, &wrong) {
		return fail(desk.Refuse("%s Check it opens in a spreadsheet application and is not password-protected.", wrong.Error()))
	}
	return File{Name: file.Name, Body: body, Records: records}, err
}

// taken reads the file a form sent. Blank rows are dropped and counted.
func (d *Desk) taken(c *desk.Call, field string, heads map[string]string) (sheet, int, error) {
	file, err := Read(c, d.Files, field, "Choose a CSV or XLSX file to upload.")
	if err != nil {
		return sheet{}, 0, err
	}
	out, blank := sheetOf(clip(file.Name, 255), file.Records, heads)
	if len(out.heads) == 0 {
		return sheet{}, 0, desk.Refuse("The uploaded file is empty: no header row was found.")
	}
	return out, blank, nil
}

// sheetOf reads the columns by their headings, the first that names a field
// winning.
func sheetOf(name string, records [][]string, heads map[string]string) (sheet, int) {
	out, blank := sheet{name: name, columns: map[string]int{}}, 0
	for i, record := range records {
		if i == 0 {
			for at, h := range record {
				h = strings.TrimSpace(strings.ReplaceAll(h, "\uFEFF", ""))
				if h == "" {
					continue
				}
				out.heads = append(out.heads, h)
				if field, ok := heads[Heading(h)]; ok {
					if _, taken := out.columns[field]; !taken {
						out.columns[field] = at
					}
				}
			}
			continue
		}
		if strings.TrimSpace(strings.Join(record, "")) == "" {
			if len(record) > 0 {
				blank++
			}
			continue
		}
		out.rows = append(out.rows, sourceRow{line: i + 1, cells: record})
	}
	return out, blank
}

var dayForms = []string{time.DateOnly, time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999", "2/1/2006", "1/2/2006",
	"2-1-2006", "2006/1/2", "2 Jan 2006", "2 January 2006"}

// Day reads a date cell: ISO, the common spreadsheet forms (day first), or
// the day number a spreadsheet keeps a real date as.
func Day(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if n, err := strconv.ParseFloat(raw, 64); err == nil {
		// 1954 to 2119: a year or a small number is not a date.
		if n < 20000 || n > 80000 {
			return time.Time{}, false
		}
		return time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(n)), true
	}
	for _, form := range dayForms {
		if t, err := time.Parse(form, raw); err == nil {
			return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), true
		}
	}
	return time.Time{}, false
}

func clip(s string, most int) string {
	if utf8.RuneCountInString(s) <= most {
		return s
	}
	return string([]rune(s)[:most])
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func key(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// texts are values as JSON, for a set the database reads at once.
func texts[T any](list []T) ([]string, error) {
	out := make([]string, len(list))
	for i, v := range list {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		out[i] = string(raw)
	}
	return out, nil
}

// history is the file's line in the upload history (UploadBatch), under the
// batch's own id, and what each of its rows came to.
type history struct {
	kind                                       string
	created, updated, skipped, failed, repeats int
	total                                      int
}

type historyRow struct {
	Line   int    `json:"line"`
	School string `json:"school"`
	Status string `json:"status"`
	Error  string `json:"error"`
	Raw    any    `json:"raw"`
}

func keepHistory(c *desk.Call, id, file string, h history, list []historyRow, ids []string) error {
	if _, err := c.Exec(`INSERT INTO upload_batch (id, created_at, updated_at, source, upload_type, file_name, original_file_name, uploaded_by, status,
  total_rows, created_rows, updated_rows, skipped_rows, failed_rows, duplicate_rows, row_count, accepted_count, flagged_count, error_summary)
 VALUES ($1, $2, $2, 'csv_upload', $3, $4, $4, $5, 'uploaded', $6, $7, $8, $9, $10, $11, 0, 0, 0, '')`,
		id, c.Now, h.kind, file, c.Person.UserID, h.total, h.created, h.updated, h.skipped, h.failed, h.repeats); err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}
	rows, err := texts(list)
	if err != nil {
		return err
	}
	_, err = c.Exec(`INSERT INTO upload_batch_row_result (id, created_at, updated_at, upload_batch_id, row_number, school_id, status, error_message, raw_data_json)
 SELECT x.id, $1, $1, $2, (x.r::jsonb->>'line')::int, x.r::jsonb->>'school', x.r::jsonb->>'status', x.r::jsonb->>'error', x.r::jsonb->'raw'
 FROM unnest($3::text[], $4::text[]) AS x (id, r)`, c.Now, id, ids, rows)
	return err
}

// close ends a batch and its history line.
func (b batch) close(c *desk.Call, table, status, inHistory, summary string) error {
	ends := `UPDATE school_import_batch SET status = $2, updated_at = $3 WHERE id = $1`
	if table == scoreLot {
		ends = `UPDATE ssa_import_batch SET status = $2, updated_at = $3 WHERE id = $1`
	}
	if _, err := c.Exec(ends, b.id, status, c.Now); err != nil {
		return err
	}
	_, err := c.Exec(`UPDATE upload_batch SET status = $2, error_summary = $3, updated_at = $4 WHERE id = $1`, b.id, inHistory, summary, c.Now)
	return err
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}
