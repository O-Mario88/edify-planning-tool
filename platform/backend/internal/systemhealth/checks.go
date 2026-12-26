package systemhealth

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/scheduler"
)

func (r reading) leakage(ctx context.Context) (*screensv1.PageBlock, error) {
	var local int
	if err := r.db.QueryRow(ctx, `SELECT count(*) FROM school WHERE deleted_at IS NULL AND source = 'local_test_upload'`).Scan(&local); err != nil {
		return nil, err
	}
	if r.facts.Production && local > 0 {
		return pagedraw.Card("Data Leakage Scan", "", pagedraw.Text("Data Violations Flagged:", bad),
			pagedraw.Text(fmt.Sprintf("%d schools tagged source=local_test_upload found in production.", local), bad)), nil
	}
	return pagedraw.Card("Data Leakage Scan", "", pagedraw.Text("Complete database scan shows no test data leak.", good)), nil
}

// auditChain shows the scheduler's last check of the chain
// (gateway_scheduler.check_audit_chain): this page may not read what an
// audit row says, only where the check stands.
func (r reading) auditChain(ctx context.Context) (*screensv1.PageBlock, error) {
	var broken, through *int64
	var at *time.Time
	err := r.db.QueryRow(ctx, `SELECT broken_at_seq, verified_through_seq, verified_at FROM audit_chain_checkpoint WHERE id = 'audit-chain-checkpoint'`).
		Scan(&broken, &through, &at)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	var unsealed, waiting int
	if err := r.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE seq IS NULL AND created_at < @now::timestamptz - interval '10 minutes'), count(*) FILTER (WHERE seq > @through)
FROM audit_log WHERE seq IS NULL OR seq > @through`, pgx.NamedArgs{"now": r.at, "through": deref(through)}).Scan(&unsealed, &waiting); err != nil {
		return nil, err
	}
	const title = "Audit Chain Integrity"
	switch {
	case broken != nil:
		return pagedraw.Card(title, "", pagedraw.Text(fmt.Sprintf("Chain integrity broken at sequence #%d. Investigate immediately.", *broken), bad)), nil
	case unsealed > 0:
		is := "are"
		if unsealed == 1 {
			is = "is"
		}
		return pagedraw.Card(title, "", pagedraw.Text(fmt.Sprintf("%s older than ten minutes %s not chained yet. The scheduled seal retries every five minutes; check that the scheduler is running.",
			strings.ToLower(plural(int64(unsealed), "committed audit row")), is), warn)), nil
	case at == nil:
		return pagedraw.Card(title, "", pagedraw.Text("The chain has not been checked yet. The scheduler checks it every half hour.", warn)), nil
	}
	words := fmt.Sprintf("Hash chain re-verified through row %d on %s. No tampering detected.", deref(through), clock(*at))
	if waiting > 0 {
		words += fmt.Sprintf(" %s since then are checked at the next run.", plural(int64(waiting), "row"))
	}
	tone := good
	if r.at.Sub(*at) > 3*time.Hour {
		tone, words = warn, words+" The check runs every half hour, so it is late: see Background Automation."
	}
	return pagedraw.Card(title, "", pagedraw.Text(words, tone)), nil
}

func deref(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}

func clock(t time.Time) string { return t.In(homecountry.Zone()).Format("2 Jan 2006 15:04") }

// liveWork is a live activity (a) and its catalogue item (i), if it has one.
func liveWork(where string) string {
	return `SELECT count(*) FROM activity a LEFT JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id
      WHERE a.deleted_at IS NULL AND a.status = ANY(@live) AND ` + where
}

func agencyWork(where string) string {
	return liveWork(`a.executor_type = 'certified_partner_agency' AND ` + where)
}

const activeItem = `i.status = 'active'`

// schedulingRules are apps.activity_catalogue.scheduling_health's checks. A
// soft one warns; the others fail. detail is a query for the words beside it.
var schedulingRules = []struct {
	label, count, detail string
	soft                 bool
}{
	{"Standard support with no schedulable Catalogue item", "",
		`SELECT k FROM unnest(@standard_kinds::text[]) k WHERE k NOT IN (SELECT i.workflow_kind FROM activity_catalogue_item i WHERE ` + activeItem + ` AND i.standard_support) ORDER BY k`, false},
	{"Mandatory Core package slot with no schedulable Catalogue item", "",
		`SELECT 'core_assessment_visit' WHERE NOT EXISTS (SELECT 1 FROM activity_catalogue_item i WHERE ` + activeItem + ` AND i.activity_type = 'core_assessment_visit')
        AND (SELECT count(*) FILTER (WHERE i.standard_support) <> 1 AND count(*) <> 1 FROM activity_catalogue_item i WHERE ` + activeItem + `
          AND i.workflow_kind = @assessment_costed_as AND (i.effective_from IS NULL OR i.effective_from <= @today::date) AND (i.effective_to IS NULL OR i.effective_to >= @today::date))`, false},
	{"More than one standard item costing the same activity type", "",
		`SELECT i.workflow_kind FROM activity_catalogue_item i WHERE ` + activeItem + ` AND i.standard_support GROUP BY 1 HAVING count(*) > 1 ORDER BY 1`, false},
	{"Project-required Activity scheduled without a Project", liveWork(`i.requires_project AND a.project_id IS NULL`), "", false},
	{"SSA-guided support with no target intervention", liveWork(`i.requires_current_ssa AND a.school_id IS NOT NULL AND COALESCE(a.focus_intervention, '') = ''`), "", true},
	{"Visit carrying participant values", liveWork(`i.participant_mode = 'none'
        AND COALESCE(a.expected_participants, a.participants_per_school, a.teachers_attended, a.leaders_attended) IS NOT NULL`), "", false},
	{"Training with no planned participants", liveWork(`i.participant_mode IN ('direct_total', 'by_category') AND COALESCE(a.expected_participants, 0) = 0`), "", true},
	{"Cluster total does not equal per-school × schools invited", liveWork(`i.participant_mode = 'per_school' AND a.participants_per_school IS NOT NULL
        AND COALESCE(a.schools_invited, a.cluster_school_count_snapshot) IS NOT NULL
        AND a.expected_participants IS DISTINCT FROM a.participants_per_school * COALESCE(a.schools_invited, a.cluster_school_count_snapshot)`), "", false},
	{"More schools invited than the cluster holds", liveWork(`a.schools_invited > a.cluster_school_count_snapshot`), "", false},
	{"Certified agency booking with no agency selected", agencyWork(`COALESCE(a.assigned_partner_id, '') = ''`), "", false},
	{"Agency booking held by a partner that is not certified", agencyWork(`a.assigned_partner_id <> ''
        AND NOT EXISTS (SELECT 1 FROM partner p WHERE p.id = a.assigned_partner_id AND p.deleted_at IS NULL AND p.is_certified)`), "", false},
	{"Booked agency still being asked to schedule", agencyWork(`a.status = 'assigned_to_partner'`), "", false},
	{"Agency delivery also executable work in a staff My Plan", agencyWork(`a.responsible_staff_id <> ''`), "", false},
	{"Scheduled agency booking with no ActivityBudgetLines", agencyWork(`a.scheduled_date IS NOT NULL
        AND NOT EXISTS (SELECT 1 FROM activity_schedule_cost_line l WHERE l.activity_id = a.id)`), "", false},
	{"Agency executor not carrying Partner delivery type", agencyWork(`a.delivery_type <> 'partner'`), "", false},
}

func (r reading) scheduling(ctx context.Context) (*screensv1.PageBlock, error) {
	queries := make([]string, len(schedulingRules))
	for i, c := range schedulingRules {
		queries[i] = c.count
	}
	counts, err := r.counts(ctx, queries, r.args)
	if err != nil {
		return nil, err
	}
	out := make([]*screensv1.PageDataRow, len(schedulingRules))
	for i, c := range schedulingRules {
		n, meta := counts[i], ""
		if c.detail != "" {
			names, err := texts(ctx, r, c.detail)
			if err != nil {
				return nil, err
			}
			n, meta = int64(len(names)), strings.Join(names, ", ")
		}
		tone := good
		if n > 0 {
			tone = bad
			if c.soft {
				tone = warn
			}
			meta = strings.TrimPrefix(meta+" · Expected 0 unresolved issues · Country Director / Planning Administrator", " · ")
		}
		out[i] = line(c.label, meta, fmt.Sprint(n), tone)
	}
	return pagedraw.Card("Scheduling Rules", "Whether ordinary support can still be scheduled, and whether agency bookings reach the agency.", lines(out...),
		pagedraw.Links("Open the Activity Catalogue", "/settings/activity-catalogue")), nil
}

func texts(ctx context.Context, r reading, query string) ([]string, error) {
	rows, err := r.db.Query(ctx, query, r.args)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r reading) automation(ctx context.Context) (*screensv1.PageBlock, error) {
	var alive bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM scheduled_job_execution WHERE started_at >= $1)`, r.at.Add(-20*time.Minute)).Scan(&alive); err != nil {
		return nil, err
	}
	const title, about = "Background Automation", "The scheduler and every job it runs."
	if !alive {
		tone := warn
		if r.facts.Production {
			tone = bad
		}
		return pagedraw.Card(title, about, lines(line("Scheduler", "Check that the scheduler process is running.", "No job has started in the last 20 minutes", tone))), nil
	}
	jobs, err := scheduler.JobsHealth(ctx, r.db, r.at, homecountry.Zone())
	if err != nil {
		return nil, err
	}
	out := []*screensv1.PageDataRow{line("Scheduler", "", "Recent job activity observed", good)}
	for _, j := range jobs {
		words, tone := "Never run", bad
		switch j.Status {
		case "scheduled":
			words, tone = "First run due: "+clock(*j.FirstDue), good
		case "healthy":
			words, tone = "Last successful run: "+clock(*j.LastSuccess), good
		case "failed":
			words = "Last run failed: " + j.LastError
		case "overdue":
			words, tone = "Overdue", warn
			if j.LastSuccess != nil {
				words += ", last successful run: " + clock(*j.LastSuccess)
			}
		}
		about := rules.Jobs[j.Name]
		out = append(out, line("Scheduled Job: "+j.Name, strings.Trim(about.Does+" "+about.Runs, " "), words, tone))
	}
	return pagedraw.Card(title, about, lines(out...)), nil
}

// tenth is Python's round(v, 1), written as it prints.
func tenth(v float64) string {
	return strconv.FormatFloat(v, 'f', 1, 64)
}

// rank is the nearest-rank percentile of sorted values, in minutes.
func rank(sorted []int, percent float64) string {
	at := max(1, int(math.Ceil(percent/100*float64(len(sorted)))))
	return tenth(float64(sorted[at-1]) / 60)
}

const staffTimeDays = 14

func (r reading) staffTime(ctx context.Context) (*screensv1.PageBlock, error) {
	since := r.at.AddDate(0, 0, -staffTimeDays).Format(time.DateOnly)
	rows, err := r.db.Query(ctx, `SELECT COALESCE(NULLIF(role, ''), 'Unknown') COLLATE "C", array_agg(active_seconds ORDER BY active_seconds), sum(active_seconds)::bigint, sum(planning_seconds)::bigint
FROM interaction_day WHERE day >= $1 GROUP BY 1 ORDER BY 1`, since)
	if err != nil {
		return nil, err
	}
	var out []*screensv1.PageDataRow
	var fieldDays, fieldWithin int
	var fieldActive, fieldPlanning int64
	var role string
	var seconds []int
	var active, planning int64
	if _, err := pgx.ForEachRow(rows, []any{&role, &seconds, &active, &planning}, func() error {
		within := 0
		for _, s := range seconds {
			if s <= rules.CeilingSeconds {
				within++
			}
		}
		label := role
		if slices.Contains(rules.FieldRoles, role) {
			label += " (covered by the standard)"
			fieldDays, fieldWithin = fieldDays+len(seconds), fieldWithin+within
			fieldActive, fieldPlanning = fieldActive+active, fieldPlanning+planning
		}
		words := fmt.Sprintf("%s days · p50 %sm · p90 %sm · p95 %sm · %s%% ≤ ceiling", strconv.Itoa(len(seconds)), rank(seconds, 50), rank(seconds, 90), rank(seconds, 95),
			tenth(float64(within)/float64(len(seconds))*100))
		if active > 0 {
			words += " · planning " + tenth(float64(planning)/float64(active)*100) + "%"
		}
		out = append(out, line(label, words, "", ""))
		return nil
	}); err != nil {
		return nil, err
	}
	items := []*screensv1.PagePanelItem{}
	switch {
	case len(out) == 0:
		items = append(items, pagedraw.Text("No interaction data yet. The baseline builds as signed-in traffic is measured.", ""))
	case fieldDays == 0:
		items = append(items, pagedraw.Text(fmt.Sprintf("No field-role person-days measured yet in the last %d days.", staffTimeDays), ""), lines(out...))
	default:
		share := float64(fieldWithin) / float64(fieldDays) * 100
		tone := warn
		if share >= 95 {
			tone = good
		}
		words := fmt.Sprintf("%d field person-days · last %d days · role percentiles only, never a person", fieldDays, staffTimeDays)
		if fieldActive > 0 {
			words = tenth(float64(fieldPlanning)/float64(fieldActive)*100) + "% of field time on planning surfaces · " + words
		}
		items = append(items, pagedraw.Text(fmt.Sprintf("%s%% of field days ≤ %d min", tenth(share), rules.CeilingSeconds/60), tone), pagedraw.Text(words, ""), lines(out...))
	}
	checks, err := r.telemetryChecks(ctx)
	if err != nil {
		return nil, err
	}
	if len(checks) > 0 {
		items = append(items, lines(checks...))
	}
	return pagedraw.Card("Staff Time Standard", "At least 95% of field-staff days should need no more than 15 minutes on the platform.", items...), nil
}

func (r reading) telemetryChecks(ctx context.Context) ([]*screensv1.PageDataRow, error) {
	if !r.facts.Telemetry {
		return []*screensv1.PageDataRow{line("Interaction telemetry", "The Staff Time Standard cannot be measured while capture is off. Set INTERACTION_TELEMETRY_ENABLED=1.", "Capture disabled", warn)}, nil
	}
	var recent, rolled bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM interaction_event WHERE occurred_at >= $1), EXISTS (SELECT 1 FROM interaction_day WHERE day >= $2)`,
		r.at.Add(-24*time.Hour), r.at.AddDate(0, 0, -2).Format(time.DateOnly)).Scan(&recent, &rolled); err != nil {
		return nil, err
	}
	switch {
	case !recent:
		return []*screensv1.PageDataRow{line("Interaction telemetry", "Capture is on but silent. Check that the application is receiving traffic.", "No events recorded in 24h", warn)}, nil
	case !rolled:
		return []*screensv1.PageDataRow{line("Interaction telemetry", "Check the interaction_rollup job under Background Automation.", "Daily rollup has not run in 2+ days", warn)}, nil
	}
	return nil, nil
}

const (
	routeHours, slowRouteMS, slowQueueMS = 24, 3000, 1000
	routesShown, routeRequests           = 15, 5
)

func (r reading) routes(ctx context.Context) (*screensv1.PageBlock, error) {
	since := r.at.Add(-routeHours * time.Hour)
	var requests, failures, busy int64
	var p95, queued int
	if err := r.db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status_code >= 500), count(*) FILTER (WHERE status_code = 503),
  COALESCE(round(percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms)), 0)::int, COALESCE(round(percentile_cont(0.95) WITHIN GROUP (ORDER BY queue_ms)), 0)::int
FROM interaction_event WHERE occurred_at >= $1`, since).Scan(&requests, &failures, &busy, &p95, &queued); err != nil {
		return nil, err
	}
	const title, about = "Route Performance", "How long pages take, by route: never by person."
	if requests == 0 {
		return pagedraw.Card(title, about, pagedraw.Text("No signed-in requests measured in the window yet.", "")), nil
	}
	rows, err := r.db.Query(ctx, `SELECT method, route, n, round(p[1])::int, round(p[2])::int, round(p[3])::int, round(db)::int, round(q)::int, round(asked)::int, failed FROM (
  SELECT method, route, count(*) AS n, percentile_cont(ARRAY[0.5, 0.95, 0.99]) WITHIN GROUP (ORDER BY duration_ms) AS p,
    percentile_cont(0.95) WITHIN GROUP (ORDER BY db_ms) AS db, percentile_cont(0.95) WITHIN GROUP (ORDER BY queue_ms) AS q, avg(query_count) AS asked,
    count(*) FILTER (WHERE status_code >= 500) AS failed
  FROM interaction_event WHERE occurred_at >= $1 GROUP BY 1, 2 HAVING count(*) >= $2) y ORDER BY p[2] DESC, method, route LIMIT $3`, since, routeRequests, routesShown)
	if err != nil {
		return nil, err
	}
	var out []*screensv1.PageDataRow
	var slow int
	var slowest, method, route string
	var n, broken int64
	var mid, high, top, db, queue, asked int
	if _, err := pgx.ForEachRow(rows, []any{&method, &route, &n, &mid, &high, &top, &db, &queue, &asked, &broken}, func() error {
		tone := ""
		if high >= slowRouteMS {
			tone = warn
			if slow++; slow == 1 {
				slowest = fmt.Sprintf("%s %s at %d ms p95", method, route, high)
			}
		}
		words := fmt.Sprintf("%d req · p50 %d · p95 %d · p99 %d ms · db p95 %d · queue p95 %d ms · %d queries", n, mid, high, top, db, queue, asked)
		if broken > 0 {
			words += fmt.Sprintf(" · %d 5xx", broken)
		}
		out = append(out, line(method+" /"+strings.TrimPrefix(route, "/"), words, "", tone))
		return nil
	}); err != nil {
		return nil, err
	}
	rate := float64(failures) / float64(requests) * 100
	head := []*screensv1.PageDataRow{line("Signed-in requests", fmt.Sprintf("Last %d hours, %d refused as busy", routeHours, busy), fmt.Sprint(requests), "")}
	for _, f := range []struct {
		label, value string
		over         bool
		tone         string
	}{
		{"p95", fmt.Sprintf("%d ms", p95), p95 >= 1500, warn},
		{"Queue p95", fmt.Sprintf("%d ms", queued), queued >= slowQueueMS, warn},
		{"Server errors", strconv.FormatFloat(math.Round(rate*100)/100, 'f', -1, 64) + "%", rate >= 1, bad},
	} {
		tone := good
		if f.over {
			tone = f.tone
		}
		head = append(head, line(f.label, "", f.value, tone))
	}
	if slow > 0 {
		head = append(head, line("Slow routes", "High db time is a query to optimise, high queue time is a saturated worker.", fmt.Sprintf("%d with p95 ≥ %d ms; slowest %s", slow, slowRouteMS, slowest), warn))
	}
	if queued >= slowQueueMS {
		head = append(head, line("Worker saturation", "Pages are waiting behind other pages, not running slowly. Lower the cost of each request or add capacity.", fmt.Sprintf("p95 wait of %d ms", queued), warn))
	}
	if rate >= 1 {
		head = append(head, line("Failing routes", "Open Admin Ops incidents for the failing routes.", "See Incidents", bad))
	}
	return pagedraw.Card(title, about, lines(head...), lines(out...)), nil
}

func (r reading) outbox(ctx context.Context) (*screensv1.PageBlock, error) {
	var pending, processing, dead, delivered, all int64
	var due *time.Time
	var drained bool
	if err := r.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status = 'pending'), count(*) FILTER (WHERE status = 'processing'), count(*) FILTER (WHERE status = 'dead'),
  count(*) FILTER (WHERE status = 'succeeded' AND succeeded_at >= $1), count(*), min(next_attempt_at) FILTER (WHERE status = 'pending'),
  EXISTS (SELECT 1 FROM scheduled_job_execution WHERE job_name = 'outbox_drain' AND status = 'success' AND started_at >= $2) FROM outbox_event`,
		r.at.Add(-24*time.Hour), r.at.Add(-15*time.Minute)).Scan(&pending, &processing, &dead, &delivered, &all, &due, &drained); err != nil {
		return nil, err
	}
	waited := 0
	if due != nil && due.Before(r.at) {
		waited = int(r.at.Sub(*due).Minutes())
	}
	tone := good
	if dead > 0 {
		tone = bad
	}
	rows := []*screensv1.PageDataRow{
		line("Pending", fmt.Sprintf("Oldest pending %d min", waited), fmt.Sprint(pending), ""),
		line("Processing", "", fmt.Sprint(processing), ""),
		line("Dead", "", fmt.Sprint(dead), tone),
		line("Delivered in 24h", "", fmt.Sprint(delivered), ""),
	}
	clean := true
	for _, c := range []struct {
		wrong             bool
		words, does, tone string
	}{
		{dead > 0, plural(dead, "dead-lettered event"), "Read the events' last error, fix the cause, then replay them.", bad},
		{waited > 30, fmt.Sprintf("Oldest due event has waited %d minutes", waited), "Check the outbox_drain job under Background Automation. It may be failing or the queue may need capacity.", warn},
		{all > 0 && !drained, "No successful drain in 15 minutes", "Check the scheduler is running.", warn},
	} {
		if c.wrong {
			clean = false
			rows = append(rows, line("Durable outbox", c.does, c.words, c.tone))
		}
	}
	items := []*screensv1.PagePanelItem{lines(rows...)}
	if clean {
		items = append(items, pagedraw.Text("The event backbone is quiet and healthy.", good))
	}
	return pagedraw.Card("Durable Outbox", "Events waiting to be delivered.", items...), nil
}

func (r reading) integrations(ctx context.Context) (*screensv1.PageBlock, error) {
	counts := map[string]int64{}
	rows, err := r.db.Query(ctx, `SELECT system || '/' || status, count(*) FROM integration_sync GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	var key string
	var n int64
	if _, err := pgx.ForEachRow(rows, []any{&key, &n}, func() error { counts[key] = n; return nil }); err != nil {
		return nil, err
	}
	var out []*screensv1.PageDataRow
	for _, system := range []struct {
		key, name string
		on        bool
	}{{"salesforce", "Salesforce", r.facts.Salesforce}, {"netsuite", "NetSuite", r.facts.NetSuite}} {
		synced, manual := counts[system.key+"/succeeded"], counts[system.key+"/reconciled_manual"]
		words, meta, tone := "Manual references", "", ""
		if system.on {
			words, tone = "Enabled", good
			if synced == 0 && manual == 0 {
				meta, tone = "Enabled but the ledger shows no reconciled records. Check the Durable Outbox above.", warn
			}
		}
		out = append(out, line(system.name, meta, fmt.Sprintf("%s · %d synced · %d manual", words, synced, manual), tone))
	}
	return pagedraw.Card("External Integrations", "", lines(out...)), nil
}

func (r reading) dataQuality(ctx context.Context) (*screensv1.PageBlock, error) {
	var open, critical, unplaced, unassigned, pairs, over, uncovered int64
	var scanned bool
	if err := r.db.QueryRow(ctx, `WITH q AS (SELECT i.severity, i.issue_type, i.assigned_to FROM data_quality_issue i JOIN school s ON s.id = i.school_id
    WHERE `+operatingSchool+` AND i.status = 'open')
SELECT (SELECT count(*) FROM q), (SELECT count(*) FROM q WHERE severity = 'critical'), (SELECT count(*) FROM q WHERE issue_type = 'no_coordinates'),
  (SELECT count(*) FROM q WHERE COALESCE(assigned_to, '') = ''), (SELECT count(*) FROM school_duplicate_candidate WHERE NOT resolved),
  (SELECT count(*) FROM (SELECT a.staff_id, count(*) AS used FROM staff_school_assignment a GROUP BY 1) u
     LEFT JOIN staff_support_capacity c ON c.staff_id = u.staff_id AND c.fy = @fy AND c.is_active WHERE u.used > COALESCE(c.max_direct_schools_supported, 10)),
  (SELECT count(*) FROM cluster c WHERE c.deleted_at IS NULL AND c.status = 'active' AND c.sub_county_id IS NULL
     AND NOT EXISTS (SELECT 1 FROM cluster_sub_county t WHERE t.cluster_id = c.id)),
  EXISTS (SELECT 1 FROM scheduled_job_execution WHERE job_name = 'data_quality_scan' AND status = 'success' AND started_at >= @now::timestamptz - interval '26 hours')`,
		r.args).Scan(&open, &critical, &unplaced, &unassigned, &pairs, &over, &uncovered, &scanned); err != nil {
		return nil, err
	}
	tone := good
	switch {
	case critical > 0:
		tone = bad
	case open > 0:
		tone = warn
	}
	items := []*screensv1.PagePanelItem{
		pagedraw.Text(fmt.Sprintf("%s: %d critical · %d without coordinates · %d duplicate pairs pending · %d staff over capacity · %d unassigned",
			plural(open, "open issue"), critical, unplaced, pairs, over, unassigned), tone)}
	const centre = "/admin-panel/data-quality-center"
	clean := true
	for _, c := range []struct {
		wrong                    bool
		label, words, does, href string
		tone                     string
	}{
		{critical > 0, "School data quality", plural(critical, "critical open issue"), "Work the Data Quality Center queue: critical issues block planning eligibility. · Impact Assessment", centre, bad},
		{uncovered > 0, "Cluster geography coverage", plural(uncovered, "active cluster") + " without a sub-county", "Set the covered sub-counties on each cluster. Until then no school can be matched to these clusters automatically. · Impact Assessment", "/clusters", bad},
		{unplaced > 0, "School coordinates", plural(unplaced, "operating school") + " without usable coordinates", "Capture GPS on the next visit or set a geo point in Route Intelligence. · CCEO", centre, warn},
		{pairs > 0, "Duplicate schools", plural(pairs, "proposed duplicate pair") + " awaiting a decision", "Review in the duplicate queue. Unresolved pairs distort portfolios and targets. · Impact Assessment", "/data-quality/duplicates", warn},
		{over > 0, "Portfolio capacity", fmt.Sprintf("%d staff carrying more direct schools than their capacity", over), "Rebalance portfolios or adjust the capacity; partner assignment is the overflow route. · Country Director", "/staff", warn},
		{!scanned, "Data-quality scan", "No successful scan in 26h", "Check the data_quality_scan job under Background Automation. · Admin", Path, warn},
	} {
		if !c.wrong {
			continue
		}
		clean = false
		items = append(items, lines(line(c.label, c.does, c.words, c.tone)))
		if c.href != Path {
			items = append(items, pagedraw.Links("Open queue: "+c.label, c.href))
		}
	}
	if clean {
		items = append(items, pagedraw.Text("All data-quality queues are clear.", good))
	}
	return pagedraw.Card("Data Quality Queues", "", items...), nil
}

// accounts are how many accounts match, and the first five addresses.
func (r reading) accounts(ctx context.Context, where string) (int64, string, error) {
	var n int64
	var first []string
	if err := r.db.QueryRow(ctx, `SELECT count(*), (array_agg(email ORDER BY created_at DESC))[1:5] FROM "user" WHERE deleted_at IS NULL AND `+where, r.args).Scan(&n, &first); err != nil {
		return 0, "", err
	}
	words := strings.Join(first, ", ")
	if n > int64(len(first)) {
		words += "…"
	}
	return n, words, nil
}

func (r reading) lockout(ctx context.Context) (*screensv1.PageBlock, error) {
	old, oldest, err := r.accounts(ctx, `locked_until > @now::timestamptz + interval '30 days' AND NOT lockout_escalated`)
	if err != nil {
		return nil, err
	}
	held, who, err := r.accounts(ctx, `lockout_escalated`)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageDataRow{
		line("Legacy Lock Records", "", "No inconsistent legacy lock records found", good),
		line("Escalated Accounts", "", "No accounts currently require an admin unlock", good),
	}
	if old > 0 {
		rows[0] = line("Legacy Lock Records", oldest+". Unlock each from User Management.", plural(old, "account")+" locked for over 30 days without waiting for an Admin", bad)
	}
	if held > 0 {
		rows[1] = line("Escalated Accounts", who+". Unlock each once their identity is verified.", plural(held, "account")+" locked pending admin unlock", warn)
	}
	return pagedraw.Card("Authentication Lockout", "", lines(rows...), pagedraw.Links("User Management", "/admin-panel/users")), nil
}

func (r reading) unmatched(ctx context.Context) (*screensv1.PageBlock, error) {
	var queue, stale, unsuggested int64
	if err := r.db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE created_at < $1), count(*) FILTER (WHERE suggested_school_id IS NULL)
FROM unmatched_ssa_record WHERE status IN ('pending', 'hold')`, r.at.AddDate(0, 0, -30)).Scan(&queue, &stale, &unsuggested); err != nil {
		return nil, err
	}
	size := line("Queue size", "", plural(queue, "record")+" pending/hold", good)
	if queue >= 200 {
		size.Tone, size.Meta = warn, "Review the queue: link, create, or ignore the backlog before it grows further."
		if queue >= 1000 {
			size.Tone = bad
		}
	}
	age := line("Oldest records", "", "No record older than 30 days", good)
	if stale > 0 {
		age = line("Oldest records", "Find and resolve the oldest entries.", plural(stale, "record")+" unresolved for over 30 days", warn)
	}
	match := line("Suggested matches", "", "Every pending/hold record has a suggested match", good)
	if unsuggested > 0 {
		match = line("Suggested matches", "These need a fully manual review.", plural(unsuggested, "record")+" with no suggested match", warn)
	}
	return pagedraw.Card("Unmatched SSA Queue", "", lines(size, age, match), pagedraw.Links("Review unmatched SSA", "/ssa/unmatched")), nil
}
