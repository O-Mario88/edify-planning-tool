package mytargets

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// AreaDrawerPath is where a priority's tile on My Targets opens.
const AreaDrawerPath = "/my-targets/area-drawer"

// maxDrawerItems bounds what one drawer reads of a month's work.
const maxDrawerItems = 500

// work is one item of _pipeline's lists.
type work struct {
	list, name, kind, why string
	day                   time.Time
}

// drawerLists are the drawer's sections in the template's order: what each
// is headed, what its rows are marked with and where they lead.
var drawerLists = []struct{ key, title, badge, tone, link string }{
	{"validated", "Validated · counted", "Credited", "good", ""},
	{"pending_sf", "Activity SF ID missing — not credited", "", "", "Enter SF ID →"},
	{"ia_pending", "Awaiting PL verification", "", "", ""},
	{"returned", "Returned — credit reversed", "", "", "Fix →"},
	{"provisional", "Awaiting review", "", "", ""},
	{"scheduled", "Scheduled — not yet executed", "", "", "Open My Plan →"},
}

// AreaDrawer is my_targets_area_drawer_view: one of the reader's agreed
// priorities in a month, its pace, and every item credited to it or not yet
// counted, with why. A nil drawer with a refusal is a priority the reader
// does not hold.
func AreaDrawer(ctx context.Context, db schooldirectory.Querier, p auth.Principal, query map[string]string, now time.Time) (*screensv1.PageDrawer, string, error) {
	if !slices.Contains(rules.PageRoles, p.RoleKey()) {
		return nil, "My Targets is not part of your role.", nil
	}
	today := targets.Day(now.In(local))
	fy := strings.TrimSpace(query["fy"])
	if fy == "" {
		fy = operationalFY(today)
	}
	if !slices.Contains(schooldirectory.FYOptions(now), fy) {
		return nil, "Choose one of the years My Targets offers.", nil
	}
	month, err := strconv.Atoi(strings.TrimSpace(query["month"]))
	if err != nil || month < 1 || month > 12 {
		month = 1
	}
	pg := &page{p: p, person: targets.Person{UserID: p.UserID, StaffID: p.StaffProfileID}, fy: fy, month: month, today: today, now: now}
	if pg.roster, err = targets.Prepare(ctx, db, []targets.Person{pg.person}, fy, nil); err != nil {
		return nil, "", err
	}
	key := strings.TrimSpace(query["area"])
	areas := pg.roster.Areas(pg.person)
	i := slices.IndexFunc(areas, func(a targets.Area) bool { return a.Key == key })
	if i < 0 {
		return nil, "This is not one of your agreed priorities for FY " + fy + ".", nil
	}
	start, end := targets.MonthRange(fy, month)
	target, achieved := pg.roster.Targets(pg.person)[key][month-1], pg.roster.Achieved(pg.person)[key][month-1]
	remaining, left := max(0, target-achieved), 0
	if today.Before(end) {
		from := start
		if today.After(start) {
			from = today
		}
		left = pg.roster.WorkingDaysOf(pg.person, from, end)
	}
	pace := strconv.Itoa(remaining)
	if left > 0 {
		pace = strconv.FormatFloat(math.RoundToEven(float64(remaining)/max(1, float64(left)/5)*10)/10, 'f', 1, 64)
	}
	items, err := readWork(ctx, db, pg, key, start, end)
	if err != nil {
		return nil, "", err
	}
	label := targets.MonthLabel(fy, month)
	fact := func(l, v string) *screensv1.PageFact { return &screensv1.PageFact{Label: l, Value: v} }
	d := &screensv1.PageDrawer{Title: areas[i].Label, Subtitle: label, CancelLabel: "Close", Items: []*screensv1.DrawerItem{
		{Kind: &screensv1.DrawerItem_Facts{Facts: &screensv1.PageFacts{Facts: []*screensv1.PageFact{
			fact("Target", strconv.Itoa(target)), fact("Validated", strconv.Itoa(achieved)), fact("Remaining", strconv.Itoa(remaining)),
			fact("Weekly pace needed", fmt.Sprintf("%s · %d working days left", pace, left))}}}}}}
	for _, l := range drawerLists {
		list := &screensv1.PageList{}
		for _, w := range items {
			if w.list != l.key {
				continue
			}
			line := w.kind + " · " + w.day.Format("02 Jan 2006")
			if w.why != "" {
				line += " · " + w.why
			}
			row := &screensv1.PageListItem{Title: w.name, Lines: []string{line}}
			if l.badge != "" {
				row.Badges = []*screensv1.PageBadge{{Text: l.badge, Tone: l.tone}}
			}
			if l.link != "" {
				row.Actions = []*screensv1.PageAction{{Key: "open", Label: l.link, Href: "/my-plan"}}
			}
			list.Items = append(list.Items, row)
		}
		if len(list.Items) > 0 {
			list.Title = fmt.Sprintf("%s (%d)", l.title, len(list.Items))
			d.Items = append(d.Items, &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Block{Block: &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}}})
		}
	}
	if len(items) == 0 {
		d.Items = append(d.Items,
			&screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Text{Text: "Nothing recorded for " + areas[i].Label + " in " + label + " yet."}},
			&screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Text{Text: "Plan the work in Planning; validated completions appear here automatically."}})
	}
	return d, "", nil
}

// workQueries read an area's items in the month, by what the area counts.
var workQueries = map[string]string{
	"activity": `SELECT COALESCE(s.name, c.name, '—'), initcap(replace(a.activity_type, '_', ' ')), a.planned_date::timestamp,
  a.status, COALESCE(TRIM(a.salesforce_activity_id), '') <> '', ''
FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster c ON c.id = a.cluster_id
WHERE a.responsible_staff_id = ANY($1) AND a.fy = $2 AND a.activity_type = ANY($3) AND a.planned_date >= $4::date AND a.planned_date < $5::date
  AND a.deleted_at IS NULL AND a.delivery_type IS DISTINCT FROM 'partner'
ORDER BY a.planned_date, a.id LIMIT $6`,
	"ssa_record": `SELECT COALESCE(s.name, '—'), 'SSA', (r.date_of_ssa AT TIME ZONE $5)::timestamp, r.verification_status, true, ''
FROM ssa_record r LEFT JOIN school s ON s.id = r.school_id
WHERE r.collected_by_user_id = ANY($1) AND r.deleted_at IS NULL
  AND r.date_of_ssa >= ($2::date::timestamp AT TIME ZONE $5) AND r.date_of_ssa < ($3::date::timestamp AT TIME ZONE $5)
ORDER BY r.date_of_ssa, r.id LIMIT $4`,
	"mscs": `SELECT title, 'MSCS', story_date::timestamp, status, true, COALESCE(return_reason, '')
FROM mscs_story WHERE user_id = $1 AND story_date >= $2::date AND story_date < $3::date ORDER BY story_date, id LIMIT $4`,
}

// readWork is _pipeline: the area's items with the list each belongs to.
func readWork(ctx context.Context, db schooldirectory.Querier, pg *page, area string, start, end time.Time) ([]work, error) {
	src := rules.AreaSources[area]
	var args []any
	switch src.Kind {
	case "activity":
		args = []any{pg.userIDs(), pg.fy, src.Types, start, end, maxDrawerItems}
	case "ssa_record":
		args = []any{pg.userIDs(), start, end, maxDrawerItems, local.String()}
	default:
		args = []any{pg.p.UserID, start, end, maxDrawerItems}
	}
	rows, err := db.Query(ctx, workQueries[src.Kind], args...)
	if err != nil {
		return nil, fmt.Errorf("mytargets: the priority's work: %w", err)
	}
	defer rows.Close()
	out := []work{}
	for rows.Next() {
		var w work
		var status, reason string
		var sf bool
		if err := rows.Scan(&w.name, &w.kind, &w.day, &status, &sf, &reason); err != nil {
			return nil, fmt.Errorf("mytargets: the priority's work: %w", err)
		}
		if w.list, w.why = placeWork(src.Kind, status, sf, reason); w.list != "" {
			out = append(out, w)
		}
	}
	return out, rows.Err()
}

// placeWork is the list an item is in and what it says there; no list for
// cancelled or rejected work, which nobody can act on.
func placeWork(kind, status string, sf bool, reason string) (list, why string) {
	switch kind {
	case "activity":
		switch {
		case contains(rules.ReturnedForCorrection, status):
			return "returned", "Returned — fix and resubmit"
		case contains(rules.ReturnedStatuses, status):
			return "", ""
		case !contains(rules.CompletedStatuses, status):
			return "scheduled", ""
		case !sf:
			return "pending_sf", "Activity SF ID missing — not credited"
		case status == "awaiting_ia_verification":
			return "ia_pending", ""
		}
		return "validated", ""
	case "ssa_record":
		if status == "confirmed" {
			return "validated", ""
		}
		return "ia_pending", ""
	}
	switch status {
	case "approved":
		return "validated", ""
	case "returned":
		if reason == "" {
			reason = "Returned for correction"
		}
		return "returned", reason
	case "draft", "submitted":
		return "provisional", "Awaiting review approval"
	}
	return "", ""
}
