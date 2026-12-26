package admindesk

import (
	"strings"
	"unicode/utf8"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminpanel"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// placeLevel is a level a country's administrator adds to beside its
// districts. The right to write these tables is given in a new country's own
// database only (countrybuild); Uganda's has no such form.
type placeLevel struct {
	form string
	// parent and field name what the place is in; both are empty at the top.
	parent, field string
	word, above   func(adminpanel.Levels) string
	insert        string
}

var placeLevels = []placeLevel{
	{form: adminpanel.NewRegionForm, word: func(l adminpanel.Levels) string { return l.Region },
		insert: `INSERT INTO region (id, created_at, updated_at, name, country) VALUES ($1, $2, $2, $3, $4)`},
	{form: adminpanel.NewSubForm, parent: "district", field: "district_id", word: func(l adminpanel.Levels) string { return l.SubCounty }, above: func(l adminpanel.Levels) string { return l.District },
		insert: `INSERT INTO sub_county (id, created_at, updated_at, name, district_id, seeded) VALUES ($1, $2, $2, $3, $4, true)`},
	{form: adminpanel.NewParishForm, parent: "sub_county", field: "sub_county_id", word: func(l adminpanel.Levels) string { return l.Parish }, above: func(l adminpanel.Levels) string { return l.SubCounty },
		insert: `INSERT INTO parish (id, created_at, updated_at, name, sub_county_id) VALUES ($1, $2, $2, $3, $4)`},
}

func (l placeLevel) add(c *desk.Call) (desk.Answer, error) {
	levels, err := levelsOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	word := strings.ToLower(l.word(levels))
	name := strings.Join(strings.Fields(c.Values.Text("place_name")), " ")
	if name == "" {
		return desk.Answer{}, desk.Refuse("Enter the name of the %s.", word)
	}
	if utf8.RuneCountInString(name) > longestName {
		return desk.Answer{}, desk.Refuse("Use a name of at most %d characters.", longestName)
	}
	in, inside := homecountry.Name, homecountry.Name
	same := `SELECT name FROM region WHERE lower(name) = lower($1)`
	args := []any{name}
	if l.parent != "" {
		in = c.Values.Text(l.field)
		if found, err := c.One(`SELECT name FROM `+l.parent+` WHERE id = $1`, []any{in}, &inside); err != nil {
			return desk.Answer{}, err
		} else if !found {
			return desk.Answer{}, desk.Refuse("Choose a %s from the list.", strings.ToLower(l.above(levels)))
		}
		table := map[string]string{"district": "sub_county", "sub_county": "parish"}[l.parent]
		same, args = `SELECT name FROM `+table+` WHERE lower(name) = lower($1) AND `+l.field+` = $2`, append(args, in)
	}
	var there string
	if found, err := c.One(same, args, &there); err != nil {
		return desk.Answer{}, err
	} else if found {
		return desk.Answer{}, desk.Refuse("%s is already in %s.", there, inside)
	}
	if _, err := c.Exec(l.insert, cuid.New(), c.Now, name, in); err != nil {
		if unique(err) {
			return desk.Answer{}, desk.Refuse("%s is already in %s.", name, inside)
		}
		return desk.Answer{}, err
	}
	return desk.Answer{Message: name + " added to " + inside + "."}, nil
}

// districtFree refuses a second district of one name: the platform finds a
// district by its name alone (countrybuild.CleanPlaces).
func districtFree(c *desk.Call, name string) error {
	var there, region string
	if found, err := c.One(`SELECT d.name, r.name FROM district d JOIN region r ON r.id = d.region_id WHERE lower(d.name) = lower($1)`, []any{name}, &there, &region); err != nil {
		return err
	} else if found {
		return desk.Refuse("%s is already in %s. Give this one a different name.", there, region)
	}
	return nil
}

func levelsOf(c *desk.Call) (adminpanel.Levels, error) {
	words, err := c.Pairs(adminpanel.LevelsSQL)
	return adminpanel.LevelsOf(words), err
}

// inCountrysWords heads the districts' table with the country's own words, and
// adds the regions that have no district yet.
func inCountrysWords(c *desk.Call, table *screensv1.PageTable) error {
	levels, err := levelsOf(c)
	if err != nil {
		return err
	}
	table.Title, table.Columns = "Places", columns(levels.Region, levels.District, levels.SubCounty, "Type", "Actions")
	empty, err := desk.Column[string](c, `SELECT name FROM region r WHERE NOT EXISTS (SELECT 1 FROM district d WHERE d.region_id = r.id) ORDER BY name`)
	if err != nil {
		return err
	}
	for _, name := range empty {
		table.Rows = append(table.Rows, tableRow(nil, name, "None yet", "", ""))
	}
	return nil
}
