package bulkcompletion

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	registry "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// mostExported is the activities one export lists.
const mostExported = 20000

const dayFormat = "d mmm yyyy"

// filters narrow the planned work an export lists.
type filters struct {
	staff, lead, district, activity string
	completed                       bool
}

func readFilters(q url.Values, k *kind) filters {
	text := func(name string) string { return clip(strings.TrimSpace(q.Get(name)), 30) }
	f := filters{staff: text("staff"), lead: text("lead"), district: text("district"), completed: q.Get("completed") == "1"}
	if t := strings.TrimSpace(q.Get("type")); slices.Contains(k.types, t) {
		f.activity = t
	}
	return f
}

func (f filters) add(q url.Values) url.Values {
	for name, value := range map[string]string{"staff": f.staff, "lead": f.lead, "district": f.district, "type": f.activity} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if f.completed {
		q.Set("completed", "1")
	}
	return q
}

const (
	workFrom = ` FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id`
	doneSQL  = `(a.status = ANY ($5) OR a.status = ANY ($6) AND NOT (a.delivery_type IS NOT DISTINCT FROM 'partner' AND a.status = 'awaiting_ia_verification')
  OR a.ia_verification_status IS NOT DISTINCT FROM 'confirmed')`
	openSQL = `(CASE WHEN a.delivery_type = 'partner' THEN a.status = 'awaiting_ia_verification' ELSE a.status = ANY ($7) END)`
	ownedBy = `(a.responsible_staff_id = ANY (%[1]s) OR a.monitored_by_staff_id = ANY (%[1]s))`
	// both reads a person's two ids, the profile's and the account's.
	bothIDs = `ARRAY(SELECT unnest(ARRAY[sp.id, sp.user_id]) FROM staff_profile sp WHERE sp.id = %[1]s OR sp.user_id = %[1]s UNION SELECT %[1]s)`
	teamIDs = `ARRAY(SELECT unnest(ARRAY[m.id, m.user_id]) FROM staff_profile l JOIN "user" u ON u.id = l.user_id
  JOIN staff_profile m ON m.id = l.id OR EXISTS (SELECT 1 FROM staff_supervisor_assignment x WHERE x.supervisor_id = l.id AND x.supervisee_id = m.id)
 WHERE (l.id = %[1]s OR l.user_id = %[1]s) AND (u.active_role = 'Program Lead' OR u.roles @> ARRAY['Program Lead']::varchar[]))`
)

// lens is the planned work of a kind in a period the reader's country holds:
// a WHERE clause whose first seven arguments it names.
func (s *Service) lens(ctx context.Context, p auth.Principal, k *kind, during period) (where string, args []any, scope schooldirectory.Scope, err error) {
	scope, err = schooldirectory.ResolveScope(ctx, s.db, p, s.now())
	if err != nil {
		return "", nil, scope, err
	}
	args = []any{k.types, during.start, during.end, calledOff, doneStatuses, handedIn, openForStaff}
	where = ` WHERE a.deleted_at IS NULL AND a.activity_type = ANY ($1) AND ` + dayOf + ` BETWEEN $2::date AND $3::date AND NOT a.status = ANY ($4)
 AND ($5::text[] IS NOT NULL AND $6::text[] IS NOT NULL AND $7::text[] IS NOT NULL)`
	if bound(scope) {
		args = append(args, scope.CountryIDs())
		where += " AND " + schoolprofile.ActivityInCountry(len(args))
	}
	return where, args, scope, nil
}

func (f filters) narrow(where string, args []any) (string, []any) {
	arg := func(v string) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args)) + "::varchar"
	}
	if f.completed {
		where += " AND (" + openSQL + " OR " + doneSQL + ")"
	} else {
		where += " AND " + openSQL + " AND NOT " + doneSQL
	}
	if f.staff != "" {
		where += " AND " + fmt.Sprintf(ownedBy, fmt.Sprintf(bothIDs, arg(f.staff)))
	}
	if f.lead != "" {
		where += " AND " + fmt.Sprintf(ownedBy, fmt.Sprintf(teamIDs, arg(f.lead)))
	}
	if f.district != "" {
		where += " AND COALESCE(CASE WHEN a.school_id IS NOT NULL THEN s.district_id WHEN a.cluster_id IS NOT NULL THEN cl.district_id ELSE a.event_district_id END, '') = " + arg(f.district)
	}
	if f.activity != "" {
		where += " AND a.activity_type = " + arg(f.activity)
	}
	return where, args
}

// choices are what each filter offers.
type choices struct{ staff, leads, districts, types [][2]string }

func (s *Service) choices(ctx context.Context, k *kind, where string, args []any, scope schooldirectory.Scope) (c choices, err error) {
	pairs := func(sql string, args ...any) (out [][2]string) {
		if err != nil {
			return nil
		}
		rows, failed := s.db.Query(ctx, sql, args...)
		if failed != nil {
			err = fmt.Errorf("bulkcompletion: the filters' choices: %w", failed)
			return nil
		}
		var id, name string
		_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error {
			out = append(out, [2]string{id, name})
			return nil
		})
		return out
	}
	c.staff = pairs(`WITH owners AS (SELECT DISTINCT a.responsible_staff_id AS id`+workFrom+where+` AND COALESCE(a.responsible_staff_id, '') <> '')
SELECT DISTINCT ON (LOWER(x.name), x.id) x.id, x.name FROM (SELECT COALESCE(sp.id, o.id) AS id, COALESCE(NULLIF(u.name, ''), 'Unnamed staff') AS name
  FROM owners o LEFT JOIN staff_profile sp ON sp.id = o.id OR sp.user_id = o.id LEFT JOIN "user" u ON u.id = COALESCE(sp.user_id, o.id)) x ORDER BY LOWER(x.name), x.id`, args...)
	c.districts = pairs(`SELECT d.id, d.name FROM district d WHERE d.id IN (SELECT unnest(ARRAY[s.district_id, cl.district_id, a.event_district_id])`+workFrom+where+`) ORDER BY d.name`, args...)
	leads, who := `SELECT u.id, COALESCE(u.name, '') FROM "user" u WHERE (u.active_role = 'Program Lead' OR u.roles @> ARRAY['Program Lead']::varchar[]) AND u.deleted_at IS NULL`, []any{}
	if bound(scope) {
		leads, who = leads+" AND u.id IN "+registry.UsersIn("$1::text"), append(who, scope.CountryID)
	}
	c.leads = pairs(leads+" ORDER BY u.name", who...)
	for _, t := range k.types {
		c.types = append(c.types, [2]string{t, myplan.TypeLabel(t)})
	}
	return c, err
}

// ── The export ──────────────────────────────────────────────────────────────

// Download answers the export of planned work and a batch's error report.
func (s *Service) Download(target string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
	if m := templatePath.FindStringSubmatch(target); m != nil {
		return func(ctx context.Context, p auth.Principal, q url.Values) (string, []byte, bool, error) {
			return s.export(ctx, p, kindOf(m[1]), q)
		}, true
	}
	if m := reportPath.FindStringSubmatch(target); m != nil {
		return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
			return s.report(ctx, p, m[1])
		}, true
	}
	return nil, false
}

func bookOf(name string, sheets ...workbook.Sheet) (string, []byte, bool, error) {
	var out bytes.Buffer
	if err := workbook.Write(&out, sheets); err != nil {
		return "", nil, true, fmt.Errorf("bulkcompletion: writing %s: %w", name, err)
	}
	return name + ".xlsx", out.Bytes(), true, nil
}

func (s *Service) export(ctx context.Context, p auth.Principal, k *kind, q url.Values) (string, []byte, bool, error) {
	fail := func(err error) (string, []byte, bool, error) { return "", nil, true, err }
	if !may(p) {
		return fail(pagegate.ErrForbidden)
	}
	during, err := readPeriod(q, s.today())
	if err != nil {
		return fail(workbook.BadRequest(err.Error()))
	}
	where, args, _, err := s.lens(ctx, p, k, during)
	if err != nil {
		return fail(err)
	}
	where, args = readFilters(q, k).narrow(where, args)
	rows, err := s.db.Query(ctx, `SELECT a.id, CASE WHEN a.school_id IS NOT NULL THEN ARRAY[COALESCE(s.school_id, '')]
    ELSE ARRAY(SELECT i.school_id FROM cluster_activity_attendance x JOIN school i ON i.id = x.school_id WHERE x.activity_id = a.id AND COALESCE(i.school_id, '') <> '' ORDER BY i.name) END,
  `+dayOf+`::timestamp, COALESCE(a.salesforce_activity_id, ''), a.actual_delivery_date::timestamp, COALESCE(a.teachers_attended, 0), COALESCE(a.leaders_attended, 0)`+
		workFrom+where+` ORDER BY a.planned_date, a.scheduled_date, a.id LIMIT `+strconv.Itoa(mostExported), args...)
	if err != nil {
		return fail(fmt.Errorf("bulkcompletion: the planned work: %w", err))
	}
	heads := []string{activityID.heading, schoolID.heading, "Planned Date", k.own.heading, completedDate.heading}
	if k == trainings {
		heads = append(heads, teachers.heading, leaders.heading)
	}
	sheet := workbook.Sheet{Title: "Planned Activities", Headers: heads, NumberFormats: map[int]string{3: dayFormat, 5: dayFormat}}
	day := func(t *time.Time) workbook.Cell {
		if t == nil {
			return workbook.Empty()
		}
		return workbook.Date(*t)
	}
	number := func(n int) workbook.Cell {
		if n == 0 {
			return workbook.Empty()
		}
		return workbook.Int(int64(n))
	}
	var id, salesforce string
	var schools []string
	var planned, delivered *time.Time
	var taught, led int
	if _, err := pgx.ForEachRow(rows, []any{&id, &schools, &planned, &salesforce, &delivered, &taught, &led}, func() error {
		if len(schools) == 0 {
			schools = []string{""}
		}
		for _, code := range schools {
			row := []workbook.Cell{workbook.Text(id), workbook.Text(code), day(planned), workbook.Text(salesforce), day(delivered)}
			if k == trainings {
				row = append(row, number(taught), number(led))
			}
			sheet.Rows = append(sheet.Rows, row)
		}
		return nil
	}); err != nil {
		return fail(fmt.Errorf("bulkcompletion: the planned work: %w", err))
	}
	return bookOf(k.stem+"-"+during.start.Format(time.DateOnly)+"-to-"+during.end.Format(time.DateOnly), sheet,
		workbook.Sheet{Title: "How to fill it in", Headers: []string{"Instructions"}, Widths: []float64{120}, NoFilter: true,
			Rows: [][]workbook.Cell{workbook.Texts("Period: " + during.label + "."), workbook.Texts(k.note)}})
}

// ── The error report ────────────────────────────────────────────────────────

// report lists the lines that were not completed, as uploaded and why, and
// the IDs Edify does not hold.
func (s *Service) report(ctx context.Context, p auth.Principal, id string) (string, []byte, bool, error) {
	fail := func(err error) (string, []byte, bool, error) { return "", nil, true, err }
	if !may(p) {
		return fail(pagegate.ErrForbidden)
	}
	b, err := readBatch(ctx, s.db, p, s.now(), id)
	if err != nil {
		return fail(err)
	}
	rows, err := s.db.Query(ctx, `SELECT row_number, status, message, activity_id, raw, missing_ids FROM bulk_completion_row WHERE batch_id = $1 ORDER BY row_number`, b.id)
	if err != nil {
		return fail(fmt.Errorf("bulkcompletion: a report's lines: %w", err))
	}
	var lines []*line
	var wanted []string
	var l line
	var raw, missing []byte
	if _, err := pgx.ForEachRow(rows, []any{&l.Number, &l.Status, &l.Message, &l.Activity, &raw, &missing}, func() error {
		x := l
		x.Raw, x.Missing = map[string]string{}, map[string]string{}
		if err := json.Unmarshal(raw, &x.Raw); err != nil {
			return err
		}
		if err := json.Unmarshal(missing, &x.Missing); err != nil {
			return err
		}
		lines, wanted = append(lines, &x), append(wanted, x.Activity)
		return nil
	}); err != nil {
		return fail(fmt.Errorf("bulkcompletion: a report's lines: %w", err))
	}
	labels, err := myplan.StatusLabels(ctx, s.db, wanted, s.today())
	if err != nil {
		return fail(err)
	}
	sheets := reportSheets(b.kind, lines, labels)
	return bookOf(b.kind.stem+"-not-completed", sheets...)
}

func reportSheets(k *kind, lines []*line, labels map[string]string) []workbook.Sheet {
	var kept []*line
	seen := map[string]bool{}
	for _, l := range lines {
		if slices.Contains([]string{review, invalid, failed, already, duplicate}, l.Status) {
			kept = append(kept, l)
			for h := range l.Raw {
				seen[h] = true
			}
		}
	}
	// The upload's own columns first, then the file's others by name: a
	// line keeps its cells without their order.
	var heads []string
	for h := range seen {
		heads = append(heads, h)
	}
	rank := func(h string) int {
		if i := slices.IndexFunc(k.columns, func(c column) bool { return c.field == k.fieldOf(h) }); i >= 0 {
			return i
		}
		return len(k.columns)
	}
	slices.SortFunc(heads, func(a, b string) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	sheet := workbook.Sheet{Title: "Not completed", Headers: append([]string{"Row", "Outcome", "Status", "Reason"}, heads...)}
	for _, l := range kept {
		label := labels[l.Activity]
		if label == "" {
			label = "Not matched"
		}
		row := []workbook.Cell{workbook.Int(int64(l.Number)), workbook.Text(lineWords[l.Status]), workbook.Text(label), workbook.Text(l.Message)}
		for _, h := range heads {
			row = append(row, workbook.Text(l.Raw[h]))
		}
		sheet.Rows = append(sheet.Rows, row)
	}
	gone := workbook.Sheet{Title: "Missing IDs", Headers: []string{"Column", "ID", "Rows"}}
	for _, c := range [][2]string{{"planned_activity_id", activityID.heading}, {"school_id", schoolID.heading}} {
		where := map[string][]string{}
		var order []string
		for _, l := range lines {
			if v := l.Missing[c[0]]; v != "" {
				if where[v] == nil {
					order = append(order, v)
				}
				where[v] = append(where[v], strconv.Itoa(l.Number))
			}
		}
		for _, v := range order {
			gone.Rows = append(gone.Rows, workbook.Texts(c[1], v, strings.Join(where[v], ", ")))
		}
	}
	if len(gone.Rows) == 0 {
		return []workbook.Sheet{sheet}
	}
	return []workbook.Sheet{sheet, gone}
}

func (s *Service) today() time.Time {
	t := s.now().In(s.zone)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
