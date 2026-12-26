//go:build integration

package countrybuild_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countrybuild"
)

const lists = "../../../web/src/data/places"

type list struct {
	Levels [4]string
	Places json.RawMessage
}

func (l list) lines(t *testing.T) []countrybuild.Place {
	t.Helper()
	var out []countrybuild.Place
	var walk func(raw json.RawMessage, path []string)
	walk = func(raw json.RawMessage, path []string) {
		var names []string
		if json.Unmarshal(raw, &names) == nil {
			for _, name := range names {
				at := append(append([]string{}, path...), name)
				at = append(at, "", "")
				out = append(out, countrybuild.Place{Region: at[0], District: at[1], SubCounty: at[2], Parish: at[3]})
			}
			return
		}
		var under map[string]json.RawMessage
		if err := json.Unmarshal(raw, &under); err != nil {
			t.Fatal(err)
		}
		for name, below := range under {
			walk(below, append(append([]string{}, path...), name))
		}
	}
	walk(l.Places, nil)
	return out
}

// Every ready-made list the form fills in (scripts/build_country_places.py)
// makes a country's database with every place of it.
func TestEveryReadyMadeListMakesACountry(t *testing.T) {
	b := server(t)
	files, err := filepath.Glob(lists + "/*.json")
	if err != nil || len(files) != 10 {
		t.Fatalf("%d lists: %v", len(files), err)
	}
	drop(t, b, "ZX")
	t.Cleanup(func() { drop(t, b, "ZX") })
	for _, file := range files {
		t.Run(strings.TrimSuffix(filepath.Base(file), ".json"), func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var l list
			if err := json.Unmarshal(raw, &l); err != nil {
				t.Fatal(err)
			}
			s := spec("ZX", "Listland", "ZXD")
			s.Levels = countrybuild.Levels{Region: l.Levels[0], District: l.Levels[1], SubCounty: l.Levels[2], Parish: l.Levels[3]}
			s.Places = l.lines(t)
			s.Settings.HeadOfficeDistricts = []string{s.Places[0].District}
			want := [4]map[string]bool{{}, {}, {}, {}}
			for _, p := range s.Places {
				path := ""
				for i, name := range []string{p.Region, p.District, p.SubCounty, p.Parish} {
					if path += "/" + name; name != "" {
						want[i][path] = true
					}
				}
			}
			if _, err := b.Build(context.Background(), s, password, func(string) {}); err != nil {
				t.Fatal(err)
			}
			conn := open(t, adminURL(b, "ZX"))
			got := one[string](t, conn, `SELECT concat_ws(' ', (SELECT count(*) FROM region), (SELECT count(*) FROM district), (SELECT count(*) FROM sub_county), (SELECT count(*) FROM parish))`)
			if w := fmt.Sprintf("%d %d %d %d", len(want[0]), len(want[1]), len(want[2]), len(want[3])); got != w {
				t.Errorf("the database has %s places, the list %s", got, w)
			}
			_ = conn.Close(context.Background())
			drop(t, b, "ZX")
		})
	}
}
