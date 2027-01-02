package regional

import (
	"context"
	"net/url"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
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

// Zone is the time the pages speak in.
var Zone = zone

// None is what a page shows for nothing.
const None = none

// Paged is a table a page at a time.
func Paged(title, none string, columns []*screensv1.PageColumn, rows []*screensv1.PageRow, query url.Values, param string) *screensv1.PageBlock {
	return paged(title, none, columns, rows, query, param)
}

// PagedBy is a table a page at a time whose rows are made as they are shown.
func PagedBy(title, none string, columns []*screensv1.PageColumn, n int, row func(int) *screensv1.PageRow, query url.Values, param string) *screensv1.PageBlock {
	return pagedBy(title, none, columns, n, row, query, param)
}

// WholeTables marks a query whose tables are not cut into pages.
func WholeTables(q url.Values) { q.Set(wholeTables, "1") }

// Whole is whether WholeTables asked for every row.
func Whole(q url.Values) bool { return q.Has(wholeTables) }

// Today is the day in Kampala.
func (s *Service) Today() time.Time { return s.today() }

// DeliveredStatuses and NotInPlanStatuses are an activity's states the
// region counts as done, and as not planned.
func DeliveredStatuses() []string { return rules.Delivered }

// NotInPlanStatuses are those no figure of planned work counts.
func NotInPlanStatuses() []string { return rules.NotInPlan }

// CalledOffStatuses are those called off or never planned: work a list of
// what is still under way leaves out. Work a partner holds without a date is
// not among them.
func CalledOffStatuses() []string { return rules.CalledOff }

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

// ContractOf is a person's existing approved contract for a year.
func (s *Service) ContractOf(ctx context.Context, a orgstructure.Appointment, fy string) (allocations.Contract, error) {
	return s.contract(ctx, a, fy, s.today())
}

// MoneyByCountry is each country's budget in a year, in its own currency.
func (s *Service) MoneyByCountry(ctx context.Context, countries []string, fy string) (map[string]Money, error) {
	return s.money(ctx, countries, fy)
}

// Use is what was paid out of the approved envelope, or of what was asked
// for while none is approved.
func (m Money) Use() *float64 { return m.use() }

// LendingByCountry is each country's loans in a year.
func (s *Service) LendingByCountry(ctx context.Context, countries []string, fy string) (map[string]Lending, error) {
	return s.lending(ctx, countries, fy, s.now())
}

// ProgrammeByCountry is each country's programme in a year.
func (s *Service) ProgrammeByCountry(ctx context.Context, countries []string, fy string) (map[string]Programme, error) {
	return s.programme(ctx, countries, fy, s.today())
}

// TechnologyByCountry is each country's confirmed school technology.
func (s *Service) TechnologyByCountry(ctx context.Context, countries []string, fy string) (map[string]Technology, error) {
	return s.technology(ctx, countries, fy)
}

// OnlineByCountry is each country's online training.
func (s *Service) OnlineByCountry(ctx context.Context, countries []string, fy string) (map[string]Online, error) {
	return s.online(ctx, countries, fy)
}
