package schooldesk

import (
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

// ticked is the directory's ticked schools: the form's own, else the ones the
// drawer's address carries.
func ticked(c *desk.Call) []string {
	if ids := c.Values.List("school_ids"); len(ids) > 0 {
		return ids
	}
	return desk.Values{"ids": c.Query.Get("school_ids")}.List("ids")
}

// Draw adds the school controls the pages' own builders leave out.
func (s *Service) Draw(d *desk.Desk) {
	s.drawClusters(d)
	s.drawCandidates(d)
	d.Draw("/schools/([^/]+)", func(c *desk.Call, page *screensv1.GetPageResponse) error {
		sc, err := read(c, c.Args[0])
		if err != nil || sc == nil || page.GetHeader() == nil {
			return err
		}
		if sc.closed() {
			if mayClose(c, sc) == nil {
				page.Header.Actions = append(page.Header.Actions, desk.Button("Reopen School", "/schools/"+sc.Code+"/reopen", true))
			}
			return nil
		}
		if c.Is(typeChangers...) {
			page.Header.Actions = append(page.Header.Actions, desk.Button("Change Type", "/schools/"+sc.ID+"/change-type", false))
		}
		return nil
	})
	d.Draw("/ownership-transfers", func(c *desk.Call, page *screensv1.GetPageResponse) error {
		if c.May(mayTransferDistrict) && page.GetHeader() != nil {
			page.Header.Actions = append(page.Header.Actions, desk.Button("Transfer a district", "/ownership-transfers/transfer-district", true))
		}
		if !c.May("milestones.allocate") {
			return nil
		}
		waiting, err := desk.Rows[struct{ ID, Code string }](c, `SELECT t.id, COALESCE(s.school_id, '') FROM school_ownership_transfer t JOIN school s ON s.id = t.school_id
 WHERE t.target_reconciliation_status = 'required' ORDER BY t.created_at`)
		if err != nil {
			return err
		}
		of := map[string][]string{}
		for _, w := range waiting {
			of[w.Code] = append([]string{w.ID}, of[w.Code]...)
		}
		desk.Tables(page, func(t *screensv1.PageTable) {
			if n := len(t.GetColumns()); n == 0 || t.Columns[n-1].Label != "Record" {
				return
			}
			for _, r := range t.GetRows() {
				code := r.GetCells()[0].GetText()
				if ids := of[code]; len(ids) > 0 {
					desk.Act(r, desk.Button("Record reconciliation", "/ownership-transfers/"+ids[0]+"/reconcile", false))
					of[code] = ids[1:]
				}
			}
		})
		return nil
	})
}

func (s *Service) typeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.Is(typeChangers...) {
		return nil, desk.Refuse(noTypeChange)
	}
	sc, _, err := open(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	return desk.Form("Change partner type", sc.Name+" · "+sc.Code, "Save",
		desk.Select("school_type", "Current partner type", sc.Type, true, types.Options(""))), nil
}

func (s *Service) matchDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	ids := ticked(c)
	if len(ids) == 0 {
		return nil, desk.Refuse("Tick the schools to match first.")
	}
	list, err := newOwners(c, "")
	if err != nil {
		return nil, err
	}
	return desk.Form("Match staff to selected schools", "", "Match staff",
		desk.Line(say("Matches %d selected %s to this staff member and updates their ownership state.", len(ids), plural(int64(len(ids)), "school", "schools"))),
		desk.Select("staff_id", "Staff (CCEO)", "", true, append([]*screensv1.DrawerOption{{Label: "Select a CCEO"}}, options(list, " · ")...))), nil
}

func (s *Service) districtDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.May(mayTransferDistrict) {
		return nil, desk.Refuse("Only an Admin or Impact Assessment can transfer a district portfolio.")
	}
	list, err := newOwners(c, "")
	if err != nil {
		return nil, err
	}
	districts, err := c.Pairs(`SELECT d.id, d.name FROM district d WHERE EXISTS (SELECT 1 FROM school s WHERE s.district_id = d.id AND s.deleted_at IS NULL
   AND s.account_owner_id IS NOT NULL) ORDER BY d.name`)
	if err != nil {
		return nil, err
	}
	holding, err := c.Pairs(`SELECT sp.id, COALESCE(u.name, '') FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.deleted_at IS NULL
   AND EXISTS (SELECT 1 FROM school s WHERE s.deleted_at IS NULL AND s.account_owner_id IN (sp.id, sp.user_id)) ORDER BY u.name`)
	if err != nil {
		return nil, err
	}
	return desk.Form("Reassign District Portfolio Owner", "Every school the staff member holds in the district moves", "Transfer portfolio",
		append([]*desk.Item{
			desk.Select("district_id", "District", "", true, districts.Options("Select a district")),
			desk.Select("from_staff_id", "Current owner", "", true, holding.Options("Select the staff member who holds it now")),
		}, transferFields(c, list, "I confirm this district portfolio moves to the chosen owner on the effective date.")...)...), nil
}

func (s *Service) targetsDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.May("milestones.allocate") {
		return nil, desk.Refuse("Only the roles that allocate targets can reconcile them.")
	}
	var name, note string
	var on time.Time
	found, err := c.One(`SELECT s.name, t.target_reconciliation_note, t.effective_date FROM school_ownership_transfer t JOIN school s ON s.id = t.school_id
 WHERE t.id = $1 AND t.target_reconciliation_status = 'required'`, []any{c.Args[0]}, &name, &note, &on)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, desk.Refuse("Transfer not found.")
	}
	return desk.Form("Record reconciliation", name+" · moved "+on.Format("2 Jan 2006"), "Record reconciliation", desk.Line(note),
		desk.Area("note", "How the targets were reconciled", "", true, 0, "")), nil
}
