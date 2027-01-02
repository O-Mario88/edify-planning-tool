package adminpanel

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closedschools"
)

// Levels are a country's own words for its four levels of place.
type Levels struct{ Region, District, SubCounty, Parish string }

// LevelsSQL reads the words this copy's country was added with, for LevelsOf.
const LevelsSQL = `SELECT canonical_type, local_label FROM country_registry.admin_unit_type WHERE effective_to IS NULL AND local_label <> ''`

// LevelsOf are the country's words, or the platform's where it gave none.
func LevelsOf(rows [][2]string) Levels {
	l := Levels{"Region", "District", "Sub-county", "Parish"}
	at := map[string]*string{"region": &l.Region, "district": &l.District, "sub_county": &l.SubCounty, "parish": &l.Parish}
	for _, r := range rows {
		if word := at[r[0]]; word != nil {
			*word = r[1]
		}
	}
	return l
}

// placesBlocks are the country's places by region, and a form to add to
// each level.
func (s *Service) placesBlocks(ctx context.Context, regions []region) ([]*screensv1.PageBlock, error) {
	rows, err := s.db.Query(ctx, LevelsSQL)
	if err != nil {
		return nil, fmt.Errorf("adminpanel: reading the levels: %w", err)
	}
	words, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (w [2]string, err error) { return w, r.Scan(&w[0], &w[1]) })
	if err != nil {
		return nil, fmt.Errorf("adminpanel: reading the levels: %w", err)
	}
	levels := LevelsOf(words)
	type sub struct{ id, name, district string }
	rows, err = s.db.Query(ctx, `SELECT s.id, s.name, d.name FROM sub_county s JOIN district d ON d.id = s.district_id ORDER BY d.name, d.id, s.name, s.id`)
	if err != nil {
		return nil, fmt.Errorf("adminpanel: reading the sub-counties: %w", err)
	}
	subs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x sub, err error) { return x, r.Scan(&x.id, &x.name, &x.district) })
	if err != nil {
		return nil, fmt.Errorf("adminpanel: reading the sub-counties: %w", err)
	}
	under := map[string][]string{}
	for _, x := range subs {
		under[x.district] = append(under[x.district], closedschools.Collapse(x.name))
	}
	rows, err = s.db.Query(ctx, `SELECT d.id, d.name, r.name FROM district d JOIN region r ON r.id = d.region_id ORDER BY r.name, d.name, d.id`)
	if err != nil {
		return nil, fmt.Errorf("adminpanel: reading the districts: %w", err)
	}
	pick := func(level string) []*screensv1.DrawerOption {
		return []*screensv1.DrawerOption{{Value: "", Label: "Choose a " + strings.ToLower(level)}}
	}
	inRegion, inDistrict, inSub := pick(levels.Region), pick(levels.District), pick(levels.SubCounty)
	var id, name, of string
	if _, err := pgx.ForEachRow(rows, []any{&id, &name, &of}, func() error {
		inDistrict = append(inDistrict, &screensv1.DrawerOption{Value: id, Label: closedschools.Collapse(name) + ", " + closedschools.Collapse(of)})
		return nil
	}); err != nil {
		return nil, fmt.Errorf("adminpanel: reading the districts: %w", err)
	}
	for _, x := range subs {
		inSub = append(inSub, &screensv1.DrawerOption{Value: x.id, Label: closedschools.Collapse(x.name) + ", " + closedschools.Collapse(x.district)})
	}
	// internal/admindesk puts its table, with each place's menu, over this list.
	var listed []*screensv1.PagePanelItem
	for _, r := range regions {
		inRegion = append(inRegion, &screensv1.DrawerOption{Value: r.id, Label: closedschools.Collapse(r.name)})
		listed = append(listed, text(closedschools.Collapse(r.name)))
		for _, d := range r.districts {
			line := closedschools.Collapse(d)
			if names := under[d]; len(names) > 0 {
				line += ": " + strings.Join(names, ", ")
			}
			listed = append(listed, text(line))
		}
	}
	blocks := []*screensv1.PageBlock{titled(DistrictsTitle, listed...)}
	form := func(key, name, level, parent, field string, options []*screensv1.DrawerOption) *screensv1.PageBlock {
		word := strings.ToLower(level)
		items := []*screensv1.PageFormItem{}
		add := func(f *screensv1.DrawerField) {
			items = append(items, &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Field{Field: f}})
		}
		if field != "" {
			add(&screensv1.DrawerField{Name: field, Label: parent, Kind: "select", Required: true, Options: options})
		}
		add(&screensv1.DrawerField{Name: name, Label: level + " name", Kind: "text", Required: true})
		return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: &screensv1.PageForm{Title: "Add a " + word, SubmitLabel: "Add " + word, Key: key, Items: items}}}
	}
	blocks = append(blocks, form(NewRegionForm, "place_name", levels.Region, "", "", nil), form(NewDistrictForm, "district_name", levels.District, levels.Region, "region_id", inRegion))
	if len(inDistrict) > 1 {
		blocks = append(blocks, form(NewSubForm, "place_name", levels.SubCounty, levels.District, "district_id", inDistrict))
	}
	if len(inSub) > 1 {
		blocks = append(blocks, form(NewParishForm, "place_name", levels.Parish, levels.SubCounty, "sub_county_id", inSub))
	}
	return blocks, nil
}
