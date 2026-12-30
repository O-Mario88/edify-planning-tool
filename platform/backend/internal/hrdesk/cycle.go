package hrdesk

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrregister"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/perfconversation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// windows are the conversations Human Resources can open, and what a notice
// calls each.
var windows = []struct{ key, name, spoken string }{
	{"priority_setting", "FY priority setting", "FY priority setting"}, {"q1", "Q1 conversation", "Q1"}, {"mid_year", "Mid-year review (Q2)", "mid-year"},
	{"q3", "Q3 conversation", "Q3"}, {"year_end", "End-of-year review (Q4)", "end-of-year"},
}

func spoken(window string) string {
	for _, w := range windows {
		if w.key == window {
			return w.spoken
		}
	}
	return strings.ReplaceAll(window, "_", " ")
}

// values are the Edify values every agreement opens with.
var values = []string{"Christ like Service", "Devoted to Prayer", "Transformation through Relationships",
	"All things done with excellence & high Integrity", "Applaud entrepreneurial spirit", "Best Idea Wins"}

const (
	noCycle   = "No cycle exists for that year yet — create it first."
	noReview  = "That agreement no longer exists."
	noRecord  = "That record could not be found."
	notSigned = "The conversation for the open window is not signed off, so there is nothing to reopen."

	annual      = "annual_priorities"
	noticeNames = 4
)

var fiscalYear = regexp.MustCompile(`^20\d\d$`)

func (s *Service) year(c *desk.Call) (string, error) {
	fy := c.Query.Get("fy")
	if fy == "" {
		fy = c.Values.Text("fy")
	}
	if fy == "" {
		fy = schooldirectory.OperationalFY(c.Now)
	}
	if !fiscalYear.MatchString(fy) {
		return "", desk.Refuse("Choose a fiscal year such as 2027.")
	}
	return fy, nil
}

func (s *Service) cycleDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	fy, err := s.year(c)
	if err != nil {
		return nil, err
	}
	switch c.Args[0] {
	case "open":
		return desk.Confirm("Open FY"+fy+" cycle", "", "A draft agreement is made for every active employee you oversee who has none for the year, from the priorities leadership has published.",
			"Open cycle & draft agreements")(c)
	case "close":
		return desk.Confirm("Close the window", "FY"+fy, "The conversation stays readable. Nobody can write in it until a window is open again.", "Close window")(c)
	}
	options := desk.Choices{}
	for _, w := range windows {
		options = append(options, [2]string{w.key, w.name})
	}
	return desk.Form("Activate a conversation window", "FY"+fy, "Activate & freeze snapshots",
		desk.Note("Activating freezes every agreement's figures for this window. They are not taken again.", ""),
		desk.Select("window", "Window", windows[0].key, true, options.Options("")),
		desk.Day("deadline", "Deadline", "", false, "")), nil
}

func (s *Service) saveCycle(c *desk.Call) (desk.Answer, error) {
	fy, err := s.year(c)
	if err != nil {
		return desk.Answer{}, err
	}
	switch c.Args[0] {
	case "open":
		return s.open(c, fy)
	case "close":
		return s.close(c, fy)
	}
	return s.activate(c, fy)
}

// commitment is a published strategic priority as one role carries it.
type commitment struct {
	Rule, Title, Outcome string
	Metric               *string
	Weight               int
	Guidance             *string
	Mandatory            bool
	Level                string
	Priority             string
	Parent               *string
}

// commitments are rules_for_role by role: a country's priority in place of
// the regional one it translates, and no role that is exempt.
func commitments(c *desk.Call, fy string) (map[string][]commitment, error) {
	rows, err := c.Q.Query(c, `
SELECT r.role, r.accountability, r.id, p.title, r.outcome_statement, r.metric_key, GREATEST(p.weight_min, LEAST(r.default_weight, p.weight_max))::int,
  COALESCE(NULLIF(r.target_guidance, ''), NULLIF(p.target_guidance, '')), p.is_mandatory, p.level, p.id, p.parent_id
FROM hr_strategic_priority_role_rule r JOIN hr_strategic_priority p ON p.id = r.priority_id
WHERE p.fy = $1 AND p.status = 'published' ORDER BY p.level, p.sequence, p.title, r.sequence, r.role`, fy)
	if err != nil {
		return nil, fmt.Errorf("hrdesk: reading the published priorities: %w", err)
	}
	defer rows.Close()
	type ruled struct {
		commitment
		exempt bool
	}
	all := map[string][]ruled{}
	for rows.Next() {
		var x ruled
		var role, accountability string
		if err := rows.Scan(&role, &accountability, &x.Rule, &x.Title, &x.Outcome, &x.Metric, &x.Weight, &x.Guidance, &x.Mandatory, &x.Level, &x.Priority, &x.Parent); err != nil {
			return nil, fmt.Errorf("hrdesk: reading the published priorities: %w", err)
		}
		x.exempt = accountability == "not_applicable"
		all[role] = append(all[role], x)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("hrdesk: reading the published priorities: %w", err)
	}
	out := map[string][]commitment{}
	for role, list := range all {
		translated := map[string]bool{}
		for _, x := range list {
			if x.Level == "country" && x.Parent != nil {
				translated[*x.Parent] = true
			}
		}
		for _, country := range []bool{true, false} {
			for _, x := range list {
				if (x.Level == "country") == country && !x.exempt && (country || !translated[x.Priority]) {
					out[role] = append(out[role], x.commitment)
				}
			}
		}
	}
	return out, nil
}

func (s *Service) open(c *desk.Call, fy string) (desk.Answer, error) {
	made, err := c.Exec(`INSERT INTO hr_performance_cycle (id, created_at, updated_at, fy, active_window, status, opened_by_id, reopening_reason)
VALUES ($1, $2, $2, $3, 'none', 'active', $4, '') ON CONFLICT (fy) DO NOTHING`, cuid.New(), c.Now, fy, c.Person.UserID)
	if err != nil {
		return desk.Answer{}, err
	}
	reach, args, _, err := hrregister.PeopleReachProfiles(c, c.Q, c.Person, []any{fy, annual})
	if err != nil {
		return desk.Answer{}, err
	}
	type member struct {
		ID, Role string
		Schools  int
		Drafted  bool
	}
	staff, err := desk.Rows[member](c, `
SELECT sp.id, COALESCE(pu.active_role, ''), (SELECT count(*) FROM staff_school_assignment a WHERE a.staff_id = sp.id)::int,
  EXISTS (SELECT 1 FROM hr_performance_review r WHERE r.staff_id = sp.id AND r.fy = $1 AND r.review_type = $2)
FROM staff_profile sp JOIN "user" pu ON pu.id = sp.user_id
WHERE sp.deleted_at IS NULL AND pu.deleted_at IS NULL AND sp.onboarding_state = 'active' AND `+reach+` ORDER BY pu.name, sp.id`, args...)
	if err != nil {
		return desk.Answer{}, err
	}
	carried, err := commitments(c, fy)
	if err != nil {
		return desk.Answer{}, err
	}
	n, _ := strconv.Atoi(fy)
	for _, m := range staff {
		if m.Drafted {
			continue
		}
		if err := draft(c, m.ID, fy, time.Date(n, time.October, 1, 0, 0, 0, 0, time.UTC), m.Schools, carried[m.Role]); err != nil {
			return desk.Answer{}, err
		}
	}
	word := "already open"
	if made > 0 {
		word = "created"
	}
	return desk.Answer{Message: fmt.Sprintf("Cycle %s · %d draft agreements ready.", word, len(staff))}, nil
}

// draft is build_draft_agreement without the role templates.
func draft(c *desk.Call, staff, fy string, due time.Time, schools int, carried []commitment) error {
	review := cuid.New()
	if _, err := c.Exec(`INSERT INTO hr_performance_review (id, created_at, updated_at, staff_id, fy, review_type, period, due_date, stage, status, score)
VALUES ($1, $2, $2, $3, $4::varchar, $5, 'FY' || $4::varchar, $6, 'priorities_draft', 'Priorities drafting', 0)`, review, c.Now, staff, fy, annual, due); err != nil {
		return err
	}
	for i, x := range carried {
		var of *int
		switch deref(x.Metric) {
		case "ssa_coverage", "direct_visits", "trainings":
			of = &schools
		case "accountability_quality":
			hundred := 100
			of = &hundred
		}
		target, note := deref(x.Guidance), ""
		if of != nil && *of > 0 {
			note = strconv.Itoa(*of) + " assigned schools"
			if target == "" {
				target = "100% of " + strconv.Itoa(*of)
			}
		}
		if target == "" {
			target = "As agreed"
		}
		if _, err := c.Exec(`INSERT INTO hr_performance_priority (id, created_at, updated_at, review_id, sequence, priority_layer, strategic_alignment, outcome_statement,
  metric_key, weight, target_number, denominator_note, target, source_rule_id, is_mandatory, status)
VALUES ($1, $2, $2, $3, $4, 'org', $5, $6, $7, $8, $9, NULLIF($10, ''), $11, $12, $13, 'not_assessed')`,
			cuid.New(), c.Now, review, i+1, x.Title, x.Outcome, x.Metric, x.Weight, of, note, target, x.Rule, x.Mandatory); err != nil {
			return err
		}
	}
	for i := range len(values) + 1 {
		kind, name := "spiritual", "Spiritual Formation priority"
		if i < len(values) {
			kind, name = "value", values[i]
		}
		if _, err := c.Exec(`INSERT INTO hr_value_commitment (id, created_at, updated_at, review_id, kind, value_name) VALUES ($1, $2, $2, $3, $4, $5)`,
			cuid.New(), c.Now, review, kind, name); err != nil {
			return err
		}
	}
	return c.Audit("hr.performance_agreement_drafted", reviewKind, review, nil)
}

func (s *Service) activate(c *desk.Call, fy string) (desk.Answer, error) {
	var cycle string
	found, err := c.One(`SELECT id FROM hr_performance_cycle WHERE fy = $1 FOR UPDATE`, []any{fy}, &cycle)
	if err != nil {
		return desk.Answer{}, err
	}
	if !found {
		return desk.Answer{}, desk.Refuse(noCycle)
	}
	window := c.Values.Text("window")
	known := false
	for _, w := range windows {
		known = known || w.key == window
	}
	if !known {
		return desk.Answer{}, desk.Refuse("Unknown window '%s'.", window)
	}
	var deadline *time.Time
	if raw := c.Values.Text("deadline"); raw != "" {
		day, ok := desk.ISODay(raw)
		if !ok {
			return desk.Answer{}, desk.Refuse("Choose a valid deadline.")
		}
		deadline = &day
	}
	if _, err := c.Exec(`UPDATE hr_performance_cycle SET active_window = $2, window_opened_at = $3, window_deadline = $4, updated_at = $3 WHERE id = $1`,
		cycle, window, c.Now, deadline); err != nil {
		return desk.Answer{}, err
	}
	type review struct {
		ID, Staff string
		Frozen    bool
	}
	reviews, err := desk.Rows[review](c, `
SELECT r.id, r.staff_id, EXISTS (SELECT 1 FROM hr_performance_snapshot s WHERE s.review_id = r.id AND s."window" = $3)
FROM hr_performance_review r WHERE r.fy = $1 AND r.review_type = $2 ORDER BY r.id`, fy, annual, window)
	if err != nil {
		return desk.Answer{}, err
	}
	staff := []string{}
	for _, r := range reviews {
		staff = append(staff, r.Staff)
		if r.Frozen {
			continue
		}
		if err := freeze(c, r.ID, window); err != nil {
			return desk.Answer{}, err
		}
	}
	if err := c.Audit("hr.performance_window_activated", "PerformanceCycle", cycle, map[string]any{"window": window, "snapshots": len(reviews)}); err != nil {
		return desk.Answer{}, err
	}
	if err := tellReviewers(c, fy, window, staff); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: fmt.Sprintf("%s activated · %d snapshots frozen.", window, len(reviews))}, nil
}

// tellReviewers tells each live reviewer once whose conversations are now
// theirs to hold.
func tellReviewers(c *desk.Call, fy, window string, staff []string) error {
	type link struct{ Name, Role, Reviewer, Holds string }
	links, err := desk.Rows[link](c, `
SELECT COALESCE(eu.name, ''), COALESCE(eu.active_role, ''), su.id, COALESCE(su.active_role, '')
FROM staff_supervisor_assignment l JOIN staff_profile e ON e.id = l.supervisee_id LEFT JOIN "user" eu ON eu.id = e.user_id
JOIN staff_profile sp ON sp.id = l.supervisor_id JOIN "user" su ON su.id = sp.user_id
WHERE l.supervisee_id = ANY($1) AND su.is_active AND su.deleted_at IS NULL AND sp.onboarding_state = ANY($2) ORDER BY l.supervisor_id, l.supervisee_id`,
		staff, perfconversation.LiveStates())
	if err != nil {
		return err
	}
	order, names := []string{}, map[string][]string{}
	for _, l := range links {
		if !slices.Contains(perfconversation.ReviewerRoles(l.Role), l.Holds) {
			continue
		}
		if _, seen := names[l.Reviewer]; !seen {
			order = append(order, l.Reviewer)
		}
		names[l.Reviewer] = append(names[l.Reviewer], l.Name)
	}
	label := spoken(window)
	for _, reviewer := range order {
		list := slices.DeleteFunc(names[reviewer], func(n string) bool { return n == "" })
		sort.Strings(list)
		shown := strings.Join(list[:min(noticeNames, len(list))], ", ")
		if len(list) > noticeNames {
			shown += fmt.Sprintf(" and %d more", len(list)-noticeNames)
		}
		if shown == "" {
			shown = "the people you review"
		}
		c.Tells(desk.Notice{Event: "performance_window_opened", Category: "hr", Priority: "high", Title: "The " + label + " performance conversations are open",
			Body: "HR opened the " + label + " window for FY" + fy + ". Hold the conversation with " + shown + " and sign each one off before the window closes.",
			Kind: "PerformanceCycle", ID: fy + ":" + window}, reviewer)
	}
	return nil
}

func (s *Service) close(c *desk.Call, fy string) (desk.Answer, error) {
	var cycle string
	found, err := c.One(`UPDATE hr_performance_cycle SET active_window = 'none', window_closed_at = $2, updated_at = $2 WHERE fy = $1 RETURNING id`, []any{fy, c.Now}, &cycle)
	if err != nil {
		return desk.Answer{}, err
	}
	if !found {
		return desk.Answer{}, desk.Refuse(noCycle)
	}
	return desk.Answer{Message: "Window closed. The form is locked again."}, c.Audit("hr.performance_window_closed", "performance_cycle", cycle, map[string]any{"fy": fy})
}

// agreement is a review as the console and the conversation decide on it.
type agreement struct {
	ID, Staff, UserID, Name, Role, Stage, FY, Period string
	Functional                                       *string
	Spoke                                            *time.Time
	Reflection                                       *string
}

// review locks (in a save) and reads one agreement, limited to the reader's
// people when mine is set.
func review(c *desk.Call, id string, mine bool) (*agreement, error) {
	where, args := "TRUE", []any{id}
	if mine {
		var err error
		if where, args, _, err = hrregister.PeopleReachProfiles(c, c.Q, c.Person, args); err != nil {
			return nil, err
		}
	}
	lock := ""
	if c.Tx() != nil {
		lock = " FOR UPDATE OF r"
	}
	var a agreement
	found, err := c.One(`SELECT r.id, sp.id, COALESCE(sp.user_id, ''), COALESCE(u.name, '—'), COALESCE(u.active_role, ''), r.stage, COALESCE(r.fy, ''), r.period,
  r.functional_manager_id, r.employee_reflection_at, r.employee_reflection
FROM hr_performance_review r JOIN staff_profile sp ON sp.id = r.staff_id LEFT JOIN "user" u ON u.id = sp.user_id WHERE r.id = $1 AND `+where+lock, args,
		&a.ID, &a.Staff, &a.UserID, &a.Name, &a.Role, &a.Stage, &a.FY, &a.Period, &a.Functional, &a.Spoke, &a.Reflection)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, desk.Refuse(noReview)
	}
	return &a, nil
}

func ratingOptions(blank string) []*screensv1.DrawerOption {
	return desk.Choices(perfconversation.Ratings()).Options(blank)
}

// Agreed is whether an agreement at that stage is locked already: approving
// it again would undo the steps taken since.
func Agreed(stage string) bool {
	return desk.Among(stage, "priorities_agreed", "ready_for_slt_calibration", "slt_calibrated", "final_rating_confirmed", "employee_acknowledged", "signed_and_archived", "closed")
}

// calibrates is whether an agreement can be sent for calibration now.
func calibrates(stage string) bool {
	return desk.Among(stage, "priorities_agreed", "hr_quality_review", "manager_assessment")
}

const cannotCalibrate = "Only an agreed review that has not been calibrated yet can be sent for calibration."

// signedOff reads the open window and its conversation's snapshot, when that
// conversation is signed off.
func signedOff(c *desk.Call, a *agreement) (window, snapshot string, err error) {
	if window, err = openWindow(c, a); err != nil || window == "" {
		return window, "", err
	}
	_, err = c.One(`SELECT id FROM hr_performance_snapshot WHERE review_id = $1 AND "window" = $2 AND signed_off_at IS NOT NULL`, []any{a.ID, window}, &snapshot)
	return window, snapshot, err
}

func (s *Service) agreementDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := review(c, c.Args[0], true)
	if err != nil {
		return nil, err
	}
	who := a.Name + " · FY" + a.FY
	switch c.Args[1] {
	case "approve":
		early := ""
		switch {
		case Drafted(a.Stage):
			early = a.Name + " has not sent these priorities to their manager, so nobody has agreed them yet. Approve them here only when that cannot happen. "
		case a.Stage == "priorities_manager_review":
			early = "The manager has these priorities and has not agreed them yet. "
		}
		return desk.Confirm("Approve & lock agreement", who, early+"The agreed numbers become this person's monthly targets for the year, replacing what My Targets holds for the same areas.", "Approve & lock")(c)
	case "return":
		return desk.Form("Return for correction", who, "Return for correction", desk.Area("reason", "Reason", "", true, 0, "")), nil
	case "reopen":
		window, snapshot, err := signedOff(c, a)
		if err != nil {
			return nil, err
		}
		if snapshot == "" {
			return nil, desk.Refuse(notSigned)
		}
		return desk.Form("Reopen the "+spoken(window)+" conversation", who, "Reopen conversation",
			desk.Line("People can correct their words. The figures stay as they were when the window opened."), desk.Area("reason", "Reason", "", true, 2000, "")), nil
	case "submit_calibration":
		if !calibrates(a.Stage) {
			return nil, desk.Refuse(cannotCalibrate)
		}
		_, snapshot, err := signedOff(c, a)
		if err != nil {
			return nil, err
		}
		held := "The conversation for the open window is not signed off yet. "
		if snapshot != "" {
			held = "The conversation for the open window is signed off. "
		}
		return desk.Confirm("Send for calibration", who, held+"The leadership team can then calibrate this review.", "Ready for calibration")(c)
	case "calibrate":
		return desk.Form("Record calibration", who, "Record calibration", desk.Line("Records that the leadership team confirmed the assessment."), desk.Area("note", "Note", "", false, 0, "")), nil
	case "confirm_rating":
		return desk.Form("Confirm final rating", who, "Confirm final rating", desk.Select("rating", "Final rating", "", true, ratingOptions("Choose a rating…"))), nil
	case "archive":
		return desk.Confirm("Sign & archive", who, "The review is closed.", "Sign & archive")(c)
	}
	return desk.Form("Recommend a formal PIP", who, "Recommend PIP (draft)", desk.Line("This records a draft only. Nothing starts until HR authorises the plan."),
		desk.Area("reason", "Reason", "", true, 0, "")), nil
}

func (s *Service) saveAgreement(c *desk.Call) (desk.Answer, error) {
	a, err := review(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	reason := c.Values.Text("reason")
	move := func(stage, set string, args ...any) error {
		_, err := c.Exec(`UPDATE hr_performance_review SET stage = $2, updated_at = $3`+set+` WHERE id = $1`, append([]any{a.ID, stage, c.Now}, args...)...)
		return err
	}
	audit := func(action string, payload map[string]any) error { return c.Audit(action, reviewKind, a.ID, payload) }
	switch c.Args[1] {
	case "approve":
		if Agreed(a.Stage) {
			return desk.Answer{}, desk.Refuse("This agreement is approved and locked already. Return it for correction to change it.")
		}
		if err := move("priorities_agreed", ""); err != nil {
			return desk.Answer{}, err
		}
		if err := audit("hr.priorities_approved_by_hr", map[string]any{"staffId": a.Staff, "from": a.Stage}); err != nil {
			return desk.Answer{}, err
		}
		a.agreed(c)
		n, err := syncTargets(c, a)
		return desk.Answer{Message: fmt.Sprintf("Agreement approved · %d target rows written to My Targets.", n)}, err
	case "return":
		if reason == "" {
			return desk.Answer{}, desk.Refuse("Returning a conversation requires a reason.")
		}
		if a.Stage == "priorities_manager_review" {
			// Priorities nobody agreed yet go back to the employee, who sends them again.
			if err := move("priorities_draft", ", status = 'Priorities drafting'"); err != nil {
				return desk.Answer{}, err
			}
			c.Tells(desk.Notice{Event: "hr.priorities_returned", Category: "hr", Priority: "high", Title: "Your priorities came back to you", Body: "Send them to your manager again when they are ready. Human Resources says: " + reason,
				Kind: reviewKind, ID: a.ID, Sender: c.Person.UserID}, a.UserID)
		} else if err := move("manager_assessment", ""); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Returned for correction."}, audit("hr.performance_returned", map[string]any{"reason": reason})
	case "reopen":
		if reason == "" {
			return desk.Answer{}, desk.Refuse("Reopening a conversation requires a reason.")
		}
		window, snapshot, err := signedOff(c, a)
		if err != nil {
			return desk.Answer{}, err
		}
		if snapshot == "" {
			return desk.Answer{}, desk.Refuse(notSigned)
		}
		if _, err := c.Exec(`UPDATE hr_performance_snapshot SET signed_off_at = NULL, signed_off_by_id = NULL, updated_at = $2 WHERE id = $1`, snapshot, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`UPDATE hr_performance_cycle SET reopened_by_id = $2, reopened_at = $3, reopening_reason = $4, updated_at = $3 WHERE fy = $1`, a.FY, c.Person.UserID, c.Now, reason); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Conversation reopened for correction."}, audit("hr.performance_reopened", map[string]any{"window": window, "reason": reason})
	case "submit_calibration":
		if !calibrates(a.Stage) {
			return desk.Answer{}, desk.Refuse(cannotCalibrate)
		}
		if err := move("ready_for_slt_calibration", ""); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Ready for SLT calibration."}, audit("hr.performance_ready_for_calibration", map[string]any{})
	case "calibrate":
		if a.Stage != "ready_for_slt_calibration" {
			return desk.Answer{}, desk.Refuse("Calibration can only run once HR quality review is complete.")
		}
		const result = "confirmed"
		if err := move("slt_calibrated", `, calibration_result = $4, calibration_note = $5, calibrated_by_id = $6, calibrated_at = $3`, result, c.Values.Text("note"), c.Person.UserID); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Calibration recorded."}, audit("hr.performance_calibrated", map[string]any{"result": result})
	case "confirm_rating":
		if a.Stage != "slt_calibrated" {
			return desk.Answer{}, desk.Refuse("A final rating cannot be confirmed before SLT calibration.")
		}
		rating := c.Values.Text("rating")
		if rating == "" {
			return desk.Answer{}, desk.Refuse("Choose the final rating.")
		}
		if !perfconversation.IsRating(rating) {
			return desk.Answer{}, desk.Refuse(notRating, rating)
		}
		if err := move("final_rating_confirmed", `, rating = $4`, rating); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Final rating confirmed."}, audit("hr.performance_final_rating_confirmed", map[string]any{"rating": rating})
	case "archive":
		if a.Stage != "employee_acknowledged" {
			return desk.Answer{}, desk.Refuse("A review is archived only after the employee acknowledges it.")
		}
		if err := move("signed_and_archived", `, closed_at = $3`); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Review signed and archived."}, audit("hr.performance_archived", map[string]any{})
	}
	if a.UserID != "" && a.UserID == c.Person.UserID {
		return desk.Answer{}, desk.Refuse("You cannot recommend a performance plan for yourself.")
	}
	if reason == "" {
		return desk.Answer{}, desk.Refuse("A PIP recommendation needs its reason recorded.")
	}
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO hr_pip_plan (id, created_at, updated_at, status, cause, action_plan, start_date, end_date, staff_id, cause_evidence, plan_type, recommended_by_id)
VALUES ($1, $2, $2, 'draft', 'capacity', '(to be agreed at activation)', $3, $3, $4, $5, 'formal', $6)`, id, c.Now, c.Today(), a.Staff, reason, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	who, err := c.RoleRecipients(humanResources, c.Person.UserID, "")
	if err != nil {
		return desk.Answer{}, err
	}
	title, body := hrforms.PlanWaits(c.Person.Name, a.Name)
	c.Tells(desk.Notice{Event: "hr.plan_waiting", Category: "hr", Priority: "high", Title: title, Body: body, Kind: "PerformanceImprovementPlan", ID: id, Sender: c.Person.UserID}, who...)
	return desk.Answer{Message: "Formal PIP recommended (draft)."}, c.Audit("hr.pip_recommended", "PerformanceImprovementPlan", id, map[string]any{"reason": reason})
}

// areas are the target areas an agreed metric fills in My Targets
// (PERFORMANCE_METRIC_TO_AREA).
var areas = map[string]string{"direct_visits": "school_visits", "cluster_meetings": "cluster_meetings", "trainings": "cluster_trainings",
	"ssa_coverage": "ssa_completed", "mscs": "mscs"}

// phasing is each quarter's share of a year's target.
var phasing = [4]float64{0.20, 0.30, 0.30, 0.20}

// spread divides a year's target over its months by the phasing, handing
// the rounding's remainder to the months that lost most.
func spread(year int) [12]int {
	var out [12]int
	var lost [12]float64
	left := year
	for m := range out {
		raw := float64(year) * (phasing[m/3] / 3)
		out[m] = int(raw)
		lost[m] = raw - math.Trunc(raw)
		left -= out[m]
	}
	order := make([]int, len(out))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool { return lost[order[i]] > lost[order[j]] })
	for i := range max(0, min(left, len(order))) {
		out[order[i]]++
	}
	return out
}

// syncTargets is sync_targets_from_agreement: the agreed numbers as the
// person's monthly targets, and none left for an area no longer agreed. It
// answers how many months it wrote.
func syncTargets(c *desk.Call, a *agreement) (int, error) {
	if a.UserID == "" {
		return 0, nil
	}
	active, err := c.Pairs(`SELECT key, id FROM target_area WHERE active`)
	if err != nil {
		return 0, err
	}
	if len(active) == 0 {
		return 0, fmt.Errorf("hrdesk: there is no active target area to write an agreement's targets to")
	}
	type agreed struct {
		Metric string
		Number int
	}
	list, err := desk.Rows[agreed](c, `SELECT metric_key, target_number FROM hr_performance_priority WHERE review_id = $1 AND target_number > 0 AND metric_key IS NOT NULL ORDER BY sequence`, a.ID)
	if err != nil {
		return 0, err
	}
	dropped := maps.Clone(areas)
	for _, x := range list {
		delete(dropped, x.Metric)
	}
	if _, err := c.Exec(`DELETE FROM monthly_personal_target WHERE user_id = $1 AND fy = $2 AND area_id IN (SELECT id FROM target_area WHERE key = ANY($3))`,
		a.UserID, a.FY, slices.Collect(maps.Values(dropped))); err != nil {
		return 0, err
	}
	written := 0
	for _, x := range list {
		key, ok := areas[x.Metric]
		if !ok || !active.Has(key) {
			continue
		}
		for m, n := range spread(x.Number) {
			if _, err := c.Exec(`INSERT INTO monthly_personal_target (id, created_at, updated_at, user_id, area_id, fy, month_of_fy, target) VALUES ($1, $2, $2, $3, $4, $5, $6, $7)
ON CONFLICT (user_id, area_id, fy, month_of_fy) DO UPDATE SET target = EXCLUDED.target, updated_at = EXCLUDED.updated_at`,
				cuid.New(), c.Now, a.UserID, active.Label(key), a.FY, m+1, n); err != nil {
				return 0, err
			}
			written++
		}
	}
	return written, c.Audit("hr.targets_synced_from_agreement", reviewKind, a.ID, map[string]any{"rows": written})
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
