package schooldesk

import (
	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

const noSchool = "School not found."

func (s *Service) removeSchoolDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	sc, err := read(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return nil, desk.Refuse(noSchool)
	}
	return desk.Confirm("Delete this school?", sc.Name+" · "+sc.Code,
		"It disappears from every directory, dashboard and analysis. SSA history and audit logs are kept, and deletion is refused while activities are in flight or disbursed funds are unaccounted.",
		"Delete school")(c)
}

// removeSchool is schools.services.delete_school: for duplicates and wrong
// entries, never a way around work that is under way.
func (s *Service) removeSchool(c *desk.Call) (desk.Answer, error) {
	sc, err := read(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	if sc == nil {
		return desk.Answer{}, desk.Refuse(noSchool)
	}
	var answer string
	if _, err := c.One(`SELECT gateway_desk.delete_school($1, $2)`, []any{sc.ID, c.Now}, &answer); err != nil {
		return desk.Answer{}, err
	}
	switch answer {
	case "done":
	case "gone":
		return desk.Answer{}, desk.Refuse(noSchool)
	case "money":
		return desk.Answer{}, desk.Refuse("Cannot delete '%s': disbursed funds are not yet accounted. Settle the accountability first.", sc.Name)
	case "1":
		return desk.Answer{}, desk.Refuse("Cannot delete '%s': 1 activity is still in flight. Complete, cancel, or close them first.", sc.Name)
	default:
		return desk.Answer{}, desk.Refuse("Cannot delete '%s': %s activities are still in flight. Complete, cancel, or close them first.", sc.Name, answer)
	}
	district := any(nil)
	if sc.DistrictName != "" {
		district = sc.DistrictName
	}
	return desk.Answer{Message: "School '" + sc.Name + "' deleted. SSA history and audit logs are retained.", Redirect: "/schools"},
		c.Audit("admin.school_deleted", "school", sc.ID, map[string]any{"school_id": sc.Code, "name": sc.Name, "district": district})
}
