package debriefs

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notifymail"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pdfdoc"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// The Weekly Debrief Report's actions (weekly_debrief_report_view's POST,
// weekly_debrief_report_pdf_view, and WeeklyDebriefReportService.sign,
// generate_pdf and send_email), with Django absent.

// The page forms' keys, each followed by its report's week ("…-sign/2026-11-02"):
// the clients save a form against the page's path, which names no week.
const (
	weeklyGenerateKey = "weekly-report-generate"
	weeklySignKey     = "weekly-report-sign"
	weeklyEmailKey    = "weekly-report-email"
)

// WeeklyFormOf reads a page form's key: which of SaveWeekly's forms it is, and
// its week.
func WeeklyFormOf(key string) (form, week string, ok bool) {
	form, week, _ = strings.Cut(key, "/")
	return form, week, slices.Contains([]string{weeklyGenerateKey, weeklySignKey, weeklyEmailKey}, form)
}

// Mailer sends the report (notifymail.Resend).
type Mailer interface {
	Configured() bool
	Deliver(ctx context.Context, m notifymail.Message, idempotencyKey string) notifymail.Result
}

// WithMailer sends the weekly report's emails through m. It follows
// WithSaves.
func (s *Service) WithMailer(m Mailer) *Service {
	s.saves.mail = m
	return s
}

var isoWeekDate = regexp.MustCompile(`^(\d{4})-?W(\d{2})(?:-?([1-7]))?$`)

// weekAnchor is date.fromisoformat: a plain, a compact or a week date; nil
// for anything else, which the page reads as no week asked for.
func weekAnchor(raw string) *time.Time {
	for _, layout := range []string{time.DateOnly, "20060102"} {
		if at, err := time.Parse(layout, raw); err == nil {
			return &at
		}
	}
	m := isoWeekDate.FindStringSubmatch(raw)
	if m == nil {
		return nil
	}
	year, _ := strconv.Atoi(m[1])
	week, _ := strconv.Atoi(m[2])
	weekday := 1
	if m[3] != "" {
		weekday, _ = strconv.Atoi(m[3])
	}
	// 4 January is always in the year's first ISO week.
	jan4 := time.Date(year, time.January, 4, 0, 0, 0, 0, time.UTC)
	first := jan4.AddDate(0, 0, -((int(jan4.Weekday()) + 6) % 7))
	at := first.AddDate(0, 0, (week-1)*7+weekday-1)
	if y, w := at.ISOWeek(); y != year || w != week {
		return nil
	}
	return &at
}

func (r *weeklyReport) owned(p auth.Principal) bool {
	return r.scope == "pl_team" && r.scopeID == p.UserID ||
		r.scope == "country" && slices.Contains([]string{"CountryDirector", "Admin"}, p.ActiveRole)
}

func (r *weeklyReport) distributable(p auth.Principal) bool {
	return r.scope == "pl_team" && r.scopeID == p.UserID ||
		slices.Contains([]string{"CountryDirector", "RegionalVicePresident", "Admin"}, p.ActiveRole)
}

func weeklyForm(key string, start time.Time, title, submit string, fields ...*screensv1.DrawerField) *screensv1.PageBlock {
	items := make([]*screensv1.PageFormItem, 0, len(fields))
	for _, f := range fields {
		items = append(items, formField(f))
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: &screensv1.PageForm{
		Key: key + "/" + start.Format(time.DateOnly), Title: title, Items: items, SubmitLabel: submit, CanSave: true}}}
}

// forms are what this reader does to the report: its owner regenerates or
// signs a draft, and a finalized report is emailed by those who may send it.
func (r *weeklyReport) forms(p auth.Principal, start time.Time) []*screensv1.PageBlock {
	final := r.status == "finalized"
	switch {
	case !final && r.owned(p):
		return []*screensv1.PageBlock{
			weeklyForm(weeklyGenerateKey, start, "", "Regenerate Draft"),
			weeklyForm(weeklySignKey, start, "", "Sign & Finalize", &screensv1.DrawerField{Name: "commentary", Kind: "text",
				Label: "Sign-off commentary", Placeholder: "Optional commentary…"}),
		}
	case final && r.distributable(p):
		return []*screensv1.PageBlock{weeklyForm(weeklyEmailKey, start, "Send by Email", "Send PDF",
			&screensv1.DrawerField{Name: "to", Kind: "text", Label: "Recipients (comma-separated emails)", Required: true,
				Placeholder: "Recipients, comma-separated"},
			&screensv1.DrawerField{Name: "subject", Kind: "text", Label: "Email subject", Placeholder: "Subject (optional)"})}
	}
	return nil
}

// SaveWeekly takes one of the page's forms, for the week the page shows, and
// answers in the existing view's words.
func (s *Service) SaveWeekly(ctx context.Context, p auth.Principal, form, week string, values map[string]string) (string, error) {
	if s.saves == nil {
		return "", errors.New("debriefs: no saves")
	}
	if !rules.Weekly.Pages[p.ActiveRole] {
		return "", refuse("You do not have access to this page.")
	}
	start, end := weekBounds(weekAnchor(week), day(s.now().In(zone)))
	if form == weeklyGenerateKey {
		if !slices.Contains(rules.Weekly.Generators, p.ActiveRole) {
			return "", refuse("Your role cannot generate reports.")
		}
		if err := s.generateWeekly(ctx, p, start, end); err != nil {
			return "", err
		}
		return "Report draft generated from this week's debriefs.", nil
	}
	report, err := s.visibleReport(ctx, p, start)
	if err != nil {
		return "", err
	}
	switch form {
	case weeklySignKey:
		if report == nil {
			return "", refuse("Generate the report before signing.")
		}
		return "Report signed and finalized.", s.signWeekly(ctx, p, report, values["commentary"])
	case weeklyEmailKey:
		if report == nil {
			return "", refuse("Generate the report before emailing it.")
		}
		return "Report emailed with the PDF attached.", s.emailWeekly(ctx, p, report, start, end, values)
	}
	return "", refuse("This form is not on the page.")
}

// write runs one statement in a read-write transaction: the gateway's
// connections are read-only by default.
func (s *Service) write(ctx context.Context, sql string, args ...any) (int64, error) {
	tx, err := s.saves.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	tag, err := tx.Exec(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), tx.Commit(ctx)
}

// generateWeekly drafts the reader's own report of the week: a Lead's team's,
// or the country's.
func (s *Service) generateWeekly(ctx context.Context, p auth.Principal, start, end time.Time) error {
	tx, err := s.saves.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return fmt.Errorf("debriefs: opening the weekly report's save: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// One report at a time for a reader's week: two openings of the page
	// would otherwise each store a first version.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"weekly_debrief_report:"+start.Format(time.DateOnly)); err != nil {
		return fmt.Errorf("debriefs: locking the week's report: %w", err)
	}
	now := s.now()
	fy := operationalFY(now)
	if p.ActiveRole == rules.Weekly.TeamReader {
		var name string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(name, '') FROM "user" WHERE id = $1`, p.UserID).Scan(&name); err != nil {
			return fmt.Errorf("debriefs: reading the lead: %w", err)
		}
		err = plReport(ctx, tx, p.UserID, name, start, end, fy, now)
	} else {
		err = countryReport(ctx, tx, p.UserID, start, end, fy, now)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) signWeekly(ctx context.Context, p auth.Principal, r *weeklyReport, commentary string) error {
	if !r.owned(p) {
		return refuse("Only the report owner may sign it.")
	}
	// The draft that is signed is the one read: signed twice, or replaced
	// while the page was open, it is refused.
	signed, err := s.write(ctx, `UPDATE weekly_debrief_report SET status = 'finalized', signed_by_user_id = $2, signed_at = $3,
  commentary = COALESCE(NULLIF($4, ''), commentary), updated_at = $3 WHERE id = $1 AND status = 'draft'`,
		r.id, p.UserID, s.now(), commentary)
	if err != nil {
		return fmt.Errorf("debriefs: signing the weekly report: %w", err)
	}
	if signed == 0 {
		return refuse("This report is already finalized.")
	}
	return nil
}

var notAlphanumeric = regexp.MustCompile(`[^A-Za-z0-9]+`)

func (r *weeklyReport) fileScope() string {
	if r.scope == "pl_team" {
		return "PL"
	}
	return "Country"
}

func (s *Service) emailWeekly(ctx context.Context, p auth.Principal, r *weeklyReport, start, end time.Time, values map[string]string) error {
	if !r.distributable(p) {
		return refuse("You cannot distribute this report.")
	}
	to := ActivityIDs(values["to"]) // the comma-separated, trimmed list
	if len(to) == 0 {
		return refuse("Add at least one recipient.")
	}
	recipients, err := json.Marshal(to)
	if err != nil {
		return err
	}
	now := s.now()
	var recent bool
	if err := s.saves.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM weekly_debrief_report_distribution
WHERE report_id = $1 AND report_version = $2 AND recipients = $3::jsonb AND succeeded AND created_at >= $4)`,
		r.id, r.version, string(recipients), now.Add(-5*time.Minute)).Scan(&recent); err != nil {
		return fmt.Errorf("debriefs: reading the report's emails: %w", err)
	}
	if recent {
		return refuse("This report was just sent to those recipients.")
	}
	subject := values["subject"]
	if subject == "" {
		subject = "Weekly Debrief Report — " + start.Format("2 Jan") + " to " + end.Format("2 Jan 2006")
	}
	pdf, err := s.makePDF(ctx, r, start, end)
	if err != nil {
		return err
	}
	slug := notAlphanumeric.ReplaceAllString(r.scopeID, "_")
	attachment := notifymail.Attachment{Content: base64.StdEncoding.EncodeToString(pdf),
		Filename: fmt.Sprintf("Edify_%s_Weekly_Debrief_%s_%s_to_%s.pdf", r.fileScope(), slug[:min(40, len(slug))],
			start.Format(time.DateOnly), end.Format(time.DateOnly))}
	id := cuid.New()
	if _, err := s.write(ctx, `INSERT INTO weekly_debrief_report_distribution (id, created_at, updated_at, report_id, sent_by_user_id, recipients, subject, report_version, succeeded)
VALUES ($1, $2, $2, $3, $4, $5::jsonb, $6, $7, false)`, id, now, r.id, p.UserID, string(recipients), subject, r.version); err != nil {
		return fmt.Errorf("debriefs: recording the report's email: %w", err)
	}
	failure := ""
	// Without a provider the email is accepted and goes nowhere, as the
	// existing mailer's console does.
	if s.saves.mail != nil && s.saves.mail.Configured() {
		refused := 0
		for i, recipient := range to {
			sent := s.saves.mail.Deliver(ctx, notifymail.Message{To: recipient, Subject: subject,
				Text: "Please find the weekly debrief report attached.", Attachments: []notifymail.Attachment{attachment}},
				fmt.Sprintf("weekly-debrief-%s-%d", id, i))
			if !sent.Accepted {
				refused++
			}
		}
		if refused > 0 {
			failure = fmt.Sprintf("%d of %d recipients were not accepted by the mail provider.", refused, len(to))
		}
	}
	// What was sent is recorded even if the reader has gone.
	if _, err := s.write(context.WithoutCancel(ctx), `UPDATE weekly_debrief_report_distribution SET succeeded = $2, error = NULLIF($3, ''), updated_at = $4 WHERE id = $1`, id, failure == "", failure, s.now()); err != nil {
		return fmt.Errorf("debriefs: recording the report's email: %w", err)
	}
	if failure != "" {
		if s.saves.logger != nil {
			s.saves.logger.ErrorContext(ctx, "the weekly report's email failed", "distribution", id, "error", failure)
		}
		return refuse("The report could not be emailed. The failure has been recorded and sending can be retried.")
	}
	return nil
}

// WeeklyPDF is the PDF download of the report the reader sees.
func (s *Service) WeeklyPDF(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
	if !rules.Weekly.Pages[p.ActiveRole] {
		return "", nil, true, pagegate.ErrNotAvailable
	}
	if s.saves == nil {
		return "", nil, false, nil
	}
	start, end := weekBounds(weekAnchor(query.Get("week")), day(s.now().In(zone)))
	report, err := s.visibleReport(ctx, p, start)
	if err != nil {
		return "", nil, true, err
	}
	if report == nil {
		return "", nil, true, workbook.BadRequest("No report is available for that week.")
	}
	body, err := s.makePDF(ctx, report, start, end)
	name := fmt.Sprintf("Edify_%s_Weekly_Debrief_%s_to_%s.pdf", report.fileScope(), start.Format(time.DateOnly), end.Format(time.DateOnly))
	return name, body, true, err
}

// makePDF is generate_pdf: the report's bytes from its locked snapshot, their
// checksum kept with it.
func (s *Service) makePDF(ctx context.Context, r *weeklyReport, start, end time.Time) ([]byte, error) {
	now := s.now()
	body := r.pdf(start, end, now)
	sum := sha256.Sum256(body)
	if _, err := s.write(ctx, `UPDATE weekly_debrief_report SET pdf_checksum = $2, pdf_generated_at = $3, updated_at = $3
WHERE id = $1`, r.id, hex.EncodeToString(sum[:]), now); err != nil {
		return nil, fmt.Errorf("debriefs: recording the report's PDF: %w", err)
	}
	return body, nil
}

// pdfWidth is a line's most characters at the document's text size.
const pdfWidth = 100

// pdf is pdf_bytes: the report's sections in the existing document's order
// and words.
func (r *weeklyReport) pdf(start, end, now time.Time) []byte {
	var d pdfdoc.Doc
	text := func(line string) {
		for _, l := range pdfdoc.Wrap(line, pdfWidth) {
			d.Text(l)
		}
	}
	title := "Weekly Country Debrief Report"
	if r.scope == "pl_team" {
		title = "Weekly Team Debrief Report"
	}
	d.Title("Edify " + title)
	text(fmt.Sprintf("Reporting week %s - %s  -  Version %d  -  Generated %s", start.Format("2 Jan"), end.Format("2 Jan 2006"),
		r.version, now.In(zone).Format("2 Jan 2006")))

	figure := func(key string) int {
		if v := r.snapshot.RawTotals[key]; v != nil {
			return *v
		}
		return 0
	}
	d.Heading("Week at a Glance")
	if r.scope == "pl_team" {
		text(fmt.Sprintf("Team reporting: %d of %d", figure("reporting"), figure("members")))
	} else {
		text(fmt.Sprintf("PL reports included: %d - missing: %d", figure("pl_reports_included"), figure("pl_reports_missing")))
	}
	worked := figure("direct_debriefs")
	if r.snapshot.RawTotals["activities_worked"] != nil {
		worked = figure("activities_worked")
	}
	text(fmt.Sprintf("Debriefs submitted: %d   Activities worked on: %d   Schools supported: %d", figure("debriefs"), worked,
		figure("schools_supported")))
	if len(r.snapshot.MissingTeams) > 0 {
		d.Heading("Data Completeness")
		for _, m := range r.snapshot.MissingTeams {
			text("- " + m.PL + ": team report " + m.Status)
		}
	}
	for _, group := range [][2]string{{"challenge", "Key Challenges"}, {"suggestion", "Staff Suggestions"}, {"positive", "What Worked Well"}} {
		drawn := false
		for _, c := range r.snapshot.Clusters {
			if c.Kind != group[0] {
				continue
			}
			if !drawn {
				d.Heading(group[1])
				drawn = true
			}
			for _, line := range c.pdfLines() {
				text(line)
			}
		}
	}
	if r.scope == "pl_team" && len(r.snapshot.Team) > 0 {
		d.Heading("Team Submission Status")
		for _, m := range r.snapshot.Team {
			state := "NOT submitted"
			if m.Submitted {
				state = "submitted"
			}
			text("- " + m.Name + ": " + state)
		}
	}
	if r.commentary != "" {
		d.Heading("Leadership Commentary")
		for _, line := range strings.Split(r.commentary, "\n") {
			text(line)
		}
	}
	signed := "Draft - not yet signed"
	if r.signedAt != nil {
		signed = "Signed and finalized " + r.signedAt.UTC().Format("2 Jan 2006 15:04")
	}
	return d.Bytes("Edify Planning & Monitoring  -  " + signed + "  -  Internal use")
}

func (c reportCluster) pdfLines() []string {
	name := c.Label
	if word, ok := trendWords[c.Trend]; ok {
		name += "  [" + word + "]"
	}
	bits := []string{fmt.Sprintf("%d mention(s)", c.Mentions), fmt.Sprintf("%d staff", c.UniqueStaff),
		fmt.Sprintf("%d school(s)", c.SchoolsAffected)}
	if len(c.Districts) > 0 {
		bits = append(bits, "districts: "+strings.Join(c.Districts[:min(4, len(c.Districts))], ", "))
	}
	if len(c.Teams) > 0 {
		bits = append(bits, "teams: "+strings.Join(c.Teams[:min(4, len(c.Teams))], ", "))
	}
	lines := []string{name, strings.Join(append(bits, "confidence: "+c.Confidence), " - ")}
	for _, src := range c.Sources[:min(2, len(c.Sources))] {
		lines = append(lines, `  "`+src.Excerpt+`"`)
	}
	return lines
}
