package myteam

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Supervision is staff_views._supervision_panel: what the Programme Lead an
// officer reports to follows about them, with a link to the page where each
// is acted on. Nil when the reader does not line-manage them.
func Supervision(ctx context.Context, db schooldirectory.Querier, now time.Time, p auth.Principal, staffID, userID, name string) (*screensv1.PageBlock, []*screensv1.PageAction, error) {
	if p.StaffProfileID == "" {
		return nil, nil, nil
	}
	team, err := teamMembers(ctx, db, p.StaffProfileID, now)
	if err != nil {
		return nil, nil, err
	}
	at := slices.IndexFunc(team, func(m member) bool { return m.staffID == staffID })
	if at < 0 {
		return nil, nil, nil
	}
	one := team[at : at+1]
	local := now.In(zone)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	fy := schooldirectory.OperationalFY(now)
	reviews, err := readReviews(ctx, db, one, fy)
	if err != nil {
		return nil, nil, err
	}
	coached, err := readCoaching(ctx, db, p, one)
	if err != nil {
		return nil, nil, err
	}
	away, err := readLeave(ctx, db, one, today)
	if err != nil {
		return nil, nil, err
	}
	leaveText, _ := leaveCell(away, staffID)
	link := func(key, label, href string, drawer bool) *screensv1.PageAction {
		return &screensv1.PageAction{Key: key, Label: label, Enabled: true, Href: href, Drawer: drawer}
	}
	fact := func(label, value string) *screensv1.PageFact { return &screensv1.PageFact{Label: label, Value: value} }
	panel := &screensv1.PagePanel{Title: "Supervision", Subtitle: "You line-manage " + strings.TrimSuffix(name, ".") + ".",
		Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Fields{Fields: &screensv1.PageFacts{Facts: []*screensv1.PageFact{
			fact("Performance agreement", reviewCell(reviews, staffID, fy)),
			fact("Last coaching", coachingCell(coached, staffID)),
			fact("Leave", leaveText),
		}}}}}}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: panel}}, []*screensv1.PageAction{
		link("conversation", "Open performance conversation", "/performance-conversation?staff="+url.QueryEscape(staffID), false),
		link("coaching", "Coaching log", "/team/coaching?cceo="+url.QueryEscape(staffID), false),
		link("targets", "Team Targets", "/team-targets/staff-drawer?staff="+url.QueryEscape(userID), true),
		link("leave", "Leave", "/leave/tracker?q="+url.QueryEscape(name), false),
	}, nil
}
