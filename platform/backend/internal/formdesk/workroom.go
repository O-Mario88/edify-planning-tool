package formdesk

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Workroom is the partner's page for one activity: its brief, its form, and
// the drawers that start it, upload the form and hand it in
// (partner_views.partner_activity_workroom_view,
// pages/partner/activity_workroom.html). The existing app draws its own page,
// so this one answers once Go serves alone.
type Workroom struct {
	DB       schooldirectory.Querier
	Programs Programs
}

var workroomPath = regexp.MustCompile(`^/partner/activities/([A-Za-z0-9]{1,30})/evidence$`)

// The states an activity is at on this page.
var (
	startable = []string{"scheduled", "partner_scheduled", "assigned_to_partner", "rescheduled"}
	verified  = []string{"ia_verified", "accountant_confirmed", "completed", "closed"}
	sentBack  = []string{"returned", "returned_by_pl", "returned_by_ia"}
)

const handedIn = "awaiting_ia_verification"

// brief is what was planned, and what is on file.
type brief struct {
	id, kind, status, partner, partnerName, profile       string
	schoolPK, code, school, district, cluster             string
	purpose, outcome, note, instructions, ssaDay, ssaWord string
	participants                                          *int
	planned, started                                      *time.Time
	kinds                                                 []string
}

func (b *brief) place() string {
	switch {
	case b.schoolPK != "":
		return b.school
	case b.cluster != "":
		return b.cluster
	}
	return "Field Work"
}

func (r Workroom) read(ctx context.Context, id string) (*brief, error) {
	b := &brief{}
	found := false
	rows, err := r.DB.Query(ctx, `SELECT a.id, a.activity_type, a.status, COALESCE(a.assigned_partner_id, ''), COALESCE(p.name, ''),
  COALESCE(a.evidence_profile_snapshot, ''), COALESCE(s.id, ''), COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(d.name, ''),
  COALESCE(k.name, ''), COALESCE(a.activity_purpose_text, ''), COALESCE(a.expected_outcome, ''), COALESCE(a.pl_review_note, ''),
  COALESCE(h.notes, ''), COALESCE(h.day, ''), COALESCE(h.standing, ''), a.expected_participants, a.planned_date, a.execution_started_at,
  COALESCE((SELECT array_agg(DISTINCT e.kind) FROM gateway_read.activity_evidence_kind e WHERE e.activity_id = a.id), '{}')
FROM activity a
LEFT JOIN partner p ON p.id = a.assigned_partner_id
LEFT JOIN school s ON s.id = a.school_id LEFT JOIN district d ON d.id = s.district_id
LEFT JOIN cluster k ON k.id = a.cluster_id
LEFT JOIN LATERAL (SELECT x.notes, to_char(r.date_of_ssa, 'YYYY-MM-DD') AS day, r.verification_status AS standing
  FROM partner_assignment x LEFT JOIN ssa_record r ON r.id = x.source_ssa_id
  WHERE x.scheduled_activity_id = a.id ORDER BY x.created_at DESC LIMIT 1) h ON true
WHERE a.id = $1 AND a.delivery_type = 'partner' AND a.deleted_at IS NULL`, id)
	if err != nil {
		return nil, fmt.Errorf("formdesk: reading the partner's activity: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		found = true
		if err := rows.Scan(&b.id, &b.kind, &b.status, &b.partner, &b.partnerName, &b.profile, &b.schoolPK, &b.code, &b.school, &b.district,
			&b.cluster, &b.purpose, &b.outcome, &b.note, &b.instructions, &b.ssaDay, &b.ssaWord, &b.participants, &b.planned, &b.started,
			&b.kinds); err != nil {
			return nil, fmt.Errorf("formdesk: reading the partner's activity: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("formdesk: reading the partner's activity: %w", err)
	}
	if !found {
		return nil, pagegate.ErrNotAvailable
	}
	return b, nil
}

// Build answers the one page.
func (r Workroom) Build(ctx context.Context, p auth.Principal, path string, _ url.Values) (*screensv1.GetPageResponse, bool, error) {
	at := workroomPath.FindStringSubmatch(path)
	if at == nil || !pagegate.DjangoAbsent(ctx) {
		return nil, false, nil
	}
	if !pageaccess.CanOpen(p.ActiveRole, false, partnerassigned.EvidencePath) {
		return nil, true, pagegate.ErrNotAvailable
	}
	b, err := r.read(ctx, at[1])
	if err != nil {
		return nil, true, err
	}
	partners, err := partnerassigned.PartnerIDs(ctx, r.DB, p)
	if err != nil {
		return nil, true, err
	}
	if !slices.Contains(partners, b.partner) {
		return nil, true, pagegate.ErrNotAvailable
	}
	member, err := partnerassigned.IsTeamMember(ctx, r.DB, p)
	if err != nil {
		return nil, true, err
	}
	if member {
		schools, err := partnerassigned.MemberSchools(ctx, r.DB, p)
		if err != nil {
			return nil, true, err
		}
		if !slices.Contains(schools, b.schoolPK) {
			return nil, true, pagegate.ErrNotAvailable
		}
	}
	page, open := b.page(p.Name)
	if r.Programs != nil {
		more, err := r.Programs.Brief(ctx, b.id, open)
		if err != nil {
			return nil, true, err
		}
		page.Blocks = append(page.Blocks, more...)
	}
	return page, true, nil
}

// page is the page, and whether the work can still be filled in.
func (b *brief) page(reader string) (*screensv1.GetPageResponse, bool) {
	kind := myplan.TypeLabel(b.kind)
	planned := ""
	if b.planned != nil {
		planned = b.planned.Format("02 Jan 2006")
	}
	about := kind + " · Planned " + planned
	if b.started != nil {
		about += " · Started " + b.started.In(zone).Format("02 Jan 2006 15:04")
	}
	badge := func(text, tone string) []*screensv1.PageBadge {
		return []*screensv1.PageBadge{{Text: text, Tone: tone}}
	}
	drawer := func(key, label, href string, primary bool) *screensv1.PageAction {
		return &screensv1.PageAction{Key: key, Label: label, Href: href, Enabled: true, Drawer: true, Primary: primary}
	}
	header := &screensv1.PageHeader{BackLabel: "My Plan", BackHref: partnerassigned.MyPlanPath, Title: b.place(), Description: about}
	base := "/partner/activities/" + b.id
	submit := drawer("submit", "Submit Evidence to IA", base+"/submit", true)
	done, open := false, false
	switch {
	case slices.Contains(startable, b.status):
		header.Badges = badge("Ready to Start", "plain")
		header.Actions = []*screensv1.PageAction{drawer("start", "Start Activity", base+"/start", true)}
	case b.status == handedIn:
		header.Badges, done = badge("Submitted for Verification", "info"), true
	case slices.Contains(verified, b.status):
		header.Badges, done = badge("Verified", "good"), true
	case slices.Contains(sentBack, b.status):
		header.Badges, open = badge("Returned for Correction", "alert"), true
	default:
		header.Badges, open = badge("In Progress", "info"), true
	}
	blocks := []*screensv1.PageBlock{}
	if open && slices.Contains(sentBack, b.status) && b.note != "" {
		blocks = append(blocks, panel("Returned by IA — correct and resubmit", "", &screensv1.PagePanelItem{
			Kind: &screensv1.PagePanelItem_Text{Text: b.note}, Tone: "danger"}))
	}
	blocks = append(blocks, panel("Assignment brief", "What was planned. You enter your actual delivery when you submit; planned figures are never copied in for you.",
		&screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Fields{Fields: &screensv1.PageFacts{Facts: b.facts(reader, kind, planned)}}}))
	if len(header.Actions) > 0 {
		blocks = append(blocks, panel("Ready to deliver this work?", "Start records the moment you began — it never marks anything complete."))
	} else {
		blocks = append(blocks, b.evidence(open))
	}
	if open {
		header.Actions = []*screensv1.PageAction{submit}
	}
	if done {
		words := "Submitted to IA — your entries are locked while verification runs. Track it on Completed & Payments."
		if b.status != handedIn {
			words = "Verified — see payment progress on Completed & Payments."
		}
		blocks = append(blocks, panel("", "", &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: words},
			TextLinks: []*screensv1.PageLink{{Text: "Completed & Payments", Href: completedAt}}}))
	}
	return &screensv1.GetPageResponse{Header: header, Blocks: blocks, WebPath: WorkPath(b.id)}, open
}

func panel(title, subtitle string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Subtitle: subtitle, Items: items}}}
}

// facts are the read-only brief.
func (b *brief) facts(reader, kind, planned string) []*screensv1.PageFact {
	out := []*screensv1.PageFact{}
	add := func(label, value string) {
		if value != "" {
			out = append(out, &screensv1.PageFact{Label: label, Value: value})
		}
	}
	if b.partnerName != "" {
		add("Organisation", b.partnerName+" · "+reader)
	}
	if b.schoolPK != "" {
		add("School", strings.TrimSuffix(b.school+" ("+b.code+") · "+b.district, " · "))
	} else {
		add("Cluster", b.cluster)
	}
	add("Activity", kind)
	add("Purpose", b.purpose)
	add("Planned date", planned)
	if b.participants != nil && *b.participants > 0 {
		add("Planned participants", strconv.Itoa(*b.participants))
	}
	add("Planned outcome", b.outcome)
	if b.ssaDay != "" {
		add("SSA context", "SSA of "+b.ssaDay+" · "+title(b.ssaWord))
	}
	add("Instructions", b.instructions)
	return out
}

func title(word string) string {
	if word == "" {
		return ""
	}
	return strings.ToUpper(word[:1]) + word[1:]
}

// evidence is the page's checklist, the uploaded form and its upload.
func (b *brief) evidence(open bool) *screensv1.PageBlock {
	form := activities.FormKind(b.profile, b.kind)
	needed := activities.RequiredForms(b.profile, b.kind)
	words := "Every required item below must be uploaded before you can submit."
	if len(needed) == 0 {
		words = "Evidence is optional for this activity type — upload what you have."
	}
	items := []*screensv1.PagePanelItem{}
	for _, kind := range needed {
		line, tone := activities.FormLabel(kind)+" — still needed", "warning"
		if slices.Contains(b.kinds, kind) {
			line, tone = activities.FormLabel(kind)+" — uploaded", "success"
		}
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: line}, Tone: tone})
	}
	name := evidence.FormName(form)
	links := []*screensv1.PageLink{}
	held := slices.Contains(b.kinds, form)
	if held {
		links = append(links, &screensv1.PageLink{Text: "View Uploaded " + name, Href: FormPath(b.id)})
	}
	if open {
		label := "Upload " + name
		if held {
			label = "Add Another Page"
		}
		links = append(links, &screensv1.PageLink{Text: label, Href: "/activities/" + b.id + "/evidence", Drawer: true})
	}
	if len(links) > 0 {
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: links}}})
	}
	return panel("Evidence", words, items...)
}

var zone = func() *time.Location {
	z, err := time.LoadLocation(homecountry.ZoneName)
	if err != nil {
		panic("formdesk: " + err.Error())
	}
	return z
}()
