// Package programlead is the Regional Program Lead's work over the
// countries: whether they plan, deliver and improve, what quality the work
// has, the follow-ups that go to a Country Director and come back answered,
// country reviews, coaching, good practices and the reports to the Regional
// Vice President (docs/migration/220-regional-program-lead.md).
//
// The position follows the countries' program work and manages nobody in it.
// Nothing here changes a target, a school, a score, a payment or anyone's
// performance rating: what has to change is asked of whoever may change it.
// Who a person is among these pages is decided by open, on every page and
// every save.
package programlead

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Root is where these pages live.
const Root = regional.Root + "/program"

// The country roles that meet here, as accounts name them.
const (
	roleCD   = "CountryDirector"
	roleACD  = "AssociateCountryDirector"
	roleLead = "Program Lead"
	roleCCEO = "CCEO"
	roleIA   = "ImpactAssessment"
	roleHR   = "HumanResources"
)

// place is a country and the region it is in.
type place struct {
	orgstructure.Country
	Region orgstructure.Region
}

// reader is one person as these pages know them.
type reader struct {
	*orgstructure.Access
	q     orgstructure.Querier
	p     auth.Principal
	today time.Time
	// home is the country of a country's own staff; empty outside a region.
	home place
	// elsewhere is whether a country keeps its records in another copy; nil
	// where this copy holds every country.
	elsewhere func(place) bool
}

// open is the person as these pages know them, in this copy.
func (s *Service) open(ctx context.Context, q orgstructure.Querier, p auth.Principal) (*reader, error) {
	r, err := open(ctx, q, p, s.region.Today())
	if err == nil {
		r.elsewhere = s.elsewhere
	}
	return r, err
}

func open(ctx context.Context, q orgstructure.Querier, p auth.Principal, today time.Time) (*reader, error) {
	access, err := orgstructure.Resolve(ctx, q, p, today)
	if err != nil {
		return nil, err
	}
	r := &reader{Access: access, q: q, p: p, today: today}
	if p.InActingAppointment || p.UserID == "" {
		return r, nil
	}
	var country string
	if err := q.QueryRow(ctx, `SELECT COALESCE((SELECT al.country_id::text FROM staff_profile sp JOIN country_registry.country_alias al ON al.alias = sp.country WHERE sp.user_id = $1 AND sp.deleted_at IS NULL ORDER BY sp.id LIMIT 1), '')`,
		p.UserID).Scan(&country); err != nil {
		return nil, fmt.Errorf("programlead: reading who asks: %w", err)
	}
	r.home, _ = r.placeOf(country)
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

func (r *reader) nameOf(countryID string) string {
	p, _ := r.placeOf(countryID)
	return p.Name
}

// holds is whether they hold a regional permission over the country.
func (r *reader) holds(country, permission string) bool {
	at, ok := r.placeOf(country)
	return ok && !r.far(at) && slices.ContainsFunc(r.Countries(at.Region.ID, permission), func(c orgstructure.Country) bool { return c.ID == country })
}

// watches is whether they read the country's program work here.
func (r *reader) watches(country string) bool { return r.holds(country, orgstructure.Programs) }

// leads is whether they are the Regional Program Lead over the country.
func (r *reader) leads(country string) bool { return r.holds(country, orgstructure.ProgramsLead) }

// covers is whether they are the Regional Program Lead over the country,
// one that keeps its own copy included: its records are not here, but it is
// still theirs to follow and to call.
func (r *reader) covers(country string) bool {
	at, ok := r.placeOf(country)
	return ok && slices.ContainsFunc(r.Countries(at.Region.ID, orgstructure.ProgramsLead), func(c orgstructure.Country) bool { return c.ID == country })
}

// leadsRegion is the same, for what belongs to a whole region.
func (r *reader) leadsRegion(region string) bool { return r.May(region, orgstructure.ProgramsLead) }

// directs is whether they are the Country Director, or the Associate one
// given the country.
func (r *reader) directs(country string) bool {
	if r.p.InActingAppointment || country == "" {
		return false
	}
	for _, a := range r.Held {
		if (a.Position.Key == orgstructure.CD || a.Position.Key == orgstructure.ACD) && slices.ContainsFunc(a.Countries, func(c orgstructure.Country) bool { return c.ID == country }) {
			return true
		}
	}
	return false
}

// works is whether they work in the country in one of the roles.
func (r *reader) works(country string, roles ...string) bool {
	return !r.p.InActingAppointment && country != "" && r.home.ID == country && slices.Contains(roles, r.p.ActiveRole)
}

// far is whether a country's records are in another copy of Edify, where
// nothing can be saved or listed from here.
func (r *reader) far(p place) bool { return r.elsewhere != nil && r.elsewhere(p) }

// places are the countries a test admits, those of the person's own region
// first.
func (r *reader) places(admits func(string) bool) []place {
	out := []place{}
	for _, x := range r.Structure.Regions {
		for _, c := range x.Countries {
			if at := (place{c, x}); !r.far(at) && admits(c.ID) {
				out = append(out, at)
			}
		}
	}
	rank := func(p place) int {
		if _, held := r.Position(p.Region.ID); held {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b place) int { return rank(a) - rank(b) })
	return out
}

func (r *reader) anywhere(admits func(string) bool) bool { return len(r.places(admits)) > 0 }

// holdersOf are who holds a position over a country (or, with none, over the
// region), to be asked or told.
func (r *reader) holdersOf(region, country, position string) []orgstructure.Appointment {
	out := []orgstructure.Appointment{}
	for _, a := range r.Structure.Appointments {
		if a.RegionID == region && a.Position.Key == position && a.Working && a.UserID != "" &&
			(country == "" || slices.ContainsFunc(a.Countries, func(c orgstructure.Country) bool { return c.ID == country })) {
			out = append(out, a)
		}
	}
	return out
}

func usersOf(list []orgstructure.Appointment) []string {
	out := []string{}
	for _, a := range list {
		if !slices.Contains(out, a.UserID) {
			out = append(out, a.UserID)
		}
	}
	return out
}

func idsOf(list []place) []string {
	out := make([]string, len(list))
	for i, p := range list {
		out[i] = p.ID
	}
	return out
}

func fail(what string, err error) error { return fmt.Errorf("programlead: %s: %w", what, err) }

// ctxt is a context, or a save's call, which is one.
type ctxt = context.Context

var zone = regional.Zone
