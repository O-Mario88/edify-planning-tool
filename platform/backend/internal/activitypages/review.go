package activitypages

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iapages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
)

// The pages Impact Assessment decides one activity from: the review
// workspace for staff work (ia_views.ia_review_workspace_view) and the
// partner evidence review (ia_partner_review_view). Each is read here; Verify,
// Complete and Return open the drawers internal/iadesk saves.
var (
	workspacePath = regexp.MustCompile(`^/ia/verification/([a-z0-9][a-z0-9_-]*)/?$`)
	partnerPath   = regexp.MustCompile(`^/ia/partner-evidence/([a-z0-9][a-z0-9_-]*)/?$`)
)

const (
	awaitingIA   = "awaiting_ia_verification"
	partnerWork  = "partner"
	leadVerifies = "A CCEO's completion is verified by their Program Lead, on Completion Reviews. It is read-only here."
)

// reviewed is the activity as its verifier reads it.
type reviewed struct {
	ID, Kind, Status, Delivery, FY, Focus, Salesforce string
	SchoolID, School, Code, ClusterID, Cluster        string
	DistrictID, District, Owner, OwnerName            string
	PartnerID, Partner, Officer, Purpose, RecordType  string
	Profile, Outcome, Actual, Observations, FollowUp  string
	ReturnNote                                        string
	SSAExpected, LeadVerified, Files, Online          bool
	Teachers, Leaders, Others                         int
	Expected                                          *int
	Planned, Scheduled, Delivered, Started            *time.Time
	FilesReturned                                     int
}

// standing is the work's status in words: staff work waits for Impact
// Assessment, unless its Program Lead verifies it.
func (a reviewed) standing() string {
	if a.Status == awaitingIA && !a.LeadVerified {
		return "Awaiting IA Verification"
	}
	return coreschools.WorkStatusLabel(a.Delivery, a.Status)
}

func (a reviewed) label() string { return work{kind: a.Kind}.label() }

func (a reviewed) place() string {
	switch {
	case a.School != "":
		return a.School
	case a.Cluster != "":
		return a.Cluster
	}
	return "Cluster-wide work"
}

func (a reviewed) training() bool { return plreview.SalesforceKind(a.RecordType, a.Kind) == "training" }

// headcount is who attended, in words, or otherwise.
func (a reviewed) headcount(otherwise string) string {
	if a.Teachers+a.Leaders+a.Others == 0 {
		return otherwise
	}
	return plural(a.Teachers, "teacher", "teachers") + " · " + plural(a.Leaders, "leader", "leaders") + " · " + plural(a.Others, "other", "others")
}

// readReviewed is the activity in the verifier's reach (_ia_reach_q); work
// outside it is not found.
func (s *Service) readReviewed(ctx context.Context, p auth.Principal, id string) (a reviewed, err error) {
	where, args, err := iapages.Reach(ctx, s.db, p, s.now(), []any{id})
	if err != nil {
		return a, err
	}
	lead, more := iapages.LeadVerifiedSQL(len(args) + 1)
	rows, err := s.db.Query(ctx, `
SELECT a.id, a.activity_type, a.status, COALESCE(a.delivery_type, ''), COALESCE(a.fy, ''), COALESCE(a.focus_intervention, ''), btrim(COALESCE(a.salesforce_activity_id, '')),
  COALESCE(s.id, ''), COALESCE(s.name, ''), COALESCE(CASE WHEN s.deleted_at IS NULL THEN s.school_id END, ''), COALESCE(cl.id, ''), COALESCE(cl.name, ''),
  COALESCE(d.id, ''), COALESCE(d.name, ''), COALESCE(a.responsible_staff_id, ''),
  COALESCE((SELECT u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = a.responsible_staff_id), (SELECT u.name FROM "user" u WHERE u.id = a.responsible_staff_id), ''),
  COALESCE(pa.id, ''), COALESCE(pa.name, ''), COALESCE(pu.name, ''), btrim(COALESCE(a.activity_purpose_text, '')), COALESCE(a.salesforce_record_type_snapshot, ''),
  COALESCE(a.evidence_profile_snapshot, ''), btrim(COALESCE(a.expected_outcome, '')), btrim(COALESCE(a.actual_outcome, '')), btrim(COALESCE(a.actual_observations, '')),
  btrim(COALESCE(a.follow_up_note, '')), btrim(COALESCE(a.pl_review_note, '')),
  a.ssa_collection_expected, COALESCE(`+lead+`, false), EXISTS (SELECT 1 FROM evidence_record e WHERE e.activity_id = a.id AND NOT e.quarantined),
  COALESCE(a.programme_delivery_mode, '') = 'online', COALESCE(a.teachers_attended, 0), COALESCE(a.leaders_attended, 0), COALESCE(a.other_participants, 0),
  a.expected_participants, a.planned_date::timestamptz, a.scheduled_date, a.actual_delivery_date::timestamptz, a.execution_started_at,
  (SELECT count(*) FROM evidence_record e WHERE e.activity_id = a.id AND NOT e.quarantined AND e.status IN ('returned', 'rejected'))::int
FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id LEFT JOIN district d ON d.id = s.district_id
LEFT JOIN partner pa ON pa.id = a.assigned_partner_id LEFT JOIN "user" pu ON pu.id = pa.user_id
WHERE a.id = $1 AND a.deleted_at IS NULL AND (`+where+`)`, append(args, more...)...)
	if err == nil {
		a, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[reviewed])
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return a, pagegate.ErrNotAvailable
	}
	if err != nil {
		return a, fmt.Errorf("activitypages: reading the activity to verify: %w", err)
	}
	return a, nil
}

// linked is a fact that opens the record it names, for a reader who may.
func (s *Service) linked(ctx context.Context, p auth.Principal, label, name, path, id, none string) (*screensv1.PageFact, error) {
	if name == "" {
		return fact(label, none), nil
	}
	f := fact(label, name)
	yes, err := s.opens(ctx, p, path+id)
	if yes && id != "" {
		f.Href = path + id
	}
	return f, err
}

func dayOr(t *time.Time, none string) string {
	if t == nil {
		return none
	}
	return local(*t).Format(day)
}

// repeat is another activity this one looks like, and why.
type repeat struct{ ID, Kind, Place, Reason string }

// repeats is DuplicateDetectionService.detect_duplicates.
func (s *Service) repeats(ctx context.Context, id string) ([]repeat, error) {
	rows, err := s.db.Query(ctx, `
SELECT b.id, b.activity_type, COALESCE(sc.name, cl.name, 'Cluster-wide'), x.reason FROM (
  SELECT b.id, 'Same school, date, staff and activity type' AS reason, 1 AS n FROM activity a JOIN activity b ON b.id <> a.id AND b.school_id = a.school_id
      AND b.planned_date = a.planned_date AND b.responsible_staff_id IS NOT DISTINCT FROM a.responsible_staff_id AND b.activity_type = a.activity_type
    WHERE a.id = $1
  UNION ALL SELECT b.id, 'Same Salesforce ID (' || a.salesforce_activity_id || ')', 2 FROM activity a JOIN activity b ON b.id <> a.id
      AND b.salesforce_activity_id = a.salesforce_activity_id WHERE a.id = $1 AND a.salesforce_activity_id <> ''
  UNION ALL SELECT DISTINCT o.activity_id, 'Same evidence file: ' || e.original_name, 3 FROM evidence_record e JOIN evidence_record o ON o.original_name = e.original_name
      AND o.file_size = e.file_size AND o.activity_id <> e.activity_id WHERE e.activity_id = $1) x
JOIN activity b ON b.id = x.id AND b.deleted_at IS NULL LEFT JOIN school sc ON sc.id = b.school_id LEFT JOIN cluster cl ON cl.id = b.cluster_id
ORDER BY x.n, b.created_at, b.id LIMIT 50`, id)
	if err != nil {
		return nil, fmt.Errorf("activitypages: looking for repeats: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[repeat])
	if err != nil {
		return nil, fmt.Errorf("activitypages: looking for repeats: %w", err)
	}
	return out, nil
}

// decision is a button that opens one of the verifier's drawers.
func decision(label, href string, primary bool) *screensv1.PageAction {
	return &screensv1.PageAction{Key: strings.ToLower(label), Label: label, Primary: primary, Enabled: true, Drawer: true, Href: href}
}

// finding is one automatic check: whether it holds, and what it found.
func finding(label string, holds bool, words string) *screensv1.PageFact {
	tone := "good"
	if !holds {
		tone = "caution"
	}
	return &screensv1.PageFact{Label: label, Value: words, Tone: tone}
}

func (s *Service) workspace(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, error) {
	at := "/ia/verification/" + id + "/"
	if yes, err := s.opens(ctx, p, at); err != nil || !yes {
		return nil, errors.Join(err, pagegate.ErrNotAvailable)
	}
	a, err := s.readReviewed(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if a.Delivery == partnerWork {
		return &screensv1.GetPageResponse{Redirect: "/ia/partner-evidence/" + id + "/"}, nil
	}
	h := &screensv1.PageHeader{BackLabel: "Verification Queue", BackHref: "/ia/verification/", Eyebrow: "FY" + a.FY + " · Review Workspace",
		Title: "Review " + a.label(), Description: a.place() + " · Activity ID: #" + a.ID,
		Badges: []*screensv1.PageBadge{badge(a.standing(), "primary")}, Actions: []*screensv1.PageAction{}}
	blocks := []*screensv1.PageBlock{}
	switch {
	case a.LeadVerified:
		blocks = append(blocks, pagedraw.Card("", "", pagedraw.Text(leadVerifies, "info")))
	case a.Status == awaitingIA && iapages.Decides(p, a.Owner):
		h.Actions = append(h.Actions, decision("Verify", at+"verify", true), decision("Return", at+"return", false))
	}
	for _, l := range [][2]string{{"Audit Timeline", "/activities/" + id + "/timeline/"}, {"Compare Side-by-Side", "/ia/compare/?activity_id=" + id}} {
		if yes, err := s.opens(ctx, p, l[1]); err != nil {
			return nil, err
		} else if yes {
			h.Actions = append(h.Actions, &screensv1.PageAction{Key: "button", Label: l[0], Enabled: true, Href: l[1]})
		}
	}
	summary, err := s.summary(ctx, p, a)
	if err != nil {
		return nil, err
	}
	again, err := s.repeats(ctx, id)
	if err != nil {
		return nil, err
	}
	scores, checks, err := s.checks(ctx, a, again)
	if err != nil {
		return nil, err
	}
	purpose := a.Purpose
	if purpose == "" {
		purpose = "No purpose statement recorded."
	}
	files, err := Files(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	blocks = append(blocks, summary, pagedraw.Card("Purpose", "", pagedraw.Text(purpose, "")), checks)
	if len(again) > 0 {
		blocks = append(blocks, repeatedList(again))
	}
	blocks = append(blocks, List("Evidence Attachments", "No files. This activity is completed with its Salesforce ID.", "View", "Download", files), scores)
	attendance, err := s.attendance(ctx, p, a)
	if err != nil {
		return nil, err
	}
	blocks = append(blocks, attendance...)
	returns, err := s.returns(ctx, id)
	if err != nil {
		return nil, err
	}
	if returns != nil {
		blocks = append(blocks, returns)
	}
	return page(h, at, blocks...), nil
}

func (s *Service) summary(ctx context.Context, p auth.Principal, a reviewed) (*screensv1.PageBlock, error) {
	school, err := s.linked(ctx, p, "School", a.School, "/schools/", a.SchoolID, "Cluster-wide")
	if err != nil {
		return nil, err
	}
	cluster, err := s.linked(ctx, p, "Cluster", a.Cluster, "/clusters/", a.ClusterID, "No Cluster")
	if err != nil {
		return nil, err
	}
	district, err := s.linked(ctx, p, "District", a.District, "/districts/", a.DistrictID, "N/A")
	if err != nil {
		return nil, err
	}
	owner, focus, salesforce := a.OwnerName, "None Specified", fact("Salesforce Activity ID", a.Salesforce)
	if owner == "" {
		owner = "Unassigned"
	}
	if a.Focus != "" {
		focus = iapages.InterventionLabel(a.Focus)
	}
	if a.Salesforce == "" {
		salesforce = finding("Salesforce Activity ID", false, "Missing")
	}
	list := []*screensv1.PageFact{fact("Activity Type", a.label()), school}
	if a.Code != "" {
		list = append(list, fact("School ID", a.Code))
	}
	return facts("Activity Summary", append(list, cluster, district, fact("CCEO / Owner", owner), fact("Focus Intervention", focus), salesforce,
		fact("Planned Date", dayOr(a.Planned, "N/A")), fact("Actual Date", dayOr(a.Scheduled, "N/A")))...), nil
}

// checks is get_verification_checks: the school's confirmed scores for the
// activity's year, and what each automatic check found.
func (s *Service) checks(ctx context.Context, a reviewed, again []repeat) (scores, found *screensv1.PageBlock, err error) {
	ssaHolds, ssa := true, "Not applicable: no SSA was expected."
	if a.SSAExpected {
		ssaHolds, ssa = false, "No school is associated with the activity."
	}
	if a.SSAExpected && a.SchoolID != "" {
		var average *float64
		err := s.db.QueryRow(ctx, `SELECT average_score FROM ssa_record WHERE school_id = $1 AND deleted_at IS NULL AND verification_status = 'confirmed'
ORDER BY date_of_ssa DESC, created_at DESC LIMIT 1`, a.SchoolID).Scan(&average)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			ssa = "Required: no confirmed assessment score is recorded for this school."
		case err != nil:
			return nil, nil, fmt.Errorf("activitypages: reading the school's assessment: %w", err)
		default:
			ssaHolds, ssa = true, "Uploaded"
			if average != nil {
				ssa = "Uploaded: the average score is " + strconv.FormatFloat(*average, 'f', 1, 64)
			}
		}
	}
	rows, err := s.db.Query(ctx, `SELECT x.intervention, x.score::float8 FROM ssa_score x WHERE x.ssa_record_id = (SELECT id FROM ssa_record
  WHERE school_id = $1 AND fy = $2 AND verification_status = 'confirmed' AND deleted_at IS NULL ORDER BY date_of_ssa DESC LIMIT 1) ORDER BY x.intervention`, a.SchoolID, a.FY)
	if err != nil {
		return nil, nil, fmt.Errorf("activitypages: reading the school's scores: %w", err)
	}
	type score struct {
		Area  string
		Value *float64
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[score])
	if err != nil {
		return nil, nil, fmt.Errorf("activitypages: reading the school's scores: %w", err)
	}
	pairs := []string{}
	for _, x := range list {
		value := "—"
		if x.Value != nil {
			value = strconv.FormatFloat(*x.Value, 'f', 1, 64) + " / 10"
		}
		pairs = append(pairs, iapages.InterventionLabel(x.Area), value)
	}
	assessment := pagedraw.Text("No confirmed scores for FY"+a.FY+" are recorded for this school.", "")
	switch {
	case len(pairs) > 0:
		assessment = pagedraw.Facts(pairs...)
	case a.SchoolID == "":
		assessment = pagedraw.Text("This work is for a cluster, so it has no school assessment.", "")
	}
	heads := a.Teachers + a.Leaders + a.Others
	attended, attendance := true, "Not applicable for this activity type."
	if a.training() {
		attended, attendance = heads > 0, "Missing: nobody is recorded as attending."
		if attended {
			attendance = plural(heads, "participant", "participants") + " recorded."
		}
	}
	matches := "No matches"
	if len(again) > 0 {
		matches = plural(len(again), "match", "matches")
	}
	salesforce := a.Salesforce
	if salesforce == "" {
		salesforce = "Missing"
	}
	return pagedraw.Card("School Assessment (SSA)", "Confirmed scores for FY"+a.FY, assessment), facts("Automatic Checks",
		finding("Attendance", attended, attendance), finding("School assessment", ssaHolds, ssa), finding("Salesforce ID", a.Salesforce != "", salesforce),
		finding("Repeats", len(again) == 0, matches)), nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

func repeatedList(again []repeat) *screensv1.PageBlock {
	list := &screensv1.PageList{Title: "Looks like", Subtitle: "Other activities this one may repeat.", Count: strconv.Itoa(len(again))}
	for _, x := range again {
		list.Items = append(list.Items, &screensv1.PageListItem{Title: work{kind: x.Kind}.label() + " at " + x.Place, Lines: []string{x.Reason, "Activity ID: #" + x.ID},
			Actions: []*screensv1.PageAction{{Key: "button", Label: "Compare", Enabled: true, Href: "/ia/compare/?activity_id=" + x.ID}}})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}
}

// attendance is who came and, for a cluster's session, each member school
// and each visiting one.
func (s *Service) attendance(ctx context.Context, p auth.Principal, a reviewed) ([]*screensv1.PageBlock, error) {
	out := []*screensv1.PageBlock{facts("Attendance", fact("Teachers", strconv.Itoa(a.Teachers)), fact("School Leaders", strconv.Itoa(a.Leaders)), fact("Others", strconv.Itoa(a.Others)))}
	if a.ClusterID == "" {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT s.id, COALESCE(s.school_id, ''), s.name, s.id = ANY(COALESCE(a.attended_school_ids, '{}')), false FROM school s JOIN activity a ON a.id = $1
  WHERE s.cluster_id = $2 AND s.deleted_at IS NULL
UNION ALL SELECT s.id, COALESCE(s.school_id, ''), s.name, true, true FROM cluster_activity_attendance x JOIN school s ON s.id = x.school_id
  WHERE x.activity_id = $1 AND x.is_guest AND x.attended AND NOT (s.cluster_id IS NOT DISTINCT FROM $2 AND s.deleted_at IS NULL)
ORDER BY 5, 3, 1`, a.ID, a.ClusterID)
	if err != nil {
		return nil, fmt.Errorf("activitypages: reading the schools that attended: %w", err)
	}
	type came struct {
		ID, Code, Name  string
		Attended, Guest bool
	}
	schools, err := pgx.CollectRows(rows, pgx.RowToStructByPos[came])
	if err != nil {
		return nil, fmt.Errorf("activitypages: reading the schools that attended: %w", err)
	}
	if len(schools) == 0 {
		return out, nil
	}
	link, err := s.opens(ctx, p, "/schools/"+schools[0].ID)
	if err != nil {
		return nil, err
	}
	t := pagedraw.Table("School Attendance", "", "School ID", "School", "Attendance")
	for _, x := range schools {
		row := pagedraw.Row(x.Code, x.Name, "")
		if link {
			row.Cells[1].Href = "/schools/" + x.ID
		}
		said := &screensv1.PageCell{Text: "Absent", Badge: true, Tone: "danger"}
		if x.Attended {
			said.Text, said.Tone = "Attended", "success"
		}
		if x.Guest {
			said.Text = "Attended · visiting, not invited"
		}
		row.Cells[2] = said
		t.Rows = append(t.Rows, row)
	}
	return append(out, pagedraw.Block(t)), nil
}

// returns are the reasons this work was sent back before, latest first.
func (s *Service) returns(ctx context.Context, id string) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT c.comment, COALESCE(u.name, ''), c.created_at FROM ia_verification_comment c JOIN ia_verification v ON v.id = c.verification_id
LEFT JOIN "user" u ON u.id = c.created_by WHERE v.activity_id = $1 ORDER BY c.created_at DESC, c.id LIMIT 50`, id)
	if err != nil {
		return nil, fmt.Errorf("activitypages: reading the earlier returns: %w", err)
	}
	type note struct {
		Text, By string
		At       time.Time
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[note])
	if err != nil || len(list) == 0 {
		return nil, err
	}
	out := &screensv1.PageList{Title: "Previous returns", Count: strconv.Itoa(len(list))}
	for _, x := range list {
		by := x.By
		if by == "" {
			by = "Impact Assessment"
		}
		out.Items = append(out.Items, &screensv1.PageListItem{Title: x.Text, Lines: []string{by + " · " + local(x.At).Format(day)}})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: out}}, nil
}

// partnerReview is ia_partner_review_view: the plan beside what the partner
// did, its uploaded form and what was decided before.
func (s *Service) partnerReview(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, error) {
	at := "/ia/partner-evidence/" + id + "/"
	if yes, err := s.opens(ctx, p, at); err != nil || !yes {
		return nil, errors.Join(err, pagegate.ErrNotAvailable)
	}
	a, err := s.readReviewed(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if a.Delivery != partnerWork {
		return nil, pagegate.ErrNotAvailable
	}
	about := []string{a.label()}
	for _, x := range []string{a.Partner, a.Officer} {
		if x != "" && !slices.Contains(about, x) {
			about = append(about, x)
		}
	}
	h := &screensv1.PageHeader{BackLabel: "Partner Evidence", BackHref: "/ia/partner-evidence/", Eyebrow: "Verification", Title: a.place(),
		Description: strings.Join(about, " · "), Badges: []*screensv1.PageBadge{badge(coreschools.WorkStatusLabel(a.Delivery, a.Status), "primary")}, Actions: []*screensv1.PageAction{}}
	if a.Status == awaitingIA && iapages.Decides(p, a.Owner) {
		h.Actions = append(h.Actions, decision("Complete", at+"complete", true), decision("Return", at+"return", false))
	}
	school, err := s.linked(ctx, p, "School", a.School, "/schools/", a.SchoolID, "Cluster-wide")
	if err != nil {
		return nil, err
	}
	partner, err := s.linked(ctx, p, "Partner", a.Partner, "/partners/", a.PartnerID, "—")
	if err != nil {
		return nil, err
	}
	list := []*screensv1.PageFact{partner, school, fact("Planned date", dayOr(a.Planned, "—")), fact("Actual delivery", dayOr(a.Delivered, "Not recorded"))}
	if a.Expected != nil && *a.Expected > 0 {
		list = append(list, fact("Planned participants", strconv.Itoa(*a.Expected)))
	}
	list = append(list, fact("Actual attendance", a.headcount("Not recorded")))
	said := func(label, words, none string) {
		if words == "" {
			words = none
		}
		if words != "" {
			list = append(list, fact(label, words))
		}
	}
	said("Planned outcome", a.Outcome, "")
	said("Actual outcome", a.Actual, "Not recorded")
	said("Observations", a.Observations, "")
	said("Follow-up required", a.FollowUp, "")
	if a.Started != nil {
		list = append(list, fact("Started", local(*a.Started).Format(stamp)))
	}
	said("Salesforce", a.Salesforce, "Pending: entered at Complete")
	list = append(list, fact("Payment", a.payment()))
	blocks := []*screensv1.PageBlock{facts("Planned vs actual", list...)}
	if s.flags != nil {
		flags, err := s.flags(ctx, []string{id})
		if err != nil {
			return nil, err
		}
		if items := []*screensv1.PagePanelItem{}; len(flags[id]) > 0 {
			for _, f := range flags[id] {
				items = append(items, pagedraw.Text(f, "warning"))
			}
			blocks = append(blocks, pagedraw.Card("Look at first", "", items...))
		}
	}
	why, err := s.assigned(ctx, id)
	if err != nil {
		return nil, err
	}
	if why != nil {
		blocks = append(blocks, why)
	}
	form := plreview.UploadedFormName(a.Profile, a.Kind)
	if a.Files {
		blocks = append(blocks, pagedraw.Card(form, "", pagedraw.Text("Opens the uploaded form as one PDF, which can be downloaded.", ""),
			pagedraw.Links("View Uploaded "+form, "/api/evidence/activity/"+id+"/form")))
	} else {
		blocks = append(blocks, pagedraw.Card(form, "", pagedraw.Text("No "+form+" on this submission.", "warning")))
	}
	earlier, err := s.decisions(ctx, a)
	if err != nil {
		return nil, err
	}
	if earlier != nil {
		blocks = append(blocks, earlier)
	}
	return page(h, at, blocks...), nil
}

func (a reviewed) payment() string {
	switch {
	case a.Online:
		return "None: this work was online"
	case a.Status == "ia_verified":
		return "Eligible: with the Accountant"
	case slices.Contains([]string{"accountant_confirmed", "closed"}, a.Status):
		return "Cleared by the Accountant"
	}
	return "Not yet eligible"
}

// assigned is why the partner was given the work, when it was recorded.
func (s *Service) assigned(ctx context.Context, id string) (*screensv1.PageBlock, error) {
	var reason, standing string
	var assessed *time.Time
	err := s.db.QueryRow(ctx, `SELECT btrim(COALESCE(x.recommendation_reason, '')), COALESCE(r.verification_status, ''), r.date_of_ssa
FROM partner_assignment x LEFT JOIN ssa_record r ON r.id = x.source_ssa_id WHERE x.scheduled_activity_id = $1 ORDER BY x.created_at LIMIT 1`, id).Scan(&reason, &standing, &assessed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("activitypages: reading the assignment: %w", err)
	}
	items := []*screensv1.PagePanelItem{}
	if reason != "" {
		items = append(items, pagedraw.Text(reason, ""))
	}
	if assessed != nil {
		items = append(items, pagedraw.Text("From the SSA of "+local(*assessed).Format(day)+" ("+standing+").", ""))
	}
	if len(items) == 0 {
		return nil, nil
	}
	return pagedraw.Card("Why this work", "", items...), nil
}

// decisions are the note the work was last sent back with and the times it
// was verified.
func (s *Service) decisions(ctx context.Context, a reviewed) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `SELECT COALESCE(u.name, 'Impact Assessment'), COALESCE(h.verified_at, h.created_at), btrim(COALESCE(h.notes, '')) FROM ia_verification_history h
LEFT JOIN "user" u ON u.id = h.verified_by WHERE h.activity_id = $1 ORDER BY h.created_at DESC, h.id LIMIT 20`, a.ID)
	if err != nil {
		return nil, fmt.Errorf("activitypages: reading the earlier decisions: %w", err)
	}
	type decided struct {
		By    string
		At    time.Time
		Notes string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[decided])
	if err != nil {
		return nil, fmt.Errorf("activitypages: reading the earlier decisions: %w", err)
	}
	items := []*screensv1.PagePanelItem{}
	if a.ReturnNote != "" {
		items = append(items, pagedraw.Text(a.ReturnNote, ""))
	}
	for _, x := range list {
		words := local(x.At).Format(day) + ": verified by " + x.By
		if x.Notes != "" {
			words += " · " + x.Notes
		}
		items = append(items, pagedraw.Text(words, ""))
	}
	if len(items) == 0 {
		return nil, nil
	}
	return pagedraw.Card("Return history", "", items...), nil
}
