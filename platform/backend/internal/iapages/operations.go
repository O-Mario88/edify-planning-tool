package iapages

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/debriefs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	fieldOfficer = "CCEO"
	// activityFrom joins what reach reads: school `s` and cluster `cl`.
	activityFrom = "FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id"
)

// opsDetail is the Operations view round its action centre: the verification
// queue before it, the three detail sections after.
type opsDetail struct {
	queue *screensv1.PageBlock
	rest  []*screensv1.PageBlock
}

// weekStart is _ia_week_window's Monday: the server's (UTC) midnight.
func weekStart(now time.Time) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), now.Day()-(int(now.Weekday())+6)%7, 0, 0, 0, 0, time.UTC)
}

// operationsDetail is _ia_operations_context as partials/ia/operations.html
// draws it.
func (s *Service) operationsDetail(ctx context.Context, p auth.Principal, scope schooldirectory.Scope, where string, args []any, h header, ops operations, query url.Values, now time.Time) (opsDetail, error) {
	var d opsDetail
	sla, err := s.slaLine(ctx, where, args, now)
	if err != nil {
		return d, err
	}
	if d.queue, err = s.queueTable(ctx, p, where, args, sla, now); err != nil {
		return d, err
	}
	trend, err := s.weeklyFlow(ctx, where, args, now)
	if err != nil {
		return d, err
	}
	leaders, err := s.leadershipBlocks(ctx, scope, where, args, query, now)
	if err != nil {
		return d, err
	}
	quality, err := s.qualityBlocks(ctx, scope, where, args, h, ops, now)
	if err != nil {
		return d, err
	}
	stuck, err := s.stuckBlocks(ctx, p, where, args, now)
	if err != nil {
		return d, err
	}
	d.rest = append(d.rest, pagedraw.Card("Activities and verification performance",
		"Current FY activity delivery and verification across every region, district, CCEO and Program Lead."), trend)
	d.rest = slices.Concat(d.rest, leaders, quality, stuck)
	return d, nil
}

// slaLine is verification_sla: this week's certifications decided within the
// limit of being submitted.
func (s *Service) slaLine(ctx context.Context, where string, args []any, now time.Time) (string, error) {
	n := len(args)
	var within, measured int
	if err := s.db.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FILTER (WHERE h.verified_at - a.submitted_to_ia_at <= make_interval(hours => $%d)), count(*)
FROM ia_verification_history h JOIN activity a ON a.id = h.activity_id LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id
WHERE a.deleted_at IS NULL AND (%s) AND a.submitted_to_ia_at IS NOT NULL AND h.verified_at >= $%d AND h.verified_at <= $%d`, n+1, where, n+2, n+3),
		append(slices.Clone(args), verificationSLAHours, weekStart(now), now)...).Scan(&within, &measured); err != nil {
		return "", fmt.Errorf("iapages: measuring the verification SLA: %w", err)
	}
	if measured == 0 {
		return "Within 24-hour SLA: Not yet measured · waiting for a completed cycle", nil
	}
	share := round1(float64(within) / float64(measured) * 100)
	return fmt.Sprintf("Within 24-hour SLA: %.1f%% · %d measured cycles", share, measured), nil
}

// queueTable is Do next: the six records that have waited longest.
func (s *Service) queueTable(ctx context.Context, p auth.Principal, where string, args []any, sla string, now time.Time) (*screensv1.PageBlock, error) {
	queue, qargs := staffQueue(p, where, args)
	rows, err := s.db.Query(ctx, `SELECT a.id, COALESCE(s.name, 'Cluster-wide'), COALESCE(s.school_id, ''), COALESCE(d.name, 'No district'), a.activity_type,
  COALESCE(a.responsible_staff_id, ''), COALESCE(a.submitted_to_ia_at, a.updated_at) `+activityFrom+` LEFT JOIN district d ON d.id = s.district_id
WHERE `+queue+` ORDER BY a.submitted_to_ia_at ASC NULLS LAST, a.updated_at LIMIT 6`, qargs...)
	if err != nil {
		return nil, fmt.Errorf("iapages: reading the verification queue: %w", err)
	}
	defer rows.Close()
	type record struct {
		id, school, code, district, kind, owner string
		since                                   time.Time
	}
	waiting, owners := []record{}, []string{}
	for rows.Next() {
		var r record
		if err := rows.Scan(&r.id, &r.school, &r.code, &r.district, &r.kind, &r.owner, &r.since); err != nil {
			return nil, fmt.Errorf("iapages: reading a waiting record: %w", err)
		}
		waiting = append(waiting, r)
		owners = append(owners, r.owner)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iapages: reading the verification queue: %w", err)
	}
	names, err := staffNames(ctx, s.db, owners)
	if err != nil {
		return nil, err
	}
	t := pagedraw.Table("Verification queue", "Verification queue is clear. Newly submitted activities will appear here automatically.",
		"Record", "School and activity", "Owner", "Waiting", "Action")
	t.Subtitle = "Prioritized by time waiting. Records beyond 24 hours are marked at risk. " + sla
	for _, r := range waiting {
		state := "Pending"
		if now.Sub(r.since).Hours() > verificationSLAHours {
			state = "SLA risk"
		}
		school := r.school
		if r.code != "" {
			school += " · School ID " + r.code
		}
		href := VerificationPath + r.id + "/"
		row := pagedraw.Row("#"+strings.ToUpper(r.id[max(0, len(r.id)-8):])+" · "+state,
			school+" · "+r.district+" · "+labelled(rules.ActivityTypes, r.kind), named(names, r.owner),
			debriefs.Timesince(r.since, now)+" ago · "+r.since.In(zone).Format("02 Jan 2006, 03:04 PM"))
		row.Cells[0].Href = href
		row.Cells = append(row.Cells, &screensv1.PageCell{Actions: []*screensv1.PageAction{{Key: "button", Label: "Review", Enabled: true, Href: href}}})
		t.Rows = append(t.Rows, row)
	}
	return pagedraw.Block(t), nil
}

func labelled(words map[string]string, key string) string { return cmp.Or(words[key], key) }

func named(names map[string]string, id string) string {
	return cmp.Or(names[id], id, "Unassigned")
}

// weeklyFlow is the eight-week activity flow: the year's plans by the week
// they are planned for, and the certifications by the week they were made.
func (s *Service) weeklyFlow(ctx context.Context, where string, args []any, now time.Time) (*screensv1.PageBlock, error) {
	first := weekStart(now).AddDate(0, 0, -49)
	planned, verified := map[string]int{}, map[string]int{}
	read := func(into map[string]int, sql string, args ...any) error {
		rows, err := s.db.Query(ctx, sql, args...)
		if err != nil {
			return fmt.Errorf("iapages: reading the weekly flow: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var week time.Time
			var n int
			if err := rows.Scan(&week, &n); err != nil {
				return fmt.Errorf("iapages: reading a week: %w", err)
			}
			into[week.Format(time.DateOnly)] = n
		}
		return rows.Err()
	}
	n := len(args)
	if err := read(planned, fmt.Sprintf(`SELECT date_trunc('week', a.planned_date)::date, count(*) %s
WHERE a.deleted_at IS NULL AND (%s) AND a.fy = $%d AND NOT COALESCE(a.status = ANY($%d), FALSE) AND a.planned_date >= $%d::date GROUP BY 1`,
		activityFrom, where, n+1, n+2, n+3),
		append(slices.Clone(args), schooldirectory.OperationalFY(now), rules.Dashboard.PerformanceExcludedStatuses, first)...); err != nil {
		return nil, err
	}
	if err := read(verified, fmt.Sprintf(`SELECT date_trunc('week', h.verified_at AT TIME ZONE '%s')::date, count(*)
FROM ia_verification_history h JOIN activity a ON a.id = h.activity_id LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id
WHERE a.deleted_at IS NULL AND (%s) AND h.verified_at >= $%d GROUP BY 1`, homecountry.ZoneName, where, n+1), append(slices.Clone(args), first)...); err != nil {
		return nil, err
	}
	chart := &screensv1.PageChart{Title: "Eight-week activity flow", Subtitle: "Planned work compared with completed verifications", Max: 1}
	plans, checks := &screensv1.PageSeries{Name: "Planned"}, &screensv1.PageSeries{Name: "Verified"}
	for i := range 8 {
		week := first.AddDate(0, 0, 7*i)
		a, b := planned[week.Format(time.DateOnly)], verified[week.Format(time.DateOnly)]
		chart.Categories = append(chart.Categories, week.Format("02 Jan"))
		plans.Values = append(plans.Values, float64(a))
		checks.Values = append(checks.Values, float64(b))
		chart.Max = max(chart.Max, float64(a), float64(b))
	}
	chart.Series = []*screensv1.PageSeries{plans, checks}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Chart{Chart: chart}}, nil
}

// tally is one owner's year: the activity figures and the schools behind
// them. Sets, so a school two people reached counts once in a team.
type tally struct {
	planned, achieved, verified, returned int
	reached, done                         map[string]bool
}

func (t *tally) add(o tally) {
	t.planned += o.planned
	t.achieved += o.achieved
	t.verified += o.verified
	t.returned += o.returned
	t.reached, t.done = union(t.reached, o.reached), union(t.done, o.done)
}

func union(a, b map[string]bool) map[string]bool {
	if a == nil {
		a = make(map[string]bool, len(b))
	}
	for k := range b {
		a[k] = true
	}
	return a
}

// leader is a CCEO or a Program Lead of the roster, with what their own row
// counts.
type leader struct {
	id, user, name string
	lead           bool
	schools        map[string]bool
	tally          tally
}

func (l leader) row(name string) *screensv1.PageRow {
	t := l.tally
	return pagedraw.Row(name, strconv.Itoa(len(l.schools)), strconv.Itoa(len(t.reached)), strconv.Itoa(len(t.done)),
		fmt.Sprintf("%d%%", pyPercent(len(t.done), len(l.schools))), strconv.Itoa(t.planned), strconv.Itoa(t.achieved),
		strconv.Itoa(t.verified), strconv.Itoa(t.returned), fmt.Sprintf("%d%%", pyPercent(t.achieved, t.planned)))
}

// leadershipBlocks is CCEO and Program Lead performance: each lead with the
// team folded in, then each CCEO they supervise.
func (s *Service) leadershipBlocks(ctx context.Context, scope schooldirectory.Scope, where string, args []any, query url.Values, now time.Time) ([]*screensv1.PageBlock, error) {
	people, err := s.leaders(ctx, scope)
	if err != nil {
		return nil, err
	}
	head := pagedraw.Card("CCEO and Program Lead performance", "Each Program Lead's team portfolio, opened into the CCEOs they supervise",
		pagedraw.Facts("CCEOs and Program Leads", strconv.Itoa(len(people))))
	if len(people) == 0 {
		return []*screensv1.PageBlock{pagedraw.Card("CCEO and Program Lead performance", "", textItem("No active CCEOs or Program Leads configured."))}, nil
	}
	owned, err := s.ownerTallies(ctx, where, args, now)
	if err != nil {
		return nil, err
	}
	team, leadOf, err := s.supervision(ctx, people)
	if err != nil {
		return nil, err
	}
	portfolio, err := s.portfolios(ctx, scope, people)
	if err != nil {
		return nil, err
	}
	members := map[string][]leader{}
	leads := []leader{}
	for _, l := range people {
		l.schools = union(nil, portfolio[l.id])
		l.tally.add(owned[l.id])
		if l.user != l.id {
			l.tally.add(owned[l.user])
		}
		if !l.lead {
			members[leadOf[l.id]] = append(members[leadOf[l.id]], l)
			continue
		}
		for _, m := range team[l.id] {
			if m[0] == l.id {
				continue
			}
			l.schools = union(l.schools, portfolio[m[0]])
			l.tally.add(owned[m[0]])
			l.tally.add(owned[m[1]])
		}
		leads = append(leads, l)
	}
	if rest := members[""]; len(rest) > 0 {
		none := leader{name: "No Program Lead"}
		for _, m := range rest {
			none.schools = union(none.schools, m.schools)
			none.tally.add(m.tally)
		}
		leads = append(leads, none)
	}
	blocks := []*screensv1.PageBlock{head}
	for i, l := range leads {
		blocks = append(blocks, l.block(members[l.id], fmt.Sprintf("group_members_page-%d", i+1), query))
	}
	return blocks, nil
}

func (l leader) block(members []leader, param string, query url.Values) *screensv1.PageBlock {
	t := pagedraw.Table(l.name, "No CCEOs supervised yet.", "Leader", "# Schools", "# Planned", "# Achieved", "% Achieved",
		"Planned", "Achieved", "Verified", "Returned", "Performance")
	who := "CCEOs without a supervisor"
	if l.lead {
		who = "Program Lead · Team portfolio"
		t.Rows = append(t.Rows, l.row(l.name+" · Program Lead · lead and team, consolidated"))
	}
	t.Subtitle = fmt.Sprintf("%s · %d %s · %d of %d schools achieved · %d%%", who, len(members), plural(len(members), "CCEO"),
		len(l.tally.done), len(l.schools), pyPercent(len(l.tally.done), len(l.schools)))
	for _, m := range members {
		t.Rows = append(t.Rows, m.row(m.name+" · CCEO · Owned activities"))
	}
	return pagedraw.Paged(t, query, param)
}

// leaders are the CCEOs and Program Leads on staff in the reader's country,
// leads first, then by name.
func (s *Service) leaders(ctx context.Context, scope schooldirectory.Scope) ([]leader, error) {
	args := []any{rules.LeadRole, fieldOfficer}
	where := ""
	if countryBound(scope) {
		args = append(args, scope.CountryID)
		where = " AND sp.user_id IN " + countryUsers(3)
	}
	rows, err := s.db.Query(ctx, `SELECT sp.id, sp.user_id, u.name, COALESCE($1 = ANY(u.roles), FALSE) OR COALESCE(u.active_role, '') = $1
FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
WHERE sp.deleted_at IS NULL AND u.deleted_at IS NULL AND u.status IN ('active', 'pending_invited')
  AND (u.roles && ARRAY[$1, $2]::varchar[] OR u.active_role = ANY(ARRAY[$1, $2]::varchar[]))`+where+` ORDER BY u.name, sp.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("iapages: reading the CCEOs and Program Leads: %w", err)
	}
	defer rows.Close()
	out := []leader{}
	for rows.Next() {
		var l leader
		if err := rows.Scan(&l.id, &l.user, &l.name, &l.lead); err != nil {
			return nil, fmt.Errorf("iapages: reading a CCEO or Program Lead: %w", err)
		}
		out = append(out, l)
	}
	slices.SortStableFunc(out, func(a, b leader) int {
		if a.lead != b.lead {
			if a.lead {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
	})
	return out, rows.Err()
}

// ownerTallies is _ia_activity_rollup and _ia_school_reach_sets by owner,
// from one read grouped by owner and school.
func (s *Service) ownerTallies(ctx context.Context, where string, args []any, now time.Time) (map[string]tally, error) {
	n := len(args)
	rows, err := s.db.Query(ctx, fmt.Sprintf(`SELECT a.responsible_staff_id, a.school_id, count(*), count(*) FILTER (WHERE a.status = ANY($%d)),
  count(*) FILTER (WHERE a.ia_verification_status = 'confirmed'), count(*) FILTER (WHERE a.status = 'returned_by_ia') %s
WHERE a.deleted_at IS NULL AND (%s) AND a.fy = $%d AND NOT COALESCE(a.status = ANY($%d), FALSE) AND a.responsible_staff_id IS NOT NULL GROUP BY 1, 2`,
		n+3, activityFrom, where, n+1, n+2),
		append(slices.Clone(args), schooldirectory.OperationalFY(now), rules.Dashboard.PerformanceExcludedStatuses, rules.Dashboard.AchievedStatuses)...)
	if err != nil {
		return nil, fmt.Errorf("iapages: reading the owners' year: %w", err)
	}
	defer rows.Close()
	out := map[string]tally{}
	for rows.Next() {
		var owner string
		var school *string
		var t tally
		if err := rows.Scan(&owner, &school, &t.planned, &t.achieved, &t.verified, &t.returned); err != nil {
			return nil, fmt.Errorf("iapages: reading an owner's year: %w", err)
		}
		if school != nil {
			t.reached = map[string]bool{*school: true}
			if t.achieved > 0 {
				t.done = map[string]bool{*school: true}
			}
		}
		sum := out[owner]
		sum.add(t)
		out[owner] = sum
	}
	return out, rows.Err()
}

// supervision is each lead's team on staff, as profile and account ids, and
// each person's lead.
func (s *Service) supervision(ctx context.Context, people []leader) (map[string][][2]string, map[string]string, error) {
	leads := []string{}
	for _, l := range people {
		if l.lead {
			leads = append(leads, l.id)
		}
	}
	rows, err := s.db.Query(ctx, `SELECT x.supervisor_id, sp.id, sp.user_id FROM staff_supervisor_assignment x JOIN staff_profile sp ON sp.id = x.supervisee_id
JOIN "user" u ON u.id = sp.user_id WHERE x.supervisor_id = ANY($1) AND sp.deleted_at IS NULL AND u.deleted_at IS NULL
  AND u.status IN ('active', 'pending_invited') ORDER BY x.id`, leads)
	if err != nil {
		return nil, nil, fmt.Errorf("iapages: reading the leads' teams: %w", err)
	}
	defer rows.Close()
	team, leadOf := map[string][][2]string{}, map[string]string{}
	for rows.Next() {
		var lead, id, user string
		if err := rows.Scan(&lead, &id, &user); err != nil {
			return nil, nil, fmt.Errorf("iapages: reading a lead's team: %w", err)
		}
		if !slices.Contains(team[lead], [2]string{id, user}) {
			team[lead] = append(team[lead], [2]string{id, user})
		}
		leadOf[id] = lead
	}
	return team, leadOf, rows.Err()
}

// portfolios are the open schools in scope assigned to each person.
func (s *Service) portfolios(ctx context.Context, scope schooldirectory.Scope, people []leader) (map[string]map[string]bool, error) {
	schools, args := activeSchools(scope)
	ids := make([]string, len(people))
	for i, l := range people {
		ids[i] = l.id
	}
	args = append(args, ids)
	rows, err := s.db.Query(ctx, fmt.Sprintf(`SELECT x.staff_id, x.school_id FROM staff_school_assignment x JOIN school s ON s.id = x.school_id
WHERE x.staff_id = ANY($%d) AND %s`, len(args), schools), args...)
	if err != nil {
		return nil, fmt.Errorf("iapages: reading the portfolios: %w", err)
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var staff, school string
		if err := rows.Scan(&staff, &school); err != nil {
			return nil, fmt.Errorf("iapages: reading a portfolio: %w", err)
		}
		if out[staff] == nil {
			out[staff] = map[string]bool{}
		}
		out[staff][school] = true
	}
	return out, rows.Err()
}

// qualityBlocks is Quality and coverage: the year's SSA, the evidence
// decisions and the data integrity counts.
func (s *Service) qualityBlocks(ctx context.Context, scope schooldirectory.Scope, where string, args []any, h header, ops operations, now time.Time) ([]*screensv1.PageBlock, error) {
	schools, sargs := activeSchools(scope)
	var total, done, scheduled, unclean int
	if err := s.db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE s.current_fy_ssa_status = 'done'),
  count(*) FILTER (WHERE s.current_fy_ssa_status IN ('scheduled', 'partner_assigned')), count(*) FILTER (WHERE s.data_quality_status IS DISTINCT FROM 'Clean')
FROM school s WHERE `+schools, sargs...).Scan(&total, &done, &scheduled, &unclean); err != nil {
		return nil, fmt.Errorf("iapages: counting the schools' coverage: %w", err)
	}
	coverage := pagedraw.Card("SSA coverage", "Current operational FY", pagedraw.Facts("Done", fmt.Sprintf("%d · %d%%", done, pyPercent(done, total)),
		"Scheduled", fmt.Sprintf("%d · %d%%", scheduled, pyPercent(scheduled, total)),
		"Not done", fmt.Sprintf("%d · %d%%", total-done-scheduled, pyPercent(total-done-scheduled, total))),
		headingItem("Lowest-scoring interventions"), textItem("Confirmed SSA only"))
	lowest, err := s.lowestInterventions(ctx, schools, sargs, now)
	if err != nil {
		return nil, err
	}
	coverage.GetPanel().Items = append(coverage.GetPanel().Items, lowest...)
	evidence, err := s.evidenceBlocks(ctx, where, args)
	if err != nil {
		return nil, err
	}
	n := len(args)
	var awaiting int
	if err := s.db.QueryRow(ctx, "SELECT count(DISTINCT a.school_id) "+activityFrom+" WHERE a.deleted_at IS NULL AND ("+where+") AND a.status = 'returned_by_ia'", args...).Scan(&awaiting); err != nil {
		return nil, fmt.Errorf("iapages: counting the schools awaiting correction: %w", err)
	}
	// A return is answered by the next approval of the same check; a second
	// return before it starts the wait again.
	var resolved *float64
	if err := s.db.QueryRow(ctx, fmt.Sprintf(`SELECT avg(EXTRACT(EPOCH FROM decided_at - before) / 86400)::float8 FROM (
  SELECT d.decision, d.decided_at, lag(d.decision) OVER w AS last, lag(d.decided_at) OVER w AS before
  FROM ia_verification_decision d JOIN ia_verification v ON v.id = d.verification_id
  WHERE d.decision = ANY($%d) AND v.activity_id IN (SELECT a.id %s WHERE a.deleted_at IS NULL AND (%s))
  WINDOW w AS (PARTITION BY d.verification_id ORDER BY d.decided_at, d.id)) pairs WHERE decision = 'APPROVE' AND last = 'RETURN'`, n+1, activityFrom, where),
		append(slices.Clone(args), []string{"RETURN", "APPROVE"})...).Scan(&resolved); err != nil {
		return nil, fmt.Errorf("iapages: measuring the correction cycle: %w", err)
	}
	cycle := "No completed correction cycle yet"
	if resolved != nil {
		cycle = "Average resolution " + floatText(round1(*resolved)) + " days"
	}
	last := count("Schools awaiting correction", awaiting)
	last.Helper = cycle
	integrity := pagedraw.Strip("Data integrity", count("Schools Missing SSA", total-done), count("Duplicate Records Detected", ops.duplicateRisk+ops.duplicateSchools),
		count("Schools with Missing Fields", unclean), count("Activities Missing Salesforce IDs", h.missingSF), last)
	return slices.Concat([]*screensv1.PageBlock{pagedraw.Card("Quality and coverage", "SSA coverage, evidence decisions and reporting integrity",
		pagedraw.Links("Open Country Profile", "/country-profile", "Review evidence", "/evidence/", "Review returned records", "/ia/returned/")), coverage}, evidence,
		[]*screensv1.PageBlock{integrity}), nil
}

func count(label string, n int) *screensv1.PageMetric {
	return pagedraw.Metric(label, strconv.Itoa(n), "")
}

// lowestInterventions are the four interventions with the lowest confirmed
// average this year, out of ten and shown as a share.
func (s *Service) lowestInterventions(ctx context.Context, schools string, args []any, now time.Time) ([]*screensv1.PagePanelItem, error) {
	args = append(slices.Clone(args), schooldirectory.OperationalFY(now))
	rows, err := s.db.Query(ctx, fmt.Sprintf(`SELECT c.intervention, avg(c.score)::float8 FROM ssa_score c JOIN ssa_record r ON r.id = c.ssa_record_id
JOIN school s ON s.id = r.school_id WHERE r.deleted_at IS NULL AND r.fy = $%d AND r.verification_status = 'confirmed' AND %s
GROUP BY 1 ORDER BY 2, 1 LIMIT 4`, len(args), schools), args...)
	if err != nil {
		return nil, fmt.Errorf("iapages: reading the interventions' averages: %w", err)
	}
	defer rows.Close()
	items := []*screensv1.PagePanelItem{}
	for rows.Next() {
		var key string
		var average float64
		if err := rows.Scan(&key, &average); err != nil {
			return nil, fmt.Errorf("iapages: reading an intervention's average: %w", err)
		}
		share := math.RoundToEven(average / 10 * 100)
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Meter{Meter: &screensv1.PageMeter{
			Label: InterventionLabel(key), Value: fmt.Sprintf("%d%%", int(share)), Fraction: share / 100,
		}}})
	}
	if len(items) == 0 {
		items = append(items, textItem("No confirmed SSA scores for this FY."))
	}
	return items, rows.Err()
}

// evidenceBlocks is Evidence quality: the decisions on the files, in total
// and for the six kinds submitted most.
func (s *Service) evidenceBlocks(ctx context.Context, where string, args []any) ([]*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT e.kind, count(*), count(*) FILTER (WHERE e.status = 'accepted'), count(*) FILTER (WHERE e.status = 'returned'),
  count(*) FILTER (WHERE e.status = 'rejected') FROM evidence_record e JOIN activity a ON a.id = e.activity_id
LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id
WHERE NOT e.quarantined AND a.deleted_at IS NULL AND (`+where+`) GROUP BY 1 ORDER BY 2 DESC, 1`, args...)
	if err != nil {
		return nil, fmt.Errorf("iapages: reading the evidence decisions: %w", err)
	}
	defer rows.Close()
	t := pagedraw.Table("Evidence by type", "No evidence has been submitted yet.", "Evidence type", "Submitted", "Accepted", "Returned")
	var submitted, accepted, returned, rejected int
	for rows.Next() {
		var kind string
		var all, good, back, no int
		if err := rows.Scan(&kind, &all, &good, &back, &no); err != nil {
			return nil, fmt.Errorf("iapages: reading an evidence kind: %w", err)
		}
		submitted, accepted, returned, rejected = submitted+all, accepted+good, returned+back, rejected+no
		if len(t.Rows) < 6 {
			t.Rows = append(t.Rows, pagedraw.Row(labelled(rules.Dashboard.EvidenceKinds, kind), strconv.Itoa(all), strconv.Itoa(good), strconv.Itoa(back)))
		}
	}
	return []*screensv1.PageBlock{pagedraw.Strip("Evidence quality", count("Submitted", submitted), count("Accepted", accepted), count("Returned", returned),
		count("Rejected", rejected)), pagedraw.Block(t)}, rows.Err()
}

// stuckBlocks is Operational context: who holds the backlog, the latest
// decisions and the field debriefs' signals.
func (s *Service) stuckBlocks(ctx context.Context, p auth.Principal, where string, args []any, now time.Time) ([]*screensv1.PageBlock, error) {
	queue, qargs := staffQueue(p, where, args)
	staff, err := s.busiest(ctx, "SELECT a.responsible_staff_id, count(*) "+activityFrom+" WHERE "+queue+" AND COALESCE(a.responsible_staff_id, '') <> ''", qargs)
	if err != nil {
		return nil, err
	}
	partners, err := s.busiest(ctx, "SELECT a.assigned_partner_id, count(*) "+activityFrom+" WHERE a.deleted_at IS NULL AND ("+where+
		") AND a.status = 'awaiting_ia_verification' AND a.delivery_type = 'partner' AND COALESCE(a.assigned_partner_id, '') <> ''", args)
	if err != nil {
		return nil, err
	}
	verifiers, err := s.busiest(ctx, fmt.Sprintf(`SELECT h.verified_by, count(*) FROM ia_verification_history h JOIN activity a ON a.id = h.activity_id
LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id WHERE a.deleted_at IS NULL AND (%s) AND h.verified_at >= $%d`, where, len(args)+1),
		append(slices.Clone(args), weekStart(now)))
	if err != nil {
		return nil, err
	}
	people, err := staffNames(ctx, s.db, append(keysOf(staff), keysOf(verifiers)...))
	if err != nil {
		return nil, err
	}
	names, err := s.partnerNames(ctx, keysOf(partners))
	if err != nil {
		return nil, err
	}
	ownership := pagedraw.Card("Queue ownership", "People and partners carrying the current backlog")
	for _, list := range []struct {
		title, empty string
		held         []holding
		names        map[string]string
	}{
		{"Staff backlog", "No staff backlog.", staff, people}, {"Partner submissions", "No partner backlog.", partners, names},
		{"Verified this week", "No completed verifications.", verifiers, people},
	} {
		items := []*screensv1.PagePanelItem{headingItem(list.title)}
		if len(list.held) == 0 {
			items = append(items, textItem(list.empty))
		} else {
			pairs := []string{}
			for _, h := range list.held {
				pairs = append(pairs, named(list.names, h.id), strconv.Itoa(h.count))
			}
			items = append(items, pagedraw.Facts(pairs...))
		}
		ownership.GetPanel().Items = append(ownership.GetPanel().Items, items...)
	}
	recent, err := s.recentDecisions(ctx, where, args, now)
	if err != nil {
		return nil, err
	}
	blocks := []*screensv1.PageBlock{pagedraw.Card("Where quality is getting stuck", "Queue ownership, recent decisions and field signals"), ownership, recent}
	signals, known, err := debriefs.SignalsOf(ctx, s.db, p, now)
	if err != nil {
		return nil, err
	}
	if known {
		blocks = append(blocks, pagedraw.Card("Field quality signals", fmt.Sprintf("Reported through field debriefs in the last %d days", debriefs.SignalDays),
			pagedraw.Links("Open the field debriefs", "/debriefs")),
			pagedraw.Strip("Field quality signals", count("Debriefs", signals.Filed), count("Critical risk", signals.Critical),
				count("Action required", signals.ActionRequired), count("Escalated", signals.Escalated)))
	}
	return blocks, nil
}

// holding is one name of a backlog list and its count.
type holding struct {
	id    string
	count int
}

func keysOf(held []holding) []string {
	ids := make([]string, len(held))
	for i, h := range held {
		ids[i] = h.id
	}
	return ids
}

// busiest finishes a count by holder with the five largest.
func (s *Service) busiest(ctx context.Context, sql string, args []any) ([]holding, error) {
	rows, err := s.db.Query(ctx, sql+" GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 5", args...)
	if err != nil {
		return nil, fmt.Errorf("iapages: reading who holds the backlog: %w", err)
	}
	defer rows.Close()
	out := []holding{}
	for rows.Next() {
		var h holding
		if err := rows.Scan(&h.id, &h.count); err != nil {
			return nil, fmt.Errorf("iapages: reading a backlog's holder: %w", err)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// recentDecisions are the five latest certifications and returns.
func (s *Service) recentDecisions(ctx context.Context, where string, args []any, now time.Time) (*screensv1.PageBlock, error) {
	from := "JOIN activity a ON a.id = %s LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id LEFT JOIN district d ON d.id = s.district_id WHERE a.deleted_at IS NULL AND (" + where + ")"
	rows, err := s.db.Query(ctx, `SELECT kind, verb, school, district, at FROM (
(SELECT a.activity_type AS kind, 'verified' AS verb, s.name AS school, d.name AS district, h.verified_at AS at FROM ia_verification_history h `+fmt.Sprintf(from, "h.activity_id")+` ORDER BY h.verified_at DESC LIMIT 5)
UNION ALL
(SELECT a.activity_type, 'returned for correction', s.name, d.name, v.decided_at FROM ia_verification_decision v JOIN ia_verification i ON i.id = v.verification_id `+fmt.Sprintf(from, "i.activity_id")+` AND v.decision = 'RETURN' ORDER BY v.decided_at DESC LIMIT 5)
) e ORDER BY at DESC LIMIT 5`, args...)
	if err != nil {
		return nil, fmt.Errorf("iapages: reading the recent decisions: %w", err)
	}
	defer rows.Close()
	items := []*screensv1.PageDataRow{}
	for rows.Next() {
		var kind, verb string
		var school, district *string
		var at time.Time
		if err := rows.Scan(&kind, &verb, &school, &district, &at); err != nil {
			return nil, fmt.Errorf("iapages: reading a recent decision: %w", err)
		}
		place := cmp.Or(deref(school), "Cluster")
		if deref(district) != "" {
			place += ", " + *district
		}
		items = append(items, &screensv1.PageDataRow{Label: labelled(rules.ActivityTypes, kind) + " " + verb, Meta: place, Value: debriefs.Timesince(at, now) + " ago"})
	}
	card := pagedraw.Card("Recent decisions", "Latest verification and return activity", pagedraw.Links("History", "/ia/history/"))
	last := textItem("No verification decisions recorded yet.")
	if len(items) > 0 {
		last = &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Rows{Rows: &screensv1.PageDataRows{Rows: items}}}
	}
	card.GetPanel().Items = append(card.GetPanel().Items, last)
	return card, rows.Err()
}
