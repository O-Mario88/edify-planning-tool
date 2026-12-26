package plandesk

import (
	"errors"
	"slices"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
)

// onePlan are an activity's own page's two addresses.
const onePlan = `/(?:activities|my-plan)/([A-Za-z0-9]{1,30})`

const (
	debriefPage = "/debriefs/submit"
	readOnly    = "You can see this activity but not change it: it is edited, rescheduled or cancelled by the person responsible for it."
	finished    = "This activity is complete. Nothing further is required here."
)

// waiting are the statuses of work handed in and not yet decided: there is
// nothing left for its officer to complete.
var waiting = []string{"submitted_to_pl", "awaiting_ia_verification", "ia_verified", "accountant_confirmed", "closed"}

// drawOne adds what the reader may do to the activity to its own page
// (pages/my_plan/detail.html): complete, edit, move or cancel it.
func (s *Service) drawOne(c *desk.Call, page *screensv1.GetPageResponse) error {
	id := c.Args[0]
	var status, delivery string
	var session bool
	found, err := c.One(`SELECT COALESCE(status, ''), COALESCE(delivery_type, ''), cluster_id IS NOT NULL AND school_id IS NULL
 FROM activity WHERE id = $1 AND deleted_at IS NULL`, []any{id}, &status, &delivery, &session)
	if err != nil || !found || page.GetHeader() == nil {
		return err
	}
	header := page.GetHeader()
	say := func(words string) {
		page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "Actions",
			Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Text{Text: words}}}}}})
	}
	if status == "completed" {
		say(finished)
		return nil
	}
	access, err := myplan.ReadActivityAccess(c, c.Pool, c.Person, id, c.Now)
	if err != nil {
		return err
	}
	if !access.Decided {
		// A partner's own work is dated and handed in from its My Plan.
		return nil
	}
	own, path := delivery != "partner", "/my-plan/"+id
	add := func(label, to string, primary bool) {
		header.Actions = append(header.Actions, desk.Button(label, to, primary))
	}
	if access.Runnable && own && myplan.Tickable(status) && status != myplan.AwaitingOwner && !slices.Contains(waiting, status) {
		add("Complete Activity", path+"/complete-drawer", true)
	}
	var no *desk.Refused
	switch _, err := s.read(c, id); {
	case err == nil:
		add("Edit Activity", path+"/edit-drawer", false)
		if session {
			add("Invite a School", path+"/invite-school", false)
		}
	case !errors.As(err, &no):
		return err
	}
	if access.Runnable && own && myplan.Tickable(status) && status != myplan.AwaitingOwner && !slices.Contains(executed, status) {
		add("Reschedule", path+"/reschedule-drawer", false)
	}
	if pageaccess.CanOpen(c.Person.RoleKey(), false, debriefPage) {
		header.Actions = append(header.Actions, &screensv1.PageAction{Key: "debrief", Label: "Discuss This Activity", Enabled: true, Href: debriefPage + "?activity=" + id})
	}
	if access.Runnable && myplan.Tickable(status) {
		add("Cancel Activity", path+"/cancel-drawer", false)
	}
	if !access.Runnable {
		say(readOnly)
	}
	return nil
}
