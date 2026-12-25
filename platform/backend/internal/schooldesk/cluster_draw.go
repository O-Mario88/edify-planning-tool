package schooldesk

import (
	"net/url"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// drawClusters adds the cluster controls: deleting it, taking a school out,
// the districts it serves, and the scores' weights.
func (s *Service) drawClusters(d *desk.Desk) {
	d.Draw(scoringPath, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		page.Header.Actions = append(page.Header.Actions, desk.Button("Change the weights", scoringPath, true))
		return nil
	})
	d.Draw("/clusters/([^/]+)", func(c *desk.Call, page *screensv1.GetPageResponse) error {
		if tab := c.Query.Get("tab"); page.GetHeader() == nil || (tab != "" && tab != "overview" && tab != "schools") {
			return nil
		}
		k, err := readCluster(c, c.Args[0])
		if err != nil || k == nil {
			return err
		}
		scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
		if err != nil {
			return err
		}
		if err := s.drawOwner(c, page, k, scope); err != nil {
			return err
		}
		return s.drawServed(c, page, k)
	})
}

func (s *Service) drawOwner(c *desk.Call, page *screensv1.GetPageResponse, k *cluster, scope schooldirectory.Scope) error {
	mine, err := ownCluster(c, scope, k)
	if err != nil || !mine || !s.plans(c) {
		return err
	}
	block, err := deleteBlock(c, k)
	if err != nil {
		return err
	}
	remove := desk.Button("Delete cluster", "/clusters/"+k.ID+"/delete", false)
	if block != "" {
		remove.Enabled, remove.Reason, remove.Href, remove.Drawer = false, block, "", false
	}
	page.Header.Actions = append(page.Header.Actions, remove)
	schools, err := desk.Rows[memberOf](c, membersOfSQL, k.ID)
	if err != nil {
		return err
	}
	ids := map[string]string{}
	for _, m := range schools {
		ids[m.Code], ids[m.ID] = m.ID, m.ID
	}
	desk.Tables(page, func(t *screensv1.PageTable) {
		for _, r := range t.GetRows() {
			if id := ids[rowSchool(r)]; id != "" {
				desk.Act(r, desk.Menu("Remove from cluster", "/clusters/"+k.ID+"/schools/"+id+"/remove"))
			}
		}
	})
	return nil
}

// plans is whether this person opens the Planning page, which gates the
// cluster's own changes.
func (s *Service) plans(c *desk.Call) bool { return c.Opens(planningGate) }

// rowSchool is the school a row's Schedule control names.
func rowSchool(r *screensv1.PageRow) string {
	for _, cell := range r.GetCells() {
		for _, a := range cell.GetActions() {
			if u, err := url.Parse(a.GetHref()); err == nil && u.Query().Get("school_id") != "" {
				return u.Query().Get("school_id")
			}
		}
	}
	return r.GetPickId()
}

func (s *Service) drawServed(c *desk.Call, page *screensv1.GetPageResponse, k *cluster) error {
	rows, err := desk.Rows[struct {
		ID, Name, Kind, Reason, Ended string
		From                          time.Time
		To                            *time.Time
		Active                        bool
	}](c, `SELECT x.id, d.name, x.relationship_type, x.reason, x.ended_reason, x.effective_from::timestamptz, x.effective_to::timestamptz, x.active
 FROM cluster_service_district x JOIN district d ON d.id = x.district_id WHERE x.cluster_id = $1 ORDER BY x.active DESC, x.relationship_type DESC, d.name`, k.ID)
	if err != nil {
		return err
	}
	manages := c.May(mayServe)
	if manages {
		page.Header.Actions = append(page.Header.Actions, desk.Button("Approve Neighbouring District", "/clusters/"+k.ID+"/catchment-drawer", false))
	}
	table := &screensv1.PageTable{Title: "Districts served", EmptyMessage: "Serves its own district.",
		Columns: []*screensv1.PageColumn{{Label: "District"}, {Label: "Relationship"}, {Label: "Reason"}, {Label: "Dates"}}}
	for _, x := range rows {
		kind, dates := "Its own district", "From "+x.From.Format("2 Jan 2006")
		if x.Kind == "neighbouring" {
			kind = "Neighbouring district"
		}
		if x.To != nil {
			dates += " to " + x.To.Format("2 Jan 2006")
		}
		if !x.Active {
			dates += " · Ended"
			if x.Ended != "" {
				dates += ": " + x.Ended
			}
		}
		reason := ""
		if x.Kind == "neighbouring" {
			reason = x.Reason
		}
		row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: x.Name}, {Text: kind}, {Text: reason}, {Text: dates}}}
		if manages && x.Active && x.Kind == "neighbouring" {
			desk.Act(row, desk.Button("End", "/clusters/"+k.ID+"/catchment/"+x.ID+"/end", false))
		}
		table.Rows = append(table.Rows, row)
	}
	page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: table}})
	return nil
}
