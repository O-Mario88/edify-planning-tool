package meetings

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Root is where the meetings are.
const Root = "/regional/meetings"

// Pages draws them.
type Pages struct {
	DB      schooldirectory.Querier
	Now     func() time.Time
	Service *Service
}

type view struct {
	ctx     context.Context
	s       *Pages
	p       auth.Principal
	access  *orgstructure.Access
	regions []orgstructure.Region
	query   url.Values
	now     time.Time
	fy      string
	// host is this copy's country, for its own staff who look after the
	// meetings that other countries planned for it; they see no other.
	host *orgstructure.Country
}

var tabs = [][2]string{{"upcoming", "Upcoming"}, {"held", "Held"}, {"followups", "Follow-ups"}, {"cancelled", "Cancelled"}}

// Ours is whether a path is one of these pages.
func Ours(path string) bool {
	path = strings.TrimSuffix(path, "/")
	return path == Root || strings.HasPrefix(path, Root+"/")
}

// Build answers /regional/meetings and /regional/meetings/{id}.
func (s *Pages) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	oversight := path == planningPath && p.ActiveRole == oversightRole
	if !oversight && !Ours(path) {
		return nil, false, nil
	}
	now := s.Now()
	y, m, d := now.In(homecountry.Zone()).Date()
	access, err := orgstructure.Resolve(ctx, s.DB, p, time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return nil, true, err
	}
	v := &view{ctx: ctx, s: s, p: p, access: access, regions: access.Regions(orgstructure.Meetings, orgstructure.OnlineTraining), query: query, now: now, fy: query.Get("fy")}
	if len(v.regions) == 0 && s.Service.Joined {
		own, is, err := hostOf(ctx, s.DB, p)
		if err != nil {
			return nil, true, err
		}
		if is {
			v.host, v.regions = &own, access.Structure.Regions
			v.regions = slices.DeleteFunc(slices.Clone(v.regions), func(r orgstructure.Region) bool { return !slices.Contains(r.Countries, own) })
		}
	}
	if len(v.regions) == 0 {
		return nil, true, pagegate.ErrNotAvailable
	}
	if !slices.Contains(schooldirectory.FYOptions(now), v.fy) {
		v.fy = schooldirectory.OperationalFY(now)
	}
	path = strings.TrimSuffix(path, "/")
	var out *screensv1.GetPageResponse
	switch {
	case oversight:
		out, err = v.planning()
	case path == Root:
		out, err = v.list()
	default:
		out, err = v.one(strings.TrimPrefix(path, Root+"/"))
	}
	if err != nil {
		return nil, true, err
	}
	out.WebPath = path
	return out, true, nil
}

// Menu is the page in a reader's menu, for whoever plans meetings.
func (s *Pages) Menu(ctx context.Context, p auth.Principal) ([]navigation.Extra, error) {
	if p.InActingAppointment || p.UserID == "" {
		return nil, nil
	}
	access, err := orgstructure.Resolve(ctx, s.DB, p, s.Now())
	if err != nil {
		return nil, err
	}
	entry := []navigation.Extra{{Label: "Meetings and Orientations", URL: Root, Icon: "calendar", Key: "regional_meetings"}}
	for _, r := range access.Regions(orgstructure.Meetings) {
		if at, held := access.Position(r.ID); held {
			if at.Position.Key == orgstructure.OTC {
				entry[0].Section = "ONLINE LEARNING" // Beside the courses it is about.
			}
			return entry, nil
		}
	}
	if s.Service.Joined {
		// Country staff find it once another country plans one for theirs.
		if _, is, err := hostOf(ctx, s.DB, p); err != nil || !is {
			return nil, err
		}
		var any bool
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM org_structure.online_session WHERE origin <> '')`).Scan(&any); err != nil || !any {
			return nil, err
		}
		return entry, nil
	}
	return nil, nil
}

// countries are where the reader may see a region's meetings.
func (v *view) countries(region string) []orgstructure.Country {
	if v.host != nil {
		return []orgstructure.Country{*v.host}
	}
	out := v.access.Countries(region, orgstructure.Meetings)
	for _, c := range v.access.Countries(region, orgstructure.OnlineTraining) {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// seen is the SQL of the meetings s that the reader may see at all.
func (v *view) seen() string {
	if v.host != nil {
		return "s.origin <> ''"
	}
	return mineOf(v.access, v.regions)
}

func (v *view) allowed() []string {
	out := []string{}
	for _, r := range v.regions {
		out = append(out, orgstructure.IDs(v.countries(r.ID))...)
	}
	return out
}

func (v *view) plans() bool {
	return slices.ContainsFunc(v.regions, func(r orgstructure.Region) bool {
		_, held := v.access.Position(r.ID)
		return held && v.access.May(r.ID, orgstructure.Meetings)
	})
}

// PlanActions are the buttons that plan each kind of work, for this page and
// the Planning page.
func PlanActions(a *orgstructure.Access) []*screensv1.PageAction {
	if slices.ContainsFunc(a.Held, func(x orgstructure.Appointment) bool {
		return x.Position.Key == orgstructure.RPL || x.Position.Key == orgstructure.RVP
	}) {
		// One form plans every kind of oversight (the owner, 2026-12-28).
		return []*screensv1.PageAction{desk.Button("Schedule", Root+"/plan", true)}
	}
	return []*screensv1.PageAction{desk.Button("Schedule meeting", Root+"/plan?kind=meeting", true), desk.Button("Schedule orientation", Root+"/plan?kind=orientation", false), desk.Button("Schedule "+trainings(a), Root+"/plan?kind=training", false),
		desk.Button("Schedule workshop", Root+"/plan?kind=workshop", false), desk.Button("Schedule school visit", Root+"/plan?kind=visit", false), desk.Button("Schedule follow-up", Root+"/plan?kind=followup", false), desk.Button("Schedule other activity", Root+"/plan?kind=other", false)}
}

func (v *view) list() (*screensv1.GetPageResponse, error) {
	tab := "upcoming"
	for _, t := range tabs {
		if t[0] == v.query.Get("tab") {
			tab = t[0]
		}
	}
	kind, inCountry := v.query.Get("kind"), v.query.Get("country")
	allowed := v.allowed()
	if inCountry != "" {
		if !slices.Contains(allowed, inCountry) {
			return nil, pagegate.ErrNotAvailable
		}
		allowed = []string{inCountry}
	}
	f := &screensv1.PageFilters{Hidden: map[string]string{"tab": tab}}
	year := &screensv1.PageFilter{Name: "fy", Label: "Fiscal year", Value: v.fy}
	for _, y := range schooldirectory.FYOptions(v.now) {
		year.Options = append(year.Options, &screensv1.PageFilterOption{Value: y, Label: "FY" + y})
	}
	kinds := &screensv1.PageFilter{Name: "kind", Label: "Kind", Value: kind, Options: []*screensv1.PageFilterOption{{Label: "Every kind"}}}
	for _, k := range Kinds {
		kinds.Options = append(kinds.Options, &screensv1.PageFilterOption{Value: k[0], Label: k[1]})
	}
	where := &screensv1.PageFilter{Name: "country", Label: "Country", Value: inCountry, Options: []*screensv1.PageFilterOption{{Label: "Every country"}}}
	for _, r := range v.regions {
		for _, c := range v.countries(r.ID) {
			where.Options = append(where.Options, &screensv1.PageFilterOption{Value: c.ID, Label: c.Name})
		}
	}
	f.Filters = []*screensv1.PageFilter{year, kinds, where}
	type total struct{ Planned, Held, Late, Invited, Came, Actions, Overdue int }
	var t total
	if err := v.s.DB.QueryRow(v.ctx, `WITH mine AS (SELECT s.* FROM org_structure.online_session s WHERE s.fy = $1 AND ($2 = '' OR s.kind = $2) AND s.region_id::text = ANY($4) AND `+v.seen()+` AND EXISTS (SELECT 1 FROM org_structure.online_session_country k WHERE k.session_id = s.id AND k.country_id::text = ANY($3)))
 SELECT count(*) FILTER (WHERE status = 'planned'), count(*) FILTER (WHERE status = 'completed'), count(*) FILTER (WHERE status = 'planned' AND starts_at < $5),
  (SELECT count(*) FROM org_structure.meeting_person p JOIN mine m ON m.id = p.session_id WHERE m.status = 'completed' AND p.removed_at IS NULL AND p.country_id::text = ANY($3)) + (SELECT COALESCE(sum(`+elsewhere("invited", "$3")+`), 0) FROM mine s WHERE s.status = 'completed'),
  (SELECT count(*) FROM org_structure.meeting_person p JOIN mine m ON m.id = p.session_id WHERE m.status = 'completed' AND p.removed_at IS NULL AND p.country_id::text = ANY($3) AND p.attendance IN ('present', 'partial')) + (SELECT COALESCE(sum(`+elsewhere("came", "$3")+`), 0) FROM mine s WHERE s.status = 'completed'),
  (SELECT count(*) FROM org_structure.meeting_action x JOIN mine m ON m.id = x.session_id WHERE x.done_at IS NULL),
  (SELECT count(*) FROM org_structure.meeting_action x JOIN mine m ON m.id = x.session_id WHERE x.done_at IS NULL AND x.due_on < current_date) FROM mine`, v.fy, kind, allowed, v.regionIDs(), v.now).
		Scan(&t.Planned, &t.Held, &t.Late, &t.Invited, &t.Came, &t.Actions, &t.Overdue); err != nil {
		return nil, fmt.Errorf("meetings: counting the meetings: %w", err)
	}
	h := &screensv1.PageHeader{Eyebrow: v.regions[0].Name, Title: "Meetings and Orientations", Description: "Plan once for one country or several, invite people, record who came and follow up."}
	if v.plans() {
		h.Actions = PlanActions(v.access)
	}
	out := &screensv1.GetPageResponse{Header: h}
	for _, x := range tabs {
		out.Tabs = append(out.Tabs, &screensv1.PageTab{Key: x[0], Label: x[1], Active: x[0] == tab})
	}
	out.Blocks = []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Filters{Filters: f}}, regional.Strip("",
		regional.MetricOf("Planned", regional.Count(t.Planned), regional.Plural(t.Late, "waits to be completed", "wait to be completed"), Root+"?tab=upcoming"),
		regional.MetricOf("Held", regional.Count(t.Held), "This fiscal year", Root+"?tab=held"),
		regional.MetricOf("People invited", regional.Count(t.Invited), "To meetings held", ""),
		regional.MetricOf("People who came", regional.Count(t.Came), regional.Percent(regional.ShareOf(t.Came, t.Invited))+" of those invited", ""),
		regional.MetricOf("Follow-ups open", regional.Count(t.Actions), regional.Plural(t.Overdue, "overdue", "overdue"), Root+"?tab=followups"))}
	if tab == "followups" {
		b, err := v.actions(v.seen()+` AND s.fy = $1 AND s.region_id::text = ANY($2) AND EXISTS (SELECT 1 FROM org_structure.online_session_country k WHERE k.session_id = s.id AND k.country_id::text = ANY($3))`, true, v.fy, v.regionIDs(), allowed)
		if err != nil {
			return nil, err
		}
		out.Blocks = append(out.Blocks, b)
		return out, nil
	}
	b, err := v.table(map[string]string{"upcoming": "Upcoming and waiting to be completed", "held": "Held", "cancelled": "Cancelled"}[tab], map[string]string{"upcoming": Planned, "held": Completed, "cancelled": Cancelled}[tab], kind, allowed)
	if err != nil {
		return nil, err
	}
	out.Blocks = append(out.Blocks, b)
	return out, nil
}

func (v *view) regionIDs() []string {
	out := []string{}
	for _, r := range v.regions {
		out = append(out, r.ID)
	}
	return out
}

// Brief is a meeting as a list shows it.
type Brief struct {
	ID, Title, Kind, Mode, Status, Course, Cohort, Owner string
	Starts                                               time.Time
	Minutes                                              int
	Sent, Started                                        *time.Time
	Item, Code                                           string
	Countries                                            []string
	Invited, Yes, Came, Schools, Open                    int
}

// Briefs lists meetings. where may use s (the meeting) and $1 the countries
// whose people are counted; its own arguments follow.
func Briefs(ctx context.Context, q querier, countries []string, where string, args ...any) ([]Brief, error) {
	rows, err := q.Query(ctx, `SELECT s.id::text, s.title, s.kind, s.mode, s.status, s.course_code, s.cohort_code, s.owner_name, s.starts_at, s.minutes, s.sent_at, s.started_at, COALESCE(i.display_name, ''), COALESCE(i.stable_code, ''),
 ARRAY(SELECT c.name FROM org_structure.online_session_country k JOIN country_registry.country c ON c.id = k.country_id WHERE k.session_id = s.id ORDER BY c.name)::text[],
 COALESCE(n.invited, 0) + COALESCE(o.invited, 0), COALESCE(n.yes, 0) + COALESCE(o.yes, 0), COALESCE(n.came, 0) + COALESCE(o.came, 0), COALESCE(n.schools, 0) + COALESCE(o.schools, 0), (SELECT count(*) FROM org_structure.meeting_action x WHERE x.session_id = s.id AND x.done_at IS NULL)::int
 FROM org_structure.online_session s LEFT JOIN activity_catalogue_item i ON i.id = s.catalogue_item_id
 LEFT JOIN LATERAL (SELECT count(*)::int AS invited, (count(*) FILTER (WHERE p.answer = 'yes'))::int AS yes, (count(*) FILTER (WHERE p.attendance IN ('present', 'partial')))::int AS came, count(DISTINCT p.school_id)::int AS schools
   FROM org_structure.meeting_person p WHERE p.session_id = s.id AND p.removed_at IS NULL AND p.country_id::text = ANY($1)) n ON true
 LEFT JOIN LATERAL (SELECT sum((k.counts->>'invited')::int)::int AS invited, sum((k.counts->>'yes')::int)::int AS yes, sum((k.counts->>'came')::int)::int AS came, sum((k.counts->>'schools')::int)::int AS schools
   FROM org_structure.online_session_country k WHERE k.session_id = s.id AND k.delivery <> 'here' AND k.country_id::text = ANY($1)) o ON true WHERE `+where, append([]any{countries}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("meetings: listing the meetings: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Brief])
	if err != nil {
		return nil, fmt.Errorf("meetings: listing the meetings: %w", err)
	}
	return out, nil
}

// State is a meeting's state in words and its colour.
func (b Brief) State(now time.Time) (string, string) {
	return state(b.Status, b.Started, b.Sent, b.Starts, now)
}

func state(status string, started, sent *time.Time, starts, now time.Time) (string, string) {
	switch {
	case status == Completed:
		return "Held", "success"
	case status == Cancelled:
		return "Cancelled", "neutral"
	case started != nil:
		return "In progress", "info"
	case starts.Before(now):
		return "To complete", "warning"
	case sent == nil:
		return "Not sent", "warning"
	}
	return "Invitations sent", "info"
}

func (v *view) table(title, status, kind string, allowed []string) (*screensv1.PageBlock, error) {
	order := "s.starts_at DESC, s.id"
	if status == Planned {
		order = "s.starts_at, s.id"
	}
	list, err := Briefs(v.ctx, v.s.DB, allowed, v.seen()+` AND s.fy = $2 AND ($3 = '' OR s.kind = $3) AND s.status = $4 AND s.region_id::text = ANY($5) AND EXISTS (SELECT 1 FROM org_structure.online_session_country k WHERE k.session_id = s.id AND k.country_id::text = ANY($1)) ORDER BY `+order, v.fy, kind, status, v.regionIDs())
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		text, tone := x.State(v.now)
		r := regional.RowOf(regional.Cell(x.Starts.In(homecountry.Zone()).Format("2 Jan 2006 15:04")), regional.Link(x.Title, Root+"/"+x.ID), regional.Cell(Kinds.Label(x.Kind)), regional.Cell(regional.OrNone(strings.Trim(x.Course+" "+x.Cohort, " "))), regional.Cell(strings.Join(x.Countries, ", ")),
			regional.Cell(regional.Count(x.Schools)), regional.Cell(people(x)), regional.Cell(Modes.Label(x.Mode)), regional.Badge(text, tone))
		rows = append(rows, r)
	}
	return regional.Paged(title, "Nothing here for this year and these filters.", []*screensv1.PageColumn{regional.Col("When (" + homecountry.ClockName() + ")"), regional.Col("Activity"), regional.Col("Kind"), regional.Col("Course"), regional.Col("Countries"), regional.Num("Schools"), regional.Num("Participants"), regional.Col("Mode"), regional.Col("Status")}, rows, v.query, "meetings_page"), nil
}

func people(x Brief) string {
	if x.Status == Completed {
		return regional.Of(x.Came, x.Invited)
	}
	return regional.Count(x.Invited)
}

// Actions is the follow-up tracker. where may use s (the meeting) and x (the
// follow-up).
func Actions(ctx context.Context, q querier, reader string, query url.Values, named bool, where string, args ...any) (*screensv1.PageBlock, error) {
	rows, err := q.Query(ctx, `SELECT x.id::text, s.id::text, s.title, s.owner_user_id, x.what, x.assigned_to, COALESCE(u.name, ''), COALESCE(c.name, ''), COALESCE(p.name, ''), x.due_on, x.done_at, x.done_note, x.due_on < current_date FROM org_structure.meeting_action x JOIN org_structure.online_session s ON s.id = x.session_id
 LEFT JOIN "user" u ON u.id = x.assigned_to LEFT JOIN country_registry.country c ON c.id = x.country_id LEFT JOIN org_structure.meeting_person p ON p.id = x.person_id WHERE `+where+` ORDER BY x.done_at IS NOT NULL, x.due_on, x.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("meetings: reading the follow-ups: %w", err)
	}
	var id, meeting, title, owner, what, to, name, in, about, note string
	var due time.Time
	var done *time.Time
	var late bool
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&id, &meeting, &title, &owner, &what, &to, &name, &in, &about, &due, &done, &note, &late}, func() error {
		state := regional.Badge("Open", "info")
		if done != nil {
			state = regional.Badge("Done", "success")
		} else if late {
			state = regional.Badge("Overdue", "danger")
		}
		cells := []*screensv1.PageCell{regional.Cell(what), regional.Cell(regional.OrNone(name)), regional.Cell(regional.OrNone(in)), regional.Cell(due.Format("2 Jan 2006")), state}
		if named {
			cells = append([]*screensv1.PageCell{regional.Link(title, Root+"/"+meeting)}, cells...)
		}
		r := regional.RowOf(cells...)
		if about != "" {
			r.Details = append(r.Details, &screensv1.PageFact{Label: "About", Value: about})
		}
		if note != "" {
			r.Details = append(r.Details, &screensv1.PageFact{Label: "What was done", Value: note})
		}
		if done == nil && (reader == to || reader == owner) {
			desk.Act(r, desk.Menu("Mark done", Root+"/actions/"+id+"/done"))
		}
		out = append(out, r)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("meetings: reading the follow-ups: %w", err)
	}
	head := []*screensv1.PageColumn{regional.Col("Action"), regional.Col("Assigned to"), regional.Col("Country"), regional.Col("Due"), regional.Col("Status")}
	if named {
		head = append([]*screensv1.PageColumn{regional.Col("Meeting")}, head...)
	}
	return regional.Paged("Follow-ups", "No follow-up is recorded.", head, out, query, "actions_page"), nil
}

func (v *view) actions(where string, named bool, args ...any) (*screensv1.PageBlock, error) {
	return Actions(v.ctx, v.s.DB, v.p.UserID, v.query, named, where, args...)
}

var answers = map[string][2]string{"": {"No answer", "neutral"}, "yes": {"Will attend", "success"}, "no": {"Cannot attend", "warning"}, "help": {"Needs help", "danger"}}
var attended = map[string][2]string{"": {"Not marked", "neutral"}, "present": {"Present", "success"}, "partial": {"Part of it", "warning"}, "absent": {"Absent", "danger"}}
var personKinds = desk.Choices{{"teacher", "Teacher"}, {"leader", "School leader"}, {"staff", "Staff"}, {"partner", "Training partner"}, {"facilitator", "Facilitator"}, {"guest", "Guest"}}
var outcomes = desk.Choices{{"done", "Orientation completed"}, {"again", "Needs another"}, {"access", "Access issue"}, {"support", "Needs technical support"}}
var sent = map[string][2]string{"waiting": {"Waiting to go", "info"}, "accepted": {"Sent", "info"}, "delivered": {"Delivered", "success"}, "failed": {"Failed", "danger"}, "dropped": {"Not sent", "neutral"}}

func (v *view) one(id string) (*screensv1.GetPageResponse, error) {
	list, err := read(v.ctx, v.s.DB, `s.id::text = $1 AND `+v.seen(), id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || v.host != nil && list[0].Origin == "" || !slices.ContainsFunc(v.regions, func(r orgstructure.Region) bool { return r.ID == list[0].Region }) {
		return nil, pagegate.ErrNotAvailable
	}
	m := list[0]
	in := []orgstructure.Country{}
	for _, c := range v.countries(m.Region) {
		if slices.Contains(m.Countries, c.ID) {
			in = append(in, c)
		}
	}
	if len(in) == 0 {
		return nil, pagegate.ErrNotAvailable
	}
	ids := orgstructure.IDs(in)
	runs := m.Owner == v.p.UserID && m.Origin == ""
	// Another country's meeting is this one's to look after, not to change.
	hosts := m.Origin != "" && v.s.Service.Joined && len(hosted(m, in)) > 0 && (v.host != nil || len(hostsAt(v.access, m)) > 0)
	base := Root + "/" + m.ID
	text, tone := state(m.Status, m.Started, m.Sent, m.Starts, v.now)
	h := &screensv1.PageHeader{Eyebrow: Kinds.Label(m.Kind), Title: m.Title, Description: m.ItemName, BackLabel: "Meetings and Orientations", BackHref: Root, Badges: []*screensv1.PageBadge{{Text: text, Tone: tone}}}
	begun := m.Started != nil || m.Starts.Before(v.now)
	if runs {
		h.Actions = m.controls(base, begun)
	} else if hosts {
		h.Actions = m.hosting(base, begun)
	}
	zones, err := Zones(v.ctx, v.s.DB, ids)
	if err != nil {
		return nil, err
	}
	out := &screensv1.GetPageResponse{Header: h}
	facts := &screensv1.PageFacts{}
	fact := func(label, value string) {
		if value != "" {
			facts.Facts = append(facts.Facts, &screensv1.PageFact{Label: label, Value: value})
		}
	}
	own, err := time.LoadLocation(m.Zone)
	if err != nil {
		own = homecountry.Zone()
	}
	fact("When", whenWords(m, own)+" ("+m.Zone+")")
	fact("Mode", Modes.Label(m.Mode))
	fact("Organizer", m.OwnerName)
	if m.Origin != "" {
		fact("Planned in", "Another country's copy of Edify ("+m.Origin+"), where it is changed")
	}
	fact("Facilitator", m.Facilitator)
	fact("Course and cohort", strings.Trim(m.Course+" "+m.Cohort, " "))
	fact("SSA intervention", m.Intervention)
	fact("Purpose", m.Purpose)
	fact("Description", m.Description)
	fact("Expected outcome", m.Expected)
	fact("Platform", m.Platform)
	if strings.HasPrefix(m.Link, "https://") {
		facts.Facts = append(facts.Facts, &screensv1.PageFact{Label: "Meeting link", Value: "Open the meeting", Href: m.Link})
	}
	fact("How to join", m.AccessNotes)
	fact("Venue", m.Venue)
	fact("Travel", m.TravelNotes)
	fact("Agenda", m.Agenda)
	fact("Materials", m.Materials)
	if m.Activity != "" && runs {
		facts.Facts = append(facts.Facts, &screensv1.PageFact{Label: "In your plan", Value: "Open the activity and its cost", Href: "/my-plan/activity/" + m.Activity})
	}
	if m.Status == Cancelled {
		fact("Why cancelled", m.Outcome)
	}
	out.Blocks = append(out.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Facts{Facts: facts}})
	n, err := counted(v.ctx, v.s.DB, m.ID, ids)
	if err != nil {
		return nil, err
	}
	strip := []*screensv1.PageMetric{regional.MetricOf("Invited", regional.Count(n.Invited), "", ""), regional.MetricOf("Will attend", regional.Count(n.Yes), regional.Count(n.No)+" cannot, "+regional.Count(n.Invited-n.Yes-n.No-n.Help)+" no answer", ""), regional.MetricOf("Need help", regional.Count(n.Help), "", "")}
	if begun || m.Status == Completed {
		strip = append(strip, regional.MetricOf("Came", regional.Count(n.Came()), regional.Percent(regional.ShareOf(n.Came(), n.Invited))+" of those invited", ""), regional.MetricOf("Not marked yet", regional.Count(n.Waiting), "", ""))
	}
	// A visit goes to a school, not to people invited one by one.
	schools, err := v.visited(m, in, v.host == nil && len(hostsAt(v.access, m)) == 0)
	if err != nil {
		return nil, err
	}
	if schools != nil {
		out.Blocks = append(out.Blocks, schools)
	}
	if schools == nil || n.Invited > 0 {
		out.Blocks = append(out.Blocks, regional.Strip("", strip...))
	}
	if m.Status == Completed {
		if b := v.record(m); b != nil {
			out.Blocks = append(out.Blocks, b)
		}
	}
	where, err := v.where(m, in, zones, runs)
	if err != nil {
		return nil, err
	}
	register, err := v.register(m, ids, runs || hosts, begun)
	if err != nil {
		return nil, err
	}
	if schools == nil || len(in) > 1 {
		out.Blocks = append(out.Blocks, where)
	}
	if schools == nil || n.Invited > 0 {
		out.Blocks = append(out.Blocks, register)
	}
	if (runs || hosts) && m.Status != Cancelled {
		out.Selection = &screensv1.PageSelection{Noun: "people selected"}
		add := func(label, path string) {
			out.Selection.Actions = append(out.Selection.Actions, &screensv1.PageSelectionAction{Label: label, Href: base + path, Param: "ids", Joined: true})
		}
		if begun {
			add("Present", "/attendance?state=present")
			add("Part of it", "/attendance?state=partial")
			add("Absent", "/attendance?state=absent")
		}
		if m.Status == Planned {
			add("Take off the list", "/remove")
		}
	}
	follow, err := v.actions(`s.id = $1::uuid AND (x.country_id IS NULL OR x.country_id::text = ANY($2))`, false, m.ID, ids)
	if err != nil {
		return nil, err
	}
	out.Blocks = append(out.Blocks, follow)
	if m.Series != "" {
		list, err := Briefs(v.ctx, v.s.DB, ids, `s.series_id::text = $2 ORDER BY s.series_place`, m.Series)
		if err != nil {
			return nil, err
		}
		rows := []*screensv1.PageRow{}
		for i, x := range list {
			text, tone := x.State(v.now)
			rows = append(rows, regional.RowOf(regional.Link(strconv.Itoa(i+1)+" of "+strconv.Itoa(len(list)), Root+"/"+x.ID), regional.Cell(x.Starts.In(homecountry.Zone()).Format("2 Jan 2006 15:04")), regional.Cell(people(x)), regional.Badge(text, tone)))
		}
		out.Blocks = append(out.Blocks, regional.Paged("The whole series", "", []*screensv1.PageColumn{regional.Col("Occurrence"), regional.Col("When (" + homecountry.ClockName() + ")"), regional.Num("Participants"), regional.Col("Status")}, rows, v.query, "series_page"))
	}
	return out, nil
}

// controls are what the organizer can do now.
func (m Meeting) controls(base string, begun bool) []*screensv1.PageAction {
	out := []*screensv1.PageAction{}
	switch {
	case m.Status == Completed:
		return []*screensv1.PageAction{desk.Button("Assign a follow-up", base+"/follow-up", true), desk.Button("Correct attendance", base+"/came", false), desk.Button("Invite those absent again", Root+"/plan?missed="+m.ID+"&kind="+m.Kind, false)}
	case m.Status == Cancelled:
		return nil
	case begun:
		out = append(out, desk.Button("Complete", base+"/complete", true), desk.Button("Mark everyone present", base+"/attendance?state=present", false), desk.Button("Add someone who came", base+"/came", false))
		if m.Started == nil {
			out = append(out, desk.Button("Start", base+"/start", false))
		}
	case m.Sent == nil:
		out = append(out, desk.Button("Send invitations", base+"/send", true), desk.Button("Add people", base+"/people", false), desk.Button("Start", base+"/start", false))
	default:
		out = append(out, desk.Button("Start", base+"/start", true), desk.Button("Add people", base+"/people", false), desk.Button("Send a reminder", base+"/remind", false))
	}
	out = append(out, desk.Button("Edit", base+"/edit", false))
	if m.Started == nil {
		out = append(out, desk.Button("Reschedule", base+"/move", false), desk.Button("Cancel meeting", base+"/cancel", false))
	}
	return append(out, desk.Button("Assign a follow-up", base+"/follow-up", false))
}

// hosting is what a country does with its own people at a meeting that
// another country's copy planned.
func (m Meeting) hosting(base string, begun bool) []*screensv1.PageAction {
	follow := desk.Button("Assign a follow-up", base+"/follow-up", false)
	switch {
	case m.Status == Cancelled:
		return nil
	case begun || m.Status == Completed:
		return []*screensv1.PageAction{desk.Button("Add someone who came", base+"/came", true), desk.Button("Mark everyone present", base+"/attendance?state=present", false), follow}
	}
	return []*screensv1.PageAction{desk.Button("Add people", base+"/people", true), follow}
}

// record is what the organizer wrote of a meeting held.
func (v *view) record(m Meeting) *screensv1.PageBlock {
	notes := map[string]string{}
	_ = json.Unmarshal(m.Notes, &notes)
	f := &screensv1.PageFacts{}
	zone, err := time.LoadLocation(m.Zone)
	if err != nil {
		zone = homecountry.Zone()
	}
	if m.HeldFrom != nil && m.HeldTo != nil {
		f.Facts = append(f.Facts, &screensv1.PageFact{Label: "Held", Value: m.HeldFrom.In(zone).Format("2 January 2006, 15:04") + " to " + m.HeldTo.In(zone).Format("15:04") + fmt.Sprintf(" (%d minutes)", int(m.HeldTo.Sub(*m.HeldFrom).Minutes()))})
	}
	if len(m.Covered) > 0 {
		words := []string{}
		for _, k := range m.Covered {
			words = append(words, Components.Label(k))
		}
		f.Facts = append(f.Facts, &screensv1.PageFact{Label: "Covered", Value: strings.Join(words, ", ")})
	}
	for _, k := range noted(m.Kind) {
		if notes[k[0]] != "" {
			f.Facts = append(f.Facts, &screensv1.PageFact{Label: k[1], Value: notes[k[0]]})
		}
	}
	if strings.HasPrefix(m.Recording, "https://") {
		f.Facts = append(f.Facts, &screensv1.PageFact{Label: "Recording", Value: "Open the recording", Href: m.Recording})
	}
	if m.EvidenceStored != "" {
		f.Facts = append(f.Facts, &screensv1.PageFact{Label: "Evidence", Value: m.EvidenceName, Href: Root + "/files/" + m.ID})
	}
	if len(f.Facts) == 0 {
		return nil
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "What happened", Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Fields{Fields: f}}}}}}
}

// where is the meeting country by country: its local time, whom it invites
// and how far it has reached.
func (v *view) where(m Meeting, in []orgstructure.Country, zones map[string]*time.Location, runs bool) (*screensv1.PageBlock, error) {
	type country struct {
		ID, Delivery, Problem                                                  string
		Share, Districts, Schools, Teachers, Leaders, Others, Total, Yes, Came int
	}
	rows, err := v.s.DB.Query(v.ctx, `SELECT k.country_id::text, k.delivery, k.problem, k.cost_share, `+either("districts", `count(DISTINCT NULLIF(p.district_id, ''))`)+`, `+either("schools", `count(DISTINCT p.school_id)`)+`, `+either("teachers", `count(*) FILTER (WHERE p.kind = 'teacher')`)+`, `+either("leaders", `count(*) FILTER (WHERE p.kind = 'leader')`)+`,
 `+either("others", `count(*) FILTER (WHERE p.kind NOT IN ('teacher', 'leader'))`)+`, `+either("invited", `count(p.id)`)+`, `+either("yes", `count(*) FILTER (WHERE p.answer = 'yes')`)+`, `+either("came", `count(*) FILTER (WHERE p.attendance IN ('present', 'partial'))`)+`
 FROM org_structure.online_session_country k LEFT JOIN org_structure.meeting_person p ON p.session_id = k.session_id AND p.country_id = k.country_id AND p.removed_at IS NULL WHERE k.session_id = $1::uuid AND k.country_id::text = ANY($2) GROUP BY k.session_id, k.country_id`, m.ID, orgstructure.IDs(in))
	if err != nil {
		return nil, fmt.Errorf("meetings: reading the countries: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[country])
	if err != nil {
		return nil, fmt.Errorf("meetings: reading the countries: %w", err)
	}
	out, sum := []*screensv1.PageRow{}, country{}
	reach := slices.ContainsFunc(list, func(c country) bool { return c.Delivery != "here" })
	for _, k := range in {
		i := slices.IndexFunc(list, func(c country) bool { return c.ID == k.ID })
		if i < 0 {
			continue
		}
		c := list[i]
		sum.Districts, sum.Schools, sum.Teachers, sum.Leaders, sum.Others, sum.Total, sum.Yes, sum.Came = sum.Districts+c.Districts, sum.Schools+c.Schools, sum.Teachers+c.Teachers, sum.Leaders+c.Leaders, sum.Others+c.Others, sum.Total+c.Total, sum.Yes+c.Yes, sum.Came+c.Came
		local := regional.None
		if z := zones[k.ID]; z != nil {
			local = m.Starts.In(z).Format("2 Jan 15:04")
		}
		r := regional.RowOf(regional.Cell(k.Name), regional.Cell(local), regional.Cell(regional.Count(c.Districts)), regional.Cell(regional.Count(c.Schools)), regional.Cell(regional.Count(c.Teachers)), regional.Cell(regional.Count(c.Leaders)), regional.Cell(regional.Count(c.Others)), regional.Cell(regional.Count(c.Total)), regional.Cell(regional.Count(c.Yes)), regional.Cell(regional.Count(c.Came)))
		if runs {
			r.Cells = append(r.Cells, regional.Cell(strconv.Itoa(c.Share)+"%"))
		}
		if reach {
			b := map[string]*screensv1.PageCell{"here": regional.Badge("Here", "neutral"), "waiting": regional.Badge("Waiting to reach it", "warning"), "sent": regional.Badge("Received", "success")}[c.Delivery]
			r.Cells = append(r.Cells, b)
			if c.Problem != "" {
				r.Details = append(r.Details, &screensv1.PageFact{Label: "Why it waits", Value: c.Problem})
			}
		}
		out = append(out, r)
	}
	if len(out) > 1 {
		r := regional.RowOf(&screensv1.PageCell{Text: "Total", Strong: true}, regional.Cell(""), regional.Cell(regional.Count(sum.Districts)), regional.Cell(regional.Count(sum.Schools)), regional.Cell(regional.Count(sum.Teachers)), regional.Cell(regional.Count(sum.Leaders)), regional.Cell(regional.Count(sum.Others)), regional.Cell(regional.Count(sum.Total)), regional.Cell(regional.Count(sum.Yes)), regional.Cell(regional.Count(sum.Came)))
		if runs {
			r.Cells = append(r.Cells, regional.Cell("100%"))
		}
		if reach {
			r.Cells = append(r.Cells, regional.Cell(""))
		}
		out = append(out, r)
	}
	head := []*screensv1.PageColumn{regional.Col("Country"), regional.Col("Local time"), regional.Num("Districts"), regional.Num("Schools"), regional.Num("Teachers"), regional.Num("School leaders"), regional.Num("Others"), regional.Num("Total"), regional.Num("Will attend"), regional.Num("Came")}
	if runs {
		head = append(head, regional.Num("Share of cost"))
	}
	if reach {
		head = append(head, regional.Col("Reached"))
	}
	b := regional.Table("By country", "", head, out)
	if runs && len(in) > 1 {
		b.GetTable().Footnote = "One meeting, counted once. Its cost is asked for once, in the organizer's budget; the share is each country's part of it."
	}
	return b, nil
}

// either is a count of this copy's people, with what another country's copy
// sent back: a guest or a facilitator may be invited from here.
func either(key, count string) string {
	return `(CASE WHEN max(k.delivery) = 'here' THEN ` + count + ` ELSE COALESCE((max(k.counts::text)::jsonb->>'` + key + `')::int, 0) + ` + count + ` END)::int`
}

func (v *view) register(m Meeting, countries []string, runs, begun bool) (*screensv1.PageBlock, error) {
	rows, err := v.s.DB.Query(v.ctx, `SELECT p.id::text, p.kind, COALESCE(p.teacher_id::text, ''), p.name, COALESCE(p.school_id, ''), p.school_name, c.name, COALESCE(d.name, ''), p.answer, p.answer_note, p.attendance, p.trouble, p.needs_support, p.outcome, p.required, p.added_late, p.email, p.phone, p.rating, p.comment, COALESCE(x.state, ''), COALESCE(x.problem, '')
 FROM org_structure.meeting_person p JOIN country_registry.country c ON c.id = p.country_id LEFT JOIN district d ON d.id = p.district_id
 LEFT JOIN LATERAL (SELECT y.state, y.problem FROM org_structure.meeting_message y WHERE y.person_id = p.id AND y.channel <> 'app' ORDER BY y.created_at DESC, y.id LIMIT 1) x ON true
 WHERE p.session_id = $1::uuid AND p.removed_at IS NULL AND p.country_id::text = ANY($2) AND ($3 = '' OR p.name ILIKE '%' || $3 || '%' OR p.school_name ILIKE '%' || $3 || '%') ORDER BY c.name, p.name, p.id`, m.ID, countries, strings.TrimSpace(v.query.Get("q")))
	if err != nil {
		return nil, fmt.Errorf("meetings: reading the people: %w", err)
	}
	var id, kind, teacher, name, school, schoolName, in, district, answer, note, came, trouble, outcome, email, phone, comment, message, problem string
	var support, required, late bool
	var rating *int
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&id, &kind, &teacher, &name, &school, &schoolName, &in, &district, &answer, &note, &came, &trouble, &support, &outcome, &required, &late, &email, &phone, &rating, &comment, &message, &problem}, func() error {
		who, at := &screensv1.PageCell{Text: name, Strong: true}, regional.Cell(regional.OrNone(schoolName))
		if teacher != "" && learns(v.access) {
			who = regional.Link(name, "/teacher-learning/teachers/"+teacher)
		}
		if school != "" {
			at = regional.Link(schoolName, "/schools/"+school)
		}
		r := regional.RowOf(who, regional.Cell(personKinds.Label(kind)), at, regional.Cell(in), regional.Cell(regional.OrNone(district)), regional.Badge(answers[answer][0], answers[answer][1]))
		if begun || m.Status == Completed {
			r.Cells = append(r.Cells, regional.Badge(attended[came][0], attended[came][1]))
		} else {
			state := regional.Cell(regional.None)
			if x, ok := sent[message]; ok {
				state = regional.Badge(x[0], x[1])
			} else if email == "" && phone == "" {
				state = regional.Badge("No address", "warning")
			}
			r.Cells = append(r.Cells, state)
		}
		detail := func(label, value string) {
			if value != "" {
				r.Details = append(r.Details, &screensv1.PageFact{Label: label, Value: value})
			}
		}
		if runs {
			detail("Reach them at", strings.Trim(email+", "+phone, ", "))
			if m.Status == Planned && !m.Over().Before(v.now) {
				desk.Act(r, desk.Menu("Share the invitation", Root+"/"+m.ID+"/share/"+id))
			}
			if m.Status != Cancelled && (begun || m.Status == Completed) {
				desk.Act(r, desk.Menu("Record", Root+"/"+m.ID+"/person/"+id))
			}
			if support && m.Status != Cancelled {
				desk.Act(r, desk.Menu("Arrange support", Root+"/"+m.ID+"/support/"+id))
			}
			if m.Status != Cancelled {
				r.PickId, r.PickLabel = id, "Select "+name
			}
		}
		detail("Said", note)
		detail("Message problem", problem)
		detail("Trouble", trouble)
		if support {
			detail("Support", "Needs individual support")
		}
		detail("Outcome", outcomes.Label(outcome))
		if required {
			detail("Role", "Must be there")
		}
		if late {
			detail("Added", "Came without an invitation")
		}
		if rating != nil {
			detail("Their rating", strconv.Itoa(*rating)+" of 5")
		}
		detail("Their comment", comment)
		out = append(out, r)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("meetings: reading the people: %w", err)
	}
	last := "Invitation"
	if begun || m.Status == Completed {
		last = "Attendance"
	}
	none := "Nobody is invited yet. Choose Add people."
	if v.query.Get("q") != "" {
		none = "Nobody here has that name or school."
	}
	b := regional.Paged("People", none, []*screensv1.PageColumn{regional.Col("Name"), regional.Col("Who"), regional.Col("School"), regional.Col("Country"), regional.Col("District"), regional.Col("Answer"), regional.Col(last)}, out, v.query, "people_page")
	if runs && m.Status == Planned && m.Sent != nil && !v.s.Service.Email {
		b.GetTable().Footnote = "No email provider is set up, so messages wait. Share each invitation with its link meanwhile."
	}
	return b, nil
}

// OpenToStaff are the follow-ups asked of a person, for their To-Do list.
type OpenToStaff struct {
	ID, What, Meeting, MeetingID string
	Due                          time.Time
}

// Waiting are a person's open follow-ups, and the organizer's meetings that
// wait to be completed.
func (s *Pages) Waiting(ctx context.Context, user string) (actions []OpenToStaff, late []OpenToStaff, err error) {
	read := func(sql string, args ...any) ([]OpenToStaff, error) {
		rows, err := s.DB.Query(ctx, sql, args...)
		if err != nil {
			return nil, fmt.Errorf("meetings: reading what waits: %w", err)
		}
		out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[OpenToStaff])
		if err != nil {
			return nil, fmt.Errorf("meetings: reading what waits: %w", err)
		}
		return out, nil
	}
	if actions, err = read(`SELECT x.id::text, x.what, s.title, s.id::text, x.due_on FROM org_structure.meeting_action x JOIN org_structure.online_session s ON s.id = x.session_id WHERE x.assigned_to = $1 AND x.done_at IS NULL ORDER BY x.due_on, x.id LIMIT 50`, user); err != nil {
		return nil, nil, err
	}
	late, err = read(`SELECT s.id::text, s.title, s.title, s.id::text, (s.starts_at AT TIME ZONE '`+homecountry.ZoneName+`')::date FROM org_structure.online_session s WHERE s.owner_user_id = $1 AND s.status = 'planned' AND s.origin = '' AND s.starts_at < $2 ORDER BY s.starts_at, s.id LIMIT 20`, user, s.Now())
	return actions, late, err
}
