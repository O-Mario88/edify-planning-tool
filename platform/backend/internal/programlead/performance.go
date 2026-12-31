package programlead

import (
	"slices"
	"strconv"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// Performance. The person is judged where everyone is: on the priorities the
// Regional Vice President gave them, in the existing performance page and
// its conversations. Here are the areas those priorities fall in, what each
// area weighs, and what the records show the person did.

const performancePage = Root + "/performance"

// proposed is what the form for the weights starts with. It counts for
// nothing until both have approved what was sent.
var proposed = map[string]int{"strategy": 15, "countries": 15, "planning": 15, "quality": 15, "ssa": 15, "capacity": 10, "follow_up": 5, "learning": 5, "reporting": 5}

func performanceForms() []act {
	at := "/performance/weights/([0-9a-f-]{36})"
	return []act{
		{"/performance/weights/new", newWeights, saveWeights},
		{at + "/approve", weightsMove("Approve weights", false), approveWeights},
		{at + "/decline", weightsMove("Decline weights", true), declineWeights},
	}
}

// staffs is whether they are the region's HR Director.
func (r *reader) staffs(region string) bool {
	a, ok := r.Position(region)
	return ok && a.Position.Key == orgstructure.HRD
}

func (r *reader) judges(country string) bool {
	at, ok := r.placeOf(country)
	return ok && (r.leads(country) || r.Leads(at.Region.ID) || r.staffs(at.Region.ID))
}

// weighed is the region whose weights they may set, as the Regional Vice
// President or as the HR Director.
func (c *call) weighed() (region orgstructure.Region, asHR, ok bool) {
	for _, r := range c.who.regionList() {
		if hr := c.who.staffs(r.ID); hr || c.who.Leads(r.ID) {
			return r, hr, true
		}
	}
	return region, false, false
}

type weighting struct {
	ID, Region, FY string
	Version        int
	Weights        map[string]float64
	Status         string
	By, HR, VP     string
	Note           string
}

func readWeightings(ctx ctxt, q orgstructure.Querier, where string, args ...any) ([]weighting, error) {
	return collect[weighting](ctx, q, "reading the area weights", `SELECT w.id::text, w.region_id::text, w.fy, w.version, w.weights, w.status, COALESCE((SELECT name FROM "user" WHERE id = w.proposed_by), ''), COALESCE((SELECT name FROM "user" WHERE id = w.hr_by), ''), COALESCE((SELECT name FROM "user" WHERE id = w.rvp_by), ''), w.note
 FROM program_lead.weighting w WHERE `+where, args...)
}

func newWeights(c *call) (*sheet, error) {
	r, _, ok := c.weighed()
	if !ok {
		return nil, closed()
	}
	have, err := regional.Weights(c, c.Q, r.ID, c.year())
	if err != nil {
		return nil, err
	}
	f := &sheet{title: "Propose weights", sub: "Regional Program Lead, FY" + c.year(), submit: "Send for approval", about: r, above: []*desk.Item{desk.Line("They add up to 100. They count once both the HR Director and the Regional Vice President have approved them; sending them is your approval.")}}
	for _, a := range regional.Areas {
		value := proposed[a.Key]
		if have != nil {
			value = int(have[a.Key])
		}
		f.in = append(f.in, in{name: a.Key, label: a.Label, kind: "number", must: true, most: 100, value: strconv.Itoa(value)})
	}
	f.in = append(f.in, in{name: "note", label: "Why", kind: "textarea", long: 1000})
	return f, nil
}

func saveWeights(c *call, f *sheet) (desk.Answer, error) {
	none, r, fy := desk.Answer{}, f.about.(orgstructure.Region), c.year()
	_, asHR, _ := c.weighed()
	sum, weights := 0, map[string]any{}
	for _, a := range regional.Areas {
		n := int(c.whole(a.Key))
		weights[a.Key] = n
		sum += n
	}
	if sum != 100 {
		return none, desk.Refuse("The weights add up to %d. They have to add up to 100.", sum)
	}
	if _, err := c.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('program_weights:' || $1 || $2, 0))`, r.ID, fy); err != nil {
		return none, err
	}
	// A newer proposal takes the place of one nobody has finished approving.
	if _, err := c.Exec(`UPDATE program_lead.weighting SET status = 'replaced' WHERE region_id = $1::uuid AND fy = $2 AND status = 'proposed'`, r.ID, fy); err != nil {
		return none, err
	}
	mine := "rvp_by, rvp_at"
	if asHR {
		mine = "hr_by, hr_at"
	}
	var id string
	if _, err := c.One(`INSERT INTO program_lead.weighting (region_id, fy, version, weights, proposed_by, proposed_at, `+mine+`, note) VALUES ($1::uuid, $2::varchar, (SELECT COALESCE(max(version), 0) + 1 FROM program_lead.weighting WHERE region_id = $1::uuid AND fy = $2::varchar), $3, $4, $5, $4, $5, $6) RETURNING id::text`,
		[]any{r.ID, fy, weights, c.Person.UserID, c.Now, c.text("note")}, &id); err != nil {
		return none, err
	}
	other := usersOf(c.who.holdersOf(r.ID, "", orgstructure.HRD))
	if asHR {
		vp, _ := c.who.Structure.VicePresident(r.ID)
		other = []string{vp.UserID}
	}
	c.says("weights", "", "Weights waiting for your approval", "The performance areas of the Regional Program Lead, FY"+fy+".", "normal", other...)
	return done("Sent for approval.", performancePage+"?fy="+fy), c.Audit("program_lead.weights_proposed", "ProgramWeighting", id, map[string]any{"fy": fy, "weights": weights})
}

func weightsMove(title string, why bool) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		r, asHR, ok := c.weighed()
		list, err := readWeightings(c, c.Q, `w.id::text = $1 AND w.status = 'proposed'`+c.lock("w"), c.Args[0])
		if err != nil {
			return nil, err
		}
		if !ok || len(list) == 0 || list[0].Region != r.ID || asHR && list[0].HR != "" || !asHR && list[0].VP != "" {
			return nil, closed()
		}
		facts := []string{}
		for _, a := range regional.Areas {
			facts = append(facts, a.Label, regional.Percent(pointTo(list[0].Weights[a.Key])))
		}
		f := &sheet{title: title, sub: "Regional Program Lead, FY" + list[0].FY, submit: title, about: list[0], above: []*desk.Item{desk.Facts(facts...)}}
		if why {
			f.in = []in{{name: "note", label: "What should change", kind: "textarea", must: true, long: 1000}}
		}
		return f, nil
	}
}

func approveWeights(c *call, f *sheet) (desk.Answer, error) {
	w, none := f.about.(weighting), desk.Answer{}
	_, asHR, _ := c.weighed()
	if _, err := c.Exec(`UPDATE program_lead.weighting SET status = 'replaced' WHERE region_id = $1::uuid AND fy = $2 AND status = 'approved'`, w.Region, w.FY); err != nil {
		return none, err
	}
	// Each may approve only their own part, and the other gave theirs by
	// proposing.
	mine := `rvp_by = $2, rvp_at = $3`
	if asHR {
		mine = `hr_by = $2, hr_at = $3`
	}
	if _, err := c.Exec(`UPDATE program_lead.weighting SET status = 'approved', `+mine+` WHERE id::text = $1`, w.ID, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	c.says("weights", "", "Performance areas approved", "The weights of your performance areas for FY"+w.FY+" are in force.", "normal", usersOf(c.who.holdersOf(w.Region, "", orgstructure.RPL))...)
	return done("Weights approved."), c.Audit("program_lead.weights_approved", "ProgramWeighting", w.ID, map[string]any{"fy": w.FY})
}

func declineWeights(c *call, f *sheet) (desk.Answer, error) {
	w := f.about.(weighting)
	if _, err := c.Exec(`UPDATE program_lead.weighting SET status = 'declined', note = $2 WHERE id::text = $1`, w.ID, c.text("note")); err != nil {
		return desk.Answer{}, err
	}
	var by string
	if _, err := c.One(`SELECT proposed_by FROM program_lead.weighting WHERE id::text = $1`, []any{w.ID}, &by); err != nil {
		return desk.Answer{}, err
	}
	c.says("weights", "", "Weights declined", c.text("note"), "normal", by)
	return done("Weights declined."), c.Audit("program_lead.weights_declined", "ProgramWeighting", w.ID, map[string]any{"note": c.text("note")})
}

// natures say whose work a figure is, so that nothing the countries did
// reads as the person's own.
type deed struct{ Nature, What, Count, From string }

var deedSQL = `WITH me AS (SELECT $1::text AS id, COALESCE((SELECT sp.id FROM staff_profile sp WHERE sp.user_id = $1 AND sp.deleted_at IS NULL ORDER BY sp.id LIMIT 1), $1) AS staff),
 own AS (SELECT ` + workcount.Status("a") + ` AS status FROM activity a, me WHERE a.fy = $2 AND a.deleted_at IS NULL AND a.responsible_staff_id IN (me.id, me.staff)),
 extra AS (SELECT x.status FROM hr_extra_assignment x WHERE x.assignee_id = $1 AND x.fy = $2 AND x.status <> 'cancelled')
SELECT * FROM (VALUES
 (1, 'Personal', 'Quality observations', (SELECT count(*) FROM program_lead.observation WHERE observed_by = $1 AND observed_on BETWEEN $3 AND $4)::text, 'Quality assurance'),
 (2, 'Personal', 'Coaching sessions held', (SELECT count(*) FROM program_lead.coaching_session WHERE created_by = $1 AND held_on BETWEEN $3 AND $4)::text, 'Coaching and development'),
 (3, 'Personal', 'Reports submitted', (SELECT count(*) FROM program_lead.report WHERE created_by = $1 AND fy = $2 AND submitted_at IS NOT NULL AND version = 1)::text, 'Program reports'),
 (4, 'Delivered directly', 'Own planned activities done', (SELECT count(*) FILTER (WHERE status = ANY($5)) || ' of ' || count(*) FILTER (WHERE status <> ALL($6)) FROM own), 'Own plan'),
 (5, 'Regional coordination', 'Country reviews completed', (SELECT count(*) FROM program_lead.review WHERE created_by = $1 AND status IN ('completed', 'closed') AND held_on BETWEEN $3 AND $4)::text, 'Country reviews'),
 (6, 'Regional coordination', 'Meetings and workshops held', (SELECT count(*) FROM org_structure.online_session WHERE created_by = $1 AND fy = $2 AND status = 'completed')::text, 'Regional meetings; one for several countries counts once'),
 (7, 'Regional coordination', 'Follow-ups closed', (SELECT count(*) FILTER (WHERE x.status = 'verified') || ' of ' || count(*) FROM program_lead.follow_up f JOIN hr_extra_assignment x ON x.id = f.task_id WHERE f.created_by = $1 AND f.root_id IS NULL AND x.fy = $2 AND x.status <> 'cancelled'), 'Follow-ups'),
 (8, 'Regional coordination', 'Good practices recorded', (SELECT count(*) FROM program_lead.practice WHERE created_by = $1 AND created_at::date BETWEEN $3 AND $4 AND withdrawn_at IS NULL)::text, 'Good practices'),
 (11, 'Additional tasks', 'Tasks completed', (SELECT count(*) FILTER (WHERE status = 'verified') || ' of ' || count(*) FROM extra), 'Assigned by the Regional Vice President')
) v(place, nature, what, count, source) ORDER BY place`

func (v *view) deeds(user string, countries []place) ([]deed, error) {
	starts, ends := regional.YearDays(v.fy)
	type line struct {
		Place                    int
		Nature, What, Count, Src string
	}
	list, err := collect[line](v.ctx, v.s.db, "reading what a person did", deedSQL, user, v.fy, starts, ends, regional.DeliveredStatuses(), regional.NotInPlanStatuses())
	if err != nil {
		return nil, err
	}
	t, err := v.s.facts(v.ctx, idsOf(v.s.here(countries)), v.fy)
	if err != nil {
		return nil, err
	}
	all, _ := t.tallies(&sieve{}, groupings[0])
	out := []deed{}
	for _, l := range list {
		if l.Place == 11 {
			out = append(out, deed{"With the countries", "Work done of what fell due", regional.Of(all.DueDone, all.Due), "The countries' staff and partners"},
				deed{"With the countries", "Core schools on pace", regional.Of(all.OnPace, all.Core), "The countries' staff and partners"},
				deed{"Shared outcomes", "Schools whose SSA improved", regional.Of(all.Improved, all.Compared), "Everyone who worked with the schools"})
		}
		out = append(out, deed{l.Nature, l.What, l.Count, l.Src})
	}
	return out, nil
}

func (v *view) performance(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) > 0 {
		return nil, pagegate.ErrNotAvailable
	}
	h := v.header("Performance Areas", "What the Regional Program Lead is judged on. Targets are given and discussed in the usual performance pages.")
	blocks := []*screensv1.PageBlock{v.filters()}
	for _, r := range v.regionsOf() {
		sets := v.Leads(r.ID) || v.staffs(r.ID)
		if !sets && !v.leadsRegion(r.ID) {
			continue
		}
		list, err := readWeightings(v.ctx, v.s.db, `w.region_id::text = $1 AND w.fy = $2 AND w.status IN ('approved', 'proposed') ORDER BY w.version`, r.ID, v.fy)
		if err != nil {
			return nil, err
		}
		var now, next *weighting
		for i := range list {
			if list[i].Status == "approved" {
				now = &list[i]
			} else {
				next = &list[i]
			}
		}
		if sets {
			h.Actions = append(h.Actions, desk.Button("Propose weights", performancePage+"/weights/new?fy="+v.fy, next == nil && now == nil))
		}
		if next != nil {
			waits := "the HR Director"
			if next.VP == "" {
				waits = "the Regional Vice President"
			}
			p := panel("Proposed weights", "", words("Proposed by "+next.By+". They wait for "+waits+" and do not count yet."))
			if next.HR == "" && v.staffs(r.ID) || next.VP == "" && v.Leads(r.ID) {
				h.Actions = append(h.Actions, desk.Button("Approve weights", performancePage+"/weights/"+next.ID+"/approve", true), desk.Button("Decline weights", performancePage+"/weights/"+next.ID+"/decline", false))
			}
			blocks = append(blocks, p)
		}
		for _, a := range v.holdersOf(r.ID, "", orgstructure.RPL) {
			areas, result, err := v.s.region.AreaResults(v.ctx, v.Structure, a, v.fy)
			if err != nil {
				return nil, err
			}
			rows := []*screensv1.PageRow{}
			for _, x := range areas {
				weight, asked := regional.None, regional.None
				if now != nil {
					weight = regional.Percent(pointTo(now.Weights[x.Key]))
				}
				if next != nil {
					asked = regional.Percent(pointTo(next.Weights[x.Key]))
				}
				names := regional.Plural(len(x.Goals), "priority", "priorities")
				if len(x.Goals) == 0 {
					names = "No target given"
				}
				row := regional.RowOf(regional.Cell(x.Label), regional.Cell(weight), regional.Cell(names), shareCell(x.Pct))
				if next != nil {
					row.Cells = slices.Insert(row.Cells, 2, regional.Cell(asked))
				}
				rows = append(rows, row)
			}
			columns := []*screensv1.PageColumn{regional.Col("Area"), regional.Num("Weight"), regional.Col("Targets"), regional.Num("Achieved")}
			if next != nil {
				columns = slices.Insert(columns, 2, regional.Num("Proposed"))
			}
			b := regional.Table(a.Name, "", columns, rows)
			b.GetTable().Footnote = "The result, with the approved contract, is " + regional.Percent(result.Pct) + ". An area with no target counts for nothing. " + map[bool]string{true: "Weights approved by " + orEmpty(now, func(w *weighting) string { return w.HR + " and " + w.VP }) + ".", false: "No weights are approved yet, so each target counts as the Regional Vice President weighed it."}[now != nil]
			done, err := v.deeds(a.UserID, slices.DeleteFunc(slices.Clone(v.countries), func(p place) bool { return p.Region.ID != r.ID }))
			if err != nil {
				return nil, err
			}
			rows = nil
			for _, d := range done {
				rows = append(rows, regional.RowOf(regional.Cell(d.Nature), regional.Cell(d.What), regional.Cell(d.Count), regional.Cell(d.From)))
			}
			what := regional.Table("What the records show", "", []*screensv1.PageColumn{regional.Col("Whose work"), regional.Col("What"), regional.Num("How much"), regional.Col("Where it comes from")}, rows)
			what.GetTable().Footnote = "What the countries achieved is shown beside the person's own work and is not their result, unless the Regional Vice President made it a target."
			blocks = append(blocks, b, what)
		}
	}
	return answer(h, blocks...), nil
}

func orEmpty[T any](v *T, of func(*T) string) string {
	if v == nil {
		return ""
	}
	return of(v)
}
