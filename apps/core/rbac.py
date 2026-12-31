"""
Role-Based Access Control — faithful port of rbac/permissions.ts.

Defines the canonical permission keys + the role→permission matrix. This is the
single source of truth seeded into the RolePermission table and used by the
RequirePermissions view mixin / decorator.

Notes preserved from the legacy matrix:
- Admin gets all permissions.
- CD has NO schoolDirectory.view and NO planning.create — CD leads via analytics
  and flags issues to the PL instead. CD owns the rate card but does NOT approve
  fund requests (the field chain CCEO → PL does).
- RVP is summary-only (region/country summary, no school-level rows).
- CCEO is the primary cluster-assigning field role (but no CLUSTER_OVERRIDE).
- PartnerAdmin/PartnerFieldOfficer are minimal (activity complete + planning view).
"""

from __future__ import annotations

from enum import Enum


class EdifyRole(str, Enum):
    CCEO = "CCEO"
    COUNTRY_PROGRAM_LEAD = "Program Lead"
    COUNTRY_DIRECTOR = "CountryDirector"
    REGIONAL_VICE_PRESIDENT = "RegionalVicePresident"
    # Oversees the Programme Leads of one region: reads their work and their
    # CCEOs' work, follows both up, and decides nothing (owner, 2026-09-12).
    REGIONAL_PROGRAM_LEAD = "RegionalProgramLead"
    # Three of the Regional Vice President's direct reports (owner,
    # 2026-12-25). Who holds the position, where and from when is an
    # appointment in Go's org_structure schema, never this account role alone.
    # The Associate Country Director follows assigned countries for the RVP
    # and decides nothing there: Country Directors keep reporting to the RVP.
    ASSOCIATE_COUNTRY_DIRECTOR = "AssociateCountryDirector"
    REGIONAL_EDTECH_LEAD = "RegionalEducationTechnologyLead"
    ONLINE_TRAINING_COORDINATOR = "OnlineTrainingCoordinator"
    IMPACT_ASSESSMENT = "ImpactAssessment"
    PROGRAM_ACCOUNTANT = "Accountant"
    HUMAN_RESOURCES = "HumanResources"
    PROJECT_COORDINATOR = "ProjectCoordinator"
    PARTNER_ADMIN = "PartnerAdmin"
    PARTNER_FIELD_OFFICER = "PartnerFieldOfficer"
    BUSINESS_TRANSFORMATION_OFFICER = "BusinessTransformationOfficer"
    MFI_PARTNER_ADMIN = "MfiPartnerAdmin"
    MFI_LOAN_OFFICER = "MfiLoanOfficer"
    ADMIN = "Admin"
    # A school representative or other authorised person who leads the
    # clusters assigned to them (brief A1, 2026-11-10). The account lives
    # here, made only by the people who manage users; which clusters it may
    # reach, and everything it does there, is decided by the Go gateway from
    # its own cluster_leadership assignments. It holds no web permission.
    CLUSTER_LEADER = "ClusterLeader"

    @classmethod
    def values(cls) -> list[str]:
        return [r.value for r in cls]


class Permission(str, Enum):
    """Canonical permission keys. Controllers reference these — never raw role lists."""

    SCHOOL_VIEW = "school.view"
    # Operational School Directory list/profile. Distinct from SCHOOL_VIEW: the
    # directory is an operational working surface limited to the roles that
    # actually work schools (CCEO, PL, IA) + the project coordinator who assigns
    # project schools. CD/RVP/HR/Accountant/Partner are blocked — they get
    # aggregates from analytics, never the operational list.
    SCHOOL_DIRECTORY_VIEW = "schoolDirectory.view"
    RECRUITMENT_INTELLIGENCE_VIEW = "recruitment.view"
    # HR people surfaces — staff performance, leave planner, daily field debrief.
    STAFF_PERFORMANCE_VIEW = "staffPerformance.view"
    LEAVE_PLANNER_VIEW = "leavePlanner.view"
    DAILY_DEBRIEF_VIEW = "dailyDebrief.view"
    SCHOOL_UPLOAD = "school.upload"
    # Adding ONE school, by hand, with its Salesforce id. Deliberately not
    # SCHOOL_UPLOAD: that also opens bulk CSV import, and a field officer who
    # meets an unlisted school at a cluster training needs to record that one
    # school, not the ability to load a spreadsheet of thousands.
    #
    # Held by the field chain — CCEO, Program Lead, Country Director — and by
    # IA. Project Coordinators and BT Officers plan and support work against
    # schools that already exist; putting a school into the directory is not
    # theirs to do.
    #
    # The control here is the Salesforce id rather than the role. Requiring it
    # proves the school already reached Salesforce, and because the id is
    # unique it is also the duplicate check — two people adding the same
    # school from the field collide instead of minting two records.
    SCHOOL_CREATE_SINGLE = "school.createSingle"
    # Which SSA intervention an activity is meant to move, and the rules by
    # which that is later measured. Held apart from the priority and target
    # permissions on purpose: authority to set a country target is not
    # authority to decide what counts as the target having worked, and the
    # Country Director holding the first must not silently acquire the
    # second.
    SSA_ACTIVITY_MAPPING_VIEW = "ssaActivityMapping.view"
    SSA_ACTIVITY_MAPPING_MANAGE = "ssaActivityMapping.manage"
    SCHOOL_EDIT = "school.edit"
    # Close a school. Separate from SCHOOL_EDIT because closure is not an edit
    # — it removes a school from every current count, cancels planned work and
    # changes somebody's target denominator. Scope is still checked per record:
    # holding this does not let a PL close a supervised CCEO's school.
    SCHOOL_CLOSE = "school.close"
    SCHOOL_RESOLVE_DUPLICATE = "school.resolveDuplicate"
    CLUSTER_VIEW = "cluster.view"
    CLUSTER_ASSIGN = "cluster.assign"
    CLUSTER_OVERRIDE = "cluster.override"  # create a 2nd cluster in a sub-county
    # Approve or end the neighbouring districts a cluster serves (owner,
    # 2026-09-15). Narrow on purpose: it edits no district, sub-county or
    # school geography — only which districts' schools may join one cluster.
    # Held where CLUSTER_OVERRIDE is (Country Director, Admin); not by IA,
    # which the brief refused unrestricted geography authority.
    CLUSTER_CATCHMENT_MANAGE = "cluster.catchmentManage"
    PLANNING_RECALC = "planning.recalc"
    SSA_VIEW = "ssa.view"
    SSA_UPLOAD = "ssa.upload"
    PLANNING_VIEW = "planning.view"
    PLANNING_CREATE = "planning.create"
    # The per-country, per-fiscal-year planning policy (owner, 2026-09-15):
    # when a year opens for planning and whether a school visit follow-up
    # needs a prior training. Country Director and Admin.
    PLANNING_POLICY_MANAGE = "planningPolicy.manage"
    # §5 — the Work Plan "Add Non-School Activity" entry point: dated
    # programme activities (conferences, camps, exhibitions) created outside
    # school/cluster planning but through the same canonical funnel.
    MANUAL_ACTIVITY_CREATE = "planning.manualActivity.create"
    ACTIVITY_ASSIGN = "activity.assign"
    ACTIVITY_COMPLETE = "activity.complete"
    # Complete many visits or trainings from one spreadsheet in the Upload
    # Center (owner, 2026-11-02; apps.bulk_completion).
    ACTIVITY_BULK_COMPLETE = "activity.bulkComplete"
    ACTIVITY_CATALOGUE_VIEW = "activityCatalogue.view"
    ACTIVITY_CATALOGUE_MANAGE = "activityCatalogue.manage"
    ACTIVITY_CATALOGUE_MAP_INTERVENTIONS = "activityCatalogue.mapInterventions"
    ACTIVITY_CATALOGUE_MANAGE_PROJECT_RULES = "activityCatalogue.manageProjectRules"
    STRATEGIC_PRIORITIES_VIEW = "strategicPriorities.view"
    STRATEGIC_PRIORITIES_IMPORT = "strategicPriorities.import"
    STRATEGIC_PRIORITIES_CREATE = "strategicPriorities.create"
    STRATEGIC_PRIORITIES_EDIT = "strategicPriorities.edit"
    STRATEGIC_PRIORITIES_APPROVE = "strategicPriorities.approve"
    STRATEGIC_PRIORITIES_ALLOCATE = "strategicPriorities.allocate"
    MILESTONES_DEFINE = "milestones.define"
    MILESTONES_ALLOCATE = "milestones.allocate"
    MILESTONES_VIEW_PROGRESS = "milestones.viewProgress"
    EVIDENCE_REVIEW = "evidence.review"
    IA_VERIFY = "ia.verify"
    PAYMENT_ACT = "payment.act"
    BUDGET_VIEW_SUMMARY = "budget.viewSummary"
    BUDGET_VIEW_DETAIL = "budget.viewDetail"
    # The field chain's approval right (CCEO approves their staff, PL approves
    # the CCEOs they supervise). Deliberately NOT held by CD/RVP — the country
    # envelope is a separate authority, below.
    BUDGET_APPROVE = "budget.approve"
    # The country money chain, previously enforced only by role-string checks
    # inside services and therefore invisible to this matrix:
    #   • CD consolidates PL requests and submits the country envelope.
    #   • RVP approves/returns it, and locks the annual baseline.
    #   • CD approves weekly advances escalated to them (non-CCEO owners).
    COUNTRY_BUDGET_SUBMIT = "countryBudget.submit"
    COUNTRY_BUDGET_APPROVE = "countryBudget.approve"
    FUND_REQUEST_APPROVE_ESCALATED = "fundRequest.approveEscalated"
    # The CD-owned rate card. Only CD (and Admin) may create/edit official cost
    # settings — no staff invents costs.
    COST_SETTINGS_MANAGE = "costSettings.manage"
    RATE_CARD_REFERENCE_VIEW = "rateCard.reference.view"
    RATE_CARD_REFERENCE_MANAGE = "rateCard.reference.manage"
    RATE_CARD_OPERATIONAL_VIEW = "rateCard.operational.view"
    RATE_CARD_OPERATIONAL_MANAGE = "rateCard.operational.manage"
    ACTIVITY_REFERENCE_COST_VIEW = "activityCost.reference.view"
    ACTIVITY_OPERATIONAL_COST_VIEW = "activityCost.operational.view"
    ACTIVITY_COST_APPROVE = "activityCost.approve"
    STRATEGIC_RESERVE_VIEW = "strategicReserve.view"
    STRATEGIC_RESERVE_MANAGE = "strategicReserve.manage"
    STRATEGIC_RESERVE_APPROVE = "strategicReserve.approve"
    COST_AMENDMENT_REQUEST = "costAmendment.request"
    COST_AMENDMENT_APPROVE = "costAmendment.approve"
    # Moving a school, or a district's schools, from one staff member to
    # another (owner, 2026-09-15). Held by Admin and Impact Assessment alone:
    # a Programme Lead supervises a portfolio, which is not the same as
    # deciding who holds it. OPEN_ACTIVITY_TRANSFER is separate because
    # carrying live work across with the school is a further decision.
    SCHOOL_OWNERSHIP_TRANSFER = "school.ownershipTransfer"
    DISTRICT_PORTFOLIO_TRANSFER = "district.portfolioTransfer"
    OPEN_ACTIVITY_TRANSFER = "activity.ownershipTransfer"
    STAFF_MANAGE = "staff.manage"
    # Provision + onboard user accounts. Held by the people/onboarding roles.
    USER_MANAGE = "user.manage"
    PARTNER_VIEW = "partner.view"
    PARTNER_MANAGE = "partner.manage"
    # The partner ORGANISATION record and the partner's LOGINS are separate
    # authorities (owner, 2026-09-15). Impact Assessment may add and correct an
    # organisation; it may never create, invite or link the accounts people
    # sign in with — that is user administration, held by Admin and the
    # Country Director. Creating an organisation creates no account.
    PARTNER_ORGANISATION_CREATE = "partnerOrganisation.create"
    PARTNER_ORGANISATION_EDIT = "partnerOrganisation.edit"
    PARTNER_USER_MANAGE = "partnerUser.manage"
    # Take work back from a partner. Coarse: it says the role does withdrawals
    # at all. WHICH assignment is a scope question, answered per record by
    # partners.withdrawal_service.assert_may_withdraw — a CCEO holds this and
    # may still only withdraw their own school's unscheduled work.
    PARTNER_ASSIGNMENT_WITHDRAW = "partnerAssignment.withdraw"
    # Decide a withdrawal somebody else requested. The CCEO asks once a partner
    # has committed to a date; the supervising PL answers.
    PARTNER_WITHDRAWAL_REVIEW = "partnerWithdrawal.review"
    # Stop new assignments reaching a partner, without touching the work they
    # already hold. Deliberately separate: one broad "suspend partner" button
    # that also cancelled live work is how a school loses support nobody
    # decided to remove.
    PARTNER_HOLD = "partner.hold"
    # Partner-supported schools (owner, 2026-09-23). A Partner assignment
    # changes who delivers, never who owns the school, so each authority below
    # is deliberately narrow: seeing that a Partner supports a school is not
    # managing Partners, and monitoring their work is not editing it.
    #   SUPPORT_VIEW       the Responsible column on Planning / Cluster lists
    #   MONITORING_VIEW    Partner Monitoring, in the reader's own scope
    #   MONITORING_COUNTRY Partner Monitoring for the whole country
    #   RETURN_RESOLVE     decide what happens to work a Partner handed back
    #   REASSIGN           give handed-back work to another Partner
    #   SCHOOL_DIRECT_PLAN  retired 2026-09-28 with the Partner-supported
    #   SCHOOL_CLUSTER_PLAN school lock; kept so stored grants resolve
    PARTNER_SUPPORT_VIEW = "partnerSupport.view"
    PARTNER_MONITORING_VIEW = "partnerMonitoring.view"
    PARTNER_MONITORING_COUNTRY = "partnerMonitoring.country"
    PARTNER_RETURN_RESOLVE = "partnerAssignment.resolveReturn"
    PARTNER_ASSIGNMENT_REASSIGN = "partnerAssignment.reassign"
    PARTNER_SCHOOL_DIRECT_PLAN = "partnerSchool.planDirect"
    PARTNER_SCHOOL_CLUSTER_PLAN = "partnerSchool.planCluster"
    PROJECT_MANAGE = "project.manage"
    PROJECT_CONFIGURE_PRIORITIES = "project.configurePriorities"
    # Assign a school to a project. Distinct from PROJECT_MANAGE (which gates
    # setting a project's manager) — broader set of operational roles work
    # schools day-to-day and need this without gaining manager-assignment rights.
    PROJECT_ASSIGN_SCHOOL = "project.assignSchool"
    ANALYTICS_VIEW = "analytics.view"
    EXPORT = "data.export"
    SYSTEM_ADMIN = "system.admin"
    # Document Library, Upload Center and policy compliance. Creating a draft
    # and publishing it are separate rights on purpose: the person who writes a
    # policy is often not the person authorised to put it in front of staff.
    UPLOADS_VIEW = "uploads.view"
    DOCUMENTS_CREATE = "documents.create"
    DOCUMENTS_REVIEW = "documents.review"
    DOCUMENTS_PUBLISH = "documents.publish"
    DOCUMENTS_ARCHIVE = "documents.archive"
    DOCUMENTS_MANAGE_AUDIENCE = "documents.manage_audience"
    POLICIES_MANAGE_ACKNOWLEDGEMENTS = "policies.manage_acknowledgements"
    # The private comment a person writes beside their acknowledgement. Read
    # access is deliberately narrow -- a Program Lead sees whether their team
    # has answered, never what they wrote.
    POLICIES_REVIEW_COMMENTS = "policies.review_comments"
    TRAINING_RESOURCES_CREATE = "training_resources.create"
    TRAINING_RESOURCES_PUBLISH = "training_resources.publish"
    # Leadership Decision Engine — recommends; never auto-executes.
    LEADERSHIP_ENGINE_VIEW = "leadership.view"
    LEADERSHIP_DECISION_REVIEW = "leadership.review"
    # Budget Intelligence & Financial Decision Engine — recommends; never moves money.
    BUDGET_INTELLIGENCE_VIEW = "budgetIntelligence.view"
    BUDGET_DECISION_REVIEW = "budgetDecision.review"
    # Business Transformation is a separate portfolio authority inside the
    # Edify platform. Record-level lender and loan facts are never a universal
    # transparency surface: they require an explicit portfolio permission and
    # server-side scope. Impact-only and executive aggregate projections live
    # on their own reporting surfaces and must not reuse the financial loan
    # serializer.
    BUSINESS_TRANSFORMATION_VIEW = "businessTransformation.view"
    BUSINESS_TRANSFORMATION_CASE_MANAGE = "businessTransformation.case.manage"
    # Manage school-level BAFF / Financial Health and Government Requirements
    # support. This is deliberately narrower than CASE_MANAGE and never grants
    # access to edit MFI loan facts. BT works the Uganda portfolio; PLs and
    # CCEOs work only the schools resolved by their normal operational scope.
    BUSINESS_TRANSFORMATION_SCHOOL_SUPPORT_MANAGE = (
        "businessTransformation.schoolSupport.manage"
    )
    BUSINESS_TRANSFORMATION_PORTFOLIO_VIEW = "businessTransformation.portfolio.view"
    BUSINESS_TRANSFORMATION_SENSITIVE_VIEW = "businessTransformation.sensitive.view"
    BUSINESS_TRANSFORMATION_MFI_MANAGE = "businessTransformation.mfi.manage"
    BUSINESS_TRANSFORMATION_REFERRAL_MANAGE = "businessTransformation.referral.manage"
    BUSINESS_TRANSFORMATION_LOAN_WRITE = "businessTransformation.loan.write"
    BUSINESS_TRANSFORMATION_REPAYMENT_WRITE = "businessTransformation.repayment.write"
    BUSINESS_TRANSFORMATION_PORTFOLIO_CERTIFY = (
        "businessTransformation.portfolio.certify"
    )
    BUSINESS_TRANSFORMATION_SALESFORCE_CONFIRM = (
        "businessTransformation.salesforce.confirm"
    )
    BUSINESS_TRANSFORMATION_IA_VALIDATE = "businessTransformation.ia.validate"
    BUSINESS_TRANSFORMATION_MFI_MEMBER_MANAGE = (
        "businessTransformation.mfiMember.manage"
    )
    BUSINESS_TRANSFORMATION_FACILITY_VIEW = "businessTransformation.facility.view"
    BUSINESS_TRANSFORMATION_FACILITY_MANAGE = "businessTransformation.facility.manage"
    BUSINESS_TRANSFORMATION_FACILITY_APPROVE = "businessTransformation.facility.approve"
    BUSINESS_TRANSFORMATION_FACILITY_TRANSFER = (
        "businessTransformation.facility.transfer"
    )
    BUSINESS_TRANSFORMATION_ALLOCATION_MANAGE = (
        "businessTransformation.allocation.manage"
    )
    BUSINESS_TRANSFORMATION_DISBURSEMENT_WRITE = (
        "businessTransformation.disbursement.write"
    )
    BUSINESS_TRANSFORMATION_REPAYMENT_REVERSE = (
        "businessTransformation.repayment.reverse"
    )
    BUSINESS_TRANSFORMATION_PURPOSE_REQUEST = "businessTransformation.purpose.request"
    BUSINESS_TRANSFORMATION_PURPOSE_REVIEW = "businessTransformation.purpose.review"
    BUSINESS_TRANSFORMATION_PURPOSE_DEFINE = "businessTransformation.purpose.define"
    BUSINESS_TRANSFORMATION_PURPOSE_APPROVE = "businessTransformation.purpose.approve"
    BUSINESS_TRANSFORMATION_AMENDMENT_APPROVE = (
        "businessTransformation.amendment.approve"
    )
    BUSINESS_TRANSFORMATION_EXPORT = "businessTransformation.export"


P = Permission


# Admin is the platform super-role: it receives every current permission, and
# newly introduced permissions are included automatically — EXCEPT the
# operational authorities listed below, which are not technical-admin rights.
#
# The verification, disbursement, and budget-approval permissions had been
# excluded deliberately, then the exclusion set was
# emptied while making Admin "not read-only". Read-only was a real problem and
# fixing it was right, but this went past access into authority: with these
# granted, one account could approve a budget, disburse against it, and then
# verify the activity it paid for. That is the whole control, and it is the one
# that matters most in a system that moves money and keeps a tamper-evident
# chain of who did what.
#
# Nor is the way around it a second hat on the same account: an Admin account
# never holds CCEO (admin_is_also_cceo, below). Field work belongs to a
# separate CCEO account, so the Admin role is never a way around the
# separation — which is exactly what a super-role must not be.
#
# Admin keeps broad platform-support visibility, but explicitly governed
# financial domains are excluded as a whole. A technical super-role is not an
# implicit finance or lending role; an operator must switch to a separately
# assigned governed role for that work.
ADMIN_EXCLUDED_PERMISSIONS: frozenset[Permission] = frozenset(
    {
        # Activity/SSA verification is Impact Assessment's alone.
        Permission.IA_VERIFY,
        # Disbursement is the Accountant's alone.
        Permission.PAYMENT_ACT,
        # Field budget approval is the CCEO→PL chain alone.
        Permission.BUDGET_APPROVE,
        # The country money chain is the CD→RVP authority, for the same reason
        # as the line above: the doctrine here is "approve a budget, disburse
        # against it, then verify the work it paid for", and an envelope is a
        # budget. Excluding only the field half left the super-role holding the
        # larger of the two approvals (2026-08 audit, AUD-007).
        Permission.COUNTRY_BUDGET_SUBMIT,
        Permission.COUNTRY_BUDGET_APPROVE,
        Permission.FUND_REQUEST_APPROVE_ESCALATED,
        Permission.RATE_CARD_REFERENCE_VIEW,
        Permission.RATE_CARD_REFERENCE_MANAGE,
        Permission.RATE_CARD_OPERATIONAL_MANAGE,
        Permission.ACTIVITY_REFERENCE_COST_VIEW,
        Permission.ACTIVITY_COST_APPROVE,
        Permission.STRATEGIC_RESERVE_VIEW,
        Permission.STRATEGIC_RESERVE_MANAGE,
        Permission.STRATEGIC_RESERVE_APPROVE,
        Permission.COST_AMENDMENT_APPROVE,
        # Admin may inspect strategy for platform support, but it does not
        # author, approve or allocate governed business values. Keeping VIEW
        # while excluding every write capability makes that boundary durable
        # even when a new endpoint uses RBAC without the view's role guard.
        Permission.STRATEGIC_PRIORITIES_CREATE,
        Permission.STRATEGIC_PRIORITIES_EDIT,
        Permission.STRATEGIC_PRIORITIES_APPROVE,
        Permission.STRATEGIC_PRIORITIES_ALLOCATE,
        # Master Priority source figures are a governed business value: the
        # number, the Core/Client split and the allocation method feed target
        # distribution, planning, achievement and performance. `milestones
        # .define` is what `_assert_master_editor` actually reads, and Admin
        # held it by default — so the super-role could adjust a country target
        # figure. Three sources agree it must not: the audit mandate ("RVP and
        # Admin remain read-only for business values"), the guard's own refusal
        # text ("set by the Country Director and Impact Assessment"), and the
        # doctrine already applied two exclusions above, where AUD-007 took the
        # country money chain off this role for the same reason.
        #
        Permission.MILESTONES_DEFINE,
        Permission.MILESTONES_ALLOCATE,
        # A technical super-role has no implicit governed lending authority,
        # including record-level reads.
        Permission.BUSINESS_TRANSFORMATION_VIEW,
        Permission.BUSINESS_TRANSFORMATION_CASE_MANAGE,
        Permission.BUSINESS_TRANSFORMATION_SCHOOL_SUPPORT_MANAGE,
        Permission.BUSINESS_TRANSFORMATION_PORTFOLIO_VIEW,
        Permission.BUSINESS_TRANSFORMATION_SENSITIVE_VIEW,
        Permission.BUSINESS_TRANSFORMATION_MFI_MANAGE,
        Permission.BUSINESS_TRANSFORMATION_REFERRAL_MANAGE,
        Permission.BUSINESS_TRANSFORMATION_LOAN_WRITE,
        Permission.BUSINESS_TRANSFORMATION_REPAYMENT_WRITE,
        Permission.BUSINESS_TRANSFORMATION_PORTFOLIO_CERTIFY,
        Permission.BUSINESS_TRANSFORMATION_SALESFORCE_CONFIRM,
        Permission.BUSINESS_TRANSFORMATION_IA_VALIDATE,
        Permission.BUSINESS_TRANSFORMATION_MFI_MEMBER_MANAGE,
        Permission.BUSINESS_TRANSFORMATION_FACILITY_VIEW,
        Permission.BUSINESS_TRANSFORMATION_FACILITY_MANAGE,
        Permission.BUSINESS_TRANSFORMATION_FACILITY_APPROVE,
        Permission.BUSINESS_TRANSFORMATION_FACILITY_TRANSFER,
        Permission.BUSINESS_TRANSFORMATION_ALLOCATION_MANAGE,
        Permission.BUSINESS_TRANSFORMATION_DISBURSEMENT_WRITE,
        Permission.BUSINESS_TRANSFORMATION_REPAYMENT_REVERSE,
        Permission.BUSINESS_TRANSFORMATION_PURPOSE_REQUEST,
        Permission.BUSINESS_TRANSFORMATION_PURPOSE_REVIEW,
        Permission.BUSINESS_TRANSFORMATION_PURPOSE_DEFINE,
        Permission.BUSINESS_TRANSFORMATION_PURPOSE_APPROVE,
        Permission.BUSINESS_TRANSFORMATION_AMENDMENT_APPROVE,
        Permission.BUSINESS_TRANSFORMATION_EXPORT,
    }
)


# What every regional role that plans for itself may do (2026-12-28;
# navigation.REGIONAL_PLANNERS opens the pages): plan, carry out and cost
# their own work. It approves nothing. A country's own non-school activities
# (MANUAL_ACTIVITY_CREATE) are not among it: the Regional Program Lead plans
# oversight alone (owner, 2026-12-28).
REGIONAL_PLANNER_PERMISSIONS: list[Permission] = [
    Permission.PLANNING_CREATE,
    Permission.ACTIVITY_COMPLETE,
    Permission.RATE_CARD_OPERATIONAL_VIEW,
    Permission.ACTIVITY_OPERATIONAL_COST_VIEW,
]


# Role → permissions matrix. Single source of truth seeded into RolePermission.
ROLE_PERMISSIONS: dict[EdifyRole, list[Permission]] = {
    EdifyRole.ADMIN: [p for p in Permission if p not in ADMIN_EXCLUDED_PERMISSIONS],
    EdifyRole.COUNTRY_DIRECTOR: [
        P.SSA_ACTIVITY_MAPPING_VIEW,
        P.SCHOOL_CREATE_SINGLE,
        # §5 — authorized non-school programme activities.
        P.MANUAL_ACTIVITY_CREATE,
        # Country-scoped policy authorship, and the country's policy comments.
        P.UPLOADS_VIEW,
        P.DOCUMENTS_CREATE,
        P.DOCUMENTS_REVIEW,
        P.DOCUMENTS_PUBLISH,
        P.DOCUMENTS_MANAGE_AUDIENCE,
        P.POLICIES_REVIEW_COMMENTS,
        # No SCHOOL_DIRECTORY_VIEW — CD leads through analytics, not the
        # operational directory. CD doesn't plan or assign field work; CD flags
        # issues to the PL instead. CD owns the rate card but does NOT approve
        # fund requests (field chain CCEO → PL).
        P.SCHOOL_VIEW,
        P.SCHOOL_EDIT,
        P.SCHOOL_CLOSE,
        P.CLUSTER_VIEW,
        P.CLUSTER_ASSIGN,
        P.CLUSTER_OVERRIDE,
        P.CLUSTER_CATCHMENT_MANAGE,
        P.PLANNING_POLICY_MANAGE,
        P.PLANNING_RECALC,
        P.SSA_VIEW,
        P.PLANNING_VIEW,
        P.ACTIVITY_CATALOGUE_VIEW,
        # The Country Director adds activities to the catalogue (owner,
        # 2026-09-06: "activity page should have new activity button").
        P.ACTIVITY_CATALOGUE_MANAGE,
        P.EVIDENCE_REVIEW,
        P.BUDGET_VIEW_SUMMARY,
        P.BUDGET_VIEW_DETAIL,
        # CD consolidates the PL monthly requests and submits the country
        # envelope up to the RVP; CD also clears weekly advances escalated to
        # them. CD still does NOT hold BUDGET_APPROVE — the field chain
        # (CCEO → PL) owns that.
        P.COUNTRY_BUDGET_SUBMIT,
        P.FUND_REQUEST_APPROVE_ESCALATED,
        P.COST_SETTINGS_MANAGE,
        P.RATE_CARD_REFERENCE_VIEW,
        P.RATE_CARD_REFERENCE_MANAGE,
        P.RATE_CARD_OPERATIONAL_VIEW,
        P.RATE_CARD_OPERATIONAL_MANAGE,
        P.ACTIVITY_REFERENCE_COST_VIEW,
        P.ACTIVITY_OPERATIONAL_COST_VIEW,
        P.ACTIVITY_COST_APPROVE,
        P.STRATEGIC_RESERVE_VIEW,
        P.STRATEGIC_RESERVE_MANAGE,
        P.COST_AMENDMENT_REQUEST,
        P.COST_AMENDMENT_APPROVE,
        P.STAFF_MANAGE,
        # No USER_MANAGE and no PARTNER_USER_MANAGE (owner, 2026-10-09:
        # "Admin should have set up and configure every account. Remove users
        # from CD role and restrict it to admin"). Sign-in accounts, staff's
        # and partners', are the Admin's alone.
        P.STAFF_PERFORMANCE_VIEW,
        P.PARTNER_VIEW,
        P.PARTNER_MANAGE,
        P.PARTNER_ORGANISATION_CREATE,
        P.PARTNER_ORGANISATION_EDIT,
        # Review escalated partner cases and hold a partner from new work.
        # PARTNER_ASSIGNMENT_WITHDRAW too, since 2026-09-17 ("The withdraw
        # assignment should work universally for all assignments to partner
        # and by all roles"). It was withheld so routine withdrawals stayed
        # with the Program Lead — but the service already returned early for
        # a Country Director, so the rule contradicted itself and the CD was
        # refused at the permission gate before reaching the line that let
        # them through. Who decided is recorded on the withdrawal either way.
        P.PARTNER_ASSIGNMENT_WITHDRAW,
        P.PARTNER_WITHDRAWAL_REVIEW,
        P.PARTNER_HOLD,
        P.PROJECT_MANAGE,
        P.PROJECT_CONFIGURE_PRIORITIES,
        P.PROJECT_ASSIGN_SCHOOL,
        P.ANALYTICS_VIEW,
        P.EXPORT,
        P.RECRUITMENT_INTELLIGENCE_VIEW,
        # Full country leadership decision authority.
        P.LEADERSHIP_ENGINE_VIEW,
        P.LEADERSHIP_DECISION_REVIEW,
        # Full country financial intelligence + reallocation decision authority.
        P.BUDGET_INTELLIGENCE_VIEW,
        P.BUDGET_DECISION_REVIEW,
        P.STRATEGIC_PRIORITIES_VIEW,
        # The CD authors, confirms and locks the COUNTRY master (the Uganda
        # Master Priority Plan). COUNTRY_AUTHOR_ROLES and _STRATEGY_AUTHORS
        # both already named the CD an author; the matrix disagreeing meant
        # the CD could open the strategy page but not act on it.
        P.STRATEGIC_PRIORITIES_CREATE,
        P.STRATEGIC_PRIORITIES_EDIT,
        P.STRATEGIC_PRIORITIES_APPROVE,
        P.STRATEGIC_PRIORITIES_ALLOCATE,
        P.MILESTONES_DEFINE,
        P.MILESTONES_ALLOCATE,
        P.MILESTONES_VIEW_PROGRESS,
        P.BUSINESS_TRANSFORMATION_VIEW,
        P.BUSINESS_TRANSFORMATION_CASE_MANAGE,
        P.BUSINESS_TRANSFORMATION_SCHOOL_SUPPORT_MANAGE,
        P.BUSINESS_TRANSFORMATION_PORTFOLIO_VIEW,
        P.BUSINESS_TRANSFORMATION_SENSITIVE_VIEW,
        P.BUSINESS_TRANSFORMATION_MFI_MANAGE,
        P.BUSINESS_TRANSFORMATION_REFERRAL_MANAGE,
        P.BUSINESS_TRANSFORMATION_FACILITY_VIEW,
        P.BUSINESS_TRANSFORMATION_FACILITY_MANAGE,
        P.BUSINESS_TRANSFORMATION_FACILITY_APPROVE,
        P.BUSINESS_TRANSFORMATION_ALLOCATION_MANAGE,
        P.BUSINESS_TRANSFORMATION_PURPOSE_APPROVE,
        P.BUSINESS_TRANSFORMATION_AMENDMENT_APPROVE,
        P.BUSINESS_TRANSFORMATION_EXPORT,
    ],
    EdifyRole.REGIONAL_VICE_PRESIDENT: [
        P.SSA_ACTIVITY_MAPPING_VIEW,
        # May author and publish policy within its scope, and sees regional
        # acknowledgement summaries -- not the private comments behind them.
        P.UPLOADS_VIEW,
        P.DOCUMENTS_CREATE,
        P.DOCUMENTS_REVIEW,
        P.DOCUMENTS_PUBLISH,
        P.DOCUMENTS_MANAGE_AUDIENCE,
        # No SCHOOL_DIRECTORY_VIEW — summary analytics + recruitment only.
        P.SCHOOL_VIEW,
        P.SSA_VIEW,
        P.BUDGET_VIEW_SUMMARY,
        # The RVP is the final sign-off on the country monthly envelope and the
        # annual baseline lock. This is the authority the old role-string
        # checks actually enforced; naming it here makes it auditable.
        P.COUNTRY_BUDGET_APPROVE,
        P.RATE_CARD_REFERENCE_VIEW,
        P.RATE_CARD_OPERATIONAL_VIEW,
        P.ACTIVITY_REFERENCE_COST_VIEW,
        P.ACTIVITY_OPERATIONAL_COST_VIEW,
        P.STRATEGIC_RESERVE_VIEW,
        P.STRATEGIC_RESERVE_APPROVE,
        P.COST_AMENDMENT_APPROVE,
        P.ANALYTICS_VIEW,
        P.RECRUITMENT_INTELLIGENCE_VIEW,
        # Region/country summary + approval-level decision review.
        P.LEADERSHIP_ENGINE_VIEW,
        P.LEADERSHIP_DECISION_REVIEW,
        P.BUDGET_INTELLIGENCE_VIEW,  # summary budget view
        P.STAFF_PERFORMANCE_VIEW,  # region staff-performance summary (no PII/email)
        # Region-level oversight reporting. can_export already listed the RVP;
        # the matrix disagreed, so the SSA export silently 403'd.
        P.EXPORT,
        P.STRATEGIC_PRIORITIES_VIEW,
        P.STRATEGIC_PRIORITIES_CREATE,
        # Approves the year's milestones, and neither changes a figure nor
        # hands one out: "Targets are assigned and set by CD, IA and PL and
        # Project coordinator" (owner, 2026-12-30).
        P.STRATEGIC_PRIORITIES_APPROVE,
        P.MILESTONES_VIEW_PROGRESS,
        P.BUSINESS_TRANSFORMATION_VIEW,
        P.BUSINESS_TRANSFORMATION_PORTFOLIO_VIEW,
        P.BUSINESS_TRANSFORMATION_SENSITIVE_VIEW,
        P.BUSINESS_TRANSFORMATION_FACILITY_VIEW,
        P.BUSINESS_TRANSFORMATION_EXPORT,
    ],
    # The Regional Programme Lead oversees the Programme Leads of one region.
    # Every entry here is a READ or a follow-up. What is deliberately absent is
    # the point of the role (owner, 2026-09-12: "He should NOT approve funds,
    # plan school activities, non school activities etc"): no PLANNING_CREATE,
    # no MANUAL_ACTIVITY_CREATE, no ACTIVITY_ASSIGN, no ACTIVITY_COMPLETE, no
    # BUDGET_APPROVE or COUNTRY_BUDGET_APPROVE, no FUND_REQUEST authority, no
    # IA_VERIFY, and none of the strategic-priority write authorities — they
    # follow up on the Leads' priorities rather than setting them.
    EdifyRole.REGIONAL_PROGRAM_LEAD: [
        P.SCHOOL_VIEW,
        P.CLUSTER_VIEW,
        P.SSA_VIEW,
        P.SSA_ACTIVITY_MAPPING_VIEW,
        # Plans their own regional work (2026-12-28). A Lead's or a CCEO's
        # portfolio stays closed: they are in no scheduling role of
        # apps.core.scoping, so no school, cluster or partner plan takes them.
        *REGIONAL_PLANNER_PERMISSIONS,
        P.PLANNING_VIEW,
        P.ACTIVITY_CATALOGUE_VIEW,
        # Sees what a plan will cost, and approves none of it.
        P.BUDGET_VIEW_SUMMARY,
        P.RATE_CARD_REFERENCE_VIEW,
        P.ACTIVITY_REFERENCE_COST_VIEW,
        P.PARTNER_VIEW,
        P.ANALYTICS_VIEW,
        P.EXPORT,
        # Following up on the Leads' priorities: their progress, not their
        # definition.
        P.STRATEGIC_PRIORITIES_VIEW,
        P.MILESTONES_VIEW_PROGRESS,
        P.STAFF_PERFORMANCE_VIEW,
    ],
    # The country's figures, for the countries they are assigned; no approval,
    # no planning, no school-level rows and no authority over a Country
    # Director's team (owner, 2026-12-25).
    EdifyRole.ASSOCIATE_COUNTRY_DIRECTOR: [
        P.CLUSTER_VIEW,
        P.SSA_VIEW,
        P.PLANNING_VIEW,
        P.ACTIVITY_CATALOGUE_VIEW,
        P.BUDGET_VIEW_SUMMARY,
        P.PARTNER_VIEW,
        P.ANALYTICS_VIEW,
        P.EXPORT,
        P.STRATEGIC_PRIORITIES_VIEW,
        P.MILESTONES_VIEW_PROGRESS,
    ],
    # Reads schools, their SSA and what is planned with them, and plans and
    # costs their own visits, meetings and workshops (2026-12-29); the EdTech
    # records themselves stay Impact Assessment's to add and verify.
    EdifyRole.REGIONAL_EDTECH_LEAD: [
        *REGIONAL_PLANNER_PERMISSIONS,
        P.SCHOOL_VIEW,
        P.SCHOOL_DIRECTORY_VIEW,
        P.SSA_VIEW,
        P.SSA_ACTIVITY_MAPPING_VIEW,
        P.PLANNING_VIEW,
        P.ACTIVITY_CATALOGUE_VIEW,
        P.ANALYTICS_VIEW,
        P.EXPORT,
        P.STRATEGIC_PRIORITIES_VIEW,
        P.MILESTONES_VIEW_PROGRESS,
    ],
    # The Teacher Online Learning Manager (the Online Training Coordinator until
    # 2026-12-28; the stored role keeps its name). Plans, carries out and costs
    # their own meetings and trainings; approves nothing and edits no school.
    EdifyRole.ONLINE_TRAINING_COORDINATOR: [
        *REGIONAL_PLANNER_PERMISSIONS,
        P.MANUAL_ACTIVITY_CREATE,
        P.SCHOOL_VIEW,
        P.SCHOOL_DIRECTORY_VIEW,
        P.SSA_VIEW,
        P.SSA_ACTIVITY_MAPPING_VIEW,
        P.PLANNING_VIEW,
        P.ACTIVITY_CATALOGUE_VIEW,
        P.ANALYTICS_VIEW,
        P.EXPORT,
        P.STRATEGIC_PRIORITIES_VIEW,
        P.MILESTONES_VIEW_PROGRESS,
    ],
    EdifyRole.COUNTRY_PROGRAM_LEAD: [
        P.SSA_ACTIVITY_MAPPING_VIEW,
        P.SCHOOL_CREATE_SINGLE,
        P.SCHOOL_VIEW,
        P.SCHOOL_DIRECTORY_VIEW,
        P.SCHOOL_EDIT,
        P.SCHOOL_CLOSE,
        P.CLUSTER_VIEW,
        P.CLUSTER_ASSIGN,
        P.SSA_VIEW,
        P.PLANNING_VIEW,
        P.ACTIVITY_CATALOGUE_VIEW,
        P.PLANNING_CREATE,
        P.MANUAL_ACTIVITY_CREATE,
        P.ACTIVITY_ASSIGN,
        P.ACTIVITY_COMPLETE,
        P.ACTIVITY_CATALOGUE_VIEW,
        # PL approves the monthly fund request + plan rolled up from the CCEOs
        # they supervise (the top of the field approval chain).
        P.EVIDENCE_REVIEW,
        P.BUDGET_VIEW_DETAIL,
        P.BUDGET_APPROVE,
        P.RATE_CARD_OPERATIONAL_VIEW,
        P.ACTIVITY_OPERATIONAL_COST_VIEW,
        P.COST_AMENDMENT_REQUEST,
        P.PARTNER_VIEW,
        # The PL is the routine decision maker for scheduled and active partner
        # work in their team, and answers the withdrawal requests their CCEOs
        # raise once a partner has committed to a date.
        P.PARTNER_ASSIGNMENT_WITHDRAW,
        P.PARTNER_WITHDRAWAL_REVIEW,
        P.PARTNER_HOLD,
        P.ANALYTICS_VIEW,
        P.EXPORT,
        P.RECRUITMENT_INTELLIGENCE_VIEW,
        # Not the leadership decision or budget intelligence engines (Programme
        # Lead alignment, 2026-09-13): their insights are country- and
        # region-wide, and holding these let a PL review and rescan them for the
        # whole deployment. Team signals reach the PL on My Team and the dashboard.
        P.STAFF_PERFORMANCE_VIEW,  # supervised-team roster only (scoped)
        # PL works the operational school directory, including project assignment.
        P.PROJECT_ASSIGN_SCHOOL,
        P.STRATEGIC_PRIORITIES_VIEW,
        P.MILESTONES_ALLOCATE,
        P.MILESTONES_VIEW_PROGRESS,
        P.BUSINESS_TRANSFORMATION_SCHOOL_SUPPORT_MANAGE,
    ],
    EdifyRole.CCEO: [
        P.SCHOOL_CREATE_SINGLE,
        # The CCEO is the primary cluster-assigning field role. Not CLUSTER_OVERRIDE.
        P.SCHOOL_VIEW,
        P.SCHOOL_DIRECTORY_VIEW,
        P.CLUSTER_VIEW,
        P.CLUSTER_ASSIGN,
        P.SSA_VIEW,
        P.PLANNING_VIEW,
        P.PLANNING_CREATE,
        P.MANUAL_ACTIVITY_CREATE,
        P.ACTIVITY_ASSIGN,
        P.ACTIVITY_COMPLETE,
        P.ACTIVITY_CATALOGUE_VIEW,
        P.EVIDENCE_REVIEW,
        P.PARTNER_VIEW,
        P.PARTNER_ASSIGNMENT_WITHDRAW,
        # Closes schools directly assigned to them. Scope is enforced per
        # record — this does not reach another CCEO's portfolio.
        P.SCHOOL_CLOSE,
        # CCEO approves the fund requests of the staff they supervise, then
        # submits their own consolidated monthly request up to the PL.
        P.BUDGET_VIEW_DETAIL,
        P.BUDGET_APPROVE,
        P.RATE_CARD_OPERATIONAL_VIEW,
        P.ACTIVITY_OPERATIONAL_COST_VIEW,
        P.COST_AMENDMENT_REQUEST,
        P.ANALYTICS_VIEW,
        P.RECRUITMENT_INTELLIGENCE_VIEW,
        P.BUDGET_INTELLIGENCE_VIEW,  # own planned/funded activities view
        # CCEO works the operational school directory, including project assignment.
        P.PROJECT_ASSIGN_SCHOOL,
        P.STRATEGIC_PRIORITIES_VIEW,
        P.MILESTONES_VIEW_PROGRESS,
        P.BUSINESS_TRANSFORMATION_SCHOOL_SUPPORT_MANAGE,
    ],
    EdifyRole.IMPACT_ASSESSMENT: [
        P.SSA_ACTIVITY_MAPPING_VIEW,
        P.SSA_ACTIVITY_MAPPING_MANAGE,
        P.SCHOOL_CREATE_SINGLE,
        # §5 — authorized non-school programme activities.
        P.MANUAL_ACTIVITY_CREATE,
        # Training manuals and presentations are IA's; organisational policy
        # is not.
        P.UPLOADS_VIEW,
        P.TRAINING_RESOURCES_CREATE,
        P.TRAINING_RESOURCES_PUBLISH,
        P.SCHOOL_VIEW,
        P.SCHOOL_DIRECTORY_VIEW,
        P.SCHOOL_UPLOAD,
        P.SCHOOL_RESOLVE_DUPLICATE,
        # Portfolio ownership is registry data IA administers (owner,
        # 2026-09-15); it plans none of the work that moves with it.
        P.SCHOOL_OWNERSHIP_TRANSFER,
        P.DISTRICT_PORTFOLIO_TRANSFER,
        P.OPEN_ACTIVITY_TRANSFER,
        P.CLUSTER_VIEW,
        # PLANNING_RECALC, RECRUITMENT_INTELLIGENCE_VIEW and LEADERSHIP_ENGINE_VIEW
        # left this block in the IA review (2026-09-13). None is part of the
        # role description and no Impact Assessment page calls them: they
        # opened the deployment-wide system-health report and planning
        # recompute for any school, the school recruitment API, and the
        # leadership boards and snapshot, which are not bounded to a country.
        P.SSA_VIEW,
        P.SSA_UPLOAD,
        # Bulk completion of visits and trainings (owner, 2026-11-02).
        P.ACTIVITY_BULK_COMPLETE,
        P.EVIDENCE_REVIEW,
        P.IA_VERIFY,
        P.ACTIVITY_CATALOGUE_VIEW,
        P.ACTIVITY_CATALOGUE_MAP_INTERVENTIONS,
        P.PROJECT_CONFIGURE_PRIORITIES,
        # IA reads the country budget as part of verification (it sits in the
        # country_budget page set and the service's READ_ROLES); the matrix
        # previously recorded no budget right at all.
        P.BUDGET_VIEW_SUMMARY,
        P.ACTIVITY_OPERATIONAL_COST_VIEW,
        P.ANALYTICS_VIEW,
        P.EXPORT,
        P.PARTNER_VIEW,
        # IA adds and corrects partner organisations (owner, 2026-09-15). Not
        # PARTNER_USER_MANAGE, USER_MANAGE or PARTNER_MANAGE: an organisation
        # IA creates waits for an administrator to set up its logins.
        P.PARTNER_ORGANISATION_CREATE,
        P.PARTNER_ORGANISATION_EDIT,
        # IA works the operational school directory, including project assignment.
        P.PROJECT_ASSIGN_SCHOOL,
        P.STRATEGIC_PRIORITIES_VIEW,
        P.STRATEGIC_PRIORITIES_IMPORT,
        # CONFLICT-002, decided by the product owner: Impact Assessment may
        # edit Master Priority rows. IA already brings the master in, so being
        # unable to correct what it imported was the practical complaint.
        #
        # This audit argued against it and was overruled, which is recorded
        # rather than hidden: IA is also the role that VERIFIES delivered work,
        # and letting the verifier author what the work is measured against is
        # the same class of conflict SEC-03 spent a P0 closing one layer down.
        # Two things keep that narrow. Editing is not approving or publishing:
        # STRATEGIC_PRIORITIES_APPROVE stays with the CD and the RVP, and
        # publication remains the Country Director's alone at the act
        # (_assert_master_author). And every confirmation is audited with the
        # actor and their role, so "who changed this figure" stays answerable.
        P.STRATEGIC_PRIORITIES_EDIT,
        P.MILESTONES_DEFINE,
        # IA distributes the approved Uganda annual targets to Program Leads
        # and approves their quarterly spreads (Uganda Master Priority Plan).
        P.STRATEGIC_PRIORITIES_ALLOCATE,
        P.MILESTONES_ALLOCATE,
        P.MILESTONES_VIEW_PROGRESS,
        P.BUSINESS_TRANSFORMATION_VIEW,
        P.BUSINESS_TRANSFORMATION_PORTFOLIO_VIEW,
        P.BUSINESS_TRANSFORMATION_SENSITIVE_VIEW,
        P.BUSINESS_TRANSFORMATION_EXPORT,
        P.BUSINESS_TRANSFORMATION_IA_VALIDATE,
        P.BUSINESS_TRANSFORMATION_PURPOSE_DEFINE,
    ],
    EdifyRole.PROGRAM_ACCOUNTANT: [
        # No SCHOOL_DIRECTORY_VIEW — finance/accountability only.
        P.SCHOOL_VIEW,
        P.PAYMENT_ACT,
        # Detail without summary was a modelling gap: the Accountant reads the
        # country budget page (READ_ROLES in country_budget_service) but the
        # matrix recorded no summary right. Summary is a subset of detail.
        P.BUDGET_VIEW_SUMMARY,
        P.BUDGET_VIEW_DETAIL,
        P.RATE_CARD_REFERENCE_VIEW,
        P.RATE_CARD_OPERATIONAL_VIEW,
        P.ACTIVITY_REFERENCE_COST_VIEW,
        P.ACTIVITY_OPERATIONAL_COST_VIEW,
        P.STRATEGIC_RESERVE_VIEW,
        P.ANALYTICS_VIEW,
        P.EXPORT,
        # Finance-implication view only — no staff/partner decision authority.
        P.LEADERSHIP_ENGINE_VIEW,
        # Finance execution + accountability + finance-decision review.
        P.BUDGET_INTELLIGENCE_VIEW,
        P.BUDGET_DECISION_REVIEW,
        P.STRATEGIC_PRIORITIES_VIEW,
        P.MILESTONES_VIEW_PROGRESS,
        # Lending-facility cash confirmation is the only lending projection
        # available to the Accountant. It never grants school-loan detail.
        P.BUSINESS_TRANSFORMATION_FACILITY_VIEW,
        P.BUSINESS_TRANSFORMATION_FACILITY_TRANSFER,
    ],
    EdifyRole.HUMAN_RESOURCES: [
        # §5 — authorized non-school programme activities.
        P.MANUAL_ACTIVITY_CREATE,
        # Policies and organisational manuals are HR's to write, publish and
        # administer, including the audience, the acknowledgement rules and the
        # private comments people leave beside their answers.
        P.UPLOADS_VIEW,
        P.DOCUMENTS_CREATE,
        P.DOCUMENTS_REVIEW,
        P.DOCUMENTS_PUBLISH,
        P.DOCUMENTS_ARCHIVE,
        P.DOCUMENTS_MANAGE_AUDIENCE,
        P.POLICIES_MANAGE_ACKNOWLEDGEMENTS,
        P.POLICIES_REVIEW_COMMENTS,
        # People surfaces only — no SCHOOL_DIRECTORY_VIEW, and no USER_MANAGE:
        # accounts are set up by the Admin alone (owner, 2026-10-09).
        P.STAFF_MANAGE,
        P.ANALYTICS_VIEW,
        P.STAFF_PERFORMANCE_VIEW,
        P.LEAVE_PLANNER_VIEW,
        P.DAILY_DEBRIEF_VIEW,
        # Staff & HR decision board + review.
        P.LEADERSHIP_ENGINE_VIEW,
        P.LEADERSHIP_DECISION_REVIEW,
        P.STRATEGIC_PRIORITIES_VIEW,
        P.MILESTONES_VIEW_PROGRESS,
    ],
    EdifyRole.PROJECT_COORDINATOR: [
        P.SSA_ACTIVITY_MAPPING_VIEW,
        # Explicitly granted directory access — assigns project schools.
        P.SCHOOL_VIEW,
        P.SCHOOL_DIRECTORY_VIEW,
        # Project eligibility IS an SSA judgement: evaluate_school_need()
        # admits a school only where its latest confirmed SSA is weak in one of
        # the project's target interventions. The coordinator was expected to
        # make that call against data they could not read.
        P.SSA_VIEW,
        P.PLANNING_VIEW,
        P.PLANNING_CREATE,
        P.MANUAL_ACTIVITY_CREATE,
        P.ACTIVITY_ASSIGN,
        P.ACTIVITY_CATALOGUE_VIEW,
        P.ACTIVITY_CATALOGUE_MANAGE_PROJECT_RULES,
        P.EVIDENCE_REVIEW,
        P.PROJECT_MANAGE,
        # The Special Project Coordinator authors Projects and turns them into
        # staff priorities, alongside IA, the Country Director and Admin.
        # Object scope still limits coordinators to Projects they manage.
        P.PROJECT_CONFIGURE_PRIORITIES,
        P.PROJECT_ASSIGN_SCHOOL,
        P.RATE_CARD_OPERATIONAL_VIEW,
        P.ACTIVITY_OPERATIONAL_COST_VIEW,
        P.COST_AMENDMENT_REQUEST,
        P.PARTNER_VIEW,
        # A coordinator schedules partner work on their projects' schools, so
        # they take it back too (owner, 2026-09-17: withdrawal "by all roles").
        # Not IA or the Regional Program Lead, whose oversight the same owner
        # defined as read-only over other people's activities.
        P.PARTNER_ASSIGNMENT_WITHDRAW,
        P.ANALYTICS_VIEW,
        # Project exports are constrained by the same coordinator project
        # scope as the on-screen planning and impact services.
        P.EXPORT,
        P.STRATEGIC_PRIORITIES_VIEW,
        P.MILESTONES_VIEW_PROGRESS,
    ],
    EdifyRole.PARTNER_ADMIN: [
        P.ACTIVITY_COMPLETE,
        P.PLANNING_VIEW,
        P.ACTIVITY_CATALOGUE_VIEW,
    ],
    EdifyRole.PARTNER_FIELD_OFFICER: [
        P.ACTIVITY_COMPLETE,
        P.PLANNING_VIEW,
        P.ACTIVITY_CATALOGUE_VIEW,
    ],
    EdifyRole.BUSINESS_TRANSFORMATION_OFFICER: [
        P.SCHOOL_VIEW,
        P.SCHOOL_DIRECTORY_VIEW,
        P.SSA_VIEW,
        P.PLANNING_VIEW,
        P.ACTIVITY_CATALOGUE_VIEW,
        P.ANALYTICS_VIEW,
        P.EXPORT,
        P.STRATEGIC_PRIORITIES_VIEW,
        P.MILESTONES_VIEW_PROGRESS,
        P.BUSINESS_TRANSFORMATION_VIEW,
        P.BUSINESS_TRANSFORMATION_PORTFOLIO_VIEW,
        P.BUSINESS_TRANSFORMATION_SENSITIVE_VIEW,
        P.BUSINESS_TRANSFORMATION_SALESFORCE_CONFIRM,
        P.BUSINESS_TRANSFORMATION_FACILITY_VIEW,
        P.BUSINESS_TRANSFORMATION_FACILITY_MANAGE,
        P.BUSINESS_TRANSFORMATION_ALLOCATION_MANAGE,
        P.BUSINESS_TRANSFORMATION_EXPORT,
        P.BUSINESS_TRANSFORMATION_PURPOSE_REVIEW,
    ],
    EdifyRole.MFI_PARTNER_ADMIN: [
        P.BUSINESS_TRANSFORMATION_VIEW,
        P.BUSINESS_TRANSFORMATION_PORTFOLIO_VIEW,
        P.BUSINESS_TRANSFORMATION_SENSITIVE_VIEW,
        P.BUSINESS_TRANSFORMATION_LOAN_WRITE,
        P.BUSINESS_TRANSFORMATION_DISBURSEMENT_WRITE,
        P.BUSINESS_TRANSFORMATION_REPAYMENT_WRITE,
        P.BUSINESS_TRANSFORMATION_REPAYMENT_REVERSE,
        P.BUSINESS_TRANSFORMATION_PORTFOLIO_CERTIFY,
        P.BUSINESS_TRANSFORMATION_MFI_MEMBER_MANAGE,
        P.BUSINESS_TRANSFORMATION_FACILITY_VIEW,
        P.BUSINESS_TRANSFORMATION_PURPOSE_REQUEST,
    ],
    EdifyRole.MFI_LOAN_OFFICER: [
        P.BUSINESS_TRANSFORMATION_VIEW,
        P.BUSINESS_TRANSFORMATION_PORTFOLIO_VIEW,
        P.BUSINESS_TRANSFORMATION_SENSITIVE_VIEW,
        P.BUSINESS_TRANSFORMATION_LOAN_WRITE,
        P.BUSINESS_TRANSFORMATION_DISBURSEMENT_WRITE,
        P.BUSINESS_TRANSFORMATION_REPAYMENT_WRITE,
        P.BUSINESS_TRANSFORMATION_FACILITY_VIEW,
        P.BUSINESS_TRANSFORMATION_PURPOSE_REQUEST,
    ],
    # Nothing on the web: a Cluster Leader's reach is the clusters assigned to
    # them, enforced by the gateway (platform/backend/internal/clusterlead),
    # never a country- or role-wide permission.
    EdifyRole.CLUSTER_LEADER: [],
}


# ── Partner-supported schools (owner, 2026-09-23) ───────────────────────────
# Granted to exactly the roles that already reach each surface, so the new keys
# name an authority rather than widen one: the Planning and Cluster pages'
# readers see the Responsible column; the Partner Oversight roles monitor; the
# roles that hand work to a Partner resolve and reassign what comes back. Admin
# inherits every key through the matrix above.
#
# PARTNER_SCHOOL_DIRECT_PLAN and PARTNER_SCHOOL_CLUSTER_PLAN gate nothing since
# the owner lifted the Partner-supported school lock (2026-09-28,
# apps.planning.partner_school_policy). The keys stay so stored role grants
# keep resolving.
_PARTNER_SUPPORT_GRANTS: dict[EdifyRole, tuple[Permission, ...]] = {
    EdifyRole.CCEO: (
        P.PARTNER_SUPPORT_VIEW,
        P.PARTNER_MONITORING_VIEW,
        P.PARTNER_RETURN_RESOLVE,
        P.PARTNER_ASSIGNMENT_REASSIGN,
        P.PARTNER_SCHOOL_DIRECT_PLAN,
        P.PARTNER_SCHOOL_CLUSTER_PLAN,
    ),
    EdifyRole.COUNTRY_PROGRAM_LEAD: (
        P.PARTNER_SUPPORT_VIEW,
        P.PARTNER_MONITORING_VIEW,
        P.PARTNER_RETURN_RESOLVE,
        P.PARTNER_ASSIGNMENT_REASSIGN,
        P.PARTNER_SCHOOL_DIRECT_PLAN,
        P.PARTNER_SCHOOL_CLUSTER_PLAN,
    ),
    EdifyRole.PROJECT_COORDINATOR: (
        P.PARTNER_SUPPORT_VIEW,
        P.PARTNER_RETURN_RESOLVE,
        P.PARTNER_ASSIGNMENT_REASSIGN,
        P.PARTNER_SCHOOL_DIRECT_PLAN,
        P.PARTNER_SCHOOL_CLUSTER_PLAN,
    ),
    EdifyRole.COUNTRY_DIRECTOR: (
        P.PARTNER_SUPPORT_VIEW,
        P.PARTNER_MONITORING_VIEW,
        P.PARTNER_MONITORING_COUNTRY,
        P.PARTNER_SCHOOL_DIRECT_PLAN,
    ),
    EdifyRole.IMPACT_ASSESSMENT: (
        P.PARTNER_SUPPORT_VIEW,
        P.PARTNER_MONITORING_VIEW,
        P.PARTNER_MONITORING_COUNTRY,
        P.PARTNER_SCHOOL_DIRECT_PLAN,
    ),
    EdifyRole.REGIONAL_VICE_PRESIDENT: (
        P.PARTNER_SUPPORT_VIEW,
        P.PARTNER_MONITORING_VIEW,
        P.PARTNER_MONITORING_COUNTRY,
    ),
    # The Regional Programme Lead holds Partner Oversight (PAGE_PERMISSIONS)
    # and partner_oversight_service._resolve_scope reads their regions, so they
    # monitor too; without this the sidebar entry answered 403. Their regional
    # scope comes from that resolver, not from PARTNER_MONITORING_COUNTRY.
    EdifyRole.REGIONAL_PROGRAM_LEAD: (P.PARTNER_MONITORING_VIEW,),
    EdifyRole.PROGRAM_ACCOUNTANT: (
        P.PARTNER_SUPPORT_VIEW,
        P.PARTNER_MONITORING_VIEW,
        P.PARTNER_MONITORING_COUNTRY,
        P.PARTNER_SCHOOL_DIRECT_PLAN,
    ),
}
for _role, _grants in _PARTNER_SUPPORT_GRANTS.items():
    ROLE_PERMISSIONS[_role] = [
        *ROLE_PERMISSIONS[_role],
        *(p for p in _grants if p not in ROLE_PERMISSIONS[_role]),
    ]


# ── Impact Assessment works with Admin's operational reach ──────────────────
# Owner, 2026-11-02: Impact Assessment "should have the same operational
# visibility and functionality as an administrator ... with only two
# exceptions": System Settings and User Management. So IA holds every key the
# Admin holds — today's and any added later, since this is derived rather than
# listed — less the ones below, on top of its own authorities (IA_VERIFY and
# the target and priority keys the Admin is denied). Admin's own exclusions
# (money approvals, disbursement) are not added by this: they were never the
# Admin's, so they do not pass through it.
IA_EXCLUDED_ADMIN_PERMISSIONS: frozenset[Permission] = frozenset(
    {
        # User management: the Users page, accounts, partner logins.
        Permission.USER_MANAGE,
        Permission.PARTNER_USER_MANAGE,
        # System settings: the security and platform-health endpoints.
        # PLANNING_RECALC gates the deployment-wide /api/system-health report
        # as well as the recompute (apps.system_health), which is why the IA
        # review of 2026-09-13 took it off this role.
        Permission.SYSTEM_ADMIN,
        Permission.PLANNING_RECALC,
        # Settings pages that set money and the activity master: Cost Settings
        # (/cost-settings, the rate card) and the Activity Catalogue
        # (/settings/activity-catalogue). IA reads both; it does not edit
        # them — "no field role may invent costs", and the verifier must not
        # set what the work it verifies is priced at.
        Permission.COST_SETTINGS_MANAGE,
        Permission.ACTIVITY_CATALOGUE_MANAGE,
        # HR's records (owner, 2026-12-30): other people's leave, and the
        # private comments beside a policy answer. The pages closed with them
        # are navigation.IA_HR_RECORD_PAGES.
        Permission.LEAVE_PLANNER_VIEW,
        Permission.POLICIES_REVIEW_COMMENTS,
    }
)
ROLE_PERMISSIONS[EdifyRole.IMPACT_ASSESSMENT] = [
    *ROLE_PERMISSIONS[EdifyRole.IMPACT_ASSESSMENT],
    *(
        p
        for p in ROLE_PERMISSIONS[EdifyRole.ADMIN]
        if p not in IA_EXCLUDED_ADMIN_PERMISSIONS
        and p not in ROLE_PERMISSIONS[EdifyRole.IMPACT_ASSESSMENT]
    ),
]

#: Roles that hold the platform's operational administration: the Admin, and
#: Impact Assessment outside user management and system settings. A check
#: that used to ask "is this the Admin?" for an operational power asks this.
OPERATIONAL_ADMIN_ROLES = frozenset(
    {EdifyRole.ADMIN.value, EdifyRole.IMPACT_ASSESSMENT.value}
)


def holds_operational_admin(principal_or_role) -> bool:
    """True for the Admin and for Impact Assessment (owner, 2026-11-02).

    For an operational power only: whether someone may manage users or
    system settings is still asked of the Admin role alone."""
    role = (
        principal_or_role
        if isinstance(principal_or_role, str)
        else getattr(principal_or_role, "active_role", None)
    )
    return role in OPERATIONAL_ADMIN_ROLES


def admin_is_also_cceo(roles, active_role: str | None = None) -> bool:
    """An Admin account is never a CCEO (owner, 2026-10-02: "remove admin from
    being a cceo. Admin should never be a CCEO").

    The super-admin used to carry both hats (accounts 0021) and so stood in
    every list of CCEOs: team rosters, targets, the monitors. True when an
    account holding Admin also holds CCEO or is acting as one. The user
    service refuses it, `user_admin_is_never_cceo` is the same rule in the
    database, and accounts 0036 took the hat off the accounts that had it.
    """
    held = set(roles or [])
    if EdifyRole.ADMIN.value not in held:
        return False
    return EdifyRole.CCEO.value in held or active_role == EdifyRole.CCEO.value


def permissions_for_role(role: EdifyRole | str) -> list[str]:
    """Return the permission keys for a role (accepts the enum or its value)."""
    if isinstance(role, str):
        try:
            role = EdifyRole(role)
        except ValueError:
            return []
    return [p.value for p in ROLE_PERMISSIONS.get(role, [])]


def all_permission_keys() -> list[str]:
    return [p.value for p in Permission]


__all__ = [
    "EdifyRole",
    "OPERATIONAL_ADMIN_ROLES",
    "holds_operational_admin",
    "Permission",
    "ROLE_PERMISSIONS",
    "permissions_for_role",
    "all_permission_keys",
]
