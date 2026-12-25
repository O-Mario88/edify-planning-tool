package schooldirectory

import (
	"context"
	"fmt"
	"strings"
)

const (
	lookupMin  = 2
	lookupMost = 25
)

// LookUp is ssa_manual_school_options_view's datalist: the operating schools
// in reach whose School ID starts with what was typed, or whose name holds
// it, as School ID and "name · district".
func LookUp(ctx context.Context, q Querier, s Scope, typed string) ([][2]string, error) {
	typed = strings.TrimSpace(typed)
	if len([]rune(typed)) < lookupMin {
		return nil, nil
	}
	like := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(typed)
	b := &sqlb{}
	b.and(operating)
	b.and(b.reach(s))
	b.and("(s.school_id ILIKE " + b.arg(like+"%") + " OR s.name ILIKE " + b.arg("%"+like+"%") + ")")
	rows, err := q.Query(ctx, `SELECT s.school_id, s.name, COALESCE((SELECT d.name FROM district d WHERE d.id = s.district_id), '')
FROM school s WHERE `+b.where()+fmt.Sprintf(` ORDER BY s.school_id LIMIT %d`, lookupMost), b.args...)
	if err != nil {
		return nil, fmt.Errorf("schooldirectory: looking schools up: %w", err)
	}
	defer rows.Close()
	out := [][2]string{}
	for rows.Next() {
		var code, name, district string
		if err := rows.Scan(&code, &name, &district); err != nil {
			return nil, fmt.Errorf("schooldirectory: looking schools up: %w", err)
		}
		if district != "" {
			name += " · " + district
		}
		out = append(out, [2]string{code, name})
	}
	return out, rows.Err()
}
