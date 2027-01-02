package planningmonitor

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closedschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/stafflogs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/visitgate"
)

// The lists a count of the monitor opens (_monitor_context, _execution_context):
// the schools behind a gap and the activities behind a follow-up, narrowed to
// a Lead, a person and a school type.

// listPageSize is the pager's rows a page.
const listPageSize = 50

// SendPath asks the officer who holds a school to plan for it
// (planning_monitor_send_view).
const SendPath = "/planning-monitor/send"

// Pick is what the reader chose to see.
type Pick struct {
	Lead, Gap, Officer, SchoolType string // the Planning tab's
	List, Person                   string // the Execution tab's
	// Query is the page's own, which the lists' pagers carry.
	Query url.Values
}

// PickOf reads the choice off a query: a gap or a list that is none of the
// monitor's is no choice.
func PickOf(query url.Values) Pick {
	get := func(key string) string { return strings.TrimSpace(query.Get(key)) }
	p := Pick{Lead: get("program_lead"), Gap: get("gap"), Officer: get("officer"), SchoolType: get("school_type"),
		List: get("list"), Person: get("person"), Query: query}
	if strings.EqualFold(p.Lead, "all") {
		p.Lead = ""
	}
	if gapLabel(p.Gap) == "" {
		p.Gap = ""
	}
	if executionListLabel(p.List) == "" {
		p.List = ""
	}
	return p
}

// gapLabel is GAP_LABELS: a gap's words or a list's, "" for neither.
func gapLabel(key string) string {
	for _, l := range append(slices.Clip(rules.Gaps), rules.Lists...) {
		if l[0] == key {
			return l[1]
		}
	}
	return ""
}

// gapChoice is the Schools select's value: a gap it offers, or nothing for
// one of the lists behind a count.
func gapChoice(key string) string {
	if slices.ContainsFunc(rules.Gaps, func(g [2]string) bool { return g[0] == key }) {
		return key
	}
	return ""
}

func executionListLabel(key string) string {
	for _, l := range rules.Execution.Lists {
		if l[0] == key {
			return l[1]
		}
	}
	return ""
}

// Place is the page the monitors are drawn on: a page of their own, or
// Planning Oversight with its lens strip.
type Place struct {
	Base string
	// Tabs is that page's strip with the lens given open; nil draws the
	// Planning Monitor's own two.
	Tabs func(lens string) *screensv1.PageBlock
}

func (p Place) tabs(lens string) *screensv1.PageBlock {
	if p.Tabs != nil {
		return p.Tabs(lens)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: &screensv1.PageLinkTabs{Tabs: []*screensv1.PageLinkTab{
		{Label: "Planning", Href: p.Base + "?view=planning", Active: lens == "monitor"},
		{Label: "Execution & Completion", Href: p.Base + "?view=execution", Active: lens == "execution"},
	}}}}
}

// shownLeads is the chosen Lead's team, else every team.
func shownLeads(m *Monitor, lead string) []*Lead {
	for _, l := range m.Leads {
		if lead != "" && l.Key == lead {
			return []*Lead{l}
		}
	}
	return m.Leads
}

// gapSchools are the schools behind the choice (gap_schools).
func gapSchools(m *Monitor, pick Pick) []*School {
	officers := []*Officer{}
	for _, l := range shownLeads(m, pick.Lead) {
		for _, o := range l.Officers {
			if pick.Officer == "" || o.Key == pick.Officer {
				officers = append(officers, o)
			}
		}
	}
	return listSchools(officers, pick.Gap, pick.SchoolType)
}

// sender is a reader who may ask an officer about a listed gap: a Programme
// Lead their own officers, and the Admin, who supervises nobody.
type sender struct {
	may        bool
	supervised []string
}

func senderOf(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) (sender, error) {
	out := sender{may: p.ActiveRole == rules.ProgramLeadRole || p.ActiveRole == "Admin"}
	if p.ActiveRole != rules.ProgramLeadRole {
		return out, nil
	}
	scope, err := schooldirectory.ResolveScope(ctx, db, p, now)
	if err != nil {
		return out, err
	}
	own, err := partneroversight.BothIDSpaces(ctx, db, []string{p.UserID, p.StaffProfileID})
	if err != nil {
		return out, err
	}
	supervised, err := partneroversight.BothIDSpaces(ctx, db, scope.SupervisedStaffIDs)
	if err != nil {
		return out, err
	}
	out.supervised = slices.DeleteFunc(supervised, func(id string) bool { return slices.Contains(own, id) })
	return out, nil
}

// GapAction is MONITOR_GAP_ACTIONS: the ask sent for a gap, "" for a list
// nothing is sent from.
func GapAction(gap string) string { return rules.GapActions[gap] }

// GapConditionKey is _gap_condition_key.
func GapConditionKey(action, schoolID, fy string) string {
	return "planning_gap|" + action + "|school|" + schoolID + "|" + fy
}

func visitGap(gap string) bool { return gap == "no_visit" || gap == "no_both" }

// GapToSend is a listed school still open to an ask, read again before it is
// sent so a stale row asks about nothing.
type GapToSend struct {
	SchoolID, SchoolName      string
	Officer, OfficerName, Gap string
}

// GapFor reads the school's gap for the sender; the refusal says why no ask
// can be sent.
func GapFor(ctx context.Context, db schooldirectory.Querier, p auth.Principal, gap, schoolID, fy string, now time.Time) (GapToSend, string, error) {
	who, err := senderOf(ctx, db, p, now)
	if err != nil {
		return GapToSend{}, "", err
	}
	if !who.may {
		return GapToSend{}, "Sending from here belongs to the Programme Lead who supervises the officer. You can read this list but not send from it.", nil
	}
	if GapAction(gap) == "" || schoolID == "" {
		return GapToSend{}, "Choose a school from the list to send.", nil
	}
	notTheirs := "That school is not held by one of your officers, so there is nobody on your team to send it to."
	if p.ActiveRole != rules.ProgramLeadRole {
		return GapToSend{}, notTheirs, nil
	}
	m, err := Read(ctx, db, p, fy, now)
	if err != nil {
		return GapToSend{}, "", err
	}
	for _, s := range gapSchools(m, Pick{Gap: gap}) {
		if s.ID != schoolID {
			continue
		}
		switch {
		case !slices.Contains(who.supervised, s.OfficerID):
			return GapToSend{}, notTheirs, nil
		case visitGap(gap) && s.hasPartner():
			return GapToSend{}, "That school is with a partner, who sets the visit's date. Follow it on Partner Monitoring.", nil
		}
		return GapToSend{SchoolID: s.ID, SchoolName: s.Name, Officer: s.OfficerID, OfficerName: s.OfficerName, Gap: gapLabel(gap)}, "", nil
	}
	return GapToSend{}, "That school no longer has this gap, so there is nothing to send.", nil
}

// openAsks is the schools an ask about the gap is already open on.
func openAsks(ctx context.Context, db schooldirectory.Querier, action, fy string, schools []*School) (map[string]bool, error) {
	keys, of := []string{}, map[string]string{}
	for _, s := range schools {
		key := GapConditionKey(action, s.ID, fy)
		keys, of[key] = append(keys, key), s.ID
	}
	rows, err := db.Query(ctx, `SELECT condition_key FROM team_action WHERE condition_key = ANY($1) AND state = ANY($2)`,
		keys, rules.OpenActionStates)
	if err != nil {
		return nil, fmt.Errorf("planningmonitor: the open asks: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("planningmonitor: an open ask: %w", err)
		}
		out[of[key]] = true
	}
	return out, rows.Err()
}

// GapList is the table a count lands on (monitor_workspace.html's
// #monitor-list): the schools behind the chosen gap, a page at a time, with
// what the reader may do about each; nil with no gap chosen.
func GapList(ctx context.Context, db schooldirectory.Querier, p auth.Principal, m *Monitor, pick Pick, now time.Time) (*screensv1.PageBlock, error) {
	if pick.Gap == "" {
		return nil, nil
	}
	label := gapLabel(pick.Gap)
	if pick.SchoolType != "" {
		label += " · " + typeLabel(pick.SchoolType)
	}
	found := gapSchools(m, pick)
	page := tablepager.Paginate(len(found), listPageSize, pick.Query, "gap_page")
	shown := found[page.Start:page.End]
	t := &screensv1.PageTable{Title: label, Subtitle: intcomma(len(found)) + " school" + pluralS(len(found)), Pager: page.Pager}
	if len(shown) == 0 {
		t.EmptyMessage = "No school in scope matches: " + strings.ToLower(label) + "."
		return tableBlock(t), nil
	}
	who, err := senderOf(ctx, db, p, now)
	if err != nil {
		return nil, err
	}
	follow := who.may && gapChoice(pick.Gap) != ""
	sent := map[string]bool{}
	if follow && GapAction(pick.Gap) != "" {
		if sent, err = openAsks(ctx, db, GapAction(pick.Gap), m.FY, shown); err != nil {
			return nil, err
		}
	}
	menus, err := ownMenus(ctx, db, p, m.FY, shown, now)
	if err != nil {
		return nil, err
	}
	labels := []string{"School ID", "School", "Type", "Staff", "District", "Cluster", "Visit", "Training", "Project"}
	if follow {
		labels = append(labels, "Follow up")
	}
	for _, l := range append(labels, "Actions") {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: l})
	}
	for _, s := range shown {
		listed := s.listed(false)
		cells := listed.Cells()
		cells = slices.Insert(cells, 3, &screensv1.PageCell{Text: s.OfficerName})
		if follow {
			cell := &screensv1.PageCell{Text: "—"}
			first, _, _ := strings.Cut(s.OfficerName, " ")
			switch {
			case sent[s.ID]:
				cell = &screensv1.PageCell{Text: "Sent to " + first, Tone: "success"}
			case GapAction(pick.Gap) != "" && slices.Contains(who.supervised, s.OfficerID) && !(visitGap(pick.Gap) && s.hasPartner()):
				q := url.Values{"school_id": {s.ID}, "gap": {pick.Gap}, "fy": {m.FY}}
				cell = &screensv1.PageCell{Actions: []*screensv1.PageAction{{Key: "button", Label: "Send to " + first, Enabled: true,
					Href: SendPath + "?" + q.Encode(), Drawer: true}}}
			}
			cells = append(cells, cell)
		}
		menu := &screensv1.PageCell{Text: "—"}
		if m, ok := menus[s.ID]; ok && len(m) > 0 {
			menu = &screensv1.PageCell{Actions: m}
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: append(cells, menu)})
	}
	return tableBlock(t), nil
}

// listed is the school as a drill-down list's row reads it.
func (s *School) listed(canAssign bool) myplan.ListSchool {
	return myplan.ListSchool{
		ID: s.ID, Code: s.Code, Name: s.Name, Type: s.Type, District: s.District,
		Clustered: s.Clustered, ClusterID: s.ClusterID, ClusterName: s.ClusterName,
		StaffVisits: s.StaffVisits, HasPartner: s.hasPartner(), TrainingDone: s.TrainingDone,
		GroupTraining: s.GroupTraining, InSchoolTraining: s.InSchoolTraining, Meeting: s.Meeting,
		NeedsTraining: s.needsTraining(), InProject: s.InProject, CanAssign: canAssign,
	}
}

// ownMenus are the Actions menus of the reader's own schools on the page
// (list_actions.offer); a colleague's school offers nothing.
func ownMenus(ctx context.Context, db schooldirectory.Querier, p auth.Principal, fy string, schools []*School, now time.Time) (map[string][]*screensv1.PageAction, error) {
	gateRules, operational := schoolprofile.GateRules(), schooldirectory.OperationalFY(now)
	mine := []*School{}
	for _, s := range schools {
		if s.OfficerID != "" && (s.OfficerID == p.StaffProfileID || s.OfficerID == p.UserID) {
			mine = append(mine, s)
		}
	}
	if len(mine) == 0 {
		return nil, nil
	}
	gates, err := visitgate.OfMany(ctx, db, gateRules, gateSchools(mine), fy, operational)
	if err != nil {
		return nil, err
	}
	own := make([]myplan.ListSchool, len(mine))
	for i, s := range mine {
		own[i] = s.listed(gates[s.ID].CanAssignPartner)
	}
	return myplan.ListMenus(ctx, db, p, fy, own)
}

// Execution is the Execution & Completion tab read for a dashboard.
type Execution struct {
	fy      string
	monitor *executionMonitor
	pick    Pick
	list    *screensv1.PageBlock
}

// Execution reads the tab for the monitor's roster on what was picked.
func (m *Monitor) Execution(ctx context.Context, db schooldirectory.Querier, pick Pick, now time.Time) (*Execution, error) {
	t := now.In(nairobi)
	x, err := readExecution(ctx, db, m, m.FY, time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), false, pick)
	if err != nil {
		return nil, err
	}
	return &Execution{fy: m.FY, monitor: x, pick: pick, list: x.listBlock(pick)}, nil
}

// listBlock is the execution-list table: the activities behind the chosen
// follow-up; nil with none chosen.
func (x *executionMonitor) listBlock(pick Pick) *screensv1.PageBlock {
	if pick.List == "" {
		return nil
	}
	label := executionListLabel(pick.List)
	total := len(x.listed)
	noun := "activities"
	if total == 1 {
		noun = "activity"
	}
	page := tablepager.Paginate(total, listPageSize, pick.Query, "work_page")
	t := &screensv1.PageTable{Title: label, Subtitle: intcomma(total) + " " + noun, Pager: page.Pager}
	if total == 0 {
		t.EmptyMessage = "Nothing in scope matches: " + strings.ToLower(label) + "."
		return tableBlock(t)
	}
	for _, l := range []string{"School ID", "School / Cluster", "Activity", "Planned Date", "Completed Date", "Staff", "Salesforce ID", "Status"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: l})
	}
	day := func(d *time.Time) string {
		if d == nil {
			return "—"
		}
		return d.Format("2 Jan 2006")
	}
	for _, w := range x.listed[page.Start:page.End] {
		place := &screensv1.PageCell{Text: closedschools.PyCollapse(w.place())}
		if w.schoolID != "" {
			place.Href = "/schools/" + w.schoolID
		}
		code := w.schoolCode
		if code == "" {
			code = "—"
		}
		salesforce := &screensv1.PageCell{Text: "Not in SF", Tone: "warning"}
		if w.salesforce {
			salesforce = &screensv1.PageCell{Text: "In", Tone: "success"}
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: code}, place, {Text: stafflogs.StatusLabel(w.kind), Href: "/activities/" + w.id}, {Text: day(w.planned)},
			{Text: day(w.completed)}, {Text: w.person.name}, salesforce, {Text: stafflogs.StatusLabel(w.status)},
		}})
	}
	return tableBlock(t)
}
