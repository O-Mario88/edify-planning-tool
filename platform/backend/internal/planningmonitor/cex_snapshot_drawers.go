package planningmonitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusterpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Country Execution's locked periods as its drawers show them
// (country_execution_views.snapshots_view and snapshot_view): the country's
// list, one period with every version of it, and a revision recorded beside
// the original, which is never changed.

// ErrNoSuchSnapshot is snapshot_view's Http404: no such row in the reader's
// country.
var ErrNoSuchSnapshot = errors.New("planningmonitor: no such period snapshot")

// SnapshotRefusal is snapshot_view's 403.
const SnapshotRefusal = "Revising a locked period needs an approved policy role."

const snapshotPageSize = 50

// mayRevise is snapshots.may_revise.
func mayRevise(role string) bool {
	for _, r := range rules.CountryExecution.Snapshots.RevisionRoles {
		if r == role {
			return true
		}
	}
	return false
}

// lockedPeriod is one execution_period_snapshot row.
type lockedPeriod struct {
	id, country, fy, period, label, kind, reason, takenBy, policy string
	start                                                         time.Time
	version                                                       int
	asOf, taken                                                   time.Time
	figures                                                       map[string]any
	channels                                                      map[string]map[string]any
	hierarchy                                                     []snapshotLead
	followUps                                                     []map[string]any
}

type snapshotLead struct {
	Name    string         `json:"name"`
	Figures map[string]any `json:"figures"`
	Owners  []struct {
		Name     string         `json:"name"`
		Figures  map[string]any `json:"figures"`
		Partners []struct {
			Name    string         `json:"name"`
			Figures map[string]any `json:"figures"`
		} `json:"partners"`
	} `json:"owners"`
}

func (s lockedPeriod) revision() bool { return s.kind == "revision" }

func (s lockedPeriod) versionName() string {
	if s.revision() {
		return fmt.Sprintf("Revision %d", s.version-1)
	}
	return "Original"
}

// fig is one kept figure as the drawer writes it.
func fig(figures map[string]any, key string) string {
	switch v := figures[key].(type) {
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case string:
		return v
	}
	return ""
}

func dayText(t time.Time) string { return t.Format("2 Jan 2006") }

func pageOf(raw string) int {
	if n, ok := clusterpage.PyInt(raw); ok && n > 1 {
		return n
	}
	return 1
}

// window50 is _paged: which of total rows the asked page shows.
func window50(asked, total int) (page, pages, from, to int) {
	pages = max(1, (total+snapshotPageSize-1)/snapshotPageSize)
	page = min(max(1, asked), pages)
	from = min((page-1)*snapshotPageSize, total)
	return page, pages, from, min(page*snapshotPageSize, total)
}

func drawerBlock(b *screensv1.PageBlock) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Block{Block: b}}
}

func drawerHeading(text string) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Heading{Heading: text}}
}

func drawerNote(text, tone string) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Note{Note: &screensv1.DrawerNote{Text: text, Tone: tone}}}
}

// drawerChoices are links that open another drawer in this one's place.
func drawerChoices(links ...*screensv1.PageLink) *screensv1.DrawerItem {
	return drawerBlock(&screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Items: []*screensv1.PagePanelItem{
		{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: links}}}}}}})
}

// snapshotPager is _pager.html: how many there are, and the pages beside.
func snapshotPager(total, page, pages int, href func(page int) string) []*screensv1.DrawerItem {
	if pages <= 1 {
		return nil
	}
	links := []*screensv1.PageLink{}
	if page > 1 {
		links = append(links, &screensv1.PageLink{Text: "Previous", Href: href(page - 1), Drawer: true})
	}
	if page < pages {
		links = append(links, &screensv1.PageLink{Text: "Next", Href: href(page + 1), Drawer: true})
	}
	return []*screensv1.DrawerItem{cexDrawerText(fmt.Sprintf("%d in all · page %d of %d", total, page, pages)), drawerChoices(links...)}
}

// snapshotCountry is _country: the reader's country, or the deployment's.
func snapshotCountry(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) (string, error) {
	reader, err := schooldirectory.ResolveScope(ctx, db, p, now)
	if err != nil {
		return "", err
	}
	reader.Country = strings.TrimSpace(reader.Country)
	return cpoFollowScope{}.countryOf(ctx, db, reader), nil
}

// PeriodSnapshotsDrawer is snapshots_view: the country's locked periods,
// the latest first, each with its original figures.
func PeriodSnapshotsDrawer(ctx context.Context, db schooldirectory.Querier, p auth.Principal, query url.Values,
	now time.Time) (*screensv1.PageDrawer, error) {
	country, err := snapshotCountry(ctx, db, p, now)
	if err != nil {
		return nil, err
	}
	names := rules.CountryExecution.Snapshots.PeriodNames
	kind := strings.TrimSpace(query.Get("type"))
	known := false
	for _, n := range names {
		known = known || n[0] == kind
	}
	if !known {
		kind = ""
	}
	rows, err := db.Query(ctx, `SELECT DISTINCT ON (period_end, period_type, period_start) id, period_label, taken_at, figures,
  count(*) OVER (PARTITION BY period_type, period_start)
FROM execution_period_snapshot WHERE country = $1 AND ($2 = '' OR period_type = $2)
ORDER BY period_end DESC, period_type, period_start, version`, country, kind)
	if err != nil {
		return nil, fmt.Errorf("planningmonitor: the locked periods: %w", err)
	}
	defer rows.Close()
	table := &screensv1.PageTable{Columns: []*screensv1.PageColumn{{Label: "Period"}, {Label: "Planned", Numeric: true},
		{Label: "Executed", Numeric: true}, {Label: "Verified", Numeric: true}, {Label: "Overdue", Numeric: true}, {Label: "Actions"}}}
	all := []*screensv1.PageRow{}
	for rows.Next() {
		var id, label string
		var taken time.Time
		var raw []byte
		var versions int
		if err := rows.Scan(&id, &label, &taken, &raw, &versions); err != nil {
			return nil, err
		}
		f := map[string]any{}
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, fmt.Errorf("planningmonitor: a locked period's figures: %w", err)
		}
		if versions > 1 {
			label += " · revised"
		}
		overdue := plain(fig(f, "overdue"))
		if overdue.Text != "0" {
			overdue.Tone = "danger"
		}
		all = append(all, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: label, Strong: true}, plain(fig(f, "due")),
			plain(fig(f, "executed")), plain(fig(f, "verified")), overdue,
			{Actions: []*screensv1.PageAction{{Key: "button", Label: "View", Enabled: true, Href: cexBase + "/snapshots/" + id, Drawer: true}}}}})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("planningmonitor: the locked periods: %w", err)
	}
	items := []*screensv1.DrawerItem{cexDrawerText("Each week, month, quarter and financial year of " + country +
		" is locked the night after it ends, with its figures as they stood at the close. A later correction changes the live figures, never a locked period: a revision is recorded beside the original, with its reason, who made it and when.")}
	choices := []*screensv1.PageLink{{Text: "All periods", Href: cexBase + "/snapshots", Drawer: true}}
	for _, n := range names {
		choices = append(choices, &screensv1.PageLink{Text: n[1], Href: cexBase + "/snapshots?type=" + n[0], Drawer: true})
	}
	for _, c := range choices {
		if strings.HasSuffix(c.Href, "type="+kind) && kind != "" || kind == "" && c.Text == "All periods" {
			c.Href, c.Caption = "", "Showing"
		}
	}
	items = append(items, drawerHeading("Period type"), drawerChoices(choices...))
	if len(all) == 0 {
		text := "No "
		if kind != "" {
			text += kind + " "
		}
		items = append(items, cexDrawerText(fmt.Sprintf("%speriod has been locked yet. A period is locked the night after it ends (and up to %d days later if the close was missed).",
			text, snapshotGraceDays())))
	} else {
		page, pages, from, to := window50(pageOf(query.Get("page")), len(all))
		table.Rows = all[from:to]
		items = append(items, drawerBlock(&screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: table}}))
		items = append(items, snapshotPager(len(all), page, pages, func(n int) string {
			if kind != "" {
				return fmt.Sprintf("%s/snapshots?type=%s&page=%d", cexBase, kind, n)
			}
			return fmt.Sprintf("%s/snapshots?page=%d", cexBase, n)
		})...)
	}
	return &screensv1.PageDrawer{Title: "Period Snapshots", Subtitle: country + " · locked when each period ends", Items: items,
		CancelLabel: "Close"}, nil
}

const lockedPeriodColumns = `id, country, fy, period_type, period_label, kind, COALESCE(reason, ''), COALESCE(taken_by_name, ''),
  stage_policy, period_start, version, as_of, taken_at, figures, channels, hierarchy, follow_ups`

func scanLocked(row pgx.Row) (lockedPeriod, error) {
	var s lockedPeriod
	var parts [4][]byte
	if err := row.Scan(&s.id, &s.country, &s.fy, &s.period, &s.label, &s.kind, &s.reason, &s.takenBy, &s.policy, &s.start,
		&s.version, &s.asOf, &s.taken, &parts[0], &parts[1], &parts[2], &parts[3]); err != nil {
		return s, err
	}
	for i, into := range []any{&s.figures, &s.channels, &s.hierarchy, &s.followUps} {
		if err := json.Unmarshal(parts[i], into); err != nil {
			return s, fmt.Errorf("planningmonitor: a locked period's figures: %w", err)
		}
	}
	return s, nil
}

// readLocked is the snapshot asked for, in the reader's own country.
func readLocked(ctx context.Context, db schooldirectory.Querier, p auth.Principal, id string, now time.Time) (lockedPeriod, error) {
	country, err := snapshotCountry(ctx, db, p, now)
	if err != nil {
		return lockedPeriod{}, err
	}
	s, err := scanLocked(db.QueryRow(ctx, `SELECT `+lockedPeriodColumns+` FROM execution_period_snapshot WHERE id = $1 AND country = $2`,
		id, country))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, ErrNoSuchSnapshot
	}
	if err != nil {
		return s, fmt.Errorf("planningmonitor: the locked period: %w", err)
	}
	return s, nil
}

// PeriodSnapshotDrawer is snapshot_view: one locked period, its versions,
// and the revision form for a role the policy lets revise.
func PeriodSnapshotDrawer(ctx context.Context, db schooldirectory.Querier, p auth.Principal, id string, query url.Values,
	now time.Time) (*screensv1.PageDrawer, error) {
	s, err := readLocked(ctx, db, p, id, now)
	if err != nil {
		return nil, err
	}
	versions, err := s.versionLinks(ctx, db)
	if err != nil {
		return nil, err
	}
	items := []*screensv1.DrawerItem{cexDrawerText(s.takenLine())}
	if s.revision() {
		items = append(items, drawerNote("Reason for the revision: "+s.reason, "info"))
	}
	if len(versions) > 1 {
		items = append(items, drawerHeading("Versions of this period"), drawerChoices(versions...))
	}
	items = append(items, s.figureItems()...)
	hpage, hpages, from, to := window50(pageOf(query.Get("page")), len(s.hierarchy))
	fpage, fpages, ffrom, fto := window50(pageOf(query.Get("fu_page")), len(s.followUps))
	link := func(page, fu int) string {
		return fmt.Sprintf("%s/snapshots/%s?page=%d&fu_page=%d", cexBase, url.PathEscape(s.id), page, fu)
	}
	items = append(items, drawerHeading("Programme Leads, CCEOs and Partners"), drawerBlock(snapshotPeople(s.hierarchy[from:to])))
	items = append(items, snapshotPager(len(s.hierarchy), hpage, hpages, func(n int) string { return link(n, fpage) })...)
	items = append(items, drawerHeading("Follow-ups open at the close"))
	if len(s.followUps) == 0 {
		items = append(items, cexDrawerText("No execution follow-up was open."))
	} else {
		items = append(items, drawerBlock(snapshotFollowUps(s.followUps[ffrom:fto])))
		items = append(items, snapshotPager(len(s.followUps), fpage, fpages, func(n int) string { return link(hpage, n) })...)
	}
	subtitle := s.country + " · original snapshot"
	if s.revision() {
		subtitle = fmt.Sprintf("%s · revision %d", s.country, s.version-1)
	}
	d := &screensv1.PageDrawer{Title: s.label + " · locked", Subtitle: subtitle, Items: items, CancelLabel: "Close"}
	if mayRevise(p.ActiveRole) {
		d.HasRequired, d.CanSubmit, d.SubmitLabel = true, true, "Record a revision"
		d.Items = append(d.Items,
			cexDrawerText("Recording a revision reads this period again from the live figures and keeps it beside the original, which is never changed."),
			&screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Field{Field: &screensv1.DrawerField{Name: "reason", Kind: "textarea",
				Label: "Reason for the revision", Required: true}}})
	}
	return d, nil
}

func (s lockedPeriod) takenLine() string {
	t := s.taken.In(cpoLocation)
	at := dayText(t) + ", " + t.Format("15:04")
	line := "Locked " + at + " by the nightly close"
	if s.revision() {
		line = "Recorded " + at + " by " + orDash(s.takenBy)
	}
	return line + " · read as of " + dayText(s.asOf) +
		", the day after the period ended, so work due in it and not done by then is overdue · stage rules " + s.policy
}

// versionLinks is for_window: every version of the period, the original
// first, the open one said rather than linked.
func (s lockedPeriod) versionLinks(ctx context.Context, db schooldirectory.Querier) ([]*screensv1.PageLink, error) {
	rows, err := db.Query(ctx, `SELECT id, kind, version, taken_at FROM execution_period_snapshot
WHERE country = $1 AND period_type = $2 AND period_start = $3::date ORDER BY version`, s.country, s.period, s.start)
	if err != nil {
		return nil, fmt.Errorf("planningmonitor: the period's versions: %w", err)
	}
	defer rows.Close()
	out := []*screensv1.PageLink{}
	for rows.Next() {
		var v lockedPeriod
		if err := rows.Scan(&v.id, &v.kind, &v.version, &v.taken); err != nil {
			return nil, err
		}
		l := &screensv1.PageLink{Text: v.versionName(), Caption: dayText(v.taken.In(cpoLocation)), Href: cexBase + "/snapshots/" + v.id, Drawer: true}
		if v.id == s.id {
			l.Href, l.Caption = "", l.Caption+" · showing"
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// figureItems are the plan, the completion levels and the two channels.
func (s lockedPeriod) figureItems() []*screensv1.DrawerItem {
	f := s.figures
	facts := func(pairs ...[2]string) *screensv1.DrawerItem {
		out := &screensv1.PageFacts{}
		for _, p := range pairs {
			out.Facts = append(out.Facts, &screensv1.PageFact{Label: p[0], Value: p[1]})
		}
		return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Facts{Facts: out}}
	}
	original := fig(f, "original_plan")
	if original == "" {
		original = "Not recorded — the period began before the schedule trail did"
	}
	plan := [][2]string{{"Original committed plan", original}}
	if tracked, _ := f["plan_tracked"].(bool); tracked {
		plan = append(plan, [2]string{"Added after the start", fig(f, "added")}, [2]string{"Rescheduled in", fig(f, "rescheduled_in")},
			[2]string{"Rescheduled out", fig(f, "rescheduled_out")}, [2]string{"Cancelled from the plan", fig(f, "plan_cancelled")})
	}
	plan = append(plan, [2]string{"Current executable plan", fig(f, "current_plan")}, [2]string{"Unique schools", fig(f, "unique_schools")})
	done := [][2]string{{"Started", fig(f, "started")}, {"Started on time", fig(f, "on_time")}, {"Execution completed", fig(f, "executed")},
		{"PL reviewed (staff work that needs it)", fig(f, "pl_reviewed") + " of " + fig(f, "pl_applicable")}, {"Verified", fig(f, "verified")},
		{"Fully closed", fig(f, "closed")}, {"Overdue", fig(f, "overdue")}, {"Carryover (not verified by the end)", fig(f, "carryover")},
		{"Carried forward to a later period", fig(f, "carried_forward")}, {"Returned for correction", fig(f, "returned")},
		{"Cancelled", fig(f, "cancelled")}, {"Verified, closure open", fig(f, "finance_open")}}
	if slots, ok := f["slots"].(map[string]any); ok {
		done = append(done, [2]string{"Visit slots verified", fig(slots, "visits_verified") + " of " + fig(slots, "visit_slots")},
			[2]string{"Training slots verified", fig(slots, "trainings_verified") + " of " + fig(slots, "training_slots")},
			[2]string{"Required slots remaining", fig(slots, "remaining")})
	}
	channels := snapshotTable("Delivery")
	channels.Rows = []*screensv1.PageRow{snapshotRow("Staff", s.channels["staff"], 0), snapshotRow("Partner", s.channels["partner"], 0)}
	return []*screensv1.DrawerItem{drawerHeading("The plan"), facts(plan...), drawerHeading("Completion at the close"), facts(done...),
		drawerHeading("Staff and Partner contribution"), drawerBlock(&screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: channels}})}
}

func snapshotTable(first string) *screensv1.PageTable {
	t := &screensv1.PageTable{Columns: []*screensv1.PageColumn{{Label: first}}}
	for _, label := range []string{"Planned", "Executed", "Verified", "Closed", "Overdue"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: label, Numeric: true})
	}
	return t
}

// snapshotRow is one row of the locked tables; level says how far under a
// Lead it sits.
func snapshotRow(name string, figures map[string]any, level int) *screensv1.PageRow {
	row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: strings.Repeat("\u2003", level) + name, Strong: level == 0}}}
	for _, key := range []string{"due", "executed", "verified", "closed", "overdue"} {
		row.Cells = append(row.Cells, plain(fig(figures, key)))
	}
	return row
}

func snapshotPeople(leads []snapshotLead) *screensv1.PageBlock {
	t := snapshotTable("Lead / Owner")
	t.EmptyMessage = "No work was due in this period."
	for _, l := range leads {
		t.Rows = append(t.Rows, snapshotRow(l.Name, l.Figures, 0))
		for _, o := range l.Owners {
			t.Rows = append(t.Rows, snapshotRow(o.Name, o.Figures, 1))
			for _, partner := range o.Partners {
				t.Rows = append(t.Rows, snapshotRow(partner.Name, partner.Figures, 2))
			}
		}
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}
}

func snapshotFollowUps(rows []map[string]any) *screensv1.PageBlock {
	t := &screensv1.PageTable{Columns: []*screensv1.PageColumn{{Label: "Programme Lead"}, {Label: "About"}, {Label: "Open", Numeric: true},
		{Label: "Sent"}, {Label: "Due"}}}
	for _, r := range rows {
		about := "The team"
		for _, key := range []string{"activity", "partner", "cceo"} {
			if v := fig(r, key); v != "" {
				about = v
				break
			}
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: fig(r, "lead"), Strong: true}, plain(about),
			plain(fig(r, "open")), plain(fig(r, "sent")), plain(fig(r, "due"))}})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}
}

// window is window_of: the period the snapshot locked.
func (s lockedPeriod) window() SnapshotWindow {
	quarter, month := "", 0
	var week *time.Time
	switch s.period {
	case "quarter":
		quarter = quarterOfDay(s.start)
	case "month":
		month = int(s.start.Month())
	case "week":
		week = &s.start
	}
	return SnapshotWindow{cpoWindowFor(s.fy, s.period, quarter, month, week)}
}

// RevisePeriodSnapshot is revise: a new version read from the live figures
// now, beside the original, with the reason, the person and the date. A
// *CEXFollowUpError is a refusal in the drawer's words.
func RevisePeriodSnapshot(ctx context.Context, db *pgxpool.Pool, p auth.Principal, id, reason string, origin activities.Origin,
	now time.Time) (string, error) {
	now = now.Truncate(time.Microsecond)
	s, err := readLocked(ctx, db, p, id, now)
	if err != nil {
		return "", err
	}
	if !mayRevise(p.ActiveRole) {
		return "", cexRefuse(SnapshotRefusal)
	}
	if reason = strings.TrimSpace(reason); reason == "" {
		return "", cexRefuse("Say why the period's snapshot is being revised.")
	}
	l := now.In(cpoLocation)
	read, err := ReadPeriodSnapshot(ctx, db, s.country, s.window(), date(l.Year(), l.Month(), l.Day()))
	if err != nil {
		return "", err
	}
	parts := [4]string{}
	for i, v := range []any{read.Figures, read.Channels, read.Hierarchy, read.FollowUps} {
		b, err := json.Marshal(v)
		if err != nil {
			return "", fmt.Errorf("planningmonitor: encoding the revision: %w", err)
		}
		parts[i] = string(b)
	}
	tx, err := db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return "", fmt.Errorf("planningmonitor: opening the revision: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var current string
	var version int
	if err := tx.QueryRow(ctx, `SELECT id, version FROM execution_period_snapshot
WHERE country = $1 AND period_type = $2 AND period_start = $3::date ORDER BY version DESC LIMIT 1`, s.country, s.period, s.start).
		Scan(&current, &version); err != nil {
		return "", fmt.Errorf("planningmonitor: the period's latest version: %w", err)
	}
	version++
	newID := cuid.New()
	_, err = tx.Exec(ctx, `INSERT INTO execution_period_snapshot (id, country, fy, period_type, period_start, period_end, period_label,
  version, kind, revises_id, reason, as_of, taken_at, taken_by_id, taken_by_name, stage_policy, figures, channels, hierarchy, follow_ups)
SELECT $1, country, fy, period_type, period_start, period_end, period_label, $2, 'revision', id, $3, $4::date, $5, $6, $7, $8,
  $9::jsonb, $10::jsonb, $11::jsonb, $12::jsonb FROM execution_period_snapshot WHERE id = $13`,
		newID, version, reason, read.AsOf, now, p.UserID, orElse(p.Name, p.Email), read.StagePolicy, parts[0], parts[1], parts[2], parts[3], current)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return "", cexRefuse("Someone has just revised this period. Open it again.")
	}
	if err != nil {
		return "", fmt.Errorf("planningmonitor: recording the revision: %w", err)
	}
	cover, err := audit.CoverageStamp(ctx, tx, p.UserID, now)
	if err != nil {
		return "", err
	}
	role := p.ActiveRole
	if _, err := audit.Append(ctx, tx, audit.Entry{Action: "execution_snapshot.revised", SubjectKind: audit.Text("ExecutionPeriodSnapshot"),
		SubjectID: audit.Text(newID), ActorID: audit.Text(p.UserID), ActorRole: &role, Success: true,
		Payload: audit.WithStamps(map[string]any{"revises": current, "version": version, "country": s.country, "period": s.label,
			"reason": reason}, cover), IPAddress: audit.Text(origin.IP), UserAgent: audit.Text(origin.UserAgent),
		CorrelationID: audit.Text(origin.CorrelationID)}, now); err != nil {
		return "", fmt.Errorf("planningmonitor: auditing the revision: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("planningmonitor: committing the revision: %w", err)
	}
	return fmt.Sprintf("Recorded revision %d. The original stays beside it.", version-1), nil
}
