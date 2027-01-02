package programlead

import (
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// recordPage is one school, cluster, staff member, partner or activity as
// the region reads it: a summary, not the country's own working page.
func recordPage(kind, id string) string { return Root + "/records/" + kind + "-" + id }

// partnerPage is a partner's work in one country.
func partnerPage(id string, in place) string {
	return recordPage("partner", id+"-"+strings.ToLower(in.Code))
}

func (a *activity) page() string { return recordPage("activity", a.ID) }

func (v *view) record(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) != 1 {
		return nil, pagegate.ErrNotAvailable
	}
	kind, id, _ := strings.Cut(args[0], "-")
	if !slices.Contains([]string{"school", "cluster", "staff", "partner", "activity"}, kind) {
		return nil, pagegate.ErrNotAvailable
	}
	if kind == "partner" {
		i := strings.LastIndexByte(id, '-')
		at := slices.IndexFunc(v.allowed, func(p place) bool { return i > 0 && strings.EqualFold(p.Code, id[i+1:]) })
		if at < 0 {
			return nil, pagegate.ErrNotAvailable
		}
		id = id[:i] + "@" + v.allowed[at].ID
	}
	x, err := v.s.subject(v.ctx, v.reader, kind, id, v.fy)
	if err != nil || !v.watches(x.Country) {
		return nil, pagegate.ErrNotAvailable
	}
	t, err := v.s.facts(v.ctx, []string{x.Country}, v.fy)
	if err != nil {
		return nil, err
	}
	what := map[string]string{"school": "School", "cluster": "Cluster", "staff": "Staff member", "partner": "Partner", "activity": "Activity"}[x.Kind]
	h := v.header(x.Name, what+" in "+v.nameOf(x.Country)+", FY"+v.fy+".")
	h.BackLabel, h.BackHref = "Program oversight", v.at(oversightPage)
	if x.Kind == "partner" {
		x.ID += "@" + x.Country
	}
	if v.leads(x.Country) {
		h.Actions = append(h.Actions, v.raise("Follow up", x, "attention"))
		more, err := v.observing(x)
		if err != nil {
			return nil, err
		}
		h.Actions = append(h.Actions, more...)
	}
	list := []string{"Responsible", x.Responsible}
	for _, f := range x.Figures {
		list = append(list, f[0], f[1])
	}
	out := []*screensv1.PageBlock{v.filters(), factBlock(list...)}
	f := &sieve{}
	switch x.Kind {
	case "school":
		s := t.byID[x.ID]
		if s == nil {
			break
		}
		why := s.gaps()
		if len(why) > 0 {
			out = append(out, regional.Note("Needs attention: "+lower1(strings.Join(why, ", "))+"."))
		}
		rows := []*screensv1.PageRow{}
		for _, k := range sortedScores(s) {
			now := s.Scores[k]
			c := regional.Cell(score(now))
			if now < lowScore {
				c.Tone = "warning"
			}
			var change *float64
			before := regional.None
			if b, ok := s.Scored[k]; ok {
				d := now - b
				change, before = &d, score(b)
			}
			rows = append(rows, regional.RowOf(regional.Cell(words1(k)), regional.Cell(before), c, changeCell(change), regional.Cell(regional.Count(s.answers[k]))))
		}
		out = append(out, regional.Table("SSA by intervention", "No confirmed SSA this year.", []*screensv1.PageColumn{regional.Col("Intervention"), regional.Num("Last year"), regional.Num("This year"), regional.Num("Change"), regional.Num("Activities planned")}, rows))
	case "cluster":
		f.Cluster = x.ID
		if g := t.clusters[x.ID]; g != nil {
			rows := []*screensv1.PageRow{}
			for _, m := range g.lastOf(12) {
				rows = append(rows, regional.RowOf(regional.Cell(dayWords(m.On)), regional.Cell(regional.Count(max(m.Invited, m.Came))), regional.Cell(regional.Count(m.Came)), shareCell(m.share())))
			}
			out = append(out, regional.Table("Meetings", "No meeting held this year.", []*screensv1.PageColumn{regional.Col("Day"), regional.Num("Invited"), regional.Num("Came"), regional.Num("Share")}, rows))
		}
	case "staff":
		f.Lead, f.Owner = x.Lead, x.Owner
		if x.Owner != "" {
			f.Lead = ""
		}
	case "partner":
		f.Partner = strings.TrimSuffix(x.ID, "@"+x.Country)
	}
	if x.Kind == "cluster" || x.Kind == "staff" {
		old := v.sieve
		v.sieve = f
		_, rows := t.tallies(f, groupingOf("school"))
		out = append(out, v.figureTable(t, "attention", groupingOf("school"), rows, tally{}))
		v.sieve = old
		out[len(out)-1].GetTable().Title, out[len(out)-1].GetTable().Footnote = "Schools needing attention", ""
	}
	if x.Kind != "activity" {
		out = append(out, v.workTable(t, func(a *activity) bool {
			if x.Kind == "school" {
				return a.School == x.ID
			}
			return f.takes(t, a)
		}))
	}
	follow, err := v.follows(v.ctx, `f.root_id IS NULL AND f.country_id::text = $1 AND f.about_kind = $2 AND f.about_id = $3 ORDER BY x.created_at DESC, x.id LIMIT 50`, x.Country, x.Kind, strings.TrimSuffix(x.ID, "@"+x.Country))
	if err != nil {
		return nil, err
	}
	if len(follow) > 0 {
		out = append(out, v.followTable("Follow-ups", "", follow))
	}
	return answer(h, out...), nil
}

func sortedScores(s *school) []string {
	out := []string{}
	for k := range s.Scores {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// workTable is the year's activities a test admits, soonest first.
func (v *view) workTable(t *tables, admits func(*activity) bool) *screensv1.PageBlock {
	list := []*activity{}
	for _, a := range t.work {
		if admits(a) {
			list = append(list, a)
		}
	}
	row := func(i int) *screensv1.PageRow {
		a := list[i]
		who, where := a.StaffName, ""
		if a.Partner != "" {
			who = a.PartnerName
		}
		if s := t.byID[a.School]; s != nil {
			where = s.Name
		} else if g := t.clusters[a.Cluster]; g != nil {
			where = g.Name
		}
		state := regional.Badge(words1(a.Status), "neutral")
		if a.late(t.today) {
			state = regional.Badge("Overdue", "danger")
		} else if a.delivered {
			state.Tone = "success"
		}
		return regional.RowOf(regional.Link(a.called(), a.page()), regional.Cell(regional.OrNone(where)), regional.Cell(regional.OrNone(who)), regional.Cell(regional.When(a.First)), regional.Cell(regional.When(a.Day)), regional.Cell(regional.When(a.On)), state)
	}
	return regional.PagedBy("Activities", "Nothing planned this year.", []*screensv1.PageColumn{regional.Col("Activity"), regional.Col("Where"), regional.Col("Responsible"), regional.Col("First planned"), regional.Col("Planned"), regional.Col("Done"), regional.Col("State")}, len(list), row, v.query, "work_page")
}
