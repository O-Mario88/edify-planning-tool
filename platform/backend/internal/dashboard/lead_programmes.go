package dashboard

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programmerollout"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// The Programme Lead dashboard's Programmes and Collaboration views
// (pl_dashboard_service.programmes_view, collaboration_view). The schools
// needing urgent attention are drawn under Programmes by internal/leaddesk,
// which also sends them.

const rolloutPath = "/programme-rollout"

func (s *Service) leadProgrammes(ctx context.Context, c *leadCtx, figures pulse, query url.Values) ([]*screensv1.PageBlock, error) {
	rollout, err := s.selfAssessment(ctx, c, figures)
	if err != nil {
		return nil, err
	}
	fields, err := programmerollout.NewService(s.db, s.now).ForDashboard(ctx, c.p.StaffProfileID, c.p.UserID, c.fy, c.now)
	if err != nil {
		return nil, err
	}
	work, err := s.monthlyWork(ctx, c)
	if err != nil {
		return nil, err
	}
	blocks := []*screensv1.PageBlock{rollout, completionTable(c, work, query), s.deliveryMix(figures, work, fields.SchoolsTrained), spiritual(fields)}
	blocks = append(blocks, scoresByCluster(fields, query)...)
	return append(blocks, execution(c, work, query)...), nil
}

// selfAssessment is ssa_rollout: each portfolio school once, in the first
// state it reaches.
func (s *Service) selfAssessment(ctx context.Context, c *leadCtx, figures pulse) (*screensv1.PageBlock, error) {
	var submitted, scheduled int
	if err := s.db.QueryRow(ctx, `WITH held AS (SELECT DISTINCT school_id, verification_status FROM ssa_record WHERE school_id = ANY($1) AND fy = $2
  AND deleted_at IS NULL AND verification_status IN ('confirmed', 'pending'))
SELECT (SELECT count(*) FROM held h WHERE h.verification_status = 'pending'
          AND NOT EXISTS (SELECT 1 FROM held x WHERE x.school_id = h.school_id AND x.verification_status = 'confirmed')),
  (SELECT count(DISTINCT a.school_id) FROM activity a WHERE a.fy = $2 AND a.deleted_at IS NULL AND a.school_id = ANY($1)
     AND a.activity_type = ANY($3) AND a.status = ANY($4) AND `+workcount.Dated("a")+` AND a.school_id NOT IN (SELECT school_id FROM held))`,
		c.schoolRef, c.fy, rules.Lead.SSACollectionTypes, workcount.Rules.Planned).Scan(&submitted, &scheduled); err != nil {
		return nil, fmt.Errorf("dashboard: the self-assessment rollout: %w", err)
	}
	metric := func(label, value, helper string) *screensv1.PageMetric {
		return &screensv1.PageMetric{Label: label, Value: value, Helper: helper, Href: rolloutPath + "?view=ssa&fy=" + c.fy}
	}
	strip := pagedraw.Strip("School self-assessment rollout",
		metric("Confirmed", comma(figures.confirmed)+" / "+comma(c.portfolio), fmt.Sprintf("%d%% of schools", share(figures.confirmed, c.portfolio))),
		metric("Awaiting verification", comma(submitted), "submitted to Impact Assessment"),
		metric("Collection planned", comma(scheduled), "SSA work in the plan"),
		metric("Not yet planned", comma(max(c.portfolio-figures.confirmed-submitted-scheduled, 0)), "no SSA and no collection planned"))
	strip.GetStrip().Subtitle = "Your portfolio's schools this financial year, each counted once in the furthest state it has reached · FY " + c.fy
	return strip, nil
}

// monthlyFigures is the team's year of work: per person and month the plans
// and those completed, and per activity type the year's totals.
type monthlyFigures struct {
	start    time.Time
	names    []string
	planned  [][12]int
	done     [][12]int
	others   [12]int
	families []struct{ planned, done int }
	total    int
}

// monthlyWork reads delivery_by_month, planning_progress_by_member and
// type_counts in one grouped read of _team_acts.
func (s *Service) monthlyWork(ctx context.Context, c *leadCtx) (monthlyFigures, error) {
	year, err := strconv.Atoi(c.fy)
	if err != nil {
		return monthlyFigures{}, fmt.Errorf("dashboard: the year %q: %w", c.fy, err)
	}
	out := monthlyFigures{start: time.Date(year-1, time.October, 1, 0, 0, 0, 0, time.UTC),
		families: make([]struct{ planned, done int }, len(rules.Lead.DeliveryFamilies))}
	at := map[string]int{}
	add := func(name string, ids ...string) {
		for _, id := range ids {
			if id != "" {
				at[id] = len(out.names)
			}
		}
		out.names = append(out.names, name)
	}
	me := c.p.Name
	if me == "" {
		me = "My work"
	}
	add(me+" (you)", c.ownIDs...)
	for _, o := range c.team {
		add(o.name, o.ids()...)
	}
	out.planned, out.done = make([][12]int, len(out.names)), make([][12]int, len(out.names))
	list, err := s.db.Query(ctx, `SELECT a.activity_type, date_trunc('month', a.planned_date)::date, COALESCE(NULLIF(a.responsible_staff_id, ''), a.monitored_by_staff_id, ''),
  count(*) FILTER (WHERE a.status = ANY($4) AND `+workcount.Dated("a")+`), count(*) FILTER (WHERE a.status = ANY($5))
FROM activity a WHERE a.fy = $1 AND a.deleted_at IS NULL AND (a.responsible_staff_id = ANY($2) OR a.school_id = ANY($3)) GROUP BY 1, 2, 3`,
		c.fy, slices.Concat(c.teamIDs, c.ownIDs), c.schoolRef, workcount.Rules.Planned, rules.Lead.CompletedStatuses)
	if err != nil {
		return out, fmt.Errorf("dashboard: the team's year of work: %w", err)
	}
	defer list.Close()
	last := len(rules.Lead.DeliveryFamilies) - 1
	for list.Next() {
		var kind, who string
		var month *time.Time
		var planned, done int
		if err := list.Scan(&kind, &month, &who, &planned, &done); err != nil {
			return out, fmt.Errorf("dashboard: the team's year of work: %w", err)
		}
		family := last
		for i, f := range rules.Lead.DeliveryFamilies {
			if slices.Contains(f.Types, kind) {
				family = i
				break
			}
		}
		out.families[family].planned += planned
		out.families[family].done += done
		out.total += planned
		if month == nil {
			continue
		}
		slot := (month.Year()-out.start.Year())*12 + int(month.Month()-out.start.Month())
		if slot < 0 || slot > 11 {
			continue
		}
		person, known := at[who]
		if !known {
			out.others[slot] += done
			continue
		}
		out.planned[person][slot] += planned
		out.done[person][slot] += done
	}
	return out, list.Err()
}

func (m monthlyFigures) month(slot int, layout string) string {
	return m.start.AddDate(0, slot, 0).Format(layout)
}

// completionTable is Monthly completion by team member: completed over
// planned in the latest six months begun. A dash is a month with no plans.
func completionTable(c *leadCtx, m monthlyFigures, query url.Values) *screensv1.PageBlock {
	var shown []int
	for slot := range 12 {
		if !m.start.AddDate(0, slot, 0).After(c.today) {
			shown = append(shown, slot)
		}
	}
	shown = shown[max(len(shown)-6, 0):]
	headings := []string{"Team member"}
	for _, slot := range shown {
		headings = append(headings, m.month(slot, "Jan 06"))
	}
	t := pagedraw.Table("Monthly completion by team member", "No planned work in this reporting period. Monthly completion appears once you or a "+
		"supervised officer has planned activities.", headings...)
	t.Subtitle = "Completed ÷ planned activities in each month · latest six elapsed months in FY " + c.fy +
		" · includes the current month’s plans · field execution, not IA-verified"
	any := false
	for i, name := range m.names {
		cells := []string{name}
		for _, slot := range shown {
			text := "—"
			if n := m.planned[i][slot]; n > 0 {
				any = true
				text = fmt.Sprintf("%d%%", share(m.done[i][slot], n))
			}
			cells = append(cells, text)
		}
		t.Rows = append(t.Rows, pagedraw.Row(cells...))
	}
	if !any {
		t.Rows = nil
	}
	return pagedraw.Paged(t, query, "completion_page")
}

// deliveryMix is Training and delivery: completed of planned per family.
func (s *Service) deliveryMix(figures pulse, m monthlyFigures, trained int) *screensv1.PageBlock {
	var items []*screensv1.PagePanelItem
	for i, f := range rules.Lead.DeliveryFamilies {
		n := m.families[i]
		if i == len(rules.Lead.DeliveryFamilies)-1 && n.planned == 0 {
			continue
		}
		meter := &screensv1.PageMeter{Label: f.Label, Value: fmt.Sprintf("%d of %d · Not planned", n.done, n.planned)}
		if n.planned > 0 {
			pct := min(share(n.done, n.planned), 100)
			meter.Value, meter.Fraction = fmt.Sprintf("%d of %d · %d%% done", n.done, n.planned, pct), float64(pct)/100
		}
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Meter{Meter: meter}})
	}
	return pagedraw.Card("Training and delivery", fmt.Sprintf("%d of %d trainings delivered · %s schools trained · completed of planned by family",
		figures.delivered, figures.trainingsPlanned, comma(trained)), append(items, pagedraw.Links("Trainings", rolloutPath+"?view=trainings"))...)
}

func plainNumber(v float64) string { return strconv.FormatFloat(math.Abs(v), 'f', -1, 64) }

// spiritual is Spiritual transformation: the pair's confirmed scores against
// the cycle before.
func spiritual(f programmerollout.LeadDashboard) *screensv1.PageBlock {
	subtitle := "Christlike Behaviour and Exposure to the Word of God"
	if f.Latest != "" {
		subtitle = "FY " + f.Latest + " confirmed SSA"
		if f.Prev != "" {
			subtitle += " against FY " + f.Prev
		}
	}
	var list []*screensv1.PageDataRow
	for _, x := range f.Spiritual {
		r := &screensv1.PageDataRow{Label: x.Label + " (" + x.Code + ")", Value: "No confirmed SSA", Meta: "No previous cycle to compare"}
		if x.Score != nil {
			r.Value = strconv.FormatFloat(*x.Score, 'f', 1, 64) + " / 10"
		}
		if x.Delta != nil {
			switch {
			case *x.Delta > 0:
				r.Meta = "Up " + plainNumber(*x.Delta) + " on the previous cycle"
			case *x.Delta < 0:
				r.Meta = "Down " + plainNumber(*x.Delta) + " on the previous cycle"
			default:
				r.Meta = "No change on the previous cycle"
			}
		}
		list = append(list, r)
	}
	return pagedraw.Card("Spiritual transformation", subtitle, rows(list...), pagedraw.Links("Spiritual", rolloutPath+"?view=spiritual"))
}

// scoresByCluster is SSA Intelligence: a table per district.
func scoresByCluster(f programmerollout.LeadDashboard, query url.Values) []*screensv1.PageBlock {
	const title, subtitle = "SSA Intelligence", "By cluster, latest confirmed cycle (score out of 10)"
	if len(f.Clusters) == 0 {
		return []*screensv1.PageBlock{pagedraw.Card(title, subtitle, pagedraw.Text("No verified SSA in your clusters yet.", ""))}
	}
	score := func(v *float64) string {
		if v == nil {
			return "—"
		}
		return strconv.FormatFloat(*v, 'f', 1, 64)
	}
	var out []*screensv1.PageBlock
	var t *screensv1.PageTable
	district := ""
	flush := func() {
		if t != nil {
			t.Count = fmt.Sprintf("%d %s", len(t.Rows), words(len(t.Rows), "cluster", "clusters"))
			out = append(out, pagedraw.Paged(t, query, fmt.Sprintf("pl_ssa_district_%d", len(out)+1)))
		}
	}
	for _, r := range f.Clusters {
		if t == nil || r.District != district {
			flush()
			district = r.District
			t = pagedraw.Table(title+" · "+district, "", slices.Concat([]string{"Cluster"}, f.Codes, []string{"Overall"})...)
			t.Subtitle = subtitle
		}
		cells := []string{r.Name}
		for _, v := range r.Scores {
			cells = append(cells, score(v))
		}
		t.Rows = append(t.Rows, pagedraw.Row(append(cells, score(r.Overall))...))
	}
	flush()
	return out
}

// execution is Team Execution Progress: completed work by month per person,
// and the share of the year's plan done so far.
func execution(c *leadCtx, m monthlyFigures, query url.Values) []*screensv1.PageBlock {
	const title = "Team Execution Progress"
	subtitle := "Completed work by month for you and each officer you supervise, with the share of the year's plan done · field execution, not IA-verified"
	people, done := m.names, m.done
	if m.others != [12]int{} {
		people = append(slices.Clone(people), "Others (at portfolio schools)")
		done = append(slices.Clone(done), m.others)
	}
	chart := &screensv1.PageChart{Title: title, Subtitle: subtitle, AxisTitle: "Completed activities"}
	headings := []string{"Team member"}
	totals, running, any := []string{"Share of plan done"}, 0, false
	for slot := range 12 {
		month := m.month(slot, "Jan")
		chart.Categories, headings = append(chart.Categories, month), append(headings, month)
		high := 0
		for _, row := range done {
			high = max(high, row[slot])
			running += row[slot]
		}
		chart.Max = max(chart.Max, float64(high))
		any = any || high > 0
		totals = append(totals, fmt.Sprintf("%d%%", min(share(running, m.total), 100)))
	}
	if !any {
		return []*screensv1.PageBlock{pagedraw.Card(title, subtitle, pagedraw.Text("No completed work this year yet. Completed activities appear here "+
			"month by month as your team delivers.", ""))}
	}
	t := pagedraw.Table("Completed work by month", "", headings...)
	for i, name := range people {
		series := &screensv1.PageSeries{Name: name}
		cells := []string{name}
		for slot := range 12 {
			series.Values = append(series.Values, float64(done[i][slot]))
			cells = append(cells, fmt.Sprint(done[i][slot]))
		}
		chart.Series = append(chart.Series, series)
		t.Rows = append(t.Rows, pagedraw.Row(cells...))
	}
	t.Rows = append(t.Rows, pagedraw.Row(totals...))
	return []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Chart{Chart: chart}}, pagedraw.Paged(t, query, "execution_page")}
}

// ── Collaboration ───────────────────────────────────────────────────────────

func (s *Service) leadCollaboration(ctx context.Context, c *leadCtx, figures pulse, query url.Values) ([]*screensv1.PageBlock, error) {
	regional, err := s.regionalLead(ctx, c, query)
	if err != nil {
		return nil, err
	}
	director, err := s.countryDirector(ctx, c, figures, query)
	if err != nil {
		return nil, err
	}
	partners, err := s.trainingPartners(ctx, c)
	if err != nil {
		return nil, err
	}
	visits, err := s.visitRequests(ctx, c)
	if err != nil {
		return nil, err
	}
	return append(append([]*screensv1.PageBlock{regional, director}, partners...), visits), nil
}

// regionalLead is the Regional Lead's training feedback and coaching waiting
// for the lead's acknowledgement.
func (s *Service) regionalLead(ctx context.Context, c *leadCtx, query url.Values) (*screensv1.PageBlock, error) {
	feedback, coaching, err := s.regionalNotes(ctx, c)
	if err != nil {
		return nil, err
	}
	t := pagedraw.Table("Regional Lead", "Nothing from the Regional Lead is waiting on you. Feedback on your team's trainings and coaching the Regional "+
		"Lead shares with you appear here to acknowledge.", "Item", "Kind", "Date", "Action")
	t.Subtitle = fmt.Sprintf("%d training feedback · %d coaching for you, waiting for your acknowledgement", feedback, coaching)
	t.HeaderLink = &screensv1.PageLink{Text: "Training Feedback", Href: rules.Lead.CardURLs["training_feedback"]}
	t.FooterLink = &screensv1.PageLink{Text: "Regional Lead Coaching", Href: rules.Lead.CardURLs["regional_coaching"]}
	if c.p.StaffProfileID != "" {
		list, err := s.db.Query(ctx, `SELECT id, kind, subject, recommendation, held_on FROM (
  SELECT id, kind, COALESCE(subject, '') subject, COALESCE(recommendation, '') recommendation, held_on, feedback_shared_at,
    row_number() OVER (PARTITION BY kind ORDER BY feedback_shared_at DESC) n
  FROM cce_regional_engagement WHERE kind IN ('training_observation', 'pl_coaching') AND feedback_shared_at IS NOT NULL
  AND acknowledged_at IS NULL AND program_lead_ids @> ARRAY[$1]::varchar[]) x
WHERE n <= $2 ORDER BY kind DESC, feedback_shared_at DESC`, c.p.StaffProfileID, rules.Lead.ListRows)
		if err != nil {
			return nil, fmt.Errorf("dashboard: the Regional Lead's notes: %w", err)
		}
		defer list.Close()
		for list.Next() {
			var id, kind, subject, advice string
			var held *time.Time
			if err := list.Scan(&id, &kind, &subject, &advice, &held); err != nil {
				return nil, fmt.Errorf("dashboard: a Regional Lead's note: %w", err)
			}
			label, when, act, base := "Coaching conversation", "Held ", "Acknowledge", rules.Lead.CardURLs["regional_coaching"]
			if kind == "training_observation" {
				label, when, act, base = "Training feedback", "Observed ", "Review", rules.Lead.CardURLs["training_feedback"]
				if words := rules.Lead.Recommendations[advice]; words != "" {
					subject += " · " + words
				}
			}
			t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: subject, Strong: true}, {Text: label},
				{Text: when + shortDay(held)}, actions(button(act, base+"/"+id, true))}})
		}
		if err := list.Err(); err != nil {
			return nil, fmt.Errorf("dashboard: the Regional Lead's notes: %w", err)
		}
	}
	return pagedraw.Paged(t, query, "regional_rows_page"), nil
}

func brief(s string) string {
	if r := []rune(s); len(r) > 160 {
		return string(r[:160])
	}
	return s
}

// countryDirector is the Director's flags to answer, the lead's escalations
// awaiting a decision, and those delegated back.
func (s *Service) countryDirector(ctx context.Context, c *leadCtx, figures pulse, query url.Values) (*screensv1.PageBlock, error) {
	t := pagedraw.Table("Country Director", "No open flags or escalations with the Country Director.", "Item", "Kind", "Status", "Action")
	add := func(subject, detail, kind, status string, danger bool, label, href string) {
		if detail != "" {
			subject += " · " + detail
		}
		state := &screensv1.PageCell{Text: status}
		if danger {
			state.Badge, state.Tone = true, "danger"
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: subject, Strong: true}, {Text: kind}, state, actions(button(label, href, false))}})
	}
	list, err := s.db.Query(ctx, `SELECT COALESCE(NULLIF(scope_name, ''), 'Quality flag'), COALESCE(note, ''), COALESCE(due_date, ''), status FROM cd_flag
WHERE assigned_to_user_id = $1 AND status IN ('open', 'acknowledged') ORDER BY due_date ASC, created_at ASC LIMIT 50`, c.p.UserID)
	if err != nil {
		return nil, fmt.Errorf("dashboard: the Director's flags: %w", err)
	}
	defer list.Close()
	flags, late := 0, 0
	for list.Next() {
		var subject, note, due, status string
		if err := list.Scan(&subject, &note, &due, &status); err != nil {
			return nil, fmt.Errorf("dashboard: a Director's flag: %w", err)
		}
		flags++
		words, danger := rules.Lead.FlagStatuses[status], false
		if day, err := time.Parse(time.DateOnly, first10(due)); err == nil {
			words, danger = "Due "+shortDay(&day), day.Before(c.today)
		}
		if danger {
			late++
		}
		add(subject, brief(note), "Quality flag", words, danger, "Answer", rules.Lead.CardURLs["quality_flags"])
	}
	if err := list.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: the Director's flags: %w", err)
	}
	raised := rules.Lead.CardURLs["escalations"] + "#esc-raised"
	for i, e := range figures.escalations.Raised {
		if i < rules.Lead.ListRows {
			add(e.Subject, "", "Escalation", fmt.Sprintf("%s · %dd open", rules.Lead.EscalationStatuses[e.Status], e.AgeDays), e.Overdue, "View", raised)
		}
	}
	for _, e := range figures.escalations.Delegated {
		add(e.Subject, brief(e.Note), "Delegated back", "Yours to act on", true, "Act", raised)
	}
	t.Subtitle = fmt.Sprintf("%d %s to answer", flags, words(flags, "flag", "flags"))
	if late > 0 {
		t.Subtitle += fmt.Sprintf(" (%d overdue)", late)
	}
	waiting := figures.escalations.RaisedOpen
	t.Subtitle += fmt.Sprintf(" · %d %s awaiting a decision · %d delegated back", waiting, words(waiting, "escalation", "escalations"), figures.escalations.DelegatedBack)
	t.HeaderLink = &screensv1.PageLink{Text: "Quality Flags", Href: rules.Lead.CardURLs["quality_flags"]}
	t.FooterLink = &screensv1.PageLink{Text: "Escalations", Href: rules.Lead.CardURLs["escalations"]}
	return pagedraw.Paged(t, query, "cd_rows_page"), nil
}

// trainingPartners is the partner work the team monitors this year
// (partner_delivery) and the engagements the lead recorded with them.
func (s *Service) trainingPartners(ctx context.Context, c *leadCtx) ([]*screensv1.PageBlock, error) {
	var planned, delivered, partners int
	if err := s.db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE a.status = ANY($4)), count(DISTINCT a.assigned_partner_id)
FROM activity a WHERE a.fy = $1 AND a.deleted_at IS NULL AND a.delivery_type = 'partner' AND `+ownedBy("$2")+`
AND a.status = ANY($3) AND `+workcount.Dated("a"), c.fy, c.teamIDs, workcount.Rules.Planned, rules.Lead.CompletedStatuses).
		Scan(&planned, &delivered, &partners); err != nil {
		return nil, fmt.Errorf("dashboard: the partners' work: %w", err)
	}
	late, err := s.partnerLate(ctx, c)
	if err != nil {
		return nil, err
	}
	invoices, err := s.invoicesToConfirm(ctx, c)
	if err != nil {
		return nil, err
	}
	strip := pagedraw.Strip("Training partners",
		&screensv1.PageMetric{Label: "Delivered", Value: fmt.Sprintf("%d / %d", delivered, planned), Href: rules.Lead.CardURLs["partner_oversight"],
			Helper: fmt.Sprintf("by %d %s", partners, words(partners, "partner", "partners"))},
		&screensv1.PageMetric{Label: "Late", Value: fmt.Sprint(late), Helper: "past the planned date"},
		&screensv1.PageMetric{Label: "Invoices to confirm", Value: fmt.Sprint(invoices), Helper: "against the plan"})
	strip.GetStrip().Subtitle = "Partner-delivered work your team monitors · FY " + c.fy

	var recorded, engaged, due int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE fy = $2), count(DISTINCT partner_id) FILTER (WHERE fy = $2),
  count(*) FILTER (WHERE follow_up_due <= $3 AND follow_up_done_at IS NULL) FROM partner_engagement WHERE author_id = $1`,
		c.p.UserID, c.fy, c.today).Scan(&recorded, &engaged, &due); err != nil {
		return nil, fmt.Errorf("dashboard: the lead's partner engagements: %w", err)
	}
	items := []*screensv1.PagePanelItem{pagedraw.Facts("Engagements recorded", fmt.Sprint(recorded), "Partners engaged", fmt.Sprint(engaged), "Follow-ups due", fmt.Sprint(due))}
	list, err := s.db.Query(ctx, `SELECT e.id, e.partner_id, COALESCE(p.name, ''), e.kind, COALESCE(e.subject, ''), e.held_on FROM partner_engagement e
JOIN partner p ON p.id = e.partner_id WHERE e.author_id = $1 AND e.fy = $2 ORDER BY e.held_on DESC, e.created_at DESC LIMIT $3`, c.p.UserID, c.fy, latestShown)
	if err != nil {
		return nil, fmt.Errorf("dashboard: the latest partner engagements: %w", err)
	}
	defer list.Close()
	links := &screensv1.PageLinks{}
	for list.Next() {
		var id, partner, name, kind, subject string
		var held time.Time
		if err := list.Scan(&id, &partner, &name, &kind, &subject, &held); err != nil {
			return nil, fmt.Errorf("dashboard: a partner engagement: %w", err)
		}
		caption := []string{shortDay(&held), rules.Lead.PartnerKinds[kind]}
		if subject != "" {
			caption = append(caption, subject)
		}
		links.Links = append(links.Links, &screensv1.PageLink{Text: name, Caption: strings.Join(caption, " · "),
			Href: "/partners/" + partner + "?engagement=" + url.QueryEscape(id)})
	}
	if err := list.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: the latest partner engagements: %w", err)
	}
	if len(links.Links) > 0 {
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: links}})
	}
	if invoices > 0 {
		items = append(items, pagedraw.Links("Confirm partner invoices in Fund Approvals", "/fund-approvals"))
	}
	return []*screensv1.PageBlock{strip, pagedraw.Card("Partner engagements", "The meetings and follow-ups you recorded with training partners",
		append(items, pagedraw.Links("Partner Oversight", rules.Lead.CardURLs["partner_oversight"]))...)}, nil
}

// visitRequests is who asked to visit the lead's schools and their officers'.
func (s *Service) visitRequests(ctx context.Context, c *leadCtx) (*screensv1.PageBlock, error) {
	var mine, team int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE approval_owner_id = ANY($1)), count(*) FILTER (WHERE approval_owner_id = ANY($2))
FROM activity WHERE deleted_at IS NULL AND status = 'awaiting_owner_approval'`, c.ownIDs, c.teamStaff).Scan(&mine, &team); err != nil {
		return nil, fmt.Errorf("dashboard: the visit requests: %w", err)
	}
	return pagedraw.Card("Visit requests", "Visits the Country Director, Impact Assessment or finance asked to make",
		pagedraw.Facts("Into your schools, for you to decide", fmt.Sprint(mine), "Into your officers' schools", fmt.Sprint(team)),
		pagedraw.Links("Visit requests", "/planning/visit-requests")), nil
}
