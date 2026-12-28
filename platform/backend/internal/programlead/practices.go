package programlead

import (
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Good practices: what worked somewhere, with its evidence, and where else
// it is being tried.

const practicePage = Root + "/practices"

var categories = desk.Choices{{"school", "School improvement"}, {"teacher", "Teacher development"}, {"cluster", "Cluster management"}, {"core", "Core school transformation"}, {"leadership", "Leadership development"}, {"christ_centered", "Christ-centered education"},
	{"technology", "Education technology"}, {"finance", "Financial sustainability"}, {"partner", "Partner implementation"}, {"online", "Online learning"}, {"innovation", "Innovation"}, {"efficiency", "Program efficiency"}}

var audiences = desk.Choices{{"region", "Program leaders of the region"}, {"countries", "Every country of the region"}}

var useStates = desk.Choices{{"recommended", "Waiting for an answer"}, {"accepted", "Being tried"}, {"declined", "Declined"}, {"adopted", "Adopted"}}

func practiceForms() []act {
	id := `([0-9a-f-]{36})`
	return []act{
		{"/practices/new", practiceForm, savePractice},
		{"/practices/" + id + "/share", shareForm, saveShare},
		{"/practices/" + id + "/file", practiceFile, savePracticeFile},
		{"/practices/" + id + "/withdraw", withdrawForm, saveWithdraw},
		{"/practices/" + id + "/recommend", recommendForm, saveRecommend},
		{"/practices/uses/" + id + "/accept", useStep("Try it here", "", "recommended"), moveUse("accepted")},
		{"/practices/uses/" + id + "/decline", useStep("Decline", "Why it does not fit here", "recommended"), moveUse("declined")},
		{"/practices/uses/" + id + "/adopt", useStep("Record the result", "What changed after it was tried", "accepted"), moveUse("adopted")},
	}
}

type practice struct {
	ID, Region, Country, Category, Title, School, Place, Team           string
	Background, Challenge, Intervention, Evidence, Outcome, Lessons, To string
	Shared                                                              string
	Consent                                                             bool
	Who                                                                 string
	Created                                                             time.Time
	Uses, Adopted                                                       int
}

func readPractices(ctx ctxt, q orgstructure.Querier, where string, args ...any) ([]practice, error) {
	return collect[practice](ctx, q, "reading the good practices", `SELECT g.id::text, g.region_id::text, g.country_id::text, g.category, g.title, COALESCE(g.school_id, ''), g.place, g.team, g.background, g.challenge, g.intervention, g.evidence, g.outcome, g.lessons, g.applies_to, g.shared, g.consent, COALESCE(u.name, ''), g.created_at,
 (SELECT count(*)::int FROM program_lead.practice_use s WHERE s.practice_id = g.id AND s.status <> 'declined'), (SELECT count(*)::int FROM program_lead.practice_use s WHERE s.practice_id = g.id AND s.status = 'adopted')
 FROM program_lead.practice g LEFT JOIN "user" u ON u.id = g.created_by WHERE g.withdrawn_at IS NULL AND `+where, args...)
}

func practiceForm(c *call) (*sheet, error) {
	places := c.who.places(c.who.leads)
	if len(places) == 0 {
		return nil, closed()
	}
	f := &sheet{title: "Record a good practice", submit: "Save good practice"}
	country, title, place := "", "", ""
	if ref := c.Query.Get("about"); ref != "" {
		x, err := c.who.about(c, ref, c.year())
		if err != nil {
			return nil, err
		}
		if !c.who.leads(x.Country) {
			return nil, closed()
		}
		f.about, country, place = x, x.Country, x.Name
	}
	if country == "" && len(places) == 1 {
		country = places[0].ID
	}
	f.in = []in{{name: "title", label: "Title", must: true, long: 200, value: title, place: "What was done, in a few words"}, {name: "country", label: "Country", kind: "select", must: true, pick: countryChoices(places), value: country, blank: "Choose a country"},
		{name: "category", label: "Kind", kind: "select", must: true, pick: categories, blank: "Choose one"}, {name: "place", label: "School, cluster or program", must: true, value: place}, {name: "team", label: "Team", must: true, place: "Who did it"},
		{name: "background", label: "Background", kind: "textarea", must: true}, {name: "challenge", label: "The challenge", kind: "textarea", must: true}, {name: "intervention", label: "What was done", kind: "textarea", must: true},
		{name: "evidence", label: "Evidence", kind: "textarea", must: true, help: "The records or figures that show it worked."}, {name: "outcome", label: "What changed", kind: "textarea", must: true}, {name: "lessons", label: "Lessons", kind: "textarea", must: true}, {name: "applies_to", label: "Where else it would work", kind: "textarea", must: true},
		{name: "attachment", label: "Document or photo", kind: "file"}}
	return f, nil
}

func savePractice(c *call, f *sheet) (desk.Answer, error) {
	none := desk.Answer{}
	at, _ := c.who.placeOf(c.text("country"))
	school := ""
	if x, ok := f.about.(subject); ok && x.Kind == "school" && x.Country == at.ID {
		school = x.ID
	}
	var id string
	if _, err := c.One(`INSERT INTO program_lead.practice (region_id, country_id, category, title, school_id, place, team, background, challenge, intervention, evidence, outcome, lessons, applies_to, created_by, created_at)
 VALUES ($1::uuid, $2::uuid, $3, $4, NULLIF($5, ''), $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16) RETURNING id::text`, []any{at.Region.ID, at.ID, c.text("category"), c.text("title"), school, c.text("place"), c.text("team"), c.text("background"), c.text("challenge"), c.text("intervention"), c.text("evidence"), c.text("outcome"), c.text("lessons"), c.text("applies_to"), c.Person.UserID, c.Now}, &id); err != nil {
		return none, err
	}
	if err := c.keepFile("practice", id, "attachment"); err != nil {
		return none, err
	}
	return done("Good practice saved. Share it when those named have agreed.", practicePage+"/"+id), c.Audit("program_lead.practice_recorded", "ProgramPractice", id, map[string]any{"country": at.Name})
}

// practice is the good practice a form is about.
func (c *call) practice() (practice, error) {
	list, err := readPractices(c, c.Q, `g.id::text = $1`+c.lock("g"), c.Args[0])
	if err != nil {
		return practice{}, err
	}
	if len(list) == 0 || !c.who.leadsRegion(list[0].Region) {
		return practice{}, closed()
	}
	return list[0], nil
}

func shareForm(c *call) (*sheet, error) {
	g, err := c.practice()
	consent := ""
	if g.Consent {
		consent = "on"
	}
	return &sheet{title: "Who can read it", sub: g.Title, submit: "Save", about: g, in: []in{{name: "shared", label: "Open to", kind: "select", must: true, pick: audiences, value: g.Shared},
		{name: "consent", label: "Everyone named or pictured has agreed to it being shared", kind: "checkbox", value: consent, help: "Needed before other countries can read it."}}}, err
}

func saveShare(c *call, f *sheet) (desk.Answer, error) {
	g := f.about.(practice)
	consent := c.Values.On("consent")
	if c.text("shared") == "countries" && !consent {
		return desk.Answer{}, desk.Refuse("Confirm that everyone named or pictured has agreed before you share it with other countries.")
	}
	if _, err := c.Exec(`UPDATE program_lead.practice SET shared = $2, consent = $3 WHERE id::text = $1`, g.ID, c.text("shared"), consent); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved."), c.Audit("program_lead.practice_shared", "ProgramPractice", g.ID, map[string]any{"shared": c.text("shared"), "consent": consent})
}

func practiceFile(c *call) (*sheet, error) {
	g, err := c.practice()
	return &sheet{title: "Add a file", sub: g.Title, submit: "Add file", about: g, in: []in{{name: "attachment", label: "Document or photo", kind: "file", must: true}}}, err
}

func savePracticeFile(c *call, f *sheet) (desk.Answer, error) {
	return done("File added."), c.keepFile("practice", f.about.(practice).ID, "attachment")
}

func withdrawForm(c *call) (*sheet, error) {
	g, err := c.practice()
	return &sheet{title: "Withdraw good practice", sub: g.Title, submit: "Withdraw", about: g, above: []*desk.Item{desk.Line("Nobody can open it afterwards.")}}, err
}

func saveWithdraw(c *call, f *sheet) (desk.Answer, error) {
	g := f.about.(practice)
	if _, err := c.Exec(`UPDATE program_lead.practice SET withdrawn_at = $2 WHERE id::text = $1`, g.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Withdrawn.", practicePage), c.Audit("program_lead.practice_withdrawn", "ProgramPractice", g.ID, nil)
}

// Trying it elsewhere.

func recommendForm(c *call) (*sheet, error) {
	g, err := c.practice()
	if err != nil {
		return nil, err
	}
	if g.Shared != "countries" {
		return nil, desk.Refuse("Share it with every country first.")
	}
	used, err := pairs(c, c.Q, "reading where it is used", `SELECT country_id::text, status FROM program_lead.practice_use WHERE practice_id::text = $1`, g.ID)
	if err != nil {
		return nil, err
	}
	places := slices.DeleteFunc(c.who.places(c.who.leads), func(p place) bool { return p.ID == g.Country || used.Has(p.ID) })
	if len(places) == 0 {
		return nil, desk.Refuse("Every other country you lead already has it.")
	}
	return &sheet{title: "Recommend to a country", sub: g.Title, submit: "Recommend", about: g, in: []in{{name: "country", label: "Country", kind: "select", must: true, pick: countryChoices(places), blank: "Choose a country"}, {name: "why", label: "Why it would help there", kind: "textarea", must: true}}}, nil
}

func saveRecommend(c *call, f *sheet) (desk.Answer, error) {
	g, none := f.about.(practice), desk.Answer{}
	at, _ := c.who.placeOf(c.text("country"))
	if _, err := c.Exec(`INSERT INTO program_lead.practice_use (practice_id, country_id, why, created_by, created_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5)`, g.ID, at.ID, c.text("why"), c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	c.says("practice", g.ID, "A good practice for "+at.Name, g.Title+". "+c.text("why"), "normal", usersOf(c.who.holdersOf(at.Region.ID, at.ID, orgstructure.CD))...)
	return done("Recommended to " + at.Name + "."), c.Audit("program_lead.practice_recommended", "ProgramPractice", g.ID, map[string]any{"country": at.Name})
}

type use struct{ ID, Practice, Title, Region, Country, Why, Status, Result string }

const useSQL = `SELECT s.id::text, s.practice_id::text, g.title, g.region_id::text, s.country_id::text, s.why, s.status, s.result FROM program_lead.practice_use s JOIN program_lead.practice g ON g.id = s.practice_id AND g.withdrawn_at IS NULL WHERE `

// useStep is the Country Director's answer: whether it is tried in their
// country is theirs to say.
func useStep(title, note, from string) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		list, err := collect[use](c, c.Q, "reading a recommendation", useSQL+`s.id::text = $1`+c.lock("s"), c.Args[0])
		if err != nil {
			return nil, err
		}
		if len(list) == 0 || list[0].Status != from || !c.who.directs(list[0].Country) {
			return nil, closed()
		}
		f := &sheet{title: title, sub: list[0].Title, submit: title, about: list[0], above: []*desk.Item{desk.Facts("Why it was recommended", list[0].Why)}}
		if note != "" {
			f.in = []in{{name: "note", label: note, kind: "textarea", must: true}}
		}
		return f, nil
	}
}

func moveUse(to string) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		u := f.about.(use)
		if _, err := c.Exec(`UPDATE program_lead.practice_use SET status = $2, result = $3, answered_by = $4, answered_at = $5 WHERE id::text = $1`, u.ID, to, c.text("note"), c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		title := map[string]string{"accepted": " will try it", "declined": " declined it", "adopted": " adopted it"}[to]
		c.says("practice", u.Practice, u.Title+": "+c.who.nameOf(u.Country)+title, c.text("note"), "normal", usersOf(c.who.holdersOf(u.Region, "", orgstructure.RPL))...)
		return done("Saved."), c.Audit("program_lead.practice_"+to, "ProgramPractice", u.Practice, map[string]any{"country": u.Country})
	}
}

// The page.

// reads is whether a good practice is open to the reader: those who oversee
// its country always, everyone of the region once it is shared.
func (v *view) reads(g practice) bool {
	return v.watches(g.Country) || g.Shared == "countries" && slices.ContainsFunc(v.allowed, func(p place) bool { return p.Region.ID == g.Region })
}

func (v *view) practices(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 {
		return v.practised(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	list, err := readPractices(v.ctx, v.s.db, `g.region_id::text = ANY($1) ORDER BY g.created_at DESC, g.id`, regionIDs(v.regionsOf()))
	if err != nil {
		return nil, err
	}
	h := v.header("Good Practices", "What worked in one place, with its evidence, and where else it is being tried.")
	if v.anywhere(v.leads) {
		h.Actions = append(h.Actions, desk.Button("Record a good practice", practicePage+"/new", true))
	}
	category, search := v.query.Get("category"), strings.ToLower(strings.TrimSpace(v.query.Get("q")))
	rows := []*screensv1.PageRow{}
	for _, g := range list {
		if !v.reads(g) || category != "" && g.Category != category || search != "" && !strings.Contains(strings.ToLower(g.Title+" "+g.Place+" "+g.Intervention), search) {
			continue
		}
		// A country chosen in the filter shows that country's practices.
		if v.country != "" && !slices.ContainsFunc(v.countries, func(p place) bool { return p.ID == g.Country }) {
			continue
		}
		rows = append(rows, regional.RowOf(regional.Link(g.Title, practicePage+"/"+g.ID), regional.Cell(categories.Label(g.Category)), regional.Cell(v.nameOf(g.Country)), regional.Cell(g.Place), num(g.Uses), num(g.Adopted), regional.Cell(audiences.Label(g.Shared))))
	}
	filters := v.filters(pick("category", "Kind", "Every kind", category, categories))
	return answer(h, filters, regional.Paged("Good practices", "No good practice recorded yet.", []*screensv1.PageColumn{regional.Col("Practice"), regional.Col("Kind"), regional.Col("Country"), regional.Col("Where"), regional.Num("Countries trying it"), regional.Num("Adopted"), regional.Col("Open to")}, rows, v.query, "practices_page")), nil
}

func (v *view) practised(id string) (*screensv1.GetPageResponse, error) {
	list, err := readPractices(v.ctx, v.s.db, `g.id::text = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !v.reads(list[0]) {
		return nil, pagegate.ErrNotAvailable
	}
	g := list[0]
	at := practicePage + "/" + g.ID
	h := &screensv1.PageHeader{Eyebrow: categories.Label(g.Category), Title: g.Title, Description: g.Place + ", " + v.nameOf(g.Country), BackLabel: "Good Practices", BackHref: practicePage}
	leads := v.leadsRegion(g.Region)
	if leads {
		if g.Shared == "countries" {
			h.Actions = append(h.Actions, desk.Button("Recommend to a country", at+"/recommend", true))
		}
		h.Actions = append(h.Actions, desk.Button("Who can read it", at+"/share", g.Shared != "countries"), desk.Button("Add a file", at+"/file", false), desk.Button("Withdraw", at+"/withdraw", false))
	}
	uses, err := collect[use](v.ctx, v.s.db, "reading where it is used", useSQL+`s.practice_id::text = $1 ORDER BY s.created_at, s.id`, id)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, u := range uses {
		tone := map[string]string{"recommended": "warning", "accepted": "info", "adopted": "success", "declined": "neutral"}[u.Status]
		row := regional.RowOf(regional.Cell(v.nameOf(u.Country)), regional.Cell(u.Why), regional.Badge(useStates.Label(u.Status), tone), regional.Cell(regional.OrNone(u.Result)))
		if v.directs(u.Country) {
			switch u.Status {
			case "recommended":
				desk.Act(row, desk.Button("Try it here", practicePage+"/uses/"+u.ID+"/accept", true))
				desk.Act(row, desk.Button("Decline", practicePage+"/uses/"+u.ID+"/decline", false))
			case "accepted":
				desk.Act(row, desk.Button("Record the result", practicePage+"/uses/"+u.ID+"/adopt", true))
			}
		}
		rows = append(rows, row)
	}
	files, err := v.keptFiles("practice", g.ID)
	if err != nil {
		return nil, err
	}
	return answer(h, factBlock("Team", g.Team, "Recorded by", g.Who+", "+dayWords(g.Created.In(zone)), "Open to", audiences.Label(g.Shared)),
		panel("What happened", "", slices.Concat(said("Background", g.Background), said("The challenge", g.Challenge), said("What was done", g.Intervention), said("What changed", g.Outcome), said("Evidence", g.Evidence), said("Lessons", g.Lessons), said("Where else it would work", g.To))...),
		regional.Table("Where it is being tried", "Not recommended to another country yet.", []*screensv1.PageColumn{regional.Col("Country"), regional.Col("Why there"), regional.Col("Status"), regional.Col("Result")}, rows), files), nil
}
