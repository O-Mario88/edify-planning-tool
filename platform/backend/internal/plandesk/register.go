package plandesk

import (
	"slices"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

const (
	registerSearchMin = 2
	registerSearchMax = 80
)

type found struct{ ID, Name, Code, District, Cluster string }

// registerSearch is register_school_search_view: the operating schools the
// attendance register may add, wherever they are.
func (s *Service) registerSearch(c *desk.Call, value string) (desk.Choices, error) {
	asked := []rune(strings.TrimSpace(value))
	if len(asked) < registerSearchMin {
		return nil, nil
	}
	query := string(asked[:min(len(asked), registerSearchMax)])
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query) + "%"
	schools, err := desk.Rows[found](c, `SELECT s.id, s.name, COALESCE(s.school_id, ''), COALESCE(d.name, ''), COALESCE(k.name, 'no cluster')
  FROM school s LEFT JOIN district d ON d.id = s.district_id LEFT JOIN cluster k ON k.id = s.cluster_id
 WHERE s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened')
   AND (s.name ILIKE $1 OR s.school_id ILIKE $1 OR UPPER(s.salesforce_account_id) = UPPER($2)) ORDER BY s.name LIMIT 8`, like, query)
	if err != nil {
		return nil, err
	}
	var out desk.Choices
	for _, x := range schools {
		out = append(out, [2]string{x.ID, strings.Join(slices.DeleteFunc([]string{x.Name, x.Code, x.District, x.Cluster}, func(part string) bool { return part == "" }), " · ")})
	}
	return out, nil
}

// Offer registers the choices the plan drawers reload.
func (s *Service) Offer(d *desk.Desk) {
	d.Offer("/my-plan/register-school-search", planGate, s.registerSearch)
}
