package partnerassigned

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/stafflogs"
)

// The page of one hand-over (partner_views.partner_assignment_detail_view,
// pages/partner/assignment_detail.html): its brief, read-only, and the two
// decisions a partner takes on it. A team member is offered Schedule alone.
var detailPath = regexp.MustCompile(`^/partner/assignments/([a-z0-9][a-z0-9_-]*)/?$`)

// brief is what the page shows of the hand-over.
type brief struct {
	assignment
	SubCounty, Head, Focus, Why, Notes, Category, Returned string
	SchoolType, Project, Standing                          string
	Due                                                    *time.Time
}

func (s *Service) detail(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, error) {
	// The page a team member keeps, so it is asked for as Assigned Schools.
	if !slices.Contains(rules.PageRoles[SchoolsPath], p.ActiveRole) {
		return nil, pagegate.ErrNotAvailable
	}
	partners, err := s.partnerIDs(ctx, p)
	if err != nil {
		return nil, err
	}
	member, schools, err := s.teamMember(ctx, p)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `
SELECT a.id, a.status, COALESCE(a.expected_activity_type, ''), COALESCE(a.purpose_of_visit, ''), COALESCE(a.purpose, ''),
  COALESCE(a.school_id, ''), COALESCE(sc.school_id, ''), COALESCE(sc.name, ''), COALESCE(d.name, ''), COALESCE(sc.school_phone, ''),
  '', '', COALESCE(a.cluster_id, ''), COALESCE(cl.name, ''), ci.display_name, a.catalogue_item_id IS NOT NULL, a.created_at,
  COALESCE(su.name, ''), COALESCE(sc.headteacher_name, ''), COALESCE(a.focus_intervention, ''), btrim(a.recommendation_reason), btrim(COALESCE(a.notes, '')),
  COALESCE(a.return_reason_category, ''), btrim(COALESCE(a.return_reason, '')), COALESCE(sc.school_type, ''), COALESCE(a.project_id, ''),
  COALESCE(sc.operational_status, ''), a.scheduled_date
FROM partner_assignment a
LEFT JOIN school sc ON sc.id = a.school_id LEFT JOIN district d ON d.id = sc.district_id LEFT JOIN sub_county su ON su.id = sc.sub_county_id
LEFT JOIN cluster cl ON cl.id = a.cluster_id LEFT JOIN activity_catalogue_item ci ON ci.id = a.catalogue_item_id
WHERE a.id = $1 AND a.partner_id = ANY($2) AND (NOT $3 OR a.school_id = ANY($4))`, id, partners, member, schools)
	var b brief
	if err == nil {
		b, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[brief])
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, pagegate.ErrNotAvailable
	}
	if err != nil {
		return nil, fmt.Errorf("partnerassigned: reading the hand-over: %w", err)
	}
	return b.page(p, !member), nil
}

func (b brief) page(p auth.Principal, canReturn bool) *screensv1.GetPageResponse {
	at := "/partner/assignments/" + b.ID
	h := portalHeader("Field Work", collapse(or(b.School, or(b.Cluster, subtype(b.assignment)))), subtype(b.assignment)+" · Assigned "+b.CreatedAt.In(zone).Format("02 Jan 2006"))
	h.BackLabel, h.BackHref = "Assigned Activities", ActivitiesPath
	if isSchoolScoped(b.assignment) {
		h.BackLabel, h.BackHref = "Assigned Schools", SchoolsPath
	}
	if b.Due != nil {
		h.Description += " · Expected by " + b.Due.Format("02 Jan 2006")
	}
	card := pagedraw.Card("Assignment brief", "Everything below is read-only. Your decision is Schedule or Return.")
	fact := func(label, value, href string) {
		if value != "" {
			facts := card.GetPanel()
			if len(facts.Items) == 0 {
				facts.Items = append(facts.Items, pagedraw.Facts())
			}
			list := facts.Items[0].GetFields()
			list.Facts = append(list.Facts, &screensv1.PageFact{Label: label, Value: value, Href: href})
		}
	}
	link := func(kind, id string) string {
		if slices.Contains(rules.ProfileLinkRoles[kind], p.ActiveRole) {
			return "/" + kind + "/" + id
		}
		return ""
	}
	and := func(first, second string) string {
		if second == "" {
			return first
		}
		return or(first, "—") + " · " + second
	}
	fact("What you are asked to deliver", subtype(b.assignment), "")
	fact("Purpose", purpose(b.assignment), "")
	if b.SchoolID != "" {
		fact("School", collapse(b.School), link("schools", b.SchoolID))
		fact("School ID", or(b.Code, "—"), "")
		fact("Location", and(or(b.District, "—"), b.SubCounty), "")
		fact("School contact", and(b.Head, b.Phone), "")
	}
	if b.ClusterID != "" {
		fact("Cluster", collapse(b.Cluster), link("clusters", b.ClusterID))
	}
	if b.Focus != "" {
		fact("Focus intervention", stafflogs.StatusLabel(b.Focus), "")
	}
	fact("Why this school", b.Why, "")
	fact("Implementation notes", b.Notes, "")
	if b.Returned != "" {
		said := b.Returned
		if b.Category != "" {
			said = stafflogs.StatusLabel(b.Category) + ": " + said
		}
		fact("Previous return", said, "")
	}
	state := func(words, tone string) { h.Badges = append(h.Badges, &screensv1.PageBadge{Text: words, Tone: tone}) }
	blocks := []*screensv1.PageBlock{card}
	switch {
	case b.Status == "returned" || b.Status == "returned_to_staff":
		state("Returned", "danger")
	case b.Status == "partner_scheduled":
		state("Scheduled: on My Plan", "success")
		blocks = append(blocks, pagedraw.Card("", "", pagedraw.Text("This work is on My Plan. Reschedule or start it from there.", ""), pagedraw.Links("Open My Plan", "/partner/my-plan")))
	case !slices.Contains(rules.AwaitingStatuses, b.Status):
		state(stafflogs.StatusLabel(b.Status), "primary")
	default:
		state("Awaiting Your Decision", "warning")
		if canReturn {
			h.Actions = append(h.Actions, &screensv1.PageAction{Key: "return", Label: "Return", Enabled: true, Drawer: true, Href: at + "/return-drawer"})
		}
		blocked := activities.PartnerDatingBlock(b.School, b.SchoolType, b.Standing, b.Project != "")
		if b.SchoolID == "" || b.ClusterID != "" {
			// No form hands over a whole cluster any more, and none dates it.
			blocked = "This was handed over for a whole cluster. Return it, so that Edify can hand over each school."
		}
		h.Actions = append(h.Actions, &screensv1.PageAction{Key: "schedule", Label: "Schedule", Primary: true, Enabled: blocked == "", Reason: blocked, Drawer: true, Href: at + "/schedule-drawer"})
		if blocked != "" {
			blocks = append(blocks, pagedraw.Card("Schedule is not open", "", pagedraw.Text(blocked, "warning")))
		}
	}
	return portalPage(h, at, blocks...)
}
