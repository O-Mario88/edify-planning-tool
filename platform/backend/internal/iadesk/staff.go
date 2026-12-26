package iadesk

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
)

const (
	queuePath      = "/ia/verification/"
	workspaceGate  = "/ia/verification/x/"
	duplicatesPath = "/ia/duplicates/"
	duplicate      = "Duplicate Activity"
)

// checks are the verifier's checklist (VerificationChecklist), in the form's
// order.
var checks = [][3]string{
	{"attendance_valid", "Attendance valid", "Headcount matches the Salesforce record"},
	{"ssa_uploaded", "SSA uploaded", "Required for Core Schools"},
	{"correct_school", "Correct school", "School lookup matches execution"},
	{"correct_cluster", "Correct cluster", "Operational cluster is correct"},
	{"correct_intervention", "Correct intervention", "Intervention type is valid"},
	{"sf_id_entered", "Salesforce ID entered", "SVE- or TS- format matching"},
	{"duplicate_check_passed", "Duplicate check passed", "No overlap flags found"},
	{"analytics_ready", "Analytics ready", "Certified for official analytics"},
}

// workspaceReasons are the reasons the staff queue's Return offers: the
// common ones, then the categories verification analytics counts.
func workspaceReasons() desk.Choices {
	out := desk.Choices{}
	for _, r := range append(plreview.ReturnReasons(), "Evidence missing", "Evidence unclear", "Attendance invalid", "Attendance missing", "SSA missing",
		"SSA incomplete", "Wrong School", "Wrong Cluster", "Wrong Intervention", "Wrong Activity Type", "Wrong Activity Date", duplicate,
		"Activity SF ID missing", "Activity SF ID invalid", "Poor Data Quality", "Other") {
		out = append(out, [2]string{plreview.ReturnReasonValue(r), r})
	}
	return out
}

// picked are the reasons ticked, in the form's words.
func picked(c *desk.Call, offered desk.Choices) []string {
	out := []string{}
	for _, v := range c.Values.List("reasons") {
		if offered.Has(v) {
			out = append(out, offered.Label(v))
		}
	}
	return out
}

// staffWork is staff-delivered work in the verifier's own reach that is
// theirs to decide.
func staffWork(c *desk.Call) (*work, error) {
	where, args, err := iapages.Reach(c, c.Pool, c.Person, c.Now, []any{c.Args[0]})
	if err != nil {
		return nil, err
	}
	w, err := read(c, c.Args[0], " AND "+where, args[1:]...)
	if err != nil {
		return nil, err
	}
	if w == nil || w.Delivery == partnerWork {
		return nil, desk.Refuse(gone)
	}
	if own(c, w.Owner) {
		return nil, desk.Refuse(ownWork)
	}
	may, err := mayVerify(c, w)
	if err != nil {
		return nil, err
	}
	if !may {
		return nil, desk.Refuse(mayNotVerify)
	}
	if w.Status != awaiting {
		return nil, desk.Refuse(notWaiting)
	}
	return w, nil
}

// suggested is get_verification_checks: what each box opens on.
func suggested(c *desk.Call, w *work) (map[string]bool, error) {
	var scored, repeated bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM ssa_record WHERE school_id = $2 AND deleted_at IS NULL AND verification_status = 'confirmed'),
  EXISTS (SELECT 1 FROM activity a JOIN activity b ON b.id <> a.id AND b.deleted_at IS NULL AND ((b.school_id = a.school_id AND b.planned_date = a.planned_date
      AND b.responsible_staff_id IS NOT DISTINCT FROM a.responsible_staff_id AND b.activity_type = a.activity_type)
    OR (a.salesforce_activity_id <> '' AND b.salesforce_activity_id = a.salesforce_activity_id)) WHERE a.id = $1)
  OR EXISTS (SELECT 1 FROM evidence_record e JOIN evidence_record o ON o.original_name = e.original_name AND o.file_size = e.file_size AND o.activity_id <> e.activity_id
    JOIN activity b ON b.id = o.activity_id AND b.deleted_at IS NULL WHERE e.activity_id = $1)`, []any{w.ID, w.School}, &scored, &repeated); err != nil {
		return nil, err
	}
	attended := w.kind() != "training" || w.Heads > 0
	entered := !w.SSA || w.School != "" && scored
	return map[string]bool{"attendance_valid": attended, "ssa_uploaded": entered, "correct_school": w.School != "", "correct_cluster": w.Cluster != "",
		"correct_intervention": w.Focus != "", "sf_id_entered": w.Salesforce != "", "duplicate_check_passed": !repeated,
		"analytics_ready": attended && entered && w.Salesforce != "" && !repeated}, nil
}

func (w *work) facts() *desk.Item {
	facts := []string{"Activity", myplan.TypeLabel(w.Kind)}
	if w.Delivered != nil {
		facts = append(facts, "Delivered", desk.DayText(w.Delivered))
	} else if w.Scheduled != nil {
		facts = append(facts, "Scheduled", desk.DayText(w.Scheduled))
	}
	if w.Submitted != nil {
		facts = append(facts, "Submitted", desk.DayText(w.Submitted))
	}
	if w.Salesforce != "" {
		facts = append(facts, "Salesforce ID", w.Salesforce)
	}
	return desk.Facts(facts...)
}

func (s *Service) verifyDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := staffWork(c)
	if err != nil {
		return nil, err
	}
	if w.LeadVerified {
		return nil, desk.Refuse(leadsWork)
	}
	ticked, err := suggested(c, w)
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{w.facts(), desk.Heading("Verification checklist")}
	for _, x := range checks {
		items = append(items, desk.Tick(x[0], x[1], ticked[x[0]], x[2]))
	}
	return desk.Form("Verify "+w.where("Cluster work"), myplan.TypeLabel(w.Kind), "Verify Activity", items...), nil
}

// verify is ia_verify_action with certify_activity.
func (s *Service) verify(c *desk.Call) (desk.Answer, error) {
	fail := func(err error) (desk.Answer, error) { return desk.Answer{}, err }
	w, err := staffWork(c)
	if err != nil {
		return fail(err)
	}
	if w.LeadVerified {
		return fail(desk.Refuse(leadsWork))
	}
	if err := hold(c, w.ID); err != nil {
		return fail(err)
	}
	if w.RecordType != "NONE" && w.Salesforce == "" {
		return fail(desk.Refuse("IA Verification failed: the Salesforce ID is missing. It cannot be added after verification, and the activity cannot close without it — ask the owner to enter it, then verify."))
	}
	if desk.Among(w.Kind, "core_visit", "core_training") && w.Focus == "" {
		return fail(desk.Refuse("IA Verification failed: focus intervention not recorded."))
	}
	if err := scoresEntered(c, w); err != nil {
		return fail(err)
	}
	if _, err := c.Exec(`SELECT gateway_desk.verify_work($1, '', true, '', $2, $3)`, w.ID, c.Person.UserID, c.Now); err != nil {
		return fail(err)
	}
	record, err := verification(c, w.ID, "confirmed")
	if err != nil {
		return fail(err)
	}
	if _, err := c.Exec(`UPDATE ia_verification SET status = 'confirmed', verified_by = $2, verified_at = $3 WHERE id = $1`, record, c.Person.UserID, c.Now); err != nil {
		return fail(err)
	}
	answers := map[string]any{"evidence_exists": c.Values.On("evidence_exists")}
	args := []any{cuid.New(), c.Now, record, c.Values.On("evidence_exists")}
	for _, x := range checks {
		answers[x[0]] = c.Values.On(x[0])
		args = append(args, c.Values.On(x[0]))
	}
	if _, err := c.Exec(`INSERT INTO ia_verification_checklist (id, created_at, updated_at, verification_id, evidence_exists, attendance_valid, ssa_uploaded, correct_school,
  correct_cluster, correct_intervention, sf_id_entered, duplicate_check_passed, analytics_ready) VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (verification_id) DO UPDATE SET updated_at = EXCLUDED.updated_at, evidence_exists = EXCLUDED.evidence_exists, attendance_valid = EXCLUDED.attendance_valid,
  ssa_uploaded = EXCLUDED.ssa_uploaded, correct_school = EXCLUDED.correct_school, correct_cluster = EXCLUDED.correct_cluster, correct_intervention = EXCLUDED.correct_intervention,
  sf_id_entered = EXCLUDED.sf_id_entered, duplicate_check_passed = EXCLUDED.duplicate_check_passed, analytics_ready = EXCLUDED.analytics_ready`, args...); err != nil {
		return fail(err)
	}
	if err := decided(c, record, "APPROVE", "Checklist verified successfully."); err != nil {
		return fail(err)
	}
	if _, err := c.Exec(`INSERT INTO ia_verification_history (id, created_at, updated_at, verified_by, verified_at, analytics_included, activity_id)
 VALUES ($1, $2, $2, $3, $2, true, $4)`, cuid.New(), c.Now, c.Person.UserID, w.ID); err != nil {
		return fail(err)
	}
	if err := s.verified(c, w); err != nil {
		return fail(err)
	}
	return desk.Answer{Message: "Activity at " + w.schoolOr("Cluster") + " certified successfully!", Redirect: queuePath},
		c.Audit("ia_verify_completion", "Activity", w.ID, answers)
}

func (w *work) schoolOr(otherwise string) string {
	if w.SchoolName != "" {
		return w.SchoolName
	}
	return otherwise
}

// verification is the work's own verification record, made when it has none.
func verification(c *desk.Call, activity, status string) (string, error) {
	id := ""
	found, err := c.One(`SELECT id FROM ia_verification WHERE activity_id = $1`, []any{activity}, &id)
	if err != nil || found {
		return id, err
	}
	id = cuid.New()
	_, err = c.Exec(`INSERT INTO ia_verification (id, created_at, updated_at, status, activity_id) VALUES ($1, $2, $2, $3, $4)`, id, c.Now, status, activity)
	return id, err
}

func decided(c *desk.Call, record, decision, words string) error {
	_, err := c.Exec(`INSERT INTO ia_verification_decision (id, created_at, updated_at, decision, decided_by, decided_at, comments, verification_id)
 VALUES ($1, $2, $2, $3, $4, $2, $5, $6)`, cuid.New(), c.Now, decision, c.Person.UserID, words, record)
	return err
}

func (s *Service) returnDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := staffWork(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Return "+w.where("Cluster work")+" for correction", myplan.TypeLabel(w.Kind), "Return Activity", w.facts(),
		desk.Checks("reasons", "Select reason(s)", nil, workspaceReasons().Options("")),
		desk.Area("comment", "Why are you returning it?", "", true, 1000, "What the officer must fix before resubmitting")), nil
}

// giveBack is ia_return_action.
func (s *Service) giveBack(c *desk.Call) (desk.Answer, error) {
	w, err := staffWork(c)
	if err != nil {
		return desk.Answer{}, err
	}
	reasons, comment := picked(c, workspaceReasons()), c.Values.Text("comment")
	switch {
	case len(reasons) == 0:
		return desk.Answer{}, desk.Refuse(pickReason)
	case comment == "":
		return desk.Answer{}, desk.Refuse(sayWhy)
	}
	if err := returnWork(c, w, reasons, comment); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Activity returned to owner's plan for correction.", Redirect: queuePath},
		c.Audit("ia_return_completion", "Activity", w.ID, map[string]any{"reasons": reasons, "comment": comment})
}

// returnWork is ActivityReturnService.return_activity.
func returnWork(c *desk.Call, w *work, reasons []string, comment string) error {
	if err := hold(c, w.ID); err != nil {
		return err
	}
	note := plreview.ReturnNote(reasons, comment)
	if _, err := c.Exec(`SELECT gateway_desk.send_work_back($1, 'returned_by_ia', $2, true, $3)`, w.ID, note, c.Now); err != nil {
		return err
	}
	record, err := verification(c, w.ID, "returned")
	if err != nil {
		return err
	}
	if _, err := c.Exec(`UPDATE ia_verification SET status = 'returned' WHERE id = $1`, record); err != nil {
		return err
	}
	if err := decided(c, record, "RETURN", comment); err != nil {
		return err
	}
	if _, err := c.Exec(`DELETE FROM ia_returned_reason WHERE verification_id = $1`, record); err != nil {
		return err
	}
	for _, r := range reasons {
		if _, err := c.Exec(`INSERT INTO ia_returned_reason (id, created_at, updated_at, reason, verification_id) VALUES ($1, $2, $2, $3, $4)`, cuid.New(), c.Now, r, record); err != nil {
			return err
		}
	}
	if _, err := c.Exec(`INSERT INTO ia_verification_comment (id, created_at, updated_at, comment, created_by, verification_id) VALUES ($1, $2, $2, $3, $4, $5)`,
		cuid.New(), c.Now, comment, c.Person.UserID, record); err != nil {
		return err
	}
	if err := returned(c, w); err != nil || w.Owner == "" {
		return err
	}
	return c.Trigger(desk.Notice{Event: "evidence_returned", Category: "ia", Priority: "high", Title: "Activity Returned by IA",
		Body: "Activity '" + w.Kind + "' at '" + w.SchoolName + "' needs correction. Reason: " + note, Kind: "Activity", ID: w.ID}, w.Owner)
}

// flag is one possible duplicate.
type flag struct{ ID, Status, Activity, Other string }

// decideFlag is DuplicateReviewService.decide.
func (s *Service) decideFlag(c *desk.Call) (desk.Answer, error) {
	fail := func(err error) (desk.Answer, error) { return desk.Answer{}, err }
	where, args, err := iapages.Reach(c, c.Pool, c.Person, c.Now, []any{c.Args[0]})
	if err != nil {
		return fail(err)
	}
	rows, err := desk.Rows[flag](c, `SELECT d.id, d.status, d.activity_id, d.duplicate_of_id FROM ia_duplicate_activity d JOIN activity a ON a.id = d.activity_id
 LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id WHERE d.id = $1 AND `+where+` FOR UPDATE OF d`, args...)
	if err != nil {
		return fail(err)
	}
	if len(rows) == 0 {
		return fail(desk.Refuse("Duplicate flag not found."))
	}
	f, action := rows[0], c.Args[1]
	if f.Status != "potential" {
		return fail(desk.Refuse("This duplicate flag is already %s.", f.Status))
	}
	to, said := "ignored", "Duplicate flag ignored."
	switch action {
	case "flag":
		to, said = "flagged", "Activity flagged for investigation."
	case "return":
		to, said = "resolved", "Activity returned and duplicate flag resolved."
		w, err := read(c, f.Activity, "")
		if err != nil {
			return fail(err)
		}
		if w == nil {
			return fail(desk.Refuse(notWaiting))
		}
		may, err := mayVerify(c, w)
		switch {
		case err != nil:
			return fail(err)
		case own(c, w.Owner):
			return fail(desk.Refuse(ownWork))
		case !may:
			return fail(desk.Refuse(mayNotVerify))
		}
		if err := returnWork(c, w, []string{duplicate}, "Flagged as duplicate of Activity ID "+f.Other+"."); err != nil {
			return fail(err)
		}
	}
	if _, err := c.Exec(`UPDATE ia_duplicate_activity SET status = $2, updated_at = $3 WHERE id = $1`, f.ID, to, c.Now); err != nil {
		return fail(err)
	}
	return desk.Answer{Message: said, Redirect: duplicatesPath},
		c.Audit("ia.duplicate_"+action, "duplicate_activity", f.ID, map[string]any{"activityId": f.Activity, "duplicateOfId": f.Other})
}

// flagDrawer asks before the decision, in the page's own words.
func (s *Service) flagDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	words := map[string][3]string{
		"ignore": {"Ignore this duplicate flag", "The two records stay as they are, and the pair leaves this list.", "Ignore"},
		"flag":   {"Flag for investigation", "The pair is kept as flagged, for someone to look into.", "Flag"},
		"return": {"Return the duplicate", "The submitted activity goes back to its owner as a duplicate, and the flag is resolved.", "Return Activity"},
	}[c.Args[1]]
	return desk.Confirm(words[0], "", words[1], words[2])(c)
}

// Routes are the paths this desk answers.
func (s *Service) Routes() []desk.Route {
	return slices.Concat([]desk.Route{
		{Path: `/ia/verification/([^/]+)/verify`, Gate: workspaceGate, Drawer: s.verifyDrawer, Save: s.verify},
		{Path: `/ia/verification/([^/]+)/return`, Gate: workspaceGate, Drawer: s.returnDrawer, Save: s.giveBack},
		{Path: `/ia/duplicates/([^/]+)/(ignore|flag|return)`, Gate: duplicatesPath, Drawer: s.flagDrawer, Save: s.decideFlag},
	}, s.partnerRoutes(), s.sampleRoutes(), s.storyRoutes(), s.lendingRoutes())
}

// reviewLink is the review page a queue row's last cell opens, and the
// activity it reviews ("" for another link).
func reviewLink(cell *screensv1.PageCell, path string) (string, string) {
	review := cell.GetHref()
	if len(cell.GetActions()) > 0 {
		review = cell.GetActions()[0].GetHref()
	}
	rest, ok := strings.CutPrefix(review, strings.TrimSuffix(path, "/")+"/")
	if !ok {
		return review, ""
	}
	id, _, _ := strings.Cut(rest, "/")
	return review, id
}

// open is a row's own page.
func open(review string) *screensv1.PageAction {
	return &screensv1.PageAction{Key: "menu", Label: "Open Review", Enabled: true, Href: review}
}

// reviewed is every activity the queue's rows review.
func reviewed(page *screensv1.GetPageResponse, path string) map[string]bool {
	out := map[string]bool{}
	desk.Tables(page, func(t *screensv1.PageTable) {
		for _, row := range t.GetRows() {
			if cells := row.GetCells(); len(cells) > 0 {
				if _, id := reviewLink(cells[len(cells)-1], path); id != "" {
					out[id] = true
				}
			}
		}
	})
	return out
}

// decidable are the activities, of ids, that wait for a check the reader may
// give: a verifier's, or the monitor's own over partner work.
func decidable(c *desk.Call, ids []string) ([]string, error) {
	rows, err := c.Q.Query(c, `SELECT id, COALESCE(delivery_type, ''), COALESCE(responsible_staff_id, ''), COALESCE(monitored_by_staff_id, '')
 FROM activity WHERE id = ANY($1) AND status = $2`, ids, awaiting)
	if err != nil {
		return nil, fmt.Errorf("iadesk: reading the work that waits: %w", err)
	}
	var out []string
	var id, delivery, owner, monitor string
	_, err = pgx.ForEachRow(rows, []any{&id, &delivery, &owner, &monitor}, func() error {
		if iapages.Decides(c.Person, owner) || delivery == partnerWork && monitors(c, monitor) {
			out = append(out, id)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("iadesk: reading the work that waits: %w", err)
	}
	return out, nil
}

// Draw puts the decisions on the queues' own rows, beside the page each row
// is read on.
func (s *Service) Draw(d *desk.Desk) {
	onRows := func(verify, giveBack string) func(*desk.Call, *screensv1.GetPageResponse) error {
		return func(c *desk.Call, page *screensv1.GetPageResponse) error {
			// Only work waiting for the check can be decided: a search also
			// finds work already decided. A reader the decision is not theirs
			// (the Admin reads the queue) opens the work and is offered none.
			ids := []string{}
			for id := range reviewed(page, c.Path) {
				ids = append(ids, id)
			}
			waiting, err := decidable(c, ids)
			if err != nil {
				return err
			}
			desk.Tables(page, func(t *screensv1.PageTable) {
				for _, row := range t.GetRows() {
					cells := row.GetCells()
					if len(cells) == 0 {
						continue
					}
					review, id := reviewLink(cells[len(cells)-1], c.Path)
					if id == "" {
						continue
					}
					if !slices.Contains(waiting, id) {
						cells[len(cells)-1] = &screensv1.PageCell{Actions: []*screensv1.PageAction{open(review)}}
						continue
					}
					cells[len(cells)-1] = &screensv1.PageCell{Actions: []*screensv1.PageAction{open(review), desk.Menu(verify, review+strings.ToLower(verify)),
						desk.Menu(giveBack, review+"return")}}
				}
			})
			return nil
		}
	}
	d.Draw("/ia/verification", onRows("Verify", "Return"))
	d.Draw("/ia/partner-evidence", onRows("Complete", "Return"))
	// The activity's own page: whoever may confirm the partner's work
	// completes it there (my_plan_views.activity_detail_view).
	d.Draw(`/(?:activities|my-plan)/([A-Za-z0-9]{1,30})`, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		w, err := read(c, c.Args[0], "")
		if err != nil || w == nil || w.Status != awaiting || w.Delivery != partnerWork || page.GetHeader() == nil {
			return err
		}
		may, _, err := mayConfirmPartner(c, w)
		if err != nil || !may {
			return err
		}
		label, to := "Record Salesforce ID", "/salesforce-id"
		if w.ssaSupport() {
			label, to = "Complete SSA Support", "/partner-ssa-complete"
		}
		page.Header.Actions = append(page.Header.Actions, desk.Button(label, "/activities/"+w.ID+to, true))
		return nil
	})
}
