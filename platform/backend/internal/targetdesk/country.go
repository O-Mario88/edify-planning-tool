package targetdesk

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pydecimal"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teamperformance"
)

// Country targets on the Team Performance report
// (apps.team_performance.country_targets): Impact Assessment or Admin set
// each row's figure for the year, with a month-by-month split that must add
// up to it. One form saves every row; another holds one row's months apart.

func countryTargetRoutes() []desk.Route {
	return []desk.Route{{Path: teamperformance.SetCountryTargetsPath, Gate: teamperformance.CountryTargetsPath, Roles: []string{ia, admin},
		Denied: "Country targets are set by Impact Assessment or Admin.", Drawer: countryTargetsDrawer, Save: saveCountryTargets}}
}

// One row's fields: its annual figure and either twelve months or, in the
// form of every row, the twelve on one line.
func annualField(n int) string       { return "annual_" + strconv.Itoa(n) }
func monthsField(n int) string       { return "months_" + strconv.Itoa(n) }
func monthField(n, month int) string { return fmt.Sprintf("month_%d_%d", n, month) }
func figureInput(name, label, value string) *desk.Item {
	item := desk.Input("text", name, label, value, false)
	item.GetField().Placeholder = "Plan figure"
	return item
}

func countryTargetsDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	fy := teamperformance.TargetYear(c.Query.Get("fy"), c.Now)
	set, err := teamperformance.ReadCountryTargets(c, c.Q, fy)
	if err != nil {
		return nil, err
	}
	names := teamperformance.TargetMonths(fy, c.Now)
	if key := c.Query.Get("row"); key != "" {
		r, err := teamperformance.FindTargetRow(key)
		if err != nil {
			return nil, desk.Refuse("This report row was not found.")
		}
		x := set[key]
		items := []*desk.Item{desk.Line("Leave everything blank to use the " + homecountry.Name + " Master Priority Plan figure. Months are optional and must add up to the annual target."),
			figureInput(annualField(0), "Annual target", x.Annual)}
		for m, name := range names {
			value := ""
			if len(x.Months) == 12 {
				value = x.Months[m]
			}
			items = append(items, desk.Input("text", monthField(0, m+1), name, value, false))
		}
		return desk.Form(r.Name(), "Country target, FY "+fy, "Save Target", items...), nil
	}
	items := []*desk.Item{desk.Line("Leave a row blank to use the " + homecountry.Name + " Master Priority Plan figure. Months are optional: type or paste the twelve figures from " +
		names[0] + " to " + names[11] + ", separated by spaces. They must add up to the annual target.")}
	n := 0
	for _, section := range teamperformance.TargetSections() {
		items = append(items, desk.Heading(section.Name))
		for _, r := range section.Rows {
			x := set[r.Key]
			months := desk.Input("text", monthsField(n), r.Name()+": months", strings.Join(x.Months, " "), false)
			months.GetField().Placeholder = "No monthly split"
			items = append(items, figureInput(annualField(n), r.Name(), x.Annual), months)
			n++
		}
	}
	return desk.Form("Set All Targets", "Country targets, FY "+fy, "Save All Targets", items...), nil
}

// typedFigure is parse: a blank is no target.
func typedFigure(text string) (*pydecimal.Decimal, error) {
	clean := strings.TrimSpace(strings.ReplaceAll(text, ",", ""))
	if clean == "" {
		return nil, nil
	}
	d, err := pydecimal.Parse(clean)
	if err != nil {
		return nil, desk.Refuse("“%s” is not a number.", text)
	}
	return &d, nil
}

// typedMonths is the months of a row's one line.
func typedMonths(name, text string) ([]*pydecimal.Decimal, error) {
	parts := strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" ,;\t\n\r", r) })
	if len(parts) == 0 {
		return nil, nil
	}
	if len(parts) != 12 {
		return nil, desk.Refuse("%s: give all twelve months, or none. %d were given.", name, len(parts))
	}
	out := make([]*pydecimal.Decimal, 12)
	for i, part := range parts {
		var err error
		if out[i], err = typedFigure(part); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// cleanTarget is _clean: the annual figure and its months as they are kept.
func cleanTarget(name string, annual *pydecimal.Decimal, months []*pydecimal.Decimal) (*pydecimal.Decimal, map[string]string, error) {
	zero := pydecimal.Int(0)
	if annual != nil && annual.Cmp(zero) < 0 {
		return nil, nil, desk.Refuse("%s: a target cannot be negative.", name)
	}
	given := false
	for _, v := range months {
		given = given || v != nil
	}
	if !given {
		return annual, nil, nil
	}
	total, kept := zero, map[string]string{}
	for i, v := range months {
		x := zero
		if v != nil {
			x = *v
		}
		if x.Cmp(zero) < 0 {
			return nil, nil, desk.Refuse("%s: a month's target cannot be negative.", name)
		}
		total = total.Add(x)
		kept[strconv.Itoa(i+1)] = x.Quantize(-2).String()
	}
	if annual == nil {
		annual = &total
	} else if total.Cmp(*annual) != 0 {
		return nil, nil, desk.Refuse("%s: the months add up to %s, not the annual %s.", name, total.String(), annual.String())
	}
	return annual, kept, nil
}

func saveCountryTargets(c *desk.Call) (desk.Answer, error) {
	fy := teamperformance.TargetYear(c.Query.Get("fy"), c.Now)
	rows := []teamperformance.TargetRow{}
	one := c.Query.Get("row")
	if one != "" {
		r, err := teamperformance.FindTargetRow(one)
		if err != nil {
			return desk.Answer{}, desk.Refuse("This report row was not found.")
		}
		rows = append(rows, r)
	} else {
		for _, section := range teamperformance.TargetSections() {
			rows = append(rows, section.Rows...)
		}
	}
	changed := 0
	for n, r := range rows {
		typed, sent := c.Values[annualField(n)]
		if !sent {
			continue
		}
		annual, err := typedFigure(typed)
		if err != nil {
			return desk.Answer{}, err
		}
		var months []*pydecimal.Decimal
		if one == "" {
			months, err = typedMonths(r.Label, c.Values.Text(monthsField(n)))
		} else {
			for m := 1; m <= 12 && err == nil; m++ {
				var v *pydecimal.Decimal
				v, err = typedFigure(c.Values.Text(monthField(n, m)))
				months = append(months, v)
			}
		}
		if err != nil {
			return desk.Answer{}, err
		}
		did, err := setCountryTarget(c, fy, r, annual, months)
		if err != nil {
			return desk.Answer{}, err
		}
		if did {
			changed++
		}
	}
	return desk.Answer{Message: fmt.Sprintf("%s saved for FY %s.", plural(int64(changed), "country target"), fy),
		Redirect: teamperformance.CountryTargetsPath + "?fy=" + fy}, nil
}

// setCountryTarget is save for one row, and whether it changed.
func setCountryTarget(c *desk.Call, fy string, r teamperformance.TargetRow, annual *pydecimal.Decimal, months []*pydecimal.Decimal) (bool, error) {
	annual, kept, err := cleanTarget(r.Label, annual, months)
	if err != nil {
		return false, err
	}
	var id, was string
	var stored []byte
	found, err := c.One(`SELECT id, annual_target::text, monthly_targets FROM country_report_target WHERE fy = $1 AND key = $2 FOR UPDATE`,
		[]any{fy, r.Key}, &id, &was, &stored)
	if err != nil {
		return false, err
	}
	var before, after any
	var wasMonths map[string]string
	if found {
		if len(stored) > 0 {
			if err := json.Unmarshal(stored, &wasMonths); err != nil {
				return false, fmt.Errorf("targetdesk: the months of country target %s: %w", id, err)
			}
		}
		before = []any{was, monthsValue(wasMonths)}
	}
	if annual == nil {
		if !found {
			return false, nil
		}
		if _, err := c.Exec(`DELETE FROM country_report_target WHERE id = $1`, id); err != nil {
			return false, err
		}
	} else {
		figure := annual.Quantize(-2).String()
		if found && figure == was && sameMonths(kept, wasMonths) {
			return false, nil
		}
		after = []any{figure, monthsValue(kept)}
		var body []byte
		if kept != nil {
			if body, err = json.Marshal(kept); err != nil {
				return false, err
			}
		}
		if _, err := c.Exec(`INSERT INTO country_report_target (created_at, updated_at, id, fy, key, annual_target, monthly_targets, set_by_user_id, set_by_role)
VALUES ($1, $1, $2, $3, $4, $5::numeric, $6::jsonb, $7, $8)
ON CONFLICT (fy, key) DO UPDATE SET updated_at = EXCLUDED.updated_at, annual_target = EXCLUDED.annual_target,
  monthly_targets = EXCLUDED.monthly_targets, set_by_user_id = EXCLUDED.set_by_user_id, set_by_role = EXCLUDED.set_by_role`,
			c.Now, cuid.New(), fy, r.Key, figure, body, c.Person.UserID, c.Person.ActiveRole); err != nil {
			return false, err
		}
	}
	return true, c.Audit("team_performance.country_target_set", "CountryReportTarget", fy+":"+r.Key, map[string]any{"before": before, "after": after})
}

func monthsValue(m map[string]string) any {
	if m == nil {
		return nil
	}
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func sameMonths(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
