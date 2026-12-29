package edtech

import (
	"cmp"
	"context"
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Suggestions are what the platform noticed and thinks someone should do.
// It suggests; a person plans it, passes it on or says why not.

// rule is one thing it looks for. Amount is what an administrator can change.
type rule struct {
	Code, Name, Unit string
	Amount           int
	// To is the office it is for.
	To string
	On bool
}

var rules = []rule{
	{"untrained", "Equipment and no training", "days after delivery", 30, officeCoordinator, true},
	{"unused", "Trained and devices not in regular use", "days after training", 30, officeCoordinator, true},
	{"unobserved", "Trained and teachers not observed", "days after training", 90, officeCoordinator, true},
	{"applying", "Few teachers applying what they learned", "per cent, below which it is suggested", 50, officeCoordinator, true},
	{"unchecked", "No report on a school's devices", "days since the last report", regional.CheckDays, officeCoordinator, true},
	{"loan", "EdTech loan paid out and no equipment confirmed", "days after payment", 60, roleBTO, true},
	{"agreement", "Vendor agreement ending", "days before it ends", 90, officeLead, true},
	{"fault", "Fault still open", "days since it was reported", 14, officeLead, true},
	{"country", "Country behind its numbers", "per cent of what is due, below which it is suggested", 80, officeLead, true},
	{"sample", "Client schools followed up after training", "per cent of them, chosen by the platform", 20, officeCoordinator, true},
}

const secondLook = 180

func readRules(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) (map[string]rule, error) {
	out := map[string]rule{}
	for _, r := range rules {
		out[r.Code] = r
	}
	rows, err := q.Query(ctx, `SELECT code, is_on, amount FROM edtech.rule`)
	if err != nil {
		return nil, fail("reading the rules", err)
	}
	var code string
	var on bool
	var amount int
	_, err = pgx.ForEachRow(rows, []any{&code, &on, &amount}, func() error {
		if r, ok := out[code]; ok {
			r.On, r.Amount = on, amount
			out[code] = r
		}
		return nil
	})
	return out, err
}

type suggestion struct {
	Key, Rule, Country, School, SchoolName, Type string
	Says, Do, To, Href                           string
	Since                                        time.Time
	rank                                         int
}

// sampled is whether a client school is among those followed up: the same
// ones each time, chosen by the school's own id.
func sampled(id string, percent int) bool {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return int(h.Sum32()%100) < percent
}

// suggestions are what is open today in some countries, core schools first.
// Those about a country's numbers are left out where only a school is asked
// about.
func (s *Service) suggestions(ctx context.Context, countries []place, today time.Time, numbers bool) ([]suggestion, error) {
	if len(countries) == 0 {
		return nil, nil
	}
	is, err := readRules(ctx, s.db)
	if err != nil {
		return nil, err
	}
	ids := idsOf(countries)
	schools, err := s.region.Journeys(ctx, ids, today)
	if err != nil {
		return nil, err
	}
	out := []suggestion{}
	days := func(t time.Time) int { return int(today.Sub(t).Hours() / 24) }
	add := func(j regional.Journey, code string, since time.Time, rank int, says, do string) {
		if !is[code].On {
			return
		}
		if j.Type == "core" {
			rank -= 10
		}
		out = append(out, suggestion{Key: code + ":" + j.ID + ":" + since.Format("20060102"), Rule: code, Country: j.Country, School: j.ID, SchoolName: j.Name, Type: j.Type, Says: says, Do: do, To: is[code].To, Href: schoolPage(j.ID), Since: since, rank: rank})
	}
	for _, j := range regional.AssignedOnly(schools) {
		if j.Units > 0 && j.TrainedOn == nil && j.EquippedOn != nil && days(*j.EquippedOn) >= is["untrained"].Amount {
			add(j, "untrained", *j.EquippedOn, 12, fmt.Sprintf("Has %s since %s and no EdTech training.", regional.Plural(j.Units, "device", "devices"), dayWords(*j.EquippedOn)), "Plan EdTech Foundations training")
		}
		if j.TrainedOn != nil {
			wait, follow := is["unobserved"].Amount, j.Type == "core" || sampled(j.ID, is["sample"].Amount) && is["sample"].On
			switch {
			case follow && (j.ObservedOn == nil || j.ObservedOn.Before(*j.TrainedOn)) && days(*j.TrainedOn) >= wait-30:
				add(j, "unobserved", *j.TrainedOn, 11, fmt.Sprintf("Trained on %s. Observe the teachers by %s.", dayWords(*j.TrainedOn), dayWords(j.TrainedOn.AddDate(0, 0, wait))), "Observe teachers")
			case j.Type == "core" && j.ObservedOn != nil && !j.ObservedOn.Before(*j.TrainedOn) && (j.ObservedAgain == nil || j.ObservedAgain.Before(*j.TrainedOn)) && days(*j.TrainedOn) >= secondLook-30:
				add(j, "unobserved", *j.ObservedOn, 13, fmt.Sprintf("Observed on %s. The second look is due by %s.", dayWords(*j.ObservedOn), dayWords(j.TrainedOn.AddDate(0, 0, secondLook))), "Observe teachers again")
			}
		}
		if j.Units > 0 && !j.Using && j.TrainedOn != nil && j.CheckedOn != nil && days(*j.TrainedOn) >= is["unused"].Amount &&
			!j.CheckedOn.Before(*j.TrainedOn) && days(*j.CheckedOn) < regional.CheckDays {
			add(j, "unused", *j.CheckedOn, 11, fmt.Sprintf("Trained on %s, and the check on %s found the devices used less than %d hours a week.",
				dayWords(*j.TrainedOn), dayWords(*j.CheckedOn), regional.InUseHours), "Plan EdTech Integration training")
		}
		if j.Observed > 0 && j.ObservedOn != nil && j.Applying*100 < j.Observed*is["applying"].Amount {
			add(j, "applying", *j.ObservedOn, 11, fmt.Sprintf("%s observed teachers apply what they learned.", regional.Of(j.Applying, j.Observed)), "Plan coaching")
		}
		if j.Units > 0 && j.EquippedOn != nil {
			since := *j.EquippedOn
			if j.CheckedOn != nil {
				since = *j.CheckedOn
			}
			if days(since) >= is["unchecked"].Amount {
				says := "Nobody has reported on the devices since delivery on " + dayWords(since) + "."
				if j.CheckedOn != nil {
					says = "The last report on the devices is from " + dayWords(since) + "."
				}
				add(j, "unchecked", since, 12, says, "Assign an Equipment visit")
			}
		}
	}
	found, err := s.elsewhere(ctx, ids, is, today)
	if err != nil {
		return nil, err
	}
	out = append(out, found...)
	if numbers && is["country"].On {
		targets, err := s.region.EdTechTargets(ctx, countriesOf(countries), fiscal(today), today)
		if err != nil {
			return nil, err
		}
		for _, t := range targets {
			if p := t.Progress(); p != nil && *p < float64(is["country"].Amount) {
				first := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
				i := slices.IndexFunc(countries, func(c place) bool { return c.ID == t.Country })
				out = append(out, suggestion{Key: "country:" + t.Country + ":" + t.Priority.Code + ":" + first.Format("200601"), Rule: "country", Country: t.Country, Since: first, To: is["country"].To, rank: 20,
					Says: fmt.Sprintf("%s: %s done, %s due by today.", t.Priority.Title, regional.Count(t.Done), regional.Decimal(&t.ToDate)), Do: "Follow up with the country", Href: Root + "/strategy?tab=priorities&country=" + countries[i].Code})
			}
		}
	}
	rows, err := s.db.Query(ctx, `SELECT DISTINCT suggestion_key FROM edtech.suggestion WHERE quiet_until >= $1::date AND country_id::text = ANY($2)`, today, ids)
	if err != nil {
		return nil, fail("reading what was decided about the suggestions", err)
	}
	quiet, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fail("reading what was decided about the suggestions", err)
	}
	silent := map[string]bool{}
	for _, k := range quiet {
		silent[k] = true
	}
	out = slices.DeleteFunc(out, func(x suggestion) bool { return silent[x.Key] })
	slices.SortStableFunc(out, func(a, b suggestion) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), a.Since.Compare(b.Since), strings.Compare(a.Key, b.Key))
	})
	return out, nil
}

// elsewhere are those that come from loans, agreements and faults.
func (s *Service) elsewhere(ctx context.Context, ids []string, is map[string]rule, today time.Time) ([]suggestion, error) {
	rows, err := s.db.Query(ctx, `WITH `+regional.PlacedSchools+`
 SELECT 'loan', l.id, p.country, s.id, s.name, COALESCE(s.school_type, ''), l.disbursement_date, CASE WHEN EXISTS (SELECT 1 FROM impact_edtech_deployment d WHERE d.loan_id = l.id AND d.deleted_at IS NULL AND d.verification_status = 'pending') THEN 'waiting' ELSE '' END FROM bt_mfi_loan l JOIN bt_loan_purpose u ON u.id = l.purpose_id AND u.is_edtech JOIN placed p ON p.id = l.school_id JOIN school s ON s.id = p.id
  WHERE l.deleted_at IS NULL AND l.disbursement_date <= $2::date - $3::int AND l.status IN ('disbursed', 'active', 'repaid')
   AND NOT EXISTS (SELECT 1 FROM impact_edtech_deployment d WHERE d.school_id = s.id AND d.deleted_at IS NULL AND d.verification_status = 'confirmed' AND (d.loan_id = l.id OR d.loan_id IS NULL AND d.deployed_on >= l.disbursement_date))
 UNION ALL SELECT 'agreement', a.id::text, (SELECT x::text FROM unnest(a.countries) x WHERE x::text = ANY($1::text[]) LIMIT 1), '', '', '', a.ends_on, v.id::text || '|' || v.name || ': ' || a.title FROM edtech.agreement a JOIN edtech.vendor v ON v.id = a.vendor_id
  WHERE a.status = 'active' AND a.ends_on <= $2::date + $4::int AND a.countries && $1::text[]::uuid[]
 UNION ALL SELECT 'fault', f.id::text, f.country_id::text, s.id, s.name, COALESCE(s.school_type, ''), f.reported_at::date, f.what FROM edtech.fault f JOIN school s ON s.id = f.school_id
  WHERE f.status IN ('open', 'vendor') AND f.reported_at::date <= $2::date - $5::int AND f.country_id::text = ANY($1::text[])`, ids, today, is["loan"].Amount, is["agreement"].Amount, is["fault"].Amount)
	if err != nil {
		return nil, fail("reading what needs following up", err)
	}
	out := []suggestion{}
	var code, id, country, schoolID, name, kind, more string
	var on time.Time
	_, err = pgx.ForEachRow(rows, []any{&code, &id, &country, &schoolID, &name, &kind, &on, &more}, func() error {
		if !is[code].On {
			return nil
		}
		x := suggestion{Key: code + ":" + id, Rule: code, Country: country, School: schoolID, SchoolName: name, Type: kind, To: is[code].To, Href: schoolPage(schoolID), Since: on, rank: 12}
		switch code {
		case "loan":
			x.Href = loanPage(id)
			x.Says, x.Do = "The EdTech loan was paid out on "+dayWords(on)+" and no equipment is recorded.", "Ask the school what was bought"
			if more != "" {
				x.Says, x.Do = "The EdTech loan was paid out on "+dayWords(on)+" and Impact Assessment has not confirmed what was bought.", "Check the purchase with Impact Assessment"
			}
		case "agreement":
			vendor, words, _ := strings.Cut(more, "|")
			x.Says, x.Do, x.Href, x.rank = words+" ends on "+dayWords(on)+".", "Renew or end the agreement", Root+"/vendors/"+vendor, 15
			if on.Before(today) {
				x.Says = words + " ended on " + dayWords(on) + "."
			}
		case "fault":
			x.Says, x.Do = "Reported on "+dayWords(on)+" and not fixed: "+short(more, 120), "Ask the vendor about the repair"
		}
		out = append(out, x)
		return nil
	})
	if err != nil {
		return nil, fail("reading what needs following up", err)
	}
	return out, nil
}

// answersTo is whether a suggestion is this person's to act on.
func (r *reader) answersTo(x suggestion) bool {
	switch x.To {
	case officeCoordinator:
		return r.plans(x.Country)
	case officeLead:
		return r.leadsIn(x.Country)
	case roleBTO:
		return r.lends(x.Country)
	}
	return false
}

// lends is whether the country's loans are the person's work.
func (r *reader) lends(country string) bool {
	if r.p.ActiveRole != roleBTO {
		return false
	}
	if r.home.ID == country {
		return true
	}
	at, _ := r.placeOf(country)
	_, holds := r.Position(at.Region.ID)
	return holds
}

func officeName(o string) string {
	switch o {
	case officeCoordinator:
		return "Project Coordinator"
	case officeLead:
		return "Regional EdTech Lead"
	}
	return "Business Transformation Officer"
}

func (v *view) suggestionsTable(countries []string, schoolID string) (*screensv1.PageBlock, error) {
	in := v.places(func(c string) bool { return slices.Contains(countries, c) })
	list, err := v.s.suggestions(v.ctx, in, v.today, schoolID == "")
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		if schoolID != "" && x.School != schoolID {
			continue
		}
		rows = append(rows, v.suggestionRow(x, schoolID == ""))
	}
	if len(rows) == 0 {
		return nil, nil
	}
	labels := []string{"What was noticed", "Suggested", "For", "Since"}
	if schoolID == "" {
		labels = append([]string{"Where"}, labels...)
	}
	return regional.Paged("Suggested next steps", "", cols(labels...), rows, v.query, "suggestions_page"), nil
}

func (v *view) suggestionRow(x suggestion, named bool) *screensv1.PageRow {
	cells := []*screensv1.PageCell{}
	if named {
		where := x.SchoolName
		if where == "" {
			where = v.nameOfCountry(x.Country)
		}
		cells = append(cells, regional.Link(where, x.Href))
	}
	row := regional.RowOf(append(cells, regional.Cell(x.Says), regional.Cell(x.Do), regional.Cell(officeName(x.To)), regional.Cell(dayWords(x.Since)))...)
	if v.answersTo(x) {
		at := Root + "/suggestions/" + x.Key
		desk.Act(row, desk.Menu("Plan it", at+"/plan"), desk.Menu("Pass it on", at+"/pass"), desk.Menu("Dismiss", at+"/dismiss"))
	}
	return row
}

// Acting on one.

func (c *call) theSuggestion() (suggestion, error) {
	list, err := c.s.suggestions(c, c.who.places(func(country string) bool {
		return c.who.watches(country) || c.who.is(country, roleBTO) || c.who.trades(country)
	}), c.Today(), true)
	if err != nil {
		return suggestion{}, err
	}
	i := slices.IndexFunc(list, func(x suggestion) bool { return x.Key == c.Args[0] && c.who.answersTo(x) })
	if i < 0 {
		return suggestion{}, desk.Refuse("This was dealt with already, or it is not yours to answer.")
	}
	return list[i], nil
}

type passing struct {
	suggestion
	people desk.Choices
}

func suggestionForm(outcome string) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		x, err := c.theSuggestion()
		if err != nil {
			return nil, err
		}
		f := &sheet{sub: cmp.Or(x.SchoolName, x.Do), about: passing{suggestion: x}, above: []*desk.Item{desk.Line(x.Says)}}
		switch outcome {
		case "scheduled":
			f.title, f.submit = "Plan it", "Save"
			f.above = append(f.above, desk.Line("Say when it will be done. It leaves your list until that day and comes back if it is still needed. A visit or training is also put in the project plan."), desk.Link("Open the project plan", "/projects/my-plan"))
			f.in = []in{{name: "on", label: "It will be done by", kind: "date", must: true, ahead: true}, {name: "reason", label: "What is planned", value: x.Do, must: true}}
		case "passed_on":
			people, err := c.colleagues(x.Country)
			if err != nil {
				return nil, err
			}
			f.about = passing{x, people}
			f.title, f.submit = "Pass it on", "Assign task"
			f.in = []in{{name: "person", label: "To", kind: "select", must: true, pick: people, blank: "Choose a person"}, {name: "reason", label: "What is asked", kind: "textarea", value: x.Do + ". " + x.Says, must: true, long: 2000}, {name: "on", label: "Due", kind: "date", must: true, ahead: true}}
		default:
			f.title, f.submit = "Dismiss", "Dismiss"
			f.above = append(f.above, desk.Line("It is not suggested again for 90 days."))
			f.in = []in{{name: "reason", label: "Why it is not needed", kind: "textarea", must: true, long: 2000}}
		}
		return f, nil
	}
}

func saveSuggestion(outcome string) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		x := f.about.(passing)
		quiet := c.Today().AddDate(0, 0, 90)
		if on := c.day("on"); on != nil {
			quiet = on.AddDate(0, 0, 1)
		}
		if _, err := c.Exec(`INSERT INTO edtech.suggestion (suggestion_key, rule, country_id, school_id, outcome, reason, planned_on, quiet_until, by_user_id, at) VALUES ($1, $2, $3::uuid, $4, $5, $6, $7, $8, $9, $10)`,
			x.Key, x.Rule, x.Country, x.School, outcome, c.text("reason"), c.day("on"), quiet, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		message := map[string]string{"scheduled": "Planned for " + dayWords(quiet.AddDate(0, 0, -1)) + ".", "dismissed": "Dismissed."}[outcome]
		if outcome == "passed_on" {
			title := x.Do
			if x.SchoolName != "" {
				title += ": " + x.SchoolName
			}
			if _, err := c.assign(assignment{title: title, what: c.text("reason"), to: c.text("person"), country: x.Country, due: *c.day("on"), key: x.Key}); err != nil {
				return desk.Answer{}, err
			}
			message = "Passed on to " + x.people.Label(c.text("person")) + "."
		}
		return done(message), c.Audit("edtech.suggestion_"+outcome, "EdTechSuggestion", x.Key, map[string]any{"rule": x.Rule, "school": x.School, "reason": c.text("reason")})
	}
}

// colleagues are who work can be given to in a country: its coordinators,
// Program Leads, Business Transformation Officers and Impact Assessment. A
// CCEO's work comes through their Program Lead.
func (c *call) colleagues(country string) (desk.Choices, error) {
	return c.Pairs(`SELECT DISTINCT u.id, u.name || ' (' || trim(regexp_replace(u.active_role, '([a-z])([A-Z])', '\1 \2', 'g')) || ')' FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL
 JOIN country_registry.country_alias al ON al.alias = sp.country WHERE u.is_active AND u.deleted_at IS NULL AND u.id <> $2 AND al.country_id::text = $1 AND u.active_role IN ('ProjectCoordinator', 'Program Lead', 'BusinessTransformationOfficer', 'ImpactAssessment') ORDER BY 2, 1`, country, c.Person.UserID)
}

// assignment is a task of these pages: an existing extra assignment, so it
// is worked and accepted where every other one is.
type assignment struct {
	title, what, to, country, review, key string
	due                                   time.Time
}

func (c *call) assign(a assignment) (string, error) {
	made, in, role := cuid.New(), "", ""
	if found, err := c.One(`SELECT COALESCE(sp.country, ''), COALESCE(u.active_role, '') FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL WHERE u.id = $1 AND u.is_active ORDER BY sp.id LIMIT 1`, []any{a.to}, &in, &role); err != nil {
		return "", err
	} else if !found {
		return "", desk.Refuse("Choose someone who works here.")
	}
	if _, err := c.Exec(`INSERT INTO hr_extra_assignment (id, created_at, updated_at, fy, title, instruction, reason, category, linked_priority_id, linked_milestone_id, linked_activity_id, assigner_id, assigner_role,
  assignee_id, assignee_role, supervising_pl_id, country, due_date, expected_output, output_unit, evidence_required, reviewer_id, complexity, urgency, status, outcome, evidence_note, evidence_uri, return_reason, return_count, verified_by, cancel_reason)
VALUES ($1, $2, $2, $3, $4, $5, 'Education technology', 'leadership', NULL, NULL, '', $6, $7, $8, $9, '', $10, $11, 'Done, with a note of what was found', '', false, $6, 'medium', 'normal', 'assigned', '', '', '', '', 0, '', '')`,
		made, c.Now, fiscal(a.due), short(a.title, 200), a.what, c.Person.UserID, c.Person.ActiveRole, a.to, role, in, a.due); err != nil {
		return "", err
	}
	if _, err := c.Exec(`INSERT INTO edtech.task (assignment_id, country_id, review_id, suggestion_key, created_by, created_at) VALUES ($1, $2::uuid, NULLIF($3, '')::uuid, $4, $5, $6)`, made, a.country, a.review, a.key, c.Person.UserID, c.Now); err != nil {
		return "", err
	}
	c.Tells(desk.Notice{Event: "edtech.tasks", Category: "extra_work", Priority: "normal", Title: "EdTech task", Body: short(a.title, 300) + ". Due " + dayWords(a.due) + ".", Kind: "extra_assignment", ID: made, Sender: c.Person.UserID}, a.to)
	// A Program Lead's own supervisor hears of work given from outside.
	if role == rolePL && !c.who.is(a.country, roleCD) {
		if at, ok := c.who.placeOf(a.country); ok {
			who, err := c.who.holders(c, office{roleCD, a.country}, at.Region.ID)
			if err != nil {
				return "", err
			}
			c.says("reviews", a.review, "EdTech task for a Program Lead", short(a.title, 300)+". Due "+dayWords(a.due)+".", "normal", who...)
		}
	}
	return made, c.Audit("edtech.task_assigned", "ExtraAssignment", made, map[string]any{"title": a.title, "assignee": a.to, "country": a.country, "due_date": a.due.Format(time.DateOnly), "suggestion": a.key})
}

// Rules, for the administrator.

func (c *call) administers() error {
	if !c.who.Admin {
		return closed()
	}
	return nil
}

func ruleForm(c *call) (*sheet, error) {
	if err := c.administers(); err != nil {
		return nil, err
	}
	all, err := readRules(c, c.Q)
	if err != nil {
		return nil, err
	}
	r, ok := all[c.Args[0]]
	if !ok {
		return nil, closed()
	}
	on := "yes"
	if !r.On {
		on = "no"
	}
	return &sheet{title: "Change the suggestion", sub: r.Name, submit: "Save", about: r, in: []in{
		{name: "on", label: "Suggest it", kind: "select", value: on, must: true, pick: desk.Choices{{"yes", "Yes"}, {"no", "No"}}},
		{name: "amount", label: upperFirst(r.Unit), kind: "number", value: strconv.Itoa(r.Amount), must: true, most: 1000}}}, nil
}

func saveRule(c *call, f *sheet) (desk.Answer, error) {
	r := f.about.(rule)
	if _, err := c.Exec(`INSERT INTO edtech.rule (code, is_on, amount, set_by, set_at) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (code) DO UPDATE SET is_on = excluded.is_on, amount = excluded.amount, set_by = excluded.set_by, set_at = excluded.set_at`,
		r.Code, c.text("on") == "yes", c.whole("amount"), c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", Root+"/settings"), c.Audit("edtech.rule_set", "EdTechRule", r.Code, map[string]any{"on": c.text("on"), "amount": c.whole("amount"), "before": r.Amount})
}
