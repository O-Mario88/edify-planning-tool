package oversightportfolio

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// The Country Map (/country-map/: oversight_views.country_map_view,
// pages/oversight/country_map.html): the map of the country, which the
// browser draws from the shared analytics (Python), and under it the country
// portfolio the Planning Oversight lens draws. The feed reads the map's card
// as its fixed words, the one line of totals and an empty sub-region table
// the browser fills; Go writes the same and counts the totals as
// subregion_performance does.
const (
	CountryMapPath  = "/country-map/"
	mapTitle        = "Country Map"
	mapEyebrow      = "Country Oversight"
	mapDescription  = "Where the country's delivery, backlog and money sit, and every school in the country portfolio under the Programme Lead and CCEO who hold it."
	mapCardTitle    = "Performance by Sub-Region ⓘ"
	mapCardSubtitle = "UBOS boundaries · sub-county detail on district zoom · Country-wide system data"
	aboutFigures    = "Planned counts every school visit, cluster meeting or cluster training planned for the financial year, including the ones already delivered; achieved counts those completed, shown as achieved/planned. Assigned to partner counts activities handed to a partner. Cluster sessions count in the district and sub-county the cluster is filed under."
)

// The words of the map card the browser fills in (regional_performance.html).
var mapCardWords = []string{
	"Loading district boundaries…", "The map could not load.", "Try again", "Sub-county detail unavailable Retry",
	"▲ Strongest", "▼ Weakest", "Too few confirmed assessments to rank interventions.", "Schools",
}

// The sub-region table's columns; its rows are the browser's.
var distributionColumns = []struct {
	label   string
	numeric bool
}{
	{"Sub-region", false}, {"Schools", true}, {"Clusters", true}, {"Visits planned", true}, {"Visits achieved", true},
	{"Meetings planned", true}, {"Meetings achieved", true}, {"Trainings planned", true}, {"Trainings achieved", true}, {"Partner", true},
}

// CountryMap builds /country-map/ and serves the cached country map data API.
type CountryMap struct {
	s     *Service
	cache *mapDataCache
}

// NewCountryMap is the Country Map over the portfolio service.
func NewCountryMap(s *Service) *CountryMap { return &CountryMap{s: s, cache: newMapDataCache()} }

// mapTotals is subregion_performance's totals line: the districts filed under
// a sub-region, the sub-regions they name, and the operating schools in them.
func mapTotals(ctx context.Context, db schooldirectory.Querier) (districts, subregions, schools int, err error) {
	err = db.QueryRow(ctx, `
SELECT (SELECT count(*) FROM district d WHERE d.sub_region_id IS NOT NULL),
  (SELECT count(DISTINCT sr.name) FROM district d JOIN sub_region sr ON sr.id = d.sub_region_id),
  (SELECT count(*) FROM school s JOIN district d ON d.id = s.district_id
     WHERE d.sub_region_id IS NOT NULL AND s.deleted_at IS NULL AND s.operational_status = ANY($1))`,
		rules.OperatingStatuses).Scan(&districts, &subregions, &schools)
	if err != nil {
		err = fmt.Errorf("oversightportfolio: counting the map's totals: %w", err)
	}
	return districts, subregions, schools, err
}

func panelOf(title, subtitle string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return block(&screensv1.PagePanel{Title: title, Subtitle: subtitle, Items: items})
}

// The work a sub-region's row counts (apps/analytics/plan_progress.py): a
// school's visits, and the meetings and trainings held for a whole cluster.
var (
	rowVisitTypes = []string{
		"school_visit", "follow_up_visit", "coaching_visit", "in_school_support", "donor_visit", "story_gathering_visit",
		"school_invitation", "social_visit", "training_follow_up_visit", "in_school_coaching_visit", "core_visit",
		"core_assessment_visit", "baseline_ssa_visit", "school_visit_ssa_collection", "partner_ssa_collection",
	}
	rowMeetingTypes  = []string{"cluster_meeting", "cluster_meeting_ssa_review"}
	rowTrainingTypes = []string{"cluster_training", "cluster_training_ssa_collection"}
	rowAchieved      = []string{
		"completed", "closed", "ia_verified", "accountant_confirmed", "salesforce_id_required", "awaiting_ia_verification",
		"submitted_to_pl", "evidence_accepted",
	}
)

// mapRows is the sub-region table: one row per sub-region, the most schools
// first. A school's work counts where the school is, a cluster's session
// where the cluster is.
func mapRows(ctx context.Context, db schooldirectory.Querier, fy string) ([]*screensv1.PageRow, error) {
	rows, err := db.Query(ctx, `
WITH place AS (
  SELECT d.id, sr.name FROM district d JOIN sub_region sr ON sr.id = d.sub_region_id
), work AS (
  SELECT COALESCE(s.district_id, c.district_id) AS district, a.status, a.activity_type, a.delivery_type
  FROM activity a
    LEFT JOIN school s ON s.id = a.school_id AND s.deleted_at IS NULL AND s.operational_status = ANY($1)
    LEFT JOIN cluster c ON c.id = a.cluster_id AND a.school_id IS NULL AND c.deleted_at IS NULL
  WHERE a.deleted_at IS NULL AND a.fy = $2 AND a.status = ANY($3) AND `+workcount.Dated("a")+`
), counted AS (
  SELECT district,
    count(*) FILTER (WHERE activity_type = ANY($5)) AS visits,
    count(*) FILTER (WHERE activity_type = ANY($5) AND status = ANY($4)) AS visits_done,
    count(*) FILTER (WHERE activity_type = ANY($6)) AS meetings,
    count(*) FILTER (WHERE activity_type = ANY($6) AND status = ANY($4)) AS meetings_done,
    count(*) FILTER (WHERE activity_type = ANY($7)) AS trainings,
    count(*) FILTER (WHERE activity_type = ANY($7) AND status = ANY($4)) AS trainings_done,
    count(*) FILTER (WHERE delivery_type = 'partner') AS partner
  FROM work WHERE district IS NOT NULL GROUP BY district
), schools AS (
  SELECT district_id, count(*) AS n FROM school WHERE deleted_at IS NULL AND operational_status = ANY($1) GROUP BY district_id
), clusters AS (
  SELECT district_id, count(*) AS n FROM cluster WHERE deleted_at IS NULL GROUP BY district_id
)
SELECT p.name, COALESCE(sum(s.n), 0)::int, COALESCE(sum(c.n), 0)::int, COALESCE(sum(w.visits), 0)::int, COALESCE(sum(w.visits_done), 0)::int,
  COALESCE(sum(w.meetings), 0)::int, COALESCE(sum(w.meetings_done), 0)::int, COALESCE(sum(w.trainings), 0)::int,
  COALESCE(sum(w.trainings_done), 0)::int, COALESCE(sum(w.partner), 0)::int
FROM place p LEFT JOIN schools s ON s.district_id = p.id LEFT JOIN clusters c ON c.district_id = p.id LEFT JOIN counted w ON w.district = p.id
GROUP BY p.name ORDER BY 2 DESC, p.name`,
		rules.OperatingStatuses, fy, workcount.Rules.Planned, rowAchieved, rowVisitTypes, rowMeetingTypes, rowTrainingTypes)
	if err != nil {
		return nil, fmt.Errorf("oversightportfolio: reading the sub-region table: %w", err)
	}
	defer rows.Close()
	out := []*screensv1.PageRow{}
	for rows.Next() {
		var name string
		n := make([]int, len(distributionColumns)-1)
		into := []any{&name}
		for i := range n {
			into = append(into, &n[i])
		}
		if err := rows.Scan(into...); err != nil {
			return nil, fmt.Errorf("oversightportfolio: reading a sub-region row: %w", err)
		}
		row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: name, Strong: true}}}
		for _, x := range n {
			row.Cells = append(row.Cells, &screensv1.PageCell{Text: strconv.Itoa(x)})
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// mapCard is the map card as the feed reads it. The old page's words are the
// browser's waiting lines and its table is empty until the browser fills it;
// with Go alone the waiting lines go and the table holds its rows.
func mapCard(ctx context.Context, db schooldirectory.Querier, fy string) ([]*screensv1.PageBlock, error) {
	districts, subregions, schools, err := mapTotals(ctx, db)
	if err != nil {
		return nil, err
	}
	columns := make([]*screensv1.PageColumn, 0, len(distributionColumns))
	empty := make([]*screensv1.PageCell, 0, len(distributionColumns))
	for _, c := range distributionColumns {
		columns = append(columns, &screensv1.PageColumn{Label: c.label, Numeric: c.numeric})
		empty = append(empty, &screensv1.PageCell{})
	}
	table := &screensv1.PageTable{Columns: columns, Rows: []*screensv1.PageRow{{Cells: empty}}}
	totals := fmt.Sprintf("%d districts · %d sub-regions · %d schools", districts, subregions, schools)
	about := panelOf("", "", &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Heading{Heading: "About these figures"}}, text(aboutFigures))
	if pagegate.DjangoAbsent(ctx) {
		if table.Rows, err = mapRows(ctx, db, fy); err != nil {
			return nil, err
		}
		table.Title, table.EmptyMessage = "Performance by Sub-Region", "No district is filed under a sub-region yet."
		return []*screensv1.PageBlock{panelOf("", "", text(totals+" · FY "+fy)), block(table), about}, nil
	}
	words := make([]*screensv1.PagePanelItem, 0, len(mapCardWords))
	for _, w := range mapCardWords {
		words = append(words, text(w))
	}
	return []*screensv1.PageBlock{
		panelOf(mapCardTitle, mapCardSubtitle),
		panelOf("", "", words...),
		panelOf("", "", text("Distribution by Sub-Region"), text(totals)),
		block(table), about,
	}, nil
}

// Build answers /country-map/ for a reader the page opens for; the feed
// refuses the others. The portfolio under the map is drawn only when it
// holds a school (has_portfolio).
func (c *CountryMap) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if path != CountryMapPath {
		return nil, false, nil
	}
	if myplan.FeedRefusesFormat(query) {
		return nil, true, pagegate.ErrNotAvailable
	}
	query, ok := passed(query)
	if !ok {
		return nil, false, nil
	}
	doors, known := rules.Doors[p.ActiveRole]
	if !known {
		return nil, false, nil
	}
	if !doors.MapFeedOpens || !doors.MapPage {
		return nil, true, pagegate.ErrNotAvailable
	}
	now := c.s.now()
	fy := pyStrip(query, "fy")
	if fy == "" {
		fy = schooldirectory.OperationalFY(now)
	}
	if !periodReadable(query, fy) {
		return nil, false, nil
	}
	v, years, err := c.s.read(ctx, p, doorsFor(p.ActiveRole), fy, query, now)
	if err != nil {
		return nil, true, err
	}
	v.base, v.country = CountryMapPath, true
	blocks, err := mapCard(ctx, c.s.db, fy)
	if err != nil {
		return nil, true, err
	}
	if v.totals().schools > 0 {
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Section{Section: "Country portfolio"}},
			stripBlock(v), filtersBlock(v, years))
		if len(v.p.leads) == 0 {
			blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Empty{Empty: emptyMessage}})
		}
		for _, l := range v.p.leads {
			blocks = append(blocks, leadBlock(l, pagegate.DjangoAbsent(ctx)))
			for _, o := range l.officers {
				blocks = append(blocks, officerBlocks(o, v.query, pagegate.DjangoAbsent(ctx))...)
			}
		}
	}
	return &screensv1.GetPageResponse{
		Header:  &screensv1.PageHeader{Eyebrow: mapEyebrow, Title: mapTitle, Description: mapDescription},
		Blocks:  blocks,
		WebPath: CountryMapPath,
	}, true, nil
}

// MapCard is the country map card (partials/analytics/regional_performance.html)
// as the feed reads it, for another page that draws it (the IA dashboard's
// Map view).
func MapCard(ctx context.Context, db schooldirectory.Querier, fy string) ([]*screensv1.PageBlock, error) {
	return mapCard(ctx, db, fy)
}
