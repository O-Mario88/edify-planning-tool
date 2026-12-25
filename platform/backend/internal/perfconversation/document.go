package perfconversation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrregister"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/origin"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The conversation record (/performance-conversation/{review}/document/{window},
// hr_views.performance_document_view): one window's frozen figures with what
// was said about them, to read, print or save as a Word document. Each
// reading is audited, as is each download.

var documentPath = regexp.MustCompile(`^/performance-conversation/([A-Za-z0-9]{1,30})/document/([a-z0-9_]{1,32})/?$`)

const (
	documentsPage = "/my-performance/documents"
	recordNote    = "This record is generated from an immutable snapshot. Figures cannot be altered after the conversation; amendments apply to future periods only."
	noAllocations = "No approved distributed priorities in this record."
)

// TxBeginner opens the read-write transaction an audit row is appended in.
type TxBeginner interface {
	BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error)
}

// Documents answers the record and its download.
type Documents struct {
	*Service
	writer TxBeginner
	logger *slog.Logger
}

// NewDocuments is the record over db, its readings audited through writer.
func NewDocuments(db schooldirectory.Querier, writer TxBeginner, logger *slog.Logger, now func() time.Time) *Documents {
	return &Documents{Service: NewService(db, now), writer: writer, logger: logger}
}

// keptFigures is what a snapshot keeps (take_snapshot's data).
type keptFigures struct {
	Priorities []struct {
		Sequence int      `json:"sequence"`
		Outcome  string   `json:"outcome"`
		Target   any      `json:"target"`
		Actual   any      `json:"actual"`
		Pct      *float64 `json:"pct"`
		Weight   any      `json:"weight"`
	} `json:"priorities"`
	Distributed []struct {
		Milestone string   `json:"milestone"`
		Scope     string   `json:"scope"`
		Target    float64  `json:"target"`
		Actual    float64  `json:"actual"`
		Pct       *float64 `json:"pct"`
		Unit      string   `json:"unit"`
	} `json:"distributedPriorities"`
	Achievement *float64 `json:"distributedAchievement"`
}

// record is one conversation as the document prints it.
type record struct {
	Review, Staff, Window, WindowLabel     string
	Name, FY, Role, Country, Taken, Status string
	Score                                  string
	Shares                                 [][]string
	Priorities                             []line
	Development                            []string
	Spiritual, Values                      [][2]string
	snapshot, functional                   string
	person                                 person
}

// line is one priority with what each side wrote.
type line struct {
	Outcome string
	Notes   []string
	Cells   []string
}

// errNoSnapshot is a window nothing was frozen for.
var errNoSnapshot = errors.New("perfconversation: no snapshot for that conversation")

// Build answers the record; every other path is not its own.
func (d *Documents) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	m := documentPath.FindStringSubmatch(path)
	if m == nil {
		return nil, false, nil
	}
	r, err := d.open(ctx, p, m[1], m[2])
	if errors.Is(err, errNoSnapshot) {
		return &screensv1.GetPageResponse{Redirect: Path + "?staff=" + r.Staff}, true, nil
	}
	if err != nil {
		return nil, true, err
	}
	return r.page(query), true, nil
}

// Download answers the record as a Word document (?format=docx).
func (d *Documents) Download(target string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
	m := documentPath.FindStringSubmatch(target)
	if m == nil {
		return nil, false
	}
	return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
		r, err := d.open(ctx, p, m[1], m[2])
		if errors.Is(err, errNoSnapshot) {
			err = pagegate.ErrNotAvailable
		}
		if err != nil {
			return "", nil, true, err
		}
		var b bytes.Buffer
		if err := wordRecord.Execute(&b, r); err != nil {
			return "", nil, true, fmt.Errorf("perfconversation: writing the record: %w", err)
		}
		return "performance-" + r.Staff + "-" + r.Window + ".doc", b.Bytes(), true, nil
	}, true
}

// open reads the record for someone who may, and audits it.
func (d *Documents) open(ctx context.Context, p auth.Principal, review, window string) (record, error) {
	r := record{Review: review, Window: window}
	if !pageaccess.CanOpen(p.ActiveRole, false, Path+"/"+review+"/document/"+window) {
		return r, pagegate.ErrNotAvailable
	}
	var title, functional *string
	err := d.db.QueryRow(ctx, `
SELECT sp.id, COALESCE(sp.user_id, ''), COALESCE(u.name, ''), COALESCE(u.active_role, ''), sp.title, COALESCE(sp.country, ''), r.fy, r.functional_manager_id
FROM hr_performance_review r JOIN staff_profile sp ON sp.id = r.staff_id LEFT JOIN "user" u ON u.id = sp.user_id WHERE r.id = $1`, review).
		Scan(&r.Staff, &r.person.userID, &r.Name, &r.person.role, &title, &r.Country, &r.FY, &functional)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, pagegate.ErrNotAvailable
	}
	if err != nil {
		return r, fmt.Errorf("perfconversation: reading the review: %w", err)
	}
	r.person.id, r.Role, r.functional = r.Staff, deref(title), deref(functional)
	if yes, err := d.mayRead(ctx, p, r); err != nil || !yes {
		if err == nil {
			err = pagegate.ErrNotAvailable
		}
		return r, err
	}
	if r.WindowLabel = WindowLabel(window); r.WindowLabel == "" {
		return r, errNoSnapshot
	}
	var kept keptFigures
	var taken time.Time
	var signed *time.Time
	err = d.db.QueryRow(ctx, `SELECT id, data, taken_at, signed_off_at FROM hr_performance_snapshot WHERE review_id = $1 AND "window" = $2 ORDER BY id LIMIT 1`, review, window).
		Scan(&r.snapshot, &kept, &taken, &signed)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, errNoSnapshot
	}
	if err != nil {
		return r, fmt.Errorf("perfconversation: reading the snapshot: %w", err)
	}
	r.Taken, r.Status = desk.DayText(at(&taken)), "In progress"
	if signed != nil {
		r.Status = "Signed off " + desk.DayText(at(signed))
	}
	if err := d.fill(ctx, &r, kept); err != nil {
		return r, err
	}
	d.audited(ctx, p, r)
	return r, nil
}

func at(t *time.Time) *time.Time {
	local := t.In(zone)
	return &local
}

// mayRead is the view's rule: the person, their reviewer or whoever covers
// them, their functional manager, Human Resources, or leadership whose People
// reach holds them. The existing view takes any role's reach, which is their
// whole country: a colleague could read the record. Only those who lead are
// leadership here.
func (d *Documents) mayRead(ctx context.Context, p auth.Principal, r record) (bool, error) {
	if r.person.userID == p.UserID || (r.functional != "" && r.functional == p.UserID) || desk.Among(p.ActiveRole, rules.HRRoles...) {
		return true, nil
	}
	reviews, err := Reviews(ctx, d.db, r.Staff, r.person.role, p.StaffProfileID, d.now())
	if err != nil || reviews {
		return reviews, err
	}
	if !leads(p.ActiveRole) {
		return false, nil
	}
	where, args, _, err := hrregister.PeopleReachProfiles(ctx, d.db, p, []any{r.Staff})
	if err != nil {
		return false, err
	}
	target, err := d.Service.person(ctx, `sp.id = $1 AND sp.deleted_at IS NULL AND u.deleted_at IS NULL AND `+where, args...)
	return target != nil, err
}

// leads is whether a role reviews others, or stands in for one that does.
func leads(role string) bool {
	for _, reviewers := range rules.ReviewerRoles {
		if desk.Among(role, reviewers...) {
			return true
		}
	}
	return role == "AssociateCountryDirector"
}

func (d *Documents) fill(ctx context.Context, r *record, kept keptFigures) error {
	r.Score = "No configured score for this reporting scope"
	if kept.Achievement != nil {
		r.Score = allocations.Repr(*kept.Achievement) + "% verified achievement"
	}
	for _, x := range kept.Distributed {
		pct := "Not configured"
		if x.Pct != nil {
			pct = allocations.Repr(*x.Pct) + "%"
		}
		r.Shares = append(r.Shares, []string{x.Milestone, x.Scope, allocations.FloatFormatFloat(x.Target, -2) + " " + x.Unit, allocations.FloatFormatFloat(x.Actual, -2), pct})
	}
	live, err := d.priorities(ctx, r.Review)
	if err != nil {
		return err
	}
	bySequence := map[int]priority{}
	for _, x := range live {
		bySequence[x.sequence] = x
	}
	for _, x := range kept.Priorities {
		said := bySequence[x.Sequence]
		l := line{Outcome: x.Outcome}
		for _, n := range [][2]string{{"Employee: ", deref(said.reflection)}, {"Manager: ", deref(said.assessment)}, {"Agreed action: ", deref(said.action)}} {
			if n[1] != "" {
				l.Notes = append(l.Notes, n[0]+n[1])
			}
		}
		pct := "—"
		if x.Pct != nil {
			pct = figure(*x.Pct) + "%"
		}
		l.Cells = []string{figure(x.Target), figure(x.Actual), pct, rated(said.employeeRating), rated(said.managerRating), rated(said.functionalRating), figure(x.Weight) + "%"}
		r.Priorities = append(r.Priorities, l)
	}
	rows, err := d.db.Query(ctx, `
SELECT course_name || ' (PD workflow)' FROM (SELECT course_name, created_at, id FROM pd_request WHERE staff_id = $1 AND fy = $2 ORDER BY created_at, id) pd
UNION ALL SELECT description FROM (SELECT description, created_at, id FROM hr_development_plan_item WHERE review_id = $3 ORDER BY created_at, id) own`, r.Staff, r.FY, r.Review)
	if err != nil {
		return fmt.Errorf("perfconversation: reading the development plan: %w", err)
	}
	if r.Development, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return fmt.Errorf("perfconversation: reading the development plan: %w", err)
	}
	made, err := d.commitments(ctx, r.Review)
	if err != nil {
		return err
	}
	for _, v := range made {
		if v.kind == "spiritual" {
			r.Spiritual = append(r.Spiritual, [2]string{v.name, deref(v.reflection)})
			continue
		}
		words := deref(v.behaviour)
		if said := deref(v.reflection); said != "" {
			if words != "" {
				words += " · "
			}
			words += said
		}
		r.Values = append(r.Values, [2]string{v.name, words})
	}
	return nil
}

func rated(v *string) string {
	if deref(v) == "" {
		return "—"
	}
	for _, r := range rules.Ratings {
		if r[0] == *v {
			return r[1]
		}
	}
	return *v
}

// figure is a frozen value as the template prints it (default:"—").
func figure(v any) string {
	switch x := v.(type) {
	case nil:
		return "—"
	case string:
		if x == "" {
			return "—"
		}
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// audited is conversation_document's audit row, which never stops the
// reading.
func (d *Documents) audited(ctx context.Context, p auth.Principal, r record) {
	now := d.now()
	err := pgx.BeginTxFunc(ctx, d.writer, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
		cover, err := audit.CoverageStamp(ctx, tx, p.UserID, now)
		if err != nil {
			return err
		}
		o, _ := origin.From(ctx)
		_, err = audit.Append(ctx, tx, audit.Entry{Action: "hr.performance_document_downloaded", SubjectKind: audit.Text("PerformanceReview"),
			SubjectID: audit.Text(r.Review), ActorID: audit.Text(p.UserID), ActorRole: audit.Text(p.ActiveRole), Success: true,
			Payload:   audit.WithStamps(map[string]any{"window": r.Window, "snapshot_id": r.snapshot}, cover),
			IPAddress: audit.Text(o.IP), UserAgent: audit.Text(o.UserAgent), CorrelationID: audit.Text(o.CorrelationID)}, now)
		return err
	})
	if err != nil && d.logger != nil {
		d.logger.ErrorContext(ctx, "the reading of a conversation record was not audited", slog.String("error", err.Error()))
	}
}

var (
	shareHeads    = []string{"Priority", "Scope", "Target", "Verified", "Achievement"}
	priorityHeads = []string{"Priority", "Target", "Actual", "%", "Employee", "Manager", "Functional", "Weight"}
)

func (r record) page(query url.Values) *screensv1.GetPageResponse {
	path := Path + "/" + r.Review + "/document/" + r.Window
	blocks := []*screensv1.PageBlock{
		pagedraw.Card(r.WindowLabel, "", pagedraw.Facts("Employee", r.Name, "Financial year", "FY"+r.FY, "Role", r.Role, "Country", r.Country,
			"Snapshot taken", r.Taken, "Status", r.Status)),
	}
	shares := pagedraw.Table("Distributed priority performance", noAllocations, shareHeads...)
	shares.Subtitle = r.Score
	for _, x := range r.Shares {
		shares.Rows = append(shares.Rows, pagedraw.Row(x...))
	}
	table := pagedraw.Table("Priorities", "No priorities were frozen for this conversation.", priorityHeads...)
	said := []*screensv1.PagePanelItem{}
	for _, x := range r.Priorities {
		row := pagedraw.Row(append([]string{x.Outcome}, x.Cells...)...)
		row.Cells[0].Strong = true
		for _, n := range x.Notes {
			item := pagedraw.Text(x.Outcome+" · "+n, "")
			item.Lead = x.Outcome
			said = append(said, item)
		}
		table.Rows = append(table.Rows, row)
	}
	blocks = append(blocks, pagedraw.Paged(shares, query, "distributed_summary_distributed_rows_page"), pagedraw.Paged(table, query, "doc_rows_page"))
	if len(said) > 0 {
		blocks = append(blocks, pagedraw.Card("What was written about the priorities", "", said...))
	}
	if len(r.Development) > 0 {
		items := []*screensv1.PagePanelItem{}
		for _, x := range r.Development {
			items = append(items, pagedraw.Text(x, ""))
		}
		blocks = append(blocks, pagedraw.Card("Development Plan", "", items...))
	}
	for _, part := range []struct {
		title string
		list  [][2]string
	}{{"Spiritual Formation", r.Spiritual}, {"Edify Values", r.Values}} {
		if len(part.list) == 0 {
			continue
		}
		items := []*screensv1.PagePanelItem{}
		for _, v := range part.list {
			words := v[0]
			if v[1] != "" {
				words += " — " + v[1]
			}
			item := pagedraw.Text(words, "")
			item.Lead = v[0]
			items = append(items, item)
		}
		blocks = append(blocks, pagedraw.Card(part.title, "", items...))
	}
	return pagedraw.Page(path, &screensv1.PageHeader{BackLabel: "Documents", BackHref: documentsPage, Title: "Conversation Record",
		Description: "Rendered from the locked snapshot. Use Print to save the locked PDF.",
		Actions: []*screensv1.PageAction{{Key: "print", Label: "Print / Save as PDF", Enabled: true, Primary: true},
			{Key: "word", Label: "Download Word document", Enabled: true, Download: true, Href: path + "?format=docx"}}},
		append(blocks, pagedraw.Card("", "", pagedraw.Text(recordNote, "")))...)
}

// wordRecord is the record as HTML Word opens (application/msword), as the
// existing download is.
var wordRecord = template.Must(template.New("record").Funcs(template.FuncMap{"shares": func() []string { return shareHeads }, "heads": func() []string { return priorityHeads },
	"note": func() string { return recordNote }, "none": func() string { return noAllocations }}).Parse(`<html><head><meta charset="utf-8"><title>Conversation Record</title>
<style>body{font-family:Calibri,Arial,sans-serif;font-size:11pt}table{border-collapse:collapse;width:100%}th,td{border:1px solid #999;padding:4pt;text-align:left;vertical-align:top}</style></head><body>
<h1>Conversation Record</h1><h2>{{.WindowLabel}}</h2>
<p>Employee: <b>{{.Name}}</b><br>Financial year: <b>FY{{.FY}}</b><br>Role: {{or .Role "—"}}<br>Country: {{or .Country "—"}}<br>Snapshot taken: {{.Taken}}<br>Status: {{.Status}}</p>
<h3>Distributed priority performance</h3><p>{{.Score}}</p>
{{if .Shares}}<table><tr>{{range shares}}<th>{{.}}</th>{{end}}</tr>{{range .Shares}}<tr>{{range .}}<td>{{.}}</td>{{end}}</tr>{{end}}</table>{{else}}<p>{{none}}</p>{{end}}
<h3>Priorities</h3><table><tr>{{range heads}}<th>{{.}}</th>{{end}}</tr>
{{range .Priorities}}<tr><td><b>{{.Outcome}}</b>{{range .Notes}}<br>{{.}}{{end}}</td>{{range .Cells}}<td>{{.}}</td>{{end}}</tr>{{end}}</table>
{{if .Development}}<h3>Development Plan</h3><ul>{{range .Development}}<li>{{.}}</li>{{end}}</ul>{{end}}
{{if .Spiritual}}<h3>Spiritual Formation</h3>{{range .Spiritual}}<p><b>{{index . 0}}</b>{{with index . 1}} — {{.}}{{end}}</p>{{end}}{{end}}
{{if .Values}}<h3>Edify Values</h3>{{range .Values}}<p><b>{{index . 0}}</b>{{with index . 1}} — {{.}}{{end}}</p>{{end}}{{end}}
<p><i>{{note}}</i></p></body></html>
`))
