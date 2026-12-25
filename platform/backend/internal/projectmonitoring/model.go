package projectmonitoring

import (
	"fmt"
	"strings"
	"time"
)

// lens is who is reading: monitoring.sees_whole_project, controls_project_
// work, and the reader's own ids (apps.core.scoping.owner_ids).
type lens struct {
	whole, controls bool
	role, staffID   string
	mine            []string
}

// focus is one InterventionReading: where a focus intervention started at
// the school and where it is.
type focus struct {
	Code, Label, Abbreviation string
	Baseline, Latest          *float64
	LatestOn                  *time.Time
}

// change is InterventionReading.change: round(latest - baseline, 2).
func (f focus) change() *float64 {
	if f.Baseline == nil || f.Latest == nil {
		return nil
	}
	v := pyRound(*f.Latest-*f.Baseline, 2)
	return &v
}

// schoolRow is one ProjectSchoolRow: the school, the work there and what its
// focus interventions read.
type schoolRow struct {
	e                       enrolment
	ProjectName             string
	AddedBy                 string
	Purpose                 string
	Intervention, Code      string
	Previous, Current       *float64
	Focus                   []focus
	ImpactLabel             string
	LeaveURL                string
	ScheduleURL, PartnerURL string
	// site is the project work at the school; Cost what the speaking piece is
	// priced at; Overdue whether its day has passed undelivered.
	site    siteWork
	Cost    *int
	Overdue bool
}

// improvement is ProjectSchoolRow.ssa_improvement.
func (r schoolRow) improvement() *float64 {
	if r.Previous == nil || r.Current == nil {
		return nil
	}
	v := pyRound(*r.Current-*r.Previous, 2)
	return &v
}

// value is the row attribute a column filter reads (ROW_FILTERS).
func (r schoolRow) value(key string) string {
	switch key {
	case "district":
		return r.e.District
	case "purpose":
		return r.Purpose
	case "partner":
		return r.site.partner
	case "training":
		return r.site.training
	case "activity":
		return rules.Work.ActivityStates[r.site.state]
	}
	return ""
}

// matches is ProjectSchoolRow.matches.
func (r schoolRow) matches(stage string, picks map[string]string) bool {
	for _, f := range rules.RowFilters {
		if want := picks[f[0]]; want != "" && r.value(f[0]) != want {
			return false
		}
	}
	if stage == "" {
		return true
	}
	if _, ok := rules.ExecLabels[stage]; ok {
		return r.site.execution == stage
	}
	return r.site.stage == stage
}

// minCohort is ssa_impact.MIN_COHORT_FOR_A_RATE.
const minCohort = 5

// impact is ssa_impact.project_impact, the parts the page reads.
type impact struct {
	Added, Cohort, Improved, NoChange, Declined, AwaitingFollowUp int
	Baseline, FollowUp, Change                                    *float64
}

func projectImpact(rows []enrolment) impact {
	out := impact{Added: len(rows)}
	var baselines, followUps, changes []float64
	for _, r := range rows {
		if r.Baseline == nil {
			continue
		}
		if !in(rules.Measured, r.Impact) {
			out.AwaitingFollowUp++
			continue
		}
		out.Cohort++
		baselines = append(baselines, *r.Baseline)
		if r.FollowUp != nil {
			followUps = append(followUps, *r.FollowUp)
			changes = append(changes, pyRound(*r.FollowUp-*r.Baseline, 2))
		}
		switch r.Impact {
		case "improved":
			out.Improved++
		case "no_change":
			out.NoChange++
		case "declined":
			out.Declined++
		}
	}
	out.Baseline, out.FollowUp, out.Change = average(baselines), average(followUps), average(changes)
	return out
}

func average(list []float64) *float64 {
	if len(list) == 0 {
		return nil
	}
	sum := 0.0
	for _, v := range list {
		sum += v
	}
	v := pyRound(sum/float64(len(list)), 2)
	return &v
}

// projectRow is one ProjectMonitoringRow.
type projectRow struct {
	p        project
	schools  int
	mine     int
	impact   impact
	rows     []schoolRow
	everyone []schoolRow
	totals   totals
	// capacity is the pill over the project's school allocations, empty for a
	// project that is not capacity-managed.
	capacity string
}

// totals is _activity_totals: the project's own activities.
type totals struct {
	trainings, trainingsDone, visits, visitsDone, other, otherDone, partner, staff int
}

// completion is ProjectMonitoringRow.completion_label.
func (t totals) completion() string {
	scheduled := t.trainings + t.visits + t.other
	if scheduled == 0 {
		return "Nothing planned yet"
	}
	return fmt.Sprintf("%d of %d delivered", t.trainingsDone+t.visitsDone+t.otherDone, scheduled)
}

// planned, awaiting and delivered count the project's schools, whatever the
// page's filters show of them.
func (r projectRow) planned() int {
	return r.count(func(w siteWork) bool { return w.isPlanned() })
}

func (r projectRow) awaiting() int {
	return r.count(func(w siteWork) bool { return w.stage == "partner_awaiting" })
}

func (r projectRow) delivered() int {
	return r.count(func(w siteWork) bool { return w.delivered > 0 })
}

func (r projectRow) count(is func(siteWork) bool) int {
	n := 0
	for _, s := range r.everyone {
		if is(s.site) {
			n++
		}
	}
	return n
}

// enrolmentCode is monitoring._enrolment_code; enrolmentLabel is
// _enrolment_intervention.
func enrolmentCode(e enrolment, p project) string {
	if !p.measuredBySSA() {
		return ""
	}
	primary, _ := p.plan()
	for _, c := range []string{e.Matched, e.SupportArea, primary} {
		if c != "" {
			return c
		}
	}
	return ""
}

func enrolmentLabel(e enrolment, p project) string {
	if !p.measuredBySSA() {
		return rules.General
	}
	return choiceLabel(enrolmentCode(e, p))
}

// choiceLabel is partner_oversight_service.choice_label over SsaIntervention.
func choiceLabel(code string) string {
	if code == "" {
		return ""
	}
	if label, ok := interventionLabel(code); ok {
		return label
	}
	return pyTitle(strings.ReplaceAll(code, "_", " "))
}

// readingOf is monitoring._reading: the confirmed score the school entered
// the project with in this intervention, and its latest since.
func readingOf(code string, e enrolment, entered time.Time, history []reading, matched string) focus {
	label, ok := interventionLabel(code)
	if !ok {
		label = pyTitle(strings.ReplaceAll(code, "_", " "))
	}
	f := focus{Code: code, Label: label, Abbreviation: rules.Abbreviations[code]}
	var baseline *reading
	for i := range history {
		if !history[i].Day.After(entered) {
			baseline = &history[i]
		}
	}
	if baseline != nil {
		v := baseline.Score
		f.Baseline = &v
	}
	if code == matched && e.Baseline != nil {
		v := *e.Baseline
		f.Baseline = &v
	}
	for i := range history {
		if baseline == nil || history[i].Day.After(baseline.Day) {
			v, day := history[i].Score, history[i].Day
			f.Latest, f.LatestOn = &v, &day
		}
	}
	return f
}

// schoolRowOf builds the row of one enrolment (monitoring._school_rows,
// _attach_ssa and _attach_scores) with the work read at its school.
func schoolRowOf(e enrolment, p project, site siteWork, names map[string]string, readings map[string]map[string][]reading) schoolRow {
	r := schoolRow{e: e, ProjectName: p.Name, AddedBy: names[e.AssignedBy], site: site}
	if r.AddedBy == "" {
		r.AddedBy = "—"
	}
	entered := e.enrolledOn()
	school := readings[e.SchoolPK]
	primary, supporting := p.plan()
	matched := e.Matched
	if matched == "" {
		matched = primary
	}
	codes := []string{}
	for _, c := range append([]string{matched, primary}, supporting...) {
		if c != "" && !in(codes, c) {
			codes = append(codes, c)
		}
	}
	anyBaseline := false
	for _, c := range codes {
		f := readingOf(c, e, entered, school[c], matched)
		anyBaseline = anyBaseline || f.Baseline != nil
		r.Focus = append(r.Focus, f)
	}
	switch label, ok := rules.ImpactLabels[e.Impact]; {
	case ok:
		r.ImpactLabel = label
	case len(codes) == 0:
		r.ImpactLabel = "No focus set"
	case e.Baseline == nil && !anyBaseline:
		r.ImpactLabel = "Previous FY SSA missing"
	case site.verified == 0:
		r.ImpactLabel = "Awaiting delivery"
	default:
		r.ImpactLabel = "Awaiting follow-up"
	}
	r.Purpose, r.Intervention, r.Code = site.purpose, site.label, site.impCode
	if r.Code != "" {
		var reading *focus
		for i := range r.Focus {
			if r.Focus[i].Code == r.Code {
				reading = &r.Focus[i]
				break
			}
		}
		if reading == nil {
			f := readingOf(r.Code, e, entered, school[r.Code], e.Matched)
			reading = &f
		}
		r.Previous, r.Current = reading.Baseline, reading.Latest
	}
	return r
}
