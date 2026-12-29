package edtech

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolevidence"
)

// What is seen in a school. The Project Coordinator records it, Impact
// Assessment confirms it, and nothing counts before that. Devices and their
// checks are the existing School Evidence records (impact_edtech_…).

const safeUse = "safe_use"

// areas are the ten a readiness assessment looks at.
var areas = []part{
	{"leadership", "School leaders support it", "", true},
	{"infrastructure", "Power, a safe room and furniture", "", true},
	{"devices", "Working devices", "", true},
	{"teachers", "Teachers' own skills", "", true},
	{"access", "Every learner gets a turn, girls and learners with disabilities too", "", true},
	{"content", "Lessons and content that fit the curriculum", "", true},
	{"classroom", "Used in lessons, not only in a computer room", "", true},
	{safeUse, "Safe and wise use", "Rules learners know, adults present, filtered content.", true},
	{"financing", "The school can pay for running it", "", true},
	{"maintenance", "Someone looks after it", "", true},
}

var marks = desk.Choices{{"0", "Not ready"}, {"1", "Partly ready"}, {"2", "Ready"}}

var markTones = map[int]string{0: "danger", 1: "warning", 2: "success"}

type school struct {
	ID, Code, Name, Type, District, Country, CountryName string
	Learners                                             int
	Closed                                               bool
}

// schoolSQL reads schools with the country each is in (regional.placed).
const schoolSQL = `SELECT s.id, s.school_id, s.name, COALESCE(s.school_type, ''), COALESCE(d.name, ''), COALESCE(c.id::text, ''), COALESCE(c.name, ''), COALESCE(s.enrollment, 0), COALESCE(s.operational_status, '') = 'closed' OR s.closed_at IS NOT NULL
 FROM school s LEFT JOIN district d ON d.id = s.district_id
 LEFT JOIN country_registry.school_country sc ON sc.school_id = s.id AND sc.effective_from <= current_date AND (sc.effective_until IS NULL OR sc.effective_until > current_date)
 LEFT JOIN region r ON r.id = s.region_id LEFT JOIN country_registry.country_alias ra ON ra.alias = r.country
 LEFT JOIN staff_profile h ON h.id = s.account_owner_id AND h.deleted_at IS NULL LEFT JOIN country_registry.country_alias ha ON ha.alias = h.country
 LEFT JOIN country_registry.country c ON c.id = COALESCE(sc.country_id, CASE WHEN s.region_id IS NOT NULL THEN ra.country_id ELSE ha.country_id END)
 WHERE s.deleted_at IS NULL AND `

func readSchool(ctx context.Context, q orgstructure.Querier, id string) (school, bool, error) {
	rows, err := q.Query(ctx, schoolSQL+`s.id = $1`, id)
	if err != nil {
		return school{}, false, fail("reading the school", err)
	}
	s, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[school])
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false, nil
	}
	if err != nil {
		return s, false, fail("reading the school", err)
	}
	return s, true, nil
}

// visits is whether the school is among those the person's own role works
// with (the School Directory's own reach).
func (r *reader) visits(ctx context.Context, s school, now time.Time) (bool, error) {
	if s.Country == "" || r.home.ID != s.Country || r.p.InActingAppointment {
		return false, nil
	}
	scope, err := schooldirectory.ResolveScope(ctx, r.q, r.p, now)
	if err != nil {
		return false, err
	}
	if scope.SummaryOnly {
		return false, nil
	}
	args := []any{}
	where := schooldirectory.AnalyticsReach(scope, &args)
	args = append(args, s.ID)
	var in bool
	err = r.q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM school s WHERE `+where+fmt.Sprintf(` AND s.id = $%d)`, len(args)), args...).Scan(&in)
	return in, err
}

func schoolPage(id string) string { return Root + "/schools/" + id }

const key = `([0-9a-zA-Z_-]{4,36})`

func schoolForms() []act {
	at := `/schools/` + key
	out := []act{
		{at + "/assess", assessForm, saveAssessment},
		{at + "/equip", equipForm, saveEquipment},
		{at + "/observe", observeForm, saveObservation},
		{at + "/fault", faultForm, saveFault},
		{"/equipment/" + key + "/check", checkForm, saveCheck},
		{"/readiness/" + key + "/correct", correctForm("readiness"), saveCorrection("readiness")},
		{"/observations/" + key + "/correct", correctForm("observations"), saveCorrection("observations")},
		{"/equipment/" + key + "/correct", correctForm("equipment"), saveCorrection("equipment")},
		{"/checks/" + key + "/correct", correctForm("checks"), saveCorrection("checks")},
		{"/projects/" + key + "/correct", correctForm("projects"), saveCorrection("projects")},
		{"/faults/" + key + "/vendor", faultVendor, saveFaultVendor},
		{"/faults/" + key + "/fixed", faultFixed, saveFaultFixed},
		{"/faults/" + key + "/close", faultClose, saveFaultClose(true)},
		{"/faults/" + key + "/reopen", faultReopen, saveFaultClose(false)},
		{"/suggestions/" + `([a-z_]+:[0-9a-zA-Z_:-]+)` + "/plan", suggestionForm("scheduled"), saveSuggestion("scheduled")},
		{"/suggestions/" + `([a-z_]+:[0-9a-zA-Z_:-]+)` + "/pass", suggestionForm("passed_on"), saveSuggestion("passed_on")},
		{"/suggestions/" + `([a-z_]+:[0-9a-zA-Z_:-]+)` + "/dismiss", suggestionForm("dismissed"), saveSuggestion("dismissed")},
	}
	for _, k := range recordKinds {
		out = append(out, act{"/" + k + "/" + key + "/confirm", decideForm(k, true), saveDecision(k, true)}, act{"/" + k + "/" + key + "/return", decideForm(k, false), saveDecision(k, false)})
	}
	return out
}

// recordKinds are what a coordinator records and Impact Assessment confirms.
var recordKinds = []string{"readiness", "observations", "equipment", "checks", "projects", "online"}

var recordNames = map[string]string{"readiness": "Readiness assessment", "observations": "Lesson observation", "equipment": "Equipment", "checks": "Equipment check", "projects": "Student project", "online": "Online learning"}

// record is any of them, alike.
type record struct {
	Kind, ID, School, SchoolName, SchoolCode, Country, Recorder, Status string
	Day, At                                                             time.Time
	Says, Reason                                                        string
}

// recordsSQL is all of them as one list, filtered by where on x. A month of
// online learning is among them once it is with Impact Assessment.
var recordsSQL = `SELECT x.kind, x.id, x.school, s.name, s.school_id, x.country, x.recorder, x.status, x.day, x.at, x.says, x.reason FROM (
 SELECT 'readiness' AS kind, r.id::text AS id, r.school_id AS school, r.country_id::text AS country, r.recorded_by AS recorder, r.status::text AS status, r.assessed_on AS day, r.recorded_at AS at,
   (SELECT count(*) FILTER (WHERE a.value::int = 2) FROM jsonb_each_text(r.areas) a)::text || ' of 10 areas ready' AS says, r.return_reason AS reason FROM edtech.readiness r
 UNION ALL SELECT 'observations', o.id::text, o.school_id, o.country_id::text, o.recorded_by, o.status, o.observed_on, o.recorded_at, o.applying || ' of ' || o.observed || ' teachers applying what they learned', o.return_reason FROM edtech.observation o
 UNION ALL SELECT 'projects', l.id::text, l.school_id, l.country_id::text, l.recorded_by, l.status, l.seen_on, l.recorded_at, l.title || ', ' || l.stage, l.return_reason FROM edtech.project_look l
 UNION ALL SELECT 'online', w.id::text, w.school_id, g.country_id::text, w.entered_by, w.status, (w.month + interval '1 month' - interval '1 day')::date, w.entered_at, CASE WHEN w.used THEN 'In use, enrollment ' || w.learners ELSE 'Not in use' END, w.return_reason FROM edtech.online_use w JOIN edtech.program g ON g.project_id = w.project_id WHERE w.status <> 'entered'
 UNION ALL SELECT 'equipment', d.id, d.school_id, al.country_id::text, d.recorded_by_user_id, d.verification_status, d.deployed_on, d.created_at, ` + countSQL("d.quantity", "d.asset_type") + `, d.return_reason
   FROM impact_edtech_deployment d JOIN country_registry.country_alias al ON al.alias = d.country WHERE d.deleted_at IS NULL
 UNION ALL SELECT 'checks', k.id, k.school_id, al.country_id::text, k.recorded_by_user_id, k.verification_status, k.checked_on, k.created_at, k.units_functional || ' working, ' || COALESCE(k.weekly_use_hours, 0) || ' hours of use a week', k.return_reason
   FROM impact_edtech_check k JOIN country_registry.country_alias al ON al.alias = k.country WHERE k.deleted_at IS NULL) x JOIN school s ON s.id = x.school WHERE `

// kindOne is one of a kind, for a record of a single thing.
func kindOne(kind string) string {
	if kind == "computer_lab" {
		return "computer laboratory"
	}
	return strings.TrimSuffix(lower1(assets.Label(kind)), "s")
}

// itemsOf is a number of a kind, as a person says it.
func itemsOf(n int, kind string) string {
	if n == 1 {
		return "1 " + kindOne(kind)
	}
	return strconv.Itoa(n) + " " + lower1(assets.Label(kind))
}

// countSQL is the same, in SQL.
func countSQL(number, column string) string {
	out := "CASE WHEN " + number + " = 1 THEN CASE " + column
	for _, k := range assets {
		out += " WHEN '" + k[0] + "' THEN '1 " + kindOne(k[0]) + "'"
	}
	return "(" + out + " ELSE '1 ' || " + column + " END ELSE " + number + " || ' ' || " + kindSQL(column) + " END)"
}

// kindSQL is a kind of equipment by its name. The names are the
// application's own, never a person's words.
func kindSQL(column string) string {
	out := "CASE " + column
	for _, k := range assets {
		out += " WHEN '" + k[0] + "' THEN '" + lower1(k[1]) + "'"
	}
	return out + " ELSE " + column + " END"
}

func readRecords(ctx context.Context, q orgstructure.Querier, where string, args ...any) ([]record, error) {
	rows, err := q.Query(ctx, recordsSQL+where, args...)
	if err != nil {
		return nil, fail("reading the school records", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[record])
	if err != nil {
		return nil, fail("reading the school records", err)
	}
	return list, nil
}

func (r record) state() (string, string) {
	switch r.Status {
	case "confirmed":
		return "Confirmed", "success"
	case "returned":
		return "Returned", "danger"
	}
	return "Waiting for confirmation", "info"
}

// recordable is the school a form records about.
func (c *call) recordable(id string) (school, error) {
	s, found, err := readSchool(c, c.Q, id)
	if err != nil {
		return s, err
	}
	if !found || !c.who.plans(s.Country) {
		return s, closed()
	}
	if s.Closed {
		return s, desk.Refuse("%s is closed. Nothing more is recorded about it.", s.Name)
	}
	return s, nil
}

const confirmLine = "Impact Assessment confirms it before it counts."

// Readiness.

type assessment struct{ of school }

func assessFields(last map[string]int, note, maintainer, plan string, on time.Time, fixed bool) []in {
	out := []in{{name: "on", label: "Assessed on", kind: "date", value: on.Format(time.DateOnly), must: true, past: true}}
	if fixed {
		out = nil
	}
	for _, a := range areas {
		v := ""
		if n, ok := last[a.key]; ok {
			v = strconv.Itoa(n)
		}
		out = append(out, in{name: a.key, label: a.label, help: a.help, kind: "select", value: v, must: true, pick: marks, blank: "Choose"})
	}
	return append(out,
		in{name: "maintainer", label: "Who looks after the equipment", value: maintainer, long: 160, help: "A role, such as the ICT teacher. Leave empty when nobody does."},
		in{name: "maintenance_plan", label: "How it is maintained and paid for", kind: "textarea", value: plan, long: 2000},
		in{name: "note", label: "What you saw", kind: "textarea", value: note, must: true, long: 4000, help: "Do not name learners. A child protection concern goes to the safeguarding contact, not here."},
		in{name: "photo", label: "Photo or document", kind: "file", help: "Optional. Do not show a child without the guardian's written consent."})
}

func assessForm(c *call) (*sheet, error) {
	s, err := c.recordable(c.Args[0])
	if err != nil {
		return nil, err
	}
	var raw []byte
	var maintainer, plan string
	if _, err := c.One(`SELECT areas, maintainer, maintenance_plan FROM edtech.readiness WHERE school_id = $1 AND status <> 'returned' ORDER BY assessed_on DESC, id LIMIT 1`, []any{s.ID}, &raw, &maintainer, &plan); err != nil {
		return nil, err
	}
	last := map[string]int{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &last); err != nil {
			return nil, err
		}
	}
	above := []*desk.Item{desk.Line(confirmLine)}
	if len(last) > 0 {
		above = append(above, desk.Line("The answers start from the last assessment. Change what is different today."))
	}
	visit, said, on, err := c.visitField(s)
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Assess readiness", sub: s.Name, submit: "Save", about: assessment{of: s}, above: above, in: append(assessFields(last, lookWords(said), maintainer, plan, on, false), visit)}, nil
}

func (c *call) assessed() ([]byte, int, error) {
	out := map[string]int{}
	for _, a := range areas {
		out[a.key] = int(c.whole(a.key))
	}
	raw, err := json.Marshal(out)
	return raw, out[safeUse], err
}

func saveAssessment(c *call, f *sheet) (desk.Answer, error) {
	s := f.about.(assessment).of
	raw, safe, err := c.assessed()
	if err != nil {
		return desk.Answer{}, err
	}
	photo, _, err := c.keep("photo")
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	made, err := c.One(`INSERT INTO edtech.readiness (school_id, country_id, assessed_on, areas, safe_use, maintainer, maintenance_plan, note, photo, recorded_by, recorded_at, activity_id) VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) ON CONFLICT (school_id, assessed_on) DO NOTHING RETURNING id::text`,
		[]any{s.ID, s.Country, c.day("on"), raw, safe, c.text("maintainer"), c.text("maintenance_plan"), c.text("note"), photo, c.Person.UserID, c.Now, c.text("visit")}, &id)
	if err != nil {
		return desk.Answer{}, err
	}
	if !made {
		return desk.Answer{}, desk.Refuse("This school already has an assessment from that day. Correct that one instead.")
	}
	return c.recorded("readiness", id, s, "assessed")
}

// recorded tells Impact Assessment and answers.
func (c *call) recorded(kind, id string, s school, verb string) (desk.Answer, error) {
	at, _ := c.who.placeOf(s.Country)
	if err := c.tell(office{roleIA, s.Country}, at.Region.ID, "workspace", s.ID, recordNames[kind]+" to confirm", s.Name+".", "normal"); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved. Impact Assessment has been asked to confirm it.", schoolPage(s.ID)), c.Audit("edtech."+kind+"_"+verb, recordNames[kind], id, map[string]any{"school": s.ID})
}

// Equipment.

var fundings = desk.Choices(schoolevidence.FundingChoices())

var assets = desk.Choices(schoolevidence.AssetChoices())

// enrolled is what stands for the learners of a record: the school's
// enrollment, never a number somebody counted.
func (s school) enrolled() *int {
	if s.Learners == 0 {
		return nil
	}
	return &s.Learners
}

type equipment struct {
	of                                school
	ID, Asset, Funding, Project, Note string
	Loan                              string
	Quantity                          int64
	On                                time.Time
	Teachers                          *int64
	Reference, Status, Recorder       string
}

func (c *call) equipFields(e equipment) ([]in, error) {
	projects, err := c.Pairs(`SELECT j.id, j.name FROM project j WHERE j.deleted_at IS NULL AND (j.id = $1 OR j.status NOT IN ('closed', 'cancelled', 'archived')) ORDER BY j.name, j.id`, e.Project)
	if err != nil {
		return nil, err
	}
	loans, err := c.Pairs(`SELECT l.id, m.name || ', ' || u.label || ', paid out ' || to_char(l.disbursement_date, 'DD Mon YYYY') FROM bt_mfi_loan l JOIN bt_loan_purpose u ON u.id = l.purpose_id AND u.is_edtech JOIN bt_mfi_organization m ON m.id = l.mfi_id WHERE l.school_id = $1 AND l.deleted_at IS NULL AND (l.id = $2 OR `+isPaid+`) ORDER BY l.disbursement_date DESC, l.id`, e.of.ID, e.Loan)
	if err != nil {
		return nil, err
	}
	out := []in{
		{name: "asset", label: "Technology", kind: "select", value: e.Asset, must: true, pick: assets, blank: "Choose"},
		{name: "quantity", label: "How many", kind: "number", value: number(e.Quantity), must: true, least: 1, most: 100000},
		{name: "on", label: "Delivered on", kind: "date", value: e.On.Format(time.DateOnly), must: true, past: true},
		{name: "funding", label: "Paid by", kind: "select", value: e.Funding, must: true, pick: fundings, blank: "Choose"},
		{name: "project", label: "Special project", kind: "select", value: e.Project, pick: projects, blank: "None", help: "Needed when a special project paid."},
		{name: "teachers", label: "Teachers trained on it", kind: "number", value: onFile(e.Teachers), most: 100000},
		{name: "reference", label: "Delivery note or serial numbers", value: e.Reference, long: 512, must: true},
		{name: "note", label: "Notes", kind: "textarea", value: e.Note, long: 4000},
	}
	if len(loans) > 0 {
		out = slices.Insert(out, 4, in{name: "loan", label: "The loan", kind: "select", value: e.Loan, pick: loans, blank: "None of these", help: "Choose it when a school loan paid. What the lender has reported already is not recorded again."})
	}
	return out, nil
}

func equipForm(c *call) (*sheet, error) {
	s, err := c.recordable(c.Args[0])
	if err != nil {
		return nil, err
	}
	fields, err := c.equipFields(equipment{of: s, On: c.Today()})
	return &sheet{title: "Record equipment", sub: s.Name, submit: "Save", about: equipment{of: s}, above: []*desk.Item{desk.Line(confirmLine)}, in: fields}, err
}

func (c *call) equipped() error {
	if c.text("funding") == "project" && c.text("project") == "" {
		return desk.Refuse("Choose the special project that paid.")
	}
	if c.text("funding") != "loan" && c.text("loan") != "" {
		return desk.Refuse("You chose a loan and said that something else paid. Correct one of the two.")
	}
	return nil
}

func saveEquipment(c *call, f *sheet) (desk.Answer, error) {
	s := f.about.(equipment).of
	id, err := c.equip(s, c.text("project"))
	if err != nil {
		return desk.Answer{}, err
	}
	return c.recorded("equipment", id, s, "recorded")
}

// equip writes a School Evidence record of delivered equipment, waiting for
// confirmation as every such record does.
func (c *call) equip(s school, project string) (string, error) {
	if err := c.equipped(); err != nil {
		return "", err
	}
	return c.keepEquipment(s, delivered{Kind: c.text("asset"), N: c.whole("quantity"), On: *c.day("on"), Funding: c.text("funding"), Loan: c.text("loan"), Project: project, Reference: c.text("reference"), Note: c.text("note"), Teachers: c.maybe("teachers")})
}

// delivered is one kind of equipment that reached a school.
type delivered struct {
	Kind                                    string
	N                                       int64
	On                                      time.Time
	Funding, Loan, Project, Reference, Note string
	Teachers                                *int64
}

func (c *call) keepEquipment(s school, d delivered) (string, error) {
	id := cuid.New()
	_, err := c.Exec(`INSERT INTO impact_edtech_deployment (id, created_at, updated_at, source, environment, deleted_at, country, fy, evidence_reference, notes, recorded_by_user_id, verification_status, verified_by_user_id, verified_at, return_reason,
 school_id, source_activity_id, asset_type, quantity, deployed_on, funding, project_id, teachers_trained, learners_with_access, loan_id) VALUES ($1, $2, $2, 'manual_upload', 'production', NULL, $3, $4, $5, $6, $7, 'pending', NULL, NULL, '', $8, NULL, $9, $10, $11, $12, NULLIF($13, ''), $14, $15, NULLIF($16, ''))`,
		id, c.Now, s.CountryName, fiscal(d.On), d.Reference, d.Note, c.Person.UserID, s.ID, d.Kind, d.N, d.On, d.Funding, d.Project, d.Teachers, s.enrolled(), d.Loan)
	return id, err
}

func (c *call) theEquipment(id string) (equipment, error) {
	var e equipment
	var schoolID string
	found, err := c.One(`SELECT d.id, d.school_id, d.asset_type, d.funding, COALESCE(d.project_id, ''), d.notes, d.quantity, d.deployed_on, d.teachers_trained, d.evidence_reference, d.verification_status, d.recorded_by_user_id, COALESCE(d.loan_id, '')
 FROM impact_edtech_deployment d WHERE d.id = $1 AND d.deleted_at IS NULL`+c.lock("d"), []any{id}, &e.ID, &schoolID, &e.Asset, &e.Funding, &e.Project, &e.Note, &e.Quantity, &e.On, &e.Teachers, &e.Reference, &e.Status, &e.Recorder, &e.Loan)
	if err != nil {
		return e, err
	}
	if !found {
		return e, closed()
	}
	e.of, err = c.recordable(schoolID)
	return e, err
}

func (e equipment) says() string {
	return itemsOf(int(e.Quantity), e.Asset)
}

// Checks.

type check struct {
	kit             equipment
	ID              string
	On              time.Time
	Working         int64
	Teachers, Hours *int64
	Issues          string
	HoursText       string
}

func checkFields(k check) []in {
	return []in{
		{name: "on", label: "Checked on", kind: "date", value: k.On.Format(time.DateOnly), must: true, past: true},
		{name: "working", label: "Working, of " + strconv.FormatInt(k.kit.Quantity, 10), kind: "number", value: k.working(), must: true, most: float64(k.kit.Quantity)},
		{name: "teachers", label: "Teachers using it", kind: "number", value: onFile(k.Teachers), must: true, most: 100000},
		{name: "hours", label: "Hours of use in a normal week", kind: "number", value: k.HoursText, must: true, most: 168, long: -1, help: "From the timetable or the log, not a guess. Regular use is " + strconv.Itoa(regional.InUseHours) + " hours or more."},
		{name: "issues", label: "Problems found", kind: "textarea", value: k.Issues, long: 4000},
		{name: "reference", label: "What it rests on", value: "", long: 512, help: "The log, timetable or list you looked at."},
	}
}

func (k check) working() string {
	if k.ID == "" {
		return ""
	}
	return strconv.FormatInt(k.Working, 10)
}

func checkForm(c *call) (*sheet, error) {
	e, err := c.theEquipment(c.Args[0])
	if err != nil {
		return nil, err
	}
	if e.Status != "confirmed" {
		return nil, desk.Refuse("Equipment is checked once it is confirmed.")
	}
	return &sheet{title: "Check equipment", sub: e.of.Name + ", " + e.says(), submit: "Save", about: check{kit: e}, above: []*desk.Item{desk.Line(confirmLine)}, in: checkFields(check{kit: e, On: c.Today()})}, nil
}

func (c *call) checked(e equipment) error {
	if c.day("on").Before(e.On) {
		return desk.Refuse("The equipment was delivered on %s. A check comes after.", dayWords(e.On))
	}
	return nil
}

func (c *call) hours() *string {
	if c.sent["hours"] == "" {
		return nil
	}
	n, _ := strconv.ParseFloat(c.sent["hours"], 64)
	v := strconv.FormatFloat(n, 'f', 1, 64)
	return &v
}

func saveCheck(c *call, f *sheet) (desk.Answer, error) {
	e := f.about.(check).kit
	if err := c.checked(e); err != nil {
		return desk.Answer{}, err
	}
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO impact_edtech_check (id, created_at, updated_at, source, environment, deleted_at, country, fy, evidence_reference, notes, recorded_by_user_id, verification_status, verified_by_user_id, verified_at, return_reason,
 school_id, source_activity_id, deployment_id, checked_on, units_functional, teachers_using, learners_using, weekly_use_hours, issues) VALUES ($1, $2, $2, 'manual_upload', 'production', NULL, $3, $4, $5, '', $6, 'pending', NULL, NULL, '', $7, NULL, $8, $9, $10, $11, $12, $13::text::numeric, $14)`,
		id, c.Now, e.of.CountryName, fiscal(*c.day("on")), c.text("reference"), c.Person.UserID, e.of.ID, e.ID, c.day("on"), c.whole("working"), c.maybe("teachers"), e.of.enrolled(), c.hours(), c.text("issues")); err != nil {
		return desk.Answer{}, err
	}
	return c.recorded("checks", id, e.of, "recorded")
}

// Observations.

type observation struct {
	of                school
	ID                string
	On                time.Time
	Round             int
	Observed, Applied int64
	Lesson, Coaching  string
	// Said is whether the numbers are a visitor's.
	Said bool
}

var rounds = desk.Choices{{"1", "First, within 90 days of training"}, {"2", "Second, about 180 days after"}}

func observeFields(o observation) []in {
	applied := ""
	if o.ID != "" || o.Said {
		applied = strconv.FormatInt(o.Applied, 10)
	}
	return []in{
		{name: "on", label: "Observed on", kind: "date", value: o.On.Format(time.DateOnly), must: true, past: true},
		{name: "round", label: "Follow-up", kind: "select", value: strconv.Itoa(o.Round), must: true, pick: rounds},
		{name: "observed", label: "Trained teachers observed", kind: "number", value: number(o.Observed), must: true, least: 1, most: 1000},
		{name: "applying", label: "Of them, applying what they learned", kind: "number", value: applied, must: true, most: 1000},
		{name: "lesson", label: "Lessons seen", value: o.Lesson, must: true, help: "Class and subject. Do not name teachers or learners."},
		{name: "coaching", label: "Coaching given, and what comes next", kind: "textarea", value: o.Coaching, long: 4000},
		{name: "photo", label: "Observation sheet", kind: "file", help: "Optional."},
	}
}

func observeForm(c *call) (*sheet, error) {
	s, err := c.recordable(c.Args[0])
	if err != nil {
		return nil, err
	}
	j, err := c.s.journey(c, s, c.Today())
	if err != nil {
		return nil, err
	}
	// A program's own training counts from its day of verification on, also
	// when it was not planned as one of the EdTech courses.
	if j.TrainedOn == nil {
		_, members, err := c.theLooks(s.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range members {
			if len(m.Looks) > 0 {
				j.TrainedOn = &m.Looks[0].Trained
			}
		}
	}
	if j.TrainedOn == nil {
		return nil, desk.Refuse("%s has no EdTech training on record. Observe teachers after they are trained.", s.Name)
	}
	visit, said, on, err := c.visitField(s)
	if err != nil {
		return nil, err
	}
	round := 1
	if j.ObservedOn != nil && j.ObservedOn.After(*j.TrainedOn) {
		round = 2
	}
	return &sheet{title: "Observe teachers", sub: s.Name + ", trained " + dayWords(*j.TrainedOn), submit: "Save", about: observation{of: s}, above: []*desk.Item{desk.Line(confirmLine)}, in: append(observeFields(observation{On: on, Round: round, Observed: saidWhole(said, askObserved), Applied: saidWhole(said, askApplying), Said: said != nil && said[askApplying] != "", Lesson: said["p_lesson"], Coaching: lookWords(said)}), visit)}, nil
}

func (c *call) observed() error {
	if c.whole("applying") > c.whole("observed") {
		return desk.Refuse("More teachers are applying it than were observed. Check the two numbers.")
	}
	return nil
}

func saveObservation(c *call, f *sheet) (desk.Answer, error) {
	s := f.about.(observation).of
	if err := c.observed(); err != nil {
		return desk.Answer{}, err
	}
	photo, _, err := c.keep("photo")
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.observation (school_id, country_id, observed_on, round, observed, applying, lesson, coaching, photo, recorded_by, recorded_at, activity_id) VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id::text`,
		[]any{s.ID, s.Country, c.day("on"), c.whole("round"), c.whole("observed"), c.whole("applying"), c.text("lesson"), c.text("coaching"), photo, c.Person.UserID, c.Now, c.text("visit")}, &id); err != nil {
		return desk.Answer{}, err
	}
	return c.recorded("observations", id, s, "recorded")
}

// journey is one school's, from the same reading as the country's.
func (s *Service) journey(ctx context.Context, of school, today time.Time) (regional.Journey, error) {
	if of.Country == "" {
		return regional.Journey{ID: of.ID}, nil
	}
	list, err := s.region.Journeys(ctx, []string{of.Country}, today)
	if err != nil {
		return regional.Journey{}, err
	}
	i := slices.IndexFunc(list, func(j regional.Journey) bool { return j.ID == of.ID })
	if i < 0 {
		return regional.Journey{ID: of.ID, Type: of.Type}, nil
	}
	return list[i], nil
}

// Corrections: only the person who recorded it, until it is confirmed.

func (c *call) theRecord(kind string) (record, error) {
	id := c.Args[0]
	if kind != "equipment" && kind != "checks" {
		id = orgstructure.LongID(id)
	}
	if c.saving {
		// Hold the row itself: the list it is read through cannot be held.
		table := map[string]string{"readiness": "edtech.readiness", "observations": "edtech.observation", "equipment": "impact_edtech_deployment", "checks": "impact_edtech_check", "projects": "edtech.project_look", "online": "edtech.online_use"}[kind]
		var held string
		if _, err := c.One(`SELECT id::text FROM `+table+` WHERE id::text = $1 FOR UPDATE`, []any{id}, &held); err != nil {
			return record{}, err
		}
	}
	list, err := readRecords(c, c.Q, `x.kind = $1 AND x.id = $2`, kind, id)
	if err != nil {
		return record{}, err
	}
	if len(list) == 0 {
		return record{}, closed()
	}
	return list[0], nil
}

type correction struct {
	record record
	of     school
	kit    equipment
}

func correctForm(kind string) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		r, err := c.theRecord(kind)
		if err != nil {
			return nil, err
		}
		if r.Recorder != c.Person.UserID {
			return nil, closed()
		}
		s, err := c.recordable(r.School)
		if err != nil {
			return nil, err
		}
		if r.Status == "confirmed" {
			return nil, desk.Refuse("A confirmed record is no longer changed. Record what is new instead.")
		}
		x := correction{record: r, of: s}
		f := &sheet{title: "Correct the record", sub: s.Name, submit: "Save and send again"}
		if r.Reason != "" {
			f.above = append(f.above, desk.Note("Returned: "+r.Reason, "warning"))
		}
		switch kind {
		case "readiness":
			var raw []byte
			var note, maintainer, plan string
			if _, err := c.One(`SELECT areas, note, maintainer, maintenance_plan FROM edtech.readiness WHERE id = $1::uuid`, []any{r.ID}, &raw, &note, &maintainer, &plan); err != nil {
				return nil, err
			}
			last := map[string]int{}
			if err := json.Unmarshal(raw, &last); err != nil {
				return nil, err
			}
			f.in = assessFields(last, note, maintainer, plan, r.Day, true)
		case "observations":
			o := observation{ID: r.ID, On: r.Day}
			if _, err := c.One(`SELECT round, observed, applying, lesson, coaching FROM edtech.observation WHERE id = $1::uuid`, []any{r.ID}, &o.Round, &o.Observed, &o.Applied, &o.Lesson, &o.Coaching); err != nil {
				return nil, err
			}
			f.in = observeFields(o)
		case "projects":
			p := seenProject{ID: r.ID, On: r.Day}
			if _, err := c.One(`SELECT title, kind, stage, note FROM edtech.project_look WHERE id = $1::uuid`, []any{r.ID}, &p.Title, &p.Kind, &p.Stage, &p.Note); err != nil {
				return nil, err
			}
			kinds, err := readKinds(c, c.Q, true)
			if err != nil {
				return nil, err
			}
			f.in = projectFields(p, kinds)
		case "equipment":
			if x.kit, err = c.theEquipment(r.ID); err != nil {
				return nil, err
			}
			if f.in, err = c.equipFields(x.kit); err != nil {
				return nil, err
			}
		case "checks":
			k := check{ID: r.ID, On: r.Day}
			var kit, reference string
			if _, err := c.One(`SELECT deployment_id, units_functional, teachers_using, COALESCE(weekly_use_hours::text, ''), issues, evidence_reference FROM impact_edtech_check WHERE id = $1`, []any{r.ID}, &kit, &k.Working, &k.Teachers, &k.HoursText, &k.Issues, &reference); err != nil {
				return nil, err
			}
			if k.kit, err = c.theEquipment(kit); err != nil {
				return nil, err
			}
			x.kit = k.kit
			f.in = checkFields(k)
			f.in[len(f.in)-1].value = reference
		}
		f.about = x
		return f, nil
	}
}

func saveCorrection(kind string) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		x := f.about.(correction)
		id := x.record.ID
		var err error
		switch kind {
		case "readiness":
			raw, safe, bad := c.assessed()
			if bad != nil {
				return desk.Answer{}, bad
			}
			photo, _, bad := c.keep("photo")
			if bad != nil {
				return desk.Answer{}, bad
			}
			_, err = c.Exec(`UPDATE edtech.readiness SET areas = $2, safe_use = $3, maintainer = $4, maintenance_plan = $5, note = $6, photo = COALESCE(NULLIF($7, ''), photo), status = 'pending', return_reason = '', decided_by = NULL, decided_at = NULL, recorded_at = $8 WHERE id = $1::uuid`,
				id, raw, safe, c.text("maintainer"), c.text("maintenance_plan"), c.text("note"), photo, c.Now)
		case "observations":
			if err := c.observed(); err != nil {
				return desk.Answer{}, err
			}
			photo, _, bad := c.keep("photo")
			if bad != nil {
				return desk.Answer{}, bad
			}
			_, err = c.Exec(`UPDATE edtech.observation SET observed_on = $2, round = $3, observed = $4, applying = $5, lesson = $6, coaching = $7, photo = COALESCE(NULLIF($8, ''), photo), status = 'pending', return_reason = '', decided_by = NULL, decided_at = NULL, recorded_at = $9 WHERE id = $1::uuid`,
				id, c.day("on"), c.whole("round"), c.whole("observed"), c.whole("applying"), c.text("lesson"), c.text("coaching"), photo, c.Now)
		case "projects":
			photo, _, bad := c.keep("photo")
			if bad != nil {
				return desk.Answer{}, bad
			}
			_, err = c.Exec(`UPDATE edtech.project_look SET seen_on = $2, title = $3, kind = $4, stage = $5, note = $6, photo = COALESCE(NULLIF($7, ''), photo), status = 'pending', return_reason = '', decided_by = NULL, decided_at = NULL, recorded_at = $8 WHERE id = $1::uuid`,
				id, c.day("on"), c.text("title"), c.text("kind"), c.text("stage"), c.text("note"), photo, c.Now)
		case "equipment":
			if err := c.equipped(); err != nil {
				return desk.Answer{}, err
			}
			_, err = c.Exec(`UPDATE impact_edtech_deployment SET asset_type = $2, quantity = $3, deployed_on = $4, funding = $5, project_id = NULLIF($6, ''), teachers_trained = $7, learners_with_access = $8, evidence_reference = $9, notes = $10, fy = $11, loan_id = NULLIF($13, ''),
 verification_status = 'pending', return_reason = '', verified_by_user_id = NULL, verified_at = NULL, updated_at = $12 WHERE id = $1`,
				id, c.text("asset"), c.whole("quantity"), c.day("on"), c.text("funding"), c.text("project"), c.maybe("teachers"), x.of.enrolled(), c.text("reference"), c.text("note"), fiscal(*c.day("on")), c.Now, c.text("loan"))
		case "checks":
			if err := c.checked(x.kit); err != nil {
				return desk.Answer{}, err
			}
			_, err = c.Exec(`UPDATE impact_edtech_check SET checked_on = $2, units_functional = $3, teachers_using = $4, learners_using = $5, weekly_use_hours = $6::text::numeric, issues = $7, evidence_reference = $8, fy = $9,
 verification_status = 'pending', return_reason = '', verified_by_user_id = NULL, verified_at = NULL, updated_at = $10 WHERE id = $1`,
				id, c.day("on"), c.whole("working"), c.maybe("teachers"), x.of.enrolled(), c.hours(), c.text("issues"), c.text("reference"), fiscal(*c.day("on")), c.Now)
		}
		if err != nil {
			return desk.Answer{}, err
		}
		return c.recorded(kind, id, x.of, "corrected")
	}
}

// Confirmation, by Impact Assessment and never by whoever recorded it.

func decideForm(kind string, confirm bool) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		r, err := c.theRecord(kind)
		if err != nil {
			return nil, err
		}
		if !c.who.confirms(r.Country, r.Recorder) {
			return nil, closed()
		}
		if r.Status != "pending" {
			return nil, desk.Refuse("This record is already %s.", r.Status)
		}
		f := &sheet{title: "Confirm", sub: r.SchoolName, submit: "Confirm", about: r, above: []*desk.Item{desk.Facts("Record", recordNames[r.Kind], "Day", dayWords(r.Day), "It says", r.Says), desk.Line("Confirm only what you have checked. It counts from then on.")},
			in: []in{{name: "note", label: "How you checked it", kind: "textarea", long: 2000}}}
		if table := map[string]string{"readiness": "readiness", "observations": "observation", "projects": "project_look"}[kind]; table != "" {
			var photo string
			if _, err := c.One(`SELECT photo FROM edtech.`+table+` WHERE id = $1::uuid`, []any{r.ID}, &photo); err != nil {
				return nil, err
			}
			if photo != "" {
				f.above = append(f.above, desk.Link("Open what was attached", Root+"/files/"+strings.TrimSuffix(table, "_look")+"/"+r.ID))
			}
		}
		if kind == "equipment" {
			more, err := c.equipmentSays(r.ID)
			if err != nil {
				return nil, err
			}
			f.above = append(f.above, more...)
		}
		if kind == "online" {
			var project string
			if _, err := c.One(`SELECT project_id FROM edtech.online_use WHERE id = $1::uuid`, []any{r.ID}, &project); err != nil {
				return nil, err
			}
			report := ""
			if _, err := c.One(`SELECT report FROM edtech.online_month WHERE project_id = $1 AND month = $2`, []any{project, monthOf(r.Day)}, &report); err != nil {
				return nil, err
			}
			if report != "" {
				f.above = append(f.above, desk.Link("Open what was attached", reportPath(project, monthOf(r.Day))))
			}
		}
		if !confirm {
			f.title, f.submit = "Return for correction", "Return"
			f.in[0].label, f.in[0].must = "What has to be corrected", true
		}
		return f, nil
	}
}

func saveDecision(kind string, confirm bool) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		r := f.about.(record)
		status, reason := "confirmed", ""
		if !confirm {
			status, reason = "returned", c.text("note")
		}
		const own = ` SET status = $2, decided_by = $3, decided_at = $4, return_reason = $5 WHERE id = $1::uuid`
		const theirs = ` SET verification_status = $2, verified_by_user_id = $3, verified_at = $4, return_reason = $5, updated_at = $4 WHERE id = $1`
		sql := map[string]string{"readiness": `UPDATE edtech.readiness` + own, "observations": `UPDATE edtech.observation` + own, "projects": `UPDATE edtech.project_look` + own, "online": `UPDATE edtech.online_use` + own,
			"equipment": `UPDATE impact_edtech_deployment` + theirs, "checks": `UPDATE impact_edtech_check` + theirs}[kind]
		if _, err := c.Exec(sql, r.ID, status, c.Person.UserID, c.Now, reason); err != nil {
			return desk.Answer{}, err
		}
		if kind == "online" {
			// A later month may take the place of one that was returned.
			var project, fy string
			if _, err := c.One(`SELECT project_id, fy FROM edtech.online_use WHERE id = $1::uuid`, []any{r.ID}, &project, &fy); err != nil {
				return desk.Answer{}, err
			}
			if _, err := c.firstOfYear(project, r.School, fy); err != nil {
				return desk.Answer{}, err
			}
		}
		if !confirm {
			page, about := "schools", r.School
			if kind == "equipment" {
				// The lender opens the loan, and not the school.
				var loan string
				if _, err := c.One(`SELECT COALESCE(loan_id, '') FROM impact_edtech_deployment WHERE id = $1`, []any{r.ID}, &loan); err != nil {
					return desk.Answer{}, err
				}
				if loan != "" {
					page, about = "loans", loan
				}
			}
			c.says(page, about, recordNames[kind]+" returned", r.SchoolName+": "+reason, "high", r.Recorder)
		}
		return done(upperFirst(status)+".", schoolPage(r.School)), c.Audit("edtech."+kind+"_"+status, recordNames[kind], r.ID, map[string]any{"school": r.School, "note": c.text("note")})
	}
}

// The page of one school.

func (v *view) school(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) != 1 {
		return nil, pagegate.ErrNotAvailable
	}
	s, found, err := readSchool(v.ctx, v.s.db, args[0])
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, pagegate.ErrNotAvailable
	}
	if !v.watches(s.Country) {
		in, err := v.visits(v.ctx, s, v.now)
		if err != nil {
			return nil, err
		}
		if !in {
			return nil, pagegate.ErrNotAvailable
		}
	}
	actions, blocks, err := v.schoolParts(s)
	if err != nil {
		return nil, err
	}
	return answer(&screensv1.PageHeader{Eyebrow: s.CountryName, Title: s.Name, Description: "Education technology at this school. School ID " + s.Code + ".", Actions: actions}, blocks...), nil
}

// schoolParts are what may be done at a school and how it stands: where it is
// first, then its sections, one open at a time. The school's own profile
// shows the same.
func (v *view) schoolParts(s school) ([]*screensv1.PageAction, []*screensv1.PageBlock, error) {
	at := schoolPage(s.ID)
	h := &screensv1.PageHeader{}
	if v.plans(s.Country) && !s.Closed {
		h.Actions = append(h.Actions, desk.Button("Assess readiness", at+"/assess", true), desk.Button("Record equipment", at+"/equip", false), desk.Button("Record a need", at+"/need", false), desk.Button("Tell a story", at+"/story", false))
	}
	if !s.Closed {
		if in, err := v.visits(v.ctx, s, v.now); err != nil {
			return nil, nil, err
		} else if in || v.plans(s.Country) {
			h.Actions = append(h.Actions, desk.Button("Report a fault", at+"/fault", false))
		}
	}
	j, err := v.s.journey(v.ctx, s, v.today)
	if err != nil {
		return nil, nil, err
	}
	if v.plans(s.Country) && !s.Closed && j.TrainedOn != nil {
		h.Actions = append(h.Actions, desk.Button("Observe teachers", at+"/observe", false))
	}
	if v.adds(s.Country) && !s.Closed {
		in := v.plans(s.Country)
		if !in {
			own, err := v.own(v.ctx, v.now)
			if err != nil {
				return nil, nil, err
			}
			in = slices.Contains(own, s.ID)
		}
		if in {
			if list, err := readPrograms(v.ctx, v.s.db, []string{s.Country}); err != nil {
				return nil, nil, err
			} else if slices.ContainsFunc(list, func(p running) bool { return p.Open }) {
				h.Actions = append(h.Actions, desk.Button("Add to EdTech Program", programsPage+"/add?school_ids="+url.QueryEscape(s.ID), false))
			}
		}
	}
	step := j.Step()
	kind := upperFirst(regional.OrNone(s.Type) + " school")
	next, err := v.schoolNeeds(s, j)
	if err != nil {
		return nil, nil, err
	}
	blocks := []*screensv1.PageBlock{next, panel("Where the school is", kind+", "+regional.OrNone(s.District),
		facts("Step", regional.StepNames[step], "Needs next", j.Need(), "Readiness", regional.When(j.AssessedOn), "Trained", regional.When(j.TrainedOn), "Equipment", regional.Plural(j.Units, "device", "devices"),
			"Working at the last report", working(j), "Last report", regional.When(j.CheckedOn), "Teachers applying it", applying(j), "Next planned visit", regional.When(j.Next)))}
	top := blocks
	joined, err := v.schoolPrograms(s)
	if err != nil {
		return nil, nil, err
	}
	training := []*screensv1.PageBlock{joined}
	projects, err := v.schoolInnovations(s)
	if err != nil {
		return nil, nil, err
	}
	training = append(training, projects)
	// The Regional EdTech Lead has the same needs in the first table.
	if v.watches(s.Country) && !v.leadsIn(s.Country) {
		waiting, err := v.suggestionsTable([]string{s.Country}, s.ID)
		if err != nil {
			return nil, nil, err
		}
		top = append(top, waiting)
	}
	devices := []*screensv1.PageBlock{}
	if v.trades(s.Country) {
		kit, err := v.s.region.Equipment(v.ctx, []string{s.Country}, s.ID)
		if err != nil {
			return nil, nil, err
		}
		lent, err := readLoans(v.ctx, v.s.db, []string{s.Country}, `s.id = $2`, s.ID)
		if err != nil {
			return nil, nil, err
		}
		devices = append(devices, v.equipmentTable("Equipment", "Not reported. Nothing is recorded or counted here yet.", kit, false), v.loansTable("EdTech loans", "No EdTech loan.", lent))
	}
	more, err := v.schoolRecords(s)
	if err != nil {
		return nil, nil, err
	}
	if s.Type == "core" {
		more = append([]*screensv1.PageBlock{v.minimum(j)}, more...)
	}
	reported, err := v.deviceReports(s)
	if err != nil {
		return nil, nil, err
	}
	devices = append(devices, reported)
	faults, err := v.faults(`f.school_id = $1`, s.ID)
	if err != nil {
		return nil, nil, err
	}
	devices = append(devices, v.faultTable("Faults", "No fault reported.", faults))
	if v.trades(s.Country) {
		list, err := v.purchases(`p.school_id = $1`, s.ID)
		if err != nil {
			return nil, nil, err
		}
		devices = append(devices, v.purchaseTable("Getting technology", "No need recorded.", list))
	}
	sections := &screensv1.PageSegments{Segments: []*screensv1.PageSegment{
		{Label: "Equipment, loans and faults", Active: true, Blocks: devices}, {Label: "Training programs", Blocks: training}, {Label: "Readiness and records", Blocks: more}}}
	for _, x := range sections.Segments {
		x.Blocks = slices.DeleteFunc(x.Blocks, func(b *screensv1.PageBlock) bool { return b == nil })
	}
	return h.Actions, append(top, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Segments{Segments: sections}}), nil
}

func working(j regional.Journey) string {
	switch {
	case j.UnitsChecked == 0 && j.CheckedOn == nil:
		return "Not reported yet"
	case j.UnitsChecked == 0:
		return "Not reported in six months"
	}
	return regional.Of(j.Working, j.UnitsChecked)
}

func applying(j regional.Journey) string {
	if j.Observed == 0 {
		return "Not observed yet"
	}
	return regional.Of(j.Applying, j.Observed)
}

// schoolNeeds is what a school lacks, each with its follow-up, for the
// Regional EdTech Lead. A Project Coordinator plans the steps suggested instead.
func (v *view) schoolNeeds(s school, j regional.Journey) (*screensv1.PageBlock, error) {
	if !v.leadsIn(s.Country) || s.Closed {
		return nil, nil
	}
	helped, err := v.s.helped(v.ctx, []string{s.Country}, fiscal(v.today))
	if err != nil {
		return nil, err
	}
	open, err := readFollowed(v.ctx, v.s.db, `t.country_id::text = $1 AND t.suggestion_key LIKE 'issue:%' AND x.status NOT IN ('verified', 'cancelled') ORDER BY x.due_date, x.id`, s.Country)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range issues {
		if !x.is(j, helped[s.ID], v.today) {
			continue
		}
		asked := regional.Cell("Nobody yet")
		act := desk.Button("Follow up", asksPage+"/new?issue="+x.Code+"&ids="+url.QueryEscape(s.ID), false)
		if i := slices.IndexFunc(open, func(f followed) bool {
			is, _ := f.issue()
			return is.Code == x.Code && slices.Contains(f.Schools, s.ID)
		}); i >= 0 {
			asked = regional.Cell(open[i].To + ", due " + dayWords(open[i].Due))
			act = desk.Button("Open", asksPage+"/"+open[i].ID, false)
		}
		row := regional.RowOf(&screensv1.PageCell{Text: x.at(), Strong: true}, asked)
		desk.Act(row, act)
		rows = append(rows, row)
	}
	return regional.Table("What this school needs", "Nothing is missing. Next step: "+j.Need()+".", cols("What", "Asked"), rows), nil
}

// minimum is what every core school gets in a year.
func (v *view) minimum(j regional.Journey) *screensv1.PageBlock {
	first, _ := regional.YearDays(v.fy)
	since := func(t *time.Time) bool { return t != nil && !t.Before(first) }
	rows := []*screensv1.PageRow{}
	for _, x := range []struct {
		what string
		done bool
	}{{"Readiness assessment this year", since(j.AssessedOn)}, {"EdTech Foundations training", j.Foundations}, {"One observation of trained teachers this year", since(j.ObservedOn)}, {"Safe and wise use reviewed this year", since(j.AssessedOn)}, {"A maintenance plan", j.Planned}} {
		state, tone := "Missing", "warning"
		if x.done {
			state, tone = "Done", "success"
		}
		rows = append(rows, regional.RowOf(regional.Cell(x.what), regional.Badge(state, tone)))
	}
	return regional.Table("The minimum for a core school", "", cols("What", "State"), rows)
}

// schoolRecords are the readiness answers and everything recorded.
func (v *view) schoolRecords(s school) ([]*screensv1.PageBlock, error) {
	out := []*screensv1.PageBlock{}
	var raw []byte
	var note, maintainer, plan, status, photo, id string
	var on time.Time
	err := v.s.db.QueryRow(v.ctx, `SELECT id::text, areas, note, maintainer, maintenance_plan, status, assessed_on, photo FROM edtech.readiness WHERE school_id = $1 AND status <> 'returned' ORDER BY assessed_on DESC, id LIMIT 1`, s.ID).Scan(&id, &raw, &note, &maintainer, &plan, &status, &on, &photo)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fail("reading the readiness", err)
	}
	if err == nil {
		got := map[string]int{}
		if err := json.Unmarshal(raw, &got); err != nil {
			return nil, err
		}
		rows := []*screensv1.PageRow{}
		for _, a := range areas {
			rows = append(rows, regional.RowOf(regional.Cell(a.label), regional.Badge(marks.Label(strconv.Itoa(got[a.key])), markTones[got[a.key]])))
		}
		t := regional.Table("Readiness, "+dayWords(on), "", cols("Area", "State"), rows)
		t.GetTable().Footnote = note
		out = append(out, t)
		if got[safeUse] == 0 {
			out = append(out, panel("Safe and wise use is not ready", "", words("Put this right before anything else: rules learners know, an adult present, and filtered content.")))
		}
		items := []*screensv1.PagePanelItem{facts("Looks after it", maintainer, "Maintained and paid for by", plan)}
		if photo != "" {
			items = append(items, links(file("Open the photo or document", "readiness", id)))
		}
		out = append(out, panel("Keeping it working", "", items...))
	}
	list, err := readRecords(v.ctx, v.s.db, `x.school = $1 ORDER BY x.day DESC, x.kind, x.id`, s.ID)
	if err != nil {
		return nil, err
	}
	return append(out, v.recordTable("Records", "Nothing recorded yet.", list, false)), nil
}

func (v *view) recordTable(title, none string, list []record, named bool) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, r := range list {
		state, tone := r.state()
		cells := []*screensv1.PageCell{}
		if named {
			cells = append(cells, regional.Link(r.SchoolName, schoolPage(r.School)))
		}
		row := regional.RowOf(append(cells, regional.Cell(recordNames[r.Kind]), regional.Cell(dayWords(r.Day)), regional.Cell(r.Says), regional.Badge(state, tone), regional.Cell(regional.OrNone(r.Reason)))...)
		at := Root + "/" + r.Kind + "/" + r.ID
		if r.Status == "pending" && v.confirms(r.Country, r.Recorder) {
			desk.Act(row, desk.Menu("Confirm", at+"/confirm"), desk.Menu("Return", at+"/return"))
		}
		if r.Status != "confirmed" && r.Recorder == v.p.UserID && v.plans(r.Country) {
			if r.Kind == "online" {
				desk.Act(row, desk.Menu("Correct", onlinePath("month", "", r.Day.Format("2006-01"))))
			} else {
				desk.Act(row, desk.Menu("Correct", at+"/correct"))
			}
		}
		if r.Kind == "equipment" && r.Status == "confirmed" && v.plans(r.Country) {
			desk.Act(row, desk.Menu("Check", at+"/check"))
		}
		rows = append(rows, row)
	}
	labels := []string{"Record", "Day", "It says", "State", "Returned because"}
	if named {
		labels = append([]string{"School"}, labels...)
	}
	return regional.Paged(title, none, cols(labels...), rows, v.query, "records_page")
}

// Panel is a school's technology for its profile, below its activities. The
// profile decides who opens the school.
func (s *Service) Panel(ctx context.Context, p auth.Principal, schoolID string) (*screensv1.PageBlock, error) {
	of, found, err := readSchool(ctx, s.db, schoolID)
	if err != nil || !found {
		return nil, err
	}
	if opens, err := s.opensAt(ctx, p, of); err != nil || opens {
		return nil, err
	}
	j, err := s.journey(ctx, of, s.region.Today())
	if err != nil {
		return nil, err
	}
	return panel("Education technology", "", facts("Step", regional.StepNames[j.Step()], "Needs next", j.Need(), "Devices", regional.Count(j.Units), "Working at the last report", working(j), "Teachers applying it", applying(j))), nil
}

// opensAt says the reader works on or watches a school's technology.
func (s *Service) opensAt(ctx context.Context, p auth.Principal, of school) (bool, error) {
	if p.InActingAppointment {
		return false, nil
	}
	r, err := open(ctx, s.db, p, s.region.Today())
	if err != nil || r.watches(of.Country) {
		return err == nil, err
	}
	return r.visits(ctx, of, s.now())
}

// SchoolTab is the EdTech tab of a school's profile; opens is false for a
// reader who has none.
func (s *Service) SchoolTab(ctx context.Context, p auth.Principal, schoolID string, full bool) (opens bool, actions []*screensv1.PageAction, blocks []*screensv1.PageBlock, err error) {
	of, found, err := readSchool(ctx, s.db, schoolID)
	if err != nil || !found {
		return false, nil, nil, err
	}
	if opens, err = s.opensAt(ctx, p, of); err != nil || !opens || !full {
		return opens, nil, nil, err
	}
	v, err := s.view(ctx, p, pages["schools"], schoolPage(of.ID), nil)
	if err != nil {
		return false, nil, nil, err
	}
	actions, blocks, err = v.schoolParts(of)
	return true, actions, slices.DeleteFunc(blocks, func(b *screensv1.PageBlock) bool { return b == nil }), err
}
