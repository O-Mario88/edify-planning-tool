// Package edtech is education technology across the countries: the Project
// Coordinators' plans and their approval, the regional strategy, what is
// confirmed in schools, the vendors and how schools pay, staff skills,
// stories, and the reports that come from it all
// (docs/migration/193-regional-edtech-lead.md).
//
// Four offices meet here. The Project Coordinator who runs a country's
// EdTech project plans and records; Impact Assessment confirms; the
// Regional EdTech Lead approves a country's plan first and leads the region;
// the Regional Vice President approves after. Who a person is among them is
// decided by open, on every page and every save.
package edtech

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Root is where the EdTech pages live.
const Root = "/edtech"

// The country roles that meet here, as accounts name them.
const (
	roleCoordinator = "ProjectCoordinator"
	roleIA          = "ImpactAssessment"
	roleCD          = "CountryDirector"
	roleACD         = "AssociateCountryDirector"
	rolePL          = "Program Lead"
	roleCCEO        = "CCEO"
	roleBTO         = "BusinessTransformationOfficer"
)

// Approver kinds.
const (
	approvesStrategy = "coo"
	approvesStories  = "stories"
)

// place is a country and the region it is in.
type place struct {
	orgstructure.Country
	Region orgstructure.Region
}

// reader is one person as the EdTech pages know them.
type reader struct {
	*orgstructure.Access
	q     orgstructure.Querier
	p     auth.Principal
	today time.Time
	// home is the country of a country's own staff; empty outside a region.
	home place
	// coordinates is whether they run the country's EdTech project.
	coordinates bool
	approves    map[string]bool
}

// open reads who a person is.
func open(ctx context.Context, q orgstructure.Querier, p auth.Principal, today time.Time) (*reader, error) {
	access, err := orgstructure.Resolve(ctx, q, p, today)
	if err != nil {
		return nil, err
	}
	r := &reader{Access: access, q: q, p: p, today: today, approves: map[string]bool{}}
	if p.InActingAppointment || p.UserID == "" {
		return r, nil
	}
	var country string
	var kinds []string
	if err := q.QueryRow(ctx, `SELECT COALESCE((SELECT al.country_id::text FROM staff_profile sp JOIN country_registry.country_alias al ON al.alias = sp.country WHERE sp.user_id = $1 AND sp.deleted_at IS NULL ORDER BY sp.id LIMIT 1), ''),
  $3 AND EXISTS (SELECT 1 FROM project j JOIN staff_profile m ON m.id = j.manager_staff_id WHERE m.user_id = $1 AND j.deleted_at IS NULL AND j.status NOT IN ('closed', 'cancelled', 'archived') AND `+regional.EdTechProject+`),
  ARRAY(SELECT a.kind::text FROM edtech.approver a WHERE a.user_id = $1 AND a.ended_at IS NULL AND a.starts_on <= $2::date AND (a.ends_on IS NULL OR a.ends_on >= $2::date))`,
		p.UserID, today, p.ActiveRole == roleCoordinator).Scan(&country, &r.coordinates, &kinds); err != nil {
		return nil, fmt.Errorf("edtech: reading who asks: %w", err)
	}
	r.home, _ = r.placeOf(country)
	for _, k := range kinds {
		r.approves[k] = true
	}
	return r, nil
}

// placeOf is a country in the region it is in today.
func (r *reader) placeOf(countryID string) (place, bool) {
	for _, x := range r.Structure.Regions {
		for _, c := range x.Countries {
			if c.ID == countryID && countryID != "" {
				return place{c, x}, true
			}
		}
	}
	return place{}, false
}

// is whether the person works in one of the roles, in the country.
func (r *reader) is(country string, roles ...string) bool {
	if !slices.Contains(roles, r.p.ActiveRole) || country == "" {
		return false
	}
	if r.p.ActiveRole == roleACD {
		for _, h := range r.Held {
			if slices.ContainsFunc(h.Countries, func(c orgstructure.Country) bool { return c.ID == country }) {
				return true
			}
		}
		return false
	}
	return r.home.ID == country
}

// plans is whether the person plans and records the country's EdTech work.
func (r *reader) plans(country string) bool { return r.coordinates && r.home.ID == country }

// confirms is whether they confirm what someone else recorded there.
func (r *reader) confirms(country, recorder string) bool {
	return r.is(country, roleIA) && recorder != r.p.UserID
}

// leadsIn and vpIn are the two regional approvals, over the country.
func (r *reader) leadsIn(country string) bool { return r.holds(country, orgstructure.EdTechManage) }

func (r *reader) vpIn(country string) bool { return r.holds(country, orgstructure.EdTechApprove) }

func (r *reader) holds(country, permission string) bool {
	at, ok := r.placeOf(country)
	return ok && slices.ContainsFunc(r.Countries(at.Region.ID, permission), func(c orgstructure.Country) bool { return c.ID == country })
}

// watches is whether they read the country's EdTech figures.
func (r *reader) watches(country string) bool {
	return r.holds(country, orgstructure.EdTech) || r.plans(country) || r.is(country, roleIA, roleCD, roleACD)
}

// trades is whether they read the country's vendors and financing.
func (r *reader) trades(country string) bool {
	return r.watches(country) || r.holds(country, orgstructure.Business)
}

// meets is whether they take part in the country's review.
func (r *reader) meets(country string) bool { return r.watches(country) || r.is(country, rolePL) }

// attends is whether EdTech asks anything of them in the country.
func (r *reader) attends(country string) bool { return r.meets(country) || r.lends(country) }

// runsOnline is whether they run the region's online training, and so
// review what its trainers use.
func (r *reader) runsOnline(country string) bool {
	at, ok := r.placeOf(country)
	return ok && r.May(at.Region.ID, orgstructure.OnlineManage)
}

// places are the countries a test admits, those of the person's own region
// or country first.
func (r *reader) places(admits func(string) bool) []place {
	out := []place{}
	for _, x := range r.Structure.Regions {
		for _, c := range x.Countries {
			if admits(c.ID) {
				out = append(out, place{c, x})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b place) int {
		_, ha := r.Position(a.Region.ID)
		_, hb := r.Position(b.Region.ID)
		switch {
		case ha == hb:
			return 0
		case ha:
			return -1
		}
		return 1
	})
	return out
}

// anywhere is whether a test admits any country.
func (r *reader) anywhere(admits func(string) bool) bool { return len(r.places(admits)) > 0 }

// regionsWith are the regions where they hold a permission.
func (r *reader) leading() []orgstructure.Region { return r.Regions(orgstructure.EdTechManage) }

// people are an office's holders, to be told.
type office struct {
	role, country string
}

const (
	officeLead        = "lead"
	officeVP          = "rvp"
	officeOnline      = "online"
	officeCoordinator = "coordinator"
)

// holders are who holds an office for a country (or, with none, a region).
func (r *reader) holders(ctx context.Context, o office, region string) ([]string, error) {
	permission := map[string]string{officeLead: orgstructure.EdTechManage, officeVP: orgstructure.EdTechApprove, officeOnline: orgstructure.OnlineManage}[o.role]
	if permission != "" {
		out := []string{}
		add := func(id string) {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		for _, a := range r.Structure.Appointments {
			if a.RegionID == region && r.Structure.May(a, permission) {
				add(a.UserID)
				for _, d := range r.Structure.Delegations {
					if d.From == a.UserID && d.RegionID == region && slices.Contains(d.Permissions, permission) {
						add(d.To)
					}
				}
			}
		}
		return out, nil
	}
	sql, args := `SELECT DISTINCT u.id FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL JOIN country_registry.country_alias al ON al.alias = sp.country
 WHERE u.is_active AND u.deleted_at IS NULL AND u.roles @> ARRAY[$1::varchar] AND al.country_id::text = $2 ORDER BY 1`, []any{o.role, o.country}
	switch o.role {
	case approvesStrategy, approvesStories:
		sql, args = `SELECT DISTINCT a.user_id FROM edtech.approver a JOIN "user" u ON u.id = a.user_id AND u.is_active AND u.deleted_at IS NULL WHERE a.kind = $1 AND a.ended_at IS NULL AND a.starts_on <= $2::date
 AND (a.ends_on IS NULL OR a.ends_on >= $2::date) ORDER BY 1`, []any{o.role, r.today}
	case officeCoordinator:
		sql, args = `SELECT DISTINCT u.id FROM project j JOIN staff_profile m ON m.id = j.manager_staff_id AND m.deleted_at IS NULL JOIN "user" u ON u.id = m.user_id AND u.is_active AND u.deleted_at IS NULL AND u.roles @> ARRAY['ProjectCoordinator'::varchar]
 JOIN country_registry.country_alias al ON al.alias = m.country WHERE j.deleted_at IS NULL AND j.status NOT IN ('closed', 'cancelled', 'archived') AND `+regional.EdTechProject+` AND al.country_id::text = $1 ORDER BY 1`, []any{o.country}
	}
	rows, err := r.q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("edtech: reading who holds an office: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
