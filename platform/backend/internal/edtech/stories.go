package edtech

import (
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// A story leaves a school only with written consent, and a child's
// guardian's when a child is shown or named. It passes the Program Lead,
// Impact Assessment, the Regional EdTech Lead and the development team, and
// goes from the library the moment consent is withdrawn.

func storyForms() []act {
	at := "/stories/" + ref
	return []act{
		{"/schools/" + key + "/story", storyForm, saveStory},
		{at + "/approve", storyAnswer(true), saveStoryAnswer(true)},
		{at + "/return", storyAnswer(false), saveStoryAnswer(false)},
		{at + "/correct", storyCorrect, saveStoryCorrection},
		{at + "/withdraw", storyWithdraw, saveStoryWithdrawal},
	}
}

var storyStages = []string{"pl", "ia", "lead", approvesStories}

var storyStates = map[string][2]string{"returned": {"Returned", "danger"}, "pl": {"With the Program Lead", "info"}, "ia": {"With Impact Assessment", "info"}, "lead": {"With the Regional EdTech Lead", "info"}, "stories": {"With the development team", "info"}, "approved": {"In the library", "success"}, "withdrawn": {"Withdrawn", "neutral"}}

type story struct {
	ID, Region, Country, School, SchoolName, Title, Words string
	Told                                                  time.Time
	Child                                                 bool
	ConsentBy, ConsentName, PhotoName, Status, Withdrawn  string
	Author                                                string
}

const storySQL = `SELECT t.id::text, t.region_id::text, t.country_id::text, t.school_id, s.name, t.title, t.words, t.told_on, t.child_shown, t.consent_by, t.consent_name, t.photo_name, t.status, t.withdrawn_reason, t.created_by FROM edtech.story t JOIN school s ON s.id = t.school_id WHERE `

// judges is whether the story waits for this person.
func (r *reader) judges(x story) bool {
	if x.Author == r.p.UserID {
		return false
	}
	switch x.Status {
	case "pl":
		return r.is(x.Country, rolePL)
	case "ia":
		return r.is(x.Country, roleIA)
	case "lead":
		return r.leadsIn(x.Country)
	case approvesStories:
		return r.approves[approvesStories]
	}
	return false
}

// readsStory is whether they see it: approved ones everybody here does,
// the others those who made, judge or lead them. A withdrawn story's words
// are for nobody.
func (r *reader) readsStory(x story) bool {
	switch {
	case x.Author == r.p.UserID || r.judges(x) || r.leadsIn(x.Country):
		return true
	case x.Status == "approved":
		return r.meets(x.Country) || r.approves[approvesStories]
	}
	return x.Status != "withdrawn" && (r.is(x.Country, roleCD, roleIA, rolePL) || x.Status == approvesStories && r.approves[approvesStories])
}

func (v *view) readStories(where string, args ...any) ([]story, error) {
	rows, err := v.s.db.Query(v.ctx, storySQL+where, args...)
	if err != nil {
		return nil, fail("reading the stories", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[story])
}

func (v *view) storiesTab() ([]*screensv1.PageBlock, error) {
	list, err := v.readStories(`t.country_id::text = ANY($1) OR $2 AND t.status IN ('stories', 'approved') ORDER BY t.told_on DESC, t.id`, v.ids(), v.approves[approvesStories])
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		if !v.readsStory(x) {
			continue
		}
		state := storyStates[x.Status]
		rows = append(rows, regional.RowOf(regional.Link(x.Title, Root+"/stories/"+x.ID), regional.Cell(x.SchoolName), regional.Cell(v.nameOfCountry(x.Country)), regional.Cell(dayWords(x.Told)), regional.Badge(state[0], state[1])))
	}
	t := regional.Paged("Stories", "No story yet.", cols("Story", "School", "Country", "Told on", "State"), rows, v.query, "stories_page")
	t.GetTable().Footnote = "A story is told from a school's technology page. Every one has written consent."
	return []*screensv1.PageBlock{t}, nil
}

func (v *view) story(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) != 1 {
		return nil, pagegate.ErrNotAvailable
	}
	list, err := v.readStories(`t.id::text = $1`, orgstructure.LongID(args[0]))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !v.readsStory(list[0]) {
		return nil, pagegate.ErrNotAvailable
	}
	x := list[0]
	at := Root + "/stories/" + x.ID
	h := &screensv1.PageHeader{Eyebrow: "Story", Title: x.Title, Description: x.SchoolName + ", " + v.nameOfCountry(x.Country) + ". " + storyStates[x.Status][0] + "."}
	if v.judges(x) {
		h.Actions = append(h.Actions, desk.Button("Return", at+"/return", false), desk.Button("Approve", at+"/approve", true))
	}
	if x.Author == v.p.UserID && x.Status == "returned" {
		h.Actions = append(h.Actions, desk.Button("Correct", at+"/correct", true))
	}
	if x.Status != "withdrawn" && (x.Author == v.p.UserID || v.leadsIn(x.Country)) {
		h.Actions = append(h.Actions, desk.Button("Withdraw consent", at+"/withdraw", false))
	}
	items := []*screensv1.PagePanelItem{}
	if x.Status == "withdrawn" {
		items = append(items, words("Consent was withdrawn, so the story is no longer kept in the library. "+x.Withdrawn))
	} else {
		items = append(items, words(x.Words))
		if x.PhotoName != "" {
			items = append(items, links(file("Open the photo", "photo", x.ID)))
		}
	}
	child := "No"
	if x.Child {
		child = "Yes, with the guardian's consent"
	}
	consent := []*screensv1.PagePanelItem{facts("Told on", dayWords(x.Told), "Consent given by", x.ConsentBy, "A child is shown or named", child)}
	if x.Author == v.p.UserID || v.judges(x) || v.leadsIn(x.Country) {
		consent = append(consent, links(file("Open the signed consent", "consent", x.ID)))
	}
	past, err := v.decisions("story", x.ID)
	if err != nil {
		return nil, err
	}
	return answer(h, panel("The story", "", items...), panel("Consent", "", consent...), history(past)), nil
}

func storyFields(x story, again bool) []in {
	child := ""
	if again {
		child = map[bool]string{true: "yes", false: "no"}[x.Child]
	}
	day := ""
	if !x.Told.IsZero() {
		day = x.Told.Format(time.DateOnly)
	}
	return []in{{name: "title", label: "Title", value: x.Title, must: true, long: 200}, {name: "words", label: "What changed, in the school's own words", kind: "textarea", value: x.Words, must: true, long: 8000, help: "Say only what you can show. Do not claim that technology alone made the change."},
		{name: "on", label: "Told on", kind: "date", value: day, must: true, past: true}, {name: "child", label: "Is a child shown or named?", kind: "select", value: child, must: true, pick: desk.Choices{{"no", "No"}, {"yes", "Yes"}}, blank: "Choose"},
		{name: "consent_by", label: "Who signed the consent", value: x.ConsentBy, must: true, long: 160, help: "The parent or guardian when a child is shown or named."},
		{name: "guardian", label: "When a child is shown: the parent or guardian signed", kind: "checkbox"},
		{name: "consent", label: "Signed consent", kind: "file", must: !again, help: "Without it the story cannot be sent."}, {name: "photo", label: "Photo", kind: "file", help: "Optional."}}
}

func (c *call) consented() error {
	if c.text("child") == "yes" && !c.Values.On("guardian") {
		return desk.Refuse("A child is shown or named. The parent or guardian has to sign, and you have to tick that they did.")
	}
	return nil
}

func storyForm(c *call) (*sheet, error) {
	s, err := c.recordable(c.Args[0])
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Tell a story", sub: s.Name, submit: "Send", about: s, above: []*desk.Item{desk.Line("It goes to the Program Lead, Impact Assessment, the Regional EdTech Lead and the development team.")}, in: storyFields(story{}, false)}, nil
}

func saveStory(c *call, f *sheet) (desk.Answer, error) {
	s := f.about.(school)
	if err := c.consented(); err != nil {
		return desk.Answer{}, err
	}
	consent, consentName, err := c.keep("consent")
	if err != nil {
		return desk.Answer{}, err
	}
	photo, photoName, err := c.keep("photo")
	if err != nil {
		return desk.Answer{}, err
	}
	p, ok := c.who.placeOf(s.Country)
	if !ok {
		return desk.Answer{}, closed()
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.story (region_id, country_id, school_id, title, words, told_on, child_shown, consent_by, consent_file, consent_name, photo_file, photo_name, created_by, created_at, updated_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $14) RETURNING id::text`,
		[]any{p.Region.ID, p.ID, s.ID, c.text("title"), c.text("words"), c.day("on"), c.text("child") == "yes", c.text("consent_by"), consent, consentName, photo, photoName, c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	if err := c.decide("story", id, "pl", "submitted", ""); err != nil {
		return desk.Answer{}, err
	}
	if err := c.tell(office{rolePL, p.ID}, p.Region.ID, "stories", id, "Story to read", c.text("title")+", "+s.Name+".", "normal"); err != nil {
		return desk.Answer{}, err
	}
	return done("Sent to the Program Lead.", Root+"/stories/"+id), c.Audit("edtech.story_sent", "EdTechStory", id, map[string]any{"school": s.ID, "child": c.text("child")})
}

func (c *call) theStory() (story, error) {
	list, err := desk.Rows[story](c.Call, storySQL+`t.id::text = $1`+c.lock("t"), orgstructure.LongID(c.Args[0]))
	if err != nil {
		return story{}, err
	}
	if len(list) == 0 || !c.who.readsStory(list[0]) {
		return story{}, closed()
	}
	return list[0], nil
}

func storyAnswer(approve bool) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		x, err := c.theStory()
		if err != nil {
			return nil, err
		}
		if !c.who.judges(x) {
			return nil, desk.Refuse("This does not wait for your answer.")
		}
		f := &sheet{title: "Approve the story", sub: x.Title, submit: "Approve", about: x, in: []in{{name: "consent", label: "I opened the signed consent and it covers this story", kind: "checkbox", must: true}, {name: "note", label: "Note", kind: "textarea", long: 2000}}}
		if !approve {
			f.title, f.submit = "Return the story", "Return"
			f.in = []in{{name: "note", label: "What has to change", kind: "textarea", must: true, long: 2000}}
		}
		return f, nil
	}
}

func saveStoryAnswer(approve bool) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		x := f.about.(story)
		next, word := "returned", "returned"
		if approve {
			next, word = "approved", "approved"
			if i := slices.Index(storyStages, x.Status); i+1 < len(storyStages) {
				next = storyStages[i+1]
			}
		}
		if _, err := c.Exec(`UPDATE edtech.story SET status = $2, updated_at = $3 WHERE id = $1::uuid`, x.ID, next, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if err := c.decide("story", x.ID, x.Status, word, c.text("note")); err != nil {
			return desk.Answer{}, err
		}
		message := upperFirst(word) + "."
		switch next {
		case "returned", "approved":
			c.says("stories", x.ID, "Story "+word, x.Title+". "+c.text("note"), "normal", x.Author)
		default:
			o := map[string]office{"ia": {roleIA, x.Country}, "lead": {officeLead, x.Country}, approvesStories: {approvesStories, ""}}[next]
			who, err := c.who.holders(c, o, x.Region)
			if err != nil {
				return desk.Answer{}, err
			}
			c.says("stories", x.ID, "Story to read", x.Title+", "+x.SchoolName+".", "normal", who...)
			message = "Approved. It is now " + lower1(storyStates[next][0]) + "."
			if len(who) == 0 {
				message += " Nobody holds that office yet, so it waits until an administrator appoints someone."
			}
		}
		return done(message, Root+"/stories/"+x.ID), c.Audit("edtech.story_"+word, "EdTechStory", x.ID, map[string]any{"stage": x.Status, "note": c.text("note")})
	}
}

func storyCorrect(c *call) (*sheet, error) {
	x, err := c.theStory()
	if err != nil {
		return nil, err
	}
	if x.Author != c.Person.UserID || x.Status != "returned" {
		return nil, desk.Refuse("Only its author corrects a story, once it is returned.")
	}
	return &sheet{title: "Correct the story", sub: x.SchoolName, submit: "Send again", about: x, in: storyFields(x, true)}, nil
}

func saveStoryCorrection(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(story)
	if err := c.consented(); err != nil {
		return desk.Answer{}, err
	}
	if c.text("child") == "yes" && !x.Child && c.Values.Text("consent") == "" {
		return desk.Answer{}, desk.Refuse("A child is now shown or named. Attach the guardian's signed consent.")
	}
	consent, consentName, err := c.keep("consent")
	if err != nil {
		return desk.Answer{}, err
	}
	photo, photoName, err := c.keep("photo")
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE edtech.story SET title = $2, words = $3, told_on = $4, child_shown = $5, consent_by = $6, consent_file = COALESCE(NULLIF($7, ''), consent_file), consent_name = COALESCE(NULLIF($8, ''), consent_name),
 photo_file = COALESCE(NULLIF($9, ''), photo_file), photo_name = COALESCE(NULLIF($10, ''), photo_name), status = 'pl', updated_at = $11 WHERE id = $1::uuid`,
		x.ID, c.text("title"), c.text("words"), c.day("on"), c.text("child") == "yes", c.text("consent_by"), consent, consentName, photo, photoName, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.decide("story", x.ID, "pl", "submitted", "Corrected"); err != nil {
		return desk.Answer{}, err
	}
	if err := c.tell(office{rolePL, x.Country}, x.Region, "stories", x.ID, "Story to read", x.Title+", "+x.SchoolName+".", "normal"); err != nil {
		return desk.Answer{}, err
	}
	return done("Sent again.", Root+"/stories/"+x.ID), c.Audit("edtech.story_corrected", "EdTechStory", x.ID, nil)
}

func storyWithdraw(c *call) (*sheet, error) {
	x, err := c.theStory()
	if err != nil {
		return nil, err
	}
	if x.Status == "withdrawn" || x.Author != c.Person.UserID && !c.who.leadsIn(x.Country) {
		return nil, closed()
	}
	return &sheet{title: "Withdraw consent", sub: x.Title, submit: "Withdraw", about: x, above: []*desk.Item{desk.Line("The words and the photo leave the library at once and are not shown again. This cannot be undone.")}, in: []in{{name: "reason", label: "Who withdrew it, and when", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveStoryWithdrawal(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(story)
	// What the person no longer agrees to is not kept: only that there was
	// a story, and who withdrew it.
	if _, err := c.Exec(`UPDATE edtech.story SET status = 'withdrawn', withdrawn_reason = $2, words = '', photo_file = '', photo_name = '', updated_at = $3 WHERE id = $1::uuid`, x.ID, c.text("reason"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.decide("story", x.ID, x.Status, "withdrawn", c.text("reason")); err != nil {
		return desk.Answer{}, err
	}
	return done("Withdrawn.", Root+"/stories/"+x.ID), c.Audit("edtech.story_withdrawn", "EdTechStory", x.ID, map[string]any{"reason": c.text("reason")})
}
