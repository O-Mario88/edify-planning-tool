package debriefs

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// One debrief's page (debrief_views.field_debrief_detail_view), drawn when
// the existing application is absent. Its actions are internal/debriefdesk's
// drawers. Unlike the existing page it also shows the Daily Debrief's own
// answers and the officer's reply to a clarification: a lead cannot review
// what the page leaves out.

var detailPath = regexp.MustCompile(`^/debriefs/([^/]+)$`)

// Debrief is one debrief as its reader may see it.
type Debrief struct {
	ID, Title, Status, Risk, Author, AuthorRole, AuthorName, StaffID, FY, Country string
	Restricted                                                                    bool
	At                                                                            time.Time
	Summary, Completion, Engagement, Happened, Observed, Improved, Weak           string
	WentWell, NotWell, Challenges, Advice, OtherWork, NextAction                  string
	Recommended, RecommendationStatus, Intervention, FollowUpOwner                string
	FollowUpOn                                                                    *time.Time
	ReviewNote, Reviewer, ReviewerName                                            string
	ReviewedAt                                                                    *time.Time
	Schools                                                                       []string
	// Mine: the reader submitted it. Supervises: the reader is the Programme
	// Lead its author reports to.
	Mine, Supervises bool
}

// Reviewable is whether the debrief waits for the lead's review.
func (d Debrief) Reviewable() bool { return slices.Contains(rules.ReviewableStatuses, d.Status) }

// ManagerRoles manage a debrief's follow-up (action_service.ACTION_MANAGER_ROLES).
var ManagerRoles = []string{"Program Lead", "CountryDirector", "HumanResources", "ImpactAssessment", "RegionalVicePresident", "Admin"}

// DeciderRoles ask for clarification and decide a recommendation.
var DeciderRoles = []string{"Program Lead", "CountryDirector", "Admin"}

// The choices a debrief's records name (apps.debriefs.models).
var (
	engagements = map[string]string{"excellent": "Excellent", "good": "Good", "moderate": "Moderate", "low": "Low", "very_low": "Very Low"}
	followUps   = map[string]string{"school_visit": "School Visit", "follow_up_visit": "Follow-Up Visit", "baseline_ssa": "SSA Visit",
		"ssa_refresh": "SSA Refresh", "cluster_meeting": "Cluster Meeting", "cluster_training": "Cluster Training", "core_visit": "Core Visit",
		"core_training": "Core Training", "partner_coaching": "Partner Coaching", "leadership_follow_up": "Leadership Follow-Up",
		"finance_follow_up": "Finance Follow-Up", "data_cleanup": "Data Cleanup", "no_further_action": "No Further Action"}
	decisions = map[string]string{"none": "None", "proposed": "Proposed", "accepted": "Accepted", "rejected": "Rejected"}
	parties   = map[string]string{"school": "School", "staff": "Edify Staff", "partner": "Partner"}
	supports  = map[string]string{"technical": "Technical Support", "intervention_guidance": "Intervention Guidance", "budget": "Budget Support",
		"transport": "Transport Support", "partner": "Partner Support", "training_materials": "Training Materials", "ssa_data": "SSA/Data Support",
		"workload": "Workload Support", "hr_support": "HR Support", "leadership_decision": "Leadership Decision",
		"policy_clarification": "Policy Clarification"}
	askedOf = map[string]string{"CountryDirector": "Country Director", "ImpactAssessment": "Impact Assessment", "HumanResources": "HR",
		"partner_manager": "Partner Manager", "ProjectCoordinator": "Project Coordinator", "RegionalVicePresident": "RVP"}
	itemStates = map[string]string{"open": "Open", "in_progress": "In Progress", "resolved": "Resolved"}
)

// ActionStatuses are a leadership action's (DebriefActionStatus).
var ActionStatuses = [][2]string{{"open", "Open"}, {"assigned", "Assigned"}, {"accepted", "Accepted"}, {"in_progress", "In Progress"},
	{"waiting_on_another_role", "Waiting on Another Role"}, {"resolved", "Resolved"}, {"returned", "Returned"}, {"escalated", "Escalated"},
	{"closed", "Closed"}}

// Classifications are a lead's word on a peer solution.
var Classifications = [][2]string{{"useful", "Useful"}, {"adopt_for_team", "Adopt for Team"}, {"pilot", "Pilot"},
	{"needs_more_evidence", "Needs More Evidence"}, {"not_applicable", "Not Applicable"}}

func choice(list [][2]string, value string) string {
	for _, c := range list {
		if c[0] == value {
			return c[1]
		}
	}
	return value
}

// FollowUpLabel is a recommended follow-up's name.
func FollowUpLabel(kind string) string { return label(followUps, kind) }

// Read is get_one: the debrief, when the reader's scope holds it.
func Read(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time, id string) (*Debrief, error) {
	sc, err := readScope(pagegate.WithDjangoAbsent(ctx, true), db, p, now)
	if errors.Is(err, errHandOn) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d := Debrief{}
	err = db.QueryRow(ctx, `SELECT d.id, d.title, d.status, d.risk_level, d.submitted_by_user_id, d.submitted_by_role, COALESCE(u.name, ''),
  COALESCE(d.staff_id, ''), d.fy, COALESCE(sp.country, ''), d.is_restricted_incident, d.date, COALESCE(d.summary, ''),
  COALESCE(d.completion_status, ''), COALESCE(d.engagement_level, ''), COALESCE(d.what_happened, ''), COALESCE(d.what_observed, ''),
  COALESCE(d.what_improved, ''), COALESCE(d.what_remains_weak, ''), COALESCE(d.what_went_well, ''), COALESCE(d.what_did_not_go_well, ''),
  COALESCE(d.challenges_faced, ''), COALESCE(d.recommendations, ''), COALESCE(d.other_work_description, ''), COALESCE(d.next_action, ''),
  COALESCE(d.recommended_next_activity_type, ''), d.recommendation_status, COALESCE(d.recommended_intervention, ''),
  COALESCE(d.follow_up_owner_id, ''), d.follow_up_date, COALESCE(d.review_note, ''), COALESCE(d.reviewed_by_user_id, ''),
  COALESCE(r.name, ''), d.reviewed_at, d.linked_school_ids
 FROM daily_debrief d LEFT JOIN "user" u ON u.id = d.submitted_by_user_id LEFT JOIN "user" r ON r.id = d.reviewed_by_user_id
 LEFT JOIN staff_profile sp ON sp.id = d.staff_id
 WHERE d.deleted_at IS NULL AND `+sc.where+` AND d.id = `+sc.arg(id), sc.args...).Scan(&d.ID, &d.Title, &d.Status, &d.Risk, &d.Author,
		&d.AuthorRole, &d.AuthorName, &d.StaffID, &d.FY, &d.Country, &d.Restricted, &d.At, &d.Summary, &d.Completion, &d.Engagement,
		&d.Happened, &d.Observed, &d.Improved, &d.Weak, &d.WentWell, &d.NotWell, &d.Challenges, &d.Advice, &d.OtherWork, &d.NextAction,
		&d.Recommended, &d.RecommendationStatus, &d.Intervention, &d.FollowUpOwner, &d.FollowUpOn, &d.ReviewNote, &d.Reviewer,
		&d.ReviewerName, &d.ReviewedAt, &d.Schools)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("debriefs: reading the debrief: %w", err)
	}
	d.Mine = d.Author == p.UserID
	d.Supervises = p.ActiveRole == "Program Lead" && !d.Mine && d.StaffID != "" && slices.Contains(sc.team, d.StaffID)
	return &d, nil
}

// detail is /debriefs/<id>.
func (s *Service) detail(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, bool, error) {
	if !pagegate.DjangoAbsent(ctx) {
		return nil, false, nil
	}
	if !rules.Pages[p.ActiveRole] {
		return nil, true, pagegate.ErrNotAvailable
	}
	now := s.now()
	d, err := Read(ctx, s.db, p, now, id)
	if err != nil {
		return nil, true, err
	}
	if d == nil {
		return nil, true, pagegate.ErrNotAvailable
	}
	base := "/debriefs/" + url.PathEscape(d.ID)
	drawer := func(text, path string) *screensv1.PageLink {
		return &screensv1.PageLink{Text: text, Href: path, Drawer: true}
	}
	manages, decides := slices.Contains(ManagerRoles, p.ActiveRole), slices.Contains(DeciderRoles, p.ActiveRole)

	header := &screensv1.PageHeader{Eyebrow: "My Work", Title: d.Title, Description: strings.Join(nonEmpty(d.AuthorName, d.AuthorRole,
		d.At.In(zone).Format("02 Jan 2006, 15:04"), "Risk: "+riskLabel(d.Risk)), " · ")}
	button := func(name, path string, primary bool) {
		header.Actions = append(header.Actions, &screensv1.PageAction{Key: "button", Label: name, Href: path, Drawer: true, Enabled: true, Primary: primary})
	}
	if d.Supervises && d.Reviewable() {
		button("Mark reviewed", base+"/review", true)
	}
	if d.Supervises {
		button("Log coaching", "/team/coaching/new?cceo="+url.QueryEscape(d.StaffID)+"&kind=debrief_feedback&debrief="+url.QueryEscape(d.ID), false)
	}
	if decides && d.Status != "clarification_requested" {
		button("Request clarification", base+"/clarify", false)
	}
	if d.Mine && d.Status == "clarification_requested" {
		button("Answer the clarification", base+"/answer", true)
	}

	page := &screensv1.GetPageResponse{Header: header, WebPath: base}
	add := func(title string, items ...*screensv1.PagePanelItem) {
		page.Blocks = append(page.Blocks, panel(title, items...))
	}

	facts := []*screensv1.PageFact{{Label: "Status", Value: label(rules.Statuses, d.Status)}}
	if d.Restricted {
		facts = append(facts, &screensv1.PageFact{Label: "Restricted Incident", Value: "Yes"})
	}
	if d.Completion != "" {
		facts = append(facts, &screensv1.PageFact{Label: "Completion Status", Value: label(rules.Completions, d.Completion)})
	}
	if d.Engagement != "" {
		facts = append(facts, &screensv1.PageFact{Label: "Engagement", Value: label(engagements, d.Engagement)})
	}
	said := []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Fields{Fields: &screensv1.PageFacts{Facts: facts}}}}
	if d.Summary != "" {
		said = append(said, text(d.Summary))
	}
	for _, a := range [][2]string{{"What went well", d.WentWell}, {"What did not go well", d.NotWell}, {"Challenges faced", d.Challenges},
		{"Recommendations", d.Advice}, {"Other work", d.OtherWork}, {"What happened", d.Happened}, {"What was observed", d.Observed},
		{"What improved", d.Improved}, {"What remains weak", d.Weak}, {"Next action", d.NextAction}} {
		if strings.TrimSpace(a[1]) != "" {
			said = append(said, &screensv1.PagePanelItem{Lead: a[0] + ":", Kind: &screensv1.PagePanelItem_Text{Text: a[0] + ": " + a[1]}})
		}
	}
	add("The debrief", said...)

	if d.ReviewNote != "" && (d.Status == "reviewed" || d.Status == "clarification_requested") {
		title, by := "Programme Lead's feedback", "Reviewed"
		if d.Status == "clarification_requested" {
			title, by = "Clarification requested", "Asked"
		}
		if d.ReviewerName != "" {
			by += " by " + d.ReviewerName
		}
		if d.ReviewedAt != nil {
			by += " · " + d.ReviewedAt.In(zone).Format("02 Jan 2006")
		}
		add(title, text(by), text(d.ReviewNote))
	}

	work, err := s.linkedWork(ctx, d.ID)
	if err != nil {
		return nil, true, err
	}
	if len(work) > 0 {
		add("Linked Activities", work...)
	}
	challenges, err := s.items(ctx, `SELECT challenge_type, severity, COALESCE(description, ''), '' FROM daily_debrief_challenge
 WHERE debrief_id = $1 ORDER BY created_at, id`, d.ID)
	if err != nil {
		return nil, true, err
	}
	if len(challenges) > 0 {
		rows := []*screensv1.PagePanelItem{}
		for _, c := range challenges {
			line := label(rules.ChallengeTypes, c[0]) + " (" + c[1] + ")"
			if c[2] != "" {
				line += ": " + c[2]
			}
			rows = append(rows, text(line))
		}
		add("Challenges", rows...)
	}
	commitments, err := s.items(ctx, `SELECT id, party, commitment_text, status FROM daily_debrief_commitment WHERE debrief_id = $1
 ORDER BY created_at, id`, d.ID)
	if err != nil {
		return nil, true, err
	}
	if len(commitments) > 0 {
		rows := []*screensv1.PagePanelItem{}
		for _, c := range commitments {
			rows = append(rows, text(label(parties, c[1])+": "+c[2]+" ("+label(itemStates, c[3])+")"))
			if c[3] != "resolved" && (manages || d.Mine) {
				rows = append(rows, links(drawer("Resolve", "/debriefs/commitments/"+c[0]+"/resolve")))
			}
		}
		add("Commitments", rows...)
	}
	if d.Recommended != "" {
		rows := []*screensv1.PagePanelItem{text(FollowUpLabel(d.Recommended) + " (" + label(decisions, d.RecommendationStatus) + ")")}
		if decides && d.RecommendationStatus == "proposed" {
			rows = append(rows, links(drawer("Accept & Draft Activity", base+"/accept"), drawer("Reject", base+"/reject")))
		}
		add("Recommendation", rows...)
	}
	asked, err := s.items(ctx, `SELECT id, support_type, requested_from_role, status FROM daily_debrief_support_request WHERE debrief_id = $1
 ORDER BY created_at, id`, d.ID)
	if err != nil {
		return nil, true, err
	}
	if len(asked) > 0 {
		rows := []*screensv1.PagePanelItem{}
		for _, a := range asked {
			rows = append(rows, text(label(supports, a[1])+" from "+label(askedOf, a[2])+" ("+label(itemStates, a[3])+")"))
			if a[3] != "resolved" && (manages || d.Mine) {
				rows = append(rows, links(drawer("Resolve", "/debriefs/support/"+a[0]+"/resolve")))
			}
		}
		add("Support Requested", rows...)
	}

	if err := s.leadershipActions(ctx, page, d, p, base, manages); err != nil {
		return nil, true, err
	}
	if !d.Restricted {
		if err := s.peerIdeas(ctx, page, d, p, base, decides); err != nil {
			return nil, true, err
		}
	}
	return page, true, nil
}

func (s *Service) leadershipActions(ctx context.Context, page *screensv1.GetPageResponse, d *Debrief, p auth.Principal, base string, manages bool) error {
	actions, err := s.items(ctx, `SELECT a.id, a.issue || ': ' || a.action, a.status, a.owner_user_id || '|' || COALESCE(u.name, '')
 FROM daily_debrief_action a LEFT JOIN "user" u ON u.id = a.owner_user_id WHERE a.debrief_id = $1 ORDER BY a.created_at, a.id`, d.ID)
	if err != nil {
		return err
	}
	rows := []*screensv1.PagePanelItem{}
	for _, a := range actions {
		owner, name, _ := strings.Cut(a[3], "|")
		line := a[1] + " (" + choice(ActionStatuses, a[2]) + ")"
		if name != "" {
			line += " · " + name
		}
		rows = append(rows, text(line))
		if a[2] != "resolved" && a[2] != "closed" && (owner == p.UserID || manages) {
			rows = append(rows, links(&screensv1.PageLink{Text: "Update", Href: "/debriefs/actions/" + a[0] + "/update", Drawer: true}))
		}
	}
	if len(rows) == 0 {
		rows = append(rows, text("No leadership actions yet."))
	}
	if manages {
		rows = append(rows, links(&screensv1.PageLink{Text: "+ Create Action", Href: base + "/action", Drawer: true}))
	}
	page.Blocks = append(page.Blocks, panel("Leadership Actions", rows...))
	return nil
}

func (s *Service) peerIdeas(ctx context.Context, page *screensv1.GetPageResponse, d *Debrief, p auth.Principal, base string, decides bool) error {
	ideas, err := s.items(ctx, `SELECT id, suggestion, COALESCE(array_length(endorsed_by_user_ids, 1), 0)::text,
  COALESCE(pl_classification, '') || '|' || ($2::text = ANY (endorsed_by_user_ids))::text
 FROM daily_debrief_peer_solution WHERE debrief_id = $1 ORDER BY created_at, id`, d.ID, p.UserID)
	if err != nil {
		return err
	}
	rows := []*screensv1.PagePanelItem{}
	for _, i := range ideas {
		class, endorsed, _ := strings.Cut(i[3], "|")
		line := i[1] + " · " + i[2] + " endorsement"
		if i[2] != "1" {
			line += "s"
		}
		if class != "" {
			line += " · " + choice(Classifications, class)
		}
		rows = append(rows, text(line))
		acts := []*screensv1.PageLink{}
		if endorsed != "true" {
			acts = append(acts, &screensv1.PageLink{Text: "Endorse", Href: "/debriefs/solutions/" + i[0] + "/endorse", Drawer: true})
		}
		if decides {
			acts = append(acts, &screensv1.PageLink{Text: "Classify", Href: "/debriefs/solutions/" + i[0] + "/classify", Drawer: true})
		}
		if len(acts) > 0 {
			rows = append(rows, links(acts...))
		}
	}
	if len(rows) == 0 {
		rows = append(rows, text("No peer solutions yet."))
	}
	if !d.Mine {
		rows = append(rows, links(&screensv1.PageLink{Text: "Propose Solution", Href: base + "/solution", Drawer: true}))
	}
	page.Blocks = append(page.Blocks, panel("Peer Solutions", rows...))
	return nil
}

func (s *Service) linkedWork(ctx context.Context, id string) ([]*screensv1.PagePanelItem, error) {
	work, err := s.items(ctx, `SELECT COALESCE(a.activity_type, ''), COALESCE(s.name, ''), COALESCE(s.school_id, ''), ''
 FROM daily_debrief_activity_link l JOIN activity a ON a.id = l.activity_id LEFT JOIN school s ON s.id = a.school_id
 WHERE l.debrief_id = $1 ORDER BY l.id`, id)
	if err != nil {
		return nil, err
	}
	var out []*screensv1.PagePanelItem
	for _, w := range work {
		item := text(label(rules.ActivityTypes, w[0]) + ", No school")
		if w[1] != "" {
			item = text(label(rules.ActivityTypes, w[0]) + ", " + w[1])
			item.TextLinks = []*screensv1.PageLink{{Text: w[1], Href: "/schools/" + url.PathEscape(w[2])}}
		}
		out = append(out, item)
	}
	return out, nil
}

// items reads four texts a row.
func (s *Service) items(ctx context.Context, sql string, args ...any) ([][4]string, error) {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("debriefs: reading the debrief's records: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (r [4]string, err error) {
		err = row.Scan(&r[0], &r[1], &r[2], &r[3])
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("debriefs: reading the debrief's records: %w", err)
	}
	return out, nil
}

func nonEmpty(list ...string) []string {
	return slices.DeleteFunc(list, func(s string) bool { return s == "" })
}
