package teamperformance

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageheader"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The Country Targets page (country_targets_view): what Impact Assessment or
// Admin set for each report row. The page reads; its forms are targetdesk's.
const (
	CountryTargetsPath    = "/team-performance/country-targets/"
	SetCountryTargetsPath = "/team-performance/country-targets/set"
)

// TargetRow is one report row that may carry a country target.
type TargetRow struct{ Key, Label, Unit string }

// Name is the row as the page names it, its unit beside it.
func (r TargetRow) Name() string {
	if r.Unit == "" || r.Unit == "schools" {
		return r.Label
	}
	return r.Label + " (" + r.Unit + ")"
}

// TargetSection is a part of the report and its rows.
type TargetSection struct {
	Name string
	Rows []TargetRow
}

// CountryTarget is what is set for a row, as the page writes the figures.
// Months holds twelve figures from October, or none.
type CountryTarget struct {
	Annual string
	Months []string
	Source string
}

// TargetSections is _target_rows: the Weekly Report's rows by section, then
// the Strategic Milestones, less the SSA score, which is an average.
func TargetSections() []TargetSection {
	out := []TargetSection{}
	for _, name := range rules.Sections {
		section := TargetSection{Name: name}
		for _, m := range rules.Measures {
			if m.Section == name && m.Weekly {
				section.Rows = append(section.Rows, TargetRow{m.Key, m.Label, m.Unit})
			}
		}
		out = append(out, section)
	}
	milestones := TargetSection{Name: "Strategic Milestones"}
	for _, r := range rules.Strategic {
		if r.Kind == rules.StrategicKinds.Score {
			continue
		}
		unit := ""
		if r.Kind == rules.StrategicKinds.Rate {
			unit = "%"
		}
		milestones.Rows = append(milestones.Rows, TargetRow{r.Key, r.Title + " · " + r.Mode, unit})
	}
	return append(out, milestones)
}

// MaySetCountryTargets is country_targets.may_set.
func MaySetCountryTargets(role string) bool { _, ok := rules.Setters[role]; return ok }

// ReadCountryTargets is country_targets.load, by row.
func ReadCountryTargets(ctx context.Context, db schooldirectory.Querier, fy string) (map[string]CountryTarget, error) {
	b := &targetBook{fy: fy, country: map[string]countryTarget{}}
	if err := b.loadCountry(ctx, db); err != nil {
		return nil, err
	}
	out := make(map[string]CountryTarget, len(b.country))
	for key, t := range b.country {
		x := CountryTarget{Annual: plainFigure(t.annual), Source: t.source}
		if t.months != nil {
			for m := 1; m <= 12; m++ {
				x.Months = append(x.Months, plainFigure(t.months.by[m]))
			}
		}
		out[key] = x
	}
	return out, nil
}

func plainFigure(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// TargetYear is the fiscal year asked for, as the report reads it.
func TargetYear(asked string, now time.Time) string {
	return resolvePeriod(asked, "", "", "", "", localToday(now)).fy
}

// TargetMonths names the twelve months from October.
func TargetMonths(fy string, now time.Time) []string {
	out := []string{}
	for _, o := range resolvePeriod(fy, "", "", "", "", localToday(now)).monthOptions() {
		out = append(out, string([]rune(o[1])[:3]))
	}
	return out
}

// countryTargets draws the page.
func (s *Service) countryTargets(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	if !MaySetCountryTargets(p.ActiveRole) || !rules.Doors[p.ActiveRole].OpenURL {
		return nil, ErrNotAvailable
	}
	now := s.now()
	fy := TargetYear(query.Get("fy"), now)
	set, err := ReadCountryTargets(ctx, s.db, fy)
	if err != nil {
		return nil, err
	}
	link := SetCountryTargetsPath + "?fy=" + url.QueryEscape(fy)
	page := &screensv1.GetPageResponse{WebPath: CountryTargetsPath, Header: &screensv1.PageHeader{Eyebrow: eyebrow, Title: "Country Targets",
		Description: "The country's targets on every Team Performance tab, set by Impact Assessment or Admin. Leave a row blank to use the " + homecountry.Name + " Master Priority Plan figure; months are optional and must add up to the annual target.",
		Actions: []*screensv1.PageAction{
			{Key: "button", Label: "Set All Targets", Primary: true, Enabled: true, Drawer: true, Href: link},
			pageheader.Link("Back to the report", Path+"?fy="+fy)}}}
	years := slices.Clone(schooldirectory.FYOptions(now))
	slices.Sort(years)
	slices.Reverse(years)
	options := []option{}
	for _, y := range years {
		options = append(options, option{y, "FY " + y})
	}
	page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{
		Filters: []*screensv1.PageFilter{selectFilter("fy", "Fiscal year", fy, options)}}}})
	months := TargetMonths(fy, now)
	for _, section := range TargetSections() {
		t := &screensv1.PageTable{Title: section.Name}
		for _, label := range slices.Concat([]string{"Report Row", "Annual Target"}, months, []string{"Set By", "Action"}) {
			t.Columns = append(t.Columns, &screensv1.PageColumn{Label: label})
		}
		for _, r := range section.Rows {
			x := set[r.Key]
			row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: r.Name(), Strong: true}, {Text: orDash(x.Annual)}}}
			for m := range months {
				text := "—"
				if len(x.Months) == 12 {
					text = x.Months[m]
				}
				row.Cells = append(row.Cells, &screensv1.PageCell{Text: text})
			}
			source := x.Source
			if source == "" {
				source = "Plan"
			}
			row.Cells = append(row.Cells, &screensv1.PageCell{Text: source}, &screensv1.PageCell{Actions: []*screensv1.PageAction{{
				Key: "button", Label: "Set", Enabled: true, Drawer: true, Href: link + "&row=" + url.QueryEscape(r.Key)}}})
			t.Rows = append(t.Rows, row)
		}
		page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}})
	}
	return page, nil
}

// isCountryTargets is whether path is the Country Targets page.
func isCountryTargets(path string) bool {
	return strings.TrimSuffix(path, "/") == strings.TrimSuffix(CountryTargetsPath, "/")
}

var errNoTarget = errors.New("teamperformance: no such report row")

// FindTargetRow is the row a key names.
func FindTargetRow(key string) (TargetRow, error) {
	for _, section := range TargetSections() {
		for _, r := range section.Rows {
			if r.Key == key {
				return r, nil
			}
		}
	}
	return TargetRow{}, errNoTarget
}
