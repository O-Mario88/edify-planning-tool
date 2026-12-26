package leaddesk

import (
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/actionsweep"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningoversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

const (
	urgentPath     = "/dashboard/pl-send-urgent-action"
	urgentPageSize = 50
	notUrgentRole  = "Program Lead or Impact Assessment only."
	notInScope     = "This school is not in your scope."
)

// urgentSchool is a school the Lead or Impact Assessment may delegate, with
// what it most urgently needs, read again now.
type urgentSchool struct {
	id, name, fy string
	issue        planningoversight.UrgentIssue
	owner        string
}

func readUrgent(c *desk.Call) (urgentSchool, error) {
	u := urgentSchool{id: strings.TrimSpace(c.Query.Get("school_id")), fy: year(c)}
	if !c.Is(rbac.ProgramLead, rbac.ImpactAssessment, rbac.Admin) {
		return u, desk.Refuse(notUrgentRole)
	}
	scope, within, err := span(c)
	if err != nil {
		return u, err
	}
	var kind *string
	found := false
	if c.Is(rbac.ProgramLead) {
		if within == nil {
			within = []string{}
		}
		found, err = c.One(`SELECT s.name, s.school_type FROM school s WHERE s.id = $1 AND s.deleted_at IS NULL
 AND EXISTS (SELECT 1 FROM staff_school_assignment a WHERE a.school_id = s.id AND a.staff_id = ANY($2))`, []any{u.id, within}, &u.name, &kind)
	} else {
		within = nil
		if slices.Contains(scope.SchoolIDs, u.id) {
			found, err = c.One(`SELECT name, school_type FROM school WHERE id = $1`, []any{u.id}, &u.name, &kind)
		}
	}
	if err != nil {
		return u, err
	}
	if !found {
		return u, desk.Refuse(notInScope)
	}
	oversight := planningoversight.NewService(c.Q, func() time.Time { return c.Now })
	issues, err := oversight.UrgentIssues(c, []planningoversight.UrgentSchool{{ID: u.id, Type: kind}}, u.fy)
	if err != nil {
		return u, err
	}
	issue, owed := issues[u.id]
	if !owed {
		if issue, err = oversight.Weakest(c, u.id); err != nil {
			return u, err
		}
	}
	u.issue = issue
	u.owner, err = actionsweep.SchoolOwner(c, c.Q, u.id, within)
	return u, err
}

func (s *Service) urgentDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	u, err := readUrgent(c)
	if err != nil {
		return nil, err
	}
	name, err := personName(c, u.owner)
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{desk.Facts("Needs", u.issue.Label)}
	if u.issue.Detail != "" {
		items = append(items, desk.Line(u.issue.Detail))
	}
	return desk.Form("Send to "+firstName(name), u.name, "Send to "+firstName(name), append(items, note("Note (optional)"))...), nil
}

func (s *Service) sendUrgent(c *desk.Call) (desk.Answer, error) {
	u, err := readUrgent(c)
	if err != nil {
		return desk.Answer{}, err
	}
	key := "school:" + u.id + "|issue:" + u.issue.Key + "|fy:" + u.fy
	if u.issue.Area != "" {
		key += "|area:" + u.issue.Area
	}
	sent, err := ask(c, actionsweep.Ask{IssueType: u.issue.Key, ConditionKey: key, Severity: u.issue.Severity, Detail: u.issue.Detail,
		SchoolID: u.id, FY: u.fy, Recipient: u.owner, Note: c.Values.Text("note")})
	if err != nil {
		return desk.Answer{}, err
	}
	return tracked(sent, "the school's owner"), nil
}

// operating are the states of a school in operation (active_schools).
var operating = []string{"active", "reopened"}

// needRank orders the urgent schools: what is owed first, then the weakest
// interventions.
var needRank = []string{"no_ssa", "no_visit_or_training", "no_training", "no_visit"}

// drawUrgent is the Lead's Urgent schools on the Programmes tab: their own
// to schedule, their officers' to send.
func (s *Service) drawUrgent(c *desk.Call, page *screensv1.GetPageResponse) error {
	if !c.Is(rbac.ProgramLead) || c.Query.Get("view") != "programmes" {
		return nil
	}
	scope, within, err := span(c)
	if err != nil {
		return err
	}
	type school struct {
		ID, Code, Name, District string
		Type                     *string
		Officer                  string
		Own                      bool
	}
	schools, err := desk.Rows[school](c, `SELECT s.id, COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(d.name, ''), s.school_type,
  COALESCE((SELECT u.name FROM staff_school_assignment a JOIN staff_profile sp ON sp.id = a.staff_id JOIN "user" u ON u.id = sp.user_id
     WHERE a.school_id = s.id AND a.staff_id = ANY($2) ORDER BY a.created_at LIMIT 1), ''), s.id = ANY($1)
FROM school s LEFT JOIN district d ON d.id = s.district_id
WHERE s.deleted_at IS NULL AND s.operational_status = ANY($3) AND (s.id = ANY($1)
   OR EXISTS (SELECT 1 FROM staff_school_assignment a WHERE a.school_id = s.id AND a.staff_id = ANY($2)))
ORDER BY s.name, s.id`, orEmpty(scope.OwnSchoolIDs), orEmpty(within), operating)
	if err != nil {
		return err
	}
	fy := year(c)
	oversight := planningoversight.NewService(c.Q, func() time.Time { return c.Now })
	asked := make([]planningoversight.UrgentSchool, len(schools))
	for i, x := range schools {
		asked[i] = planningoversight.UrgentSchool{ID: x.ID, Type: x.Type}
	}
	issues, err := oversight.UrgentIssues(c, asked, fy)
	if err != nil {
		return err
	}
	rank := func(x school) int {
		if i := slices.Index(needRank, issues[x.ID].Key); i >= 0 {
			return i
		}
		return len(needRank)
	}
	slices.SortStableFunc(schools, func(a, b school) int { return rank(a) - rank(b) })
	cut := tablepager.Paginate(len(schools), urgentPageSize, c.Query, "urgent_page")
	t := &screensv1.PageTable{Title: "Schools Needing Urgent Attention", Subtitle: "Your schools and your officers' schools, most urgent first. Schedule your own; send an officer's to them.",
		EmptyMessage: "No school in your team needs you now."}
	for _, l := range []string{"School ID", "School", "Needs", "Held by", "Action"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: l})
	}
	var keys []string
	shown := schools[cut.Start:cut.End]
	key := func(x school) string {
		k := "school:" + x.ID + "|issue:" + issues[x.ID].Key + "|fy:" + fy
		if a := issues[x.ID].Area; a != "" {
			k += "|area:" + a
		}
		return k
	}
	for _, x := range shown {
		if _, owed := issues[x.ID]; !owed {
			if issues[x.ID], err = oversight.Weakest(c, x.ID); err != nil {
				return err
			}
		}
		keys = append(keys, key(x))
	}
	open, err := actionsweep.OpenActions(c, c.Q, keys)
	if err != nil {
		return err
	}
	for _, x := range shown {
		issue := issues[x.ID]
		// The Lead's own school: do it, or hand it to a partner.
		holder, action := "You", desk.Button("Schedule", "/planning/schedule-modal?school_id="+url.QueryEscape(x.ID), true)
		others := []*screensv1.PageAction{desk.Button("Assign", "/planning/assign-partner-modal?school_id="+url.QueryEscape(x.ID), true)}
		if !x.Own {
			holder, others = x.Officer, nil
			action = desk.Button("Send to "+firstName(x.Officer), urgentPath+"?"+url.Values{"school_id": {x.ID}, "fy": {fy}}.Encode(), true)
			if id := open[key(x)]; id != "" {
				action = &screensv1.PageAction{Key: "button", Label: "View Action", Enabled: true, Href: "/actions/sent"}
			}
		}
		row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: x.Code}, {Text: x.Name + " · " + x.District, Href: "/schools/" + x.Code},
			{Text: issue.Label, Badge: true, Tone: tone(issue.Severity)}, {Text: holder}, {}}}
		row.Cells[len(row.Cells)-1].Actions = append([]*screensv1.PageAction{action}, others...)
		t.Rows = append(t.Rows, row)
	}
	page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}})
	if panel := tablepager.Panel(len(schools), urgentPageSize, c.Query, "urgent_page"); panel != nil {
		page.Blocks = append(page.Blocks, panel)
	}
	return nil
}

func tone(severity string) string {
	switch severity {
	case "critical":
		return "danger"
	case "high", "warning":
		return "warning"
	}
	return "neutral"
}

func orEmpty(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}
