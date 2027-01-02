package schooldesk

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/dataquality"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

// The Duplicate Review Queue's Mark as Unique (duplicate_review_view): the
// school is its own, and its open duplicate issue closes with that.

func duplicateRoutes() []desk.Route {
	return []desk.Route{{Path: dataquality.DuplicatesPath + "/([^/]+)/unique", Gate: dataquality.DuplicatesPath, Drawer: uniqueDrawer, Save: markUnique}}
}

func suspected(c *desk.Call) (*school, error) {
	var id string
	found, err := c.One(`SELECT school_id FROM data_quality_issue WHERE id = $1 AND issue_type = 'duplicate_risk' AND status = 'open'`, []any{c.Args[0]}, &id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, desk.Refuse("This duplicate risk is no longer open.")
	}
	sc, err := read(c, id)
	if err == nil && sc == nil {
		err = desk.Refuse("School not found.")
	}
	return sc, err
}

func uniqueDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	sc, err := suspected(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Mark "+sc.Name+" as unique", "School ID "+sc.Code, "Mark as Unique",
		desk.Line("The school is recorded as its own, not a copy of another, and the duplicate issue is closed.")), nil
}

func markUnique(c *desk.Call) (desk.Answer, error) {
	sc, err := suspected(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`SELECT gateway_desk.save_school($1, $2, true, $3)`, sc.ID, map[string]any{"duplicate_status": "not_duplicate"}, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "School '" + sc.Name + "' marked as unique. Duplicate issue resolved."}, nil
}

// Register adds a school an imported SSA row names: an active Client school
// no one holds yet (unmatched_ssa_queue_view, create_school).
func (s *Service) Register(c *desk.Call, code, name, district, region string) (string, error) {
	id := cuid.New()
	_, err := c.Exec(`SELECT gateway_desk.add_school($1, $2, $3)`, id, map[string]any{"school_id": code, "name": name, "region_id": orNull(region),
		"district_id": district, "school_type": "client"}, c.Now)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return "", desk.Refuse("School ID %s already exists. Link the row to that school instead.", code)
	}
	if err != nil {
		return "", err
	}
	return id, country.PlaceSchools(c, c.Tx(), []string{id}, "import", c.Person.UserID)
}
