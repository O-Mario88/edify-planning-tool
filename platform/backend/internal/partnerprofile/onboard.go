package partnerprofile

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnercapabilities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Added is a partner organisation just added, as its audit row records it.
type Added struct {
	ID, Name, Email, Region string
	Regions                 []string
}

// Onboard is partners.services.onboard: the organisation's record and
// nothing else, inactive and waiting for its logins. The caller has checked
// who may add one.
func Onboard(ctx context.Context, tx pgx.Tx, db schooldirectory.Querier, p auth.Principal, given map[string]string, now time.Time) (Added, error) {
	v, none := values(given), Added{}
	name := v.text("name")
	if name == "" {
		return none, &Refused{"Partner organisation name is required."}
	}
	var same bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM partner WHERE upper(name) = upper($1) AND deleted_at IS NULL)`, name).Scan(&same); err != nil {
		return none, fmt.Errorf("partnerprofile: reading the partners' names: %w", err)
	}
	if same {
		return none, refuse("A partner organisation named '%s' already exists.", name)
	}
	role := or(v.text("partner_role"), "delivery")
	if !rules.PartnerRoles.has(role) {
		return none, &Refused{"Choose Delivery Partner or Loan Partner."}
	}
	pt := partner{id: cuid.New(), name: name, role: role, contact: v.text("contact_person"), email: strings.ToLower(v.text("email")), phone: v.text("phone")}
	made := Added{ID: pt.id, Name: name, Email: pt.email, Regions: []string{}}
	for _, r := range v.list("region_names") {
		if !slices.ContainsFunc(made.Regions, func(x string) bool { return strings.EqualFold(x, r) }) {
			made.Regions = append(made.Regions, r)
		}
	}
	if len(made.Regions) > 0 {
		made.Region = made.Regions[0]
	}
	groups, err := partnercapabilities.Groups(ctx, db, rules.Interventions)
	if err != nil {
		return none, err
	}
	interventions, codes := partnercapabilities.Selected(groups, v.list("ssa_interventions"), v.list("activity_codes"))
	first := ""
	if i := slices.IndexFunc(interventions, rules.Interventions.has); i >= 0 {
		first = interventions[i]
	}
	if _, err := tx.Exec(ctx, `SELECT gateway_partner_profile.add($1, $2, $3, $4)`, pt.id, name, p.UserID, now); err != nil {
		return none, fmt.Errorf("partnerprofile: adding the partner: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT gateway_partner_profile.save_contact($1, $2, $3, $4, $5, $6, $7)`, pt.id, pt.contact, pt.email, pt.phone, v.text("notes"),
		named(v.list("expertise")), now); err != nil {
		return none, fmt.Errorf("partnerprofile: saving the partner's contact: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT gateway_partner_profile.save_directory($1, $2, $3, $4, $5, $6, $7, $8)`, pt.id, name, role, made.Regions, orNil(made.Region),
		orNil(first), interventions, codes); err != nil {
		return none, fmt.Errorf("partnerprofile: saving what the partner does: %w", err)
	}
	if role == roleLoan {
		return made, linkLender(ctx, tx, p, pt, now)
	}
	return made, nil
}

// named is _expertise_list: each name once, whatever its case.
func named(list []string) []string {
	kept := []string{}
	for _, item := range list {
		if !slices.ContainsFunc(kept, func(k string) bool { return strings.EqualFold(k, item) }) {
			kept = append(kept, item)
		}
	}
	return kept
}
