// Package orgstructure is the regional organization: which region a country
// is in, who holds which position over what, who reports to whom, and what
// each holder may see and do. Every regional page, task and priority asks
// Resolve; none decides access for itself
// (docs/migration/192-rvp-direct-reports.md).
//
// Four things are kept apart: the direct supervisor (who a person reports
// to), the functional supervisor (whose work they oversee without managing
// them), lent authority (a delegation, which ends on its day) and access (a
// position's permissions over its own countries). A person holds a position
// only when an administrator appointed them to it: holding an account role
// alone gives nobody a region.
package orgstructure

import "slices"

// Permissions over a region or some of its countries. An administrator can
// give or take any of them from a position or from one holder.
const (
	Overview        = "regional.overview"
	DirectReports   = "regional.direct_reports"
	Countries       = "regional.countries"
	Priorities      = "regional.priorities"
	PrioritiesSet   = "regional.priorities_set"
	WorkPlan        = "regional.work_plan"
	Performance     = "regional.performance"
	Programs        = "regional.programs"
	ProgramsLead    = "regional.programs_lead"
	HumanResources  = "regional.hr"
	HRSensitive     = "regional.hr_sensitive"
	Business        = "regional.business"
	EdTech          = "regional.edtech"
	EdTechManage    = "regional.edtech_manage"
	EdTechApprove   = "regional.edtech_approve"
	OnlineTraining  = "regional.online"
	OnlineManage    = "regional.online_manage"
	Meetings        = "regional.meetings"
	Budget          = "regional.budget"
	Reports         = "regional.reports"
	TasksAssign     = "regional.tasks_assign"
	Recommend       = "regional.recommend"
	StructureView   = "regional.structure"
	StructureManage = "regional.structure_manage"
)

// elsewhere are what a position over a whole region reads in another region
// an administrator granted the person. Without a grant a regional role reads
// its own region only (owner, 30 December 2026: "Own region, exceptions by
// grant", in place of the rule of 25 December). Setting priorities, tasks and
// sessions, people's own results and named HR records never leave the region
// the person is appointed to.
var elsewhere = []string{Countries, WorkPlan, Programs, HumanResources, Business, EdTech, OnlineTraining, Budget, Reports}

// Permission is one, and what it lets a person do.
type Permission struct{ Key, Label, Help string }

// Permissions lists them for the administrator's form.
var Permissions = []Permission{
	{Overview, "Regional dashboard", "The region's headline figures"},
	{DirectReports, "Direct reports", "Every direct report's priorities, work and performance"},
	{Countries, "Country overview", "Each country's programme, plan and budget figures"},
	{Priorities, "Regional priorities", "The region's priorities and progress"},
	{PrioritiesSet, "Set regional priorities", "Assign priority targets to direct reports"},
	{WorkPlan, "Regional work plan", "Planned and delivered work by country"},
	{Performance, "Regional performance", "The weighted regional performance"},
	{Programs, "Program oversight", "Schools, SSA, training, visits and impact"},
	{ProgramsLead, "Lead program implementation", "Send follow-ups to Country Directors, observe quality, review countries, coach and write the program reports"},
	{HumanResources, "HR oversight", "HR indicators by country, without individual records"},
	{HRSensitive, "Sensitive HR records", "Named improvement plans and staff cases"},
	{Business, "Business Transformation", "Loans, lenders and repayment. Never approves a payment"},
	{EdTech, "Education technology", "Devices, use, EdTech training and projects"},
	{EdTechManage, "Lead education technology", "Write the EdTech strategy and reports, answer the countries' EdTech plans first, keep vendors and reviews"},
	{EdTechApprove, "Approve EdTech plans", "Approve or return the EdTech plans, strategy and reports after the Regional EdTech Lead"},
	{OnlineTraining, "Teacher online learning", "Teachers, courses, sessions, attendance and completion"},
	{OnlineManage, "Run teacher online learning", "Open courses and intakes, decide registrations, onboard teachers and enter progress"},
	{Meetings, "Plan meetings", "Plan meetings, trainings and visits across countries, invite people and record who came"},
	{Budget, "Budget oversight", "Budgets and spending by country, read only"},
	{Reports, "Reports", "Read and download the regional reports"},
	{TasksAssign, "Assign tasks", "Assign tasks and follow-ups to direct reports"},
	{Recommend, "Recommendations", "Put recommendations and challenges to the RVP"},
	{StructureView, "Organization structure", "Who holds which position and who reports to whom"},
	{StructureManage, "Manage the structure", "Appoint people and set regions"},
}

// KnownPermission is whether a key is one of them.
func KnownPermission(key string) bool {
	return slices.ContainsFunc(Permissions, func(p Permission) bool { return p.Key == key })
}

// A position's scope: the whole region, some of its countries, or one.
const (
	ScopeRegion    = "region"
	ScopeCountries = "countries"
	ScopeCountry   = "country"
)

// Position keys.
const (
	RVP  = "rvp"
	HRD  = "hr_director"
	ACD  = "associate_country_director"
	RPL  = "regional_program_lead"
	BTO  = "business_transformation_officer"
	CD   = "country_director"
	RETL = "regional_edtech_lead"
	OTC  = "online_training_coordinator"
)

// Position is one of the region's positions. Role is the existing account
// role its holder works in: an appointment gives a region to someone who
// already holds the role, and never changes an account's roles.
type Position struct {
	Key, Title, Short, Role, Department, Scope string
	// Seats is how many substantive holders a region may have at once; 0 is
	// one for each country.
	Seats int
	// Oversees are the account roles whose work the position follows without
	// managing them (functional oversight).
	Oversees []string
	// Grants are its permissions unless an administrator changed them.
	Grants []string
	// Page is the oversight page of the position's own field of work.
	Page string
}

// Positions are the Regional Vice President and the seven direct reports, in
// the order the organization lists them.
var Positions = []Position{
	{Key: RVP, Title: "Regional Vice President", Short: "RVP", Role: "RegionalVicePresident", Department: "Regional Leadership", Scope: ScopeRegion, Seats: 1,
		Grants: []string{Overview, DirectReports, Countries, Priorities, PrioritiesSet, WorkPlan, Performance, Programs, HumanResources, Business,
			EdTech, EdTechApprove, OnlineTraining, Budget, Reports, Meetings, TasksAssign, StructureView}, Page: "/dashboard"},
	{Key: HRD, Title: "HR Director", Short: "HRD", Role: "HumanResources", Department: "Human Resources", Scope: ScopeRegion, Seats: 1,
		Oversees: []string{"HumanResources"}, Grants: []string{HumanResources, StructureView, Reports, Recommend}, Page: "/regional/hr"},
	{Key: ACD, Title: "Associate Country Director", Short: "ACD", Role: "AssociateCountryDirector", Department: "Country Operations", Scope: ScopeCountries,
		Grants: []string{Countries, Priorities, WorkPlan, Budget, Reports, Recommend}, Page: "/regional/countries"},
	{Key: RPL, Title: "Regional Program Lead", Short: "RPL", Role: "RegionalProgramLead", Department: "Program Implementation", Scope: ScopeRegion, Seats: 1,
		Oversees: []string{"Program Lead"}, Grants: []string{Programs, ProgramsLead, Meetings, Countries, WorkPlan, Budget, Business, EdTech, Priorities, Reports, Recommend}, Page: "/regional/programs"},
	{Key: BTO, Title: "Business Transformation Officer", Short: "BTO", Role: "BusinessTransformationOfficer", Department: "Business Transformation",
		Scope: ScopeRegion, Seats: 1, Grants: []string{Business, Meetings, Reports, Recommend}, Page: "/regional/business-transformation"},
	{Key: CD, Title: "Country Director", Short: "CD", Role: "CountryDirector", Department: "Country Leadership", Scope: ScopeCountry,
		Grants: []string{Countries, Recommend}, Page: "/country-planning-oversight/"},
	{Key: RETL, Title: "Regional Education Technology Lead", Short: "RETL", Role: "RegionalEducationTechnologyLead", Department: "Education Technology",
		Scope: ScopeRegion, Seats: 1, Grants: []string{EdTech, EdTechManage, Meetings, Reports, Recommend}, Page: "/regional/edtech"},
	{Key: OTC, Title: "Teacher Online Learning Manager", Short: "TOLM", Role: "OnlineTrainingCoordinator", Department: "Teacher Online Learning",
		Scope: ScopeRegion, Seats: 1, Grants: []string{OnlineTraining, OnlineManage, Meetings, Reports, Recommend}, Page: "/dashboard"},
}

// Planners are the regional account roles that plan, cost and account for
// their own work as country staff do (REGIONAL_PLANNERS in
// apps/core/navigation.py).
var Planners = []string{"OnlineTrainingCoordinator", "RegionalProgramLead", "RegionalEducationTechnologyLead"}

// PositionOf is a position by key.
func PositionOf(key string) (Position, bool) {
	for _, p := range Positions {
		if p.Key == key {
			return p, true
		}
	}
	return Position{}, false
}

// ReportingPositions are the seven that report to the RVP.
func ReportingPositions() []Position { return Positions[1:] }
