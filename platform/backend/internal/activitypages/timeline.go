package activitypages

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
)

// entry is one audit row about the activity.
type entry struct {
	Action, Role, Actor, Name, Reason string
	Payload                           []byte
	At                                time.Time
}

func (s *Service) entries(ctx context.Context, id string) ([]entry, error) {
	rows, err := s.db.Query(ctx, `SELECT l.action, COALESCE(l.actor_role, ''), COALESCE(l.actor_id, ''), COALESCE(u.name, ''), COALESCE(l.reason, ''),
  l.payload, l.created_at
FROM gateway_read.activity_history l LEFT JOIN "user" u ON u.id = l.actor_id
WHERE l.activity_id = $1 ORDER BY l.created_at, l.seq NULLS FIRST, l.id`, id)
	if err != nil {
		return nil, fmt.Errorf("activitypages: reading the activity's history: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])
	if err != nil {
		return nil, fmt.Errorf("activitypages: reading the activity's history: %w", err)
	}
	return out, nil
}

// said is one of the row's payload values as words.
func (e entry) said(key string) string {
	var payload map[string]any
	if json.Unmarshal(e.Payload, &payload) != nil || payload[key] == nil {
		return ""
	}
	return fmt.Sprint(payload[key])
}

// capacity is acting.audit_capacity: the role the act was done in, with the
// permanent role before it when it was an acting appointment's.
func (e entry) capacity() string {
	var payload struct {
		Acting *struct {
			Permanent string `json:"permanent_role"`
			Label     string `json:"acting_label"`
		} `json:"acting"`
	}
	if json.Unmarshal(e.Payload, &payload) != nil || payload.Acting == nil || payload.Acting.Permanent == "" {
		return e.Role
	}
	label := payload.Acting.Label
	if label == "" {
		label = e.Role
	}
	return payload.Acting.Permanent + " · " + label
}

// by is who did it, named with the capacity they did it in.
func (e entry) by() string {
	role := e.capacity()
	switch {
	case e.Name == "" && role == "":
		return "System"
	case e.Name == "":
		return role
	case role == "":
		return e.Name
	}
	return e.Name + " (" + role + ")"
}

func (s *Service) timeline(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, error) {
	verifier, err := s.verifies(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if verifier {
		return s.lifecycle(ctx, id)
	}
	a, err := s.mine(ctx, p, id)
	if err != nil {
		return nil, err
	}
	log, err := s.entries(ctx, id)
	if err != nil {
		return nil, err
	}
	list := &screensv1.PageList{Title: "Timeline", Empty: "No timeline events have been logged for this activity yet."}
	for i := len(log) - 1; i >= 0; i-- {
		list.Items = append(list.Items, log[i].item())
	}
	return page(&screensv1.PageHeader{BackLabel: "My Plan", BackHref: "/my-plan", Eyebrow: "My Work", Title: sentence(a.kind) + " timeline",
		Description: a.place(), Badges: []*screensv1.PageBadge{a.statusBadge()}, Actions: []*screensv1.PageAction{}},
		"/activities/"+id+"/timeline", &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}), nil
}

// item is the row as My Plan's timeline lists it.
func (e entry) item() *screensv1.PageListItem {
	reason := e.Reason
	if reason == "" {
		reason = "No notes recorded."
	}
	return &screensv1.PageListItem{Title: sentence(strings.ReplaceAll(e.Action, ".", " ")), Lines: []string{local(e.At).Format(stamp), reason, "By " + e.by()}}
}

// verifies is whether the reader opens Impact Assessment's timeline for this
// activity (the activity_timeline page, within _ia_reach_q).
func (s *Service) verifies(ctx context.Context, p auth.Principal, id string) (yes bool, err error) {
	if yes, err = s.opens(ctx, p, "/activities/"+id+"/timeline/"); err != nil || !yes {
		return false, err
	}
	where, args, err := iapages.Reach(ctx, s.db, p, s.now(), []any{id})
	if err != nil {
		return false, err
	}
	err = s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id
WHERE a.id = $1 AND a.deleted_at IS NULL AND (`+where+`))`, args...).Scan(&yes)
	if err != nil {
		return false, fmt.Errorf("activitypages: reading the reader's reach: %w", err)
	}
	return yes, nil
}

// stage is what an audit row says happened to the activity, for the rows
// that move it along; the rest are left out of the lifecycle.
func (e entry) stage() (name, words string, ok bool) {
	switch e.Action {
	case "create_activity":
		return "Moved to My Plan", "Activity initialized in My Plan queue", true
	case "start_completion", "start_activity":
		return "Started", "Field execution started", true
	case "complete_activity":
		return "Completed", "CCEO finished field work", true
	case "evidence_upload":
		return "Evidence Uploaded", "Evidence documentation uploaded", true
	case "salesforce_id_action":
		return "Activity SF ID Entered", "Linked to Salesforce ID: " + e.said("salesforceId"), true
	case "activity.salesforce_id_entered":
		return "Activity SF ID Entered", "Linked to Salesforce ID: " + e.said("normalized_value"), true
	case "submit_for_review":
		return "Submitted", "Submitted for PL/IA approval", true
	case "ia_return_completion":
		return "Returned", "Returned by IA. Reason: " + e.said("reason"), true
	case "pl_return_completion":
		return "Returned", "Returned by PL. Reason: " + e.said("reason"), true
	case "ia_verify_completion":
		return "Verified", "IA Verified & certified as official", true
	case "clear_partner_payment", "confirm_accountability":
		return "Accounts", "Finance Clearance approved", true
	}
	return "", "", false
}

// lifecycle is VerificationTimelineService.get_timeline, oldest first.
func (s *Service) lifecycle(ctx context.Context, id string) (*screensv1.GetPageResponse, error) {
	a, err := s.read(ctx, id)
	if err != nil {
		return nil, err
	}
	log, err := s.entries(ctx, id)
	if err != nil {
		return nil, err
	}
	list := &screensv1.PageList{Title: "Timeline"}
	add := func(name string, at time.Time, by, words string) {
		list.Items = append(list.Items, &screensv1.PageListItem{Title: name, Lines: []string{local(at).Format(stamp), words, "By " + by}})
	}
	planned := "N/A"
	if a.planned != nil {
		planned = a.planned.Format(day)
	}
	add("Scheduled", a.created, "System / Planner", "Planned for "+planned)
	for _, e := range log {
		if name, words, ok := e.stage(); ok {
			add(name, e.At, e.by(), words)
		}
	}
	if a.status == "closed" {
		add("Closed", a.updated, "Program Accountant", "Activity closed and archived")
	}
	short := a.id[:min(8, len(a.id))]
	return page(&screensv1.PageHeader{BackLabel: "Verification Queue", BackHref: "/ia/verification/", Eyebrow: "Impact Assessment", Title: "Activity Execution Timeline",
		Description: "Complete lifecycle audit trail for Activity #" + short + " • (" + a.label() + ").", Badges: []*screensv1.PageBadge{a.statusBadge()},
		Actions: []*screensv1.PageAction{}}, "/activities/"+id+"/timeline", &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}), nil
}
