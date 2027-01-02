package edtech

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// A document is a country's EdTech plan, the region's strategy or a report.
// All three are written, submitted, answered stage by stage and, once
// approved, never changed: a change is the next version, and the approved
// one stays in force until that is approved too.
const (
	planKind     = "plan"
	strategyKind = "strategy"
	reportKind   = "report"
)

// stages are who answers each, in order: a plan goes to the Regional EdTech
// Lead and then to the RVP, a strategy to the RVP and then to the COO.
var stages = map[string][]string{
	planKind:     {officeLead, officeVP},
	strategyKind: {officeVP, approvesStrategy},
	reportKind:   {officeVP},
}

var kindNames = map[string]string{planKind: "EdTech plan", strategyKind: "EdTech strategy", reportKind: "EdTech report"}

var stageNames = map[string]string{officeLead: "Regional EdTech Lead", officeVP: "Regional Vice President", approvesStrategy: "Chief Operating Officer"}

// part is one part of a document's text.
type part struct {
	key, label, help string
	must             bool
}

var parts = map[string][]part{
	planKind: {
		{"situation", "Where the country's schools are", "What the readiness assessments and checks show.", true},
		{"objectives", "What the plan will change this year", "", true},
		{"approach", "How the work will be done", "Training, visits, partners and who does what.", true},
		{"support", "Support asked of the region", "", false},
		{"risks", "Risks and what will be done about them", "", true},
	},
	strategyKind: {
		{"situation", "Situation", "Where the region's schools are, and what holds them back.", true},
		{"objectives", "Objectives", "", true},
		{"countries", "What each country commits to", "", true},
		{"core", "Core schools", "The minimum every core school gets this year.", true},
		{"training", "Training and staff skills", "", true},
		{"financing", "Financing and cost", "What it costs and who pays, in each country's own currency.", true},
		{"risks", "Risks", "", true},
		{"measures", "How success is measured", "", true},
	},
	reportKind: {
		{"achieved", "What was achieved", "", true},
		{"behind", "What is behind, and why", "", true},
		{"decisions", "Decisions or support asked for", "", false},
		{"next", "What comes next", "", true},
	},
}

type document struct {
	ID, Kind, Region, Country, FY string
	Version                       int
	Title, Status, Period         string
	From, To, Due                 *time.Time
	Parts                         map[string]string
	Figures                       []byte
	Author, Submitter             string
	Submitted, Waiting, Settled   *time.Time
}

const documentSQL = `SELECT d.id::text, d.kind, d.region_id::text, COALESCE(d.country_id::text, ''), d.fy, d.version, d.title, d.status, d.period, d.period_start, d.period_end, d.due_on, d.parts, d.figures,
  d.created_by, COALESCE(d.submitted_by, ''), d.submitted_at, d.waiting_since, d.settled_at FROM edtech.document d WHERE `

func readDocuments(ctx context.Context, q orgstructure.Querier, where string, args ...any) ([]document, error) {
	rows, err := q.Query(ctx, documentSQL+where, args...)
	if err != nil {
		return nil, fail("reading the documents", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[document])
	if err != nil {
		return nil, fail("reading the documents", err)
	}
	return list, nil
}

// open is whether a document can still be written.
func (d document) open() bool { return d.Status == "draft" || d.Status == "returned" }

// waits is whether an office's answer is awaited.
func (d document) waits() bool { return slices.Contains(stages[d.Kind], d.Status) }

// writes is whether the person writes this document.
func (r *reader) writes(d document) bool {
	if d.Kind == planKind {
		return r.plans(d.Country)
	}
	return r.May(d.Region, orgstructure.EdTechManage)
}

// sees is whether they read it: what is not submitted yet is its writer's
// and, for a plan, the Country Director's.
func (r *reader) sees(d document) bool {
	if r.writes(d) {
		return true
	}
	if d.Kind == planKind && r.is(d.Country, roleCD) {
		return true
	}
	if d.Submitted == nil || d.Status == "draft" {
		return false
	}
	if d.Kind == strategyKind && r.approves[approvesStrategy] {
		return d.Status == "coo" || d.Status == "approved" || d.Status == "replaced"
	}
	if d.Kind == planKind {
		return r.watches(d.Country)
	}
	if r.May(d.Region, orgstructure.EdTechApprove) {
		return true
	}
	if d.Status != "approved" && d.Status != "replaced" {
		return false
	}
	if d.Kind == reportKind {
		return r.home.Region.ID == d.Region && r.is(r.home.ID, roleCD)
	}
	return r.May(d.Region, orgstructure.EdTech) || r.home.Region.ID == d.Region && r.watches(r.home.ID)
}

// answers is whether the document waits for this person's answer. Nobody
// answers what they submitted themselves.
func (r *reader) answers(d document) bool {
	if !d.waits() || d.Submitter == r.p.UserID {
		return false
	}
	switch d.Status {
	case officeLead:
		return r.leadsIn(d.Country)
	case officeVP:
		if d.Kind == planKind {
			return r.vpIn(d.Country)
		}
		return r.May(d.Region, orgstructure.EdTechApprove)
	case approvesStrategy:
		return r.approves[approvesStrategy]
	}
	return false
}

func (d document) state() (string, string) {
	switch d.Status {
	case "draft":
		return "Draft", "neutral"
	case "returned":
		return "Returned", "danger"
	case "approved":
		if d.Kind == reportKind {
			return "Accepted", "success"
		}
		return "Approved", "success"
	case "replaced":
		return "Replaced", "neutral"
	}
	return "With the " + stageNames[d.Status], "info"
}

func (d document) name() string { return d.Title + " v" + strconv.Itoa(d.Version) }

func (d document) page() string { return Root + "/documents/" + d.ID }

func documentForms() []act {
	at := `/documents/` + ref
	return []act{
		{"/strategy/new", newStrategy, saveStrategy},
		{"/reports/new", newReport, saveReport},
		{at + "/write", writeForm, saveWriting},
		{at + "/submit", submitForm, saveSubmit},
		{at + "/approve", answerForm(true), saveAnswer(true)},
		{at + "/return", answerForm(false), saveAnswer(false)},
		{at + "/revise", reviseForm, saveRevision},
	}
}

const ref = `([0-9a-zA-Z-]{26,36})`

// theDocument is the one a form is about, held while it is saved.
func (c *call) theDocument(can func(document) bool) (document, error) {
	list, err := readDocuments(c, c.Q, `d.id::text = $1`+c.lock("d"), orgstructure.LongID(c.Args[0]))
	if err != nil {
		return document{}, err
	}
	if len(list) == 0 || !can(list[0]) {
		return document{}, closed()
	}
	return list[0], nil
}

func writing(d document) []in {
	out := []in{}
	for _, p := range parts[d.Kind] {
		out = append(out, in{name: p.key, label: p.label, kind: "textarea", value: d.Parts[p.key], help: p.help, long: 6000})
	}
	return out
}

func writeForm(c *call) (*sheet, error) {
	d, err := c.theDocument(func(d document) bool { return c.who.writes(d) })
	if err != nil {
		return nil, err
	}
	if !d.open() {
		return nil, desk.Refuse("This version was submitted and can no longer be written. Start a new version once it is answered.")
	}
	return &sheet{title: "Write the " + strings.TrimPrefix(kindNames[d.Kind], "EdTech "), sub: d.name(), submit: "Save draft", in: writing(d), about: d,
		above: []*desk.Item{desk.Line("Save as often as you like. Nobody else is told until you submit it.")}}, nil
}

func (c *call) written(kind string) ([]byte, error) {
	out := map[string]string{}
	for _, p := range parts[kind] {
		out[p.key] = c.text(p.key)
	}
	return json.Marshal(out)
}

func saveWriting(c *call, f *sheet) (desk.Answer, error) {
	d := f.about.(document)
	text, err := c.written(d.Kind)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE edtech.document SET parts = $2, updated_at = $3 WHERE id = $1::uuid`, d.ID, text, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Draft saved.", d.page()), c.Audit("edtech.document_written", "EdTechDocument", d.ID, map[string]any{"kind": d.Kind, "version": d.Version})
}

// complete is what a document still lacks before it can be submitted.
func (c *call) complete(d document) error {
	for _, p := range parts[d.Kind] {
		if p.must && strings.TrimSpace(d.Parts[p.key]) == "" {
			return desk.Refuse("Write this part first: %s.", lower1(p.label))
		}
	}
	if d.Kind != planKind {
		return nil
	}
	lines, err := readLines(c, c.Q, d.ID)
	if err != nil {
		return err
	}
	if len(lines) == 0 {
		return desk.Refuse("Add the planned work first: at least one line.")
	}
	return nil
}

func submitForm(c *call) (*sheet, error) {
	d, err := c.theDocument(func(d document) bool { return c.who.writes(d) })
	if err != nil {
		return nil, err
	}
	if !d.open() {
		return nil, desk.Refuse("This version was submitted already.")
	}
	if err := c.complete(d); err != nil {
		return nil, err
	}
	route := []string{}
	for _, s := range stages[d.Kind] {
		route = append(route, stageNames[s])
	}
	above := []*desk.Item{desk.Line("It goes to the " + strings.Join(route, ", then to the ") + ". You cannot change it while they read it.")}
	if d.Kind == reportKind {
		above = append(above, desk.Line("Its figures are kept as they stand now."))
	}
	return &sheet{title: "Submit the " + strings.TrimPrefix(kindNames[d.Kind], "EdTech "), sub: d.name(), submit: "Submit", above: above, about: d,
		in: []in{{name: "note", label: "Note to the reader", kind: "textarea", long: 1000}}}, nil
}

func saveSubmit(c *call, f *sheet) (desk.Answer, error) {
	d := f.about.(document)
	first := stages[d.Kind][0]
	var figures []byte
	if d.Kind == reportKind {
		var err error
		if figures, err = c.s.freeze(c, d, c.Today()); err != nil {
			return desk.Answer{}, err
		}
	}
	if _, err := c.Exec(`UPDATE edtech.document SET status = $2, submitted_by = $3, submitted_at = $4, waiting_since = $4, reminded_at = NULL, updated_at = $4, figures = COALESCE($5, figures) WHERE id = $1::uuid`,
		d.ID, first, c.Person.UserID, c.Now, figures); err != nil {
		return desk.Answer{}, err
	}
	if err := c.decide("document", d.ID, d.Status, "submitted", c.text("note")); err != nil {
		return desk.Answer{}, err
	}
	message, err := c.passes(d, first, c.text("note"))
	if err != nil {
		return desk.Answer{}, err
	}
	return done("Submitted. "+message, d.page()), c.Audit("edtech.document_submitted", "EdTechDocument", d.ID, map[string]any{"kind": d.Kind, "version": d.Version, "to": first})
}

// passes tells the next office, and says whose answer is awaited.
func (c *call) passes(d document, stage, note string) (string, error) {
	who, err := c.who.holders(c, office{stage, d.Country}, d.Region)
	if err != nil {
		return "", err
	}
	body := d.name() + " waits for your answer."
	if note != "" {
		body += " " + note
	}
	c.says("document", d.ID, upperFirst(kindNames[d.Kind])+" to approve", body, "high", who...)
	if len(who) == 0 {
		return "Nobody holds the office of " + stageNames[stage] + " yet, so it waits until an administrator appoints someone.", nil
	}
	return "It is with the " + stageNames[stage] + ".", nil
}

func upperFirst(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func answerForm(approve bool) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		d, err := c.theDocument(func(d document) bool { return c.who.sees(d) })
		if err != nil {
			return nil, err
		}
		if !c.who.answers(d) {
			return nil, desk.Refuse("This does not wait for your answer.")
		}
		f := &sheet{title: "Return for correction", sub: d.name(), submit: "Return", about: d, in: []in{{name: "note", label: "What has to change", kind: "textarea", must: true, long: 2000}},
			above: []*desk.Item{desk.Line("It goes back to whoever wrote it with your words. The next version of it comes through every office again.")}}
		if approve {
			f.title, f.submit, f.in[0] = "Approve", "Approve", in{name: "note", label: "Note", kind: "textarea", long: 2000}
			f.above = []*desk.Item{desk.Line("It is then approved and locked. What was in force before is replaced.")}
			if next := after(d); next != "" {
				f.above = []*desk.Item{desk.Line("It then goes to the " + stageNames[next] + ".")}
			}
			if d.Kind == reportKind {
				f.title, f.submit = "Accept report", "Accept"
				f.above = nil
			}
		}
		return f, nil
	}
}

// after is the office after the one that has the document now.
func after(d document) string {
	list := stages[d.Kind]
	if i := slices.Index(list, d.Status); i >= 0 && i+1 < len(list) {
		return list[i+1]
	}
	return ""
}

func saveAnswer(approve bool) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		d := f.about.(document)
		note := c.text("note")
		if err := c.Settle("edtech.document", "edtech_document", orgstructure.ShortID(d.ID)); err != nil {
			return desk.Answer{}, err
		}
		if !approve {
			if _, err := c.Exec(`UPDATE edtech.document SET status = 'returned', waiting_since = NULL, updated_at = $2 WHERE id = $1::uuid`, d.ID, c.Now); err != nil {
				return desk.Answer{}, err
			}
			if err := c.decide("document", d.ID, d.Status, "returned", note); err != nil {
				return desk.Answer{}, err
			}
			c.says("document", d.ID, upperFirst(kindNames[d.Kind])+" returned", d.name()+": "+note, "high", d.Submitter, d.Author)
			return done("Returned with your reason.", d.page()), c.Audit("edtech.document_returned", "EdTechDocument", d.ID, map[string]any{"kind": d.Kind, "stage": d.Status, "reason": note})
		}
		if err := c.decide("document", d.ID, d.Status, "approved", note); err != nil {
			return desk.Answer{}, err
		}
		next := after(d)
		if next != "" {
			if _, err := c.Exec(`UPDATE edtech.document SET status = $2, waiting_since = $3, reminded_at = NULL, updated_at = $3 WHERE id = $1::uuid`, d.ID, next, c.Now); err != nil {
				return desk.Answer{}, err
			}
			message, err := c.passes(d, next, "")
			if err != nil {
				return desk.Answer{}, err
			}
			c.says("document", d.ID, upperFirst(kindNames[d.Kind])+" moved on", d.name()+" was approved by the "+stageNames[d.Status]+". "+message, "normal", d.Submitter)
			return done("Approved. "+message, d.page()), c.Audit("edtech.document_passed", "EdTechDocument", d.ID, map[string]any{"kind": d.Kind, "stage": d.Status, "to": next})
		}
		if _, err := c.Exec(`UPDATE edtech.document o SET status = 'replaced', updated_at = $2 FROM edtech.document n WHERE n.id = $1::uuid AND o.id <> n.id AND o.status = 'approved' AND o.kind = n.kind AND o.region_id = n.region_id
  AND o.country_id IS NOT DISTINCT FROM n.country_id AND o.fy = n.fy AND o.period = n.period AND o.period_start IS NOT DISTINCT FROM n.period_start`, d.ID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`UPDATE edtech.document SET status = 'approved', waiting_since = NULL, settled_at = $2, updated_at = $2 WHERE id = $1::uuid`, d.ID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		to := []string{d.Submitter}
		if d.Kind == planKind {
			for _, o := range []office{{officeLead, ""}, {roleCD, d.Country}, {roleIA, d.Country}} {
				more, err := c.who.holders(c, o, d.Region)
				if err != nil {
					return desk.Answer{}, err
				}
				to = append(to, more...)
			}
		}
		word := "approved"
		if d.Kind == reportKind {
			word = "accepted"
		}
		c.says("document", d.ID, upperFirst(kindNames[d.Kind])+" "+word, d.name()+" is "+word+".", "normal", to...)
		return done(upperFirst(word)+".", d.page()), c.Audit("edtech.document_approved", "EdTechDocument", d.ID, map[string]any{"kind": d.Kind, "version": d.Version})
	}
}

func reviseForm(c *call) (*sheet, error) {
	d, err := c.theDocument(func(d document) bool { return c.who.writes(d) })
	if err != nil {
		return nil, err
	}
	if d.Status != "approved" || d.Kind == reportKind {
		return nil, desk.Refuse("A new version starts from the approved one.")
	}
	if err := c.none(d); err != nil {
		return nil, err
	}
	return &sheet{title: "Start a new version", sub: d.name(), submit: "Start version " + strconv.Itoa(d.Version+1), about: d,
		above: []*desk.Item{desk.Line("It starts as a copy. " + d.name() + " stays in force until the new version is approved.")},
		in:    []in{{name: "note", label: "What will change", kind: "textarea", must: true, long: 1000}}}, nil
}

// none refuses a second open version.
func (c *call) none(d document) error {
	list, err := readDocuments(c, c.Q, `d.kind = $1 AND d.region_id = $2::uuid AND d.country_id::text IS NOT DISTINCT FROM NULLIF($3, '') AND d.fy = $4 AND d.period = $5 AND d.period_start IS NOT DISTINCT FROM $6 AND d.status IN ('draft', 'returned', 'lead', 'rvp', 'coo')`,
		d.Kind, d.Region, d.Country, d.FY, d.Period, d.From)
	if err != nil {
		return err
	}
	if len(list) > 0 {
		state, _ := list[0].state()
		return desk.Refuse("%s is already open: %s. Finish it first.", list[0].name(), lower1(state))
	}
	return nil
}

func saveRevision(c *call, f *sheet) (desk.Answer, error) {
	d := f.about.(document)
	made, err := c.makeDocument(d, d.Parts)
	if err != nil {
		return desk.Answer{}, err
	}
	if d.Kind == planKind {
		if _, err := c.Exec(`INSERT INTO edtech.plan_line (document_id, priority, work, what, school_type, quarter, schools, target, budget, currency, created_by, created_at)
 SELECT $2::uuid, priority, work, what, school_type, quarter, schools, target, budget, currency, $3, $4 FROM edtech.plan_line WHERE document_id = $1::uuid AND removed_at IS NULL`, d.ID, made, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("New version started.", Root+"/documents/"+made), c.decide("document", made, "draft", "started", c.text("note"))
}

// makeDocument writes the next version of a document, as a draft.
func (c *call) makeDocument(d document, text map[string]string) (string, error) {
	if err := c.none(d); err != nil {
		return "", err
	}
	if text == nil {
		text = map[string]string{}
	}
	raw, err := json.Marshal(text)
	if err != nil {
		return "", err
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.document (kind, region_id, country_id, fy, version, title, period, period_start, period_end, due_on, parts, created_by, created_at, updated_at)
 SELECT $1::varchar, $2::uuid, NULLIF($3, '')::uuid, $4::varchar, 1 + COALESCE((SELECT max(o.version) FROM edtech.document o WHERE o.kind = $1 AND o.region_id = $2::uuid AND o.country_id::text IS NOT DISTINCT FROM NULLIF($3, '') AND o.fy = $4 AND o.period = $6 AND o.period_start IS NOT DISTINCT FROM $7::date), 0),
  $5, $6::varchar, $7::date, $8, $9, $10, $11, $12, $12 RETURNING id::text`,
		[]any{d.Kind, d.Region, d.Country, d.FY, d.Title, d.Period, d.From, d.To, d.Due, raw, c.Person.UserID, c.Now}, &id); err != nil {
		return "", err
	}
	return id, c.Audit("edtech.document_started", "EdTechDocument", id, map[string]any{"kind": d.Kind, "title": d.Title, "fy": d.FY})
}

// Strategy.

// itsRegion is the region a form is for, among those the person leads.
func (c *call) itsRegion() (orgstructure.Region, error) {
	list := c.who.leading()
	want := c.Query.Get("region")
	for _, r := range list {
		if want == "" || r.ID == want {
			return r, nil
		}
	}
	return orgstructure.Region{}, closed()
}

func newStrategy(c *call) (*sheet, error) {
	r, err := c.itsRegion()
	if err != nil {
		return nil, err
	}
	d := document{Kind: strategyKind, Region: r.ID, FY: c.year(), Title: r.Name + " EdTech strategy FY" + c.year()}
	if err := c.none(d); err != nil {
		return nil, err
	}
	return &sheet{title: "Start the EdTech strategy", sub: d.Title, submit: "Start draft", about: d, above: []*desk.Item{desk.Line("Eight parts. Write what you have now and finish the rest later.")}, in: writing(d)}, nil
}

func saveStrategy(c *call, f *sheet) (desk.Answer, error) {
	d := f.about.(document)
	text := map[string]string{}
	for _, p := range parts[d.Kind] {
		text[p.key] = c.text(p.key)
	}
	id, err := c.makeDocument(d, text)
	return done("Draft started.", Root+"/documents/"+id), err
}

// The page of one document.

type decision struct {
	Stage, Decision, Note, By string
	At                        time.Time
}

func (v *view) decisions(kind, id string) ([]decision, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT x.stage, x.decision, x.note, COALESCE(u.name, ''), x.at FROM edtech.decision x LEFT JOIN "user" u ON u.id = x.by_user_id WHERE x.subject_kind = $1 AND x.subject_id::text = $2 ORDER BY x.at DESC, x.id`, kind, id)
	if err != nil {
		return nil, fail("reading the decisions", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[decision])
}

var decisionTones = map[string]string{"approved": "success", "returned": "danger", "submitted": "info", "withdrawn": "danger", "confirmed": "success"}

func history(list []decision) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, d := range list {
		at := d.At
		rows = append(rows, regional.RowOf(regional.Badge(upperFirst(strings.ReplaceAll(d.Decision, "_", " ")), decisionTones[d.Decision]), regional.Cell(d.By), regional.Cell(regional.When(&at)), regional.Cell(regional.OrNone(d.Note))))
	}
	return regional.Table("History", "Nothing yet.", []*screensv1.PageColumn{regional.Col("What"), regional.Col("Who"), regional.Col("When"), regional.Col("Note")}, rows)
}

func (v *view) document(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) != 1 {
		return nil, pagegate.ErrNotAvailable
	}
	list, err := readDocuments(v.ctx, v.s.db, `d.id::text = $1`, orgstructure.LongID(args[0]))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !v.sees(list[0]) {
		return nil, pagegate.ErrNotAvailable
	}
	d := list[0]
	v.fy = d.FY
	state, tone := d.state()
	h := &screensv1.PageHeader{Title: d.Title, Description: "Version " + strconv.Itoa(d.Version) + ". " + state + "."}
	if r, ok := v.Structure.Region(d.Region); ok {
		h.Eyebrow = r.Name
	}
	if v.writes(d) && d.open() {
		h.Actions = append(h.Actions, desk.Button("Write", d.page()+"/write", false))
		if d.Kind == planKind {
			h.Actions = append(h.Actions, desk.Button("Add planned work", d.page()+"/lines/new", false))
		}
		h.Actions = append(h.Actions, desk.Button("Submit", d.page()+"/submit", true))
	}
	if v.writes(d) && d.Status == "approved" && d.Kind != reportKind {
		h.Actions = append(h.Actions, desk.Button("Start a new version", d.page()+"/revise", false))
	}
	if v.answers(d) {
		label := "Approve"
		if d.Kind == reportKind {
			label = "Accept"
		}
		h.Actions = append(h.Actions, desk.Button("Return", d.page()+"/return", false), desk.Button(label, d.page()+"/approve", true))
	}
	h.Actions = append(h.Actions, &screensv1.PageAction{Key: "print", Label: "Print", Enabled: true})
	decided, err := v.decisions("document", d.ID)
	if err != nil {
		return nil, err
	}
	names, err := v.names(d.Author, d.Submitter)
	if err != nil {
		return nil, err
	}
	about := []string{"State", state, "Written by", names[d.Author]}
	if d.Submitted != nil {
		about = append(about, "Submitted", regional.When(d.Submitted)+" by "+names[d.Submitter])
	}
	if d.waits() && d.Waiting != nil {
		about = append(about, "Waiting since", regional.When(d.Waiting))
	}
	if d.Settled != nil {
		about = append(about, "In force since", regional.When(d.Settled))
	}
	top := []*screensv1.PagePanelItem{facts(about...)}
	if d.Status == "returned" && len(decided) > 0 {
		for _, x := range decided {
			if x.Decision == "returned" {
				w := words("Returned by " + x.By + ": " + x.Note)
				w.Tone = tone
				top = append(top, w)
				break
			}
		}
	}
	blocks := []*screensv1.PageBlock{panel("", "", top...)}
	switch d.Kind {
	case planKind:
		more, err := v.planBlocks(d)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, more...)
	case reportKind:
		raw := d.Figures
		if d.open() {
			// What a report not yet submitted would hold today.
			if raw, err = v.s.freeze(v.ctx, d, v.today); err != nil {
				return nil, err
			}
		}
		more, err := thaw(raw)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, more...)
	}
	text := []*screensv1.PagePanelItem{}
	for _, p := range parts[d.Kind] {
		if w := strings.TrimSpace(d.Parts[p.key]); w != "" {
			text = append(text, heading(p.label), words(w))
		} else if d.open() && p.must {
			text = append(text, heading(p.label), words("Not written yet."))
		}
	}
	blocks = append(blocks, panel("What it says", "", text...))
	versions, err := v.versions(d)
	if err != nil {
		return nil, err
	}
	return answer(h, append(blocks, versions, history(decided))...), nil
}

func (v *view) versions(d document) (*screensv1.PageBlock, error) {
	list, err := readDocuments(v.ctx, v.s.db, `d.kind = $1 AND d.region_id = $2::uuid AND d.country_id::text IS NOT DISTINCT FROM NULLIF($3, '') AND d.fy = $4 AND d.period = $5 AND d.period_start IS NOT DISTINCT FROM $6 ORDER BY d.version DESC`,
		d.Kind, d.Region, d.Country, d.FY, d.Period, d.From)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		if v.sees(x) {
			state, tone := x.state()
			rows = append(rows, regional.RowOf(regional.Link("Version "+strconv.Itoa(x.Version), x.page()), regional.Badge(state, tone), regional.Cell(regional.When(x.Submitted)), regional.Cell(regional.When(x.Settled))))
		}
	}
	if len(rows) < 2 {
		return nil, nil
	}
	return regional.Table("Versions", "", []*screensv1.PageColumn{regional.Col("Version"), regional.Col("State"), regional.Col("Submitted"), regional.Col("Approved")}, rows), nil
}

// year is the fiscal year a form is for.
func (c *call) year() string {
	y := c.Query.Get("fy")
	if n, err := strconv.Atoi(y); err == nil {
		if now, err := strconv.Atoi(fiscal(c.Today())); err == nil && n >= now-1 && n <= now+1 {
			return y
		}
	}
	return fiscal(c.Today())
}

func fiscal(day time.Time) string {
	if day.Month() >= time.October {
		return strconv.Itoa(day.Year() + 1)
	}
	return strconv.Itoa(day.Year())
}

// frozen is a report's figures as they were when it was submitted.
type frozen struct {
	Metrics [][3]string `json:"metrics"`
	Tables  []kept      `json:"tables"`
	Day     string      `json:"day"`
}

type kept struct {
	Title   string     `json:"title"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}

func thaw(raw []byte) ([]*screensv1.PageBlock, error) {
	var f frozen
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, errors.Join(errors.New("edtech: reading a report's figures"), err)
	}
	metrics := []*regional.Metric{}
	for _, m := range f.Metrics {
		metrics = append(metrics, regional.MetricOf(m[0], m[1], m[2], ""))
	}
	out := []*screensv1.PageBlock{regional.Strip(fmt.Sprintf("As it stood on %s", f.Day), metrics...)}
	for _, t := range f.Tables {
		columns, rows := []*screensv1.PageColumn{}, []*screensv1.PageRow{}
		for i, c := range t.Columns {
			if i == 0 {
				columns = append(columns, regional.Col(c))
			} else {
				columns = append(columns, regional.Num(c))
			}
		}
		for _, r := range t.Rows {
			cells := []*screensv1.PageCell{}
			for _, x := range r {
				cells = append(cells, regional.Cell(x))
			}
			rows = append(rows, regional.RowOf(cells...))
		}
		out = append(out, regional.Table(t.Title, "Nothing to show.", columns, rows))
	}
	return out, nil
}
