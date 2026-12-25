package ssadesk

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The Unmatched SSA queue's four decisions on an imported row no school
// matched (unmatched_ssa_queue_view, ssa.unmatched_service): link it to a
// school, make the school it names, hold it, or ignore it.

// Schools adds a school to the directory (internal/schooldesk).
type Schools interface {
	// Register adds an active Client school no one holds yet, and answers its
	// id.
	Register(c *desk.Call, code, name, district, region string) (string, error)
}

const unmatchedSchools = iapages.UnmatchedPath + "/schools"

func (s *Service) unmatchedRoutes() []desk.Route {
	of := func(step string, drawer func(*desk.Call) (*screensv1.PageDrawer, error), save func(*desk.Call) (desk.Answer, error)) desk.Route {
		return desk.Route{Path: iapages.UnmatchedPath + "/([^/]+)/" + step, Gate: iapages.UnmatchedPath, Drawer: drawer, Save: save}
	}
	return []desk.Route{
		of("link", linkDrawer, s.link),
		of("create-school", createDrawer, s.create),
		of("hold", settleDrawer("Hold this SSA row", "It stays in the queue, marked as held, until someone links it or ignores it.", "Hold"), rest("hold", "Unmatched SSA record held for review.")),
		of("ignore", settleDrawer("Ignore this SSA row", "It leaves the queue and its scores are not recorded for any school. This cannot be undone here.", "Ignore"),
			rest("ignored", "Unmatched SSA record marked as ignored.")),
	}
}

func offerUnmatched(d *desk.Desk) {
	d.Offer(unmatchedSchools, iapages.UnmatchedPath, func(c *desk.Call, typed string) (desk.Choices, error) {
		scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
		if err != nil {
			return nil, err
		}
		found, err := schooldirectory.LookUp(c, c.Pool, scope, typed)
		return desk.Choices(found), err
	})
}

// imported is a row of the queue still waiting for a decision.
type imported struct {
	ID, Code, Name, District, Day, Scores, Status, Suggested string
}

func (r imported) title() string {
	if r.Name != "" {
		return r.Name
	}
	return "School ID " + r.Code
}

// waiting is the row, when this person's country holds it and nobody has
// decided it yet; a save keeps it to itself.
func waiting(c *desk.Call) (*imported, schooldirectory.Scope, error) {
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, scope, err
	}
	args := []any{c.Args[0]}
	reach := iapages.UnmatchedReach(scope, &args)
	lock := ""
	if c.Tx() != nil {
		lock = " FOR UPDATE OF u"
	}
	rows, err := desk.Rows[imported](c, `SELECT u.id, u.school_id, COALESCE(u.school_name_raw, ''), COALESCE(u.district_raw, ''), COALESCE(u.date_of_ssa, ''),
  COALESCE(u.scores::text, '{}'), u.status, COALESCE((SELECT ss.school_id FROM school ss WHERE ss.id = u.suggested_school_id), '')
 FROM unmatched_ssa_record u WHERE u.id = $1 AND `+reach+lock, args...)
	if err != nil {
		return nil, scope, err
	}
	if len(rows) == 0 {
		return nil, scope, desk.Refuse("Unmatched SSA record not found.")
	}
	if !desk.Among(rows[0].Status, "pending", "hold") {
		return nil, scope, desk.Refuse("This SSA record is already %s.", rows[0].Status)
	}
	return &rows[0], scope, nil
}

func linkDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	r, _, err := waiting(c)
	if err != nil {
		return nil, err
	}
	help := "Type at least two characters of the School ID or name, then select the matching directory record."
	if r.Suggested != "" {
		help = "The importer suggests this school. " + help
	}
	return desk.Form("Link "+r.title(), "Imported with School ID "+r.Code, "Link",
		desk.Field(&desk.F{Name: "school_id", Label: "School", Kind: "text", Required: true, Value: r.Suggested, Placeholder: "Type or select a School ID",
			Help: help, ReloadsPath: unmatchedSchools}),
		desk.Line("The imported scores are recorded for that school and count once a different verifier confirms them.")), nil
}

func createDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	r, scope, err := waiting(c)
	if err != nil {
		return nil, err
	}
	code, where, err := placeOf(c, r, scope)
	if err != nil {
		return nil, err
	}
	return desk.Form("Create "+r.nameOr(code), "", "Create School", desk.Facts("School ID", code, "District", where.Name),
		desk.Line("The school is added to the directory as a Client school with no holder yet, and the imported scores are recorded for it.")), nil
}

func (r imported) nameOr(code string) string {
	if r.Name != "" {
		return r.Name
	}
	return "School " + code
}

func settleDrawer(title, text, submit string) func(*desk.Call) (*screensv1.PageDrawer, error) {
	return func(c *desk.Call) (*screensv1.PageDrawer, error) {
		r, _, err := waiting(c)
		if err != nil {
			return nil, err
		}
		return desk.Form(title, r.title(), submit, desk.Line(text)), nil
	}
}

func rest(status, said string) func(*desk.Call) (desk.Answer, error) {
	return func(c *desk.Call) (desk.Answer, error) {
		r, _, err := waiting(c)
		if err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: said}, r.become(c, status)
	}
}

func (r imported) become(c *desk.Call, status string) error {
	if _, err := c.Exec(`UPDATE unmatched_ssa_record SET status = $2, updated_at = $3 WHERE id = $1`, r.ID, status, c.Now); err != nil {
		return err
	}
	return c.Audit("ssa.unmatched_"+status, "UnmatchedSSARecord", r.ID, map[string]any{"schoolIdRaw": r.Code})
}

func (s *Service) link(c *desk.Call) (desk.Answer, error) {
	r, scope, err := waiting(c)
	if err != nil {
		return desk.Answer{}, err
	}
	sc, err := one(c, `school_id = $1 AND deleted_at IS NULL`, c.Values.Text("school_id"))
	if err != nil {
		return desk.Answer{}, err
	}
	in := false
	if sc != nil {
		if in, err = schooldirectory.InReach(c, c.Pool, scope, sc.ID); err != nil {
			return desk.Answer{}, err
		}
	}
	if !in {
		return desk.Answer{}, desk.Refuse(unlisted)
	}
	if err := s.bring(c, r, *sc); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Successfully matched SSA report to '" + sc.Name + "'."}, nil
}

func (s *Service) create(c *desk.Call) (desk.Answer, error) {
	r, scope, err := waiting(c)
	if err != nil {
		return desk.Answer{}, err
	}
	code, where, err := placeOf(c, r, scope)
	if err != nil {
		return desk.Answer{}, err
	}
	name := r.nameOr(code)
	id, err := s.Schools.Register(c, code, name, where.ID, where.Region)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := s.bring(c, r, school{ID: id, Code: code, Name: name, Status: "active"}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Successfully created school '" + name + "' and matched SSA."}, nil
}

// bring records the row's scores for the school and closes the row.
func (s *Service) bring(c *desk.Call, r *imported, sc school) error {
	given, err := r.scores()
	if err != nil {
		return err
	}
	day, err := r.day(c)
	if err != nil {
		return err
	}
	if _, _, err := s.record(c, sc, day, given, "", ""); err != nil {
		return err
	}
	return r.become(c, "matched")
}

// scores are the eight the file gave. The importer's own notes on the row
// (_fy) are not scores.
func (r imported) scores() (map[string]float64, error) {
	var given map[string]any
	if err := json.Unmarshal([]byte(r.Scores), &given); err != nil {
		return nil, desk.Refuse("The scores of this row cannot be read. Ignore it and enter them on the school.")
	}
	out := map[string]float64{}
	for k, v := range given {
		if strings.HasPrefix(k, "_") {
			continue
		}
		n, ok := v.(float64)
		if text, typed := v.(string); typed {
			parsed, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
			n, ok = parsed, err == nil
		}
		switch {
		case !ok || math.IsNaN(n):
			return nil, desk.Refuse("Score for %s must be numeric.", k)
		case n < 0 || n > 10:
			return nil, desk.Refuse("Score for %s must be between 0 and 10.", k)
		case !Interventions.Has(k):
			return nil, desk.Refuse("All 8 intervention scores are required.")
		}
		out[k] = n
	}
	if len(out) != len(Interventions) {
		return nil, desk.Refuse("All 8 intervention scores are required.")
	}
	return out, nil
}

// day is the assessment date the file gave, else today.
func (r imported) day(c *desk.Call) (time.Time, error) {
	if r.Day == "" {
		return c.Today(), nil
	}
	for _, form := range []string{time.DateOnly, time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05.999999999Z07:00"} {
		at, err := time.ParseInLocation(form, r.Day, c.Zone)
		if err != nil {
			continue
		}
		at = at.In(c.Zone)
		return time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC), nil
	}
	return time.Time{}, desk.Refuse("The assessment date of this row, %s, cannot be read. Ignore it and enter the scores on the school.", r.Day)
}

type spot struct{ ID, Name, Region string }

// placeOf is the School ID and the district a school made from the row would
// have. The district is never guessed.
func placeOf(c *desk.Call, r *imported, scope schooldirectory.Scope) (string, spot, error) {
	code := strings.Map(func(x rune) rune {
		if x >= '0' && x <= '9' {
			return x
		}
		return -1
	}, r.Code)
	if code == "" {
		return "", spot{}, desk.Refuse("Cannot create school: raw school ID must contain numeric digits.")
	}
	if r.District != "" {
		country := ""
		if scope.CountryScope {
			country = scope.Country
		}
		rows, err := desk.Rows[spot](c, `SELECT d.id, d.name, d.region_id FROM district d JOIN region g ON g.id = d.region_id
 WHERE strpos(upper(d.name), upper($1)) > 0 AND ($2 = '' OR g.country = $2) ORDER BY upper(d.name) <> upper($1), d.name, d.id LIMIT 1`, r.District, country)
		if err != nil {
			return "", spot{}, err
		}
		if len(rows) > 0 {
			return code, rows[0], nil
		}
	}
	named := r.District
	if named == "" {
		named = "—"
	}
	return "", spot{}, desk.Refuse("Cannot create school: district '%s' does not match any District in the directory. Create or correct the district first, then retry.", named)
}
