package programlead

import (
	"context"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningpage"
)

// rule is what a country expects of a year: visits of each CCEO and Program
// Lead, and visits to each core and client school.
type rule struct {
	planningpage.VisitRule
	// Approved is the rule already approved in the application, rather than
	// one set here.
	Approved bool
}

// due is the visits one school of a kind is due in the year.
func (r rule) due(kind string) int {
	switch kind {
	case "core":
		return r.CoreStaff + r.CorePartner
	case "client":
		return r.Client
	}
	return 0
}

// covers is how many of the visits a school is due are planned: a core
// school's staff visits and partner visits each against their own number.
func (r rule) covers(s *school) int {
	if s.Kind == "core" {
		return min(r.CoreStaff, s.byStaff) + min(r.CorePartner, s.byPartner)
	}
	return min(r.due(s.Kind), s.visits)
}

// readRules are the countries' rules. Uganda's own approved rule is its
// alone: every other country is measured only once its rule is set.
func readRules(ctx context.Context, q orgstructure.Querier, countries []string, fy string) (map[string]rule, error) {
	out := map[string]rule{}
	if homecountry.IsUganda() {
		var id string
		if err := q.QueryRow(ctx, `SELECT COALESCE((SELECT id::text FROM country_registry.country WHERE code = $1), '')`, homecountry.Code).Scan(&id); err != nil {
			return nil, fail("reading the country's rule", err)
		}
		for _, c := range countries {
			if c == id {
				out[c] = rule{planningpage.ApprovedVisitRule(), true}
			}
		}
	}
	rows, err := q.Query(ctx, `SELECT country_id::text, cceo_visits, lead_visits, core_staff_visits, core_partner_visits, client_visits FROM program_lead.planning_rule WHERE fy = $1 AND country_id::text = ANY($2) AND replaced_at IS NULL`, fy, countries)
	if err != nil {
		return nil, fail("reading the countries' rules", err)
	}
	var id string
	var r rule
	if _, err := pgx.ForEachRow(rows, []any{&id, &r.CCEO, &r.Lead, &r.CoreStaff, &r.CorePartner, &r.Client}, func() error {
		out[id] = r
		return nil
	}); err != nil {
		return nil, fail("reading the countries' rules", err)
	}
	return out, nil
}

func ruleForms() []act {
	return []act{{"/planning-rule/([0-9a-f-]{36})", ruleForm, saveRule}}
}

// ruleForm is set by the country's Country Director: it is their country's
// operating rule, not the region's.
func ruleForm(c *call) (*sheet, error) {
	id, fy := c.Args[0], c.year()
	if !c.who.directs(id) && !c.who.Admin {
		return nil, closed()
	}
	at, ok := c.who.placeOf(id)
	if !ok {
		return nil, closed()
	}
	have, err := readRules(c, c.Q, []string{id}, fy)
	if err != nil {
		return nil, err
	}
	r := have[id]
	n := func(name, label string, v int) in {
		value := ""
		if _, set := have[id]; set {
			value = strconv.Itoa(v)
		}
		return in{name: name, label: label, kind: "number", must: true, most: 2000, value: value}
	}
	return &sheet{title: "Planning rule", sub: at.Name + ", FY" + fy, submit: "Save rule", in: []in{n("cceo", "Visits a CCEO makes in the year", r.CCEO), n("lead", "Visits a Program Lead makes in the year", r.Lead),
		n("core_staff", "Visits by staff to each core school", r.CoreStaff), n("core_partner", "Visits by partners to each core school", r.CorePartner), n("client", "Visits to each client school", r.Client),
		{name: "why", label: "Why, and who agreed it", kind: "textarea", must: true, long: 1000}}}, nil
}

func saveRule(c *call, _ *sheet) (desk.Answer, error) {
	id, fy := c.Args[0], c.year()
	if _, err := c.Exec(`UPDATE program_lead.planning_rule SET replaced_at = $3 WHERE country_id = $1::uuid AND fy = $2 AND replaced_at IS NULL`, id, fy, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`INSERT INTO program_lead.planning_rule (country_id, fy, cceo_visits, lead_visits, core_staff_visits, core_partner_visits, client_visits, why, set_by, set_at) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		id, fy, c.whole("cceo"), c.whole("lead"), c.whole("core_staff"), c.whole("core_partner"), c.whole("client"), c.text("why"), c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	c.AfterCommit(func(context.Context) { c.s.forget() })
	return done("Rule saved."), c.Audit("program_lead.planning_rule_set", "Country", id, map[string]any{"fy": fy, "cceo": c.whole("cceo"), "lead": c.whole("lead"), "core_staff": c.whole("core_staff"), "core_partner": c.whole("core_partner"), "client": c.whole("client"), "why": c.text("why")})
}
