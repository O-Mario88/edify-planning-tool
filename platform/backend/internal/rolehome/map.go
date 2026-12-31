package rolehome

import (
	"context"
	"strconv"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/oversightportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
)

// mapView is the country's figures by sub-region. The drawn map, which plots
// every school, stays with the roles oversightportfolio.CanReadMapData names.
const mapView = "map"

// CountryMap is the country's figures by sub-region and district.
type CountryMap interface {
	MapData(ctx context.Context, fy string) (*oversightportfolio.MapDataResponse, error)
}

func regionTable(ctx context.Context, source CountryMap, fy string) (*screensv1.PageBlock, error) {
	data, err := source.MapData(ctx, fy)
	if err != nil {
		return nil, err
	}
	table := pagedraw.Table("Delivery by sub-region", "No school is recorded in a sub-region yet.", "Sub-region", "Districts", "Schools", "Core",
		"Champions", "Planned", "Completed", "Reached", "Average SSA")
	table.Subtitle = "FY " + data.FY + ", every operating school in the country"
	for _, c := range table.Columns[1:] {
		c.Numeric = true
	}
	for _, r := range data.SubRegions {
		table.Rows = append(table.Rows, pagedraw.Row(r.Name, count(r.Districts), count(r.Schools), count(r.Core), count(r.Champions),
			count(r.ActivitiesPlanned), count(r.ActivitiesCompleted), strconv.Itoa(r.CoveragePct)+"%", average(r.AvgSSA)))
	}
	return pagedraw.Block(table), nil
}

func average(value *float64) string {
	if value == nil {
		return "—"
	}
	return strconv.FormatFloat(*value, 'f', 1, 64)
}
