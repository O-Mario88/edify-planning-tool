package programlead

import (
	"slices"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// analysis is the dashboard's second view: the comparisons behind the six
// figures.
func (v *view) analysis(t *tables, goals map[string]achieved) ([]*screensv1.PageBlock, error) {
	_, rows := v.nations(t)
	of := map[string]*tally{}
	for _, x := range rows {
		of[x.Key] = x
	}
	names, planned, done, staff, partner := []string{}, []float64{}, []float64{}, []float64{}, []float64{}
	// A country with no approved targets has no bar: none is not zero.
	measured, achieved := []string{}, []float64{}
	for _, p := range v.countries {
		x := of[p.ID]
		if x == nil {
			if _, apart := v.awayAt(p.ID); apart {
				continue // Named below as missing, not drawn as nothing.
			}
			x = &tally{}
		}
		names = append(names, p.Name)
		planned, done = append(planned, float64(x.Expected)), append(done, float64(x.Done))
		if g := goals[p.ID]; g.Pct != nil {
			measured, achieved = append(measured, p.Name), append(achieved, *g.Pct)
		}
		staff, partner = append(staff, float64(x.Done-x.PartnerDone)), append(partner, float64(x.PartnerDone))
	}
	out := []*screensv1.PageBlock{v.trend(t), regional.Bars("Planned and completed by country", "Activities in the plan, and those done", names, regional.Series("Planned", planned), regional.Series("Completed", done))}
	if len(measured) > 0 {
		out = append(out, regional.Bars("Priority achievement by country", "Percent of approved targets, verified. A country with none approved is left out.", measured, regional.Series("Achieved", achieved)))
	}
	out = append(out, regional.Bars("Completed by staff and by partners", "", names, regional.Series("Staff", staff), regional.Series("Partners", partner)),
		v.interventions(t), v.areas(t))
	follow, err := v.follows(v.ctx, `f.root_id IS NULL AND f.country_id::text = ANY($1) AND x.status NOT IN ('verified', 'cancelled') ORDER BY x.due_date, x.id LIMIT 10`, idsOf(v.countries))
	if err != nil {
		return nil, err
	}
	b := v.followTable("Corrective actions still open", "No follow-up is open.", follow)
	b.GetTable().HeaderLink = &screensv1.PageLink{Text: "All follow-ups", Href: followPage}
	if x := v.apart(true); x != nil {
		out = append(out, x)
	}
	return append(out, b), nil
}

// trend is the year month by month.
func (v *view) trend(t *tables) *screensv1.PageBlock {
	starts, last := regional.YearDays(v.fy)
	names, planned, done := []string{}, []float64{}, []float64{}
	at := map[int]int{}
	for d := starts; !d.After(last); d = d.AddDate(0, 1, 0) {
		at[int(d.Month())] = len(names)
		names = append(names, d.Format("Jan"))
	}
	planned, done = make([]float64, len(names)), make([]float64, len(names))
	for _, a := range t.work {
		i, ok := at[a.Month]
		if !ok || !a.inPlan || !v.sieve.takes(t, a) {
			continue
		}
		planned[i]++
		if a.delivered {
			done[i]++
		}
	}
	return regional.Bars("The year by month", "Activities planned for each month, and those done", names, regional.Series("Planned", planned), regional.Series("Completed", done))
}

// interventions are the SSA's parts: only schools whose two years scored the
// same parts are compared.
func (v *view) interventions(t *tables) *screensv1.PageBlock {
	type part struct {
		before, now              float64
		n, up, down, work, tests int
	}
	parts := map[string]*part{}
	get := func(k string) *part {
		if parts[k] == nil {
			parts[k] = &part{}
		}
		return parts[k]
	}
	for _, s := range t.schools {
		if !v.sieve.admits(s) {
			continue
		}
		for k := range s.Scores {
			get(k).tests++
		}
		if !s.compares() {
			continue
		}
		for k, now := range s.Scores {
			p := get(k)
			p.n++
			p.now += now
			p.before += s.Scored[k]
			if now > s.Scored[k] {
				p.up++
			} else if now < s.Scored[k] {
				p.down++
			}
		}
	}
	for _, a := range t.work {
		if a.delivered && a.Intervention != "" && parts[a.Intervention] != nil && v.sieve.takes(t, a) {
			parts[a.Intervention].work++
		}
	}
	keys := []string{}
	for k := range parts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	rows := []*screensv1.PageRow{}
	for _, k := range keys {
		p := parts[k]
		var change *float64
		if p.n > 0 {
			c := (p.now - p.before) / float64(p.n)
			change = &c
		}
		rows = append(rows, regional.RowOf(regional.Cell(words1(k)), regional.Cell(regional.Count(p.n)), regional.Cell(regional.Decimal(mean(p.before, p.n))), regional.Cell(regional.Decimal(mean(p.now, p.n))), changeCell(change), regional.Cell(regional.Count(p.up)), regional.Cell(regional.Count(p.down)), regional.Cell(regional.Count(p.work))))
	}
	b := regional.Table("SSA by intervention", "No confirmed SSA yet.", []*screensv1.PageColumn{regional.Col("Intervention"), regional.Num("Schools compared"), regional.Num("Previous"), regional.Num("Current"), regional.Num("Change"), regional.Num("Improving"), regional.Num("Declining"), regional.Num("Activities delivered")}, rows)
	b.GetTable().Footnote = "Compares only schools whose confirmed SSA of both years scored the same interventions. Activities show where support went; they do not prove what caused a change."
	return b
}

// areas are the region by sub-region, with the training that reached it.
func (v *view) areas(t *tables) *screensv1.PageBlock {
	by := groupingOf("sub_region")
	_, list := t.tallies(v.sieve, by)
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		name := regional.Cell(x.Name)
		if x.Key != "" {
			name = regional.Link(x.Name, v.down(figuresPage+"/execution", by, x))
		}
		rows = append(rows, regional.RowOf(name, regional.Cell(regional.Count(x.Schools)), shareCell(regional.ShareOf(x.WithVisit, x.WithVisit+x.NoVisit)), shareCell(x.completion()), regional.Cell(regional.Of(x.Trained, x.Schools)), regional.Cell(regional.Count(x.Teachers)), regional.Cell(regional.Decimal(x.average())), regional.Cell(regional.Count(x.Attention))))
	}
	return regional.Paged("Where the work is", "No school here yet.", []*screensv1.PageColumn{regional.Col("Sub-region"), regional.Num("Schools"), regional.Num("With a visit planned"), regional.Num("Execution"), regional.Num("Schools trained"), regional.Num("Teachers attended"), regional.Num("SSA"), regional.Num("Need attention")}, rows, v.query, "areas_page")
}
