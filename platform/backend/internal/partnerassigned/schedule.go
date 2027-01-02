package partnerassigned

// The Schedule drawer for work handed to a Partner (partner_views.
// partner_schedule_assignment_drawer and partials/partners/
// schedule_assignment_drawer.html): the approved work, what it pays, the
// day and who on the team goes. The hand-over is read by
// activities.PartnerDatingDrawer and the payment priced by
// pricing.PreviewPartnerWork; this draws them as the feed reads the page.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pricing"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	scheduleTeamHelp = "Your team is the Staff and volunteers list on your organisation's profile."
	onlineNote       = "This training is given online, so nothing is paid for it."
	noRateNote       = "The Cost Catalogue has no rate for this work yet, so its payment is set by Edify after you schedule."
)

// memberFor is school_team.member_for: the active member the organisation
// gave this school to, or "". One member a school (partner_school_one_team_member).
func memberFor(ctx context.Context, db schooldirectory.Querier, partnerID, schoolID string) (string, error) {
	var name string
	err := db.QueryRow(ctx, `SELECT pm.name FROM partner_school_member psm JOIN partner_member pm ON pm.id = psm.member_id
WHERE psm.partner_id = $1 AND psm.school_id = $2 AND pm.active`, partnerID, schoolID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("partnerassigned: the school's team member: %w", err)
	}
	return name, nil
}

// paymentNote is the drawer's cost preview, nil when there is none.
func paymentNote(preview *pricing.PartnerPreview) *screensv1.DrawerItem {
	if preview == nil {
		return nil
	}
	tone, words := "", noRateNote
	if preview.Missing {
		tone = "warning"
	}
	if preview.Amount != 0 && !preview.Missing {
		words = "Payment for this work: " + homecountry.Currency + " " + ugx(preview.Amount)
		if len(preview.Labels) > 0 {
			words += " · " + strings.Join(preview.Labels, ", ")
		}
		words += ". It is priced from the Cost Catalogue when you schedule."
	}
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Note{Note: &screensv1.DrawerNote{Text: words, Tone: tone}}}
}

// ScheduleDrawer draws the drawer for the hand-over, today being the first
// day the calendar offers. An online training is free, whatever the preview.
func ScheduleDrawer(ctx context.Context, db schooldirectory.Querier, p auth.Principal, d *activities.DatingDrawer,
	preview *pricing.PartnerPreview, online bool, today time.Time) (*screensv1.PageDrawer, error) {
	team, err := teamNames(ctx, db, p, d.PartnerID)
	if err != nil {
		return nil, err
	}
	chosen, err := memberFor(ctx, db, d.PartnerID, d.SchoolID)
	if err != nil {
		return nil, err
	}
	if chosen == "" {
		chosen = p.Name
	}
	options, value := []*screensv1.DrawerOption{}, ""
	for _, n := range team {
		options = append(options, &screensv1.DrawerOption{Value: n, Label: n})
		if n == chosen {
			value = n
		}
	}
	if value == "" && len(team) > 0 {
		// No option is marked: the select shows its first.
		value = team[0]
	}
	purposeLabel := rules.PurposeLabels[d.PurposeOfVisit]
	items := []*screensv1.DrawerItem{{Kind: &screensv1.DrawerItem_Text{Text: d.ItemName + " · " + or(purposeLabel, "Support")}}}
	if online {
		items = append(items, &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Note{Note: &screensv1.DrawerNote{Text: onlineNote}}})
	} else if note := paymentNote(preview); note != nil {
		items = append(items, note)
	}
	items = append(items,
		&screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Field{Field: &screensv1.DrawerField{Name: "scheduled_date",
			Label: "Delivery date", Kind: "date", Required: true, MinDate: today.Format(time.DateOnly)}}},
		&screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Field{Field: &screensv1.DrawerField{Name: "delivery_contact_name",
			Label: "Team member who will go", Kind: "select", Value: value, Required: true, Help: scheduleTeamHelp,
			Options: options}}})
	return &screensv1.PageDrawer{Title: "Schedule support for " + d.SchoolName, HasRequired: true, Items: items,
		SubmitLabel: "Schedule delivery", CancelLabel: "Cancel", CanSubmit: true}, nil
}
