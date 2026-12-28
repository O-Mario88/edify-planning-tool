package regional

import (
	"net/url"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// The drawings and wordings the EdTech pages (internal/edtech) share with
// the region's, so that a figure reads the same on both.

// Metric is a figure of a strip.
type Metric = screensv1.PageMetric

// Drawings.
var (
	Note     = note
	Strip    = strip
	MetricOf = metric
	Col      = col
	Num      = num
	Cell     = cell
	Link     = link
	Badge    = badge
	RowOf    = row
	Table    = table
	Bars     = bars
	Series   = series
	ShareOf  = share
	Percent  = percent
	Decimal  = decimal
	MoneyOf  = money
	Of       = of
	Count    = count
	Big      = big
	When     = when
	Plural   = plural
	OrNone   = orNone
	SheetOf  = sheetOf
)

// None is what a page shows for nothing.
const None = none

// Paged is a table a page at a time.
func Paged(title, none string, columns []*screensv1.PageColumn, rows []*screensv1.PageRow, query url.Values, param string) *screensv1.PageBlock {
	return paged(title, none, columns, rows, query, param)
}

// WholeTables marks a query whose tables are not cut into pages.
func WholeTables(q url.Values) { q.Set(wholeTables, "1") }

// Whole is whether WholeTables asked for every row.
func Whole(q url.Values) bool { return q.Has(wholeTables) }

// Today is the day in Kampala.
func (s *Service) Today() time.Time { return s.today() }

// DeliveredStatuses and NotInPlanStatuses are an activity's states the
// region counts as done, and as no longer planned.
func DeliveredStatuses() []string { return rules.Delivered }

// NotInPlanStatuses are those no longer planned.
func NotInPlanStatuses() []string { return rules.NotInPlan }

// VerifiedStatuses are those Impact Assessment has verified, and
// NotStartedStatuses those planned and not begun.
func VerifiedStatuses() []string { return rules.Verified }

// NotStartedStatuses are those planned and not begun.
func NotStartedStatuses() []string { return rules.NotStarted }

// TrainingTypes and VisitTypes are the activities that are a training, and a
// visit to a school.
func TrainingTypes() []string { return rules.Training }

// VisitTypes are the activities that are a visit to a school.
func VisitTypes() []string { return rules.Visits }

// Forget drops the figures kept, so that whoever just saved one reads it.
func (s *Service) Forget() {
	s.memo.Lock()
	s.memo.list = nil
	s.memo.Unlock()
}
