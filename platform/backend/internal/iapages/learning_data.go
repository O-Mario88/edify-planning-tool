package iapages

// What Programme Learning compares (apps.analytics.programme_effectiveness):
// the reader's schools read in both years, the verified work, loans and
// technology that reached them between the two readings, and each group
// against similar schools the same kind of work did not reach.

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidencestats"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

type learningRules struct {
	Tabs                    [][2]string       `json:"tabs"`
	Descriptions            map[string]string `json:"descriptions"`
	OutputsNote             string            `json:"outputs_note"`
	AssociationCaveat       string            `json:"association_caveat"`
	EdTechCaveat            string            `json:"edtech_caveat"`
	LendingCaveat           string            `json:"lending_caveat"`
	ObservationNote         string            `json:"observation_note"`
	Design                  string            `json:"design"`
	DeliveryModes           map[string]string `json:"delivery_modes"`
	ClusterDeliveryTypes    []string          `json:"cluster_delivery_types"`
	VisitTypes              []string          `json:"visit_types"`
	TrainingTypes           []string          `json:"training_types"`
	VerifiedStatuses        []string          `json:"verified_statuses"`
	DeliveredStatuses       []string          `json:"delivered_statuses"`
	WeakBaseline            float64           `json:"weak_baseline"`
	MinGroup                int               `json:"min_group"`
	SignificantP            float64           `json:"significant_p"`
	SuggestiveP             float64           `json:"suggestive_p"`
	LearningEnvironment     string            `json:"learning_environment"`
	LendingDomains          []string          `json:"lending_domains"`
	EdTechCategory          string            `json:"edtech_category"`
	EdTechProject           string            `json:"edtech_project"`
	PageSize                int               `json:"page_size"`
	GradeLabels             map[string]string `json:"grade_labels"`
	GradeTones              map[string]string `json:"grade_tones"`
	FlagText                map[string]string `json:"flag_text"`
	ChallengeLabels         map[string]string `json:"challenge_labels"`
	ObservationRatings      []string          `json:"observation_ratings"`
	Recommendations         map[string]string `json:"observation_recommendations"`
	EffectivenessBaseline   string            `json:"effectiveness_baseline"`
	EffectivenessFollowUp   string            `json:"effectiveness_follow_up"`
	EffectivenessExcluded   []string          `json:"effectiveness_excluded"`
	EffectivenessMinSchools int               `json:"effectiveness_min"`
	FindingStatuses         [][2]string       `json:"finding_statuses"`
	FindingTones            map[string]string `json:"finding_tones"`
	FindingProgrammes       [][2]string       `json:"finding_programmes"`
	FindingOwners           [][2]string       `json:"finding_owners"`
	SnapshotKeys            []string          `json:"snapshot_keys"`
}

const (
	learnTraining = "training"
	learnLending  = "lending"
	learnEdTech   = "edtech"
	learnVisits   = "visits"
	learnFindings = "findings"

	flagImmature = "immature_cohort"
	flagProxy    = "proxy_measure"

	noVerdict = "insufficient data"
)

// LearningRow is one row of an outcome table: the schools a kind of work
// reached against similar schools it did not.
type LearningRow struct {
	Key, Label, Detail, Outcome string
	// Domain is the SSA domain a visits row is about.
	Domain                                                        string
	Exposed, Comparison                                           int
	Reached, Coverage, Missing                                    *int
	MedianExposed, MedianComparison, Difference, P, PAdjusted     *float64
	Verdict, Period, Design, Grade, GradeLabel, GradeTone, Caveat string
	Reasons                                                       []string

	missing *float64
	flags   []string
}

// Snapshot is what a finding keeps of the row it was recorded from.
func (r LearningRow) Snapshot() map[string]any {
	reasons := make([]any, len(r.Reasons))
	for i, x := range r.Reasons {
		reasons[i] = x
	}
	all := map[string]any{"row_key": r.Key, "label": r.Label, "exposed_n": r.Exposed, "comparison_n": r.Comparison, "coverage_pct": r.Coverage, "missing_pct": r.Missing,
		"period": r.Period, "design": r.Design, "median_exposed": r.MedianExposed, "median_comparison": r.MedianComparison, "difference": r.Difference, "p": r.P,
		"p_adjusted": r.PAdjusted, "verdict": r.Verdict, "grade": r.Grade, "grade_label": r.GradeLabel, "grade_reasons": reasons, "outcome": r.Outcome, "caveat": r.Caveat}
	out := map[string]any{}
	for _, key := range rules.Learning.SnapshotKeys {
		out[key] = all[key]
	}
	return out
}

type window struct{ start, end time.Time }

func (w window) holds(day time.Time) bool { return day.After(w.start) && !day.After(w.end) }

// learners is the population a tab is computed over, read once.
type learners struct {
	fy, prev  string
	countries map[string]string
	ids       []string
	readings  []pairedReading
	windows   map[string]window
	work      []exposure
	tooClose  int
}

func (l *learners) period() string { return "FY" + l.prev + " → FY" + l.fy }

// piece is what was delivered, how and by whom (_programme_identity).
type piece struct {
	activity, kind, item, name, category, mode, partner, project string
	focus                                                        []string
}

// exposure is one piece of verified work at one school, dated between the
// school's two readings.
type exposure struct {
	*piece
	school string
}

type set map[string]bool

func (s set) add(more set) {
	for k := range more {
		s[k] = true
	}
}

func (s set) list() []string {
	out := make([]string, 0, len(s))
	for k := range s {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func learningYears(now time.Time) []string {
	out := schooldirectory.FYOptions(now)
	sort.Slice(out, func(i, j int) bool { return mustInt(out[i]) > mustInt(out[j]) })
	return out
}

func learningYear(asked string, now time.Time) string {
	asked = strings.TrimSpace(asked)
	if slices.Contains(learningYears(now), asked) {
		return asked
	}
	return schooldirectory.OperationalFY(now)
}

func (s *Service) learners(ctx context.Context, p auth.Principal, fy string) (*learners, schooldirectory.Scope, error) {
	l := &learners{fy: fy, prev: strconv.Itoa(mustInt(fy) - 1), countries: map[string]string{}, windows: map[string]window{}}
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, s.now())
	if err != nil || scope.SummaryOnly {
		return l, scope, err
	}
	schools, args := activeSchools(scope)
	rows, err := s.db.Query(ctx, `SELECT s.id, COALESCE(r.country, '') FROM school s LEFT JOIN region r ON r.id = s.region_id WHERE `+schools+` ORDER BY s.id`, args...)
	if err != nil {
		return nil, scope, fmt.Errorf("iapages: the schools compared: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, country string
		if err := rows.Scan(&id, &country); err != nil {
			return nil, scope, fmt.Errorf("iapages: a school compared: %w", err)
		}
		l.countries[id] = country
		l.ids = append(l.ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, scope, fmt.Errorf("iapages: the schools compared: %w", err)
	}
	if len(l.ids) == 0 {
		return l, scope, nil
	}
	if l.readings, l.tooClose, err = s.pairedReadings(ctx, l.ids, l.fy, l.prev); err != nil {
		return nil, scope, err
	}
	for _, r := range l.readings {
		l.windows[r.school] = window{r.start, r.end}
	}
	l.work, err = s.workInWindows(ctx, l)
	return l, scope, err
}

const workColumns = `a.id, COALESCE(a.school_id, ''), a.attended_school_ids, a.activity_type, COALESCE(a.cluster_id, ''), COALESCE(a.programme_delivery_mode, ''),
  CASE WHEN a.delivery_type = 'partner' THEN COALESCE(a.assigned_partner_id, '') ELSE '' END, COALESCE(a.project_id, ''), COALESCE(pj.code, ''),
  COALESCE(a.training_course_id, a.catalogue_item_id, ''), COALESCE(i.display_name, ''), COALESCE(i.programme_category, ''),
  COALESCE(NULLIF(a.focus_intervention, ''), a.purpose_intervention, ''), a.secondary_focus_interventions, COALESCE(a.actual_delivery_date, a.planned_date)
FROM activity a LEFT JOIN project pj ON pj.id = a.project_id LEFT JOIN activity_catalogue_item i ON i.id = COALESCE(NULLIF(a.training_course_id, ''), a.catalogue_item_id)
WHERE a.deleted_at IS NULL AND a.status = ANY($1)`

type workRow struct {
	piece
	school, projectID string
	attended          []string
	on                time.Time
}

func scanWork(r pgx.CollectableRow) (w workRow, err error) {
	var kind, cluster, mode, focus string
	var more []string
	err = r.Scan(&w.activity, &w.school, &w.attended, &kind, &cluster, &mode, &w.partner, &w.projectID, &w.project, &w.item, &w.name, &w.category, &focus, &more, &w.on)
	w.kind = kind
	switch {
	case slices.Contains(rules.Learning.ClusterDeliveryTypes, kind) || (cluster != "" && w.school == ""):
		w.mode = "cluster"
	case kind == "in_school_training" || w.school != "":
		w.mode = "in_school"
	case mode != "":
		w.mode = mode
	default:
		w.mode = "other"
	}
	if focus != "" {
		w.focus = append(w.focus, focus)
	}
	for _, f := range more {
		if f != "" && !slices.Contains(w.focus, f) {
			w.focus = append(w.focus, f)
		}
	}
	return w, err
}

// workInWindows is activity_frame: Impact Assessment's verified work at each
// school between its two readings. Work for a cluster belongs to the schools
// that attended, and older project work with no attendance to the schools
// enrolled in the project by then.
func (s *Service) workInWindows(ctx context.Context, l *learners) ([]exposure, error) {
	if len(l.windows) == 0 {
		return nil, nil
	}
	var from, to time.Time
	for _, w := range l.windows {
		if from.IsZero() || w.start.Before(from) {
			from = w.start
		}
		if w.end.After(to) {
			to = w.end
		}
	}
	type enrolled struct {
		school string
		since  *time.Time
	}
	projects := map[string][]enrolled{}
	rows, err := s.db.Query(ctx, `SELECT project_id, school_id, start_date FROM project_school_assignment WHERE school_id = ANY($1)`, l.ids)
	if err != nil {
		return nil, fmt.Errorf("iapages: the schools in projects: %w", err)
	}
	for rows.Next() {
		var project string
		var e enrolled
		if err := rows.Scan(&project, &e.school, &e.since); err != nil {
			rows.Close()
			return nil, fmt.Errorf("iapages: a school in a project: %w", err)
		}
		projects[project] = append(projects[project], e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iapages: the schools in projects: %w", err)
	}
	codes := make([]string, 0, len(projects))
	for id := range projects {
		codes = append(codes, id)
	}
	rows, err = s.db.Query(ctx, `SELECT `+workColumns+` AND (a.school_id = ANY($2) OR a.attended_school_ids && $2::varchar[] OR a.project_id = ANY($3))
  AND COALESCE(a.actual_delivery_date, a.planned_date) > $4 AND COALESCE(a.actual_delivery_date, a.planned_date) <= $5 ORDER BY a.id`,
		rules.Learning.VerifiedStatuses, l.ids, codes, from, to)
	if err != nil {
		return nil, fmt.Errorf("iapages: the verified work: %w", err)
	}
	work, err := pgx.CollectRows(rows, scanWork)
	if err != nil {
		return nil, fmt.Errorf("iapages: the verified work: %w", err)
	}
	out := []exposure{}
	for i := range work {
		w := &work[i]
		schools := w.attended
		switch {
		case w.school != "":
			schools = []string{w.school}
		case len(schools) == 0:
			for _, e := range projects[w.projectID] {
				if e.since == nil || !e.since.After(w.on) {
					schools = append(schools, e.school)
				}
			}
		}
		for _, school := range schools {
			if span, ok := l.windows[school]; ok && span.holds(w.on) {
				out = append(out, exposure{&w.piece, school})
			}
		}
	}
	return out, nil
}

// reached is _reached_frame: the verified work dated in the two years
// compared and the reader's schools it reached, measured or not.
type reachedWork struct {
	piece
	schools set
}

func (s *Service) reached(ctx context.Context, l *learners, where string, args ...any) ([]reachedWork, error) {
	if len(l.ids) == 0 {
		return nil, nil
	}
	from, _ := fyBounds(l.prev)
	_, to := fyBounds(l.fy)
	rows, err := s.db.Query(ctx, `SELECT `+workColumns+` AND (a.school_id = ANY($2) OR a.attended_school_ids && $2::varchar[])
  AND COALESCE(a.actual_delivery_date, a.planned_date) >= $3 AND COALESCE(a.actual_delivery_date, a.planned_date) < $4 AND `+where+` ORDER BY a.id`,
		append([]any{rules.Learning.VerifiedStatuses, l.ids, from, to}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("iapages: the schools reached: %w", err)
	}
	work, err := pgx.CollectRows(rows, scanWork)
	if err != nil {
		return nil, fmt.Errorf("iapages: the schools reached: %w", err)
	}
	out := make([]reachedWork, 0, len(work))
	for _, w := range work {
		r := reachedWork{piece: w.piece, schools: set{}}
		schools := w.attended
		if w.school != "" {
			schools = []string{w.school}
		}
		for _, school := range schools {
			if _, mine := l.countries[school]; mine {
				r.schools[school] = true
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// at is one domain of one school.
type at [2]string

// compare is one row: the schools that started weak on the domains and were
// reached, against those that started weak and no work of the kind reached.
// A school's outcome is its mean change over the domains it is compared on.
func (l *learners) compare(row LearningRow, domains []string, exposed, anyExposed map[at]bool, reached *int) LearningRow {
	domains = slices.Compact(slices.Sorted(slices.Values(domains)))
	theirs, others := map[string][]float64{}, map[string][]float64{}
	for _, r := range l.readings {
		if r.was >= rules.Learning.WeakBaseline || !slices.Contains(domains, r.domain) {
			continue
		}
		here := at{r.school, r.domain}
		if exposed[here] {
			theirs[r.school] = append(theirs[r.school], r.is-r.was)
		} else if !anyExposed[here] {
			others[r.school] = append(others[r.school], r.is-r.was)
		}
	}
	means := func(of map[string][]float64, except map[string][]float64) []float64 {
		out := []float64{}
		for school, list := range of {
			if _, skip := except[school]; !skip {
				out = append(out, evidencestats.Mean(list))
			}
		}
		return out
	}
	mine, compared := means(theirs, nil), means(others, theirs)
	names := make([]string, len(domains))
	for i, d := range domains {
		names[i] = domainLabel(d)
	}
	if row.Outcome == "" {
		row.Outcome = strings.Join(names, ", ")
	}
	row.Exposed, row.Comparison = len(mine), len(compared)
	if reached != nil {
		row.Reached = reached
		if *reached > 0 {
			missing := max(0, 1-float64(row.Exposed)/float64(*reached))
			whole := int(math.RoundToEven(missing * 100))
			row.Coverage, row.Missing, row.missing = share(min(row.Exposed, *reached), *reached), &whole, &missing
		}
	}
	a, okA := evidencestats.Median(mine)
	b, okB := evidencestats.Median(compared)
	if okA {
		row.MedianExposed = rounded(a, 2)
	}
	if okB {
		row.MedianComparison = rounded(b, 2)
	}
	if row.Exposed >= rules.Learning.MinGroup && row.Comparison >= rules.Learning.MinGroup {
		if p := evidencestats.MannWhitney(mine, compared); !math.IsNaN(p) {
			row.P, row.Difference = rounded(p, 4), rounded(a-b, 2)
		}
	}
	return row
}

func rounded(x float64, places int) *float64 {
	v := evidencestats.Round(x, places)
	return &v
}

// finish corrects a table's rows as one family of tests and grades each.
func (l *learners) finish(rows []LearningRow, caveat string) {
	raw := make([]*float64, len(rows))
	for i := range rows {
		raw[i] = rows[i].P
	}
	for i, p := range evidencestats.Holm(raw) {
		r := &rows[i]
		r.PAdjusted, r.Verdict = p, noVerdict
		if p != nil {
			switch {
			case *p < rules.Learning.SignificantP:
				r.Verdict = "significant"
			case *p < rules.Learning.SuggestiveP:
				r.Verdict = "suggestive"
			default:
				r.Verdict = "not significant"
			}
		}
		r.Grade, r.Reasons = comparisonGrade(r.Exposed, r.Comparison, r.missing, r.flags)
		r.GradeLabel, r.GradeTone = rules.Learning.GradeLabels[r.Grade], rules.Learning.GradeTones[r.Grade]
		r.Period, r.Design, r.Caveat = l.period(), rules.Learning.Design, caveat
	}
}

// comparisonGrade is evidence_strength.grade for confirmed readings compared
// with similar schools.
func comparisonGrade(n, others int, missing *float64, flags []string) (string, []string) {
	if n < evidenceMinN {
		return "insufficient", []string{fmt.Sprintf("Fewer than %d measured schools (%d).", evidenceMinN, n)}
	}
	level, reasons := "associational", []string{}
	if others < evidenceMinN {
		level = "descriptive"
		reasons = append(reasons, fmt.Sprintf("Comparison group below %d schools (%d).", evidenceMinN, others))
	}
	if missing != nil && *missing > 0.5 {
		level = "descriptive"
		reasons = append(reasons, fmt.Sprintf("%d%% of schools are unmeasured.", pyRoundInt(*missing*100)))
	}
	for _, f := range flags {
		level = "descriptive"
		text := rules.Learning.FlagText[f]
		if text == "" {
			text = f
		}
		reasons = append(reasons, text)
	}
	return level, append(reasons, "Association is not proof that the programme caused the change.")
}

func domainLabel(code string) string {
	for _, iv := range rules.Dashboard.Outcomes.Interventions {
		if iv[0] == code {
			return iv[1]
		}
	}
	return code
}

// disbursed is a school's first loan of a purpose paid out and not taken
// back.
type disbursed struct {
	school, purpose, label string
	followUp               int
	edtech                 bool
	on                     time.Time
}

// impactLoans is the loans of the compared schools a reader's impact work
// reaches, as a subquery.
func (s *Service) impactLoans(ctx context.Context, p auth.Principal, l *learners) (string, []any, error) {
	args := []any{}
	scope, err := s.loanScope(ctx, p, &args)
	if err != nil {
		return "", nil, err
	}
	args = append(args, l.ids)
	return fmt.Sprintf(inScope, scope+" AND l.school_id = ANY($"+strconv.Itoa(len(args))+")"), args, nil
}

func (s *Service) disbursements(ctx context.Context, loans string, args []any) ([]disbursed, error) {
	rows, err := s.db.Query(ctx, `SELECT * FROM (SELECT DISTINCT ON (l.school_id, l.purpose_id) l.school_id, COALESCE(l.purpose_id, ''), COALESCE(pu.label, ''),
  COALESCE(pu.follow_up_days, 0), COALESCE(pu.is_edtech, false), d.disbursed_on
FROM bt_loan_disbursement d JOIN bt_mfi_loan l ON l.id = d.loan_id LEFT JOIN bt_loan_purpose pu ON pu.id = l.purpose_id
WHERE d.loan_id IN `+loans+` AND NOT EXISTS (SELECT 1 FROM bt_loan_disbursement_reversal r WHERE r.disbursement_id = d.id)
ORDER BY l.school_id, l.purpose_id, d.disbursed_on) x ORDER BY disbursed_on, school_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("iapages: the loans paid out: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (d disbursed, err error) {
		return d, r.Scan(&d.school, &d.purpose, &d.label, &d.followUp, &d.edtech, &d.on)
	})
	if err != nil {
		return nil, fmt.Errorf("iapages: the loans paid out: %w", err)
	}
	return out, nil
}
