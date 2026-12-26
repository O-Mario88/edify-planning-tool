// Package ssadesk is the School Self-Assessment scores people enter and
// decide, saved through Go: Enter SSA Score on a school's profile, Add SSA
// Score, and the verification queue's Confirm and Return (apps.ssa.services
// and the SSA views).
package ssadesk

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssaverify"
)

const (
	queuePath  = "/ssa/verification/"
	manualPath = "/ssa/manual/"
	leadRole   = "Program Lead"
	iaRole     = "ImpactAssessment"
	yearHeld   = "uniq_live_ssa_school_fy"

	uploadOnly  = "Only Impact Assessment and administrators upload official SSA scores."
	iaOnly      = "Only Impact Assessment may confirm or return an SSA record."
	entryOnly   = "Only a CCEO, a Programme Lead or Impact Assessment enters SSA scores."
	outOfScope  = "This school is not in your scope."
	notFound    = "SSA record not found."
	notSchool   = "School not found."
	unlisted    = "Select a school from the directory using its exact School ID."
	oneAYear    = "To correct it, a verifier returns the record to its collector; it is corrected in place, never added again."
	allEight    = "All eight intervention scores, 0 to 10. They count once a verifier other than you confirms them."
	needsReason = "Say what needs correcting before returning the SSA."
)

// Interventions are the eight, in their canonical order.
var Interventions = desk.Choices{{"christlike_behaviour", "Christlike Behaviour"}, {"exposure_to_word_of_god", "Exposure to the Word of God"},
	{"financial_health", "Financial Health"}, {"leadership", "Leadership"}, {"government_requirement", "Government Requirements"},
	{"learning_environment", "Learning Environment"}, {"teaching_environment", "Teacher's Environment"}, {"enrolment", "Enrolment"}}

var collecting = []string{"ssa_activity", "baseline_ssa_visit", "school_visit_ssa_collection", "partner_ssa_collection"}

// Service makes the saves.
type Service struct{ Schools Schools }

// Routes are the SSA paths.
func (s *Service) Routes() []desk.Route {
	return append(s.unmatchedRoutes(), []desk.Route{
		{Path: `/schools/([^/]+)/ssa-entry`, Gate: "/schools/x", Drawer: s.entryDrawer, Save: s.enter},
		{Path: "/ssa/manual", Form: manualPath, Save: s.manual},
		{Path: `/ssa/verification/([^/]+)/verify`, Gate: queuePath, Save: s.verify,
			Drawer: desk.Confirm("Confirm SSA Scores", "", "The scores count for the school from now: its status, its Core package and its projects read them.", "Confirm Scores")},
		{Path: `/ssa/verification/([^/]+)/return-drawer`, Gate: queuePath, Drawer: s.returnDrawer, Save: s.giveBack},
	}...)
}

// Draw adds the queue's Confirm beside its Return.
func (s *Service) Draw(d *desk.Desk) {
	d.Draw("/ssa/verification", func(_ *desk.Call, page *screensv1.GetPageResponse) error {
		desk.Tables(page, func(t *screensv1.PageTable) {
			for _, row := range t.GetRows() {
				for _, cell := range row.GetCells() {
					for i, a := range cell.GetActions() {
						if id, ok := strings.CutSuffix(a.GetHref(), "/return-drawer"); ok {
							cell.Actions = slices.Insert(cell.Actions, i, desk.Menu("Confirm", id+"/verify"))
							break
						}
					}
				}
			}
		})
		return nil
	})
}

// MayEnter is whether the role enters a school's SSA scores.
func MayEnter(role string) bool { return desk.Among(role, "CCEO", leadRole, iaRole) }

// Offer registers the directory's schools the manual entry and the unmatched
// rows look up.
func (s *Service) Offer(d *desk.Desk) {
	offerUnmatched(d)
	d.Offer("/ssa/manual/schools", manualPath, func(c *desk.Call, typed string) (desk.Choices, error) {
		if !MayEnter(c.Person.ActiveRole) {
			return nil, desk.Refuse(entryOnly)
		}
		scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
		if err != nil {
			return nil, err
		}
		found, err := schooldirectory.LookUp(c, c.Pool, scope, typed)
		return desk.Choices(found), err
	})
}

// school is the school the scores are for.
type school struct {
	ID, Code, Name, Status string
	Deleted                *time.Time
}

func (x school) closed() bool {
	return x.Status == "temporarily_closed" || x.Status == "permanently_closed"
}

const schoolSQL = `SELECT id, school_id, name, operational_status, deleted_at FROM school WHERE `

func one(c *desk.Call, where string, args ...any) (*school, error) {
	rows, err := desk.Rows[school](c, schoolSQL+where, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func (s *Service) mayEnter(c *desk.Call) (*school, error) {
	sc, err := one(c, `id = $1 AND deleted_at IS NULL`, c.Args[0])
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return nil, desk.Refuse(notSchool)
	}
	if !MayEnter(c.Person.ActiveRole) {
		return nil, desk.Refuse(entryOnly)
	}
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, err
	}
	in, err := schooldirectory.InReach(c, c.Pool, scope, sc.ID)
	if err != nil {
		return nil, err
	}
	if sc.closed() || !in {
		return nil, desk.Refuse(outOfScope)
	}
	return sc, nil
}

// held is the record holding a school's year.
type held struct {
	Average *float64
	Day     time.Time
	Status  string
}

func holding(c *desk.Call, schoolID, fy string) (*held, error) {
	rows, err := desk.Rows[held](c, `SELECT average_score, date_of_ssa, verification_status FROM ssa_record WHERE school_id = $1 AND fy = $2
  AND deleted_at IS NULL AND verification_status IN ('pending', 'confirmed') ORDER BY (verification_status <> 'confirmed'), date_of_ssa DESC LIMIT 1`, schoolID, fy)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func yearNow(c *desk.Call) string { return schooldirectory.OperationalFY(c.Today()) }

func taken(fy string) string {
	return "SSA already exists for this school for FY" + fy + ". The record was not added."
}

func (s *Service) entryDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	sc, err := s.mayEnter(c)
	if err != nil {
		return nil, err
	}
	fy := yearNow(c)
	title, under := "Enter SSA Score", sc.Name+" · FY"+fy
	h, err := holding(c, sc.ID, fy)
	if err != nil {
		return nil, err
	}
	if h != nil {
		average := "—"
		if h.Average != nil && *h.Average != 0 {
			average = strconv.FormatFloat(*h.Average, 'f', 1, 64)
		}
		return desk.Informs(title, under, desk.Note("SSA already entered for FY"+fy+". A school has one SSA a financial year.", "info"),
			desk.Facts("Average score", average, "Assessment date", h.Day.In(c.Zone).Format("2 Jan 2006"), "Status", desk.Upper1(h.Status)), desk.Line(oneAYear)), nil
	}
	visit := c.Query.Get("activity")
	items := []*desk.Item{desk.Line(allEight)}
	if visit != "" {
		items = append(items, desk.Field(&desk.F{Name: "activity", Kind: "hidden", Value: visit}))
	}
	first, today := firstDay(fy).Format(time.DateOnly), c.Today().Format(time.DateOnly)
	items = append(items, desk.Field(&desk.F{Name: "date_of_ssa", Label: "Assessment date", Kind: "date", Value: today, Required: true,
		Help: "A day in FY" + fy + ", up to today.", MinDate: first, MaxDate: today}))
	return desk.Form(title, under, "Save SSA", append(items, scoreItems()...)...), nil
}

func scoreItems() []*desk.Item {
	items := make([]*desk.Item, 0, len(Interventions))
	for _, iv := range Interventions {
		low, high, step := 0.0, 10.0, 0.1
		items = append(items, desk.Field(&desk.F{Name: "score_" + iv[0], Label: iv[1], Kind: "number", Required: true, Placeholder: "0–10", Min: &low, Max: &high, Step: &step}))
	}
	return items
}

func firstDay(fy string) time.Time {
	year, _ := strconv.Atoi(fy)
	return time.Date(year-1, time.October, 1, 0, 0, 0, 0, time.UTC)
}

// scores are the form's eight, or what is wrong with them.
func scores(v desk.Values) (map[string]float64, error) {
	out := map[string]float64{}
	for _, iv := range Interventions {
		raw := v.Text("score_" + iv[0])
		if raw == "" {
			return nil, desk.Refuse("%s: This field is required.", iv[1])
		}
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, desk.Refuse("%s: Enter a number.", iv[1])
		}
		if n < 0 || n > 10 {
			return nil, desk.Refuse("%s: Enter a score from 0 to 10.", iv[1])
		}
		if math.Abs(n*10-math.Round(n*10)) > 1e-9 {
			return nil, desk.Refuse("%s: Ensure that there are no more than 1 decimal place.", iv[1])
		}
		out[iv[0]] = n
	}
	return out, nil
}

func (s *Service) enter(c *desk.Call) (desk.Answer, error) {
	sc, err := s.mayEnter(c)
	if err != nil {
		return desk.Answer{}, err
	}
	fy, visit := yearNow(c), ""
	if asked := c.Values.Text("activity"); asked != "" {
		if _, err := c.One(`SELECT id FROM activity WHERE id = $1 AND school_id = $2 AND deleted_at IS NULL
  AND (ssa_collection_expected OR purpose_type = 'ssa_support' OR activity_type = ANY ($3))`, []any{asked, sc.ID, collecting}, &visit); err != nil {
			return desk.Answer{}, err
		}
	}
	h, err := holding(c, sc.ID, fy)
	if err != nil {
		return desk.Answer{}, err
	}
	if h != nil {
		return desk.Answer{}, desk.Refuse("%s", taken(fy))
	}
	day, ok := desk.ISODay(c.Values.Text("date_of_ssa"))
	if !ok {
		return desk.Answer{}, desk.Refuse("Choose the assessment date.")
	}
	if first := firstDay(fy); day.Before(first) || day.After(c.Today()) {
		return desk.Answer{}, desk.Refuse("Choose a date in FY%s, from %s to %s.", fy, first.Format("2 Jan 2006"), c.Today().Format("2 Jan 2006"))
	}
	channel := "school_profile"
	if visit != "" {
		channel = "my_plan"
	}
	given, err := scores(c.Values)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, _, err := s.record(c, *sc, day, given, channel, visit); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "SSA score saved for " + sc.Name + "."}, nil
}

func (s *Service) manual(c *desk.Call) (desk.Answer, error) {
	if !c.May("ssa.upload") {
		return desk.Answer{}, desk.Refuse(uploadOnly)
	}
	sc, err := one(c, `school_id = $1 AND deleted_at IS NULL`, c.Values.Text("school_id"))
	if err != nil {
		return desk.Answer{}, err
	}
	in := false
	if sc != nil {
		scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
		if err != nil {
			return desk.Answer{}, err
		}
		if in, err = schooldirectory.InReach(c, c.Pool, scope, sc.ID); err != nil {
			return desk.Answer{}, err
		}
	}
	if !in {
		return desk.Answer{}, desk.Refuse(unlisted)
	}
	day, ok := desk.ISODay(c.Values.Text("date_of_ssa"))
	if !ok {
		return desk.Answer{}, desk.Refuse("Choose the assessment date.")
	}
	given, err := scores(c.Values)
	if err != nil {
		return desk.Answer{}, err
	}
	fy, average, err := s.record(c, *sc, day, given, "", "")
	if err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: fmt.Sprintf("SSA score saved for %s. FY %s average: %.1f. It counts once a different verifier confirms it.", sc.Name, fy, average),
		Redirect: "/schools/" + sc.ID + "#ssa-timeline"}, nil
}

// standing is the visit's own record, corrected in place.
type standing struct{ ID, School, Status string }

// visited is the visit the scores were taken on.
type visited struct{ Status, Delivery, Reviewer, OwnerRole string }

// record is ssa.services.upload: the eight scores of a school's year,
// pending until another verifier confirms them, or confirmed at once when a
// Programme Lead enters them or approved their visit already.
func (s *Service) record(c *desk.Call, sc school, day time.Time, given map[string]float64, channel, visit string) (string, float64, error) {
	_, fy, average, err := s.keep(c, sc, day, given, channel, visit, "")
	return fy, average, err
}

// keep is record, naming the partner who did the fieldwork, and says which
// record holds the scores.
func (s *Service) keep(c *desk.Call, sc school, day time.Time, given map[string]float64, channel, visit, partner string) (string, string, float64, error) {
	at := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, c.Zone)
	fy, quarter := schooldirectory.FYOfDay(day), quarterOf(day)
	fail := func(err error) (string, string, float64, error) { return "", "", 0, err }
	if fy == schooldirectory.OperationalFY(c.Now) {
		year, _ := strconv.Atoi(fy)
		before := strconv.Itoa(year - 1)
		var earlier, confirmed bool
		if _, err := c.One(`SELECT count(*) > 0, count(*) FILTER (WHERE verification_status = 'confirmed') > 0 FROM ssa_record
  WHERE school_id = $1 AND fy = $2 AND deleted_at IS NULL`, []any{sc.ID, before}, &earlier, &confirmed); err != nil {
			return fail(err)
		}
		if earlier && !confirmed {
			return fail(desk.Refuse("Cannot upload SSA for the current FY (%s) — the previous FY (%s) SSA for this school exists but is not verified. Verify it first.", fy, before))
		}
	}
	total := 0.0
	for _, iv := range Interventions {
		total += given[iv[0]]
	}
	average := round1(total / float64(len(Interventions)))
	collector, source := "staff", "staff_keyed"
	if c.Is(iaRole) {
		collector, source = "ia", "ia_keyed"
	}
	if _, err := c.Exec(`SELECT gateway_desk.hold_school($1)`, sc.ID); err != nil {
		return fail(err)
	}
	var was *standing
	if visit != "" {
		rows, err := desk.Rows[standing](c, `SELECT id, school_id, verification_status FROM ssa_record WHERE source_activity_id = $1 AND deleted_at IS NULL LIMIT 1`, visit)
		if err != nil {
			return fail(err)
		}
		if len(rows) > 0 {
			was = &rows[0]
		}
	}
	id := cuid.New()
	if was != nil {
		if was.School != sc.ID {
			return fail(desk.Refuse("These scores belong to a visit at another school. Record them on that school's visit."))
		}
		if was.Status == "confirmed" {
			return fail(desk.Refuse("The SSA scores recorded on this visit are already confirmed. Ask Impact Assessment to return them if they need correcting."))
		}
		id = was.ID
	}
	if err := yearFree(c, sc.ID, fy, id); err != nil {
		return fail(err)
	}
	var err error
	if was != nil {
		if _, err = c.Exec(`UPDATE ssa_record SET date_of_ssa = $2, fy = $3, quarter = $4, average_score = $5, uploaded_by = $6, collector_type = $7,
  collected_by_user_id = $6, collected_by_partner_id = NULLIF($10, ''), verification_status = 'pending', verification_source = $8, verified_by_user_id = NULL,
  verified_at = NULL, return_reason = '', returned_by_user_id = NULL, returned_at = NULL, updated_at = $9 WHERE id = $1`,
			id, at, fy, quarter, average, c.Person.UserID, collector, source, c.Now, partner); err == nil {
			_, err = c.Exec(`DELETE FROM ssa_score WHERE ssa_record_id = $1`, id)
		}
	} else {
		_, err = c.Exec(`INSERT INTO ssa_record (id, created_at, updated_at, school_id, source_activity_id, date_of_ssa, fy, quarter, average_score, uploaded_by,
  collector_type, collected_by_user_id, verification_status, verification_source, return_reason, environment, source, collected_by_partner_id)
 VALUES ($1, $2, $2, $3, NULLIF($4, ''), $5, $6, $7, $8, $9, $10, $9, 'pending', $11, '', 'production', 'manual_upload', NULLIF($12, ''))`,
			id, c.Now, sc.ID, visit, at, fy, quarter, average, c.Person.UserID, collector, source, partner)
	}
	if err != nil {
		return fail(raced(err, fy))
	}
	for _, iv := range Interventions {
		if _, err := c.Exec(`INSERT INTO ssa_score (id, created_at, updated_at, intervention, score, ssa_record_id) VALUES ($1, $2, $2, $3, $4, $5)`,
			cuid.New(), c.Now, iv[0], given[iv[0]], id); err != nil {
			return fail(err)
		}
	}
	if err := settle(c, id, sc.ID, fy, c.Person.UserID, false); err != nil {
		return fail(err)
	}
	by, basis, err := s.confirmer(c, visit)
	if err != nil {
		return fail(err)
	}
	if by != "" {
		if err := s.confirm(c, &ssaverify.Found{ID: id, SchoolID: sc.ID, School: sc.Name, FY: fy, Status: "pending", Collector: c.Person.UserID, Visit: visit},
			by, basis, leadRole); err != nil {
			return fail(err)
		}
	}
	if was != nil {
		err = c.Audit("ssa_rekeyed", "SsaRecord", id, map[string]any{"schoolId": sc.ID, "sourceActivityId": orNil(visit)})
	} else {
		kept := map[string]any{}
		for k, v := range given {
			kept[k] = v
		}
		err = c.Audit("ssa_create", "SsaRecord", id, map[string]any{"schoolId": sc.ID, "fy": fy, "dateOfSsa": day.Format(time.DateOnly), "averageScore": average,
			"scores": kept, "source": source, "channel": channel, "sourceActivityId": orNil(visit)})
	}
	return id, fy, average, err
}

// confirmer is who confirms the scores as they are keyed, and why.
func (s *Service) confirmer(c *desk.Call, visit string) (string, string, error) {
	var v *visited
	if visit != "" {
		rows, err := desk.Rows[visited](c, `SELECT a.status, a.delivery_type, COALESCE(a.pl_reviewed_by, ''),
  COALESCE((SELECT u.active_role FROM "user" u LEFT JOIN staff_profile p ON p.user_id = u.id WHERE p.id = a.responsible_staff_id OR u.id = a.responsible_staff_id LIMIT 1), '')
 FROM activity a WHERE a.id = $1`, visit)
		if err != nil {
			return "", "", err
		}
		if len(rows) > 0 {
			v = &rows[0]
		}
	}
	if v != nil && v.Delivery == "partner" {
		return "", "", nil
	}
	if ssaverify.Lead(c.Person) {
		return c.Person.UserID, "pl_own", nil
	}
	if v != nil && v.Reviewer != "" && desk.Among(v.Status, "ia_verified", "accountant_confirmed", "closed") && desk.Among(v.OwnerRole, "CCEO", leadRole) {
		return v.Reviewer, "pl_approval", nil
	}
	return "", "", nil
}

func yearFree(c *desk.Call, schoolID, fy, except string) error {
	var other bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM ssa_record WHERE school_id = $1 AND fy = $2 AND deleted_at IS NULL
  AND verification_status IN ('pending', 'confirmed') AND id <> $3)`, []any{schoolID, fy, except}, &other); err != nil {
		return err
	}
	if other {
		return desk.Refuse("%s", taken(fy))
	}
	return nil
}

func raced(err error, fy string) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == yearHeld {
		return desk.Refuse("%s", taken(fy))
	}
	return err
}

// settle reads the school's status again from its records, and marks the
// collector's year for the targets ledger to rebuild.
func settle(c *desk.Call, id, schoolID, fy, collector string, core bool) error {
	if collector != "" {
		var day time.Time
		if _, err := c.One(`SELECT date_of_ssa FROM ssa_record WHERE id = $1`, []any{id}, &day); err != nil {
			return err
		}
		if _, err := c.Exec(`SELECT gateway_pl_review.mark_ledger($1, $2, $3)`, collector, schooldirectory.FYOfDay(day), c.Now); err != nil {
			return err
		}
	}
	_, err := c.Exec(`SELECT gateway_desk.settle_ssa($1, $2, $3, $4, $5)`, schoolID, fy, schooldirectory.OperationalFY(c.Now), core, c.Now)
	return err
}

// decide is _assert_may_decide: the record, and on what ground.
func (s *Service) decide(c *desk.Call) (*ssaverify.Found, string, error) { return s.May(c, c.Args[0]) }

// May is a record the reader may confirm or return, and on what ground.
func (s *Service) May(c *desk.Call, id string) (*ssaverify.Found, string, error) {
	if !ssaverify.MayConfirmAny(c.Person) {
		return nil, "", desk.Refuse(iaOnly)
	}
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, "", err
	}
	f, err := ssaverify.Find(c, c.Q, c.Person, scope, id)
	if err != nil {
		return nil, "", err
	}
	if f == nil {
		return nil, "", desk.Refuse(notFound)
	}
	if f.Own && !ssaverify.Lead(c.Person) {
		return nil, "", desk.Refuse("You collected or uploaded these SSA scores, so a different verifier confirms them: another Impact Assessment officer, or the Country Director for scores Impact Assessment collected.")
	}
	basis := "ia"
	switch {
	case ssaverify.Lead(c.Person):
		basis = "pl"
		if !f.Decides {
			return nil, "", desk.Refuse("A Programme Lead confirms the SSA scores of the officers they supervise; Impact Assessment verifies the rest.")
		}
	case c.Is("CountryDirector"):
		basis = "cd_fallback"
		if !f.Decides {
			return nil, "", desk.Refuse("The Country Director confirms only SSA scores an Impact Assessment officer collected; Impact Assessment verifies the rest.")
		}
	}
	return f, basis, nil
}

func (s *Service) verify(c *desk.Call) (desk.Answer, error) {
	f, basis, err := s.decide(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := s.confirm(c, f, c.Person.UserID, basis, c.Person.ActiveRole); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "SSA for '" + f.School + "' has been successfully verified."}, nil
}

// confirm is confirm_record. A record confirmed already is left as it is.
func (s *Service) confirm(c *desk.Call, f *ssaverify.Found, by, basis, role string) error {
	if err := yearFree(c, f.SchoolID, f.FY, f.ID); err != nil && f.Status != "confirmed" {
		return err
	}
	n, err := c.Exec(`UPDATE ssa_record SET verification_status = 'confirmed', verified_by_user_id = $2, verified_at = $3, updated_at = $3
 WHERE id = $1 AND verification_status <> 'confirmed'`, f.ID, by, c.Now)
	if err != nil {
		return raced(err, f.FY)
	}
	if n == 0 {
		return nil
	}
	if err := settle(c, f.ID, f.SchoolID, f.FY, f.Collector, true); err != nil {
		return err
	}
	if err := plreview.ConfirmedSSA(c, c.Tx(), f.ID, f.SchoolID, c.Now); err != nil {
		return err
	}
	return c.AuditRow(desk.Row{Action: "ssa_verify", Kind: "SsaRecord", ID: f.ID, Actor: by, Role: role, Payload: map[string]any{"schoolId": f.SchoolID,
		"schoolName": f.School, "basis": basis, "collectedBy": orNil(f.Collector), "sourceActivityId": orNil(f.Visit)}})
}

func (s *Service) returnDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	f, _, err := s.decide(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Return SSA Scores", f.School, "Return for Correction",
		desk.Area("reason", "What needs correcting", "", true, 0, "The collector reads this and corrects the scores.")), nil
}

func (s *Service) giveBack(c *desk.Call) (desk.Answer, error) {
	f, basis, err := s.decide(c)
	if err != nil {
		return desk.Answer{}, err
	}
	said := desk.Answer{Message: "SSA for '" + f.School + "' returned for correction; the collector has been told why."}
	if f.Status == "returned" {
		return said, nil
	}
	reason := c.Values.Text("reason")
	if reason == "" {
		return desk.Answer{}, desk.Refuse(needsReason)
	}
	return said, s.sendBack(c, f, basis, reason)
}

// sendBack is return_record once the reader may.
func (s *Service) sendBack(c *desk.Call, f *ssaverify.Found, basis, reason string) error {
	var was string
	var day time.Time
	if _, err := c.One(`SELECT verification_status, date_of_ssa FROM ssa_record WHERE id = $1 FOR UPDATE`, []any{f.ID}, &was, &day); err != nil {
		return err
	}
	if was == "returned" {
		return nil
	}
	if _, err := c.Exec(`UPDATE ssa_record SET verification_status = 'returned', return_reason = $2, returned_by_user_id = $3, returned_at = $4, updated_at = $4
 WHERE id = $1`, f.ID, reason, c.Person.UserID, c.Now); err != nil {
		return err
	}
	if err := settle(c, f.ID, f.SchoolID, f.FY, f.Collector, true); err != nil {
		return err
	}
	if err := c.AuditRow(desk.Row{Action: "ssa_return", Kind: "SsaRecord", ID: f.ID, Reason: reason, Payload: map[string]any{"schoolId": f.SchoolID, "schoolName": f.School,
		"basis": basis, "wasConfirmed": was == "confirmed", "sourceActivityId": orNil(f.Visit)}}); err != nil {
		return err
	}
	to := f.Collector
	if to == "" {
		to = f.Uploader
	}
	if to == "" || to == c.Person.UserID {
		return nil
	}
	kind, id := "School", f.SchoolID
	if f.Visit != "" {
		kind, id = "Activity", f.Visit
	}
	return c.Trigger(desk.Notice{Event: "ssa_returned", Category: "ssa", Priority: "high", Title: "SSA returned: " + f.School,
		Body: "The SSA scores for " + f.School + " dated " + day.In(c.Zone).Format("2 Jan 2006") + " were returned for correction: " + reason, Kind: kind, ID: id}, to)
}

// Scores are the eight given on a form, or what is wrong with them.
func Scores(v desk.Values) (map[string]float64, error) { return scores(v) }

// ScoreItems are the eight score fields of a form.
func ScoreItems() []*desk.Item { return scoreItems() }

// PartnerVisit keeps the scores a partner's visit collected, keyed by who
// monitors or verifies it, and says which record holds them.
func (s *Service) PartnerVisit(c *desk.Call, schoolID, visit, partner string, day time.Time, given map[string]float64) (string, error) {
	sc, err := one(c, `id = $1`, schoolID)
	if err != nil {
		return "", err
	}
	if sc == nil {
		return "", desk.Refuse(notSchool)
	}
	id, _, _, err := s.keep(c, *sc, day, given, "", visit, partner)
	return id, err
}

// Return sends a record back to its collector, whoever may decide it having
// been settled by the caller.
func (s *Service) Return(c *desk.Call, f *ssaverify.Found, basis, reason string) error {
	return s.sendBack(c, f, basis, reason)
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func quarterOf(t time.Time) string {
	switch m := t.Month(); {
	case m >= time.October:
		return "Q1"
	case m <= time.March:
		return "Q2"
	case m <= time.June:
		return "Q3"
	}
	return "Q4"
}

// round1 is Python's round(x, 1): the exact value, half to even.
func round1(x float64) float64 {
	n, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 1, 64), 64)
	return n
}

// QuarterOf is the financial year's quarter a day falls in.
func QuarterOf(t time.Time) string { return quarterOf(t) }

// YearFree refuses when the school already holds an SSA for the year.
func YearFree(c *desk.Call, schoolID, fy string) error { return yearFree(c, schoolID, fy, "") }
