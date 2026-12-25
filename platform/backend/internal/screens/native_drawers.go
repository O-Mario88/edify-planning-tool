package screens

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// ── Native GetMyPlan (delegates to registered Go /my-plan page builder) ──────

func (s *Service) getMyPlanInGo(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetMyPlanResponse, bool, error) {
	for _, builder := range s.pages {
		page, served, err := builder.Build(ctx, p, "/my-plan", query)
		if err != nil {
			return nil, true, err
		}
		if served && page != nil {
			return &screensv1.GetMyPlanResponse{
				Header:  page.GetHeader(),
				Tabs:    page.GetTabs(),
				Blocks:  page.GetBlocks(),
				WebPath: "/my-plan",
			}, true, nil
		}
	}
	return nil, false, nil
}

// ── Native PlanningDrawer GET, Assign SAVE, and GetTrainingCapacity ──────────

func (s *Service) getPlanningDrawerInGo(ctx context.Context, p auth.Principal, schoolID, kind string) (*screensv1.GetPlanningDrawerResponse, bool, error) {
	if !s.nativeForms() {
		return nil, false, nil
	}
	if kind == "schedule" {
		return s.getScheduleDrawerInGo(ctx, p, schoolID)
	}
	if kind == "assign" {
		return s.getAssignDrawerInGo(ctx, p, schoolID)
	}
	// No other kind exists.
	return nil, false, nil
}

func (s *Service) getTrainingCapacityInGo(ctx context.Context, p auth.Principal, req *screensv1.GetTrainingCapacityRequest) (*screensv1.GetTrainingCapacityResponse, bool, error) {
	if !s.nativeForms() {
		return nil, false, nil
	}
	now := s.clock()
	if d, err := time.Parse(time.DateOnly, strings.TrimSpace(req.GetDate())); err == nil {
		now = d
	}
	fyYear := now.Year()
	if now.Month() >= time.October {
		fyYear++
	}
	fy := fmt.Sprintf("FY%d", fyYear)

	var scheduled int32
	var counted bool
	staffID := p.StaffProfileID
	if staffID == "" {
		staffID = p.UserID
	}
	_ = s.db.QueryRow(ctx, `
SELECT COUNT(*)::int
  FROM activity
 WHERE deleted_at IS NULL
   AND fy = $1
   AND responsible_staff_id = $2
   AND status NOT IN ('cancelled')
   AND (training_course_id = $3 OR $3 = '')`, fy, staffID, req.GetTraining()).Scan(&scheduled)

	if req.GetSchool() != "" {
		_ = s.db.QueryRow(ctx, `
SELECT EXISTS(
  SELECT 1 FROM activity
   WHERE deleted_at IS NULL
     AND fy = $1
     AND school_id = $2
     AND status NOT IN ('cancelled')
     AND (training_course_id = $3 OR $3 = '')
)`, fy, req.GetSchool(), req.GetTraining()).Scan(&counted)
	}

	return &screensv1.GetTrainingCapacityResponse{
		Managed:   false,
		Scheduled: scheduled,
		StaffName: p.Name,
		Fy:        fy,
		Counted:   counted,
	}, true, nil
}

// ── Native School Drawers (GetSchoolDrawer & SaveSchoolDrawer) ───────────────

func (s *Service) getSchoolDrawerInGo(ctx context.Context, p auth.Principal, schoolID, kind string) (*screensv1.GetSchoolDrawerResponse, bool, error) {
	// Only the drawers Go has a form for: Close School is not one, and must
	// not open the edit form.
	if !s.nativeForms() || !nativeSchoolDrawer(kind) {
		return nil, false, nil
	}
	var sID, sCode, name, phone, contact, contactPhone, addr, head, dir string
	var enrollment int
	err := s.db.QueryRow(ctx, `
SELECT id, COALESCE(school_id, ''), name, COALESCE(school_phone, ''),
       COALESCE(primary_contact_name, ''), COALESCE(primary_contact_phone, ''),
       COALESCE(enrollment, 0), COALESCE(shipping_address, ''),
       COALESCE(headteacher_name, ''), COALESCE(director_name, '')
  FROM school
 WHERE (id = $1 OR school_id = $1) AND deleted_at IS NULL
 LIMIT 1`, schoolID).Scan(&sID, &sCode, &name, &phone, &contact, &contactPhone, &enrollment, &addr, &head, &dir)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, true, apierr.New(ctx, connect.CodeNotFound, apierr.ReasonNotFound, "School not found.")
	}
	if err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}

	if inReach, err := s.schoolsInReach(ctx, p, sID); err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	} else if !inReach {
		return nil, true, apierr.New(ctx, connect.CodeNotFound, apierr.ReasonNotFound, "School not found.")
	}

	return &screensv1.GetSchoolDrawerResponse{
		Drawer: &screensv1.PageDrawer{
			Title:       "Edit School Details",
			Subtitle:    fmt.Sprintf("%s · %s", sCode, name),
			HasRequired: true,
			SubmitLabel: "Save changes",
			CancelLabel: "Cancel",
			CanSubmit:   canMutateSchoolAssignment(p.ActiveRole),
			Items: []*screensv1.DrawerItem{
				fieldItem("name", "School Name", "text", name, true),
				fieldItem("school_phone", "School Phone", "tel", phone, false),
				fieldItem("primary_contact_name", "Primary Contact", "text", contact, false),
				fieldItem("primary_contact_phone", "Contact Phone", "tel", contactPhone, false),
				fieldItem("enrollment", "Enrollment", "number", strconv.Itoa(enrollment), false),
				fieldItem("shipping_address", "Address", "text", addr, false),
				fieldItem("headteacher_name", "Headteacher", "text", head, false),
				fieldItem("director_name", "Director", "text", dir, false),
			},
		},
	}, true, nil
}

func (s *Service) saveSchoolDrawerInGo(ctx context.Context, p auth.Principal, req *screensv1.SaveSchoolDrawerRequest) (*screensv1.SaveSchoolDrawerResponse, bool, error) {
	if !s.nativeForms() || !nativeSchoolDrawer(req.GetKind()) {
		return nil, false, nil
	}
	if inReach, err := s.schoolsInReach(ctx, p, req.GetSchoolId()); err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	} else if !inReach {
		return &screensv1.SaveSchoolDrawerResponse{Saved: false, Error: "This school is outside your portfolio."}, true, nil
	}
	vals := req.GetValues()
	if !canMutateSchoolAssignment(p.ActiveRole) {
		return &screensv1.SaveSchoolDrawerResponse{Saved: false, Error: "Your role cannot edit school details."}, true, nil
	}
	var enrPtr any = nil
	if raw := strings.TrimSpace(vals["enrollment"]); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			enrPtr = n
		}
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now := s.clock()
	var ok bool
	if err := tx.QueryRow(ctx,
		`SELECT gateway_school_actions.update_school_details($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		req.GetSchoolId(), vals["name"], vals["school_phone"], vals["primary_contact_name"],
		vals["primary_contact_phone"], enrPtr, vals["shipping_address"],
		vals["headteacher_name"], vals["director_name"],
		p.UserID, p.ActiveRole, now,
	).Scan(&ok); err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	if !ok {
		return &screensv1.SaveSchoolDrawerResponse{Saved: false, Error: "School not found."}, true, nil
	}
	if _, err := audit.Append(ctx, tx, audit.Entry{
		Action:      "school.details_updated",
		SubjectKind: audit.Text("school"),
		SubjectID:   audit.Text(req.GetSchoolId()),
		ActorID:     audit.Text(p.UserID),
		ActorRole:   audit.Text(p.ActiveRole),
		Success:     true,
		Payload: map[string]any{
			"name":       vals["name"],
			"enrollment": enrPtr,
		},
	}, now); err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveSchoolDrawerResponse{Saved: true, Message: "School details updated."}, true, nil
}

// ── Native Page Drawer GET (GetDrawer) ───────────────────────────────────────

func (s *Service) getPageDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	if !s.nativeForms() {
		return nil, false, nil
	}
	pathOnly := rawPath
	if i := strings.IndexByte(pathOnly, '?'); i >= 0 {
		pathOnly = pathOnly[:i]
	}

	if answer, served, err := s.deskDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served := s.weekOwnerDrawer(pathOnly); served {
		return answer, true, nil
	}
	if answer, served, err := s.gapAskDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.accountabilityDrawerInGo(ctx, p, pathOnly); served {
		return answer, true, err
	}
	if answer, served, err := s.reimbursementDrawerInGo(ctx, p, pathOnly); served {
		return answer, true, err
	}
	if answer, served, err := s.extraWorkDrawerInGo(ctx, p, pathOnly); served {
		return answer, true, err
	}
	if answer, served, err := s.lifecycleDrawerInGo(ctx, p, pathOnly); served {
		return answer, true, err
	}
	if answer, served, err := s.bulkScheduleDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.bulkAssignDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.projectAssignDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.invoiceDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.groupDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.addToProjectDrawerInGo(ctx, p, pathOnly); served {
		return answer, true, err
	}
	if answer, served, err := s.facilitatorDrawerInGo(ctx, p, pathOnly); served {
		return answer, true, err
	}
	if answer, served, err := s.addSchoolsDrawerInGo(ctx, p, pathOnly); served {
		return answer, true, err
	}
	if answer, served, err := s.createClusterDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.bulkProjectDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.listDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.costRowDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.activityDetailInGo(ctx, p, pathOnly); served {
		return answer, true, err
	}
	if answer, served, err := s.activityFacilitatorDrawerInGo(ctx, p, pathOnly); served {
		return answer, true, err
	}
	if answer, served, err := s.completeDrawerInGo(ctx, p, pathOnly); served {
		return answer, true, err
	}
	if answer, served, err := s.actingDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.coachingDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.followUpDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.leadershipDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.hrFormDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.frameworkDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.evidenceDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.teamTargetsDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.teamOversightDetailInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.partnerOversightDetailInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.partnerBulkDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.partnerWithdrawDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.countryOversightDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.partnerDeliveryDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.partnerDatingDrawerInGo(ctx, p, pathOnly); served {
		return answer, true, err
	}
	if answer, served, err := s.adminPasswordDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.addUserDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.partnerLoginDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.impactReportDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.executionFollowUpDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.loanDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.projectProfileDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.partnerProfileDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.periodSnapshotDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.executionDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.exportDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.planSourcesDrawerInGo(ctx, p, rawPath); served {
		return answer, true, err
	}
	if answer, served, err := s.fieldFormInGo(ctx, p, rawPath); served {
		return answer, true, err
	}

	if m := schoolEditDrawer.FindStringSubmatch(pathOnly); m != nil {
		answer, served, err := s.getSchoolDrawerInGo(ctx, p, m[1], "edit")
		if err != nil || !served {
			return nil, served, err
		}
		return &screensv1.GetDrawerResponse{Drawer: answer.GetDrawer()}, true, nil
	}

	switch {
	case planDrawer(pathOnly, "reschedule"), planDrawer(pathOnly, "cancel"):
		// A team member's work is read, not moved or called off
		// (_team_read_only); the forms themselves are Go's only where its
		// saves take them (fieldFormInGo above), and the existing view's
		// otherwise. A partner's own Cancel drawer is Go's with Django absent.
		if answer, served, err := s.partnerCancelDrawerInGo(ctx, p, pathOnly); served {
			return answer, true, err
		}
		if answer, served, err := s.partnerRescheduleDrawerInGo(ctx, p, pathOnly); served {
			return answer, true, err
		}
		return s.teamReadOnlyDrawer(ctx, p, pathOnly)

	case strings.Contains(pathOnly, "/pl/review-queue/"):
		return &screensv1.GetDrawerResponse{
			Drawer: &screensv1.PageDrawer{
				Title:       "Programme Lead Review",
				HasRequired: true,
				SubmitLabel: "Submit Decision",
				CancelLabel: "Cancel",
				CanSubmit:   true,
				Items: []*screensv1.DrawerItem{
					fieldItem("note", "Review Note", "textarea", "", false),
				},
			},
		}, true, nil
	}

	return nil, false, nil
}

// nativeSchoolDrawer is whether this file has the school drawer's form. A
// school's SSA is entered through the desk (internal/ssadesk).
func nativeSchoolDrawer(kind string) bool { return kind == "edit" }

// planDrawer is whether path is the named drawer of an activity on My Plan.
// Other records have drawers of the same name (a school's, a cluster's, a
// partner's edit-drawer) with other forms.
func planDrawer(path, kind string) bool {
	m := planDrawerPath.FindStringSubmatch(path)
	return m != nil && m[1] == kind
}

var (
	planDrawerPath   = regexp.MustCompile(`^/my-plan/[A-Za-z0-9]{1,30}/(reschedule|cancel|complete|edit)-drawer/?$`)
	schoolEditDrawer = regexp.MustCompile(`^/schools/([A-Za-z0-9_-]{1,64})/edit-drawer/?$`)
)

func fieldItem(name, label, kind, value string, required bool, choices ...string) *screensv1.DrawerItem {
	var opts []*screensv1.DrawerOption
	for _, c := range choices {
		opts = append(opts, &screensv1.DrawerOption{Value: c, Label: c})
	}
	return &screensv1.DrawerItem{
		Kind: &screensv1.DrawerItem_Field{
			Field: &screensv1.DrawerField{
				Name:     name,
				Label:    label,
				Kind:     kind,
				Value:    value,
				Required: required,
				Options:  opts,
			},
		},
	}
}
