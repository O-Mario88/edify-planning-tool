package edtech

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Item is one thing that waits for a person: their workspace and their To-Do
// list show the same ones.
type Item struct {
	ID, Title, About, Label, URL string
	Due                          *time.Time
}

// Waiting is what EdTech asks of a person today.
func (s *Service) Waiting(ctx context.Context, p auth.Principal) ([]Item, error) {
	if p.InActingAppointment || p.UserID == "" {
		return nil, nil
	}
	today := s.region.Today()
	r, err := open(ctx, s.db, p, today)
	if err != nil {
		return nil, err
	}
	return s.waiting(ctx, r, today)
}

func (s *Service) waiting(ctx context.Context, r *reader, today time.Time) ([]Item, error) {
	out := []Item{}
	reach := r.places(func(c string) bool { return r.attends(c) || r.runsOnline(c) })
	ids := idsOf(reach)
	schools, err := s.programsWaiting(ctx, r)
	if err != nil {
		return nil, err
	}
	out = append(out, schools...)
	looks, followed, err := s.looksWaiting(ctx, r)
	if err != nil {
		return nil, err
	}
	out = append(out, looks...)
	shows, err := s.exhibitionsWaiting(ctx, r)
	if err != nil {
		return nil, err
	}
	out = append(out, shows...)
	lent, err := s.loansWaiting(ctx, r, today)
	if err != nil {
		return nil, err
	}
	out = append(out, lent...)
	if len(ids) == 0 && len(r.approves) == 0 {
		return out, nil
	}
	docs, err := readDocuments(ctx, s.db, `d.status IN ('returned', 'lead', 'rvp', 'coo') ORDER BY d.waiting_since NULLS FIRST, d.id`)
	if err != nil {
		return nil, err
	}
	for _, d := range docs {
		switch {
		case r.answers(d):
			var by *time.Time
			if d.Waiting != nil {
				day := workday(d.Waiting.AddDate(0, 0, 1), answerDays)
				by = &day
			}
			out = append(out, Item{"edoc-" + d.ID, "Answer the " + strings.TrimPrefix(kindNames[d.Kind], "EdTech "), d.name(), "Review", d.page(), by})
		case d.Status == "returned" && r.writes(d):
			out = append(out, Item{"eret-" + d.ID, "Correct the " + strings.TrimPrefix(kindNames[d.Kind], "EdTech "), d.name(), "Open", d.page(), nil})
		}
	}
	collect := func(sql string, args []any, add func(id, what, where string, on *time.Time)) error {
		rows, err := s.db.Query(ctx, sql, args...)
		if err != nil {
			return fail("reading what waits", err)
		}
		var id, what, where string
		var on *time.Time
		_, err = pgx.ForEachRow(rows, []any{&id, &what, &where, &on}, func() error { add(id, what, where, on); return nil })
		return err
	}
	home := r.home.ID
	if r.is(home, roleIA) {
		if err := collect(`SELECT t.id::text, t.priority, t.value::text, NULL::date FROM edtech.target t WHERE t.status = 'proposed' AND t.country_id::text = $1 AND t.proposed_by <> $2 ORDER BY t.proposed_at LIMIT 20`, []any{home, r.p.UserID}, func(id, what, where string, _ *time.Time) {
			p, _ := regional.EdTechPriorityOf(what)
			out = append(out, Item{"etgt-" + id, "Agree an EdTech number", p.Title + ", " + where, "Review", Root + "/strategy?tab=priorities", nil})
		}); err != nil {
			return nil, err
		}
		list, err := readRecords(ctx, s.db, `x.status = 'pending' AND x.country = $1 AND x.recorder <> $2 ORDER BY x.at, x.id LIMIT 500`, home, r.p.UserID)
		if err != nil {
			return nil, err
		}
		if len(list) > 0 {
			out = append(out, Item{"erec-" + home, "Confirm EdTech records", regional.Plural(len(list), "record", "records") + " from schools", "Open", Root + "/workspace", nil})
		}
	}
	if r.is(home, roleCD) {
		if err := collect(`SELECT s.vendor_id::text, s.name, n.name, NULL::date FROM edtech.solution_country o JOIN edtech.solution s ON s.id = o.solution_id JOIN edtech.vendor n ON n.id = s.vendor_id WHERE o.status = 'proposed' AND o.country_id::text = $1 ORDER BY o.proposed_at LIMIT 20`, []any{home}, func(id, what, where string, _ *time.Time) {
			out = append(out, Item{"esol-" + id + "-" + what, "Decide on an EdTech solution", what + ", " + where, "Review", Root + "/vendors/" + id, nil})
		}); err != nil {
			return nil, err
		}
	}
	if r.plans(home) {
		list, err := readRecords(ctx, s.db, `x.status = 'returned' AND x.recorder = $1 ORDER BY x.at, x.id LIMIT 20`, r.p.UserID)
		if err != nil {
			return nil, err
		}
		for _, x := range list {
			out = append(out, Item{"eback-" + x.ID, "Correct a returned record", recordNames[x.Kind] + ", " + x.SchoolName, "Open", schoolPage(x.School), nil})
		}
		if err := collect(`SELECT f.id::text, s.id, s.name, NULL::date FROM edtech.fault f JOIN school s ON s.id = f.school_id WHERE f.country_id::text = $1 AND f.status IN ('open', 'fixed') ORDER BY f.reported_at LIMIT 20`, []any{home}, func(id, school, name string, _ *time.Time) {
			out = append(out, Item{"eflt-" + id, "Follow up an equipment fault", name, "Open", schoolPage(school), nil})
		}); err != nil {
			return nil, err
		}
	}
	if err := collect(`SELECT m.id::text, m.title, '', m.due_on FROM edtech.milestone m WHERE m.owner_user_id = $1 AND m.done_at IS NULL AND m.due_on <= $2::date + 14 ORDER BY m.due_on LIMIT 20`, []any{r.p.UserID, today}, func(id, what, _ string, on *time.Time) {
		out = append(out, Item{"emil-" + id, "Reach an EdTech milestone", what, "Open", Root + "/strategy?tab=milestones", on})
	}); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, storySQL+`t.status IN ('pl', 'ia', 'lead', 'stories', 'returned') ORDER BY t.updated_at, t.id LIMIT 200`)
	if err != nil {
		return nil, fail("reading the stories", err)
	}
	stories, err := pgx.CollectRows(rows, pgx.RowToStructByPos[story])
	if err != nil {
		return nil, fail("reading the stories", err)
	}
	for _, x := range stories {
		if r.judges(x) {
			out = append(out, Item{"esty-" + x.ID, "Read a story", x.Title + ", " + x.SchoolName, "Review", Root + "/stories/" + x.ID, nil})
		} else if x.Status == "returned" && x.Author == r.p.UserID {
			out = append(out, Item{"esty-" + x.ID, "Correct a story", x.Title, "Open", Root + "/stories/" + x.ID, nil})
		}
	}
	if err := s.contentWaiting(ctx, r, &out); err != nil {
		return nil, err
	}
	for _, p := range reach {
		if !r.convenes(p.ID) {
			continue
		}
		if err := collect(`SELECT id::text, '', '', meeting_on FROM edtech.review WHERE country_id::text = $1 AND status = 'planned' AND meeting_on <= $2::date + 2 ORDER BY meeting_on`, []any{p.ID, today}, func(id, _, _ string, on *time.Time) {
			out = append(out, Item{"erev-" + id, "Hold the EdTech review", p.Name, "Open", Root + "/reviews/" + id, on})
		}); err != nil {
			return nil, err
		}
	}
	for _, g := range r.leading() {
		since, ok := r.ledSince(g.ID)
		if !ok {
			continue
		}
		fy := fiscal(today)
		made, err := readDocuments(ctx, s.db, `d.kind = 'report' AND d.region_id = $1::uuid AND d.fy = $2 AND d.status <> 'draft' AND d.status <> 'returned'`, g.ID, fy)
		if err != nil {
			return nil, err
		}
		for _, x := range owed(fy, since, today) {
			if x.By.After(today.AddDate(0, 0, 3)) || slices.ContainsFunc(made, func(d document) bool { return d.Period == x.Period && d.From != nil && d.From.Equal(x.From) }) {
				continue
			}
			by := x.By
			out = append(out, Item{"erpt-" + g.ID + "-" + x.key(), "Send the EdTech report", x.Title, "Open", Root + "/reports", &by})
		}
	}
	mine := slices.DeleteFunc(slices.Clone(reach), func(p place) bool {
		return !r.plans(p.ID) && !r.leadsIn(p.ID) && !r.lends(p.ID)
	})
	open, err := s.suggestions(ctx, mine, today, true)
	if err != nil {
		return nil, err
	}
	// What one school needs is one visit, so it is one line.
	at := map[string]int{}
	for _, x := range open {
		// A school on the follow-up list is not asked about twice.
		if !r.answersTo(x) || x.Rule == "unobserved" && followed[x.School] {
			continue
		}
		if i, seen := at[x.School]; seen && x.School != "" {
			out[i].Title = "Plan EdTech work at a school"
			out[i].About += "; " + lower1(x.Do)
			continue
		}
		if len(at) == 20 {
			break
		}
		about := x.Says
		if x.SchoolName != "" {
			about = x.SchoolName + ": " + lower1(x.Do)
			at[x.School] = len(out)
		} else {
			at[x.Key] = len(out)
		}
		out = append(out, Item{"esug-" + x.Key, x.Do, about, "Open", x.Href, nil})
	}
	return out, nil
}

// answerDays are the working days an approver has before a reminder.
const answerDays = 5

func (s *Service) contentWaiting(ctx context.Context, r *reader, out *[]Item) error {
	rows, err := s.db.Query(ctx, contentSQL+`t.status = 'review' ORDER BY t.created_at, t.id LIMIT 50`)
	if err != nil {
		return fail("reading the training content", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[content])
	if err != nil || len(list) == 0 {
		return err
	}
	given, err := (&view{ctx: ctx, s: s}).contentReviews(list)
	if err != nil {
		return err
	}
	for _, x := range list {
		for _, p := range contentParts {
			if given[x.ID+p[0]] == "" && r.reviewsContent(x, p[0]) {
				*out = append(*out, Item{"ecnt-" + x.ID + p[0], "Review training content", x.Title + ": " + lower1(p[1]), "Review", Root + "/content", nil})
			}
		}
	}
	return nil
}

// The workspace.

func (v *view) workspace([]string) (*screensv1.GetPageResponse, error) {
	h := v.header("EdTech Workspace", "What waits for you, and where education technology stands.")
	if v.p.ActiveRole == roleCD || v.p.ActiveRole == rolePL || v.may(v.vpIn) {
		h.Actions = append(h.Actions, desk.Button("Mark a skill", Root+"/skills/new", false))
	}
	blocks := []*screensv1.PageBlock{}
	watched := slices.DeleteFunc(slices.Clone(v.countries), func(p place) bool { return !v.watches(p.ID) })
	if len(v.allowed) > 0 {
		blocks = append(blocks, v.filters())
	}
	if len(watched) > 0 {
		m, err := v.s.region.EdTech(v.ctx, countriesOf(watched), v.fy, v.today)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, regional.Strip("", m.Metrics(v.at)...))
	}
	list, err := v.s.waiting(v.ctx, v.reader, v.today)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		if strings.HasPrefix(x.ID, "esug-") {
			continue
		}
		state, tone := "Waiting for you", "warning"
		if x.Due != nil && x.Due.Before(v.today) {
			state, tone = "Overdue", "danger"
		}
		rows = append(rows, regional.RowOf(regional.Link(x.Title, x.URL), regional.Cell(x.About), regional.Cell(regional.When(x.Due)), regional.Badge(state, tone)))
	}
	blocks = append(blocks, regional.Table("Waiting for you", "Nothing waits for you.", cols("What", "About", "Due", "State"), rows))
	home := v.home.ID
	if v.is(home, roleIA) {
		records, err := readRecords(v.ctx, v.s.db, `x.status = 'pending' AND x.country = $1 ORDER BY x.at, x.id LIMIT 500`, home)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, v.recordTable("Records to confirm", "Nothing to confirm.", records, true))
	}
	mine := []string{}
	for _, p := range v.countries {
		if v.plans(p.ID) || v.leadsIn(p.ID) || v.lends(p.ID) {
			mine = append(mine, p.ID)
		}
	}
	if len(mine) > 0 {
		t, err := v.suggestionsTable(mine, "")
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, t)
	}
	if v.plans(home) {
		blocks = append(blocks, panel("Plan the work", "", links(&screensv1.PageLink{Text: "Plan visits and trainings", Href: "/projects/my-plan", Caption: "They count here once they are done and verified"}, &screensv1.PageLink{Text: "This year's EdTech plan", Href: Root + "/strategy?tab=plans"})))
	}
	team, err := v.teamTable()
	if err != nil {
		return nil, err
	}
	blocks = append(blocks, team)
	for _, r := range v.regionsOf() {
		if v.May(r.ID, orgstructure.EdTechManage) || v.May(r.ID, orgstructure.EdTechApprove) {
			t, err := v.result(r)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, t)
		}
	}
	return answer(h, blocks...), nil
}

// result is how the Regional EdTech Lead's five areas stand. An area with
// too little behind it is left out and its weight shared by the others.
func (v *view) result(r orgstructure.Region) (*screensv1.PageBlock, error) {
	since, ok := v.ledSince(r.ID)
	if !ok {
		return nil, nil
	}
	ids := orgstructure.IDs(r.Countries)
	m, err := v.s.region.EdTech(v.ctx, r.Countries, v.fy, v.today)
	if err != nil {
		return nil, err
	}
	first, last := regional.YearDays(v.fy)
	var due, inTime, marked, able int
	if err := v.s.db.QueryRow(v.ctx, `SELECT count(*) FILTER (WHERE expected_on <= $4::date), count(*) FILTER (WHERE expected_on <= $4::date AND delivered_on <= expected_on) FROM edtech.purchase WHERE country_id::text = ANY($1) AND expected_on BETWEEN $2 AND $3 AND status <> 'stopped'`, ids, first, last, v.today).Scan(&due, &inTime); err != nil {
		return nil, fail("reading the deliveries", err)
	}
	if err := v.s.db.QueryRow(v.ctx, `SELECT count(*), count(*) FILTER (WHERE m.level >= $2) FROM (SELECT DISTINCT ON (staff_id, skill) staff_id, level FROM edtech.skill_mark WHERE country_id::text = ANY($1) ORDER BY staff_id, skill, at DESC, id) m`, ids, regional.Skilled).Scan(&marked, &able); err != nil {
		return nil, fail("reading the staff skills", err)
	}
	made, err := readDocuments(v.ctx, v.s.db, `d.kind = 'report' AND d.region_id = $1::uuid AND d.fy = $2 AND d.submitted_at IS NOT NULL`, r.ID, v.fy)
	if err != nil {
		return nil, err
	}
	reports, sent := 0, 0
	for _, x := range owed(v.fy, since, v.today) {
		if x.By.After(v.today) {
			continue
		}
		reports++
		if slices.ContainsFunc(made, func(d document) bool {
			return d.Period == x.Period && d.From != nil && d.From.Equal(x.From) && d.Submitted.Before(x.By.AddDate(0, 0, 1))
		}) {
			sent++
		}
	}
	areas := []struct {
		name, from string
		weight     float64
		score      *float64
	}{
		{"Strategy and targets, shared with the countries", "Mean progress on the priorities with a number due", 25, m.Progress},
		{"Core schools and use, shared with the countries", regional.Of(m.CoreUsing, m.Core) + " core schools using technology", 30, regional.ShareOf(m.CoreUsing, m.Core)},
		{"Vendors and financing", regional.Of(inTime, due) + " deliveries on or before their day", 20, regional.ShareOf(inTime, due)},
		{"Staff skills", regional.Of(able, marked) + " marks at level " + strconv.Itoa(regional.Skilled) + " or higher", 15, regional.ShareOf(able, marked)},
		{"Reports, reviews and data quality", regional.Of(sent, reports) + " reports sent by their day", 10, regional.ShareOf(sent, reports)},
	}
	rows, sum, weights := []*screensv1.PageRow{}, 0.0, 0.0
	for _, a := range areas {
		score := "Not enough yet"
		if a.score != nil {
			score = regional.Percent(a.score)
			sum, weights = sum+*a.score*a.weight, weights+a.weight
		}
		w := a.weight
		rows = append(rows, regional.RowOf(regional.Cell(a.name), regional.Cell(regional.Percent(&w)), regional.Cell(score), regional.Cell(a.from)))
	}
	t := regional.Table("The Regional EdTech Lead's result, "+r.Name, "", cols("Area", "#Weight", "#So far", "From"), rows)
	if weights > 0 {
		v := sum / weights
		t.GetTable().Footnote = "Together " + regional.Percent(&v) + ", over the areas with enough behind them. "
	}
	t.GetTable().Footnote += "It informs the review with the Regional Vice President and does not replace the approved contract."
	return t, nil
}
