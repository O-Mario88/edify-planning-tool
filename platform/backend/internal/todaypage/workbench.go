package todaypage

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssaverify"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todos"
)

// The drawers a row's decisions, a snooze and the prepared week open
// (internal/todaydesk answers them).
const (
	DecidePath   = Path + "/decide"
	SnoozePath   = Path + "/snooze"
	SnoozedPath  = Path + "/snoozed"
	WeekPath     = Path + "/week"
	leadRole     = "Program Lead"
	debriefPath  = "/debriefs/submit"
	unlocated    = "Unlocated"
	nothingWaits = "Nothing waits on you right now."
	deskLine     = "The decisions waiting on you: confirm, return or approve them here, or snooze what can wait."
	weekLine     = "The platform prepares a draft, SSA-outstanding schools first in route-coherent days; nothing is created until you accept it."
)

// Operation is one decision a row offers, with what its short form asks for.
type Operation struct {
	Kind, Record string
	operation
}

// OperationOf is the decision a To-Do's id and an operation's key name;
// known is false when the item is decided on its own page.
func OperationOf(todoID, key string) (op *Operation, known bool) {
	a, record := adapterFor(todos.Row{ID: todoID, ActionURL: "/ia/partner-evidence/"})
	if a == nil {
		return nil, false
	}
	for _, o := range a.Operations {
		if o.Drawer == "" {
			known = true
			if o.Key == key {
				return &Operation{Kind: a.Kind, Record: record, operation: o}, true
			}
		}
	}
	return nil, known
}

// SnoozeChoices are the snooze menu's choices, value and label.
func SnoozeChoices() [][2]string { return rules.SnoozeChoices }

// Row is one of the reader's To-Dos by id; nil when the queue does not hold it.
func (s *Service) Row(ctx context.Context, p auth.Principal, id string) (*todos.Row, error) {
	if next, err := s.nextSSA(ctx, p); err != nil {
		return nil, err
	} else if next != nil && next.ID == id {
		return next, nil
	}
	q, _, err := s.todos.HomeQueue(ctx, p)
	if err != nil {
		return nil, err
	}
	for i := range q.Rows {
		if q.Rows[i].ID == id {
			return &q.Rows[i], nil
		}
	}
	return nil, nil
}

func dayIn(now time.Time) time.Time {
	t := now.In(zone)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// handoff is todo_service.is_leadership_handoff.
func handoff(r todos.Row) bool {
	starts := func(list []string) bool {
		return slices.ContainsFunc(list, func(prefix string) bool { return strings.HasPrefix(r.ID, prefix) })
	}
	return slices.Contains(rules.HandoffCategories, r.Category) || starts(rules.HandoffPrefixes) || !starts(rules.ChorePrefixes)
}

// nextSSA is today_actions.next_ssa_row.
func (s *Service) nextSSA(ctx context.Context, p auth.Principal) (*todos.Row, error) {
	if !rules.Roles[p.ActiveRole].VerifiesSSA {
		return nil, nil
	}
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, s.now())
	if err != nil {
		return nil, err
	}
	next, err := ssaverify.NextFor(ctx, s.db, p, scope)
	if err != nil || next == nil {
		return nil, err
	}
	about := next.School
	if next.On != nil {
		about += " · assessed " + next.On.Format("2 Jan 2006")
	}
	if next.Average != nil && *next.Average != 0 {
		about += fmt.Sprintf(" · average %.1f", *next.Average)
	}
	for _, score := range next.Scores {
		about += fmt.Sprintf(" · %s %.1f", titled(score.Intervention), score.Value)
	}
	due := "Last one"
	if next.Waiting > 1 {
		due = strconv.Itoa(next.Waiting) + " waiting"
	}
	return &todos.Row{ID: "ssa-next-" + next.ID, Actionable: true, Described: true, Title: "Verify SSA", Description: about,
		Category: "SSA Verification", Priority: "high", StatusKey: "waiting_me", StatusLabel: "Waiting on Me", StatusTone: "info",
		DueLabel: due, DueTone: "neutral", Linked: next.School, ActionLabel: "Open queue", ActionURL: "/ssa/verification/"}, nil
}

// titled is a stored key as words: "learning_environment" as
// "Learning Environment".
func titled(key string) string {
	words := strings.Fields(strings.ReplaceAll(key, "_", " "))
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// amounts is today_actions._amounts: UGX on the money rows.
func (s *Service) amounts(ctx context.Context, rows []todos.Row) (map[string]int64, error) {
	weekly, monthly := []string{}, []string{}
	for _, row := range rows {
		switch a, record := adapterFor(row); {
		case a == nil:
		case a.Kind == "monthly_receipt":
			monthly = append(monthly, record)
		case moneyKinds[a.Kind]:
			weekly = append(weekly, record)
		}
	}
	out := map[string]int64{}
	if len(weekly)+len(monthly) == 0 {
		return out, nil
	}
	found, err := s.db.Query(ctx, `SELECT id, COALESCE(NULLIF(disbursed_amount, 0), total_amount, 0)::bigint FROM weekly_fund_request WHERE id = ANY($1)
UNION ALL SELECT id, COALESCE(total_amount, 0)::bigint FROM fund_request WHERE id = ANY($2)`, weekly, monthly)
	if err != nil {
		return nil, fmt.Errorf("todaypage: reading the amounts: %w", err)
	}
	var id string
	var amount int64
	_, err = pgx.ForEachRow(found, []any{&id, &amount}, func() error {
		out[id] = amount
		return nil
	})
	return out, err
}

// drawn is one row of a workbench table, with every decision it carries.
func drawn(row todos.Row, amount int64) *screensv1.PageRow {
	cells := cellsOf(row)
	if amount > 0 {
		cells[0].Text = strings.Replace(cells[0].Text, row.Title, row.Title+" · "+homecountry.Currency+" "+thousands(amount), 1)
	}
	last := cells[len(cells)-1]
	last.Text = ""
	actions := []*screensv1.PageAction{}
	id := url.PathEscape(row.ID)
	if a, _ := adapterFor(row); a != nil {
		for _, op := range a.Operations {
			if op.Drawer == "" {
				actions = append(actions, menuItem(op.Label, DecidePath+"/"+id+"/"+op.Key, true))
			}
		}
	}
	actions = append(actions, last.Actions...)
	for _, choice := range rules.SnoozeChoices {
		actions = append(actions, menuItem("Snooze "+strings.ToLower(choice[1]), SnoozePath+"/"+id+"/"+choice[0], true))
	}
	last.Actions = actions
	return &screensv1.PageRow{Cells: cells}
}

func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func waitingTable(title string) *screensv1.PageTable {
	return &screensv1.PageTable{Title: title, Columns: []*screensv1.PageColumn{{Label: "Item"}, {Label: "Kind"}, {Label: "Status"},
		{Label: "Due"}, {Label: "Actions", Numeric: true}}}
}

// listed is limit_entries: the rows of the first entries, identical To-Dos
// counting once and showing GROUP_PREVIEW of theirs, and how many more each
// cut group holds, by the row it follows.
func listed(rows []todos.Row, most int) (out []todos.Row, more map[int]int) {
	key := func(r todos.Row) [3]string { return [3]string{r.Title, r.Category, r.Priority} }
	held := map[[3]string][]todos.Row{}
	order := [][3]string{}
	for _, r := range rows {
		k := key(r)
		if held[k] == nil || len(held[k]) == 0 {
			order = append(order, k)
		}
		held[k] = append(held[k], r)
	}
	small := func(k [3]string) bool { return len(held[k]) < rules.GroupMin }
	more, seen := map[int]int{}, map[[3]string]bool{}
	for _, r := range rows {
		k := key(r)
		if len(out) >= most {
			break
		}
		if small(k) {
			out = append(out, r)
			continue
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		take := min(rules.GroupPreview, most-len(out))
		out = append(out, held[k][:take]...)
		if left := len(held[k]) - take; left > 0 {
			more[len(out)-1] = left
		}
	}
	return out, more
}

func block(kind any) *screensv1.PageBlock {
	switch k := kind.(type) {
	case *screensv1.PageTable:
		return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: k}}
	case *screensv1.PagePanel:
		return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: k}}
	}
	return nil
}

func words(text string, links ...*screensv1.PageLink) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: text}, TextLinks: links}
}

func linked(links ...*screensv1.PageLink) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: links}}}
}

func opens(text, href string) *screensv1.PageLink {
	return &screensv1.PageLink{Text: text, Href: href, Drawer: true}
}

// Workbench is partials/today/workbench.html with the forms Go saves: what
// waits on the reader with its decisions, their own day, the prepared week
// and the day's debrief. It is drawn where the reader's Today lives.
func (s *Service) Workbench(ctx context.Context, p auth.Principal) ([]*screensv1.PageBlock, error) {
	role := rules.Roles[p.ActiveRole]
	day := dayIn(s.now())
	q, _, err := s.todos.HomeQueue(ctx, p)
	if err != nil {
		return nil, err
	}
	snoozed, err := s.snoozed(ctx, p.UserID, day)
	if err != nil {
		return nil, err
	}
	var cleared int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM command_center_today_action
WHERE user_id = $1 AND (created_at AT TIME ZONE '`+homecountry.ZoneName+`')::date = $2::date`, p.UserID, day).Scan(&cleared); err != nil {
		return nil, fmt.Errorf("todaypage: counting what was cleared today: %w", err)
	}
	var waiting, exceptions []todos.Row
	for _, row := range q.Rows {
		switch {
		case snoozed[row.ID]:
		case (row.Priority == "critical" || row.StatusKey == "blocked") && len(exceptions) < rules.ExceptionLimit:
			exceptions = append(exceptions, row)
		case row.Actionable:
			waiting = append(waiting, row)
		}
	}
	if p.ActiveRole == leadRole {
		slices.SortStableFunc(waiting, func(a, b todos.Row) int {
			switch x, y := handoff(a), handoff(b); {
			case x && !y:
				return -1
			case y && !x:
				return 1
			}
			return 0
		})
	}
	next, err := s.nextSSA(ctx, p)
	if err != nil {
		return nil, err
	}
	if next != nil && !snoozed[next.ID] {
		waiting = append([]todos.Row{*next}, waiting...)
	}
	shown, more := listed(waiting, rules.WaitingLimit)
	amounts, err := s.amounts(ctx, append(slices.Clone(shown), exceptions...))
	if err != nil {
		return nil, err
	}
	draw := func(t *screensv1.PageTable, rows []todos.Row, more map[int]int) *screensv1.PageTable {
		for i, row := range rows {
			_, record := adapterFor(row)
			t.Rows = append(t.Rows, drawn(row, amounts[record]))
			if left := more[i]; left > 0 {
				t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: strconv.Itoa(left) + " more in To-Do", Href: "/todos"},
					{Text: row.Category}, {}, {}, {}}})
			}
		}
		return t
	}
	tally := &screensv1.PagePanel{Title: "Today", Subtitle: day.Format("Monday, 02 January 2006"),
		Items: []*screensv1.PagePanelItem{words("Cleared from Today: " + strconv.Itoa(cleared))}}
	if role.Desk {
		tally.Items = append([]*screensv1.PagePanelItem{words(deskLine)}, tally.Items...)
	}
	if len(snoozed) > 0 {
		tally.Items = append(tally.Items, linked(opens(strconv.Itoa(len(snoozed))+" snoozed", SnoozedPath)))
	}
	table := draw(waitingTable("Waiting on you"), shown, more)
	table.EmptyMessage = nothingWaits
	if q.Total > 0 {
		table.HeaderLink = &screensv1.PageLink{Text: "View all " + strconv.Itoa(q.Total) + " in To-Do", Href: "/todos"}
	}
	lists := []*screensv1.PageBlock{block(table)}
	if len(exceptions) > 0 {
		lists = append(lists, block(draw(waitingTable("Exceptions requiring attention"), exceptions, nil)))
	}
	out := []*screensv1.PageBlock{block(tally)}
	if role.Desk {
		return append(out, lists...), nil
	}
	own, err := s.ownDay(ctx, p, day)
	if err != nil {
		return nil, err
	}
	if p.ActiveRole == leadRole {
		return append(append(out, lists...), own...), nil
	}
	// The field worker's own day comes before what waits on them.
	at := len(own) - closing(own)
	out = append(out, own[:at]...)
	out = append(out, lists...)
	return append(out, own[at:]...), nil
}

// closing counts the day's last panels: the prepared week and the debrief.
func closing(blocks []*screensv1.PageBlock) int {
	n := 0
	for _, b := range blocks {
		if t := b.GetPanel().GetTitle(); t == weekTitle || t == debriefTitle {
			n++
		}
		if b.GetTable().GetTitle() == draftTitle {
			n++
		}
	}
	return n
}

const (
	weekTitle    = "Your proposed week"
	draftTitle   = "The draft week"
	debriefTitle = "Day completion"
)

// visit is one of the reader's activities on the day.
type visit struct {
	ID, Name, Status, School, SchoolID, Area, District string
	Participants                                       int
	Kind                                               string
}

// notStarted are the statuses of work still to begin.
var notStarted = []string{"planned", "scheduled", "rescheduled", "partner_scheduled", "assigned_to_partner"}

// ownDay is the reader's route (my_plan.day_package), their proposed week
// (autopilot.live_proposal_for) and the day's debrief.
func (s *Service) ownDay(ctx context.Context, p auth.Principal, day time.Time) ([]*screensv1.PageBlock, error) {
	found, err := s.db.Query(ctx, `SELECT a.id, COALESCE(a.activity_name_snapshot, ''), a.status, COALESCE(s.name, ''), COALESCE(s.id, ''),
  COALESCE(sc.name, ''), COALESCE(d.name, ''), COALESCE(a.expected_participants, 0), a.activity_type
FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN sub_county sc ON sc.id = s.sub_county_id LEFT JOIN district d ON d.id = s.district_id
WHERE a.deleted_at IS NULL AND a.responsible_staff_id = ANY($1) AND a.delivery_type <> 'partner'
  AND a.status <> ALL('{closed,cancelled,rejected,awaiting_owner_approval,deferred,not_planned}')
  AND COALESCE(a.planned_date, (a.scheduled_date AT TIME ZONE '`+homecountry.ZoneName+`')::date) = $2::date
ORDER BY COALESCE(sc.name, '`+unlocated+`'), a.scheduled_date, a.id`, []string{p.UserID, p.StaffProfileID}, day)
	if err != nil {
		return nil, fmt.Errorf("todaypage: reading the day: %w", err)
	}
	visits, err := pgx.CollectRows(found, pgx.RowToStructByPos[visit])
	if err != nil {
		return nil, fmt.Errorf("todaypage: reading the day: %w", err)
	}
	for i, v := range visits {
		if v.Name == "" {
			visits[i].Name = myplan.TypeLabel(v.Kind)
		}
	}
	own := true
	if p.ActiveRole == leadRole {
		scope, err := schooldirectory.ResolveScope(ctx, s.db, p, s.now())
		if err != nil {
			return nil, err
		}
		own = len(scope.OwnSchoolIDs) > 0
	}
	out := s.route(visits, own)
	if own {
		week, err := s.week(ctx, p)
		if err != nil {
			return nil, err
		}
		out = append(out, week...)
	}
	var submitted bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM daily_debrief WHERE submitted_by_user_id = $1
  AND (date AT TIME ZONE '`+homecountry.ZoneName+`')::date = $2::date)`, p.UserID, day).Scan(&submitted); err != nil {
		return nil, fmt.Errorf("todaypage: reading the day's debrief: %w", err)
	}
	debrief := &screensv1.PagePanel{Title: debriefTitle}
	if submitted {
		debrief.Badges = []*screensv1.PageBadge{{Text: "Debrief submitted", Tone: "success"}}
		debrief.Items = []*screensv1.PagePanelItem{words("Today's debrief is submitted. The day is closed.")}
	} else {
		debrief.Items = []*screensv1.PagePanelItem{
			words("The debrief pulls today's activities automatically; you confirm what was materially different."),
			linked(&screensv1.PageLink{Text: "Complete debrief", Href: debriefPath})}
	}
	return append(out, block(debrief)), nil
}

// route is "Your next activity" and "Your route", or the line in their place.
func (s *Service) route(visits []visit, own bool) []*screensv1.PageBlock {
	if len(visits) == 0 {
		plan := &screensv1.PageLink{Text: "Open My Plan", Href: "/my-plan"}
		if own {
			return []*screensv1.PageBlock{block(&screensv1.PagePanel{Items: []*screensv1.PagePanelItem{
				words("Nothing scheduled for today. Open My Plan to schedule work, or prepare next week below.", plan)}})}
		}
		return nil
	}
	table := &screensv1.PageTable{Columns: []*screensv1.PageColumn{{Label: "Area"}, {Label: "School"}, {Label: "Activity"}, {Label: "Status"}}}
	var next *visit
	done := 0
	for i, v := range visits {
		waits := slices.Contains(notStarted, v.Status)
		if !waits {
			done++
		}
		if next == nil && (waits || v.Status == "in_progress") {
			next = &visits[i]
		}
		area, school, tone := v.Area, &screensv1.PageCell{Text: v.Name}, "success"
		if area == "" {
			area = unlocated
		}
		if v.School != "" {
			school.Text, school.Href = v.School, "/schools/"+v.SchoolID
		}
		if v.Status == "scheduled" || v.Status == "planned" {
			tone = "info"
		}
		about := v.Name
		if v.Participants > 0 {
			about += " · " + strconv.Itoa(v.Participants) + " planned participants"
		}
		table.Rows = append(table.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: area}, school, {Text: about},
			{Text: titled(v.Status), Tone: tone}}})
	}
	out := []*screensv1.PageBlock{}
	if next != nil {
		where := "Programme activity"
		if next.School != "" {
			where = next.School
			if next.Area != "" {
				where += " · " + next.Area
			} else if next.District != "" {
				where += " · " + next.District
			}
		}
		out = append(out, block(&screensv1.PagePanel{Title: "Your next activity", Subtitle: next.Name,
			Items: []*screensv1.PagePanelItem{words(where), linked(&screensv1.PageLink{Text: "Open in My Plan", Href: "/my-plan/" + next.ID})}}))
	}
	noun := " activities"
	if len(visits) == 1 {
		noun = " activity"
	}
	table.Title = "Your route · " + strconv.Itoa(len(visits)) + noun
	table.Subtitle = fmt.Sprintf("%d of %d moved past scheduling", done, len(visits))
	return append(out, block(table))
}

// week is "Your proposed week" and its draft.
func (s *Service) week(ctx context.Context, p auth.Principal) ([]*screensv1.PageBlock, error) {
	if p.StaffProfileID == "" {
		return nil, nil
	}
	panel := &screensv1.PagePanel{Title: weekTitle, Items: []*screensv1.PagePanelItem{words(weekLine)}}
	plan, items, err := Proposal(ctx, s.db, p.StaffProfileID)
	if err != nil {
		return nil, err
	}
	if plan == "" {
		panel.Items = append(panel.Items, linked(opens("Prepare my week", WeekPath+"/prepare")))
		return []*screensv1.PageBlock{block(panel)}, nil
	}
	table := &screensv1.PageTable{Title: draftTitle, Count: strconv.Itoa(len(items)),
		Columns:      []*screensv1.PageColumn{{Label: "Day"}, {Label: "School"}, {Label: "Area"}, {Label: "Why"}},
		EmptyMessage: "The draft holds no visits: no school of yours needs one that week."}
	for _, item := range items {
		table.Rows = append(table.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: item.On.Format("Mon 02 Jan")},
			{Text: item.School, Href: "/schools/" + item.SchoolID}, {Text: item.Area}, {Text: item.Reason}}})
	}
	panel.Items = append(panel.Items, linked(opens("Accept week", WeekPath+"/accept/"+plan), opens("Dismiss", WeekPath+"/dismiss/"+plan),
		opens("Regenerate draft", WeekPath+"/prepare")))
	return []*screensv1.PageBlock{block(panel), block(table)}, nil
}

// Proposed is one visit of a draft week.
type Proposed struct {
	ID, SchoolID, School, Area, Kind, Catalogue, Reason string
	On                                                  time.Time
}

// Proposal is the live draft week of a staff member and its visits; the id
// is "" when there is none.
func Proposal(ctx context.Context, q schooldirectory.Querier, staff string) (string, []Proposed, error) {
	var plan string
	err := q.QueryRow(ctx, `SELECT COALESCE((SELECT id FROM autopilot_proposed_plan WHERE staff_id = $1 AND status = 'proposed'
ORDER BY week_start DESC LIMIT 1), '')`, staff).Scan(&plan)
	if err != nil || plan == "" {
		return "", nil, err
	}
	items, err := ProposedVisits(ctx, q, plan)
	return plan, items, err
}

// ProposedVisits are a draft's visits, by day and school.
func ProposedVisits(ctx context.Context, q schooldirectory.Querier, plan string) ([]Proposed, error) {
	rows, err := q.Query(ctx, `SELECT id, school_id, school_name, area, activity_type, catalogue_stable_code, reason, proposed_date
FROM autopilot_proposed_activity WHERE plan_id = $1 ORDER BY proposed_date, area, school_name`, plan)
	if err != nil {
		return nil, fmt.Errorf("todaypage: reading the draft week: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Proposed])
}
