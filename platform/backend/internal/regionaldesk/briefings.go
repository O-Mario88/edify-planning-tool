package regionaldesk

import (
	"encoding/json"
	"math"
	"slices"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The reports the platform writes, and how the region rates achievement.

const briefingsPage = root + "/briefings"

func (s *Service) briefingRoutes() []desk.Route {
	at := briefingsPage + "/" + id
	return []desk.Route{
		{Path: at + "/approve", Drawer: s.approveForm, Save: s.saveApprove},
		{Path: at + "/comment", Drawer: s.commentForm, Save: s.saveComment},
		{Path: at + "/refresh", Drawer: s.refreshForm, Save: s.saveRefresh},
		{Path: root + "/performance/ratings", Drawer: ratingsForm, Save: saveRatings},
	}
}

// briefing is a report its region's leader still has to approve.
func (s *Service) briefing(c *desk.Call, hold bool) (*orgstructure.Access, regional.Briefing, error) {
	a, err := access(c)
	if err != nil {
		return nil, regional.Briefing{}, err
	}
	where := `b.id::text = $1`
	if hold {
		where += ` FOR UPDATE OF b`
	}
	list, err := regional.ReadBriefings(c, c.Q, where, c.Args[0])
	if err != nil {
		return nil, regional.Briefing{}, err
	}
	if len(list) == 0 || !a.Leads(list[0].RegionID) {
		return nil, regional.Briefing{}, desk.Refuse(desk.NoPage)
	}
	if list[0].Status != "review" {
		return nil, regional.Briefing{}, desk.Refuse("This report is approved already, so it does not change.")
	}
	return a, list[0], nil
}

func (s *Service) readers(c *desk.Call, a *orgstructure.Access, regionID string) desk.Choices {
	r, _ := a.Structure.Region(regionID)
	return reportChoices(reports(c, a, r))
}

func (s *Service) approveForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, b, err := s.briefing(c, false)
	if err != nil {
		return nil, err
	}
	people := s.readers(c, a, b.RegionID)
	items := []*desk.Item{desk.Area("comment", "Your comment", b.Comment, false, 4000, "It stands at the top of the report.")}
	for _, p := range people {
		// A day's report is for the Vice President unless they send it on.
		items = append(items, desk.Tick("reader_"+p[0], p[1], b.Kind != "daily", ""))
	}
	items = append(items, desk.Line("Those ticked can open it once it is approved. An approved report does not change."))
	return desk.Form("Approve and send", b.Label(), "Approve and send", items...), nil
}

func (s *Service) saveApprove(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	a, b, err := s.briefing(c, true)
	if err != nil {
		return none, err
	}
	comment := c.Values.Text("comment")
	if len([]rune(comment)) > 4000 {
		return none, desk.Refuse("This is too long to save. Keep it under %d characters.", 4000)
	}
	to := []string{}
	for _, p := range s.readers(c, a, b.RegionID) {
		if c.Values.Text("reader_"+p[0]) != "" {
			to = append(to, p[0])
		}
	}
	if _, err := c.Exec(`UPDATE org_structure.briefing SET status = 'approved', comment = $2, approved_by = $3, approved_at = $4 WHERE id::text = $1`, b.ID, comment, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	if _, err := c.Exec(`INSERT INTO org_structure.briefing_reader (briefing_id, user_id, sent_at) SELECT $1::uuid, x, $3 FROM unnest($2::text[]) AS x ON CONFLICT DO NOTHING`, b.ID, to, c.Now); err != nil {
		return none, err
	}
	c.Tells(desk.Notice{Event: "regional_briefing.approved", Category: "reports", Priority: "normal", Title: "Regional report approved", Body: regional.Kinds.Label(b.Kind) + " report: " + b.Label() + ".", Kind: "regional_briefing", ID: orgstructure.ShortID(b.ID)}, to...)
	done := "Approved and sent."
	if len(to) == 0 {
		done = "Approved. It was sent to nobody."
	}
	return desk.Answer{Message: done}, c.Audit("regional_briefing.approved", "RegionalBriefing", orgstructure.ShortID(b.ID), map[string]any{"kind": b.Kind, "starts_on": b.Starts.Format(time.DateOnly), "readers": len(to)})
}

func (s *Service) commentForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, b, err := s.briefing(c, false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Comment", b.Label(), "Save comment", desk.Area("comment", "Your comment", b.Comment, true, 4000, "It stands at the top of the report.")), nil
}

func (s *Service) saveComment(c *desk.Call) (desk.Answer, error) {
	_, b, err := s.briefing(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	comment, err := must(c, "comment", "Write your comment.", 4000)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE org_structure.briefing SET comment = $2 WHERE id::text = $1`, b.ID, comment); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Comment saved."}, c.Audit("regional_briefing.commented", "RegionalBriefing", orgstructure.ShortID(b.ID), nil)
}

func (s *Service) refreshForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, b, err := s.briefing(c, false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Read the figures again", b.Label(), "Read again", desk.Line("The report is written again with today's figures. Your comment stays.")), nil
}

func (s *Service) saveRefresh(c *desk.Call) (desk.Answer, error) {
	_, b, err := s.briefing(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	sections, err := s.Region.Rewrite(c, b)
	if err != nil {
		return desk.Answer{}, err
	}
	kept, err := json.Marshal(sections)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE org_structure.briefing SET sections = $2::jsonb, made_at = $3 WHERE id::text = $1`, b.ID, string(kept), c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "The figures are read again."}, c.Audit("regional_briefing.refreshed", "RegionalBriefing", orgstructure.ShortID(b.ID), nil)
}

// recent is how long after its end a period's report is still worth writing:
// a year's in its first months, never last March's in December.
const recent = 100 * 24 * time.Hour

// brief writes each region's reports for the periods that ended.
func brief(c *desk.Call, figures *regional.Service) error {
	st, err := orgstructure.Load(c, c.Q, c.Today())
	if err != nil {
		return err
	}
	for _, r := range st.Regions {
		if len(r.Countries) == 0 {
			continue
		}
		written, err := regional.ReadBriefings(c, c.Q, `b.region_id::text = $1 AND b.ends_on >= $2::date`, r.ID, c.Today().Add(-recent))
		if err != nil {
			return err
		}
		leader := ""
		if h, ok := st.VicePresident(r.ID); ok {
			leader = h.UserID
		}
		for _, p := range regional.Ended(c.Today()) {
			if c.Today().Sub(p.Ends) > recent || slices.ContainsFunc(written, func(b regional.Briefing) bool { return b.Kind == p.Kind && b.Starts.Equal(p.Starts) }) {
				continue
			}
			sections, err := figures.Write(c, st, r, p)
			if err != nil {
				return err
			}
			kept, err := json.Marshal(sections)
			if err != nil {
				return err
			}
			if err := c.InTx(func() error {
				var made string
				rows, err := desk.Rows[struct{ ID string }](c, `INSERT INTO org_structure.briefing (region_id, kind, fy, starts_on, ends_on, sections, made_at) VALUES ($1::uuid, $2, $3, $4::date, $5::date, $6::jsonb, $7)
 ON CONFLICT (region_id, kind, starts_on) DO NOTHING RETURNING id::text`, r.ID, p.Kind, regional.YearOf(p.Ends), p.Starts, p.Ends, string(kept), c.Now)
				if err != nil || len(rows) == 0 {
					return err
				}
				made = rows[0].ID
				if leader == "" || p.Kind == "daily" {
					return nil
				}
				return c.Trigger(desk.Notice{Event: "regional_briefing.written", Category: "reports", Priority: "normal", Title: regional.Kinds.Label(p.Kind) + " report to review", Body: p.Label() + ". Read it, comment and approve.", Kind: "regional_briefing", ID: orgstructure.ShortID(made)}, leader)
			}); err != nil {
				return err
			}
			c.Q = c.Pool
		}
	}
	return nil
}

func ratingsForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, r, err := region(c, orgstructure.PrioritiesSet)
	if err != nil {
		return nil, err
	}
	b, err := regional.ReadBands(c, c.Q, r.ID)
	if err != nil {
		return nil, err
	}
	return desk.Form("Rating bands", r.Name, "Save bands",
		quantity("met_some", "Met Some Targets starts at (%)", amount(b.MetSome), true, "Under it is Not Met. 100% is always Met Target, and above it Exceeded."),
		quantity("far", "Far Exceeded is above (%)", amount(b.Far), true, ""),
		quantity("credit", "The most one priority counts towards a total (%)", amount(b.Credit), true, "From 100 to 200. What was achieved always shows whole; only the total is limited.")), nil
}

func saveRatings(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	_, r, err := region(c, orgstructure.PrioritiesSet)
	if err != nil {
		return none, err
	}
	var v [3]float64
	for i, x := range []struct {
		name, refusal string
		from, to      float64
	}{{"met_some", "Met Some Targets starts between 1 and 99%.", 1, 99}, {"far", "Far Exceeded is above a figure between 101 and 1000%.", 101, 1000}, {"credit", "One priority counts between 100 and 200%.", 100, 200}} {
		if v[i], err = number(c, x.name, x.refusal); err != nil {
			return none, err
		}
		if v[i] < x.from || v[i] > x.to || math.IsNaN(v[i]) {
			return none, desk.Refuse("%s", x.refusal)
		}
	}
	if _, err := c.Exec(`INSERT INTO org_structure.rating_band (region_id, met_some, far, credit, set_by, set_at) VALUES ($1::uuid, $2::float8, $3::float8, $4::float8, $5, $6)
 ON CONFLICT (region_id) DO UPDATE SET met_some = EXCLUDED.met_some, far = EXCLUDED.far, credit = EXCLUDED.credit, set_by = EXCLUDED.set_by, set_at = EXCLUDED.set_at`, r.ID, v[0], v[1], v[2], c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Rating bands saved."}, c.Audit("regional_goal.rating_bands", "Region", r.ID, map[string]any{"met_some": amount(v[0]), "far": amount(v[1]), "credit": amount(v[2])})
}
