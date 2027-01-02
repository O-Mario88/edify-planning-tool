package iapages

import (
	"context"
	"fmt"
	"net/url"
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

// choice is a filter of a tab: one with a single option is nothing to
// choose, and is not drawn.
type choice struct {
	name, label, value, blank string
	options                   [][2]string
}

// learningTab is one programme's tab as computed, before it is drawn.
type learningTab struct {
	outputs []metricTile
	// rows are every row of the family the tests are corrected over; shown
	// are those the filters keep.
	rows, shown  []LearningRow
	contribution []contribution
	filters      []choice
	caveats      []string
	// work is the activities the qualitative evidence is read from.
	work []string
	// panels are the tab's own lists beside the qualitative evidence.
	panels []evidenceList
}

type evidenceList struct {
	title string
	lines []string
	links [][2]string
}

func pick(query url.Values, name string, options [][2]string) string {
	v := query.Get(name)
	for _, o := range options {
		if o[0] == v {
			return v
		}
	}
	return ""
}

func sortedOptions(of map[string]string) [][2]string {
	out := make([][2]string, 0, len(of))
	for k, v := range of {
		out = append(out, [2]string{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i][1] != out[j][1] {
			return out[i][1] < out[j][1]
		}
		return out[i][0] < out[j][0]
	})
	return out
}

func (s *Service) programmeTab(ctx context.Context, p auth.Principal, view string, l *learners, scope schooldirectory.Scope, query url.Values) (learningTab, error) {
	switch view {
	case learnLending:
		return s.lendingLearning(ctx, p, l, query)
	case learnEdTech:
		return s.edtechLearning(ctx, p, l, query)
	case learnVisits:
		return s.visitsLearning(ctx, l, scope, query)
	}
	return s.trainingLearning(ctx, p, l, query)
}

// LearningRowOf computes the tab a row belongs to again, as the reader, and
// answers the row: a finding keeps the server's own figures. It answers nil
// for a row no longer there.
func LearningRowOf(ctx context.Context, db schooldirectory.Querier, p auth.Principal, key, fy string, now time.Time) (*LearningRow, map[string]any, error) {
	programme, _, _ := strings.Cut(key, ":")
	if !slices.Contains([]string{learnTraining, learnLending, learnEdTech, learnVisits}, programme) {
		return nil, nil, nil
	}
	s := NewService(db, func() time.Time { return now })
	l, scope, err := s.learners(ctx, p, learningYear(fy, now))
	if err != nil {
		return nil, nil, err
	}
	t, err := s.programmeTab(ctx, p, programme, l, scope, url.Values{})
	if err != nil {
		return nil, nil, err
	}
	for _, r := range t.rows {
		if r.Key == key {
			return &r, map[string]any{"fy": l.fy, "period": l.period(), "programme": programme}, nil
		}
	}
	return nil, nil, nil
}

// ── Training ──

type course struct {
	key, item, name, mode, partner, by string
	pairs                              map[at]bool
	domains                            []string
	reached, delivered                 set
}

func (s *Service) trainingLearning(ctx context.Context, p auth.Principal, l *learners, query url.Values) (learningTab, error) {
	delivered, err := s.reached(ctx, l, "a.activity_type = ANY($5)", rules.Learning.TrainingTypes)
	if err != nil {
		return learningTab{}, err
	}
	partners := set{}
	focused := []exposure{}
	for _, r := range delivered {
		partners[r.partner] = true
	}
	for _, w := range l.work {
		if slices.Contains(rules.Learning.TrainingTypes, w.kind) {
			partners[w.partner] = true
			if len(w.focus) > 0 {
				focused = append(focused, w)
			}
		}
	}
	delete(partners, "")
	names, err := s.partnerNames(ctx, partners.list())
	if err != nil {
		return learningTab{}, err
	}
	groups := map[string]*course{}
	group := func(w *piece) *course {
		item, partner := w.item, w.partner
		if item == "" {
			item = "type-" + w.kind
		}
		if partner == "" {
			partner = "staff"
		}
		key := item + "|" + w.mode + "|" + partner
		if groups[key] == nil {
			g := &course{key: key, item: item, name: w.name, mode: w.mode, partner: partner, by: "Edify staff", pairs: map[at]bool{}, reached: set{}, delivered: set{}}
			if g.name == "" {
				if g.name = rules.ActivityTypes[w.kind]; g.name == "" {
					g.name = "Training"
				}
			}
			if w.partner != "" {
				if g.by = names[w.partner]; g.by == "" {
					g.by = "Partner"
				}
			}
			groups[key] = g
		}
		return groups[key]
	}
	for i := range delivered {
		g := group(&delivered[i].piece)
		g.reached.add(delivered[i].schools)
		g.delivered[delivered[i].activity] = true
	}
	anyExposed := map[at]bool{}
	for _, w := range focused {
		g := group(w.piece)
		g.delivered[w.activity] = true
		g.reached[w.school] = true
		for _, d := range w.focus {
			g.pairs[at{w.school, d}] = true
			g.domains = append(g.domains, d)
			anyExposed[at{w.school, d}] = true
		}
	}
	ordered := make([]*course, 0, len(groups))
	items, modes, by := map[string]string{}, map[string]string{}, map[string]string{}
	for _, g := range groups {
		ordered = append(ordered, g)
		items[g.item], modes[g.mode], by[g.partner] = g.name, deliveryMode(g.mode), g.by
	}
	sort.Slice(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		return slices.Compare([]string{a.name, a.mode, a.by, a.key}, []string{b.name, b.mode, b.by, b.key}) < 0
	})
	t := learningTab{caveats: []string{rules.Learning.AssociationCaveat}}
	itemOptions, modeOptions, byOptions := sortedOptions(items), sortedOptions(modes), sortedOptions(by)
	item, mode, partner := pick(query, "item", itemOptions), pick(query, "mode", modeOptions), pick(query, "partner", byOptions)
	t.filters = []choice{{"item", "Training", item, "Every training", itemOptions}, {"mode", "Delivery", mode, "Every delivery mode", modeOptions},
		{"partner", "Delivered by", partner, "Staff and partners", byOptions}}
	work, reached := set{}, set{}
	kept := []int{}
	for i, g := range ordered {
		n := len(g.reached)
		t.rows = append(t.rows, l.compare(LearningRow{Key: learnTraining + ":" + g.key, Label: g.name, Detail: deliveryMode(g.mode) + " · " + g.by}, g.domains, g.pairs, anyExposed, &n))
		if (item == "" || g.item == item) && (mode == "" || g.mode == mode) && (partner == "" || g.partner == partner) {
			kept = append(kept, i)
			work.add(g.delivered)
			reached.add(g.reached)
		}
	}
	// The family is every group the data holds: a filter narrows what is
	// shown, never the correction.
	l.finish(t.rows, rules.Learning.AssociationCaveat)
	for _, i := range kept {
		t.shown = append(t.shown, t.rows[i])
	}
	t.work = work.list()
	seen, err := s.observations(ctx, p, t.work)
	if err != nil {
		return learningTab{}, err
	}
	t.outputs = []metricTile{tile("Verified Trainings in the Compared Years", strconv.Itoa(len(work)), "IA-verified, "+l.period(), "info", ""),
		tile("Schools Reached by Verified Trainings", strconv.Itoa(len(reached)), "in your scope", "info", ""),
		tile("Training Observations Shared With IA", strconv.Itoa(seen.count), "Regional Lead rubric, delivery quality", "info", "")}
	line := fmt.Sprintf("%d %s", seen.count, plural(seen.count, "shared observation"))
	if seen.rubric != nil {
		line += fmt.Sprintf(" · mean rubric %.1f of 4", *seen.rubric)
	}
	lines := []string{line}
	if seen.advice != "" {
		lines = append(lines, "Recommendations: "+seen.advice)
	}
	t.panels = []evidenceList{{title: "Regional Lead training observations", lines: append(lines, rules.Learning.ObservationNote)}}
	t.contribution, err = s.contributions(ctx, l)
	return t, err
}

func deliveryMode(mode string) string {
	if label := rules.Learning.DeliveryModes[mode]; label != "" {
		return label
	}
	return mode
}

func (s *Service) partnerNames(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `SELECT id, name FROM partner WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("iapages: the partners' names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("iapages: a partner's name: %w", err)
		}
		out[id] = name
	}
	return out, rows.Err()
}

type observed struct {
	count  int
	rubric *float64
	advice string
}

// observations is the Regional Lead's shared rubric on the trainings, as far
// as the reader may read it (feedback_visible_to): Impact Assessment and the
// Country Director their own country's, once shared.
func (s *Service) observations(ctx context.Context, p auth.Principal, work []string) (o observed, err error) {
	if len(work) == 0 {
		return o, nil
	}
	ratings := make([]string, len(rules.Learning.ObservationRatings))
	for i, r := range rules.Learning.ObservationRatings {
		ratings[i] = "e." + pgx.Identifier{r}.Sanitize() + "::float8"
	}
	rows, err := s.db.Query(ctx, `SELECT COALESCE(e.recommendation, ''), ARRAY[`+strings.Join(ratings, ", ")+`]
FROM cce_regional_engagement e WHERE e.kind = 'training_observation' AND e.activity_id = ANY($1)
  AND ($2 = 'Admin' OR (e.feedback_shared_at IS NOT NULL AND e.country <> '' AND e.country = (SELECT NULLIF(sp.country, '') FROM staff_profile sp WHERE sp.user_id = $3 LIMIT 1)))
ORDER BY e.held_on DESC, e.created_at DESC`, work, p.ActiveRole, p.UserID)
	if err != nil {
		return o, fmt.Errorf("iapages: the training observations: %w", err)
	}
	defer rows.Close()
	means, advice, order := []float64{}, map[string]int{}, []string{}
	for rows.Next() {
		var said string
		var marks []*float64
		if err := rows.Scan(&said, &marks); err != nil {
			return o, fmt.Errorf("iapages: a training observation: %w", err)
		}
		o.count++
		given := []float64{}
		for _, m := range marks {
			if m != nil {
				given = append(given, *m)
			}
		}
		if len(given) > 0 {
			means = append(means, evidencestats.Mean(given))
		}
		if said != "" {
			if advice[said] == 0 {
				order = append(order, said)
			}
			advice[said]++
		}
	}
	if err := rows.Err(); err != nil {
		return o, fmt.Errorf("iapages: the training observations: %w", err)
	}
	if len(means) > 0 {
		o.rubric = rounded(evidencestats.Mean(means), 1)
	}
	sort.SliceStable(order, func(i, j int) bool { return advice[order[i]] > advice[order[j]] })
	parts := []string{}
	for _, k := range order {
		label := rules.Learning.Recommendations[k]
		if label == "" {
			label = k
		}
		parts = append(parts, fmt.Sprintf("%s %d", label, advice[k]))
	}
	o.advice = strings.Join(parts, ", ")
	return o, nil
}

// contribution is one SSA domain's movement over every verified training and
// visit (attribution_service.intervention_contribution).
type contribution struct {
	label, rule, grade          string
	measured, trainings, visits int
	change, without             *float64
	improved, declined          *int
}

func (s *Service) contributions(ctx context.Context, l *learners) ([]contribution, error) {
	book, err := s.readMeasurementBook(ctx)
	if err != nil {
		return nil, err
	}
	pairs := classify(l.readings, book, l.countries)
	type work struct{ activities, schools set }
	trainings, visits := map[string]work{}, map[string]work{}
	for _, w := range l.work {
		into := trainings
		switch {
		case slices.Contains(rules.Learning.VisitTypes, w.kind):
			into = visits
		case !slices.Contains(rules.Learning.TrainingTypes, w.kind):
			continue
		}
		for _, d := range w.focus {
			if into[d].activities == nil {
				into[d] = work{set{}, set{}}
			}
			into[d].activities[w.activity] = true
			into[d].schools[w.school] = true
		}
	}
	middle := func(values []float64) *float64 {
		m, ok := evidencestats.Median(values)
		if !ok {
			return nil
		}
		return rounded(m, 2)
	}
	out := []contribution{}
	for _, iv := range rules.Dashboard.Outcomes.Interventions {
		c := contribution{label: iv[1], trainings: len(trainings[iv[0]].activities), visits: len(visits[iv[0]].activities)}
		moved, without := []float64{}, []float64{}
		improved, declined := 0, 0
		for _, p := range pairs {
			if p.intervention != iv[0] {
				continue
			}
			c.measured++
			if c.rule == "" {
				c.rule = p.ruleLabel
			}
			switch p.classification {
			case changeImproved:
				improved++
			case changeDeclined:
				declined++
			}
			if p.classification != changeMaintainedStrong {
				moved = append(moved, p.delta)
				if !trainings[iv[0]].schools[p.school] && !visits[iv[0]].schools[p.school] {
					without = append(without, p.delta)
				}
			}
		}
		if c.measured >= evidenceMinN {
			c.change, c.improved, c.declined = middle(moved), share(improved, c.measured), share(declined, c.measured)
		}
		if len(without) >= evidenceMinN {
			c.without = middle(without)
		}
		c.grade, _ = evidenceGrade(c.measured, nil, nil)["grade"].(string)
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.change == nil) != (b.change == nil) {
			return b.change == nil
		}
		if a.change != nil && *a.change != *b.change {
			return *a.change > *b.change
		}
		return a.label < b.label
	})
	return out, nil
}

// ── Lending ──

func (s *Service) lendingLearning(ctx context.Context, p auth.Principal, l *learners, query url.Values) (learningTab, error) {
	const every, unnamed = "all", "none"
	loans, args, err := s.impactLoans(ctx, p, l)
	if err != nil {
		return learningTab{}, err
	}
	paid, err := s.disbursements(ctx, loans, args)
	if err != nil {
		return learningTab{}, err
	}
	purposes, financed, anyExposed := map[string]string{}, set{}, map[at]bool{}
	for i := range paid {
		d := &paid[i]
		if d.purpose == "" {
			d.purpose = unnamed
		}
		if purposes[d.purpose] == "" {
			if purposes[d.purpose] = d.label; d.label == "" {
				purposes[d.purpose] = "No purpose recorded"
			}
		}
		financed[d.school] = true
		if w, ok := l.windows[d.school]; ok && !d.on.After(w.end) {
			for _, domain := range rules.Learning.LendingDomains {
				anyExposed[at{d.school, domain}] = true
			}
		}
	}
	options := sortedOptions(purposes)
	purpose := pick(query, "purpose", options)
	t := learningTab{caveats: []string{rules.Learning.AssociationCaveat, rules.Learning.LendingCaveat},
		filters: []choice{{"purpose", "Loan purpose", purpose, "Every loan purpose", options}}}
	for _, g := range append([][2]string{{every, "Every loan purpose"}}, options...) {
		exposed, young := set{}, []string(nil)
		for _, d := range paid {
			w, ok := l.windows[d.school]
			if (g[0] != every && d.purpose != g[0]) || !ok || !w.holds(d.on) {
				continue
			}
			exposed[d.school] = true
			if int(w.end.Sub(d.on).Hours()/24) < d.followUp {
				young = []string{flagImmature}
			}
		}
		for _, domain := range rules.Learning.LendingDomains {
			pairs, n := map[at]bool{}, len(exposed)
			for school := range exposed {
				pairs[at{school, domain}] = true
			}
			t.rows = append(t.rows, l.compare(LearningRow{Key: learnLending + ":" + g[0] + ":" + domain, Label: g[1], Detail: domainLabel(domain), flags: young},
				[]string{domain}, pairs, anyExposed, &n))
		}
	}
	l.finish(t.rows, rules.Learning.LendingCaveat)
	shown := purpose
	if shown == "" {
		shown = every
	}
	for _, r := range t.rows {
		if strings.Split(r.Key, ":")[1] == shown {
			t.shown = append(t.shown, r)
		}
	}
	var used int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM bt_loan_purpose_allocation x WHERE x.loan_id IN `+loans+` AND x.status = 'verified'`, args...).Scan(&used); err != nil {
		return learningTab{}, fmt.Errorf("iapages: the loan use verified: %w", err)
	}
	concluded, lines, err := s.loanConclusions(ctx, loans, args, purpose)
	if err != nil {
		return learningTab{}, err
	}
	t.panels = []evidenceList{{title: "Verified loan impact conclusions", lines: lines}}
	t.outputs = []metricTile{tile("Schools With Disbursed School Loans", strconv.Itoa(len(financed)), "any disbursement not reversed", "info", ""),
		tile("Loan Purpose Use Verified by IA", strconv.Itoa(used), "purpose allocations", "info", ""),
		tile("Loan Impact Conclusions Verified", strconv.Itoa(concluded), "prepared and verified by different people", "info", "")}
	return t, nil
}

// loanConclusions is the verified conclusions by class, the verified
// enrolment change, and the newest conclusions in words.
func (s *Service) loanConclusions(ctx context.Context, loans string, args []any, purpose string) (int, []string, error) {
	where, withPurpose := `a.loan_id IN `+loans+` AND a.ia_status = '`+rules.Lending.IAVerified+`'`, slices.Clone(args)
	if purpose != "" && purpose != "none" {
		withPurpose = append(withPurpose, purpose)
		where += ` AND l.purpose_id = $` + strconv.Itoa(len(withPurpose))
	}
	rows, err := s.db.Query(ctx, `SELECT a.classification, count(*) FROM bt_loan_impact_assessment a JOIN bt_mfi_loan l ON l.id = a.loan_id WHERE `+where+`
GROUP BY 1 ORDER BY 2 DESC, 1`, withPurpose...)
	if err != nil {
		return 0, nil, fmt.Errorf("iapages: the loan conclusions: %w", err)
	}
	class := func(code string) string {
		if label := rules.Lending.ClassificationLabels[code]; label != "" {
			return label
		}
		return code
	}
	total, lines := 0, []string{}
	for rows.Next() {
		var code string
		var n int
		if err := rows.Scan(&code, &n); err != nil {
			rows.Close()
			return 0, nil, fmt.Errorf("iapages: a loan conclusion: %w", err)
		}
		total += n
		lines = append(lines, fmt.Sprintf("%s · %d", class(code), n))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, fmt.Errorf("iapages: the loan conclusions: %w", err)
	}
	if len(lines) == 0 {
		lines = append(lines, "No conclusion verified yet.")
	}

	rows, err = s.db.Query(ctx, `SELECT x.loan_id, x.kind, x.learner_count FROM bt_enrolment_snapshot x WHERE x.loan_id IN `+loans+` AND x.status = '`+rules.Lending.EvidenceVerified+`'
ORDER BY x.loan_id, x.as_of_date`, args...)
	if err != nil {
		return 0, nil, fmt.Errorf("iapages: the verified enrolment: %w", err)
	}
	type counted struct{ before, after *int }
	byLoan := map[string]*counted{}
	for rows.Next() {
		var loan, kind string
		var n int
		if err := rows.Scan(&loan, &kind, &n); err != nil {
			rows.Close()
			return 0, nil, fmt.Errorf("iapages: a verified enrolment: %w", err)
		}
		if byLoan[loan] == nil {
			byLoan[loan] = &counted{}
		}
		if kind != rules.Lending.BaselineKind {
			byLoan[loan].after = &n
		} else if byLoan[loan].before == nil {
			byLoan[loan].before = &n
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, fmt.Errorf("iapages: the verified enrolment: %w", err)
	}
	changes := []float64{}
	for _, c := range byLoan {
		if c.before != nil && *c.before != 0 && c.after != nil {
			changes = append(changes, float64(*c.after-*c.before)/float64(*c.before)*100)
		}
	}
	one := 1.0
	grade, _ := evidenceGrade(len(changes), &one, nil)["label"].(string)
	line := fmt.Sprintf("Verified enrolment: %d loans with a verified baseline and follow-up · %s", len(changes), grade)
	if m, ok := evidencestats.Median(changes); ok {
		line = fmt.Sprintf("Verified enrolment: median change %.1f%% across %d loans · %s", evidencestats.Round(m, 1), len(changes), grade)
	}
	lines = append(lines, line)

	rows, err = s.db.Query(ctx, `SELECT sc.name, a.classification, a.narrative, a.limitations FROM bt_loan_impact_assessment a JOIN bt_mfi_loan l ON l.id = a.loan_id
JOIN school sc ON sc.id = l.school_id WHERE `+where+` ORDER BY a.ia_verified_at DESC NULLS LAST, a.id LIMIT 5`, withPurpose...)
	if err != nil {
		return 0, nil, fmt.Errorf("iapages: the newest loan conclusions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var school, code, narrative, limits string
		if err := rows.Scan(&school, &code, &narrative, &limits); err != nil {
			return 0, nil, fmt.Errorf("iapages: a newest loan conclusion: %w", err)
		}
		lines = append(lines, fmt.Sprintf("%s · %s: %s Limitations: %s", school, class(code), clipText(narrative, 200), clipText(limits, 120)))
	}
	return total, lines, rows.Err()
}

// clipText is truncatechars: at most n characters, the last an ellipsis
// when some were left out.
func clipText(t string, n int) string {
	r := []rune(t)
	if len(r) <= n {
		return t
	}
	return strings.TrimRight(string(r[:n-1]), " ") + "…"
}

// ── EdTech ──

func (s *Service) edtechLearning(ctx context.Context, p auth.Principal, l *learners, query url.Values) (learningTab, error) {
	domain := rules.Learning.LearningEnvironment
	type source struct {
		key, label       string
		exposed, reached set
	}
	trainings := &source{"trainings", "EdTech trainings", set{}, set{}}
	project := &source{"project", "EdTech Pilot project (" + rules.Learning.EdTechProject + ")", set{}, set{}}
	loans := &source{"loans", "EdTech loans", set{}, set{}}
	placed := &source{"deployments", "Confirmed deployments", set{}, set{}}
	sources := []*source{trainings, project, loans, placed}
	work := set{}
	for _, w := range l.work {
		if w.category == rules.Learning.EdTechCategory {
			trainings.exposed[w.school], work[w.activity] = true, true
		}
		if w.project == rules.Learning.EdTechProject {
			project.exposed[w.school], work[w.activity] = true, true
		}
	}
	reachable, args, err := s.impactLoans(ctx, p, l)
	if err != nil {
		return learningTab{}, err
	}
	paid, err := s.disbursements(ctx, reachable, args)
	if err != nil {
		return learningTab{}, err
	}
	for _, d := range paid {
		if !d.edtech {
			continue
		}
		loans.reached[d.school] = true
		if w, ok := l.windows[d.school]; ok && w.holds(d.on) {
			loans.exposed[d.school] = true
		}
	}
	checks, err := s.deployments(ctx, l, placed.exposed, placed.reached)
	if err != nil {
		return learningTab{}, err
	}
	delivered, err := s.reached(ctx, l, "(i.programme_category = $5 OR pj.code = $6)", rules.Learning.EdTechCategory, rules.Learning.EdTechProject)
	if err != nil {
		return learningTab{}, err
	}
	for _, r := range delivered {
		work[r.activity] = true
		if r.category == rules.Learning.EdTechCategory {
			trainings.reached.add(r.schools)
		}
		if r.project == rules.Learning.EdTechProject {
			project.reached.add(r.schools)
		}
	}
	anyExposed, anyReached := map[at]bool{}, set{}
	options := [][2]string{}
	for _, x := range sources {
		x.reached.add(x.exposed)
		anyReached.add(x.reached)
		for school := range x.exposed {
			anyExposed[at{school, domain}] = true
		}
		options = append(options, [2]string{x.key, x.label})
	}
	chosen, all := pick(query, "source", options), len(anyReached)
	t := learningTab{caveats: []string{rules.Learning.EdTechCaveat, rules.Learning.AssociationCaveat}, work: work.list(),
		filters: []choice{{"source", "Exposure", chosen, "Every exposure", options}}}
	proxy := []string{flagProxy}
	t.rows = append(t.rows, l.compare(LearningRow{Key: learnEdTech + ":any", Label: "Any EdTech exposure", Detail: "Trainings, the pilot project, loans or deployments", flags: proxy},
		[]string{domain}, anyExposed, anyExposed, &all))
	for _, x := range sources {
		pairs, n := map[at]bool{}, len(x.reached)
		for school := range x.exposed {
			pairs[at{school, domain}] = true
		}
		t.rows = append(t.rows, l.compare(LearningRow{Key: learnEdTech + ":" + x.key, Label: x.label, Detail: domainLabel(domain), flags: proxy}, []string{domain}, pairs, anyExposed, &n))
	}
	l.finish(t.rows, rules.Learning.EdTechCaveat)
	for i, r := range t.rows {
		if chosen == "" || i == 0 || r.Key == learnEdTech+":"+chosen {
			t.shown = append(t.shown, r)
		}
	}
	working, line := "—", "units working not measured"
	if pct := share(checks.working, checks.units); pct != nil {
		working = percent(*pct)
		line = fmt.Sprintf("%d of %d units working (%d%%)", checks.working, checks.units, *pct)
	}
	t.outputs = []metricTile{tile("Verified EdTech Trainings", strconv.Itoa(len(work)), "IA-verified, "+l.period(), "info", ""),
		tile("Confirmed EdTech Deployments in Scope", strconv.Itoa(checks.placed), "confirmed by a second reader", "info", ""),
		tile("EdTech Units Working at Last Check", working, fmt.Sprintf("of %d units checked", checks.units), "info", ""),
		tile("EdTech Loans Disbursed to Schools", strconv.Itoa(len(loans.reached)), "schools with an EdTech-purpose loan", "info", "")}
	t.panels = []evidenceList{{title: "EdTech checks", lines: append([]string{
		fmt.Sprintf("%d of %d confirmed deployments checked · %s", checks.checked, checks.placed, line),
		fmt.Sprintf("At the last check: %d teachers and %d learners using the technology", checks.teachers, checks.pupils)}, checks.issues...)}}
	return t, nil
}

type deploymentChecks struct {
	placed, checked, units, working, teachers, pupils int
	issues                                            []string
}

// deployments is the confirmed technology at the compared schools with its
// latest confirmed check, and the newest problems reported.
func (s *Service) deployments(ctx context.Context, l *learners, exposed, reached set) (c deploymentChecks, err error) {
	if len(l.ids) == 0 {
		return c, nil
	}
	rows, err := s.db.Query(ctx, `SELECT d.school_id, d.deployed_on, d.quantity, k.found IS NOT NULL, COALESCE(k.units_functional, 0), COALESCE(k.teachers_using, 0), COALESCE(k.learners_using, 0)
FROM impact_edtech_deployment d LEFT JOIN LATERAL (SELECT true AS found, x.units_functional, x.teachers_using, x.learners_using FROM impact_edtech_check x
  WHERE x.deployment_id = d.id AND x.verification_status = 'confirmed' AND x.deleted_at IS NULL ORDER BY x.checked_on DESC, x.created_at DESC LIMIT 1) k ON true
WHERE d.school_id = ANY($1) AND d.verification_status = 'confirmed' AND d.deleted_at IS NULL`, l.ids)
	if err != nil {
		return c, fmt.Errorf("iapages: the technology placed: %w", err)
	}
	for rows.Next() {
		var school string
		var on time.Time
		var quantity, working, teachers, pupils int
		var checked bool
		if err := rows.Scan(&school, &on, &quantity, &checked, &working, &teachers, &pupils); err != nil {
			rows.Close()
			return c, fmt.Errorf("iapages: a technology placed: %w", err)
		}
		c.placed++
		reached[school] = true
		if w, ok := l.windows[school]; ok && w.holds(on) {
			exposed[school] = true
		}
		if checked {
			c.checked, c.units, c.working = c.checked+1, c.units+quantity, c.working+working
			c.teachers, c.pupils = c.teachers+teachers, c.pupils+pupils
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return c, fmt.Errorf("iapages: the technology placed: %w", err)
	}
	rows, err = s.db.Query(ctx, `SELECT sc.name, x.checked_on, x.issues FROM impact_edtech_check x JOIN impact_edtech_deployment d ON d.id = x.deployment_id
JOIN school sc ON sc.id = d.school_id WHERE d.school_id = ANY($1) AND x.verification_status = 'confirmed' AND x.deleted_at IS NULL AND x.issues <> '' ORDER BY x.checked_on DESC, x.id LIMIT 5`, l.ids)
	if err != nil {
		return c, fmt.Errorf("iapages: the technology's problems: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var school, issues string
		var on time.Time
		if err := rows.Scan(&school, &on, &issues); err != nil {
			return c, fmt.Errorf("iapages: a technology's problem: %w", err)
		}
		c.issues = append(c.issues, fmt.Sprintf("%s · %s: %s", school, on.Format("2 Jan 2006"), clipText(issues, 180)))
	}
	return c, rows.Err()
}

// ── Visits ──

func (s *Service) visitsLearning(ctx context.Context, l *learners, scope schooldirectory.Scope, query url.Values) (learningTab, error) {
	pairs, visits, schools := map[string]map[at]bool{}, set{}, set{}
	for _, w := range l.work {
		if !slices.Contains(rules.Learning.VisitTypes, w.kind) {
			continue
		}
		visits[w.activity], schools[w.school] = true, true
		for _, d := range w.focus {
			if pairs[d] == nil {
				pairs[d] = map[at]bool{}
			}
			pairs[d][at{w.school, d}] = true
		}
	}
	t := learningTab{caveats: []string{rules.Learning.AssociationCaveat}, work: visits.list()}
	options := [][2]string{}
	if len(l.readings) > 0 {
		for _, iv := range rules.Dashboard.Outcomes.Interventions {
			r := l.compare(LearningRow{Key: learnVisits + ":" + iv[0], Label: iv[1], Detail: "Focused verified visits", Domain: iv[0]}, []string{iv[0]}, pairs[iv[0]], pairs[iv[0]], nil)
			if r.Exposed > 0 {
				options = append(options, iv)
			}
			t.rows = append(t.rows, r)
		}
	}
	l.finish(t.rows, rules.Learning.AssociationCaveat)
	chosen := pick(query, "intervention", options)
	t.filters = []choice{{"intervention", "Intervention", chosen, "Every intervention", options}}
	for _, r := range t.rows {
		if chosen == "" || r.Domain == chosen {
			t.shown = append(t.shown, r)
		}
	}
	t.outputs = []metricTile{tile("Verified Visits in SSA Windows", strconv.Itoa(len(visits)), "between each school's two readings", "info", ""),
		tile("Schools With a Verified Visit in Window", strconv.Itoa(len(schools)), "of the schools measured", "info", "")}
	lines, err := s.visitEffectiveness(ctx, scope)
	t.panels = []evidenceList{{title: "School Visit Effectiveness cohort", lines: lines, links: [][2]string{{"Open Country Profile", "/country-profile"}}}}
	return t, err
}

// visitEffectiveness is the School Visit Effectiveness cohort's own figure:
// how the visits delivered between a school's two fixed assessments move with
// its overall change.
func (s *Service) visitEffectiveness(ctx context.Context, scope schooldirectory.Scope) ([]string, error) {
	lr := rules.Learning
	from, to := lr.EffectivenessBaseline, lr.EffectivenessFollowUp
	visited, changed := []float64{}, []float64{}
	schools := 0
	if !scope.SummaryOnly {
		where, args := activeSchools(scope)
		n := len(args)
		args = append(args, from, to, lr.VisitTypes, lr.DeliveredStatuses)
		arg := func(i int) string { return "$" + strconv.Itoa(n+i) }
		latest := func(year string) string {
			return `(SELECT DISTINCT ON (school_id) school_id, date_of_ssa, average_score::float8 AS average FROM ssa_record
  WHERE fy = ` + year + ` AND verification_status = 'confirmed' AND deleted_at IS NULL ORDER BY school_id, date_of_ssa DESC, created_at DESC)`
		}
		rows, err := s.db.Query(ctx, `SELECT f.average - b.average, (SELECT count(*) FROM activity a WHERE a.school_id = s.id AND a.activity_type = ANY(`+arg(3)+`) AND a.deleted_at IS NULL
    AND a.status = ANY(`+arg(4)+`) AND COALESCE(a.planned_date, (a.scheduled_date AT TIME ZONE 'UTC')::date) > (b.date_of_ssa AT TIME ZONE 'UTC')::date
    AND COALESCE(a.planned_date, (a.scheduled_date AT TIME ZONE 'UTC')::date) <= (f.date_of_ssa AT TIME ZONE 'UTC')::date)
FROM school s JOIN `+latest(arg(1))+` b ON b.school_id = s.id JOIN `+latest(arg(2))+` f ON f.school_id = s.id
WHERE `+where+` AND f.date_of_ssa > b.date_of_ssa ORDER BY s.id`, args...)
		if err != nil {
			return nil, fmt.Errorf("iapages: the visit effectiveness cohort: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var change *float64
			var n int
			if err := rows.Scan(&change, &n); err != nil {
				return nil, fmt.Errorf("iapages: a school of the cohort: %w", err)
			}
			schools++
			if change != nil {
				visited, changed = append(visited, float64(n)), append(changed, *change)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iapages: the visit effectiveness cohort: %w", err)
		}
	}
	excluded := make([]string, len(lr.EffectivenessExcluded))
	for i, y := range lr.EffectivenessExcluded {
		excluded[i] = "FY" + y
	}
	cohort := fmt.Sprintf("%d comparable schools, FY%s → FY%s", schools, from, to)
	if len(excluded) > 0 {
		cohort += " (" + strings.Join(excluded, ", ") + " excluded)"
	}
	verdict, n := "insufficient sample", schools
	if len(visited) >= lr.EffectivenessMinSchools {
		if r, p, ok := evidencestats.Pearson(visited, changed); ok {
			n, verdict = len(visited), "no significant association"
			if evidencestats.Round(p, 4) <= lr.SignificantP {
				verdict = "statistically significant association"
			}
			verdict += fmt.Sprintf(" (r %s, p %s, n %d)", pyFloat(evidencestats.Round(r, 4)), pyFloat(evidencestats.Round(p, 4)), n)
		} else {
			verdict = "not computable"
		}
	}
	one := 1.0
	grade, _ := evidenceGrade(n, &one, nil)["label"].(string)
	return []string{cohort, "Visits and SSA change: " + verdict + " · " + grade}, nil
}

// pyFloat is a rounded figure as Python prints it.
func pyFloat(x float64) string {
	t := strconv.FormatFloat(x, 'f', -1, 64)
	if !strings.Contains(t, ".") {
		t += ".0"
	}
	return t
}

// ── What the field says ──

func (s *Service) fieldThemes(ctx context.Context, work []string) ([]string, error) {
	if len(work) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT c.challenge_type, count(DISTINCT c.id) FROM daily_debrief_challenge c JOIN daily_debrief d ON d.id = c.debrief_id
WHERE d.deleted_at IS NULL AND NOT d.is_restricted_incident AND EXISTS (SELECT 1 FROM daily_debrief_activity_link k WHERE k.debrief_id = d.id AND k.activity_id = ANY($1))
GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 8`, work)
	if err != nil {
		return nil, fmt.Errorf("iapages: the field challenges: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (string, error) {
		var kind string
		var n int
		if err := r.Scan(&kind, &n); err != nil {
			return "", fmt.Errorf("iapages: a field challenge: %w", err)
		}
		if label := rules.Learning.ChallengeLabels[kind]; label != "" {
			kind = label
		}
		return fmt.Sprintf("%s · %d", kind, n), nil
	})
}

// visitFeedback is the newest feedback on the visits, or on the visit a
// training was paired with.
func (s *Service) visitFeedback(ctx context.Context, work []string) ([]string, error) {
	if len(work) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT COALESCE(sc.name, ''), f.created_at, f.finding, CASE WHEN jsonb_typeof(f.improvements) = 'array' THEN f.improvements ELSE '[]'::jsonb END
FROM school_visit_feedback f JOIN activity a ON a.id = f.activity_id LEFT JOIN school sc ON sc.id = a.school_id
WHERE f.activity_id = ANY($1) OR f.activity_id IN (SELECT t.paired_school_visit_id FROM activity t WHERE t.id = ANY($1)) ORDER BY f.created_at DESC, f.id LIMIT 5`, work)
	if err != nil {
		return nil, fmt.Errorf("iapages: the visit feedback: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (string, error) {
		var school, finding string
		var on time.Time
		var better []any
		if err := r.Scan(&school, &on, &finding, &better); err != nil {
			return "", fmt.Errorf("iapages: a visit's feedback: %w", err)
		}
		line := fmt.Sprintf("%s · %s: %s", school, localDay(on).Format("2 Jan 2006"), clipText(finding, 220))
		parts := []string{}
		for _, b := range better[:min(5, len(better))] {
			parts = append(parts, fmt.Sprint(b))
		}
		if len(parts) > 0 {
			line += " (" + strings.Join(parts, ", ") + ")"
		}
		return line, nil
	})
}
