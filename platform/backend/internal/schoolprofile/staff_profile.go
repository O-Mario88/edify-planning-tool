package schoolprofile

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	regionPrefix = "/regions/"
	staffPrefix  = "/staff/"
	userPrefix   = "/users/"

	programmeLead = "Program Lead"
)

// People is what a person's profile asks about people: whom a reader may
// open and who is on a Programme Lead's team. The pages that own those
// answers hand them in.
type People struct {
	// Reach is people_reach through scope_users: a condition on "user" u,
	// its arguments appended to args.
	Reach func(ctx context.Context, p auth.Principal, args []any) (string, []any, error)
	// Team is team_member_ids for a lead's People record.
	Team func(ctx context.Context, leadStaffID string) ([]string, error)
	// Supervision is what the line manager reads about their own officer.
	Supervision func(ctx context.Context, p auth.Principal, staffID, userID, name string) (*screensv1.PageBlock, []*screensv1.PageAction, error)
}

// WithPeople gives the staff profile its reach and its teams.
func (sp *ScopePages) WithPeople(people People) *ScopePages {
	sp.people = people
	return sp
}

// staffMember is the person a profile is about.
type staffMember struct {
	userID, staffID, name, email, phone string
	roles                               []string
	activeRole, status                  string
	department, country                 string
	districtID, districtName            string
}

// leads is whether they hold the Programme Lead role, whichever role their
// account works in today.
func (m staffMember) leads() bool {
	return m.activeRole == programmeLead || slices.Contains(m.roles, programmeLead)
}

func (m staffMember) ids() []string {
	if m.staffID == "" {
		return []string{m.userID}
	}
	return []string{m.userID, m.staffID}
}

// The lists a profile may be opened from (staff_views.PROFILE_BACK_LINKS):
// a made-up ?from= leads nowhere.
var profileBackLinks = [][2]string{
	{"/my-team", "My Team"}, {"/staff", "People Directory"}, {"/leave/tracker", "Leave Tracker"},
	{"/team-planning-oversight/", "Planning Oversight"}, {"/team-targets", "Team Targets"},
	{"/performance-reviews", "Performance Reviews"}, {"/team/coaching", "Coaching"},
}

func profileBack(p auth.Principal, from string) [2]string {
	if from != "" && !strings.HasPrefix(from, "//") {
		path, _, _ := strings.Cut(from, "?")
		for _, known := range profileBackLinks {
			if strings.TrimSuffix(path, "/") == strings.TrimSuffix(known[0], "/") {
				return known
			}
		}
	}
	if p.ActiveRole == programmeLead {
		return profileBackLinks[0]
	}
	return profileBackLinks[1]
}

// staffProfile draws /staff/<id> (staff_views.staff_profile_view), named by
// the account's or the People record's id: the person's own work first, then
// the shared profile sections over the schools they hold, or over the whole
// team's for a Programme Lead. A reader opens the people in their reach, and
// themself.
func (sp *ScopePages) staffProfile(ctx context.Context, p auth.Principal, prefix, rawID string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	id := strings.TrimSuffix(rawID, "/")
	if id == "" || strings.Contains(id, "/") {
		return nil, false, nil
	}
	own := p.UserID == id || (p.StaffProfileID != "" && p.StaffProfileID == id)
	if !own && !rules.Doors[p.ActiveRole].OpenStaff {
		return nil, true, pagegate.ErrNotAvailable
	}
	m, err := sp.member(ctx, id)
	if err != nil {
		return nil, true, err
	}
	if !own {
		if err := sp.mayRead(ctx, p, m); err != nil {
			return nil, true, err
		}
	}
	back := profileBack(p, strings.TrimSpace(query.Get("from")))
	role := m.activeRole
	if role == "" && len(m.roles) > 0 {
		role = m.roles[0]
	}
	header := &screensv1.PageHeader{Eyebrow: "People & Staff", BackLabel: "Back to " + back[1], BackHref: back[0],
		Title: orDash(m.name), Description: orDash(m.email),
		Badges: []*screensv1.PageBadge{{Text: orDash(role), Tone: "info"}, {Text: strings.ToUpper(m.status), Tone: "positive"}}}
	record := Record{Kind: "staff", Key: m.staffID, Name: m.name, Covers: "Own portfolio", Base: prefix + m.userID,
		Lead: [2]string{"profile", "Profile"}, Header: header, Schools: "s.account_owner_id = ANY($2)", Args: []any{m.ids()}}
	if m.staffID == "" {
		// Someone with no People record holds no schools: their page is
		// their work alone.
		answer := &screensv1.GetPageResponse{Header: header, WebPath: record.Base}
		return answer, true, sp.ownTab(ctx, p, m, query, answer)
	}
	if m.leads() {
		team := []string{m.staffID}
		if sp.people.Team != nil {
			officers, err := sp.people.Team(ctx, m.staffID)
			if err != nil {
				return nil, true, err
			}
			team = append(team, officers...)
		}
		record.Kind, record.Covers, record.Labels = "program_lead", "Entire team portfolio", map[string]string{"staff": "Team"}
		record.Schools = `s.account_owner_id IN (SELECT unnest($2::text[]) UNION
  SELECT user_id FROM staff_profile WHERE id = ANY($2) AND user_id IS NOT NULL)`
		record.Args = []any{team}
	}
	tab := sp.RecordTab(record, query)
	if tab != record.Lead[0] {
		return sp.RecordSection(ctx, p, record, query)
	}
	answer := &screensv1.GetPageResponse{Header: header, Tabs: sp.RecordTabs(record, tab), WebPath: record.Base}
	return answer, true, sp.ownTab(ctx, p, m, query, answer)
}

func (sp *ScopePages) member(ctx context.Context, id string) (staffMember, error) {
	var m staffMember
	err := sp.s.db.QueryRow(ctx, `
SELECT u.id, COALESCE(sp.id, ''), COALESCE(u.name, ''), COALESCE(u.email, ''), COALESCE(u.phone, ''),
       COALESCE(u.roles, ARRAY[]::text[]), COALESCE(u.active_role, ''), COALESCE(u.status, 'active'),
       COALESCE(sp.department, ''), COALESCE(sp.country, ''), COALESCE(sp.primary_district_id, ''), COALESCE(d.name, '')
FROM "user" u
LEFT JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL
LEFT JOIN district d ON d.id = sp.primary_district_id
WHERE (u.id = $1 OR sp.id = $1) AND u.deleted_at IS NULL
ORDER BY u.id = $1 DESC LIMIT 1`, id).Scan(&m.userID, &m.staffID, &m.name, &m.email, &m.phone, &m.roles, &m.activeRole, &m.status,
		&m.department, &m.country, &m.districtID, &m.districtName)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, ErrNotFound
	}
	if err != nil {
		return m, fmt.Errorf("schoolprofile: reading a staff member: %w", err)
	}
	return m, nil
}

// mayRead refuses a person outside the reader's reach. A Programme Lead who
// covers an absent lead also reads that lead's officers while the cover
// lasts.
func (sp *ScopePages) mayRead(ctx context.Context, p auth.Principal, m staffMember) error {
	if sp.people.Reach == nil {
		return nil
	}
	where, args, err := sp.people.Reach(ctx, p, []any{m.userID})
	if err != nil {
		return err
	}
	var inReach bool
	if err := sp.s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "user" u WHERE u.id = $1 AND `+where+`)`, args...).Scan(&inReach); err != nil {
		return fmt.Errorf("schoolprofile: reading who may open a staff profile: %w", err)
	}
	if !inReach && p.ActiveRole == programmeLead && sp.people.Team != nil && p.StaffProfileID != "" {
		team, err := sp.people.Team(ctx, p.StaffProfileID)
		if err != nil {
			return err
		}
		inReach = m.staffID != "" && slices.Contains(team, m.staffID)
	}
	if !inReach {
		return pagegate.ErrForbidden
	}
	return nil
}

// StaffOpenableOf is which of ids (account or People record) p may open a
// profile of, as staffProfile gates it.
func (sp *ScopePages) StaffOpenableOf(ctx context.Context, p auth.Principal, ids []string) (map[string]bool, error) {
	open := map[string]bool{}
	for _, id := range ids {
		if id == p.UserID || (p.StaffProfileID != "" && id == p.StaffProfileID) {
			open[id] = true
		}
	}
	if !rules.Doors[p.ActiveRole].OpenStaff {
		return open, nil
	}
	where, args := "true", []any{ids}
	if sp.people.Reach != nil {
		var err error
		if where, args, err = sp.people.Reach(ctx, p, args); err != nil {
			return nil, err
		}
	}
	team := []string{}
	if p.ActiveRole == programmeLead && sp.people.Team != nil && p.StaffProfileID != "" {
		var err error
		if team, err = sp.people.Team(ctx, p.StaffProfileID); err != nil {
			return nil, err
		}
	}
	args = append(args, team)
	rows, err := sp.s.db.Query(ctx, `SELECT u.id, COALESCE(sp.id, '') FROM "user" u
LEFT JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL
WHERE (u.id = ANY($1) OR sp.id = ANY($1)) AND u.deleted_at IS NULL
  AND ((`+where+`) OR sp.id = ANY($`+strconv.Itoa(len(args))+`))`, args...)
	if err != nil {
		return nil, fmt.Errorf("schoolprofile: reading whose staff profiles may be opened: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var user, staff string
		if err := rows.Scan(&user, &staff); err != nil {
			return nil, err
		}
		open[user] = true
		if staff != "" {
			open[staff] = true
		}
	}
	return open, rows.Err()
}

// ownTab is the page's first tab: who they are, the work they finished and
// the work they are late with this year, what their line manager follows,
// the SSA of the schools they hold themself, their activities, and the
// schools they have been to.
func (sp *ScopePages) ownTab(ctx context.Context, p auth.Principal, m staffMember, query url.Values, answer *screensv1.GetPageResponse) error {
	s := sp.s
	now := s.now()
	fy := schooldirectory.OperationalFY(now)
	answer.Blocks = append(answer.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Facts{Facts: &screensv1.PageFacts{Facts: []*screensv1.PageFact{
		{Label: "Phone", Value: orDash(m.phone)},
		{Label: "Roles", Value: orDash(strings.Join(m.roles, ", "))},
		{Label: "Primary District", Value: orDash(m.districtName),
			Href: hrefIf(m.districtID != "" && rules.Doors[p.ActiveRole].OpenDistrict, "/districts/"+m.districtID)},
		{Label: "Department", Value: orDash(m.department)},
		{Label: "Country", Value: orDash(m.country)},
	}}}})
	var done, late int
	if err := s.db.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE status = ANY($3)), count(*) FILTER (WHERE status = ANY($4) AND COALESCE(planned_date::date, (scheduled_date AT TIME ZONE 'Africa/Kampala')::date) < $5::date)
FROM activity WHERE deleted_at IS NULL AND fy = $2 AND responsible_staff_id = ANY($1)`,
		m.ids(), fy, rules.Engine.CompletedWorkStatuses, notFinishedInField, kampalaDay(now).Format("2006-01-02")).Scan(&done, &late); err != nil {
		return fmt.Errorf("schoolprofile: counting a staff member's work: %w", err)
	}
	overdue := &screensv1.PageMetric{Label: "Overdue activities", Value: intcomma(late), Note: "Needs recovery"}
	if late > 0 {
		overdue.Tone = "danger"
	}
	answer.Blocks = append(answer.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Strip{Strip: &screensv1.PageStrip{
		Title: "Activity headline", Subtitle: fyLabel(fy), Metrics: []*screensv1.PageMetric{overdue,
			{Label: "Completed activities", Value: intcomma(done), Note: "Approved this fiscal year"}}}}})
	if sp.people.Supervision != nil && p.ActiveRole == programmeLead && m.staffID != "" {
		panel, actions, err := sp.people.Supervision(ctx, p, m.staffID, m.userID, m.name)
		if err != nil {
			return err
		}
		if panel != nil {
			answer.Blocks, answer.Header.Actions = append(answer.Blocks, panel), actions
		}
	}
	if m.staffID != "" {
		scores, _, err := sp.RecordSection(ctx, p, Record{Kind: "staff", Key: m.staffID, Name: m.name, Covers: "Own portfolio",
			Base: answer.WebPath, Header: answer.Header, Schools: "s.account_owner_id = ANY($2)", Args: []any{m.ids()}},
			url.Values{"tab": {"ssa"}})
		if err != nil {
			return err
		}
		// The scope line and the filters stay with the SSA tab.
		for _, block := range scores.GetBlocks() {
			if t := block.GetTable(); t == nil || hasScores(t) {
				if block.GetScopeLine() == "" && block.GetFilters() == nil {
					answer.Blocks = append(answer.Blocks, block)
				}
			}
		}
	}
	// profile_activities.for_staff: their own work, and the partner work
	// they monitor.
	acts, bar, err := sp.Activities(ctx, p, func(args *[]any) string {
		*args = append(*args, m.ids())
		return fmt.Sprintf("(a.responsible_staff_id = ANY($%[1]d) OR a.monitored_by_staff_id = ANY($%[1]d))", len(*args))
	}, "staff_acts", "", query)
	if err != nil {
		return err
	}
	answer.Blocks, answer.Selection = append(answer.Blocks, acts), bar
	covered, err := s.schoolsCovered(ctx, m.ids())
	if err != nil {
		return err
	}
	if covered != nil {
		answer.Blocks = append(answer.Blocks, covered)
	}
	return nil
}

// hasScores is whether a table of scores holds one: a person whose schools
// have no confirmed SSA has nothing to show.
func hasScores(t *screensv1.PageTable) bool {
	for _, row := range t.Rows {
		for _, cell := range row.Cells[min(1, len(row.Cells)):min(3, len(row.Cells))] {
			if cell.Text != "—" {
				return true
			}
		}
	}
	return false
}

// notFinishedInField is staff_views._NOT_FINISHED_IN_FIELD.
var notFinishedInField = []string{"scheduled", "rescheduled", "in_progress", "completion_started"}

// schoolsCovered lists the first ten schools they completed a visit at; nil
// when there is none.
func (s *Service) schoolsCovered(ctx context.Context, ids []string) (*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, `
SELECT DISTINCT s.name, COALESCE(NULLIF(s.school_id, ''), s.id) FROM activity a JOIN school s ON s.id = a.school_id
WHERE a.deleted_at IS NULL AND a.responsible_staff_id = ANY($1) AND a.status = ANY($2)
  AND a.activity_type IN ('school_visit', 'follow_up_visit', 'coaching_visit')
ORDER BY 1, 2 LIMIT 10`, ids, rules.Engine.CompletedWorkStatuses)
	if err != nil {
		return nil, fmt.Errorf("schoolprofile: reading the schools a staff member covered: %w", err)
	}
	table := &screensv1.PageTable{Title: "Schools Covered", Columns: makeCols("School", "School ID")}
	var name, code string
	if _, err := pgx.ForEachRow(rows, []any{&name, &code}, func() error {
		table.Rows = append(table.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: name, Href: "/schools/" + url.PathEscape(code)}, {Text: code}}})
		return nil
	}); err != nil {
		return nil, fmt.Errorf("schoolprofile: reading a school covered: %w", err)
	}
	if len(table.Rows) == 0 {
		return nil, nil
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: table}}, nil
}
