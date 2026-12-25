// Package formdesk is the partner's side of one activity, saved through Go:
// it starts the work, uploads the form the work is verified from, and hands
// it in to Impact Assessment (partner_views.partner_activity_start_action and
// partner_activity_submit_action, my_plan_views.evidence_upload_action). It
// also opens an uploaded form for whoever may read the activity's evidence.
package formdesk

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/detailpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

const (
	planGate    = "/my-plan"
	partnerWork = "partner"
	staffTakes  = "Staff work is completed with its Salesforce visit ID or training ID. No form is uploaded for it."
	monitorOnly = "Partner-owned activity — staff can only monitor."
	addTheForm  = "Add the form (take a photo or choose files), then Submit."
	differentQ  = "Is this a different page from the one you have uploaded?"
	completedAt = "/partner/completed"
)

// Programs are the EdTech programs' own part of a partner's work, which
// answers nothing for any other work.
type Programs interface {
	// Asks are the questions beside the ones every activity has.
	Asks(c *desk.Call, activity string) ([]*desk.Item, error)
	// Answers reads what was answered, and gives back what keeps it.
	Answers(c *desk.Call, activity string) (func(context.Context, pgx.Tx) error, error)
	// Brief is what the work's own page shows beside its form; open is
	// whether the work can still be filled in.
	Brief(ctx context.Context, activity string, open bool) ([]*screensv1.PageBlock, error)
}

// Service makes the saves.
type Service struct {
	Work     *activities.Service
	Forms    *evidence.Service
	Programs Programs
}

// Routes are the partner's paths.
func (s *Service) Routes() []desk.Route {
	const id, gate = `/([A-Za-z0-9]{1,30})`, partnerassigned.EvidencePath
	return []desk.Route{
		{Path: "/activities" + id + "/evidence(?:/action)?", Gate: planGate, Drawer: s.uploadDrawer, Save: s.upload, Own: true},
		{Path: "/partner/activities" + id + "/start(?:-action)?", Gate: gate, Drawer: s.startDrawer, Save: s.start, Own: true},
		{Path: "/partner/activities" + id + "/submit(?:-action)?", Gate: gate, Drawer: s.submitDrawer, Save: s.submit, Own: true},
	}
}

// work is the activity as these drawers read it.
type work struct {
	ID, Kind, Status, Delivery, Partner, School, Place, Cluster, Profile, RecordType string
	Outcome, Observations, FollowUp                                                  string
	Teachers, Leaders, Others                                                        *int
	Delivered                                                                        *time.Time
	Attended                                                                         []string
}

func (w *work) form() string { return activities.FormKind(w.Profile, w.Kind) }

func read(c *desk.Call) (*work, error) {
	rows, err := desk.Rows[work](c, `SELECT a.id, a.activity_type, a.status, COALESCE(a.delivery_type, ''), COALESCE(a.assigned_partner_id, ''),
  COALESCE(a.school_id, ''), COALESCE(s.name, k.name, 'Field Work'), COALESCE(a.cluster_id, ''), COALESCE(a.evidence_profile_snapshot, ''),
  COALESCE(a.salesforce_record_type_snapshot, ''), COALESCE(a.actual_outcome, ''), COALESCE(a.actual_observations, ''), COALESCE(a.follow_up_note, ''),
  a.teachers_attended, a.leaders_attended, a.other_participants, a.actual_delivery_date::timestamptz, COALESCE(a.attended_school_ids, '{}')
 FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster k ON k.id = a.cluster_id
 WHERE a.id = $1 AND a.deleted_at IS NULL`, c.Args[0])
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse(desk.NoPage)
	}
	return &rows[0], nil
}

// mine is the organisation's own work, at a school given to this team
// member.
func mine(c *desk.Call) (w *work, partners []string, err error) {
	if w, err = read(c); err != nil {
		return nil, nil, err
	}
	if partners, err = partnerassigned.PartnerIDs(c, c.Pool, c.Person); err != nil {
		return nil, nil, err
	}
	if w.Delivery != partnerWork || w.Partner == "" || !slices.Contains(partners, w.Partner) {
		return nil, nil, desk.Refuse(activities.NotPartnerWork)
	}
	member, err := partnerassigned.IsTeamMember(c, c.Pool, c.Person)
	if err != nil || !member {
		return w, partners, err
	}
	schools, err := partnerassigned.MemberSchools(c, c.Pool, c.Person)
	if err != nil {
		return nil, nil, err
	}
	if !slices.Contains(schools, w.School) {
		return nil, nil, desk.Refuse(desk.NoPage)
	}
	return w, partners, nil
}

// uploads is the work this person may upload the form of.
func uploads(c *desk.Call) (*work, error) {
	w, err := read(c)
	if err != nil {
		return nil, err
	}
	if w.Delivery != partnerWork {
		return nil, desk.Refuse(staffTakes)
	}
	partners, err := partnerassigned.PartnerIDs(c, c.Pool, c.Person)
	if err != nil {
		return nil, err
	}
	if len(partners) == 0 {
		return nil, desk.Refuse(monitorOnly)
	}
	w, _, err = mine(c)
	return w, err
}

func (s *Service) uploadDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := uploads(c)
	if err != nil {
		return nil, err
	}
	name := evidence.FormName(w.form())
	_, held, err := s.Forms.Held(c, w.ID, w.form())
	if err != nil {
		return nil, err
	}
	pages := desk.Input("file", "pages", name, "", true)
	pages.GetField().FilePurpose = "pages"
	pages.GetField().Help = "Take a photo of each page, or choose PDFs or photos. The pages are joined into one PDF, in the order you add them."
	items := []*desk.Item{}
	if held {
		items = append(items, desk.Line("This form is uploaded. Add a file only if it is a different page of it: every page is kept in the one PDF."),
			desk.Link("View Uploaded "+name, FormPath(w.ID)))
		pages.GetField().Label = "Another page of the " + name
	}
	items = append(items, pages)
	if held {
		items = append(items, desk.Select("another_page", differentQ, "", true, desk.Choices{{"yes", "Yes, a different page"},
			{"no", "No, the same page"}}.Options("Choose an answer")))
	}
	return desk.Form("Upload evidence for "+w.Place, "", "Submit", items...), nil
}

// upload is evidence_upload_action for partner work.
func (s *Service) upload(c *desk.Call) (desk.Answer, error) {
	w, err := uploads(c)
	if err != nil {
		return desk.Answer{}, err
	}
	pages := c.Values.List("pages")
	if len(pages) == 0 {
		return desk.Answer{}, desk.Refuse(addTheForm)
	}
	form := w.form()
	name := evidence.FormName(form)
	if c.Values.Text("another_page") == "no" {
		return desk.Answer{}, desk.Refuse("The %s is already uploaded, so the same page is not uploaded again.", name)
	}
	if err := s.Forms.AddForm(c, c.Person, w.ID, form, pages, c.Values.Text("another_page") == "yes"); err != nil {
		return desk.Answer{}, said(err)
	}
	if err := c.AuditAlone(desk.Row{Action: "upload_evidence", Kind: "Activity", ID: w.ID, Reason: "Evidence file uploaded"}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: name + " uploaded."}, nil
}

// said carries another service's refusal into the drawer's own.
func said(err error) error {
	var work *activities.Refusal
	var file *evidence.Refusal
	switch {
	case errors.As(err, &work):
		return desk.Refuse("%s", work.Message)
	case errors.As(err, &file):
		return desk.Refuse("%s", file.Message)
	}
	return err
}

func (s *Service) startDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, _, err := mine(c)
	if err != nil {
		return nil, err
	}
	return desk.Confirm("Start "+myplan.TypeLabel(w.Kind), w.Place,
		"Ready to deliver this work? Start records the moment you began — it never marks anything complete.", "Start Activity")(c)
}

func (s *Service) start(c *desk.Call) (desk.Answer, error) {
	w, partners, err := mine(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := s.Work.StartPartnerWork(c, c.Person, w.ID, partners, c.Origin); err != nil {
		return desk.Answer{}, said(err)
	}
	return desk.Answer{Message: "Activity started.", Redirect: WorkPath(w.ID)}, nil
}

func count(n *int) string {
	if n == nil {
		return ""
	}
	return strconv.Itoa(*n)
}

func (s *Service) submitDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, _, err := mine(c)
	if err != nil {
		return nil, err
	}
	held, _, err := s.Forms.Held(c, w.ID, w.form())
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{}
	if !held {
		items = append(items, desk.Note("Upload the "+evidence.FormName(w.form())+" first: Impact Assessment verifies this work from it.", "warning"))
	}
	day := ""
	if w.Delivered != nil {
		day = w.Delivered.UTC().Format(time.DateOnly)
	}
	done := desk.Day("actual_delivery_date", "Actual delivery date", day, true, "Your actual delivery. Planned figures are never copied in for you.")
	done.GetField().MaxDate = c.Today().Format(time.DateOnly)
	items = append(items, done)
	if activities.IsTrainingRecord(w.RecordType, w.Kind) {
		items = append(items, desk.Input("number", "teachers_attended", "Teachers", count(w.Teachers), false),
			desk.Input("number", "leaders_attended", "Leaders", count(w.Leaders), false),
			desk.Input("number", "other_participants", "Others", count(w.Others), false))
	}
	if w.Cluster != "" {
		type member struct{ ID, Name string }
		schools, err := desk.Rows[member](c, `SELECT id, name FROM school WHERE cluster_id = $1 AND deleted_at IS NULL
  AND operational_status IN ('active', 'reopened') ORDER BY name, id`, w.Cluster)
		if err != nil {
			return nil, err
		}
		options := []*screensv1.DrawerOption{}
		for _, m := range schools {
			options = append(options, &screensv1.DrawerOption{Value: m.ID, Label: m.Name})
		}
		if len(options) > 0 {
			items = append(items, desk.Checks("attended_school_ids", "Schools represented", w.Attended, options))
		}
	}
	asks := []*desk.Item{}
	if s.Programs != nil {
		if asks, err = s.Programs.Asks(c, w.ID); err != nil {
			return nil, err
		}
	}
	seen, next := "Observations", "Follow-up required (optional)"
	if len(asks) > 0 {
		seen, next = "Problems met", "What you advise next"
	}
	items = append(append(items, asks...), desk.Area("actual_outcome", "Activity outcome", w.Outcome, false, 0, ""),
		desk.Area("actual_observations", seen, w.Observations, len(asks) > 0, 0, ""),
		desk.Area("follow_up_note", next, w.FollowUp, len(asks) > 0, 0, ""))
	return desk.Form("Submit Evidence to IA", w.Place, "Submit Evidence to IA", items...), nil
}

func (s *Service) submit(c *desk.Call) (desk.Answer, error) {
	w, partners, err := mine(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if c.Values.Text("actual_delivery_date") == "" {
		return desk.Answer{}, desk.Refuse("Enter the actual delivery date.")
	}
	form := url.Values{}
	for name, value := range c.Values {
		form.Set(name, value)
	}
	form["attended_school_ids"] = c.Values.List("attended_school_ids")
	also := []func(context.Context, pgx.Tx) error{}
	if s.Programs != nil {
		keep, err := s.Programs.Answers(c, w.ID)
		if err != nil {
			return desk.Answer{}, err
		}
		if keep != nil {
			also = append(also, keep)
		}
	}
	if err := s.Work.HandInPartnerWork(c, c.Person, w.ID, partners, form, c.Origin, also...); err != nil {
		return desk.Answer{}, said(err)
	}
	return desk.Answer{Message: "Submitted to Impact Assessment.", Redirect: completedAt}, nil
}

// WorkPath is the partner's page for one activity, and FormPath the address
// that opens the form uploaded for it.
func WorkPath(id string) string { return "/partner/activities/" + id + "/evidence" }

// FormPath opens the activity's uploaded form.
func FormPath(id string) string { return "/api/evidence/activity/" + id + "/form" }

var (
	formFile = regexp.MustCompile(`^/api/evidence/activity/([A-Za-z0-9]{1,30})/form$`)
	oneFile  = regexp.MustCompile(`^/api/evidence/([A-Za-z0-9]{1,30})/file$`)
	// readers are the permissions that open evidence (evidence.views.VIEW).
	readers = []string{"planning.view", "evidence.review", "payment.act"}
)

// File serves an uploaded form and a single evidence file, in the page or as
// a download.
func (s *Service) File(db schooldirectory.Querier, now func() time.Time) detailpages.FileRoute {
	return func(target string) (detailpages.FileExport, bool) {
		form, one := formFile.FindStringSubmatch(target), oneFile.FindStringSubmatch(target)
		if form == nil && one == nil {
			return nil, false
		}
		return func(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
			if !slices.ContainsFunc(readers, func(right string) bool { return rbac.Grants(p.ActiveRole, right) }) {
				return "", nil, true, pagegate.ErrForbidden
			}
			opens := func(id string) error { return s.mayRead(ctx, db, p, id, now()) }
			if one != nil {
				name, _, body, found, err := s.Forms.File(ctx, one[1], query.Get("download") == "1", opens)
				if err == nil && !found {
					err = pagegate.ErrNotAvailable
				}
				return name, body, true, refusedFile(err)
			}
			if err := opens(form[1]); err != nil {
				return "", nil, true, refusedFile(err)
			}
			var kind, profile, place string
			if err := db.QueryRow(ctx, `SELECT a.activity_type, COALESCE(a.evidence_profile_snapshot, ''), COALESCE(s.name, k.name, '')
  FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster k ON k.id = a.cluster_id WHERE a.id = $1`, form[1]).
				Scan(&kind, &profile, &place); err != nil {
				return "", nil, true, fmt.Errorf("formdesk: reading the form's activity: %w", err)
			}
			wanted := activities.FormKind(profile, kind)
			name, _, body, found, err := s.Forms.Form(ctx, form[1], wanted)
			switch {
			case err != nil:
				return "", nil, true, refusedFile(err)
			case !found:
				return "", nil, true, workbook.BadRequest("No form has been uploaded for this activity.")
			case name == "":
				name = strings.TrimSuffix(evidence.FormName(wanted)+" - "+place, " - ") + ".pdf"
			}
			return name, body, true, nil
		}, true
	}
}

func refusedFile(err error) error {
	var no *evidence.Refusal
	if errors.As(err, &no) {
		return workbook.BadRequest(no.Message)
	}
	return err
}

// mayRead is _assert_activity_readable: the evidence's own reach, or, for
// anyone but the Accountant, whoever may open the activity's record.
func (s *Service) mayRead(ctx context.Context, db schooldirectory.Querier, p auth.Principal, id string, now time.Time) error {
	var partner string
	if err := db.QueryRow(ctx, `SELECT COALESCE(max(assigned_partner_id), '') FROM activity WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&partner); err != nil {
		return fmt.Errorf("formdesk: reading the file's activity: %w", err)
	}
	if partner != "" {
		partners, err := partnerassigned.PartnerIDs(ctx, db, p)
		if err != nil {
			return err
		}
		if slices.Contains(partners, partner) {
			return nil
		}
	}
	err := s.Forms.MayRead(ctx, p, id)
	var no *evidence.Refusal
	if !errors.As(err, &no) {
		return err
	}
	if p.ActiveRole == "Accountant" {
		return pagegate.ErrForbidden
	}
	access, err := myplan.ReadActivityAccess(ctx, db, p, id, now)
	if err != nil {
		return err
	}
	if !access.Visible {
		return pagegate.ErrForbidden
	}
	return nil
}
