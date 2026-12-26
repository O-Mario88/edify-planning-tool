package bulkcompletion

import (
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// period is the days an export of planned work covers, on Edify's financial
// calendar (1 October to 30 September).
type period struct {
	kind, fy, label, quarter string
	month                    int
	start, end               time.Time // end is included
}

var (
	periodKinds = [][2]string{{"month", "Month"}, {"range", "Date range"}, {"quarter", "Quarter"}, {"fy", "Financial year"}}
	quarters    = []string{"Q1", "Q2", "Q3", "Q4"}
)

func firstOf(fy, month int) time.Time {
	if month >= 10 {
		fy--
	}
	return time.Date(fy, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
}

// readPeriod is the period a query chooses, this month when it chooses none;
// the error says why one cannot be read.
func readPeriod(q url.Values, today time.Time) (period, error) {
	text := func(name string) string { return strings.TrimSpace(q.Get(name)) }
	p := period{kind: strings.ToLower(text("period")), fy: text("fy")}
	if p.kind == "" {
		p.kind = "month"
	}
	if !slices.ContainsFunc(periodKinds, func(k [2]string) bool { return k[0] == p.kind }) {
		return p, errors.New("Choose a month, a date range, a quarter or a financial year.")
	}
	if p.kind == "range" {
		return readRange(p, text("start"), text("end"))
	}
	if p.fy == "" {
		p.fy = schooldirectory.FYOfDay(today)
	}
	year, err := strconv.Atoi(p.fy)
	if err != nil || len(p.fy) != 4 || year < 2000 {
		return p, errors.New("Choose a financial year such as FY 2027.")
	}
	through := func(months int) { p.end = p.start.AddDate(0, months, -1) }
	switch p.kind {
	case "month":
		p.month = int(today.Month())
		if raw := text("month"); raw != "" {
			if p.month, err = strconv.Atoi(raw); err != nil || p.month < 1 || p.month > 12 {
				return p, errors.New("Choose a month from October to September.")
			}
		}
		p.start = firstOf(year, p.month)
		through(1)
		p.label = p.start.Format("January 2006")
	case "quarter":
		if p.quarter = strings.ToUpper(text("quarter")); p.quarter == "" {
			p.quarter = quarters[(int(today.Month())+2)%12/3]
		}
		at := slices.Index(quarters, p.quarter)
		if at < 0 {
			return p, errors.New("Choose a quarter: Q1, Q2, Q3 or Q4.")
		}
		p.start = firstOf(year, 10).AddDate(0, 3*at, 0)
		through(3)
		p.label = p.quarter + " FY " + p.fy + " (" + p.start.Format("Jan") + " to " + p.end.Format("Jan 2006") + ")"
	default:
		p.start = firstOf(year, 10)
		through(12)
		p.label = "FY " + p.fy + " (" + p.start.Format(dayWords) + " to " + p.end.Format(dayWords) + ")"
	}
	return p, nil
}

func readRange(p period, from, to string) (period, error) {
	var err, wrong error
	p.start, err = time.Parse(time.DateOnly, from)
	p.end, wrong = time.Parse(time.DateOnly, to)
	switch {
	case err != nil || wrong != nil:
		return p, errors.New("Give a start date and an end date.")
	case p.start.After(p.end):
		return p, errors.New("The start date is after the end date.")
	case p.end.Sub(p.start) >= 366*24*time.Hour:
		return p, errors.New("Choose a date range of one year or less.")
	}
	p.fy, p.label = schooldirectory.FYOfDay(p.start), p.start.Format(dayWords)+" to "+p.end.Format(dayWords)
	return p, nil
}

// query chooses this period again.
func (p period) query() url.Values {
	if p.kind == "range" {
		return url.Values{"period": {"range"}, "start": {p.start.Format(time.DateOnly)}, "end": {p.end.Format(time.DateOnly)}}
	}
	q := url.Values{"period": {p.kind}, "fy": {p.fy}}
	if p.month > 0 {
		q.Set("month", strconv.Itoa(p.month))
	}
	if p.quarter != "" {
		q.Set("quarter", p.quarter)
	}
	return q
}
