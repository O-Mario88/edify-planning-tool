package schooldesk

import (
	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/staffsetup"
)

// The staff setup queue: schools whose uploaded owner names nobody on the
// platform (admin_staff_setup_queue_view).

func setupRoutes() []desk.Route {
	const school = staffsetup.Path + "/([^/]+)"
	return []desk.Route{
		{Path: school + "/match", Gate: staffsetup.Path, Drawer: matchDrawer, Save: match},
		{Path: school + "/ignore", Gate: staffsetup.Path, Save: ignore,
			Drawer: desk.Confirm("Ignore this match", "", "The school keeps no holder and stays in this queue until someone is matched to it.", "Ignore")},
	}
}

// waiting is a school of the queue this person may see.
func waiting(c *desk.Call) (*school, string, error) {
	sc, _, err := open(c, c.Args[0])
	if err != nil {
		return nil, "", err
	}
	var status, raw string
	if _, err := c.One(`SELECT COALESCE(account_owner_status, ''), COALESCE(account_owner_name_raw, '') FROM school WHERE id = $1`, []any{sc.ID}, &status, &raw); err != nil {
		return nil, "", err
	}
	if !desk.Among(status, "pending", "unmatched") {
		return nil, "", desk.Refuse("%s already has its holder.", sc.Name)
	}
	return sc, raw, nil
}

func matchDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	sc, raw, err := waiting(c)
	if err != nil {
		return nil, err
	}
	people, err := c.Pairs(`SELECT sp.id, u.name || ' (' || u.email || ')' FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.deleted_at IS NULL ORDER BY u.name, sp.id`)
	if err != nil {
		return nil, err
	}
	if raw == "" {
		raw = "None Specified"
	}
	return desk.Form("Match "+sc.Name, "Uploaded Owner: "+raw, "Match",
		desk.Select("staff_id", "Link to Registered Staff", "", true, people.Options("Select CCEO profile..."))), nil
}

func match(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	sc, _, err := waiting(c)
	if err != nil {
		return none, err
	}
	to, err := staff(c, c.Values.Text("staff_id"))
	if err != nil {
		return none, err
	}
	if to == nil {
		return none, desk.Refuse("Choose the staff member who will own the school.")
	}
	if _, err := c.Exec(`SELECT gateway_desk.save_school($1, $2, true, $3)`, sc.ID, map[string]any{"account_owner_id": to.ID, "account_owner_name_raw": to.Name,
		"account_owner_status": "matched"}, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Successfully matched '" + sc.Name + "' to " + to.Name + ".", Redirect: staffsetup.Path}, hold(c, to.ID, sc.ID)
}

func ignore(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	sc, _, err := waiting(c)
	if err != nil {
		return none, err
	}
	_, err = c.Exec(`SELECT gateway_desk.save_school($1, $2, true, $3)`, sc.ID, map[string]any{"account_owner_status": "unmatched"}, c.Now)
	return desk.Answer{Message: "Ignored matching for school '" + sc.Name + "'.", Redirect: staffsetup.Path}, err
}
