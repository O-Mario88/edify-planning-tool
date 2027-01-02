package programlead

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// subject is the record a follow-up, a review or an observation is about.
// Its name, its country, who is responsible for it and its figures are read
// here, never taken from what a page's link says.
type subject struct {
	Kind, ID, Name, Country string
	Responsible             string
	// Lead and Owner are the staff records responsible, when it has them.
	Lead, Owner string
	Figures     [][2]string
}

// ref is how a link names it.
func (s subject) ref() string { return s.Kind + ":" + s.ID }

// issues are the gaps a page can raise, and what each is called.
var issues = desk.Choices{
	{"planning", "Planning is behind"}, {"execution", "Planned work is not being done"}, {"package", "Core package is incomplete"}, {"ssa", "SSA is low or declining"},
	{"support", "A Program Lead needs support"}, {"training", "Schools have had no training"}, {"attendance", "Cluster attendance is low"}, {"partner", "Partner work is behind"},
	{"application", "Training is not being applied"}, {"edtech", "Technology is not being used"}, {"finance", "Financial health is low"},
	{"peer", "A strong cluster others can learn from"}, {"champion", "A school ready for Champion review"}, {"data", "Data is missing"}, {"priority", "A priority is off track"},
	{"targets", "Targets are not shared out"}, {"quality", "Quality needs work"}, {"attention", "Needs attention"},
}

// about reads what a reference names, in the year shown.
func (r *reader) about(c *call, reference, fy string) (subject, error) {
	kind, id, ok := strings.Cut(reference, ":")
	if !ok || id == "" {
		return subject{}, closed()
	}
	return c.s.subject(c, r, kind, id, fy)
}

func (s *Service) subject(ctx ctxt, r *reader, kind, id, fy string) (subject, error) {
	x := subject{Kind: kind, ID: id}
	one := func(sql string, into ...any) error {
		err := r.q.QueryRow(ctx, sql, id).Scan(into...)
		if errors.Is(err, pgx.ErrNoRows) {
			return closed()
		}
		if err != nil {
			return fail("reading what this is about", err)
		}
		return nil
	}
	var err error
	switch kind {
	case "country":
		x.Country = id
	case "school":
		err = one(`SELECT s.name, COALESCE(sc.country_id, ra.country_id, ha.country_id)::text FROM school s LEFT JOIN country_registry.school_country sc ON sc.school_id = s.id AND sc.effective_from <= current_date AND (sc.effective_until IS NULL OR sc.effective_until > current_date)
 LEFT JOIN region r ON r.id = s.region_id LEFT JOIN country_registry.country_alias ra ON ra.alias = r.country LEFT JOIN staff_profile h ON h.id = s.account_owner_id LEFT JOIN country_registry.country_alias ha ON ha.alias = h.country
 WHERE s.id = $1 AND s.deleted_at IS NULL`, &x.Name, &x.Country)
	case "cluster":
		err = one(`SELECT c.name, ca.country_id::text FROM cluster c LEFT JOIN district d ON d.id = c.district_id JOIN region r ON r.id = COALESCE(c.region_id, d.region_id) JOIN country_registry.country_alias ca ON ca.alias = btrim(r.country) WHERE c.id = $1 AND c.deleted_at IS NULL`, &x.Name, &x.Country)
	case "district":
		err = one(`SELECT d.name, ca.country_id::text FROM district d JOIN region r ON r.id = d.region_id JOIN country_registry.country_alias ca ON ca.alias = btrim(r.country) WHERE d.id = $1`, &x.Name, &x.Country)
	case "staff":
		var role string
		err = one(`SELECT COALESCE(u.name, ''), al.country_id::text, u.active_role FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id JOIN country_registry.country_alias al ON al.alias = sp.country WHERE sp.id = $1 AND sp.deleted_at IS NULL`, &x.Name, &x.Country, &role)
		if role == roleLead {
			x.Lead = id
		} else {
			x.Owner = id
		}
	case "activity":
		var kindOf string
		err = one(`SELECT COALESCE(NULLIF(a.activity_name_snapshot, ''), a.activity_type), a.activity_type, COALESCE(sc.country_id, ra.country_id, ha.country_id)::text FROM activity a LEFT JOIN school s ON s.id = a.school_id
 LEFT JOIN country_registry.school_country sc ON sc.school_id = s.id AND sc.effective_from <= current_date AND (sc.effective_until IS NULL OR sc.effective_until > current_date) LEFT JOIN cluster cl ON cl.id = a.cluster_id LEFT JOIN district d ON d.id = cl.district_id
 LEFT JOIN region r ON r.id = COALESCE(s.region_id, cl.region_id, d.region_id) LEFT JOIN country_registry.country_alias ra ON ra.alias = btrim(r.country) LEFT JOIN staff_profile h ON h.id = a.responsible_staff_id OR h.user_id = a.responsible_staff_id LEFT JOIN country_registry.country_alias ha ON ha.alias = h.country
 WHERE a.id = $1 AND a.deleted_at IS NULL`, &x.Name, &kindOf, &x.Country)
	case "partner":
		// A partner works in more than one country: the link says which.
		var country string
		x.ID, country, _ = strings.Cut(id, "@")
		id, x.Country = x.ID, country
		err = one(`SELECT name FROM partner WHERE id = $1 AND deleted_at IS NULL`, &x.Name)
	default:
		return x, closed()
	}
	if err != nil {
		return x, err
	}
	at, known := r.placeOf(x.Country)
	if !known {
		return x, closed()
	}
	if kind == "country" {
		x.Name = at.Name
	}
	t, err := s.facts(ctx, []string{x.Country}, fy)
	if err != nil {
		return x, err
	}
	x.describe(r, t, at)
	return x, nil
}

// describe adds who is responsible and the figures as they stand.
func (x *subject) describe(r *reader, t *tables, at place) {
	add := func(label, value string) { x.Figures = append(x.Figures, [2]string{label, value}) }
	lead := func(id string) string {
		for _, s := range t.schools {
			if s.Lead == id && id != "" {
				return s.LeadName
			}
		}
		return ""
	}
	f := &sieve{}
	switch x.Kind {
	case "school":
		s := t.byID[x.ID]
		if s == nil {
			return
		}
		x.Owner, x.Lead, x.Responsible = s.Owner, s.Lead, s.OwnerName
		add("School ID", s.Code)
		add("SSA", regional.Decimal(s.Now))
		add("SSA before", regional.Decimal(s.Before))
		add("Visits done of planned", regional.Of(s.done, s.visits))
		if set, _ := s.packaged(); set {
			add("Core package", fmt.Sprintf("%d of %d visits, %d of %d trainings", *s.VisitsDone, *s.Visits, *s.TrainingsDone, *s.Trainings))
		}
		add("Activities overdue", regional.Count(s.overdue))
		return
	case "activity":
		for _, a := range t.work {
			if a.ID != x.ID {
				continue
			}
			x.Owner, x.Lead, x.Responsible = a.Staff, a.Lead, a.StaffName
			if a.Partner != "" {
				x.Responsible = a.PartnerName
			}
			if s := t.byID[a.School]; s != nil {
				x.Name += ", " + s.Name
				x.Lead = s.Lead
			}
			add("Planned for", regional.When(a.Day))
			add("First planned for", regional.When(a.First))
			add("State", words1(a.Status))
			return
		}
		return
	case "country":
		if cd := r.Structure.Appointments; len(cd) > 0 {
			for _, a := range r.holdersOf(at.Region.ID, at.ID, orgstructure.CD) {
				x.Responsible = a.Name
			}
		}
	case "cluster":
		f.Cluster = x.ID
		if g := t.clusters[x.ID]; g != nil {
			x.Lead, x.Owner = g.Lead, g.Owner
			x.Responsible = lead(g.Lead)
			add("Schools", regional.Count(g.Schools))
			add("Last meeting", regional.When(g.Last))
			if n := len(g.Meetings); n > 0 {
				m := g.Meetings[n-1]
				add("Came to the last meeting", regional.Of(m.Came, max(m.Invited, m.Came)))
			}
		}
	case "district":
		f.District = x.ID
		counts := map[string]int{}
		for _, s := range t.schools {
			if s.DistrictID == x.ID && s.Lead != "" {
				counts[s.Lead]++
				if x.Lead == "" || counts[s.Lead] > counts[x.Lead] {
					x.Lead, x.Responsible = s.Lead, s.LeadName
				}
			}
		}
	case "staff":
		x.Responsible = x.Name
		f.Lead, f.Owner = x.Lead, x.Owner
		if x.Lead == "" {
			for _, s := range t.schools {
				if s.Owner == x.Owner {
					x.Lead = s.Lead
					break
				}
			}
		}
	case "partner":
		f.Partner, x.Responsible = x.ID, x.Name
	}
	all, _ := t.tallies(f, groupings[0])
	if x.Kind != "partner" {
		if all.Demand > 0 {
			add("Visits planned of those due", regional.Of(all.Covered, all.Demand))
		}
		add("Schools with a visit planned", regional.Of(all.WithVisit, all.WithVisit+all.NoVisit))
		add("Schools needing attention", regional.Count(all.Attention))
		if all.Core > 0 {
			add("Core schools on pace", regional.Of(all.OnPace, all.Core))
		}
		if all.CoreSet > 0 {
			add("Core packages complete", regional.Of(all.CoreComplete, all.CoreSet))
		}
		add("SSA change", signed(all.change()))
	}
	add("Done of what fell due", regional.Of(all.DueDone, all.Due))
	add("Activities overdue", regional.Count(all.Overdue))
}

// signed is a change with its sign.
func signed(v *float64) string {
	if v == nil {
		return regional.None
	}
	if *v > 0 {
		return "+" + regional.Decimal(v)
	}
	return regional.Decimal(v)
}

// words1 is a stored state as words.
func words1(s string) string { return desk.Upper1(strings.ReplaceAll(s, "_", " ")) }

// people are the active accounts with a role in a country.
func (r *reader) people(ctx ctxt, country string, roles ...string) ([]person, error) {
	return collect[person](ctx, r.q, "reading a country's staff", `SELECT u.id, COALESCE(u.name, ''), sp.id, u.active_role FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id AND u.is_active AND u.deleted_at IS NULL
 JOIN country_registry.country_alias al ON al.alias = sp.country WHERE sp.deleted_at IS NULL AND al.country_id::text = $1 AND u.active_role = ANY($2) ORDER BY u.name, u.id`, country, roles)
}

type person struct{ User, Name, Staff, Role string }

// team are the CCEOs a Program Lead supervises.
func (r *reader) team(ctx ctxt, lead string) ([]person, error) {
	return collect[person](ctx, r.q, "reading a team", `SELECT DISTINCT u.id, COALESCE(u.name, ''), sp.id, u.active_role FROM staff_supervisor_assignment a JOIN staff_profile sp ON sp.id = a.supervisee_id AND sp.deleted_at IS NULL
 JOIN "user" u ON u.id = sp.user_id AND u.is_active AND u.deleted_at IS NULL WHERE a.supervisor_id = $1 AND u.active_role = 'CCEO' ORDER BY 2, 1`, lead)
}

// year is the year a form is about.
func (c *call) year() string {
	if y := c.Query.Get("fy"); slices.Contains(schooldirectory.FYOptions(c.Now), y) {
		return y
	}
	return schooldirectory.OperationalFY(c.Now)
}

func inDays(n int, from time.Time) string { return from.AddDate(0, 0, n).Format(time.DateOnly) }
