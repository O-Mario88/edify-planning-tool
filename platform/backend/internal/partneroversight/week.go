package partneroversight

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// The Partners tab of a week (pl_week_service.PLWeek.partners and
// partials/dashboards/pl/_week_partners.html): the partner work the reader's
// team monitors that was dated this week and where it stands, then what is
// still late from before it, one partner at a time, exceptions first.

// weekRowsPerPage is pl_week_service.ROWS_PER_PAGE.
const weekRowsPerPage = 50

// Where one partner's work stands in the week (_partner_row), in the order
// the tab lists it (_PARTNER_RANK).
const (
	weekLate = iota
	weekNotDelivered
	weekStarted
	weekToday
	weekDone
	weekUpcoming
)

type weekWork struct {
	it          *item
	day         *time.Time
	state       int
	label, tone string
}

type weekPartner struct {
	id, name string
	work     []weekWork
	count    [weekUpcoming + 1]int
}

func (g *weekPartner) exceptions() int { return g.count[weekNotDelivered] + g.count[weekLate] }

func shortDay(d time.Time) string { return fmt.Sprintf("%d %s", d.Day(), d.Format("Jan")) }

// weekRow is _partner_row: the work as the week reads it, false when it
// neither falls in the week nor is still late from before it.
func weekRow(i *item, start, today time.Time) (weekWork, bool) {
	risks := risksOf(i, today)
	end := start.AddDate(0, 0, 6)
	if i.isScheduled() && i.scheduledDate != nil {
		day := *i.scheduledDate
		w := weekWork{it: i, day: &day}
		switch {
		case !day.Before(start) && !day.After(end):
			w.state, w.label, w.tone = weekStands(i, day, today)
			return w, true
		case day.Before(start) && slices.Contains(risks, "partner_delivery_overdue"):
			w.state, w.label, w.tone = weekLate, "Late since "+shortDay(day), "danger"
			return w, true
		}
		return weekWork{}, false
	}
	if i.assignmentDate == nil || !slices.Contains(risks, "partner_schedule_overdue") {
		return weekWork{}, false
	}
	by := i.assignmentDate.AddDate(0, 0, rules.Work.Risk.ScheduleGraceDays)
	if !by.Before(start) {
		return weekWork{}, false
	}
	return weekWork{it: i, day: &by, state: weekLate, label: "Not scheduled, due " + shortDay(by), tone: "danger"}, true
}

func weekStands(i *item, day, today time.Time) (int, string, string) {
	switch status := i.executionStatus(); {
	case status == "Evidence Submitted" && i.iaStatusLabel() == "Verified":
		return weekDone, "Verified", "success"
	case status == "Evidence Submitted":
		return weekDone, "Evidence submitted", "success"
	case status == "In Progress":
		return weekStarted, "In progress", "warning"
	case day.Before(today):
		return weekNotDelivered, "Not delivered", "danger"
	case day.Equal(today):
		return weekToday, "Today", "info"
	}
	return weekUpcoming, "Upcoming", "neutral"
}

// weekPartners groups the week's work by partner, the one with the most
// exceptions first, each partner's most urgent work first.
func weekPartners(items []*item, start, today time.Time) []*weekPartner {
	byKey := map[string]*weekPartner{}
	var out []*weekPartner
	for _, i := range items {
		w, ok := weekRow(i, start, today)
		if !ok {
			continue
		}
		key, name := i.partnerID, i.partnerName
		if name == "" {
			name = "Partner"
		}
		if key == "" {
			key = name
		}
		g := byKey[key]
		if g == nil {
			g = &weekPartner{id: i.partnerID, name: name}
			byKey[key] = g
			out = append(out, g)
		}
		g.work = append(g.work, w)
		g.count[w.state]++
	}
	for _, g := range out {
		slices.SortStableFunc(g.work, func(a, b weekWork) int {
			return cmp.Or(cmp.Compare(a.state, b.state), a.day.Compare(*b.day))
		})
	}
	slices.SortStableFunc(out, func(a, b *weekPartner) int {
		return cmp.Or(cmp.Compare(b.exceptions(), a.exceptions()),
			strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)))
	})
	return out
}

// WeekBlocks is the tab for the week starting start; own is the officer's
// own week rather than a lead's.
func WeekBlocks(ctx context.Context, db schooldirectory.Querier, p auth.Principal, start, now time.Time, query url.Values,
	own bool) ([]*screensv1.PageBlock, error) {
	scope, err := schooldirectory.ResolveScope(ctx, db, p, now)
	if err != nil {
		return nil, err
	}
	team, err := bothIDSpaces(ctx, db, append([]string{p.UserID, p.StaffProfileID}, scope.SupervisedStaffIDs...))
	if err != nil {
		return nil, err
	}
	first := schooldirectory.OperationalFY(start)
	year, _ := strconv.Atoi(first)
	years := []string{strconv.Itoa(year - 1), first}
	if last := schooldirectory.OperationalFY(start.AddDate(0, 0, 6)); last != first {
		years = append(years, last)
	}
	today := dateOf(now.In(zone))
	items, err := readItems(ctx, db, team, nil, years, today)
	if err != nil {
		return nil, err
	}
	groups := weekPartners(items, start, today)
	var all weekPartner
	for _, g := range groups {
		for state, n := range g.count {
			all.count[state] += n
		}
	}
	fact := func(n int, words string) *screensv1.PagePanelItem {
		return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: fmt.Sprintf("%d %s", n, words)}}
	}
	blocks := []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Items: []*screensv1.PagePanelItem{
		fact(all.count[weekDone], "evidence submitted"), fact(all.count[weekStarted], "in progress"),
		fact(all.count[weekNotDelivered], "not delivered"), fact(all.count[weekLate], "still late from before"),
		fact(all.count[weekUpcoming]+all.count[weekToday], "still to come"),
	}}}}}
	if len(groups) == 0 {
		hint := "Partner work your officers monitor appears here on the day it is scheduled, and stays here while it is late."
		if own {
			hint = "Partner work on the schools you assigned appears here on the day it is scheduled, and stays here while it is late."
		}
		return append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Empty{
			Empty: "No partner work this week, and nothing late from before it. " + hint}}), nil
	}
	for _, g := range groups {
		blocks = append(blocks, g.blocks(query)...)
	}
	return blocks, nil
}

func (g *weekPartner) blocks(query url.Values) []*screensv1.PageBlock {
	late := "nothing late"
	if g.exceptions() > 0 {
		late = fmt.Sprintf("%d not delivered · %d late from before", g.count[weekNotDelivered], g.count[weekLate])
	}
	monitoring, param := Path, "partner_other_page"
	if g.id != "" {
		monitoring, param = Path+"?partner="+url.QueryEscape(g.id), "partner_"+g.id+"_page"
	}
	blocks := []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: g.name,
		Subtitle: fmt.Sprintf("%d submitted · %d in progress · %s · %d to come", g.count[weekDone], g.count[weekStarted], late,
			g.count[weekUpcoming]+g.count[weekToday]),
		Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{
			Links: []*screensv1.PageLink{{Text: "Partner Monitoring", Href: monitoring}}}}}}}}}}
	table := &screensv1.PageTable{}
	for _, label := range []string{"Day", "Where", "Activity", "Officer", "Status", "Next step"} {
		table.Columns = append(table.Columns, &screensv1.PageColumn{Label: label})
	}
	shown := tablepager.Paginate(len(g.work), weekRowsPerPage, query, param)
	for _, w := range g.work[shown.Start:shown.End] {
		_, next := nextAction(w.it)
		where := cmp.Or(w.it.schoolName, w.it.clusterName, "No place recorded")
		if w.it.district != "" {
			where += " · " + w.it.district
		}
		activity := cmp.Or(w.it.trainingName, choiceLabel(w.it.activityType, rules.Work.ActivityTypeLabels), "Partner work")
		table.Rows = append(table.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: fmt.Sprintf("%s %s", w.day.Format("Mon"), shortDay(*w.day))}, {Text: where, Strong: true}, {Text: activity},
			{Text: cmp.Or(w.it.cceoName, "—")}, {Text: w.label, Tone: w.tone, Badge: true}, {Text: cmp.Or(next, "—")},
		}})
	}
	blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: table}})
	if pager := tablepager.Panel(len(g.work), weekRowsPerPage, query, param); pager != nil {
		blocks = append(blocks, pager)
	}
	return blocks
}
