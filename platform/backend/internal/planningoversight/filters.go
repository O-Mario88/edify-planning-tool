package planningoversight

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
)

// The page's own link filters (oversight_service.read_filters and
// apply_filters) and the Export drawer's periods, read by a page link.

// customPeriod is _period_filters' "custom" period.
const customPeriod = "custom"

// planFilters are the advanced filters on the query, blanks left out.
type planFilters map[string]string

func readFilters(q url.Values) planFilters {
	out := planFilters{}
	for _, key := range rules.TeamPlan.FilterKeys {
		v := last(q, key)
		// An Export drawer's kind of work is no activity type, and its
		// "all" no status.
		if v == "" || (key == "activity_type" && myplan.IsExportKind(v)) || (key == "status" && v == "all") {
			continue
		}
		out[key] = v
	}
	return out
}

// query is the filters as each link carries them on, "&key=value" in the
// filters' order.
func (f planFilters) query() string {
	out := strings.Builder{}
	for _, key := range rules.TeamPlan.FilterKeys {
		if v := f[key]; v != "" {
			out.WriteString("&" + key + "=" + url.QueryEscape(v))
		}
	}
	return out.String()
}

func (f planFilters) apply(items []*item, today time.Time) []*item {
	if len(f) == 0 {
		return items
	}
	out := []*item{}
	for _, it := range items {
		if f.keeps(it, today) {
			out = append(out, it)
		}
	}
	return out
}

func (f planFilters) keeps(it *item, today time.Time) bool {
	partnerID, project := "", ""
	if it.a != nil {
		partnerID, project = it.a.partner, it.a.projectID
	}
	partnerID = first(partnerID, it.partnerID)
	executor := "staff"
	if it.partner {
		executor = "partner"
	}
	for key, have := range map[string]string{"district_id": it.districtID, "activity_type": it.activityType,
		"executor_type": executor, "partner_id": partnerID, "status": first(it.assignmentStatus, it.status)} {
		if want := f[key]; want != "" && have != want {
			return false
		}
	}
	if want := f["risk"]; want != "" {
		keys := it.riskKeys(today)
		if (want == "any" && len(keys) == 0) || (want != "any" && !slices.Contains(keys, want)) {
			return false
		}
	}
	switch f["context"] {
	case "school":
		return it.schoolPK != ""
	case "cluster":
		return it.clusterID != ""
	case "project":
		return project != ""
	case "non_school":
		return it.schoolPK == "" && it.clusterID == ""
	}
	return true
}

// riskKeys are the risks the item carries: a hand-over the Partner has not
// dated has the Partner's alone.
func (it *item) riskKeys(today time.Time) []string {
	keys := []string{}
	if it.assignment != "" {
		if r, late := partnerNotScheduled(it.partnerName, it.ownerName, it.assigned, today); late {
			keys = append(keys, r.key)
		}
		return keys
	}
	for _, r := range risksFor(it, today) {
		keys = append(keys, r.key)
	}
	return keys
}

// pagePeriod is a page's period: the bar's own, or the Export drawer's
// months or dates where a link carries them.
type pagePeriod struct {
	partneroversight.Period
	// The custom period's first and last day, and how the page names it.
	from, to time.Time
	label    string
}

// readPagePeriod is _period_filters; ok is false as ReadPeriod's.
func readPagePeriod(q url.Values, now time.Time) (pagePeriod, bool) {
	per, ok := partneroversight.ReadPeriod(q, now)
	out := pagePeriod{Period: per}
	if !ok || !myplan.DrawerPeriodAsked(q) {
		return out, ok
	}
	out.Kind = "fy"
	if strings.EqualFold(last(q, "period_type"), "fy") {
		return out, true
	}
	fy, _ := strconv.Atoi(per.FY)
	from, to, custom := myplan.DrawerPeriod(q, fy)
	if !custom {
		return out, true // dates that do not read are the whole year
	}
	out.Kind, out.from, out.to = customPeriod, from, to
	layout := "02 Jan 2006"
	kind := strings.ToLower(last(q, "period_type"))
	if kind == "month_range" || (kind != "custom_dates" && last(q, "from_month") != "" && last(q, "to_month") != "") {
		layout = "Jan 2006"
	}
	out.label = from.Format(layout) + " – " + to.Format(layout)
	return out, true
}

// periodQuery is the period as the page's links carry it on.
func (p pagePeriod) query() string {
	out := "&period=" + p.Kind + "&fy=" + p.FY + "&week=" + p.Week + "&month=" + strconv.Itoa(p.Month) + "&quarter=" + p.Quarter
	for _, pair := range p.dates() {
		out += "&" + pair[0] + "=" + pair[1]
	}
	return out
}

// dates are the fields that keep a custom period on the page's links.
func (p pagePeriod) dates() [][2]string {
	if p.Kind != customPeriod {
		return nil
	}
	return [][2]string{{"period_type", "custom_dates"}, {"start_date", p.from.Format(time.DateOnly)}, {"end_date", p.to.Format(time.DateOnly)}}
}
