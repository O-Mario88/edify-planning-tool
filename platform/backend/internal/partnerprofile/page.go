package partnerprofile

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

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminusers"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teams"
)

const (
	// pageSize is {% paginate %}'s own.
	pageSize = 50
	dayText  = "2 Jan 2006"

	permEdit = "partnerOrganisation.edit"
	roleCD   = "CountryDirector"
)

// partnerLogins are the roles a partner's own people sign in with.
var partnerLogins = []string{"PartnerAdmin", "PartnerFieldOfficer"}

var kampala = func() *time.Location {
	zone, err := time.LoadLocation(homecountry.ZoneName)
	if err != nil {
		panic("partnerprofile: " + err.Error())
	}
	return zone
}()

var address = regexp.MustCompile(`^/partners/([^/]+)(/.*)?$`)

// recordOf splits a partner's address into its id and what follows it.
// /partners/create is the directory's form, not a partner.
func recordOf(path string) (id, rest string, ok bool) {
	m := address.FindStringSubmatch(strings.TrimSuffix(path, "/"))
	if m == nil || m[1] == "create" {
		return "", "", false
	}
	return m[1], m[2], true
}

// Teams is an organisation's team and the changes to it
// (teams.PartnerService).
type Teams interface {
	Profile(ctx context.Context, p auth.Principal, partnerID string) (teams.PartnerTeam, error)
	AddMember(ctx context.Context, p auth.Principal, partnerID string, in teams.NewMember) (teams.Member, error)
	RemoveMember(ctx context.Context, p auth.Principal, partnerID, memberID string) error
	CreateLogin(ctx context.Context, p auth.Principal, partnerID, memberID, email, password string) (teams.LoginCreated, error)
	ResetPassword(ctx context.Context, p auth.Principal, partnerID, memberID, password string) error
	SetLoginActive(ctx context.Context, p auth.Principal, partnerID, memberID string, active bool) error
	SetSchools(ctx context.Context, p auth.Principal, partnerID, memberID string, schoolIDs []string) (teams.SchoolsSet, error)
}

// Service builds the page and makes its saves.
type Service struct {
	db       schooldirectory.Querier
	now      func() time.Time
	teams    Teams
	sections *schoolprofile.ScopePages
	saves    *saver
}

// NewService is the page over db and the teams service, with the shared
// profile sections.
func NewService(db schooldirectory.Querier, t Teams, now func() time.Time) *Service {
	return &Service{db: db, now: now, teams: t, sections: schoolprofile.NewScopePages(db, now)}
}

// WithClusterCards gives the page its Clusters tab.
func (s *Service) WithClusterCards(c schoolprofile.ClusterCards) *Service {
	s.sections.WithClusterCards(c)
	return s
}

func (s *Service) today() time.Time {
	l := s.now().In(kampala)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// opens is the page's door: a role with the page, who is not a Partner's
// team member without its lead.
func (s *Service) opens(ctx context.Context, p auth.Principal) (bool, error) {
	if !slices.Contains(rules.PageRoles, p.ActiveRole) {
		return false, nil
	}
	member, err := partnerassigned.IsTeamMember(ctx, s.db, p)
	return !member, err
}

// reader is what someone may do on an organisation's profile.
type reader struct {
	own        bool // the organisation's own login
	directory  bool // edits any organisation: Edify's side of the record
	status     bool // activates and deactivates it
	loginAdmin bool // gives it its login
	team       teams.PartnerTeam
}

func (r reader) edits() bool { return r.directory || r.own }

func (s *Service) reader(ctx context.Context, p auth.Principal, id string) (reader, error) {
	team, err := s.teams.Profile(ctx, p, id)
	if err != nil {
		return reader{}, err
	}
	own, err := partnerassigned.PartnerIDs(ctx, s.db, p)
	if err != nil {
		return reader{}, err
	}
	// Country staff run the directory of the country they work in, as they
	// manage its rosters.
	inCountry := team.Roster && !slices.Contains(partnerLogins, p.ActiveRole)
	return reader{
		own:        slices.Contains(own, id),
		directory:  inCountry && rbac.Grants(p.ActiveRole, permEdit),
		status:     inCountry && (p.ActiveRole == rbac.Admin || p.ActiveRole == roleCD),
		loginAdmin: adminusers.MayManagePartnerLogins(p), team: team,
	}, nil
}

// Build answers /partners/<id>; every other path is not a partner's page.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	id, rest, ok := recordOf(path)
	if !ok || rest != "" {
		return nil, false, nil
	}
	if open, err := s.opens(ctx, p); err != nil || !open {
		if err == nil {
			err = pagegate.ErrNotAvailable
		}
		return nil, true, err
	}
	if slices.Contains(partnerLogins, p.ActiveRole) {
		own, err := partnerassigned.PartnerIDs(ctx, s.db, p)
		if err != nil {
			return nil, true, err
		}
		if !slices.Contains(own, id) {
			return nil, true, pagegate.ErrForbidden
		}
	}
	pt, err := readPartner(ctx, s.db, id)
	switch {
	case errors.Is(err, errNoPartner):
		return nil, true, pagegate.ErrNotAvailable
	case err != nil:
		return nil, true, err
	}
	who, err := s.reader(ctx, p, id)
	if err != nil {
		return nil, true, err
	}
	record := schoolprofile.Record{Kind: "partner", Key: id, Name: pt.name, Covers: "Assigned portfolio",
		Schools: fmt.Sprintf("s.id IN (SELECT ph.school_id FROM partner_assignment ph WHERE ph.partner_id = $2 AND ph.status NOT IN ('%s'))",
			strings.Join(rules.Released, "', '")),
		Args: []any{id}, WorkColumn: "assigned_partner_id", Partner: id, Base: "/partners/" + id, Lead: [2]string{"profile", "Profile"}}
	record.Header = header(p, pt, who)
	tab := s.sections.RecordTab(record, query)
	if tab != record.Lead[0] {
		return s.sections.RecordSection(ctx, p, record, query)
	}
	answer := &screensv1.GetPageResponse{Header: record.Header, Tabs: s.sections.RecordTabs(record, tab), WebPath: record.Base}
	return answer, true, s.profileTab(ctx, p, pt, who, query, answer)
}

func or(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func drawer(key, label, href string) *screensv1.PageAction {
	return &screensv1.PageAction{Key: key, Label: label, Enabled: true, Href: href, Drawer: true}
}

func header(p auth.Principal, pt partner, who reader) *screensv1.PageHeader {
	description := pt.interventionLabel()
	if r := pt.regions(); len(r) > 0 {
		description += " · " + strings.Join(r, ", ")
	}
	state, tone := "Active", "success"
	if !pt.active {
		state, tone = "Inactive", "warning"
	}
	setupTone := map[string]string{"configured": "success", "not_required": "neutral"}[pt.setup]
	h := &screensv1.PageHeader{BackLabel: "Partners", BackHref: "/partners", Eyebrow: "Partner organisation", Title: pt.name, Description: description,
		Badges: []*screensv1.PageBadge{{Text: state, Tone: tone}, {Text: rules.SetupStatuses.label(pt.setup, pt.setup), Tone: or(setupTone, "warning")}}}
	base := "/partners/" + url.PathEscape(pt.id)
	if who.loginAdmin {
		if pt.loginID != "" {
			h.Actions = append(h.Actions,
				&screensv1.PageAction{Key: "login", Label: "Configure login", Enabled: true, Href: "/admin-panel/users/" + url.PathEscape(pt.loginID)},
				drawer("change_login", "Change login", base+"/user-setup"))
		} else {
			h.Actions = append(h.Actions, drawer("login", "Set up login", base+"/user-setup"))
		}
	}
	if who.edits() {
		h.Actions = append(h.Actions, drawer("edit", "Edit details", base+pathEdit))
	}
	if records(p) {
		h.Actions = append(h.Actions, drawer("record", "Record engagement", newEngagement(pt.id, "")))
	}
	if who.team.Roster {
		h.Actions = append(h.Actions, drawer("add_person", "Add person", base+pathAddMember))
	}
	if who.status {
		h.Actions = append(h.Actions, statusAction(pt, base+pathStatus))
	}
	return h
}

func statusAction(pt partner, href string) *screensv1.PageAction {
	if pt.active {
		return drawer("status", "Deactivate", href+"?active=0")
	}
	return drawer("status", "Activate", href+"?active=1")
}

func (s *Service) profileTab(ctx context.Context, p auth.Principal, pt partner, who reader, query url.Values, answer *screensv1.GetPageResponse) error {
	list, err := readWork(ctx, s.db, pt.id)
	if err != nil {
		return err
	}
	years, err := readProgress(ctx, s.db, pt.id)
	if err != nil {
		return err
	}
	visits, trainings, err := readGiven(ctx, s.db, pt.id)
	if err != nil {
		return err
	}
	schools, err := readSupported(ctx, s.db, list)
	if err != nil {
		return err
	}
	log, err := s.engagements(ctx, p, pt, query)
	if err != nil {
		return err
	}
	acts, bar, err := s.sections.Activities(ctx, p, func(args *[]any) string {
		*args = append(*args, pt.id)
		return fmt.Sprintf("(a.assigned_partner_id = $%[1]d OR a.facilitating_partner_id = $%[1]d)", len(*args))
	}, "partner_acts", "Visits, trainings, assessments and every other activity this organisation delivers or facilitates.", query)
	if err != nil {
		return err
	}
	names := []string{}
	for _, m := range who.team.Members {
		names = append(names, m.Name)
	}
	answer.Selection = bar
	answer.Blocks = append(answer.Blocks, log.asked...)
	answer.Blocks = append(answer.Blocks, organisation(pt, len(who.team.Members)), figures(count(list), years),
		visitTable(pt, visits, query), trainingTable(pt, trainings, query), supportedTable(schools, query), acts)
	answer.Blocks = append(answer.Blocks, log.blocks...)
	answer.Blocks = append(answer.Blocks, teamTable(p, pt, who.team, namedOnDeliveries(list, names), query))
	return nil
}

// ── The organisation's own record ──────────────────────────────────────────

func fields(list ...*screensv1.PageFact) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Fields{Fields: &screensv1.PageFacts{Facts: list}}}
}

func fact(label, value string) *screensv1.PageFact {
	return &screensv1.PageFact{Label: label, Value: value}
}

func panel(title string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Items: items}}}
}

func onDay(t time.Time) string { return t.In(kampala).Format(dayText) }

func organisation(pt partner, members int) *screensv1.PageBlock {
	const unknown = "Not specified"
	joined := func(list []string, sep, none string) string { return or(strings.Join(list, sep), none) }
	email := fact("Email", or(pt.email, unknown))
	if pt.email != "" {
		email.Href = "mailto:" + pt.email
	}
	expertise := pt.expertise
	if len(expertise) == 0 {
		expertise = pt.trainsOn
	}
	certified := "Not certified"
	switch {
	case pt.certified:
		certified = "Certified"
	case pt.certification != "":
		certified = words(pt.certification)
	}
	contract := unknown
	if pt.contract != "" {
		contract = words(pt.contract)
	}
	onboarded := onDay(pt.created)
	if pt.onboarded != nil {
		onboarded = onDay(*pt.onboarded)
		if pt.onboardedBy != "" {
			onboarded += " by " + pt.onboardedBy
		}
	}
	login := rules.SetupStatuses.label(pt.setup, pt.setup)
	if pt.loginID != "" {
		login = pt.loginName + " · " + pt.loginEmail
	}
	list := []*screensv1.PageFact{
		fact("Contact person", or(pt.contact, unknown)), fact("Phone", or(pt.phone, unknown)), email,
		fact("Partner role", rules.PartnerRoles.label(pt.role, pt.role)), fact("Regions", joined(pt.regions(), ", ", unknown)),
		fact("SSA interventions", joined(pt.interventionLabels(), ", ", pt.interventionLabel())),
		fact("Activities delivered", joined(pt.activities, " · ", "None recorded")), fact("Expertise", joined(expertise, ", ", unknown)),
		fact("Contract", contract), fact("Schools assigned", strconv.Itoa(pt.schools)),
		fact("Districts covered", joined(pt.districts, ", ", unknown)), fact("Certification", certified), fact("Onboarded", onboarded),
		fact("Team", fmt.Sprintf("%d staff and volunteer%s", members, plural(members, "", "s"))), fact("Login", login),
	}
	if pt.notes != "" {
		list = append(list, fact("Notes", pt.notes))
	}
	return panel("Organisation & Contact", fields(list...))
}

func figures(c counts, years []progress) *screensv1.PageBlock {
	list := []*screensv1.PageFact{fact("Total", strconv.Itoa(c.total)), fact("Completed", strconv.Itoa(c.completed)),
		fact("Assigned", strconv.Itoa(c.assigned)), fact("Incomplete", strconv.Itoa(c.incomplete))}
	for _, k := range c.kinds {
		list = append(list, fact(k.label, strconv.Itoa(k.n)))
	}
	items := []*screensv1.PagePanelItem{fields(list...)}
	if len(years) > 0 {
		list = nil
		for _, y := range years {
			value := "—"
			if y.average != nil {
				value = twoPlaces(*y.average) + "/10"
			}
			list = append(list, fact(fmt.Sprintf("FY%s · %d school%s", y.fy, y.schools, plural(y.schools, "", "s")), value))
		}
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Heading{Heading: "Annual SSA progress (assigned schools)"}}, fields(list...))
	}
	return panel("Activities", items...)
}

// ── Its lists ──────────────────────────────────────────────────────────────

func table(title, line, count, empty string, columns ...string) *screensv1.PageTable {
	t := &screensv1.PageTable{Title: title, Subtitle: line, Count: count, EmptyMessage: empty}
	for _, c := range columns {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: c})
	}
	return t
}

func tableBlock(t *screensv1.PageTable) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}
}

func cell(t string) *screensv1.PageCell { return &screensv1.PageCell{Text: or(t, "—")} }

func toned(t, tone string) *screensv1.PageCell { return &screensv1.PageCell{Text: t, Tone: tone} }

func link(t, href string) *screensv1.PageCell {
	return &screensv1.PageCell{Text: or(t, "—"), Href: href, Strong: true}
}

func schoolHref(code, id string) string { return "/schools/" + url.PathEscape(or(code, id)) }

func dated(t *time.Time) string {
	if t == nil {
		return "Not dated"
	}
	return t.Format(dayText)
}

func visitTable(pt partner, list []given, query url.Values) *screensv1.PageBlock {
	page := tablepager.Paginate(len(list), pageSize, query, "visit_schools_page")
	t := table("Schools assigned for visits", "Schools handed to "+pt.name+" for a visit, with the date, who visits and where each stands.",
		fmt.Sprintf("%d visit%s", len(list), plural(len(list), "", "s")),
		"No schools assigned for visits. A school appears here as soon as it is handed to this organisation for a visit.",
		"School ID", "School", "District", "Team Member", "Visit", "Assigned", "Visit date", "Visited by", "Edify officer", "Status")
	t.Pager = page.Pager
	for _, g := range list[page.Start:page.End] {
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{cell(g.code), link(g.school, schoolHref(g.code, g.schoolID)), cell(g.district),
			cell(g.member), cell(g.visit), cell(onDay(g.assigned)), cell(dated(g.date)), cell(g.by), cell(g.officer), toned(g.stage, g.tone)}})
	}
	return tableBlock(t)
}

func trainingTable(pt partner, list []given, query url.Values) *screensv1.PageBlock {
	page := tablepager.Paginate(len(list), pageSize, query, "partner_trainings_page")
	t := table("Trainings to facilitate", "Trainings "+pt.name+" delivers or facilitates, with the date, the facilitator and where each stands.",
		fmt.Sprintf("%d training%s", len(list), plural(len(list), "", "s")),
		"No trainings to facilitate. A training appears here when it is handed to this organisation, or when an officer names it as the facilitator.",
		"Training", "Kind", "School ID", "School / cluster", "District", "Date", "Facilitator", "Edify officer", "Status")
	t.Pager = page.Pager
	for _, g := range list[page.Start:page.End] {
		place := cell(g.place)
		place.Href = g.placeHref
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: g.training, Strong: true}, cell(g.kind), cell(g.code), place,
			cell(g.placeDistrict), cell(dated(g.date)), cell(g.by), cell(g.officer), toned(g.stage, g.tone)}})
	}
	return tableBlock(t)
}

func supportedTable(list []supported, query url.Values) *screensv1.PageBlock {
	page := tablepager.Paginate(len(list), pageSize, query, "supported_page")
	t := table("Schools supported", "Every school this organisation has visited or trained, and how each is performing on its latest confirmed SSA.", "",
		"No schools visited or trained yet. Schools appear here as soon as this organisation is given a visit or a training.",
		"School ID", "School", "District", "Visits", "Trainings", "Last activity", "Latest SSA", "SSA this FY")
	t.Pager = page.Pager
	for _, r := range list[page.Start:page.End] {
		last := "—"
		if r.last != nil {
			last = r.last.Format("02 Jan 2006")
		}
		score := cell("")
		if r.score != nil {
			score.Text = schoolprofile.FloatFormat(*r.score, 1) + "/10"
			if d, ok := r.delta(); ok {
				change := schoolprofile.FloatFormat(d, 1)
				switch {
				case d > 0:
					change, score.Tone = "+"+change, "success"
				case d < 0:
					score.Tone = "danger"
				}
				score.Text += " " + change
			}
		}
		status := rules.SSAStatuses.label(r.status, r.status)
		tone := map[string]string{"Done": "success", "Not Done": ""}
		state, known := tone[status]
		if !known {
			state = "info"
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{cell(r.code), link(r.name, schoolHref(r.code, r.id)), cell(r.district),
			cell(fmt.Sprintf("%d / %d", r.visitsDone, r.visits)), cell(fmt.Sprintf("%d / %d", r.trainDone, r.trainings)), cell(last), score,
			toned(status, state)}})
	}
	return tableBlock(t)
}

// ── Its people ─────────────────────────────────────────────────────────────

func loginWords(l *teams.MemberLogin) string {
	switch {
	case l == nil:
		return "No login"
	case l.IsActive:
		return l.Email + " · Active"
	case l.Status == "pending_invited":
		return l.Email + " · Invited"
	}
	return l.Email + " · Deactivated"
}

// MemberMenu is a person's Actions menu on the roster: their schools and
// login for whoever leads the team, and Remove.
func MemberMenu(p auth.Principal, partnerID string, leads bool, m teams.Member) []*screensv1.PageAction {
	base := "/partners/" + url.PathEscape(partnerID) + "/members/" + url.PathEscape(m.ID)
	out := []*screensv1.PageAction{}
	if leads {
		out = append(out, drawer("menu", "Assign schools", base+memberSchools))
		if m.Login == nil {
			out = append(out, drawer("menu", "Set up login", base+memberLogin))
		} else {
			out = append(out, drawer("menu", "Reset password", base+memberLogin))
			switch {
			case m.Login.UserID == p.UserID:
			case m.Login.IsActive:
				out = append(out, drawer("danger", "Deactivate login", base+memberDeactivate))
			default:
				out = append(out, drawer("menu", "Activate login", base+memberActivate))
			}
		}
	}
	return append(out, drawer("danger", "Remove", base+memberRemove))
}

func teamTable(p auth.Principal, pt partner, team teams.PartnerTeam, named []tally, query url.Values) *screensv1.PageBlock {
	page := tablepager.Paginate(len(team.Members)+len(named), pageSize, query, "roster_page")
	line := fmt.Sprintf("%d on the roster", len(team.Members))
	if len(named) > 0 {
		line += fmt.Sprintf(" · %d named on deliveries, not yet on it", len(named))
	}
	t := table("Staff and volunteers", line, "", "Nobody on the roster yet. Add the staff and volunteers who deliver for this organisation.",
		"Name", "Role", "Contact", "Login", "Schools")
	t.Pager = page.Pager
	add := "/partners/" + url.PathEscape(pt.id) + pathAddMember
	if team.Roster {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: "Actions"})
	}
	for i := page.Start; i < page.End; i++ {
		var cells []*screensv1.PageCell
		var actions []*screensv1.PageAction
		if i < len(team.Members) {
			m := team.Members[i]
			contact := cell(strings.TrimSpace(m.Phone + " " + m.Email))
			if m.Email != "" {
				contact.Href = "mailto:" + m.Email
			}
			name := m.Name
			if m.Title != "" {
				name += " · " + m.Title
			}
			tone := "neutral"
			if m.Role == "volunteer" {
				tone = "info"
			}
			cells = []*screensv1.PageCell{{Text: name, Strong: true}, {Text: rules.MemberRoles.label(m.Role, m.Role), Tone: tone, Badge: true}, contact,
				cell(loginWords(m.Login)), cell(strconv.Itoa(m.Schools))}
			actions = MemberMenu(p, pt.id, team.LeadsTeam, m)
		} else {
			x := named[i-len(team.Members)]
			cells = []*screensv1.PageCell{{Text: x.label, Strong: true},
				{Text: fmt.Sprintf("Named on %d deliver%s · not on the roster", x.n, plural(x.n, "y", "ies")), Tone: "warning", Badge: true},
				cell(""), cell(""), cell("")}
			actions = []*screensv1.PageAction{drawer("button", "Add", add+"?name="+url.QueryEscape(x.label))}
		}
		if team.Roster {
			cells = append(cells, &screensv1.PageCell{Actions: actions})
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: cells})
	}
	return tableBlock(t)
}
