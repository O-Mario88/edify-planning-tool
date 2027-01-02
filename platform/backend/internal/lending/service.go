package lending

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loanrecords"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// The pages. Every address is the one the page always had, so an old link or
// notice still opens.
const (
	LoansPath    = "/loans"
	PartnersPath = "/loans/lenders"
	PartnerHome  = "/mfi-portal/dashboard"
	ReportsPath  = "/mfi-portal/reports"
	OfficerHome  = btpages.OverviewPath
)

const (
	roleBTO     = "BusinessTransformationOfficer"
	roleCCEO    = "CCEO"
	rolePL      = "Program Lead"
	roleIA      = "ImpactAssessment"
	roleLender  = "MfiPartnerAdmin"
	roleOfficer = "MfiLoanOfficer"

	permLoan    = "businessTransformation.loan.write"
	permPay     = "businessTransformation.repayment.write"
	permReverse = "businessTransformation.repayment.reverse"
	permConfirm = "businessTransformation.salesforce.confirm"
)

// overviewRoles are who read the country's lending overview: the page stood
// open, full of zeros, to roles with no part in it.
var overviewRoles = []string{roleBTO, "CountryDirector", "RegionalVicePresident", roleIA, "Admin"}

// Service draws the pages and makes their saves.
type Service struct {
	pool *pgxpool.Pool
	now  func() time.Time
	old  *btpages.Service
	// Records makes the Salesforce confirmation, with its own history.
	Records loanrecords.Desk
	// Others reads the figures of the countries kept in their own copies; nil
	// where there is only this one.
	Others Others
}

// NewService is the pages over pool.
func NewService(pool *pgxpool.Pool, now func() time.Time) *Service {
	return &Service{pool: pool, now: now, old: btpages.NewService(pool, now)}
}

// lender is whether a role lends.
func lender(role string) bool { return btportfolio.MfiUser(role) }

// seesMoney is whether a role reads a loan's amounts. A school's own field
// officer follows what the loan was for, not what the school owes.
func seesMoney(role string) bool { return role != roleCCEO && role != rolePL }

// Build answers the pages.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	path = strings.TrimSuffix(path, "/")
	switch path {
	case PartnerHome:
		if lender(p.ActiveRole) {
			return served(s.partnerHome(ctx, p))
		}
	case "/mfi-portal", "/mfi-portal/loans":
		if lender(p.ActiveRole) {
			to := PartnerHome
			if path != "/mfi-portal" {
				to = LoansPath
			}
			return &screensv1.GetPageResponse{Redirect: to}, true, nil
		}
	case ReportsPath:
		if lender(p.ActiveRole) {
			return served(s.reports(ctx, p, query))
		}
	case btpages.OverviewPath, btpages.WorkspacePath:
		if p.ActiveRole == roleBTO && path == btpages.OverviewPath {
			return served(s.officerHome(ctx, p))
		}
		// The overview is about money. A school's officer follows the loans of
		// their own schools.
		if p.ActiveRole == roleCCEO {
			return &screensv1.GetPageResponse{Redirect: LoansPath}, true, nil
		}
		if !slices.Contains(overviewRoles, p.ActiveRole) {
			return nil, true, pagegate.ErrNotAvailable
		}
	case btpages.FinancePath, btpages.GovernmentPath:
		// The officer asks, the school's own officer and lead act, and Impact
		// Assessment confirms what was seen.
		if !asks(p.ActiveRole) && !plans(p.ActiveRole) && (p.ActiveRole != roleIA || path == btpages.FinancePath) {
			return nil, true, pagegate.ErrNotAvailable
		}
		if path == btpages.FinancePath {
			return served(s.financePage(ctx, p, query))
		}
		return served(s.requirementsPage(ctx, p, query))
	case QuarterPath:
		return served(s.quarterPage(ctx, p, query))
	case LoansPath:
		if !btportfolio.Opens(p.ActiveRole, LoansPath) {
			return nil, true, pagegate.ErrNotAvailable
		}
		return served(s.register(ctx, p, query))
	case PartnersPath:
		if !oversees(p.ActiveRole) {
			return nil, true, pagegate.ErrNotAvailable
		}
		return served(s.partners(ctx, p))
	}
	if id, ok := strings.CutPrefix(path, PartnersPath+"/"); ok && !strings.Contains(id, "/") {
		if !oversees(p.ActiveRole) && !lender(p.ActiveRole) {
			return nil, true, pagegate.ErrNotAvailable
		}
		return served(s.partner(ctx, p, id))
	}
	if id, ok := strings.CutPrefix(path, LoansPath+"/"); ok && !strings.ContainsAny(id, "/.") {
		return served(s.loan(ctx, p, id, query))
	}
	return nil, false, nil
}

// oversees is who reads every lender side by side.
func oversees(role string) bool {
	return slices.Contains([]string{roleBTO, "CountryDirector", "RegionalVicePresident", roleIA}, role)
}

func served(page *screensv1.GetPageResponse, err error) (*screensv1.GetPageResponse, bool, error) {
	return page, true, err
}

// one is one loan the reader may see.
func (s *Service) one(ctx context.Context, p auth.Principal, id string) (Loan, bool, error) {
	list, err := Read(ctx, s.pool, p, s.now(), func(a *btportfolio.Args) string { return " AND l.id = " + a.Add(id) })
	if err != nil || len(list) == 0 {
		return Loan{}, false, err
	}
	return list[0], true, nil
}

func button(key, label, href string, primary bool) *screensv1.PageAction {
	return &screensv1.PageAction{Key: key, Label: label, Href: href, Primary: primary, Enabled: true, Drawer: true}
}

func open(label, href string) *screensv1.PageAction {
	return &screensv1.PageAction{Key: "open", Label: label, Href: href, Enabled: true}
}

func place(l Loan) string {
	if l.District == "" {
		return homecountry.Name
	}
	return l.District
}

func day(t *time.Time) string { return desk.DayText(t) }
