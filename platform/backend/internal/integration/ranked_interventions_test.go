//go:build integration

package integration

import (
	"reflect"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
)

// Many schools ranked from one reading are ranked as each is alone.
func TestSchoolsRankedTogetherAreRankedAsAlone(t *testing.T) {
	rows, err := gateway.Query(t.Context(), `SELECT id FROM school ORDER BY id LIMIT 700`)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	ids = slices.Insert(ids, 1, "no-such-school")
	for _, limit := range []int{1, -1} {
		order, ranked, some := []string{}, map[string][]activities.RankedIntervention{}, 0
		if err := activities.RankedInterventionsFor(t.Context(), gateway, ids, limit, func(id string, list []activities.RankedIntervention) {
			order, ranked[id] = append(order, id), list
		}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(order, ids) {
			t.Error("the schools were not handed over once each and in their order")
		}
		for _, id := range ids {
			alone, err := activities.RankedInterventions(t.Context(), gateway, id, limit)
			if err != nil {
				t.Fatal(err)
			}
			if len(alone) != len(ranked[id]) || len(alone) > 0 && !reflect.DeepEqual(alone, ranked[id]) {
				t.Errorf("school %s: %v together, %v alone", id, ranked[id], alone)
			}
			some += len(alone)
		}
		if some == 0 {
			t.Error("no school of the test data has a ranking: nothing was compared")
		}
	}
}
