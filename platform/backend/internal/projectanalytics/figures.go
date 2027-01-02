package projectanalytics

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusteroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

type pair struct {
	school                  string
	baseline, latest, delta float64
}

// movement is _collect_ssa_deltas: the annual before and after of a set of
// schools on a set of interventions, and which schools improved or declined.
type movement struct {
	baseline, latest, delta *float64
	pairs                   []pair
	schools                 int
	improved, declined      map[string]bool
}

type set map[string]bool

func (s set) sorted() []string {
	out := make([]string, 0, len(s))
	for v := range s {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

func average(pairs []pair, of func(pair) float64) *float64 {
	if len(pairs) == 0 {
		return nil
	}
	values := make([]float64, len(pairs))
	for i, p := range pairs {
		values[i] = of(p)
	}
	return meanOf(values)
}

func meanOf(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	m := round(schooldirectory.PySum(values)/float64(len(values)), 2)
	return &m
}

func baselineOf(p pair) float64 { return p.baseline }
func latestOf(p pair) float64   { return p.latest }
func deltaOf(p pair) float64    { return p.delta }

func (d *data) movement(schools, interventions set, fy string) movement {
	m := movement{improved: map[string]bool{}, declined: map[string]bool{}}
	year, _ := strconv.Atoi(fy)
	start, end := yearRange(year)
	for _, id := range schools.sorted() {
		country := d.schools[id].country
		deltas, compared := []float64{}, []string{}
		for _, code := range interventions.sorted() {
			var before, first, last *reading
			readings := d.readings[[2]string{id, code}]
			for i := range readings {
				r := &readings[i]
				switch {
				case r.at.Before(start):
					before = r
				case r.at.Before(end):
					if first == nil {
						first = r
					}
					last = r
				}
			}
			if last == nil {
				continue
			}
			base := before
			if base == nil {
				base = first
			}
			if !last.at.After(base.at) {
				continue
			}
			_, delta, ok := d.book.Pair(code, country, base.score, last.score,
				base.at.UTC().Format(time.DateOnly), last.at.UTC().Format(time.DateOnly))
			if !ok {
				continue
			}
			m.pairs = append(m.pairs, pair{id, base.score, last.score, last.score - base.score})
			deltas, compared = append(deltas, delta), append(compared, code)
		}
		if len(deltas) == 0 {
			continue
		}
		m.schools++
		switch d.book.Mean(round(schooldirectory.PySum(deltas)/float64(len(deltas)), 4), compared, country) {
		case clusteroversight.Improved():
			m.improved[id] = true
		case clusteroversight.Declined():
			m.declined[id] = true
		}
	}
	m.baseline, m.latest, m.delta = average(m.pairs, baselineOf), average(m.pairs, latestOf), average(m.pairs, deltaOf)
	return m
}

// classify is _classify_project: the verdict from SSA movement alone.
func (d *data) classify(m movement, interventions set) string {
	switch {
	case m.schools == 0:
		return notMeasurable
	case m.schools < rules.MinMeasurableSchools:
		return insufficient
	case m.delta == nil:
		return notMeasurable
	}
	switch d.book.Mean(*m.delta, interventions.sorted(), "") {
	case clusteroversight.Improved():
		if *m.delta >= rules.GreatImpactDelta {
			return greatImpact
		}
		return positiveImpact
	case clusteroversight.Declined():
		return negativeImpact
	}
	return noImpact
}

func unit(x float64) float64 { return min(1, max(0, x)) }

type detail struct {
	code string
	m    movement
}

type projectRow struct {
	id, name, classification string
	codes                    set
	details                  []detail
	assigned                 int
	supported                set
	planned, delivered       int
	rate                     int
	m                        movement
	score                    *int
	budget                   int64
	perImproved              *int64
}

func (r projectRow) interventions() string {
	if len(r.codes) == 0 {
		return "—"
	}
	names := []string{}
	for _, code := range r.codes.sorted() {
		names = append(names, interventionAbbr(code))
	}
	return strings.Join(names, ", ")
}

func costPer(budget int64, improved int) *int64 {
	if improved == 0 {
		return nil
	}
	n := int64(whole(float64(budget) / float64(improved)))
	return &n
}

func ugxOrDash(n *int64) string {
	if n == nil {
		return "—"
	}
	return ugx(*n)
}

type partnerRow struct {
	name, project, projectID, recommendation string
	schools, rate, evidence, ia              int
	delta                                    *float64
	perImproved                              *int64
	score                                    *int
}

type adoptionRow struct {
	schoolID, schoolCode, school, project, status, evidence string
	latest                                                  *time.Time
	delta                                                   *float64
}

type interventionRow struct {
	code                    string
	baseline, latest, delta *float64
}

type trendRow struct {
	fy                 string
	projects, improved int
	delta              *float64
}

type figures struct {
	rows          []projectRow
	classes       map[string]int
	interventions []interventionRow
	partners      []partnerRow
	verdicts      map[string]int
	adoption      []adoptionRow
	trend         []trendRow

	assigned, supported             int
	teachers, leaders, students     int
	averageDelta                    *float64
	adoptionRate, evidenceRate      int
	districts                       int
	verifiedActivities, verifiedSSA int
	impactReady                     int
	budget                          int64
}

func ratio(part, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(part) / float64(total)
}

func count(acts []act, keep func(act) bool) int {
	n := 0
	for _, a := range acts {
		if keep(a) {
			n++
		}
	}
	return n
}

func filter(acts []act, keep func(act) bool) []act {
	out := []act{}
	for _, a := range acts {
		if keep(a) {
			out = append(out, a)
		}
	}
	return out
}

func (d *data) reached(acts []act, project string) set {
	out := set{}
	for _, a := range acts {
		for _, id := range a.supported(d.assigned[project]) {
			out[id] = true
		}
	}
	return out
}

func accepted(a act) bool { return a.evidence == "accepted" }
func inPlan(a act) bool   { return workcount.IsPlanned(a.status, a.dated) }

// figures is get_analytics over what was read.
func (d *data) figures() *figures {
	f := &figures{classes: map[string]int{}, verdicts: map[string]int{}}
	work := map[string][]act{}
	for _, a := range d.acts {
		work[a.project] = append(work[a.project], a)
	}
	for _, p := range d.included {
		acts := work[p.ID]
		delivered := filter(acts, act.delivered)
		row := projectRow{id: p.ID, name: p.Name, codes: set{}, assigned: len(d.assigned[p.ID]),
			planned: count(acts, inPlan), delivered: len(delivered), supported: d.reached(delivered, p.ID)}
		if d.declared[p.ID] != "" {
			row.codes[d.declared[p.ID]] = true
		}
		for _, a := range delivered {
			if a.focus != "" {
				row.codes[a.focus] = true
			}
		}
		if d.f.intervention != "" {
			for code := range row.codes {
				if code != d.f.intervention {
					delete(row.codes, code)
				}
			}
		}
		for _, a := range acts {
			row.budget += a.budget
		}
		row.m = d.movement(row.supported, row.codes, d.f.fy)
		for _, code := range row.codes.sorted() {
			row.details = append(row.details, detail{code, d.movement(row.supported, set{code: true}, d.f.fy)})
		}
		rate := ratio(row.delivered, row.planned)
		row.rate = whole(rate * 100)
		row.classification = d.classify(row.m, row.codes)
		if row.m.delta != nil && row.m.schools > 0 {
			score := whole((unit((*row.m.delta+1)/3)*0.7 + unit(rate)*0.3) * 100)
			row.score = &score
		}
		row.perImproved = costPer(row.budget, len(row.m.improved))
		if d.f.status != "" && !slices.Contains(rules.StatusFilters[d.f.status], row.classification) {
			continue
		}
		f.classes[row.classification]++
		f.rows = append(f.rows, row)
	}
	d.interventionRows(f)
	d.partnerRows(f, work)
	d.totals(f, work)
	d.adoptionRows(f, work)
	d.trendRows(f)
	return f
}

func (d *data) interventionRows(f *figures) {
	pairs, order := map[string][]pair{}, []string{}
	for _, row := range f.rows {
		for _, det := range row.details {
			if _, seen := pairs[det.code]; !seen {
				order = append(order, det.code)
				pairs[det.code] = []pair{}
			}
			pairs[det.code] = append(pairs[det.code], det.m.pairs...)
		}
	}
	for _, code := range order {
		of := pairs[code]
		f.interventions = append(f.interventions, interventionRow{code, average(of, baselineOf), average(of, latestOf), average(of, deltaOf)})
	}
	key := func(r interventionRow) float64 {
		if r.delta == nil {
			return -99
		}
		return *r.delta
	}
	sort.SliceStable(f.interventions, func(i, j int) bool { return key(f.interventions[i]) > key(f.interventions[j]) })
}

func (d *data) partnerRows(f *figures, work map[string][]act) {
	for _, row := range f.rows {
		partners := set{}
		for _, a := range work[row.id] {
			if a.partner != "" {
				partners[a.partner] = true
			}
		}
		for _, partner := range partners.sorted() {
			acts := filter(work[row.id], func(a act) bool { return a.partner == partner })
			done := filter(acts, act.delivered)
			planned := filter(acts, inPlan)
			seen := filter(acts, func(a act) bool { return a.delivered() || a.ia != "pending" })
			rate := ratio(len(done), len(planned))
			evidence := ratio(count(done, accepted), len(done))
			ia := ratio(count(seen, func(a act) bool { return a.ia == "confirmed" || a.status == "ia_verified" }), len(seen))
			timely := ratio(count(done, func(a act) bool { return a.moved == 0 }), len(done))
			costed := ratio(count(planned, func(a act) bool { return !a.costMissing }), len(planned))
			focus, schools, budget := set{}, set{}, int64(0)
			for code := range row.codes {
				focus[code] = true
			}
			for _, a := range acts {
				if a.focus != "" {
					focus[a.focus] = true
				}
				if a.school != "" {
					schools[a.school] = true
				}
				budget += a.budget
			}
			m := d.movement(d.reached(done, row.id), focus, d.f.fy)
			moved := 0.0
			if m.delta != nil {
				moved = unit((*m.delta + 1) / 2.5)
			}
			score := whole(unit(moved*0.35+rate*0.24+ia*0.12+evidence*0.12+timely*0.12+costed*0.05) * 100)
			out := partnerRow{name: d.partnerNames[partner], project: row.name, projectID: row.id, schools: len(schools),
				rate: whole(rate * 100), evidence: whole(evidence * 100), ia: whole(ia * 100), delta: m.delta,
				perImproved: costPer(budget, len(m.improved)), recommendation: partnerVerdict(score, len(done), m.schools)}
			if out.name == "" {
				out.name = "Partner"
			}
			if out.recommendation != insufficient {
				out.score = &score
			}
			f.verdicts[out.recommendation]++
			f.partners = append(f.partners, out)
		}
	}
	key := func(r partnerRow) int {
		if r.score == nil {
			return -1
		}
		return *r.score
	}
	sort.SliceStable(f.partners, func(i, j int) bool { return key(f.partners[i]) > key(f.partners[j]) })
}

// partnerVerdict is _classify_partner.
func partnerVerdict(score, completed, measurable int) string {
	switch {
	case completed < rules.MinPartnerActivities || measurable < 2:
		return insufficient
	case score >= 85:
		return "Scale Up"
	case score >= 70:
		return "Keep Active"
	case score >= 50:
		return "Under Review"
	}
	return "Drop / Do Not Renew"
}

func (d *data) totals(f *figures, work map[string][]act) {
	assigned, supported, districts, deltas := set{}, set{}, set{}, []float64{}
	delivered := []act{}
	for _, row := range f.rows {
		for id := range d.assigned[row.id] {
			assigned[id] = true
		}
		for id := range row.supported {
			supported[id] = true
		}
		if row.m.delta != nil {
			deltas = append(deltas, *row.m.delta)
		}
		if row.classification != notMeasurable && row.classification != insufficient {
			f.impactReady++
		}
		f.budget += row.budget
		delivered = append(delivered, filter(work[row.id], act.delivered)...)
	}
	for _, a := range delivered {
		f.teachers += a.teachers
		f.leaders += a.leaders
	}
	for id := range supported {
		f.students += d.schools[id].enrolment
		districts[d.schools[id].district] = true
	}
	for id := range assigned {
		f.verifiedSSA += d.confirmedSSASchool[id]
	}
	f.assigned, f.supported, f.districts = len(assigned), len(supported), len(districts)
	f.averageDelta = meanOf(deltas)
	f.adoptionRate = whole(ratio(len(supported), len(assigned)) * 100)
	f.evidenceRate = whole(ratio(count(delivered, accepted), len(delivered)) * 100)
	f.verifiedActivities = len(delivered)
}

func (d *data) adoptionRows(f *figures, work map[string][]act) {
	for _, row := range f.rows {
		for _, id := range row.supported.sorted() {
			acts := filter(work[row.id], func(a act) bool { return a.delivered() && a.school == id })
			done := count(acts, accepted)
			deltas := []float64{}
			for _, det := range row.details {
				for _, p := range det.m.pairs {
					if p.school == id {
						deltas = append(deltas, p.delta)
					}
				}
			}
			out := adoptionRow{schoolID: id, schoolCode: d.schools[id].code, school: d.schools[id].name, project: row.name,
				status: "Low", evidence: fmt.Sprintf("%d/%d accepted", done, len(acts)), delta: meanOf(deltas)}
			rate := ratio(done, len(acts))
			improved := out.delta != nil && d.book.Mean(*out.delta, row.codes.sorted(), "") == clusteroversight.Improved()
			switch {
			case len(acts) >= 2 && rate >= 0.8 && improved:
				out.status = "High"
			case rate > 0:
				out.status = "Moderate"
			}
			for _, a := range acts {
				if a.planned != nil && (out.latest == nil || a.planned.After(*out.latest)) {
					out.latest = a.planned
				}
			}
			f.adoption = append(f.adoption, out)
		}
	}
	rank := map[string]int{"Low": 0, "Moderate": 1, "High": 2}
	sort.SliceStable(f.adoption, func(i, j int) bool {
		a, b := f.adoption[i], f.adoption[j]
		if a.status != b.status {
			return rank[a.status] < rank[b.status]
		}
		return a.school < b.school
	})
	f.adoption = f.adoption[:min(12, len(f.adoption))]
}

func (d *data) trendRows(f *figures) {
	year, _ := strconv.Atoi(d.f.fy)
	for y := max(2025, year-3); y <= year; y++ {
		fy := strconv.Itoa(y)
		improved, deltas := set{}, []float64{}
		out := trendRow{fy: fy}
		for _, row := range f.rows {
			acts := filter(d.past[fy], func(a act) bool { return a.project == row.id })
			m := d.movement(d.reached(acts, row.id), row.codes, fy)
			if m.schools == 0 {
				continue
			}
			out.projects++
			deltas = append(deltas, *m.delta)
			for id := range m.improved {
				improved[id] = true
			}
		}
		out.improved, out.delta = len(improved), meanOf(deltas)
		f.trend = append(f.trend, out)
	}
}

// best, review and watch are the three short lists.
func (f *figures) list(keep ...string) []projectRow {
	out := []projectRow{}
	for _, r := range f.rows {
		if slices.Contains(keep, r.classification) {
			out = append(out, r)
		}
	}
	return out
}

func (f *figures) best() []projectRow {
	out := f.list(greatImpact, positiveImpact)
	key := func(r projectRow) int {
		if r.score == nil || *r.score == 0 {
			return -1
		}
		return *r.score
	}
	sort.SliceStable(out, func(i, j int) bool { return key(out[i]) > key(out[j]) })
	return out[:min(3, len(out))]
}

func (f *figures) review() []projectRow {
	out := f.list(noImpact, insufficient, notMeasurable)
	return out[:min(3, len(out))]
}

func (f *figures) watch() []projectRow {
	out := f.list(negativeImpact)
	return out[:min(3, len(out))]
}
