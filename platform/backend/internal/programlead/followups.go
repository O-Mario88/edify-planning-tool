package programlead

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/extrawork"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workflowmsg"
)

// A follow-up goes from the Regional Program Lead to the Country Director,
// who passes it on to a Program Lead, who gives it to a CCEO or a partner.
// Each hand-over is an assignment of its own under the one above, so each
// person answers to whoever asked them, and the answers come back the same
// way. The Regional Program Lead never assigns a country's staff directly.

const followPage = Root + "/follow-ups"

var asks = desk.Choices{{"correct", "Request corrective action"}, {"clarify", "Request clarification"}, {"update", "Request an implementation update"}, {"intervene", "Recommend an intervention"},
	{"develop", "Recommend staff development"}, {"follow", "Follow up"}, {"refer", "Refer to a specialist"}}

const askEscalate = "escalate"

var urgencies = desk.Choices{{"normal", "Normal"}, {"high", "High"}, {"urgent", "Urgent"}}

func followForms() []act {
	at := "/follow-ups/" + `([0-9a-zA-Z]{1,30})`
	return []act{
		{"/follow-ups/new", newFollow, saveFollow},
		{"/follow-ups/drafts/" + `([0-9a-f-]{36})`, newFollow, saveFollow},
		{"/follow-ups/drafts/" + `([0-9a-f-]{36})/discard`, discardForm, saveDiscard},
		{at + "/pass-on", passForm, savePass},
		{at + "/acknowledge", plainMove("Acknowledge", "You have read it and will act on it.", "Acknowledge", mine), moves("acknowledge", "Acknowledged.")},
		{at + "/start", plainMove("Start", "You are working on it now.", "Start", mine), moves("start", "Started.")},
		{at + "/update", noteForm("Update progress", "Send update", "What is done and what is left", mine), saveUpdate},
		{at + "/respond", respondForm, moves("submit", "Response sent.")},
		{at + "/return", noteForm("Return for more work", "Return", "What still has to be done", reviewing), moves("return", "Returned.")},
		{at + "/close", closeForm, moves("verify", "Accepted.")},
		{at + "/cancel", noteForm("Cancel this follow-up", "Cancel follow-up", "Reason", asking), moves("cancel", "Cancelled.")},
		{at + "/remind", remindForm, saveRemind},
		{at + "/escalate", noteForm("Escalate to the Regional Vice President", "Escalate", "What you need them to decide", asking), saveEscalate},
		{at + "/direct", noteForm("Give direction", "Send direction", "What should happen now", (*follow).above), saveDirect},
	}
}

// follow is one follow-up, or one hand-over of it.
type follow struct {
	ID, Region, Country, Root, Parent, Ask, Issue, Source string
	AboutKind, AboutID, AboutName, Responsible, Gap       string
	Figures                                               [][2]string
	OriginKind, OriginID                                  string
	Escalated, Directed                                   *time.Time
	Escalation                                            string
	Title, Instruction, Expected, Urgency, Status, FY     string
	Assigner, AssignerName, Assignee, AssigneeName        string
	AssigneeRole, Reviewer                                string
	Due                                                   time.Time
	EvidenceRequired                                      bool
	Outcome, Evidence, EvidenceURI, Reason                string
	Created                                               time.Time
	Submitted, Verified                                   *time.Time
	OpenBelow                                             int

	who *reader
}

const followSQL = `SELECT x.id, f.region_id::text, f.country_id::text, COALESCE(f.root_id, ''), COALESCE(f.parent_id, ''), f.ask, f.issue, f.source_page, f.about_kind, f.about_id, f.about_name, f.responsible, f.gap,
  f.figures, f.origin_kind, COALESCE(f.origin_id::text, ''), f.escalated_at, f.directed_at, f.escalation, x.title, x.instruction, x.expected_output, x.urgency, x.status, x.fy, x.assigner_id, COALESCE(au.name, ''), x.assignee_id, COALESCE(eu.name, ''),
  x.assignee_role, x.reviewer_id, x.due_date, x.evidence_required, x.outcome, x.evidence_note, x.evidence_uri, x.return_reason, x.created_at, x.submitted_at, x.verified_at,
  (SELECT count(*) FROM program_lead.follow_up b JOIN hr_extra_assignment y ON y.id = b.task_id WHERE b.parent_id = x.id AND y.status NOT IN ('verified', 'cancelled'))
 FROM program_lead.follow_up f JOIN hr_extra_assignment x ON x.id = f.task_id LEFT JOIN "user" au ON au.id = x.assigner_id LEFT JOIN "user" eu ON eu.id = x.assignee_id WHERE `

func (r *reader) follows(ctx ctxt, where string, args ...any) ([]*follow, error) {
	rows, err := r.q.Query(ctx, followSQL+where, args...)
	if err != nil {
		return nil, fail("reading the follow-ups", err)
	}
	defer rows.Close()
	out := []*follow{}
	for rows.Next() {
		f := &follow{who: r}
		if err := rows.Scan(&f.ID, &f.Region, &f.Country, &f.Root, &f.Parent, &f.Ask, &f.Issue, &f.Source, &f.AboutKind, &f.AboutID, &f.AboutName, &f.Responsible, &f.Gap,
			&f.Figures, &f.OriginKind, &f.OriginID, &f.Escalated, &f.Directed, &f.Escalation, &f.Title, &f.Instruction, &f.Expected, &f.Urgency, &f.Status, &f.FY, &f.Assigner, &f.AssignerName, &f.Assignee, &f.AssigneeName,
			&f.AssigneeRole, &f.Reviewer, &f.Due, &f.EvidenceRequired, &f.Outcome, &f.Evidence, &f.EvidenceURI, &f.Reason, &f.Created, &f.Submitted, &f.Verified, &f.OpenBelow); err != nil {
			return nil, fail("reading the follow-ups", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (f *follow) open() bool { return f.Status != "verified" && f.Status != "cancelled" }

// owed is whether whoever holds it still has to answer.
func (f *follow) owed() bool { return f.open() && f.Status != "submitted" }

func (f *follow) late() bool { return f.owed() && f.Due.Before(f.who.today) }

func (f *follow) escalated() bool { return f.open() && f.Escalated != nil && f.Directed == nil }

func (f *follow) state() (string, string) {
	switch {
	case f.escalated():
		return "Escalated", "danger"
	case f.late():
		return "Overdue", "danger"
	}
	switch f.Status {
	case "assigned":
		return "Sent", "info"
	case "acknowledged":
		return "Acknowledged", "info"
	case "in_progress":
		return "In progress", "info"
	case "submitted":
		return "Response submitted", "warning"
	case "returned":
		return "Returned", "danger"
	case "verified":
		if f.Root == "" {
			return "Closed", "success"
		}
		return "Resolved", "success"
	}
	return "Cancelled", "neutral"
}

// days is how long it has been outstanding, or took.
func (f *follow) days() int {
	end := f.who.today
	if f.Verified != nil {
		end = f.Verified.In(zone)
	}
	start := f.Created.In(zone)
	return max(0, int(end.Sub(time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, end.Location())).Hours()/24))
}

// The people of a follow-up. A position changes hands: its holder acts on
// what the one before them held.

// mine is whether it is the reader's to do.
func (f *follow) mine() bool {
	return f.Assignee == f.who.p.UserID || f.Root == "" && f.AssigneeRole == roleCD && f.who.directs(f.Country) && f.who.p.ActiveRole == roleCD
}

// asking is whether the reader asked for it.
func (f *follow) asking() bool {
	return f.Assigner == f.who.p.UserID || f.Root == "" && f.who.leads(f.Country)
}

func (f *follow) reviewing() bool {
	return f.Reviewer == f.who.p.UserID || f.Root == "" && f.who.leads(f.Country)
}

// above is whether the reader is the Regional Vice President over it.
func (f *follow) above() bool { return f.who.Leads(f.Region) }

func (f *follow) readable() bool {
	return f.mine() || f.asking() || f.reviewing() || f.above() || f.who.directs(f.Country)
}

func mine(f *follow) bool      { return f.mine() }
func asking(f *follow) bool    { return f.asking() }
func reviewing(f *follow) bool { return f.reviewing() }

// oversees is whether the reader sees every follow-up of a country.
func (r *reader) oversees(country string) bool {
	at, ok := r.placeOf(country)
	return ok && (r.leads(country) || r.Leads(at.Region.ID) || r.directs(country))
}

// held is the follow-up a form is about, when the reader's part admits it.
func (c *call) held(admits func(*follow) bool) (*follow, error) {
	if c.saving {
		// One at a time: two answers to one follow-up wait for each other.
		if _, err := c.Exec(`SELECT 1 FROM hr_extra_assignment WHERE id = $1 FOR UPDATE`, c.Args[0]); err != nil {
			return nil, err
		}
	}
	list, err := c.who.follows(c, "x.id = $1", c.Args[0])
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !list[0].readable() || !admits(list[0]) {
		return nil, closed()
	}
	return list[0], nil
}

// draftForm is what a draft keeps.
type draftForm struct {
	About, Issue, From, Fy string
	OriginKind, OriginID   string
	Values                 map[string]string
}

// suggested is how a follow-up starts for a gap: the ask and the words.
func suggested(issue string, x subject) (ask, title, action, expected string) {
	name := issues.Label(issue)
	if name == "" {
		name = "Follow up"
	}
	ask, action, expected = "correct", "Review the figures with the people responsible, agree what will be done and by when, and report back.", "The gap is closed, or a dated plan to close it."
	switch issue {
	case "data":
		ask, action, expected = "clarify", "Confirm the figures, and complete or correct what is missing.", "Complete and correct records."
	case "support":
		ask, action, expected = "develop", "Agree coaching for the person and its dates.", "A coaching plan with dates."
	case "peer", "champion":
		ask, action, expected = "intervene", "Confirm the evidence, and propose who could learn from it.", "A confirmed example and a plan to share it."
	case "ssa", "application", "training", "attendance", "finance", "edtech":
		ask, action, expected = "intervene", "Agree the support this needs and plan it.", "Support planned with dates, and its result."
	}
	return ask, short(name+": "+x.Name, 200), action, expected
}

// gapWords is how a follow-up says what was found: the figures it is about, as
// they stand. The Regional Program Lead adds to them.
func gapWords(issue string, x subject) string {
	about := map[string][]string{
		"planning": {"Visits planned of those due", "Schools with a visit planned"}, "execution": {"Done of what fell due", "Activities overdue"}, "package": {"Core schools on pace", "Core package"},
		"ssa": {"SSA change", "SSA", "SSA before"}, "attention": {"Schools needing attention"}, "partner": {"Done of what fell due", "Activities overdue"}, "attendance": {"Came to the last meeting"},
	}[issue]
	list := []string{}
	for _, f := range x.Figures {
		if slices.Contains(about, f[0]) && f[1] != regional.None {
			list = append(list, f[0]+": "+f[1]+".")
		}
	}
	return strings.Join(list, " ")
}

// again are the open follow-ups already sent about the same thing.
func (r *reader) again(ctx ctxt, x subject, issue string) ([]*follow, error) {
	if x.Kind == "" || issue == "" {
		return nil, nil
	}
	return r.follows(ctx, `f.root_id IS NULL AND f.about_kind = $1 AND f.about_id = $2 AND f.issue = $3 AND f.country_id::text = $4 AND x.status NOT IN ('verified', 'cancelled') ORDER BY x.due_date, x.id LIMIT 5`, x.Kind, x.ID, issue, x.Country)
}

func newFollow(c *call) (*sheet, error) {
	d, draft, err := c.draft()
	if err != nil {
		return nil, err
	}
	r := c.who
	places := r.places(r.leads)
	if len(places) == 0 {
		return nil, closed()
	}
	f := &sheet{title: "New follow-up", submit: "Send follow-up"}
	x := subject{}
	first := []in{}
	if d.About == "" {
		// Opened on its own: it is about a country.
		list := countryChoices(places)
		value := d.Values["country"]
		if value == "" && len(places) == 1 {
			value = places[0].ID
		}
		first = append(first, in{name: "country", label: "Country", kind: "select", must: true, pick: list, value: value, blank: "Choose a country"})
		if picked := c.Values.Text("country"); c.saving && list.Has(picked) {
			if x, err = c.s.subject(c, r, "country", picked, c.year()); err != nil {
				return nil, err
			}
			places = slices.DeleteFunc(places, func(p place) bool { return p.ID != picked })
		}
	} else {
		if x, err = r.about(c, d.About, c.year()); err != nil {
			return nil, err
		}
		if !r.leads(x.Country) {
			return nil, closed()
		}
		at, _ := r.placeOf(x.Country)
		places = []place{at}
		f.sub = x.Name
		list := []string{"About", x.Name}
		if x.Kind != "country" {
			f.sub += ", " + at.Name
			list = append(list, "Country", at.Name)
		}
		list = append(list, "Responsible", regional.OrNone(x.Responsible))
		for _, p := range x.Figures {
			list = append(list, p[0], p[1])
		}
		same, err := r.again(c, x, d.Issue)
		if err != nil {
			return nil, err
		}
		if len(same) > 0 {
			state, _ := same[0].state()
			words := "This is already being followed up with " + same[0].AssigneeName + " (" + lower1(state) + ", due " + dayWords(same[0].Due) + ")."
			if n := len(same); n > 1 {
				words = regional.Count(n) + " follow-ups about this are already open, the first with " + same[0].AssigneeName + ", due " + dayWords(same[0].Due) + "."
			}
			f.above = append(f.above, desk.Note(words+" Another one asks the same people again.", "warning"), desk.Link("Open that follow-up", followPage+"/"+same[0].ID))
		}
		f.above = append(f.above, desk.Facts(list...))
	}
	to, err := r.recipients(c, places)
	if err != nil {
		return nil, err
	}
	ask, title, action, expected := suggested(d.Issue, x)
	if x.Kind == "" {
		title = ""
	}
	first0 := ""
	if len(to) > 0 {
		first0 = to[0][0]
	}
	or := func(name, fallback string) string {
		if draft != "" || len(d.Values) > 0 {
			return d.Values[name]
		}
		return fallback
	}
	choices := append(slices.Clone(asks), [2]string{askEscalate, "Escalate to the Regional Vice President"})
	f.in = append(first,
		in{name: "ask", label: "What you ask", kind: "select", must: true, pick: choices, value: or("ask", ask)},
		in{name: "to", label: "Send to", kind: "select", pick: to, value: or("to", first0), blank: "Choose who answers", help: "The Country Director passes it on inside the country. An escalation goes to the Regional Vice President."},
		in{name: "title", label: "Subject", must: true, long: 200, value: or("title", title)},
		in{name: "gap", label: "What you found", kind: "textarea", must: true, value: or("gap", gapWords(d.Issue, x)), place: "The gap, in your own words"},
		in{name: "action", label: "Action needed", kind: "textarea", must: true, value: or("action", action)},
		in{name: "expected", label: "Expected outcome", must: true, value: or("expected", expected)},
		in{name: "urgency", label: "Priority", kind: "select", must: true, pick: urgencies, value: or("urgency", "normal")},
		in{name: "due_date", label: "Due date", kind: "date", must: true, ahead: true, value: or("due_date", inDays(14, c.Today()))},
		in{name: "evidence", label: "Evidence is required to answer", kind: "checkbox", value: or("evidence", "on")},
		in{name: "attachment", label: "Supporting document", kind: "file"},
		in{name: "draft", label: "Keep it as a draft, and send it later", kind: "checkbox"})
	f.about = made{subject: x, draft: draft, d: d, to: to, places: places}
	return f, nil
}

// made is what a new follow-up is made from.
type made struct {
	subject subject
	draft   string
	d       draftForm
	to      desk.Choices
	places  []place
}

// draft is where the form starts: a kept draft, or the page's link.
func (c *call) draft() (draftForm, string, error) {
	if len(c.Args) == 0 {
		d := draftForm{About: c.Query.Get("about"), Issue: c.Query.Get("issue"), From: c.Query.Get("from"), OriginKind: c.Query.Get("origin"), OriginID: c.Query.Get("origin_id")}
		if !issues.Has(d.Issue) {
			d.Issue = ""
		}
		if !strings.HasPrefix(d.From, "/") || strings.HasPrefix(d.From, "//") || len(d.From) > 300 {
			d.From = ""
		}
		if !slices.Contains([]string{"observation", "review", "advice", "need"}, d.OriginKind) || len(d.OriginID) != 36 {
			d.OriginKind, d.OriginID = "", ""
		}
		return d, "", nil
	}
	var raw []byte
	found, err := c.One(`SELECT d.form FROM program_lead.follow_up_draft d WHERE d.id::text = $1 AND d.user_id = $2 AND d.sent_as IS NULL AND d.dropped_at IS NULL`+c.lock("d"), []any{c.Args[0], c.Person.UserID}, &raw)
	if err != nil {
		return draftForm{}, "", err
	}
	if !found {
		return draftForm{}, "", closed()
	}
	var d draftForm
	return d, c.Args[0], json.Unmarshal(raw, &d)
}

// recipients are whom the Regional Program Lead may ask: the Country
// Director first, their Associate, Impact Assessment and the region's
// specialists.
func (r *reader) recipients(ctx ctxt, places []place) (desk.Choices, error) {
	out := desk.Choices{}
	add := func(user, name, as string) {
		if user != "" && user != r.p.UserID && !out.Has(user) {
			out = append(out, [2]string{user, name + " (" + as + ")"})
		}
	}
	for _, position := range []string{orgstructure.CD, orgstructure.ACD} {
		for _, p := range places {
			for _, a := range r.holdersOf(p.Region.ID, p.ID, position) {
				add(a.UserID, a.Name, a.Position.Title+", "+p.Name)
			}
		}
	}
	for _, p := range places {
		list, err := r.people(ctx, p.ID, roleIA)
		if err != nil {
			return nil, err
		}
		for _, x := range list {
			add(x.User, x.Name, "Impact Assessment, "+p.Name)
		}
		for _, position := range []string{orgstructure.RETL, orgstructure.BTO, orgstructure.OTC} {
			for _, a := range r.holdersOf(p.Region.ID, "", position) {
				add(a.UserID, a.Name, a.Position.Title)
			}
		}
	}
	return out, nil
}

func saveFollow(c *call, f *sheet) (desk.Answer, error) {
	m := f.about.(made)
	none := desk.Answer{}
	x := m.subject
	at, ok := c.who.placeOf(x.Country)
	if !ok {
		return none, desk.Refuse("Choose a country.")
	}
	if c.Values.On("draft") {
		values := map[string]string{"evidence": ""}
		for _, i := range f.in {
			if i.kind != "file" && i.name != "draft" {
				values[i.name] = c.Values.Text(i.name)
			}
		}
		m.d.Values = values
		raw, err := json.Marshal(m.d)
		if err != nil {
			return none, err
		}
		if m.draft != "" {
			_, err = c.Exec(`UPDATE program_lead.follow_up_draft SET form = $2, title = $3, country_id = $4::uuid, updated_at = $5 WHERE id::text = $1`, m.draft, raw, c.text("title"), at.ID, c.Now)
		} else {
			_, err = c.Exec(`INSERT INTO program_lead.follow_up_draft (user_id, region_id, country_id, title, form, created_at, updated_at) VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $6)`, c.Person.UserID, at.Region.ID, at.ID, c.text("title"), raw, c.Now)
		}
		return done("Draft kept. Only you see it.", followPage+"?state=draft"), err
	}
	id, where := "", followPage
	if c.text("ask") == askEscalate {
		var err error
		if id, err = c.advise(at, c.text("title"), c.text("gap")+"\n\n"+c.text("action"), x); err != nil {
			return none, err
		}
	} else {
		i := slices.IndexFunc(m.to, func(p [2]string) bool { return p[0] == c.text("to") })
		if i < 0 {
			return none, desk.Refuse("Choose who answers this.")
		}
		var err error
		if id, err = c.assign(follow{Region: at.Region.ID, Country: at.ID, Ask: c.text("ask"), Issue: m.d.Issue, Source: m.d.From, AboutKind: x.Kind, AboutID: x.ID, AboutName: x.Name, Responsible: x.Responsible, Gap: c.text("gap"), Figures: x.Figures,
			OriginKind: m.d.OriginKind, OriginID: m.d.OriginID, Title: c.text("title"), Instruction: c.text("action"), Expected: c.text("expected"), Urgency: c.text("urgency"), Assignee: c.text("to"), Due: *c.day("due_date"), EvidenceRequired: c.Values.On("evidence")}); err != nil {
			return none, err
		}
		where += "/" + id
	}
	if m.d.OriginKind == "advice" {
		if err := c.acted(m.d.OriginID, x, "Follow-up sent: "+c.text("title")); err != nil {
			return none, err
		}
	}
	if m.draft != "" {
		if _, err := c.Exec(`UPDATE program_lead.follow_up_draft SET sent_as = $2, updated_at = $3 WHERE id::text = $1`, m.draft, id, c.Now); err != nil {
			return none, err
		}
	}
	if c.text("ask") == askEscalate {
		return done("Sent to the Regional Vice President."), nil
	}
	return done("Follow-up sent.", where), nil
}

// advise puts a gap to the Regional Vice President, as a risk among the
// recommendations they already answer.
func (c *call) advise(at place, title, body string, x subject) (string, error) {
	lines := []string{body, "", "About: " + x.Name}
	for _, p := range x.Figures {
		lines = append(lines, p[0]+": "+p[1])
	}
	vp, ok := c.who.Structure.VicePresident(at.Region.ID)
	if !ok || vp.UserID == "" {
		return "", desk.Refuse("%s has no Regional Vice President yet, so there is nobody to escalate this to.", at.Region.Name)
	}
	position, _ := c.who.Position(at.Region.ID)
	var id string
	if _, err := c.One(`INSERT INTO org_structure.recommendation (region_id, country_id, author_user_id, position_key, fy, kind, title, body, created_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5, 'risk', $6, $7, $8) RETURNING id::text`,
		[]any{at.Region.ID, at.ID, c.Person.UserID, position.Position.Key, schooldirectory.OperationalFY(c.Now), title, short(strings.Join(lines, "\n"), 4000), c.Now}, &id); err != nil {
		return "", err
	}
	c.Tells(desk.Notice{Event: "regional_advice.sent", Category: "planning", Priority: "high", Title: "Risk raised: " + title, Body: short(at.Name+": "+c.text("gap"), 300), Kind: "regional_advice", ID: c.Person.UserID, Sender: c.Person.UserID}, vp.UserID)
	return orgstructure.ShortID(id), c.Audit("program_lead.risk_raised", "RegionalRecommendation", id, map[string]any{"country": at.Name, "title": title})
}

// assign makes the assignment, says where it came from and tells whoever it
// is for, on the bell and in their messages.
func (c *call) assign(f follow) (string, error) {
	id := cuid.New()
	var role, country string
	found, err := c.One(`SELECT u.active_role, COALESCE((SELECT sp.country FROM staff_profile sp WHERE sp.user_id = u.id AND sp.deleted_at IS NULL ORDER BY sp.id LIMIT 1), '') FROM "user" u WHERE u.id = $1 AND u.is_active AND u.deleted_at IS NULL`, []any{f.Assignee}, &role, &country)
	if err != nil {
		return "", err
	}
	if !found {
		return "", desk.Refuse("This person's account is no longer active. Choose someone else.")
	}
	var stored evidence.Taken
	if sent := c.Values.Text("attachment"); sent != "" {
		if stored, err = c.document("attachment"); err != nil {
			return "", err
		}
	}
	if _, err := c.Exec(`INSERT INTO hr_extra_assignment (id, created_at, updated_at, fy, title, instruction, reason, category, linked_priority_id, linked_milestone_id, linked_activity_id, assigner_id, assigner_role,
  assignee_id, assignee_role, supervising_pl_id, country, due_date, expected_output, output_unit, evidence_required, reviewer_id, complexity, urgency, status, outcome, evidence_note, evidence_uri, return_reason, return_count, verified_by, cancel_reason)
VALUES ($1, $2, $2, $3, $4, $5, $6, 'leadership', NULL, NULL, $7, $8, $9, $10, $11, '', $12, $13, $14, '', $15, $8, 'medium', $16, 'assigned', '', '', '', '', 0, '', '')`,
		id, c.Now, schooldirectory.FYOfDay(f.Due), f.Title, f.Instruction, short(f.Gap, 1000), map[bool]string{true: f.AboutID}[f.AboutKind == "activity"], c.Person.UserID, c.Person.ActiveRole, f.Assignee, role, country, f.Due, f.Expected, f.EvidenceRequired, f.Urgency); err != nil {
		return "", err
	}
	if _, err := c.Exec(`INSERT INTO org_structure.task (task_id, region_id, follows_task_id, created_by, created_at) VALUES ($1, $2::uuid, NULLIF($3, ''), $4, $5)`, id, f.Region, f.Parent, c.Person.UserID, c.Now); err != nil {
		return "", err
	}
	if _, err := c.Exec(`INSERT INTO org_structure.task_country (task_id, country_id) VALUES ($1, $2::uuid)`, id, f.Country); err != nil {
		return "", err
	}
	figures, err := json.Marshal(f.Figures)
	if err != nil {
		return "", err
	}
	if f.Figures == nil {
		figures = []byte("[]")
	}
	if _, err := c.Exec(`INSERT INTO program_lead.follow_up (task_id, region_id, country_id, root_id, parent_id, ask, issue, source_page, about_kind, about_id, about_name, responsible, gap, figures, origin_kind, origin_id, created_by, created_at)
 VALUES ($1, $2::uuid, $3::uuid, NULLIF($4, ''), NULLIF($5, ''), $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, NULLIF($16, '')::uuid, $17, $18)`, id, f.Region, f.Country, f.Root, f.Parent, f.Ask, f.Issue, f.Source, f.AboutKind, f.AboutID, short(f.AboutName, 255), short(f.Responsible, 255), f.Gap, figures, f.OriginKind, f.OriginID, c.Person.UserID, c.Now); err != nil {
		return "", err
	}
	if err := c.event(id, "assigned", ""); err != nil {
		return "", err
	}
	if stored.Stored != "" {
		if err := c.attach(id, stored, "brief"); err != nil {
			return "", err
		}
	}
	level := "normal"
	if f.Urgency != "normal" {
		level = "high"
	}
	at, _ := c.who.placeOf(f.Country)
	body := fmt.Sprintf("%s. %s. Due %s.", at.Name, f.AboutName, dayWords(f.Due))
	c.says("follow_up", id, "Follow-up: "+f.Title, body, level, f.Assignee)
	c.Message(workflowmsg.Message{ContextType: "ProgramFollowUp", ContextID: id, Label: "Follow-up: " + f.Title, Subject: f.Title, Body: body + "\n\n" + f.Gap + "\n\n" + f.Instruction, Recipients: []string{f.Assignee}, Category: "planning", Priority: level, Sender: c.Person.UserID})
	return id, c.Audit("program_lead.follow_up_sent", "ExtraAssignment", id, map[string]any{"title": f.Title, "assignee": f.Assignee, "country": at.Name, "about": f.AboutKind + ":" + f.AboutID, "issue": f.Issue, "parent": f.Parent, "due_date": f.Due.Format(time.DateOnly)})
}

func (c *call) event(task, kind, body string) error {
	_, err := c.Exec(`INSERT INTO org_structure.task_event (task_id, kind, body, by_user_id, at) VALUES ($1, $2, $3, $4, $5)`, task, kind, body, c.Person.UserID, c.Now)
	return err
}

// document takes a sent file and keeps it.
func (c *call) document(field string) (evidence.Taken, error) {
	none := evidence.Taken{}
	if c.s.Files == nil {
		return none, desk.Refuse("Files cannot be kept here yet. Save without one.")
	}
	file, err := evidence.Take(c, c.Tx(), c.Values.Text(field), c.Person.UserID, c.Now)
	var gone *evidence.Refusal
	if errors.As(err, &gone) {
		return none, desk.Refuse("%s", gone.Message)
	}
	if err != nil {
		return none, err
	}
	return file, desk.KeepFile(c.Call, c.s.Files, evidence.Namespace, FileNamespace, file.Stored, file.MIME)
}

func (c *call) attach(task string, file evidence.Taken, part string) error {
	_, err := c.Exec(`INSERT INTO org_structure.task_file (task_id, file_name, stored_name, content_type, part, by_user_id, at) VALUES ($1, $2, $3, $4, $5, $6, $7)`, task, short(file.Name, 255), file.Stored, file.MIME, part, c.Person.UserID, c.Now)
	return err
}

func discardForm(c *call) (*sheet, error) {
	d, _, err := c.draft()
	return &sheet{title: "Discard draft", sub: d.Values["title"], submit: "Discard draft", above: []*desk.Item{desk.Line("The draft is removed. Nobody else has seen it.")}}, err
}

func saveDiscard(c *call, _ *sheet) (desk.Answer, error) {
	_, err := c.Exec(`UPDATE program_lead.follow_up_draft SET dropped_at = $2 WHERE id::text = $1`, c.Args[0], c.Now)
	return done("Draft discarded.", followPage), err
}

// passes is whether the holder may hand it down: a Country Director (or the
// Associate) to a Program Lead, a Program Lead to their CCEOs or a partner.
func (f *follow) passes() bool {
	if !f.mine() || !f.owed() {
		return false
	}
	return f.who.directs(f.Country) || f.who.works(f.Country, roleLead)
}

func (f *follow) below(ctx ctxt) (desk.Choices, string, error) {
	r, out, first := f.who, desk.Choices{}, ""
	if r.directs(f.Country) {
		list, err := r.people(ctx, f.Country, roleLead)
		for _, x := range list {
			out = append(out, [2]string{x.User, x.Name + " (Program Lead)"})
		}
		return out, first, err
	}
	list, err := r.team(ctx, r.p.StaffProfileID)
	if err != nil {
		return nil, "", err
	}
	for _, x := range list {
		out = append(out, [2]string{x.User, x.Name + " (CCEO)"})
	}
	partners, err := pairs(ctx, r.q, "reading the team's partners", `SELECT DISTINCT u.id, p.name || ' (partner)' FROM partner p JOIN "user" u ON u.id = p.user_id AND u.is_active AND u.deleted_at IS NULL JOIN partner_assignment a ON a.partner_id = p.id LEFT JOIN school s ON s.id = a.school_id
 WHERE p.deleted_at IS NULL AND (s.account_owner_id = $1 OR s.account_owner_id IN (SELECT supervisee_id FROM staff_supervisor_assignment WHERE supervisor_id = $1) OR a.monitoring_staff_id = $1 OR a.assigning_staff_id = $1) ORDER BY 2`, r.p.StaffProfileID)
	return append(out, partners...), first, err
}

func passForm(c *call) (*sheet, error) {
	f, err := c.held((*follow).passes)
	if err != nil {
		return nil, err
	}
	to, _, err := f.below(c)
	if err != nil {
		return nil, err
	}
	if len(to) == 0 {
		return nil, desk.Refuse("There is nobody to pass this on to yet.")
	}
	// Whoever is responsible for the record is offered first.
	var likely string
	if x, err := c.s.subject(c, c.who, f.AboutKind, f.aboutRef(), f.FY); err == nil {
		staff := x.Lead
		if !c.who.directs(f.Country) {
			staff = x.Owner
		}
		if _, err := c.One(`SELECT user_id FROM staff_profile WHERE id = $1`, []any{staff}, &likely); err != nil {
			return nil, err
		}
	}
	return &sheet{title: "Pass on", sub: f.Title, submit: "Pass on", about: f,
		above: []*desk.Item{desk.Facts("About", f.AboutName, "What was found", f.Gap, "Your answer is due", dayWords(f.Due))},
		in: []in{{name: "to", label: "Who will do it", kind: "select", must: true, pick: to, value: likely, blank: "Choose a person"},
			{name: "action", label: "What they should do", kind: "textarea", must: true, value: f.Instruction}, {name: "expected", label: "Expected outcome", must: true, value: f.Expected},
			{name: "due_date", label: "Due date", kind: "date", must: true, ahead: true, value: f.Due.Format(time.DateOnly), help: "On or before the day your own answer is due."},
			{name: "evidence", label: "Evidence is required to answer", kind: "checkbox", value: "on"}, {name: "attachment", label: "Supporting document", kind: "file"}}}, nil
}

// aboutRef is the record's id as subject reads it.
func (f *follow) aboutRef() string {
	if f.AboutKind == "partner" {
		return f.AboutID + "@" + f.Country
	}
	return f.AboutID
}

func savePass(c *call, s *sheet) (desk.Answer, error) {
	f := s.about.(*follow)
	due := *c.day("due_date")
	if due.After(f.Due) && !f.Due.Before(c.Today()) {
		return desk.Answer{}, desk.Refuse("Your own answer is due %s. Choose that day or an earlier one.", dayWords(f.Due))
	}
	root := f.Root
	if root == "" {
		root = f.ID
	}
	if err := c.takeOver(f, "assignee"); err != nil {
		return desk.Answer{}, err
	}
	if f.Status != "in_progress" {
		if err := c.move(f, "start", nil); err != nil {
			return desk.Answer{}, err
		}
	}
	_, err := c.assign(follow{Region: f.Region, Country: f.Country, Root: root, Parent: f.ID, Ask: "delegated", Issue: f.Issue, Source: f.Source, AboutKind: f.AboutKind, AboutID: f.AboutID, AboutName: f.AboutName, Responsible: f.Responsible, Gap: f.Gap, Figures: f.Figures,
		Title: f.Title, Instruction: c.text("action"), Expected: c.text("expected"), Urgency: f.Urgency, Assignee: c.text("to"), Due: due, EvidenceRequired: c.Values.On("evidence")})
	if err != nil {
		return desk.Answer{}, err
	}
	return done("Passed on. The answer comes back to you first."), c.event(f.ID, "follow_up", "Passed on to "+s.in[0].pick.Label(c.text("to")))
}

func plainMove(title, text, submit string, admits func(*follow) bool) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		f, err := c.held(admits)
		if err != nil {
			return nil, err
		}
		return &sheet{title: title, sub: f.Title, submit: submit, about: f, above: []*desk.Item{desk.Line(text)}}, nil
	}
}

func noteForm(title, submit, label string, admits func(*follow) bool) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		f, err := c.held(admits)
		if err != nil {
			return nil, err
		}
		return &sheet{title: title, sub: f.Title, submit: submit, about: f, in: []in{{name: "reason", label: label, kind: "textarea", must: true, long: 2000}}}, nil
	}
}

func respondForm(c *call) (*sheet, error) {
	f, err := c.held(mine)
	if err != nil {
		return nil, err
	}
	if f.OpenBelow > 0 {
		return nil, desk.Refuse("%s passed on and not answered yet. Accept or cancel it first.", regional.Plural(f.OpenBelow, "part was", "parts were"))
	}
	// What came back from below is where the answer starts.
	below, err := c.who.follows(c, `f.parent_id = $1 AND x.status = 'verified' ORDER BY x.verified_at`, f.ID)
	if err != nil {
		return nil, err
	}
	start := ""
	for _, b := range below {
		start += b.AssigneeName + ": " + b.Outcome + "\n"
	}
	help := "Optional."
	if f.EvidenceRequired {
		help = "This asks for evidence: a file, a link or a note."
	}
	return &sheet{title: "Send response", sub: f.Title, submit: "Send response", about: f, in: []in{{name: "outcome", label: "What was done, and the result", kind: "textarea", must: true, value: strings.TrimSpace(start)},
		{name: "evidence_file", label: "Evidence file", kind: "file", help: help}, {name: "evidence_uri", label: "Evidence link", long: 500, place: "https://"}, {name: "evidence_note", label: "Evidence note", kind: "textarea", long: 2000}}}, nil
}

func closeForm(c *call) (*sheet, error) {
	f, err := c.held(reviewing)
	if err != nil {
		return nil, err
	}
	title := "Close follow-up"
	if f.Root != "" {
		title = "Confirm completion"
	}
	return &sheet{title: title, sub: f.Title, submit: title, about: f, above: []*desk.Item{desk.Facts("Response", regional.OrNone(f.Outcome))}, in: []in{{name: "note", label: "Comment", kind: "textarea", long: 1000}}}, nil
}

func remindForm(c *call) (*sheet, error) {
	f, err := c.held(func(f *follow) bool { return f.asking() || f.above() })
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Send reminder", sub: f.Title, submit: "Send reminder", about: f, in: []in{{name: "reason", label: "Message", kind: "textarea", long: 1000}}}, nil
}

// takeOver gives the position's new holder what the one before them held.
func (c *call) takeOver(f *follow, part string) error {
	me := c.Person.UserID
	switch {
	case part == "assignee" && f.Assignee != me:
		f.Assignee = me
		_, err := c.Exec(`UPDATE hr_extra_assignment SET assignee_id = $2, updated_at = $3 WHERE id = $1`, f.ID, me, c.Now)
		return err
	case part == "assigner" && (f.Assigner != me || f.Reviewer != me):
		f.Assigner, f.Reviewer = me, me
		_, err := c.Exec(`UPDATE hr_extra_assignment SET assigner_id = $2, reviewer_id = $2, updated_at = $3 WHERE id = $1`, f.ID, me, c.Now)
		return err
	}
	return nil
}

func (c *call) move(f *follow, action string, values map[string]string) error {
	if values == nil {
		values = map[string]string{}
	}
	err := c.s.Work.Move(c, c.Tx(), c.Person.UserID, f.ID, action, values, c.Now)
	var refused *extrawork.Refusal
	if errors.As(err, &refused) {
		return desk.Refuse("%s", strings.NewReplacer("assignment", "follow-up", "Assignment", "Follow-up", "work", "follow-up", "task", "follow-up").Replace(refused.Message))
	}
	return err
}

func moves(action, message string) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, s *sheet) (desk.Answer, error) {
		f, none := s.about.(*follow), desk.Answer{}
		values := map[string]string{"reason": c.text("reason"), "outcome": c.text("outcome"), "note": c.text("note"), "evidence_uri": c.text("evidence_uri"), "evidence_note": c.text("evidence_note")}
		part := "assignee"
		if slices.Contains([]string{"return", "verify", "cancel"}, action) {
			part = "assigner"
		}
		if u := values["evidence_uri"]; u != "" && !strings.HasPrefix(u, "https://") {
			return none, desk.Refuse("Give the evidence link as an address that starts with https://.")
		}
		var file evidence.Taken
		if action == "submit" && c.Values.Text("evidence_file") != "" {
			var err error
			if file, err = c.document("evidence_file"); err != nil {
				return none, err
			}
			if values["evidence_note"] == "" {
				values["evidence_note"] = "See the attached file."
			}
		}
		if err := c.takeOver(f, part); err != nil {
			return none, err
		}
		if err := c.move(f, action, values); err != nil {
			return none, err
		}
		if file.Stored != "" {
			if err := c.attach(f.ID, file, "evidence"); err != nil {
				return none, err
			}
		}
		at, _ := c.who.placeOf(f.Country)
		tell := func(title, body, level, to string) { c.says("follow_up", f.ID, title, at.Name+". "+body, level, to) }
		switch action {
		case "acknowledge":
			tell("Follow-up acknowledged", f.Title, "normal", f.Assigner)
		case "submit":
			tell("Response to a follow-up", f.Title+": "+short(values["outcome"], 200), "high", f.Reviewer)
		case "return":
			tell("Follow-up returned", f.Title+": "+short(values["reason"], 200), "high", f.Assignee)
		case "verify":
			tell(map[bool]string{true: "Follow-up closed", false: "Your work was confirmed"}[f.Root == ""], f.Title, "normal", f.Assignee)
			if f.Escalated != nil && f.Root == "" {
				if vp, ok := c.who.Structure.VicePresident(f.Region); ok {
					tell("Escalated follow-up closed", f.Title, "normal", vp.UserID)
				}
			}
		case "cancel":
			if err := c.cancelBelow(f, values["reason"]); err != nil {
				return none, err
			}
			tell("Follow-up cancelled", f.Title+": "+short(values["reason"], 200), "normal", f.Assignee)
		}
		return done(message), c.Audit("program_lead.follow_up_"+action, "ExtraAssignment", f.ID, map[string]any{"note": short(values["reason"]+values["outcome"]+values["note"], 200)})
	}
}

// cancelBelow ends what was passed on from a follow-up that is cancelled.
func (c *call) cancelBelow(f *follow, reason string) error {
	where := `f.root_id = $1`
	if f.Root != "" {
		where = `f.parent_id = $1`
	}
	list, err := c.who.follows(c, where+` AND x.status NOT IN ('verified', 'cancelled') ORDER BY x.id`, f.ID)
	if err != nil {
		return err
	}
	for _, b := range list {
		if _, err := c.Exec(`UPDATE hr_extra_assignment SET status = 'cancelled', cancelled_at = $2, cancel_reason = $3, updated_at = $2 WHERE id = $1`, b.ID, c.Now, reason); err != nil {
			return err
		}
		if err := c.event(b.ID, "cancelled", reason); err != nil {
			return err
		}
		c.says("follow_up", b.ID, "Follow-up cancelled", b.Title, "normal", b.Assignee)
	}
	return nil
}

func saveUpdate(c *call, s *sheet) (desk.Answer, error) {
	f := s.about.(*follow)
	if !f.owed() {
		return desk.Answer{}, desk.Refuse("This follow-up is not in progress.")
	}
	if err := c.takeOver(f, "assignee"); err != nil {
		return desk.Answer{}, err
	}
	c.says("follow_up", f.ID, "Progress on a follow-up", f.Title+": "+short(c.text("reason"), 200), "normal", f.Assigner)
	return done("Update sent."), c.event(f.ID, "progress_update", c.text("reason"))
}

func saveRemind(c *call, s *sheet) (desk.Answer, error) {
	f, none := s.about.(*follow), desk.Answer{}
	if !f.owed() {
		return none, desk.Refuse("Nothing is owed on this follow-up now.")
	}
	if sent, err := c.One(`SELECT true FROM org_structure.task_event WHERE task_id = $1 AND kind = 'reminder' AND at > $2 LIMIT 1`, []any{f.ID, c.Now.Add(-12 * time.Hour)}, new(bool)); err != nil {
		return none, err
	} else if sent {
		return none, desk.Refuse("A reminder went out less than 12 hours ago.")
	}
	c.says("follow_up", f.ID, "Reminder: "+f.Title, strings.TrimSpace("Due "+dayWords(f.Due)+". "+c.text("reason")), "high", f.Assignee)
	return done("Reminder sent."), c.event(f.ID, "reminder", c.text("reason"))
}

// saveEscalate puts the follow-up in front of the Regional Vice President.
// The Country Director still holds it.
func saveEscalate(c *call, s *sheet) (desk.Answer, error) {
	f, none := s.about.(*follow), desk.Answer{}
	if f.Root != "" || !c.who.leads(f.Country) {
		return none, closed()
	}
	if !f.open() || f.escalated() {
		return none, desk.Refuse("This follow-up is closed, or was escalated already.")
	}
	vp, ok := c.who.Structure.VicePresident(f.Region)
	if !ok || vp.UserID == "" {
		return none, desk.Refuse("The region has no Regional Vice President yet, so there is nobody to escalate this to.")
	}
	if f.Status == "submitted" {
		if err := c.takeOver(f, "assigner"); err != nil {
			return none, err
		}
		if err := c.move(f, "return", map[string]string{"reason": "Escalated: " + c.text("reason")}); err != nil {
			return none, err
		}
	}
	if _, err := c.Exec(`UPDATE program_lead.follow_up SET escalated_at = $2, escalated_by = $3, escalation = $4, directed_at = NULL WHERE task_id = $1`, f.ID, c.Now, c.Person.UserID, c.text("reason")); err != nil {
		return none, err
	}
	at, _ := c.who.placeOf(f.Country)
	c.says("follow_up", f.ID, "Escalated: "+f.Title, at.Name+". "+c.text("reason"), "high", vp.UserID, f.Assignee)
	if err := c.event(f.ID, "follow_up", "Escalated to the Regional Vice President: "+c.text("reason")); err != nil {
		return none, err
	}
	return done("Escalated to the Regional Vice President."), c.Audit("program_lead.follow_up_escalated", "ExtraAssignment", f.ID, map[string]any{"note": short(c.text("reason"), 200)})
}

func saveDirect(c *call, s *sheet) (desk.Answer, error) {
	f := s.about.(*follow)
	if !f.escalated() {
		return desk.Answer{}, desk.Refuse("This is not waiting for your direction.")
	}
	if _, err := c.Exec(`UPDATE program_lead.follow_up SET directed_at = $2 WHERE task_id = $1`, f.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	c.says("follow_up", f.ID, "Direction from the Regional Vice President", f.Title+": "+c.text("reason"), "high", f.Assigner, f.Assignee)
	if err := c.event(f.ID, "follow_up", "Direction from the Regional Vice President: "+c.text("reason")); err != nil {
		return desk.Answer{}, err
	}
	return done("Direction sent."), c.Audit("program_lead.follow_up_directed", "ExtraAssignment", f.ID, map[string]any{"note": short(c.text("reason"), 200)})
}

// The pages.

var followStates = desk.Choices{{"open", "Open"}, {"overdue", "Overdue"}, {"submitted", "Response submitted"}, {"escalated", "Escalated"}, {"closed", "Closed"}, {"cancelled", "Cancelled"}, {"draft", "Drafts"}}

func (f *follow) in(state string) bool {
	switch state {
	case "open":
		return f.open()
	case "overdue":
		return f.late()
	case "submitted":
		return f.Status == "submitted"
	case "escalated":
		return f.escalated()
	case "closed":
		return f.Status == "verified"
	case "cancelled":
		return f.Status == "cancelled"
	}
	return state != "draft"
}

func (v *view) followUps(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 {
		return v.followUp(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	// The region's own see every follow-up sent; in a country, each person
	// sees what they were asked and what they passed on.
	whole := v.may(v.leads) || slices.ContainsFunc(v.regionsOf(), func(r orgstructure.Region) bool { return v.Leads(r.ID) })
	where, params := `(x.assignee_id = $2 OR x.assigner_id = $2 OR f.root_id IS NULL AND f.country_id::text = ANY($3)) AND x.fy = $1`, []any{v.fy, v.p.UserID, idsOf(slices.DeleteFunc(slices.Clone(v.countries), func(p place) bool { return !v.directs(p.ID) }))}
	if whole {
		where, params = `f.root_id IS NULL AND x.fy = $1 AND f.country_id::text = ANY($2)`, []any{v.fy, idsOf(slices.DeleteFunc(slices.Clone(v.countries), func(p place) bool { return !v.oversees(p.ID) }))}
	}
	list, err := v.follows(v.ctx, where+` ORDER BY x.status IN ('verified', 'cancelled'), x.due_date, x.created_at, x.id`, params...)
	if err != nil {
		return nil, err
	}
	n := map[string]int{}
	for _, f := range list {
		for _, s := range followStates {
			if f.in(s[0]) {
				n[s[0]]++
			}
		}
	}
	state := v.query.Get("state")
	h := v.header("Follow-ups", map[bool]string{true: "What was asked of each country, who has it, and what came back.", false: "What the region asked of you, and what you passed on."}[whole])
	if v.may(v.leads) {
		h.Actions = append(h.Actions, desk.Button("New follow-up", v.at(followPage+"/new"), true))
	}
	tile := func(label, key, help string) *regional.Metric {
		return regional.MetricOf(label, regional.Count(n[key]), help, v.at(v.path, "state", key))
	}
	blocks := []*screensv1.PageBlock{v.filters(pick("state", "Status", "Every status", state, followStates)),
		regional.Strip("", tile("Open", "open", "Not closed yet"), tile("Overdue", "overdue", "Past the due date"), tile("Response submitted", "submitted", "Waiting for a decision"), tile("Escalated", "escalated", "With the Regional Vice President"), tile("Closed", "closed", "FY"+v.fy))}
	if state == "draft" || state == "" {
		drafts, err := v.drafts()
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, drafts)
	}
	if state != "draft" {
		shown := slices.DeleteFunc(list, func(f *follow) bool { return !f.in(state) })
		blocks = append(blocks, v.followTable("Follow-ups", "No follow-up here.", shown))
	}
	return answer(h, blocks...), nil
}

func (v *view) followTable(title, none string, list []*follow) *screensv1.PageBlock {
	columns := []*screensv1.PageColumn{regional.Col("Country"), regional.Col("Issue"), regional.Col("Assigned to"), regional.Col("Created"), regional.Col("Due"), regional.Col("Status"), regional.Num("Days outstanding")}
	rows := []*screensv1.PageRow{}
	for _, f := range list {
		state, tone := f.state()
		row := regional.RowOf(regional.Cell(v.nameOf(f.Country)), regional.Link(f.Title, followPage+"/"+f.ID), regional.Cell(f.AssigneeName), regional.Cell(dayWords(f.Created.In(zone))), regional.Cell(dayWords(f.Due)), regional.Badge(state, tone), regional.Cell(regional.Count(f.days())))
		row.Details = factsOf("About", f.AboutName, "What was asked", regional.OrNone(asks.Label(f.Ask)), "Responsible", f.Responsible, "Asked by", f.AssignerName, "What was found", f.Gap).Facts
		rows = append(rows, row)
	}
	return regional.Paged(title, none, columns, rows, v.query, "follow_page")
}

func (v *view) drafts() (*screensv1.PageBlock, error) {
	type draft struct {
		ID, Country, Title string
		At                 time.Time
	}
	list, err := collect[draft](v.ctx, v.s.db, "reading the drafts", `SELECT id::text, country_id::text, title, updated_at FROM program_lead.follow_up_draft WHERE user_id = $1 AND sent_as IS NULL AND dropped_at IS NULL ORDER BY updated_at DESC, id`, v.p.UserID)
	if err != nil || len(list) == 0 && v.query.Get("state") != "draft" {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, d := range list {
		row := regional.RowOf(regional.Cell(v.nameOf(d.Country)), regional.Cell(d.Title), regional.Cell(dayWords(d.At.In(zone))))
		desk.Act(row, desk.Button("Open", followPage+"/drafts/"+d.ID, false), desk.Menu("Discard", followPage+"/drafts/"+d.ID+"/discard"))
		rows = append(rows, row)
	}
	return regional.Table("Drafts", "No draft kept.", []*screensv1.PageColumn{regional.Col("Country"), regional.Col("Subject"), regional.Col("Saved")}, rows), nil
}

func (v *view) followUp(id string) (*screensv1.GetPageResponse, error) {
	list, err := v.follows(v.ctx, "x.id = $1", id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !list[0].readable() {
		return nil, pagegate.ErrNotAvailable
	}
	f := list[0]
	at, _ := v.placeOf(f.Country)
	state, tone := f.state()
	h := &screensv1.PageHeader{Eyebrow: at.Name, Title: f.Title, BackLabel: "Follow-ups", BackHref: followPage, Description: "From " + f.AssignerName + " to " + f.AssigneeName, Badges: []*screensv1.PageBadge{{Text: state, Tone: tone}}}
	do := func(on bool, label, action string, primary bool) {
		if on {
			h.Actions = append(h.Actions, desk.Button(label, followPage+"/"+f.ID+"/"+action, primary))
		}
	}
	owes := f.mine() && f.owed()
	do(owes && f.Status == "assigned", "Acknowledge", "acknowledge", false)
	do(owes && f.Status != "in_progress", "Start", "start", false)
	do(f.passes(), "Pass on", "pass-on", false)
	do(owes, "Update progress", "update", false)
	do(owes && f.OpenBelow == 0, "Send response", "respond", true)
	do(f.reviewing() && f.Status == "submitted", "Return", "return", false)
	do(f.reviewing() && f.Status == "submitted", map[bool]string{true: "Close follow-up", false: "Confirm completion"}[f.Root == ""], "close", true)
	do(f.above() && f.escalated(), "Give direction", "direct", true)
	do((f.asking() || f.above()) && f.owed(), "Send reminder", "remind", false)
	do(f.Root == "" && v.leads(f.Country) && f.open() && !f.escalated(), "Escalate to RVP", "escalate", false)
	do(f.asking() && f.open(), "Cancel", "cancel", false)
	about := factsOf("About", f.AboutName, "Responsible", f.Responsible, "What was asked", regional.OrNone(asks.Label(f.Ask)), "Priority", urgencies.Label(f.Urgency), "Sent", dayWords(f.Created.In(zone)), "Due", dayWords(f.Due), "Days outstanding", regional.Count(f.days()),
		"Expected outcome", f.Expected, "Evidence", map[bool]string{true: "Required", false: "Optional"}[f.EvidenceRequired])
	if f.Source != "" && v.oversees(f.Country) {
		about.Facts = append(about.Facts, &screensv1.PageFact{Label: "Raised from", Value: "Open the page", Href: f.Source})
	}
	items := append(said("What was found", f.Gap), said("Action needed", f.Instruction)...)
	if f.Status == "returned" {
		items = append(items, said("What still has to be done", f.Reason)...)
	}
	items = append(items, said("Response", f.Outcome)...)
	items = append(items, said("Evidence", strings.TrimSpace(f.Evidence+" "+f.EvidenceURI))...)
	if f.Escalated != nil {
		items = append(items, said("Escalated to the Regional Vice President", f.Escalation)...)
	}
	blocks := []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Facts{Facts: about}}, panel("What is asked", "", items...)}
	if len(f.Figures) > 0 {
		b, err := v.since(f)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, b)
	}
	more, err := v.chain(f)
	if err != nil {
		return nil, err
	}
	files, err := v.followFiles(f)
	if err != nil {
		return nil, err
	}
	history, err := v.followHistory(f)
	if err != nil {
		return nil, err
	}
	return answer(h, append(blocks, more, files, history)...), nil
}

// since are the figures a follow-up was sent with beside the same ones now:
// whether it made a difference. Who may not read the country's figures has
// only those they were sent.
func (v *view) since(f *follow) (*screensv1.PageBlock, error) {
	now := map[string]string{}
	if v.oversees(f.Country) {
		x, err := v.s.subject(v.ctx, v.reader, f.AboutKind, f.AboutID+map[bool]string{true: "@" + f.Country}[f.AboutKind == "partner"], f.FY)
		if err != nil && !errors.Is(err, pagegate.ErrNotAvailable) {
			if _, refused := desk.Said(err); !refused {
				return nil, err
			}
		}
		for _, p := range x.Figures {
			now[p[0]] = p[1]
		}
	}
	columns := []*screensv1.PageColumn{regional.Col("Figure"), regional.Num("When sent")}
	if len(now) > 0 {
		columns = append(columns, regional.Num("Now"), regional.Num("Change"))
	}
	rows := []*screensv1.PageRow{}
	for _, p := range f.Figures {
		if p[0] == "School ID" {
			continue // It names the school; it is no figure.
		}
		row := regional.RowOf(regional.Cell(p[0]), regional.Cell(p[1]))
		if len(now) > 0 {
			row.Cells = append(row.Cells, regional.Cell(firstWords(now[p[0]], regional.None)), regional.Cell(moved(p[1], now[p[0]])))
		}
		rows = append(rows, row)
	}
	b := regional.Table(map[bool]string{true: "Before and now", false: "Figures when it was sent"}[len(now) > 0], "", columns, rows)
	if len(now) > 0 {
		b.GetTable().Footnote = "Sent " + dayWords(f.Created.In(zone)) + ". Other work can also have moved these figures."
	}
	return b, nil
}

// moved is how far a figure went between two readings of it, by its first
// number. A figure that is not one, or is of something else now, says so
// with nothing.
func moved(before, now string) string {
	if before == now {
		return "No change"
	}
	number := func(s string) (float64, bool) {
		first, _, _ := strings.Cut(s, " ")
		n, err := strconv.ParseFloat(strings.NewReplacer(",", "", "%", "", "+", "", "−", "-").Replace(first), 64)
		return n, err == nil
	}
	a, was := number(before)
	b, is := number(now)
	if !was || !is {
		return regional.None
	}
	d := b - a
	if d == 0 {
		return "No change"
	}
	if d == math.Trunc(d) && !strings.Contains(before+now, ".") {
		return map[bool]string{true: "+", false: ""}[d > 0] + regional.Count(int(d))
	}
	return signed(&d)
}

// chain is what was passed on from a follow-up: all of it for the region and
// the Country Director, and for others what they passed on themselves.
func (v *view) chain(f *follow) (*screensv1.PageBlock, error) {
	where, id := `f.parent_id = $1`, f.ID
	if f.Root == "" {
		where = `f.root_id = $1`
	}
	list, err := v.follows(v.ctx, where+` ORDER BY x.created_at, x.id`, id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, b := range list {
		state, tone := b.state()
		name := regional.Cell(b.AssigneeName)
		if b.readable() {
			name = regional.Link(b.AssigneeName, followPage+"/"+b.ID)
		}
		rows = append(rows, regional.RowOf(name, regional.Cell(b.AssignerName), regional.Cell(b.Instruction), regional.Cell(dayWords(b.Due)), regional.Badge(state, tone), regional.Cell(regional.OrNone(b.Outcome))))
	}
	return regional.Table("Passed on to", "", []*screensv1.PageColumn{regional.Col("Who"), regional.Col("By"), regional.Col("What"), regional.Col("Due"), regional.Col("Status"), regional.Col("Response")}, rows), nil
}

// family are the follow-up and what was passed on from it: whoever reads
// the one above reads the files and the history of those below.
const family = `(t.task_id = $1 OR t.task_id IN (SELECT task_id FROM program_lead.follow_up WHERE root_id = $1 OR parent_id = $1))`

func (v *view) followFiles(f *follow) (*screensv1.PageBlock, error) {
	type file struct {
		ID, Name, Part, Who string
		At                  time.Time
	}
	list, err := collect[file](v.ctx, v.s.db, "reading a follow-up's files", `SELECT t.id::text, t.file_name, t.part, COALESCE(u.name, ''), t.at FROM org_structure.task_file t LEFT JOIN "user" u ON u.id = t.by_user_id WHERE `+family+` ORDER BY t.at, t.id`, f.ID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, regional.RowOf(regional.Link(x.Name, Root+"/files/follow-up/"+x.ID), regional.Cell(map[bool]string{true: "Evidence", false: "Supporting document"}[x.Part == "evidence"]), regional.Cell(x.Who), regional.Cell(regional.When(&x.At))))
	}
	return regional.Table("Files", "", []*screensv1.PageColumn{regional.Col("File"), regional.Col("As"), regional.Col("By"), regional.Col("Date")}, rows), nil
}

var eventWords = map[string]string{"assigned": "Sent", "reminder": "Reminder sent", "progress_request": "Progress asked for", "progress_update": "Progress", "follow_up": "Note", "acknowledged": "Acknowledged",
	"started": "Started", "submitted": "Response submitted", "returned": "Returned", "accepted": "Accepted", "cancelled": "Cancelled"}

func (v *view) followHistory(f *follow) (*screensv1.PageBlock, error) {
	type line struct {
		Kind, Body, Who string
		At              time.Time
	}
	list, err := collect[line](v.ctx, v.s.db, "reading a follow-up's history", `SELECT t.kind, t.body, COALESCE(u.name, ''), t.at FROM org_structure.task_event t LEFT JOIN "user" u ON u.id = t.by_user_id WHERE `+family+` ORDER BY t.at DESC, t.id`, f.ID)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, regional.RowOf(regional.Cell(x.At.In(zone).Format("2 Jan 2006 15:04")), regional.Cell(eventWords[x.Kind]), regional.Cell(x.Who), regional.Cell(regional.OrNone(x.Body))))
	}
	return regional.Table("History", "Nothing recorded yet.", []*screensv1.PageColumn{regional.Col("When"), regional.Col("What"), regional.Col("By"), regional.Col("Note")}, rows), nil
}

// regionsOf are the regions of the countries chosen.
func (v *view) regionsOf() []orgstructure.Region {
	out := []orgstructure.Region{}
	for _, p := range v.countries {
		if !slices.ContainsFunc(out, func(r orgstructure.Region) bool { return r.ID == p.Region.ID }) {
			out = append(out, p.Region)
		}
	}
	return out
}
