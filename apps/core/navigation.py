"""
Centralized role constants and navigation map.
"""

from __future__ import annotations

# Role constants
ADMIN = "ADMIN"
CCEO = "CCEO"
PL = "PL"
CD = "CD"
IA = "IA"
RVP = "RVP"
# The Regional Programme Lead: reads one region's Programme Leads and CCEOs.
RPL = "RPL"
# Direct reports of the RVP (owner, 2026-12-25).
ACD = "ACD"
RETL = "RETL"
OTC = "OTC"
HR = "HR"
ACCOUNTANT = "ACCOUNTANT"
PARTNER = "PARTNER"
PROJECT_COORDINATOR = "PROJECT_COORDINATOR"
BUSINESS_TRANSFORMATION = "BUSINESS_TRANSFORMATION"
MFI_ADMIN = "MFI_ADMIN"
MFI_OFFICER = "MFI_OFFICER"

ALL_ROLES = {
    ADMIN,
    CCEO,
    PL,
    CD,
    IA,
    RVP,
    RPL,
    ACD,
    RETL,
    OTC,
    HR,
    ACCOUNTANT,
    PARTNER,
    PROJECT_COORDINATOR,
    BUSINESS_TRANSFORMATION,
    MFI_ADMIN,
    MFI_OFFICER,
}

# Regional roles that plan, carry out and cost work of their own, as country
# staff do (2026-12-28). One list for every such role; their rights are
# rbac.REGIONAL_PLANNER_PERMISSIONS, and Go's list is orgstructure.Planners.
REGIONAL_PLANNERS = {OTC, RPL, RETL}

# These pages contain the Business Transformation Officer's specialist school
# portfolio. Unlike general support pages, even the technical Admin role does
# not inherit them: the product owner explicitly keeps this operating context
# inside the active BT role. The record-level Loans page follows the same
# least-privilege rule.
ROLE_EXCLUSIVE_PAGES = {
    "loans",
    "mfi_portal",
    "business_transformation_finance",
    "business_transformation_government",
}

# Impact Assessment opens every page the Admin opens (owner, 2026-11-02:
# "the same operational visibility and functionality as an administrator"),
# except these and HR's records below: User Management, and the System Settings and platform
# operations that keep the platform itself running — access and security,
# platform configuration, health, support desk, maintenance and data repair.
# A page added later is open to IA unless it is named here.
IA_ADMIN_ONLY_PAGES = frozenset(
    {
        # User management.
        "users",
        "admin_dashboard",
        # Access, security and platform configuration.
        "roles_permissions",
        "page_access_matrix",
        "workflow_rules",
        "region_district_setup",
        "notifications_mgmt",
        # Platform operations.
        "system_health",
        "admin_planning",
        "admin_my_plan",
        "admin_support_queue",
        "admin_incidents",
        "admin_maintenance",
        "data_repair",
    }
)

# Personnel records are HR's (owner, 2026-12-30: "Fix faults, close HR
# records"), which narrows the rule of 2026-11-02 above: Impact Assessment no
# longer opens the registers of people's pay, leave, performance, conduct,
# health, exits and hiring, nor HR's own workbench over them. They stay with
# HR, the Admin and the person's managers. What an officer needs to do field
# work stays open: who a colleague is, what they carry and when they are away.
# Everyone's own leave, performance and development pages are not here either.
IA_HR_RECORD_PAGES = frozenset(
    {
        # HR's workbench and figures.
        "hr_today",
        "hr_analytics",
        "hr_audit_log",
        "workforce_planning",
        # Hiring, joining and leaving.
        "recruitment",
        "candidate_pipeline",
        "onboarding",
        "offboarding",
        # Performance, talent and conduct.
        "performance_console",
        "performance_reviews",
        "recovery_plans",
        "succession_planning",
        "cpd_learning",
        "culture_engagement",
        "employee_relations",
        # Pay, recognition and wellbeing.
        "compensation_benefits",
        "payroll_readiness",
        "recognition",
        "pulse_surveys",
        "health_safety",
        "wellness",
        # Leave, and employment papers.
        "leave_approvals",
        "leave_tracker",
        "leave_policies",
        "compliance_register",
        "policies",
        "policy_compliance",
    }
)

# The Loans destination is advertised only to roles that operate or validate
# the record-level portfolio. Impact-only and executive roles use their scoped
# reporting surfaces instead.
BT_SPECIALIST_NAV_PAGES = {
    "loans",
    "business_transformation",
    "business_transformation_finance",
    "business_transformation_government",
    "business_transformation_reports",
}

# Sidebar information architecture is narrower than route authorization. These
# are the roles whose day-to-day work belongs in the field operations group;
# leadership and support roles may retain scoped read access through their own
# intelligence, verification, finance, or people workspaces.
# Admin is deliberately absent: Platform Operations observes field work
# through Team Plans, Support Tickets, Incidents and Search, and never
# carries a field workspace of its own.
FIELD_NAV_ROLES = {CCEO, PL, PROJECT_COORDINATOR}


def get_user_role_slug(user) -> str:
    """Normalize user active role to a standard role constant."""
    if not user or not user.is_authenticated:
        return ""
    role = getattr(user, "active_role", None)
    if not role:
        return ""

    mapping = {
        "Admin": "ADMIN",
        "CCEO": "CCEO",
        "Program Lead": "PL",
        "ProgramLead": "PL",
        "CountryDirector": "CD",
        "Country Director": "CD",
        "ImpactAssessment": "IA",
        "Impact Assessment": "IA",
        "RegionalVicePresident": "RVP",
        "Regional Vice President": "RVP",
        "RegionalProgramLead": "RPL",
        "Regional Program Lead": "RPL",
        "AssociateCountryDirector": "ACD",
        "RegionalEducationTechnologyLead": "RETL",
        "OnlineTrainingCoordinator": "OTC",
        "HumanResources": "HR",
        "Human Resources": "HR",
        "Accountant": "ACCOUNTANT",
        "ProjectCoordinator": "PROJECT_COORDINATOR",
        "Project Coordinator": "PROJECT_COORDINATOR",
        "PartnerAdmin": "PARTNER",
        "PartnerFieldOfficer": "PARTNER",
        "BusinessTransformationOfficer": "BUSINESS_TRANSFORMATION",
        "MfiPartnerAdmin": "MFI_ADMIN",
        "MfiLoanOfficer": "MFI_OFFICER",
    }
    return mapping.get(role, role.upper())


# Exact allowed roles for all views (for route gating)
PAGE_PERMISSIONS: dict[str, set[str]] = {
    # Main sidebar routes
    "dashboard": ALL_ROLES,
    "todos": ALL_ROLES,
    # Not the Programme Lead's (owner, 2026-09-13): the workspace gave a PL case
    # rows it could not act on. A PL's Business Transformation duty — school
    # financial-health support — runs from the school profile, which holds its
    # own permission (BUSINESS_TRANSFORMATION_SCHOOL_SUPPORT_MANAGE).
    "business_transformation": {
        BUSINESS_TRANSFORMATION,
        CD,
        IA,
        RVP,
        ADMIN,
        CCEO,
        HR,
        ACCOUNTANT,
        PARTNER,
        PROJECT_COORDINATOR,
    },
    "loans": {
        BUSINESS_TRANSFORMATION,
        CCEO,
        CD,
        IA,
        RVP,
        MFI_ADMIN,
        MFI_OFFICER,
    },
    "business_transformation_finance": {BUSINESS_TRANSFORMATION},
    "business_transformation_government": {BUSINESS_TRANSFORMATION},
    # A Programme Lead has no loan portfolio, so the page only ever rendered
    # empty for them (Programme Lead alignment, 2026-09-13).
    "business_transformation_reports": ALL_ROLES - {MFI_ADMIN, MFI_OFFICER, PL},
    "mfi_portal": {MFI_ADMIN, MFI_OFFICER},
    # Anyone can be handed a school action, so everyone can read their own
    # queue. Both views filter to the signed-in user's rows, so there is no
    # wider set for a permissive gate to expose.
    "my_actions": ALL_ROLES,
    # The Regional Programme Lead sends follow-ups to Programme Leads from
    # Team Oversight, and the confirmation says they are tracked here.
    "actions_sent": {PL, IA, CD, RVP, RPL, ADMIN},
    # The CCE Regional Lead's own records (owner, 2026-09-13): the engagement
    # log is theirs, training feedback reaches the Programme Lead it names and
    # that Lead's Country Director, and the monthly report goes to the RVP.
    # apps.cce_leadership.services decides which rows each role reads.
    "cce_engagements": {RPL, ADMIN},
    "cce_training_feedback": {PL, CD, RPL, ADMIN},
    "cce_reports": {RPL, RVP, ADMIN},
    # ── The Programme Lead's role description (owner, 2026-09-13) ──────────
    # Coaching the officers they line-manage: the lead writes the log, the
    # officer reads and acknowledges what was shared with them, and the
    # Country Director and the Regional Lead read their country's or region's
    # coaching (apps.cce_leadership.coaching decides the rows).
    "team_coaching": {PL, CD, RPL, ADMIN},
    "my_coaching": {CCEO, ADMIN},
    # Priority guidance the lead issues to the team: a tab of Priorities.
    "team_guidance": {PL, ADMIN},
    # The rollout of training programmes, school self-assessments and
    # spiritual transformation interventions across the lead's team.
    "programme_rollout": {PL, ADMIN},
    # The lead confirms the team's completed work before Impact Assessment
    # verifies it — the platform's most-used handoff, now with its own door.
    "pl_review_queue": {PL, ADMIN},
    # IA holds My Targets since 2026-09-03: assessment visits and verifications
    # are measured work, not just planned work.
    "my_target": {CCEO, PL, PROJECT_COORDINATOR, PARTNER, ADMIN, IA},
    # Supervised-team target oversight. `supervised_users` resolves a team only
    # for the PL (their supervisees) and the CD (country lens); every other
    # role got an empty page. Removed for the Accountant, who supervises nobody
    # and holds no programme-performance remit, and for the Project
    # Coordinator, who owns projects rather than a staff team.
    # NOTE: HR and IA are still listed and still resolve to an empty team —
    # out of scope for the field-role audit, flagged in the proposal.
    "team_targets": {PL, CD, HR, IA, RPL, ADMIN},
    # Supervision lenses over the country plan. Deliberately narrow: the PL
    # page resolves a team only for a Program Lead, and the country page is a
    # leadership review surface, not a field-planning one. Neither grants any
    # write access to the work it shows.
    # Dedicated oversight pages share a sidebar group. Field officers only
    # oversee partner work; team and country oversight belong to leadership.
    #
    # Widening a page permission widens every route behind it, which is how the
    # partner-oversight export hole opened earlier in this branch. The two
    # exports here now carry `@require_export_permission`, and the corrective
    # actions gate on their own authority rather than on page access — both
    # asserted in test_planning_oversight_access.py.
    # The Regional Programme Lead's home: their region's Programme Leads in
    # tabs, with each Lead's CCEOs grouped inside (owner, 2026-09-12).
    "team_planning_oversight": {PL, CD, RVP, RPL, IA, ACCOUNTANT, ADMIN},
    # IA reads the country lens too (owner, 2026-09-17: "Make sure IA has
    # country oversight (All the team activities but he cannot modify or edit
    # any of the team activities)"). They already held the TEAM lens, so the
    # country picture was the half they were missing and the route bounced
    # them to their own dashboard.
    #
    # Read-only falls out of the structure rather than being asserted: the
    # "Send to <PL>" action gates on `may_delegate(..., country=True)`, which
    # an IA does not pass, and both exports carry
    # `@require_export_permission`. Nothing on this page edits an activity.
    #
    # The Regional Programme Lead too (owner, 2026-11-18: "Give them
    # access"): their sidebar offered the page and the page refused them; the
    # regional roles work across every country.
    "country_planning_oversight": {CD, RVP, RPL, IA, ADMIN},
    # Staff Activity Log (owner, 2026-09-29), replacing Who's Online: a
    # Programme Lead reads the people they supervise, the Country Director the
    # country grouped by Programme Lead, the Admin the country for technical
    # support only (docs/STAFF_TIME_STANDARD.md §5).
    "staff_activity": {PL, CD, ADMIN},
    # The country map and, under it, the country portfolio (owner,
    # 2026-09-28: the portfolio left Country Oversight's tabs for the map
    # page). The same readers as Country Oversight.
    "country_map": {CD, RVP, RPL, IA, ADMIN},
    # The Planning Monitor, a page of its own under the Dashboard (owner,
    # 2026-09-29: "move the [monitor] on its own page and add it to the side
    # bar and place it below the Dashboard. Do the same for PL"): each
    # Programme Lead's and CCEO's plan against their 280 or 560, and its
    # execution and completion — the country for the CD, IA and RVP, a
    # Lead's own team for the PL, the region for the RPL. IA keeps the grant:
    # its monitors are Planning Oversight tabs (owner, 2026-09-30), and this
    # page sends an IA's old links and drill-downs there.
    "planning_monitor": {PL, IA, CD, RVP, RPL, ADMIN},
    # Cluster Oversight: the clusters analysed. Cluster Management became it
    # on 2026-10-17. Its rows are the reader's own clusters
    # (`cluster_queryset`), so a CCEO reads only theirs (owner, 2026-10-17:
    # "CCEOs should have access to cluster oversight but for only their
    # clusters") and the Country Director the country's. The Accountant
    # reads the whole page (owner, 2026-10-17), with no action to take.
    # Setting what the scores weigh is the Country Director's and Impact
    # Assessment's ("CD/IA should be able to configure weights").
    "cluster_oversight": {CCEO, PL, IA, CD, RVP, RPL, ACCOUNTANT, ADMIN},
    "cluster_scoring": {IA, CD, ADMIN},
    # Core School Oversight is the Core schools analysed; a CCEO reads their
    # own (owner, 2026-10-17, the Core School Intelligence brief, 10.1).
    "core_schools_oversight": {CCEO, PL, IA, CD, RVP, RPL, ADMIN},
    # The FY27 Weekly Report, read from the database (owner, 2026-10-20). A
    # CCEO reads their own row, a PL their own and their CCEOs'; "Only CD, IA,
    # HR, RVP Regional Program Leads" (owner, 2026-10-23), and Admin, read
    # everyone (`apps.team_performance.roster.EVERYONE_READERS`).
    "team_performance": {CCEO, PL, IA, CD, HR, RVP, RPL, ADMIN},
    # Country targets on that report are set by Impact Assessment or Admin
    # only (owner, 2026-10-20: "All country target should be set by either
    # IA or Admin"; the Country Director reads them).
    "team_performance_targets": {IA, ADMIN},
    # Partner-delivered work, grouped by partner. The PL owns team-level
    # monitoring of it and the CD sees the country picture; the CCEO reaches
    # the same records through the school they manage, so they do not need a
    # partner-shaped page and are not given one.
    #
    # Impact Assessment and the Accountant are here because they are IN this
    # chain, not observing it: verification gates payment and payment closes
    # the partner's work, and both were previously named as responsible on a
    # page neither could open. Their lens is country-wide, matching the queues
    # they already work from.
    # The CCEO is here to help the PL monitor, not to be monitored. They see
    # partner work at their own schools — the service scopes it — because the
    # person who knows the school is the first to notice a partner who has
    # gone quiet. The PL's decision queue is filtered by `supervising_pl_id`
    # and so stays empty for them: shared visibility, unchanged authority.
    "partner_oversight": {CCEO, PL, CD, RPL, RVP, IA, ACCOUNTANT, ADMIN},
    "my_performance": {
        CCEO,
        PL,
        CD,
        RVP,
        HR,
        IA,
        ACCOUNTANT,
        PROJECT_COORDINATOR,
        RPL,
        ACD,
        RETL,
        OTC,
        BUSINESS_TRANSFORMATION,
        ADMIN,
    },
    # The My Performance group's sibling links share my_performance's audience:
    # they are the same feature, reached at their own tab or page.
    "performance_conversations": {
        CCEO,
        PL,
        CD,
        RVP,
        HR,
        IA,
        ACCOUNTANT,
        PROJECT_COORDINATOR,
        RPL,
        ACD,
        RETL,
        OTC,
        BUSINESS_TRANSFORMATION,
        ADMIN,
    },
    "performance_development": {
        CCEO,
        PL,
        CD,
        RVP,
        HR,
        IA,
        ACCOUNTANT,
        PROJECT_COORDINATOR,
        RPL,
        ACD,
        RETL,
        OTC,
        BUSINESS_TRANSFORMATION,
        ADMIN,
    },
    "performance_values": {
        CCEO,
        PL,
        CD,
        RVP,
        HR,
        IA,
        ACCOUNTANT,
        PROJECT_COORDINATOR,
        RPL,
        ACD,
        RETL,
        OTC,
        BUSINESS_TRANSFORMATION,
        ADMIN,
    },
    "performance_documents": {
        CCEO,
        PL,
        CD,
        RVP,
        HR,
        IA,
        ACCOUNTANT,
        PROJECT_COORDINATOR,
        RPL,
        ACD,
        RETL,
        OTC,
        BUSINESS_TRANSFORMATION,
        ADMIN,
    },
    # Every Edify employee is PD-eligible (Partners are external org staff, not
    # on the Edify PD/BambooHR benefit) — one shared page for all of them.
    "my_professional_development": {
        CCEO,
        PL,
        CD,
        RVP,
        IA,
        ACCOUNTANT,
        HR,
        PROJECT_COORDINATOR,
        RPL,
        ACD,
        RETL,
        OTC,
        BUSINESS_TRANSFORMATION,
        ADMIN,
    },
    # CD, IA and the Accountant hold My Plan since 2026-09-03: an owner-approved
    # visit (apps.planning.visit_requests) lands on the requester's plan and
    # runs the ordinary lifecycle from there through to closure.
    "my_plan": {CCEO, PL, PARTNER, PROJECT_COORDINATOR, ADMIN, CD, IA, ACCOUNTANT}
    | REGIONAL_PLANNERS,
    # Field Debrief (§4/§20): CCEO/PL/Partner/ProjectCoordinator submit; CD/HR/
    # IA/RVP are read-only leadership-intelligence audiences — their actual
    # data is narrowed further by FieldDebriefService.scoped_queryset(), not
    # by this page-level gate (e.g. RVP only ever sees critical/escalated).
    "daily_debrief": {CCEO, PARTNER, PL, PROJECT_COORDINATOR, CD, HR, IA, RVP, ADMIN},
    "debriefs_list": {CCEO, PARTNER, PL, PROJECT_COORDINATOR, CD, HR, IA, RVP, ADMIN},
    "debrief_detail": {CCEO, PARTNER, PL, PROJECT_COORDINATOR, CD, HR, IA, RVP, ADMIN},
    # Field partners are external organisations — no leave entitlements.
    "personal_time_off": ALL_ROLES - {PARTNER},
    "leave_requests": ALL_ROLES,
    "leave_tracker": {HR, PL, CD, RVP, ADMIN},
    "leave_approvals": {PL, CD, RVP, HR, ADMIN},
    # IA is a valid covering_staff candidate in
    # CoverageAssignmentService.get_eligible_coverage_staff (IA<->IA / IA<->CD
    # coverage), so an IA staffer acting as cover must be able to reach this
    # page too.
    "leave_coverage": {CCEO, PL, CD, RVP, HR, ACCOUNTANT, IA, ADMIN},
    "leave_calendar": ALL_ROLES,
    "leave_policies": {HR, ADMIN},
    "public_holidays": ALL_ROLES,
    "team_availability": {PL, CD, RVP, HR, ADMIN},
    # Not the Regional Program Lead, who reaches schools through planning
    # oversight alone (owner, 2026-12-28).
    "schools": {CCEO, PL, PROJECT_COORDINATOR, IA, CD, RETL, OTC, ADMIN},
    # CD and the Accountant since 2026-09-02, for the same reason as
    # `planning`: a core visit they schedule is filed as a request the school's
    # owner approves (apps.planning.visit_requests). Core trainings stay the
    # owner's; the drawer refuses those roles.
    "core_schools": {CCEO, PL, IA, CD, ACCOUNTANT, ADMIN},
    "school_directory": {
        CCEO,
        PL,
        PROJECT_COORDINATOR,
        IA,
        CD,
        RETL,
        OTC,
        ADMIN,
    },
    "school_profile": {
        CCEO,
        PL,
        PROJECT_COORDINATOR,
        IA,
        CD,
        BUSINESS_TRANSFORMATION,
        RETL,
        OTC,
        ADMIN,
    },
    # The archive. IA and CD are here because closure data quality and country
    # closure trends are theirs to watch; RVP works from aggregates and is not.
    # The RVP reads the archive's figures and the year's closure impact, never
    # its schools (owner, 2026-10-19: School Closures' home is this page).
    "closed_schools": {CCEO, PL, IA, CD, RVP, ADMIN},
    # Core Trained, Core Graduate and Champion schools in one list (owner,
    # 2026-09-21). The same readers as the directory it complements: the
    # officers who plan the work, their Programme Lead, and the country roles
    # that watch whether it happens.
    "programme_schools": {CCEO, PL, IA, CD, ADMIN},
    "school_action_drawer": {CCEO, PL, PROJECT_COORDINATOR, IA, ADMIN},
    "school_upload": {IA, ADMIN},
    "clusters": {CCEO, PL, IA, CD, ADMIN},
    "cluster_planning": {CCEO, PL, IA, CD, ADMIN},
    "cluster_detail": {CCEO, PL, IA, CD, ADMIN},
    # A lender reads its own organization only, never the partner directory.
    "partners": ALL_ROLES - {MFI_ADMIN, MFI_OFFICER},
    "partner_detail": ALL_ROLES - {MFI_ADMIN, MFI_OFFICER},
    # The Programme Lead reads training and SSA reach per officer on
    # Programme Rollout instead (2026-09-13).
    "coverage": {CD, RVP, HR, PROJECT_COORDINATOR, ADMIN, IA},
    # Calendar is a shared read-only operational surface. The view applies its
    # own role-to-staff audience rule before returning schedules.
    "calendar": ALL_ROLES,
    # The CD plans plenty of non-school work (district trips, boot camps,
    # partner meetings), so they hold the planning surface too — the field-
    # event drawer is its entry point for them (owner, 2026-08-19).
    # Impact Assessment and the Accountant are here since 2026-09-02, for one
    # reason: it is where they schedule a visit into a CCEO's or PL's school.
    # The page's Schedule button opens the same drawer for them, and the
    # service files what they schedule as a request the school's owner must
    # approve before it takes effect (apps.planning.visit_requests). Nothing
    # else on the page is theirs to act on — every write behind it keeps its
    # own gate (owner, 2026-09-02).
    "planning": {CCEO, PL, PROJECT_COORDINATOR, CD, IA, ACCOUNTANT, ADMIN}
    | REGIONAL_PLANNERS,
    # The owner's approval queue and the requester's follow-up
    # (apps.planning.visit_requests). Not in the sidebar: owners reach it
    # from the To-Do and the notification, requesters from the notification.
    "visit_requests": {CCEO, PL, PROJECT_COORDINATOR, CD, IA, ACCOUNTANT, ADMIN},
    # Work Plan is the FY-level roll-up of the same activity ledger Planning
    # writes. Field planners keep it, and the leadership/verification roles
    # (CD, IA, HR) read it without being able to plan. The RVP gets aggregate
    # month bands only (the view hides operational rows) and the Accountant a
    # read-only finance lens — §18 of the Work Plan rebuild.
    "work_plan": {CCEO, PL, PROJECT_COORDINATOR, CD, RVP, IA, HR, ACCOUNTANT, ADMIN}
    | REGIONAL_PLANNERS,
    # The Project Coordinator owns weekly requests too — weekly_service's
    # _ROUTE_TO_CD names them explicitly — so locking them out of the page meant
    # they generated requests they could never see or confirm.
    "weekly_fund_request": {CCEO, PL, CD, IA, ACCOUNTANT, PROJECT_COORDINATOR, ADMIN}
    | REGIONAL_PLANNERS,
    # The CD since 2026-09-03: PL, Project Coordinator, IA and Accountant
    # weekly requests route to the Country Director, who had no queue page.
    "fund_approvals": {PL, CD, ADMIN},
    "fund_requests": {CCEO, PL, CD, IA, ACCOUNTANT, PROJECT_COORDINATOR, ADMIN}
    | REGIONAL_PLANNERS,
    # The Programme Lead's monthly submission to the CD is retired — the
    # country budget no longer reads it and the page only redirects to /budget.
    "monthly_request": {CD, RVP, ACCOUNTANT, IA, PROJECT_COORDINATOR, ADMIN},
    "my_budget": {CCEO, PL, CD, IA, ACCOUNTANT, ADMIN} | REGIONAL_PLANNERS,
    "monthly_budget": {CCEO, PL, CD, IA, ACCOUNTANT, ADMIN, RVP, PROJECT_COORDINATOR}
    | REGIONAL_PLANNERS,
    "country_budget": {CD, ACCOUNTANT, IA, RVP, ADMIN},
    "consolidated_fund_allocation": {CD, ACCOUNTANT, IA, RVP, ADMIN},
    "analytics": {
        CD,
        PL,
        IA,
        RVP,
        RPL,
        HR,
        ACCOUNTANT,
        PROJECT_COORDINATOR,
        CCEO,
        ADMIN,
    },
    # The Program Lead's decision-intelligence cockpit — strictly PL-scoped.
    "pl_analytics": {PL, ADMIN},
    # The Country Director's national leadership-intelligence cockpit — country-wide.
    "cd_analytics": {CD, ADMIN},
    # Not the Programme Lead's: its achieved counts are not portfolio-scoped
    # for a PL, and team achievement against allocated targets lives on Team
    # Oversight > Target Performance (Programme Lead alignment, 2026-09-13).
    "reports": {CD, IA, RVP, PROJECT_COORDINATOR, ADMIN},
    "completed_archive": {IA, ADMIN},
    "completed_activities": {CCEO, PL, PROJECT_COORDINATOR, IA, ADMIN, CD, ACCOUNTANT}
    | REGIONAL_PLANNERS,
    # The Admin's alone (owner, 2026-10-09: "Remove users from CD role and
    # restrict it to admin"), as USER_MANAGE is in apps/core/rbac.py: a role
    # must not hold a page whose every action the service refuses.
    "users": {ADMIN},
    # The Staff Setup Queue: uploaded schools whose account owner did not match
    # a staff profile, and the control that attaches one. It used to be gated
    # on `users`, which made it unreachable for Impact Assessment — the only
    # non-Admin role that runs the school upload, and so the one role that
    # produces this queue's contents. A school that lands unattached AND
    # unplaced (its district did not match either) used to be invisible to
    # everyone: country roles read `region__country`, its region is null, and
    # no staffer holds it, so no portfolio contained it either. The country
    # lens reaches it now (`apps.core.scoping.unplaced_school_q`) so it can be
    # seen and counted; attaching an owner here is still what hands it to a
    # staffer who can set its district, which sets its region and puts it back
    # on the region arm for good.
    #
    # Its own key rather than adding IA to `users`: that permission also gates
    # the user directory and account provisioning, which are not IA's
    # (owner, 2026-09-18).
    "staff_setup_queue": {CD, HR, IA, ADMIN},
    "roles_permissions": {ADMIN},
    "system_health": {ADMIN},
    "messages": ALL_ROLES,
    "notifications": ALL_ROLES,
    # Home: the phone's first tab and the native app's start page (owner,
    # 2026-10-21). Every figure and row on it is scoped to the reader by the
    # services it reads, so every signed-in role may open it.
    "home": ALL_ROLES,
    # Global search — the topbar search box renders for every authenticated
    # role, so every role may open the page; each results section is
    # scope-constrained inside the view (apps/core/scoping.py).
    "search": ALL_ROLES,
    # Specific sub-routes / components
    "admin_dashboard": {ADMIN},
    # Platform-operations workspaces (Admin-only).
    "admin_team_plans": {ADMIN},
    "admin_planning": {ADMIN},
    "admin_my_plan": {ADMIN},
    "admin_support_queue": {ADMIN},
    "admin_incidents": {ADMIN},
    "admin_maintenance": {ADMIN},
    "data_repair": {ADMIN},
    # Upload Center is the governed organisational-ingestion surface. Evidence
    # and PD proof stay on their owning workflow pages and do not grant access
    # here.
    "uploads": {ADMIN, IA, HR, CD, RVP} | {OTC},
    # Bulk completion of visits and trainings from a spreadsheet (owner,
    # 2026-11-02; apps.bulk_completion). The drawers stay every officer's way
    # to complete their own work the moment it is done.
    "bulk_completion": {IA, ADMIN},
    "policy_compliance": {HR, CD, PL, RVP, ADMIN},
    # Reporting a problem is every role's right, so intake is universal.
    "report_problem": ALL_ROLES,
    "audit_log": {ADMIN},
    "workflow_rules": {ADMIN},
    "page_access_matrix": {ADMIN},
    "region_district_setup": {ADMIN},
    "notifications_mgmt": {ADMIN},
    # ImpactAssessment is the role that actually generates school/SSA
    # upload batches (see "school_upload": {IA, ADMIN}) — it must be able to
    # reach the history of what it uploaded.
    "upload_history": {IA, ADMIN},
    "data_quality_center": {IA, ADMIN},
    "settings": ALL_ROLES,
    "help": ALL_ROLES,
    # CD raises flags, PL is assigned to act on them (apps/flags) — both
    # need the page; IA/Admin keep global read-only monitoring access.
    "quality_checks": {IA, CD, PL, ADMIN},
    # The upward decision channel, one level at a time: a CCEO or Project
    # Coordinator escalates to their Programme Lead, the PL to the CD, the CD
    # to the RVP; the addressee decides. Every principal in that chain needs
    # the page (rows are filtered again in the service).
    "escalations": {CCEO, PROJECT_COORDINATOR, PL, CD, RVP, ADMIN},
    # The Leadership Decision + Budget Intelligence engines. Both ran headless
    # for the platform's whole life — permissions granted, detectors firing,
    # no page to open. Audience matches LEADERSHIP_ENGINE_VIEW holders who can
    # act on what they see.
    # Not the Programme Lead's (2026-09-13): its insights are country- and
    # region-wide and the page let a PL review and rescan them deployment-wide.
    "decision_intelligence": {CD, RVP, ACCOUNTANT, HR, ADMIN},
    # Schools losing ground. Same audience as SSA intelligence; the service
    # withholds school identity from summary-only roles.
    "declining_schools": {CD, RVP, PL, IA, CCEO, PROJECT_COORDINATOR, ADMIN},
    # Read-only core-package health. The operational /core-schools page stays
    # {CCEO, PL, IA, ADMIN}; this is the leadership lens its KPIs used to link
    # to and then 403 on.
    "core_school_health": {CD, RVP, PL, IA, ADMIN},
    # Read-only decision history. Every role may open it; the service decides
    # whose decisions they see — deployment-wide for RVP/Admin, country for the
    # CD, own-decisions-only for everyone else.
    "decision_log": ALL_ROLES,
    # Staff directory permissions
    "staff": {HR, PL, CD, RVP, ADMIN},
    "staff_directory": {HR, PL, CD, RVP, ADMIN},
    # The Programme Lead's team home (owner, 2026-09-13). The CD and HR only
    # ever got an empty team here; they read people from the directory.
    "my_team": {PL, ADMIN},
    # Acting Leadership (apps.acting): a Programme Lead appoints an Acting
    # Programme Lead from their officers and a Country Director an Acting
    # Country Director from their Leads, for one month. Human Resources and
    # Admin read the record; an officer reads their own appointments, which
    # is why the CCEO is here and not in the sidebar entry.
    "acting_leadership": {PL, CD, HR, ADMIN, CCEO},
    "ssa": {IA, CD, RVP, PL, CCEO, ADMIN},
    # SSA Performance is an intelligence surface for every role. Its service
    # applies school/region/partner/project scope before computing any metric.
    "ssa_performance": ALL_ROLES,
    # SSA contribution analysis is portfolio-scoped for field staff/PLs and
    # country-wide for assurance/leadership roles. Small portfolios render an
    # honest insufficient-data state instead of being denied the evidence.
    "impact_analytics": {
        CCEO,
        PL,
        IA,
        CD,
        RVP,
        # "Using correlation analysis ... work with the Impact Assessment team
        # to monitor the efficacy of trainings" (CCE Regional Lead, 2026-09-13).
        RPL,
        ACCOUNTANT,
        PROJECT_COORDINATOR,
        ADMIN,
    },
    # School Visit Effectiveness: the shared visit↔SSA-change module — field
    # roles see their own delivery, leadership sees team/country strategy.
    "visit_effectiveness": {CCEO, PL, IA, CD, RVP, PROJECT_COORDINATOR, ADMIN},
    # IA Quality Analytics (/ia/dashboard/). The route resolved through the
    # `ia_` prefix fallback in permissions.py and the page was reachable only
    # by typing the URL — it had no key and no navigation. Named explicitly now
    # that it is an Analytics section.
    # The CD reads verification analytics since 2026-09-03 — the only
    # throughput view of the country's verification chain.
    "ia_dashboard": {IA, CD, ADMIN},
    # Closure quality. IA and Admin only: this is a data-quality worklist about
    # which closure records to distrust, not a report on how many schools the
    # country lost. Leadership gets that from the closure analytics on their own
    # surfaces, which count real closures and exclude the record errors listed
    # here — the same numbers with the corrections already applied.
    "closure_quality": {IA, ADMIN},
    # Where the country is losing schools, and what closing them did to the
    # plan. Deliberately a different page from closure_quality above: that one
    # is a worklist of records to distrust, this one is country performance,
    # and a single page mixing them leaves nobody sure which numbers they own.
    # RVP is here because the page carries no school-level rows: every table
    # aggregates to a district, region, reason or month, and the service scopes
    # to their assigned regions through scoped_school_queryset. A test asserts
    # no school name reaches an RVP's render, so adding a per-school list later
    # fails loudly rather than leaking quietly.
    "closure_impact": {CD, RVP, ADMIN},
    # Partner sub-routes
    "partner_today": {PARTNER, ADMIN},
    "partner_assignments": {PARTNER, ADMIN},
    "partner_schools": {PARTNER, ADMIN},
    "partner_activities": {PARTNER, ADMIN},
    "partner_evidence": {PARTNER, ADMIN},
    "partner_my_plan": {PARTNER, ADMIN},
    # The Partner Admin's team: add members, their logins and schools (owner,
    # 2026-11-06). Withheld from a team member (apps.partners.member_scope).
    "partner_users": {PARTNER, ADMIN},
    # Feature pages that previously had no key of their own
    "projects": {PROJECT_COORDINATOR, CD, PL, CCEO, IA, ADMIN},
    # Following a Special Project school by school (owner, 2026-09-21 and
    # 2026-09-24): "The staff except Project coordinator have read only
    # access." The CCEO and PL watch the schools they added to a project —
    # "Users want to see the schools they have assigned to the project so make
    # sure the tables for each of the project they have assigned schools to is
    # available to them" (owner, 2026-09-24; the CCEO had lost the page on
    # 2026-09-23 while still adding schools). IA watches every school, CD and
    # Admin read it as they read every country surface, all read only. The
    # Project Coordinator is in control of the work and reads every school in
    # their projects with the controls they hold — schedule, assign to a
    # partner, withdraw from a partner and reassign — each checked again by
    # the drawer's own route and by the service behind it.
    "project_monitoring": {CCEO, PL, IA, CD, ADMIN, PROJECT_COORDINATOR},
    # How many schools each staff member may add to each project (brief,
    # 2026-09-29). Set by the Project Coordinator who runs the project; Admin
    # keeps the platform-wide authority every project write honours. Staff
    # read their own allocations on Project Monitoring.
    "project_capacity": {PROJECT_COORDINATOR, ADMIN},
    "analytics_publishing": {CD, IA, ADMIN},
    # IA owns evidence assurance before records can enter finance and
    # leadership analytics, so the role must be able to open the shared
    # evidence dataset linked from its verification workspace.
    "evidence_center": {CCEO, PL, PARTNER, PROJECT_COORDINATOR, CD, IA, ADMIN},
    "cost_settings": {CD, ADMIN},
    # When a fiscal year opens for planning and whether a follow-up visit needs
    # a prior training (owner, 2026-09-15). planningPolicy.manage holders.
    "fy_planning_policy": {CD, ADMIN},
    # Moving a school or a district portfolio between staff (owner,
    # 2026-09-15). Admin and Impact Assessment; never the supervisor.
    "ownership_transfers": {ADMIN, IA},
    "cost_intelligence": {RVP, ACCOUNTANT},
    # IA queue pages (explicit entries so the sidebar can show them; route
    # gating already resolves these via the ia_ prefix fallback)
    # The Country Director reaches the queue and the workspace as the
    # fallback verifier: the one person who may certify an Impact Assessment
    # officer's OWN field work, which that officer may never verify
    # themselves (2026-09-03). The views narrow the CD to exactly that.
    "ia_verification_queue": {IA, CD, ADMIN},
    "ia_review_workspace": {IA, CD, ADMIN},
    "ia_partner_evidence": {IA, ADMIN},
    "ia_duplicates": {IA, ADMIN},
    "ia_compare": {IA, ADMIN},
    "ia_returned": {IA, ADMIN},
    "ia_history": {IA, ADMIN},
    # Verification as a pattern, sample checks and attribution (2026-09-03).
    # The CD reads all three: they are the country's quality picture.
    "ia_verification_analytics": {IA, CD, ADMIN},
    "ia_samples": {IA, CD, ADMIN},
    "ia_attribution": {IA, CD, ADMIN},
    "ia_upload_center": {IA, ADMIN},
    # The verification notices addressed to this reader. It resolved only
    # through the `ia_` prefix fallback; it has no sidebar door — every notice
    # already opens its record from the bell (IA review, 2026-09-13).
    "ia_notifications": {IA, ADMIN},
    # ── Impact Assessment by role description (IA review, 2026-09-13) ──────
    # The framework IA measures against; school evidence the SSA does not
    # capture (learning results, discipleship indicators, EdTech use); what
    # works across training, lending and EdTech; lending evidence to verify;
    # Most Significant Change stories to review; and impact reports, which the
    # RVP also reads because donor versions need the RVP's approval.
    "ia_framework": {IA, CD, ADMIN},
    "ia_school_evidence": {IA, CD, ADMIN},
    "ia_learning": {IA, CD, ADMIN},
    "ia_lending_evidence": {IA, CD, ADMIN},
    # The CD acknowledges stories where the country has one IA officer.
    "ia_stories": {IA, CD, ADMIN},
    "impact_reports": {IA, CD, RVP, ADMIN},
    # Finance operations sidebar visibility (views gate on "disbursements")
    "finance_advances": {ACCOUNTANT, ADMIN},
    "finance_partner_payments": {ACCOUNTANT, ADMIN},
    "finance_reimbursements": {ACCOUNTANT, ADMIN},
    "finance_batch_payments": {ACCOUNTANT, ADMIN},
    "finance_accountability": {ACCOUNTANT, ADMIN},
    "finance_approval_history": {ACCOUNTANT, ADMIN},
    # Finance sub-routes
    "disbursements": {ACCOUNTANT, ADMIN},
    "reimbursements": {ACCOUNTANT, ADMIN},
    "accountability": {ACCOUNTANT, ADMIN},
    "finance_action_drawer": {ACCOUNTANT, ADMIN},
    "weekly_fund_request_confirm": {ACCOUNTANT, ADMIN},
    "weekly_fund_request_self_funded": {ACCOUNTANT, ADMIN},
    "weekly_fund_request_disburse": {ACCOUNTANT, ADMIN},
    # HR Director HCOS Permissions
    "org_structure": {HR, ADMIN},
    "workforce_planning": {HR, CD, RVP, ADMIN},
    # A Country Director or the Regional Vice President approves a vacancy
    # (recruitment_service._VACANCY_APPROVER_ROLES), so both open it.
    "recruitment": {HR, CD, RVP, ADMIN},
    "candidate_pipeline": {HR, ADMIN},
    # The supervisor confirms a new colleague is ready and holds their
    # check-ins (owner, 2026-12-30). They arrive from a To-Do or a notice: it
    # is a menu entry for HR and the Admin alone.
    "onboarding": {HR, PL, CD, RVP, ADMIN},
    # RVP added: it approves the CD's own development and owns the region's
    # people investment, but had no PD oversight surface at all.
    "cpd_learning": {HR, PL, CD, RVP, ADMIN},
    "succession_planning": {HR, ADMIN},
    "performance_reviews": {HR, PL, CD, ADMIN},
    "performance_console": {HR, ADMIN},
    # The RVP and CD author here; HR gets read access because the coverage
    # report — which published priorities reached nobody — is theirs to act on,
    # and it lives nowhere else.
    # Priority Setting is a TAB of the Priorities page (owner, 2026-09-07),
    # so its readers are the page's readers. IA runs the distribution and
    # needs the source beside it; a PL reads the priorities their own
    # allocation comes from. Acting on a milestone still needs the define,
    # approve or allocate permission, which neither role gains here.
    # Read-only for the Regional Programme Lead: they follow up on the Leads'
    # priorities, and hold none of the write authorities (see rbac.py).
    "strategic_priorities": {RVP, RPL, CD, HR, ADMIN, IA, PL},
    # The Today workbench (roadmap Phase 5): the field roles' one primary
    # daily surface — route, next action, waiting-on-you, exceptions, the
    # proposed week, day completion.
    # Impact Assessment works its queue from the IA dashboard's Today view
    # (owner, 2026-09-14: Today lets every role act, not just read).
    "today": {CCEO, PL, PROJECT_COORDINATOR, IA, ADMIN},
    # Uganda Master Priority Plan distribution: IA distributes the approved
    # country targets to Program Leads (CD owns/publishes the master and
    # monitors); each PL distributes their team target to supervised CCEOs.
    "target_distribution": {IA, CD, ADMIN},
    # The canonical master table (§9): every staff role reads the SAME rows;
    # the target column is role-scoped (PL/CCEO see their own allocation).
    "priorities_master": {
        CCEO,
        PL,
        CD,
        IA,
        RVP,
        RPL,
        ACD,
        RETL,
        OTC,
        HR,
        PROJECT_COORDINATOR,
        ADMIN,
    },
    # A section of Priorities, not a separate system. Everyone who reads
    # priorities can see what each activity is measured against; only Impact
    # Assessment can change it, which the page enforces per control.
    "ssa_mapping": {CD, IA, RVP, PL, PROJECT_COORDINATOR, ADMIN},
    # §18 Extra Assigned Work: CD/PL assign, CCEO executes; Admin supports.
    # The RVP assigns to their direct reports, who carry the work out (owner,
    # 2026-12-25); apps.hr.extra_work decides who may assign to whom.
    "extra_work": {
        RVP,
        CD,
        PL,
        CCEO,
        HR,
        RPL,
        ACD,
        BUSINESS_TRANSFORMATION,
        RETL,
        OTC,
        # A regional lead's requests come here: without the page the
        # coordinator could not open or finish them (2026-12-29).
        PROJECT_COORDINATOR,
        ADMIN,
    },
    # HR's exception queue. Its items link to HR-only pages, so a Programme
    # Lead met a dead end on every row; the manager-owned exceptions reach the
    # PL on My Team instead (2026-09-13).
    "hr_today": {HR, CD, RVP, ADMIN},
    "team_target_distribution": {PL, ADMIN},
    "recovery_plans": {HR, PL, ADMIN},
    "culture_engagement": {HR, ADMIN},
    "employee_relations": {HR, ADMIN},
    "wellness": {HR, ADMIN},
    "compensation_benefits": {HR, ADMIN},
    "payroll_readiness": {HR, ACCOUNTANT, ADMIN},
    "compliance_register": {HR, ADMIN},
    "policies": {HR, ADMIN},
    "offboarding": {HR, ADMIN},
    "hr_analytics": {HR, CD, RVP, ADMIN},
    "hr_audit_log": {HR, ADMIN},
    # Rewards and wellbeing (2026-09-13): programmes the Regional HR Director
    # administers by name that had no page.
    "health_safety": {HR, ADMIN},
    "recognition": {HR, ADMIN},
    "pulse_surveys": {HR, ADMIN},
    # Everyone who works for Edify answers a pulse survey; partner and MFI
    # organisations are not staff.
    "staff_pulse": ALL_ROLES - {PARTNER, MFI_ADMIN, MFI_OFFICER},
}

# SVG Icon templates to display inside the sidebar
ICONS = {
    "dashboard": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M4 6a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2H6a2 2 0 01-2-2V6zM14 6a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2h-2a2 2 0 01-2-2V6zM4 16a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2H6a2 2 0 01-2-2v-2zM14 16a2 2 0 012-2h2a2 2 0 012 2v2a2 2 0 01-2 2h-2a2 2 0 01-2-2v-2z" /></svg>',
    "my_target": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 22c5.523 0 10-4.477 10-10S17.523 2 12 2 2 6.477 2 12s4.477 10 10 10z" /><path stroke-linecap="round" stroke-linejoin="round" d="M12 18c3.314 0 6-2.686 6-6s-2.686-6-6-6-6 2.686-6 6 2.686 6 6 6z" /><path stroke-linecap="round" stroke-linejoin="round" d="M12 14c1.105 0 2-.895 2-2s-.895-2-2-2-2 .895-2 2 .895 2 2 2z" /></svg>',
    "team_targets": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M17 20h5v-2a4 4 0 00-3-3.87M9 20H4v-2a4 4 0 013-3.87m6-1.13a4 4 0 10-4-4 4 4 0 004 4zm6 0a4 4 0 10-4-4" /></svg>',
    "my_professional_development": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 14l9-5-9-5-9 5 9 5z" /><path stroke-linecap="round" stroke-linejoin="round" d="M12 14l6.16-3.422A12.083 12.083 0 0121 15.5c0 2.485-4.03 4.5-9 4.5s-9-2.015-9-4.5a12.083 12.083 0 012.84-4.922L12 14z" /><path stroke-linecap="round" stroke-linejoin="round" d="M3 10v6" /></svg>',
    "my_plan": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M8 7V3m8 4V3m-9 8h10M5 21h14a2 2 0 002-2V7a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2zM12 11l2 2-4 4" /></svg>',
    "todos": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2m-6 9l2 2 4-4" /></svg>',
    "fund_approvals": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "daily_debrief": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12h6m-6 4h6m2 5H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z" /></svg>',
    "personal_time_off": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M8 7V3m8 4V3m-9 8h10M5 21h14a2 2 0 002-2V7a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2z" /></svg>',
    # Calendar reuses the shared calendar glyph (same drawing as
    # personal_time_off / monthly_request).
    "completed_activities": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "calendar": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M8 7V3m8 4V3m-9 8h10M5 21h14a2 2 0 002-2V7a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2z" /></svg>',
    "work_plan": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2" /></svg>',
    "schools": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M19 21V5a2 2 0 00-2-2H7a2 2 0 00-2 2v16m14 0h2m-2 0h-5m-9 0H3m2 0h5M9 7h1m-1 4h1m4-4h1m-1 4h1m-5 10v-5a1 1 0 011-1h2a1 1 0 011 1v5m-4 0h4" /></svg>',
    "core_schools": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 3l8 3v5c0 4.97-3.4 8.94-8 10-4.6-1.06-8-5.03-8-10V6l8-3z" /><path stroke-linecap="round" stroke-linejoin="round" d="M9.5 12l1.8 1.8 3.2-3.6" /></svg>',
    "clusters": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M19 11H5m14 0a2 2 0 012 2v6a2 2 0 01-2 2H5a2 2 0 01-2-2v-6a2 2 0 012-2m14 0V9a2 2 0 00-2-2M5 11V9a2 2 0 012-2m0 0V5a2 2 0 012-2h6a2 2 0 012 2v2M7 7h10" /></svg>',
    "partners": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M17 20h5v-2a3 3 0 00-5.356-1.857M17 20H7m10 0v-2c0-.656-.126-1.283-.356-1.857M7 20H2v-2a3 3 0 015.356-1.857M7 20v-2c0-.656.126-1.283.356-1.857m0 0a5.002 5.002 0 019.288 0M15 7a3 3 0 11-6 0 3 3 0 016 0zm6 3a2 2 0 11-4 0 2 2 0 014 0zM7 10a2 2 0 11-4 0 2 2 0 014 0z" /></svg>',
    "coverage": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M4 5a1 1 0 011-1h14a1 1 0 011 1v2a1 1 0 01-1 1H5a1 1 0 01-1-1V5zM4 13a1 1 0 011-1h6a1 1 0 011 1v6a1 1 0 01-1 1H5a1 1 0 01-1-1v-6zM16 13a1 1 0 011-1h2a1 1 0 011 1v6a1 1 0 01-1 1h-2a1 1 0 01-1-1v-6z" /></svg>',
    "planning": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2m-6 9l2 2 4-4" /></svg>',
    "weekly_fund_request": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M3 10h18M7 15h1m4 0h1m-7 4h12a3 3 0 003-3V8a3 3 0 00-3-3H6a3 3 0 00-3 3v8a3 3 0 003 3z" /></svg>',
    "monthly_request": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M8 7V3m8 4V3m-9 8h10M5 21h14a2 2 0 002-2V7a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2z" /></svg>',
    "my_budget": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 8c-1.657 0-3 .895-3 2s1.343 2 3 2 3 .895 3 2-1.343 2-3 2m0-8c1.11 0 2.08.402 2.599 1M12 8V7m0 1v8m0 0v1m0-1c-1.11 0-2.08-.402-2.599-1M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "country_budget": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /><path stroke-linecap="round" stroke-linejoin="round" d="M9 10a1 1 0 011-1h4a1 1 0 011 1v4a1 1 0 01-1 1h-4a1 1 0 01-1-1v-4z" /></svg>',
    "analytics": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M7 12l3-3 3 3 4-4M8 21h8a2 2 0 002-2V5a2 2 0 00-2-2H8a2 2 0 00-2 2v14a2 2 0 002 2z" /></svg>',
    "ssa_performance": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M3 12h4l2-7 4 14 2-7h6M5 21h14a2 2 0 002-2V5a2 2 0 00-2-2H5a2 2 0 00-2 2v14a2 2 0 002 2z" /></svg>',
    "impact_analytics": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9.663 17h4.674M12 3v1m6.364 1.636l-.707.707M21 12h-1M4 12H3m3.343-5.657l-.707-.707m2.828 9.9a5 5 0 117.072 0l-.548.547A3.374 3.374 0 0014 18.469V19a2 2 0 11-4 0v-.531c0-.895-.356-1.754-.988-2.386l-.548-.547z" /></svg>',
    "visit_effectiveness": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 20l-5.447-2.724A1 1 0 013 16.382V5.618a1 1 0 011.447-.894L9 7m0 13l6-3m-6 3V7m6 10l4.553 2.276A1 1 0 0021 18.382V7.618a1 1 0 00-.553-.894L15 4m0 13V4m0 0L9 7" /></svg>',
    "reports": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 17v-2m3 2v-4m3 4v-6m2 10H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z" /></svg>',
    "escalations": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M5 10l7-7m0 0l7 7m-7-7v18" /></svg>',
    "declining_schools": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M13 17h8m0 0v-8m0 8l-8-8-4 4-6-6" /></svg>',
    "core_school_health": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 3l8 3v5c0 4.97-3.4 8.94-8 10-4.6-1.06-8-5.03-8-10V6l8-3z" /><path stroke-linecap="round" stroke-linejoin="round" d="M9.5 12l1.8 1.8 3.2-3.6" /></svg>',
    "decision_log": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 8v4l3 3m6-3a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "decision_intelligence": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M20 13V6a2 2 0 00-2-2H6a2 2 0 00-2 2v7m16 0v5a2 2 0 01-2 2H6a2 2 0 01-2-2v-5m16 0h-2.586a1 1 0 00-.707.293l-2.414 2.414a1 1 0 01-.707.293h-3.172a1 1 0 01-.707-.293l-2.414-2.414A1 1 0 006.586 13H4" /></svg>',
    "projects": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M19 11H5m14 0a2 2 0 012 2v6a2 2 0 01-2 2H5a2 2 0 01-2-2v-6a2 2 0 012-2m14 0V9a2 2 0 00-2-2M5 11V9a2 2 0 012-2m0 0V5a2 2 0 012-2h6a2 2 0 012 2v2M7 7h10" /></svg>',
    "cost_settings": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M10.325 4.317c.426-1.756 2.924-1.756 3.35 0a1.724 1.724 0 002.573 1.066c1.543-.94 3.31.826 2.37 2.37a1.724 1.724 0 001.065 2.572c1.756.426 1.756 2.924 0 3.35a1.724 1.724 0 00-1.066 2.573c.94 1.543-.826 3.31-2.37 2.37a1.724 1.724 0 00-2.572 1.065c-.426 1.756-2.924 1.756-3.35 0a1.724 1.724 0 00-2.573-1.066c-1.543.94-3.31-.826-2.37-2.37a1.724 1.724 0 00-1.065-2.572c-1.756-.426-1.756-2.924 0-3.35a1.724 1.724 0 001.066-2.573c-.94-1.543.826-3.31 2.37-2.37.996.608 2.296.07 2.572-1.065z" /><path stroke-linecap="round" stroke-linejoin="round" d="M15 12a3 3 0 11-6 0 3 3 0 016 0z" /></svg>',
    "cost_intelligence": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M4 19V9m5 10V5m5 14v-7m5 7V3" /><path stroke-linecap="round" stroke-linejoin="round" d="m4 8 5-4 5 7 5-9" /></svg>',
    "analytics_publishing": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "finance_advances": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 8c-1.657 0-3 .895-3 2s1.343 2 3 2 3 .895 3 2-1.343 2-3 2m0-8c1.11 0 2.08.402 2.599 1M12 8V7m0 1v8m0 0v1m0-1c-1.11 0-2.08-.402-2.599-1M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "disbursements": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 8c-1.657 0-3 .895-3 2s1.343 2 3 2 3 .895 3 2-1.343 2-3 2m0-8c1.11 0 2.08.402 2.599 1M12 8V7m0 1v8m0 0v1m0-1c-1.11 0-2.08-.402-2.599-1M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "finance_partner_payments": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M17 9V7a2 2 0 00-2-2H5a2 2 0 00-2 2v6a2 2 0 002 2h2m2 4h10a2 2 0 002-2v-6a2 2 0 00-2-2H9a2 2 0 00-2 2v6a2 2 0 002 2zm7-5a2 2 0 11-4 0 2 2 0 014 0z" /></svg>',
    "finance_reimbursements": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15" /></svg>',
    "finance_batch_payments": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M19 11H5m14 0a2 2 0 012 2v6a2 2 0 01-2 2H5a2 2 0 01-2-2v-6a2 2 0 012-2m14 0V9a2 2 0 00-2-2M5 11V9a2 2 0 012-2m0 0V5a2 2 0 012-2h6a2 2 0 012 2v2M7 7h10" /></svg>',
    "finance_accountability": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12l2 2 4-4m5.618-4.016A11.955 11.955 0 0112 2.944a11.955 11.955 0 01-8.618 3.04A12.02 12.02 0 003 9c0 5.591 3.824 10.29 9 11.622 5.176-1.332 9-6.03 9-11.622 0-1.042-.133-2.052-.382-3.016z" /></svg>',
    "finance_approval_history": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 8v4l3 3m6-3a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "ia_verification_queue": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2m-6 9l2 2 4-4" /></svg>',
    "ia_duplicates": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M8 16H6a2 2 0 01-2-2V6a2 2 0 012-2h8a2 2 0 012 2v2m-6 12h8a2 2 0 002-2v-8a2 2 0 00-2-2h-8a2 2 0 00-2 2v8a2 2 0 002 2z" /></svg>',
    "ia_compare": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M8 7h12m0 0l-4-4m4 4l-4 4m0 6H4m0 0l4 4m-4-4l4-4" /></svg>',
    "ia_returned": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M16 15v-1a4 4 0 00-4-4H8m0 0l3 3m-3-3l3-3m9 14V5a2 2 0 00-2-2H6a2 2 0 00-2 2v14a2 2 0 002 2h12a2 2 0 002-2z" /></svg>',
    "ia_history": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 8v4l3 3m6-3a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "ia_upload_center": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M4 16v1a3 3 0 003 3h10a3 3 0 003-3v-1m-4-8l-4-4m0 0L8 8m4-4v12" /></svg>',
    "completed_archive": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M5 8h14M5 8a2 2 0 110-4h14a2 2 0 110 4M5 8v10a2 2 0 002 2h10a2 2 0 002-2V8m-9 4h4" /></svg>',
    "users": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 4.354a4 4 0 110 5.292M15 21H3v-1a6 6 0 0112 0v1zm0 0h6v-1a6 6 0 00-9-5.197M13 7a3 3 0 11-6 0 3 3 0 016 0z" /></svg>',
    "roles_permissions": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M15 7a2 2 0 012 2m-2 4a2 2 0 012 2m-2-4a2 2 0 11-4 0 2 2 0 014 0zM7 10a2 2 0 11-4 0 2 2 0 014 0zm0-10a2 2 0 11-4 0 2 2 0 014 0z" /></svg>',
    "system_health": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12l2 2 4-4m5.618-4.016A11.955 11.955 0 0112 2.944a11.955 11.955 0 01-8.618 3.04A12.02 12.02 0 003 9c0 5.591 3.824 10.29 9 11.622 5.176-1.332 9-6.03 9-11.622 0-1.042-.133-2.052-.382-3.016z" /></svg>',
    "messages": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M8 12h.01M12 12h.01M16 12h.01M21 12c0 4.418-4.03 8-9 8a9.863 9.863 0 01-4.255-.949L3 20l1.395-3.72C3.512 15.042 3 13.574 3 12c0-4.418 4.03-8 9-8s9 3.582 9 8z" /></svg>',
    "notifications": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M15 17h5l-1.405-1.405A2.032 2.032 0 0118 14.158V11a6.002 6.002 0 00-4-5.659V5a2 2 0 10-4 0v.341C7.67 6.165 6 8.388 6 11v3.159c0 .538-.214 1.055-.595 1.436L4 17h5m6 0v1a3 3 0 11-6 0v-1m6 0H9" /></svg>',
    "team_availability": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 19v-6a2 2 0 00-2-2H5a2 2 0 00-2 2v6a2 2 0 002 2h2a2 2 0 002-2zm0 0V9a2 2 0 012-2h2a2 2 0 012 2v10m-6 0a2 2 0 002 2h2a2 2 0 002-2m0 0V5a2 2 0 012-2h2a2 2 0 012 2v14a2 2 0 002 2h2a2 2 0 002-2z" /></svg>',
    "org_structure": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M19 21V5a2 2 0 00-2-2H7a2 2 0 00-2 2v16m14 0h2m-2 0h-5m-9 0H3m2 0h5M9 7h1m-1 4h1m4-4h1m-1 4h1m-5 10v-5a1 1 0 011-1h2a1 1 0 011 1v5m-4 0h4" /></svg>',
    "workforce_planning": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M17 20h5v-2a4 4 0 00-3-3.87M9 20H4v-2a4 4 0 013-3.87m6-1.13a4 4 0 10-4-4 4 4 0 004 4zm6 0a4 4 0 10-4-4" /></svg>',
    "recruitment": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M21 13.255A23.931 23.931 0 0112 15c-3.183 0-6.22-.62-9-1.745M16 6V4a2 2 0 00-2-2h-4a2 2 0 00-2 2v2m4 6h.01M5 20h14a2 2 0 002-2V8a2 2 0 00-2-2H5a2 2 0 00-2 2v10a2 2 0 002 2z" /></svg>',
    "candidate_pipeline": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2" /></svg>',
    "onboarding": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "cpd_learning": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 6.253v13m0-13C10.832 5.477 9.246 5 7.5 5S4.168 5.477 3 6.253v13C4.168 18.477 5.754 18 7.5 18s3.332.477 4.5 1.253m0-13C13.168 5.477 14.754 5 16.5 5c1.747 0 3.332.477 4.5 1.253v13C19.832 18.477 18.247 18 16.5 18c-1.746 0-3.332.477-4.5 1.253" /></svg>',
    "succession_planning": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M13 7h8m0 0v8m0-8l-8 8-4-4-6 6" /></svg>',
    "performance_reviews": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12h6m-6 4h6m2 5H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z" /></svg>',
    "strategic_priorities": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 3v3m0 12v3m9-9h-3M6 12H3m12 0a3 3 0 11-6 0 3 3 0 016 0zm5.196 0a8.196 8.196 0 11-16.392 0 8.196 8.196 0 0116.392 0z" /></svg>',
    "target_distribution": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 4v4m0 0-3-2m3 2 3-2M5 13l-2 3 3.5 1M19 13l2 3-3.5 1M12 12v4m0 0-4 3m4-3 4 3" /></svg>',
    "today": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 8v4l2.5 2.5M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0z" /></svg>',
    "team_target_distribution": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M17 20h5v-2a3 3 0 0 0-5.356-1.857M17 20H7m10 0v-2c0-.656-.126-1.283-.356-1.857M7 20H2v-2a3 3 0 0 1 5.356-1.857M7 20v-2c0-.656.126-1.283.356-1.857m0 0a5.002 5.002 0 0 1 9.288 0M15 7a3 3 0 1 1-6 0 3 3 0 0 1 6 0zm6 3a2 2 0 1 1-4 0 2 2 0 0 1 4 0zM7 10a2 2 0 1 1-4 0 2 2 0 0 1 4 0z" /></svg>',
    "performance_console": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2m-3 7h3m-3 4h3m-6-4h.01M9 16h.01" /></svg>',
    "recovery_plans": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 9v2m0 4h.01m-6.938 4h13.856c1.54 0 2.502-1.667 1.732-3L13.732 4c-.77-1.333-2.694-1.333-3.464 0L3.34 16c-.77 1.333.192 3 1.732 3z" /></svg>',
    "culture_engagement": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M14.828 14.828a4 4 0 01-5.656 0M9 10h.01M15 10h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "employee_relations": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 15v2m-6 4h12a2 2 0 002-2v-6a2 2 0 00-2-2H6a2 2 0 00-2 2v6a2 2 0 002 2zm10-10V7a4 4 0 00-8 0v4h8z" /></svg>',
    "wellness": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M4.318 6.318a4.5 4.5 0 000 6.364L12 20.364l7.682-7.682a4.5 4.5 0 00-6.364-6.364L12 7.636l-1.318-1.318a4.5 4.5 0 00-6.364 0z" /></svg>',
    "compensation_benefits": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 8c-1.657 0-3 .895-3 2s1.343 2 3 2 3 .895 3 2-1.343 2-3 2m0-8c1.11 0 2.08.402 2.599 1M12 8V7m0 1v8m0 0v1m0-1c-1.11 0-2.08-.402-2.599-1M21 12a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "payroll_readiness": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    "compliance_register": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12l2 2 4-4m5.618-4.016A11.955 11.955 0 0112 2.944a11.955 11.955 0 01-8.618 3.04A12.02 12.02 0 003 9c0 5.591 3.824 10.29 9 11.622 5.176-1.332 9-6.03 9-11.622 0-1.042-.133-2.052-.382-3.016z" /></svg>',
    "policies": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 6.253v13m0-13C10.832 5.477 9.246 5 7.5 5S4.168 5.477 3 6.253v13C4.168 18.477 5.754 18 7.5 18s3.332.477 4.5 1.253m0-13C13.168 5.477 14.754 5 16.5 5c1.747 0 3.332.477 4.5 1.253v13C19.832 18.477 18.247 18 16.5 18c-1.746 0-3.332.477-4.5 1.253" /></svg>',
    "offboarding": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M17 16l4-4m0 0l-4-4m4 4H7m6 4v1a3 3 0 01-3 3H6a3 3 0 01-3-3V7a3 3 0 013-3h4a3 3 0 013 3v1" /></svg>',
    "hr_analytics": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M7 12l3-3 3 3 4-4M8 21h8a2 2 0 002-2V5a2 2 0 00-2-2H8a2 2 0 00-2 2v14a2 2 0 002 2z" /></svg>',
    "hr_audit_log": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 8v4l3 3m6-3a9 9 0 11-18 0 9 9 0 0118 0z" /></svg>',
    # Rewards and wellbeing (2026-09-13): a shield for health and safety, a
    # star for recognition, a heartbeat line for the staff pulse.
    "health_safety": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 3l7 3v5c0 5-3.5 8.5-7 10-3.5-1.5-7-5-7-10V6l7-3z" /><path stroke-linecap="round" stroke-linejoin="round" d="M12 9v6m-3-3h6" /></svg>',
    "recognition": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 3l2.6 5.3 5.9.9-4.3 4.1 1 5.8L12 16.4l-5.2 2.7 1-5.8L3.5 9.2l5.9-.9L12 3z" /></svg>',
    "pulse_surveys": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M3 12h4l2-5 4 10 2-5h6" /></svg>',
    "my_performance": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 19v-6a2 2 0 00-2-2H5a2 2 0 00-2 2v6a2 2 0 002 2h2a2 2 0 002-2zm0 0V9a2 2 0 012-2h2a2 2 0 012 2v10m-6 0a2 2 0 002 2h2a2 2 0 002-2m0 0V5a2 2 0 012-2h2a2 2 0 012 2v14a2 2 0 01-2 2h-2a2 2 0 01-2-2z" /></svg>',
    "performance_conversations": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M8 12h.01M12 12h.01M16 12h.01M21 12c0 4.418-4.03 8-9 8a9.863 9.863 0 01-4.255-.949L3 20l1.395-3.72C3.512 15.042 3 13.574 3 12c0-4.418 4.03-8 9-8s9 3.582 9 8z" /></svg>',
    "performance_development": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M12 14l9-5-9-5-9 5 9 5z" /><path stroke-linecap="round" stroke-linejoin="round" d="M12 14l6.16-3.422a12.083 12.083 0 01.665 6.479A11.952 11.952 0 0012 20.055a11.952 11.952 0 00-6.824-2.998 12.078 12.078 0 01.665-6.479L12 14z" /></svg>',
    "performance_values": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M4.318 6.318a4.5 4.5 0 000 6.364L12 20.364l7.682-7.682a4.5 4.5 0 00-6.364-6.364L12 7.636l-1.318-1.318a4.5 4.5 0 00-6.364 0z" /></svg>',
    "performance_documents": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12h6m-6 4h6m2 5H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z" /></svg>',
    # These four were registered in SIDEBAR_ITEMS with no matching icon, so
    # ICONS.get(...) returned "" and the sidebar rendered an empty icon slot for
    # them. Harmless-looking on a 240px sidebar next to a label; fatal in a
    # bottom navigation tab, where the icon is the primary affordance and the
    # label is a 11px caption under it.
    "staff": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M17 20h5v-2a4 4 0 00-3-3.87M9 20H4v-2a4 4 0 013-3.87m3-2.13a4 4 0 100-8 4 4 0 000 8zm7 0a3 3 0 100-6 3 3 0 000 6z" /></svg>',
    "leave_approvals": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 12l2 2 4-4m-9 9h10a2 2 0 002-2V7a2 2 0 00-2-2h-1V3m-8 2H6a2 2 0 00-2 2v10a2 2 0 002 2zm2-16v4" /></svg>',
    "admin_support_queue": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M18.364 5.636l-3.536 3.536m0 5.656l3.536 3.536M9.172 9.172L5.636 5.636m3.536 9.192l-3.536 3.536M21 12a9 9 0 11-18 0 9 9 0 0118 0zm-6 0a3 3 0 11-6 0 3 3 0 016 0z" /></svg>',
    "ssa": '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M9 17v-4m3 4v-8m3 8v-2M5 21h14a2 2 0 002-2V5a2 2 0 00-2-2H5a2 2 0 00-2 2v14a2 2 0 002 2z" /></svg>',
}

# Keep every registered destination visually discoverable in the expanded,
# collapsed and mobile navigation. These aliases intentionally reuse the
# platform's established line-icon vocabulary instead of adding a second icon
# library for conceptually identical actions.
ICONS.update(
    {
        "team_planning_oversight": ICONS["planning"],
        "partner_assignments": ICONS["planning"],
        "country_planning_oversight": ICONS["work_plan"],
        "staff_activity": ICONS["users"],
        "country_map": ICONS["coverage"],
        "planning_monitor": ICONS["team_targets"],
        "cluster_oversight": ICONS["clusters"],
        "core_schools_oversight": ICONS["core_schools"],
        "team_performance": ICONS["team_targets"],
        "partner_oversight": ICONS["partners"],
        "my_actions": ICONS["todos"],
        "actions_sent": ICONS["escalations"],
        "cce_engagements": ICONS["todos"],
        "cce_reports": ICONS["reports"],
        "cce_training_feedback": ICONS["escalations"],
        "team_coaching": ICONS["performance_conversations"],
        "my_coaching": ICONS["performance_conversations"],
        "team_guidance": ICONS["strategic_priorities"],
        "programme_rollout": ICONS["ssa"],
        "pl_review_queue": ICONS["fund_approvals"],
        "ia_framework": ICONS["strategic_priorities"],
        "ia_school_evidence": ICONS["ia_upload_center"],
        "ia_learning": ICONS["impact_analytics"],
        "ia_lending_evidence": ICONS["disbursements"],
        "ia_stories": ICONS["performance_conversations"],
        "impact_reports": ICONS["reports"],
        "my_team": ICONS["team_targets"],
        "acting_leadership": ICONS["team_targets"],
        "uploads": ICONS["ia_upload_center"],
        "closed_schools": ICONS["completed_archive"],
        "programme_schools": ICONS["core_schools"],
        "project_monitoring": ICONS["projects"],
        "project_capacity": ICONS["projects"],
        "leave_tracker": ICONS["team_availability"],
        "priorities_master": ICONS["target_distribution"],
        "ssa_mapping": ICONS["target_distribution"],
        "extra_work": ICONS["todos"],
        "hr_today": ICONS["todos"],
        "admin_my_plan": ICONS["my_plan"],
        "admin_planning": ICONS["planning"],
        "admin_team_plans": ICONS["team_targets"],
        "admin_incidents": ICONS["recovery_plans"],
        "admin_maintenance": ICONS["calendar"],
        "data_repair": ICONS["cost_settings"],
        "fy_planning_policy": ICONS["calendar"],
        "ownership_transfers": ICONS["staff"],
        "leave_policies": ICONS["policies"],
        "policy_compliance": ICONS["compliance_register"],
        "business_transformation": ICONS["partners"],
        "loans": ICONS["disbursements"],
    }
)

ICONS["home"] = (
    '<svg class="app-sidebar__item-icon-svg" fill="none" viewBox="0 0 24 24" '
    'stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" '
    'd="M3 10.5 12 3l9 7.5M5 9v10a1 1 0 001 1h4v-6h4v6h4a1 1 0 001-1V9" /></svg>'
)

DEFAULT_SIDEBAR_ICON = ICONS["dashboard"]

# ── The Impact Assessment workspace (IA review, owner, 2026-09-13) ───────────
# One registry for every Impact Assessment page, clustered by the five
# responsibilities in the role description plus the data quality and
# verification work that underpins them. The sidebar carries a few doors per
# responsibility; this strip carries every page, so a reader who arrives on
# any IA page — a record they were sent to review included (prefix matching:
# /ia/verification/<id>/ stays inside "Verification Queue") — keeps one
# stable way around the role.
#
# The shared pages Impact Assessment reads (Programme Output Reports, the
# Decision Log, Publishing) live here; the first two have sidebar entries of
# their own as well. The SSA,
# Declining Schools, Core School Health, Contribution Analysis and Visit
# Effectiveness sections left the strip with the Analytics entry (owner,
# 2026-10-19): their readings are the oversight pages below, and their old
# addresses open those pages (views/analytics_retired.py).
#
# Each section keeps its own route, view, permission and browser history.
IA_SECTIONS = [
    {
        "key": "dashboard",
        "label": "Dashboard",
        "url": "/ia/dashboard/",
        "page_key": "ia_dashboard",
        "match": "exact",
        "cluster": "overview",
        "description": "School outcomes, assessment collection, impact reports and verification work.",
    },
    # 1. Framework development & strategy.
    {
        "key": "framework",
        "label": "Measurement Framework",
        "url": "/ia/framework/",
        "page_key": "ia_framework",
        "cluster": "framework",
        "description": "Outcome areas, indicators, measurement rules and loan purposes.",
    },
    # 2. Baseline and field data collection.
    {
        "key": "school_evidence",
        "label": "School Evidence",
        "url": "/ia/school-evidence/",
        "page_key": "ia_school_evidence",
        "cluster": "collection",
        "description": "Learning results, discipleship indicators and EdTech checks.",
    },
    {
        "key": "ssa_upload",
        "label": "SSA Upload Center",
        "url": "/ssa/upload/",
        "page_key": "ia_upload_center",
        "cluster": "collection",
        # Upload history (/ssa/upload/history/) and each batch's result sit
        # under this section and are linked from the upload pages.
        "description": "Import SSA scores, follow each batch to its result, and read the upload history.",
    },
    {
        "key": "unmatched_ssa",
        "label": "Unmatched SSA",
        "url": "/ssa/unmatched",
        "page_key": "data_quality_center",
        "match": "exact",
        "cluster": "collection",
        "description": "Imported SSA records that cannot yet be linked to a school.",
    },
    # 3. Evaluating school progress.
    {
        "key": "stories",
        "label": "Most Significant Change",
        "url": "/ia/stories/",
        "page_key": "ia_stories",
        "cluster": "progress",
        "description": "Change stories to review before they count as discipleship evidence.",
    },
    # 4. Data analysis and performance tracking.
    {
        "key": "learning",
        "label": "Programme Learning",
        "url": "/ia/learning/",
        "page_key": "ia_learning",
        "cluster": "learning",
        "description": "What works across training, lending, EdTech and visits.",
    },
    {
        "key": "lending_evidence",
        "label": "Lending Evidence",
        "url": "/ia/lending-evidence/",
        "page_key": "ia_lending_evidence",
        "cluster": "learning",
        "description": "Loan-use evidence to verify, and financed schools' outcomes.",
    },
    # 5. Stakeholder reporting and accountability.
    {
        "key": "impact_reports",
        "label": "Impact Reports",
        "url": "/ia/impact-reports/",
        "page_key": "impact_reports",
        "cluster": "accountability",
        "description": "Impact reports from draft through review to each audience's release.",
    },
    {
        # /reports reports delivery against targets, not impact; the label
        # says so for IA, who also writes the impact reports above.
        "key": "output_reports",
        "label": "Programme Output Reports",
        "url": "/reports",
        "page_key": "reports",
        "match": "exact",
        "cluster": "accountability",
        "description": "Standing reports on programme delivery and outputs.",
    },
    {
        "key": "publishing",
        "label": "Publishing",
        "url": "/analytics/publishing",
        "page_key": "analytics_publishing",
        "cluster": "accountability",
        "description": "What has been published to the wider organisation.",
    },
    {
        "key": "decision_log",
        "label": "Decision Log",
        "url": "/decision-log",
        "page_key": "decision_log",
        "cluster": "accountability",
        "description": "What leadership decided, by whom, on what evidence.",
    },
    {
        # Country Oversight — every team's planned and delivered work, read
        # only (owner, 2026-09-17: "Make sure IA has country oversight (All
        # the team activities but he cannot modify or edit any of the team
        # activities)"). It supersedes the 2026-09-13 reading that IA needs no
        # oversight page because it supervises no team: IA assesses what the
        # country delivered, and could not see the country.
        #
        # The COUNTRY lens rather than the team one, because that is the one
        # that holds every Programme Lead at once. Read-only is structural,
        # not a promise: "Send to <PL>" gates on may_delegate(country=True)
        # and the exports on require_export_permission, so an IA opening this
        # page can read every lens and act on none of it.
        "key": "country_oversight",
        "label": "Country Oversight",
        "url": "/country-planning-oversight/",
        "page_key": "country_planning_oversight",
        "cluster": "data_quality",
        "description": "Every team's planned and delivered work, country-wide and read-only.",
    },
    {
        "key": "cluster_oversight",
        "label": "Cluster Oversight",
        "url": "/cluster-oversight/",
        "page_key": "cluster_oversight",
        "cluster": "data_quality",
        "description": "Clusters analysed: attendance, SSA movement and impact.",
    },
    {
        "key": "core_schools_oversight",
        "label": "Core Schools Oversight",
        "url": "/core-schools-oversight/",
        "page_key": "core_schools_oversight",
        "cluster": "data_quality",
        "description": "Country core school packages, matrix progress and status.",
    },
    # The data quality and verification work every judgement above rests on.
    {
        "key": "activities",
        "label": "Verification Queue",
        "url": "/ia/verification/",
        "page_key": "ia_verification_queue",
        "cluster": "data_quality",
        "description": "Staff submissions awaiting evidence and Salesforce checks.",
    },
    {
        "key": "partner_evidence",
        "label": "Partner Evidence",
        "url": "/ia/partner-evidence/",
        "page_key": "ia_partner_evidence",
        "cluster": "data_quality",
        "description": "Partner submissions awaiting review and Salesforce confirmation.",
    },
    {
        "key": "ssa_verification",
        "label": "SSA Verification",
        "url": "/ssa/verification/",
        "page_key": "ssa",
        "match": "exact",
        "cluster": "data_quality",
        "description": "SSA records waiting for a verifier other than their collector.",
    },
    {
        "key": "returned",
        "label": "Returned Activities",
        "url": "/ia/returned/",
        "page_key": "ia_returned",
        "cluster": "data_quality",
        "description": "Work sent back for correction and not yet resubmitted.",
    },
    {
        "key": "evidence",
        "label": "Evidence Review",
        "url": "/evidence/",
        "page_key": "evidence_center",
        "match": "exact",
        "cluster": "data_quality",
        "description": "Proof packets across activities in IA scope.",
    },
    {
        "key": "duplicates",
        "label": "Duplicate Review",
        "url": "/ia/duplicates/",
        "page_key": "ia_duplicates",
        "cluster": "data_quality",
        "description": "Activities flagged as potential duplicates.",
    },
    {
        "key": "compare",
        "label": "Evidence Compare",
        "url": "/ia/compare/",
        "page_key": "ia_compare",
        "cluster": "data_quality",
        "description": "Planned against delivered, with the evidence side by side.",
    },
    {
        "key": "history",
        "label": "Verification History",
        "url": "/ia/history/",
        "page_key": "ia_history",
        "cluster": "data_quality",
        "description": "Every verification decision, with who made it.",
    },
    {
        "key": "verification_analytics",
        "label": "Verification Analytics",
        "url": "/ia/analytics/",
        "page_key": "ia_verification_analytics",
        "cluster": "data_quality",
        "description": "Verification throughput, return reasons and verifier patterns.",
    },
    {
        "key": "samples",
        "label": "Sample Checks",
        "url": "/ia/samples/",
        "page_key": "ia_samples",
        "cluster": "data_quality",
        "description": "Verified work drawn for a second look by another verifier.",
    },
    {
        "key": "data_quality",
        "label": "Data Quality",
        "url": "/admin-panel/data-quality-center",
        "page_key": "data_quality_center",
        "match": "exact",
        "cluster": "data_quality",
        "description": "Coverage gaps, duplicates and invalid operational records.",
    },
]


# ── The Leave workspace ───────────────────────────────────────────────────────
# Your own leave, who is covering, and the calendar those two are decided
# against — three sidebar links for one question ("who is off, and does that
# matter?"). They are sections of the page you already open to book leave.
LEAVE_SECTIONS = [
    {
        "key": "my_leave",
        "label": "My Leave",
        "url": "/personal-time-off/",
        "page_key": "personal_time_off",
        "cluster": "leave",
        "description": "Your balance, requests and time off.",
    },
    {
        "key": "coverage",
        "label": "Coverage",
        "url": "/leave/coverage",
        "page_key": "leave_coverage",
        "cluster": "leave",
        "description": "Who covers whose work while they are away.",
    },
    {
        "key": "holidays",
        "label": "Holidays & Blackouts",
        "url": "/public-holidays",
        "page_key": "public_holidays",
        "cluster": "leave",
        "description": "Public holidays and periods leave cannot be taken.",
    },
    # The approver's side of the same question (Programme Lead alignment,
    # 2026-09-13): the requests to decide, the team's balances and cover, and
    # who is away when. Approvers used to reach these from three sidebar links
    # in two groups; people without the keys never see them.
    {
        "key": "approvals",
        "label": "Approvals",
        "url": "/leave/approvals",
        "page_key": "leave_approvals",
        "cluster": "team_leave",
        "description": "Leave requests waiting for your decision.",
    },
    {
        "key": "tracker",
        "label": "Leave Tracker",
        "url": "/leave/tracker",
        "page_key": "leave_tracker",
        "cluster": "team_leave",
        "description": "Balances, upcoming leave and cover for the people you approve.",
    },
    {
        "key": "availability",
        "label": "Team Availability",
        "url": "/leave/team-availability",
        "page_key": "team_availability",
        "cluster": "team_leave",
        "description": "Who is away in the weeks ahead, and the field work it touches.",
    },
]

# ── The Programme Lead's team workspaces (owner, 2026-09-13) ─────────────────
# The role description asks a Programme Lead to coach the officers they
# line-manage and take part in their performance reviews. Those pages were HR
# registers the PL inherited in three HR-director groups; for the PL they are
# one strip under "Performance & Coaching". Each section keeps its own route,
# permission and tests — only how the lead moves between them changed.
TEAM_PERFORMANCE_SECTIONS = [
    {
        "key": "coaching",
        "label": "Coaching",
        "url": "/team/coaching",
        "page_key": "team_coaching",
        "cluster": "team_performance",
        "description": "Coaching conversations, observations and feedback for your officers.",
    },
    {
        "key": "reviews",
        "label": "Performance Reviews",
        "url": "/performance-reviews",
        "page_key": "performance_reviews",
        "cluster": "team_performance",
        "description": "Each officer's agreement, review window and conversation.",
    },
    {
        "key": "support",
        "label": "Recovery Plans",
        "url": "/recovery-plans",
        "page_key": "recovery_plans",
        "cluster": "team_performance",
        "description": "Performance support plans for officers who need them.",
    },
    {
        "key": "development",
        "label": "Professional Development",
        "url": "/cpd-learning",
        "page_key": "cpd_learning",
        "cluster": "team_performance",
        "description": "The team's development requests and approvals.",
    },
    {
        "key": "policies",
        "label": "Policy Compliance",
        "url": "/policy-compliance",
        "page_key": "policy_compliance",
        "cluster": "team_performance",
        "description": "Which officers have acknowledged the policies that apply to them.",
    },
]

# Work the lead handed to officers by name: school follow-ups and extra work.
TEAM_ASSIGNMENT_SECTIONS = [
    {
        "key": "actions_sent",
        "label": "Actions Sent",
        "url": "/actions/sent",
        "page_key": "actions_sent",
        "cluster": "team_assignments",
        "description": "Follow-ups you sent to your officers and their state.",
    },
    {
        "key": "extra_work",
        "label": "Extra Work",
        "url": "/extra-work",
        "page_key": "extra_work",
        "cluster": "team_assignments",
        "description": "Extra assignments you gave your officers, and their submissions.",
    },
]

# The Regional Lead's side of the lead's collaboration: training observations
# to acknowledge and the coaching the Regional Lead shared with them.
REGIONAL_LEAD_SECTIONS = [
    {
        "key": "training_feedback",
        "label": "Training Feedback",
        "url": "/cce-leadership/feedback",
        "page_key": "cce_training_feedback",
        "cluster": "regional_lead",
        "description": "The Regional Lead's observations of your team's trainings.",
    },
    {
        "key": "regional_coaching",
        "label": "Regional Lead Coaching",
        "url": "/cce-leadership/coaching",
        "page_key": "cce_training_feedback",
        "cluster": "regional_lead",
        "description": "Coaching the Regional Lead shared with you, and the actions agreed.",
    },
]

# The Project Coordinator's sidebar, one page per job (owner, 2026-09-30:
# "Cut the sidebar from 23 entries to about 12 ... fold To-Do and My Actions
# into the Dashboard; make Capacity a tab of Projects and Analytics a tab of
# Monitoring; put Budget, Weekly Advance and Work Plan under one Finance page;
# remove the duplicate Priorities entry"). Each page keeps its URL and its
# permission; the pages a sidebar entry stands for are drawn as a strip on
# each of them (partials/_section_nav.html), and NAV_FOLDS below keeps the
# entry lit on all of them.
PROJECT_WORK_SECTIONS = [
    {
        "key": "today",
        "label": "Today",
        "url": "/dashboard?view=today",
        "page_key": "dashboard",
        "cluster": "project_work",
        "description": "Your route, the next action and what waits on you.",
    },
    {
        "key": "operations",
        "label": "Operations",
        "url": "/dashboard?view=operations",
        "page_key": "dashboard",
        "cluster": "project_work",
        "description": "Portfolio, impact, partners and actions.",
    },
    {
        "key": "map",
        "label": "Map",
        "url": "/dashboard?view=map",
        "page_key": "dashboard",
        "cluster": "project_work",
        "description": "The country map and its distribution table.",
    },
    {
        "key": "todos",
        "label": "To-Do",
        "url": "/todos",
        "page_key": "todos",
        "cluster": "project_work",
        "description": "Everything waiting on you, by priority.",
    },
    {
        "key": "my_actions",
        "label": "My Actions",
        "url": "/actions/mine",
        "page_key": "my_actions",
        "cluster": "project_work",
        "description": "School issues assigned to you.",
    },
]

PROJECT_PORTFOLIO_SECTIONS = [
    {
        "key": "projects",
        "label": "Projects",
        "url": "/projects",
        "match": "exact",
        "page_key": "projects",
        "cluster": "project_portfolio",
        "description": "The projects you coordinate and their schools.",
    },
    {
        "key": "capacity",
        "label": "Capacity",
        "url": "/projects/capacity",
        "page_key": "project_capacity",
        "cluster": "project_portfolio",
        "description": "How many schools each staff member may add to each project.",
    },
]

PROJECT_MONITORING_SECTIONS = [
    {
        "key": "monitoring",
        "label": "Monitoring",
        "url": "/projects/monitoring",
        "page_key": "project_monitoring",
        "cluster": "project_monitoring",
        "description": "Every school in your projects, planned, delivered and moved.",
    },
    {
        "key": "analytics",
        "label": "Analytics",
        "url": "/projects/analytics",
        "page_key": "projects",
        "cluster": "project_monitoring",
        "description": "Verified impact, partner effectiveness and cost across projects.",
    },
]

PROJECT_PLAN_SECTIONS = [
    {
        "key": "my_plan",
        "label": "My Plan",
        "url": "/projects/my-plan",
        "page_key": "projects",
        "cluster": "project_plan",
        "description": "Your scheduled project activities by week, month, quarter and year.",
    },
    {
        "key": "calendar",
        "label": "Calendar",
        "url": "/calendar",
        "page_key": "calendar",
        "cluster": "project_plan",
        "description": "Your work, leave, holidays and organisation events on one calendar.",
    },
]

FINANCE_SECTIONS = [
    {
        "key": "budget",
        "label": "Budget",
        "url": "/budget",
        "page_key": "monthly_budget",
        "cluster": "finance",
        "description": "The cost of your planned activities by month, quarter and year.",
    },
    {
        "key": "weekly_advance",
        "label": "Weekly Advance Request",
        "url": "/fund-requests/weekly",
        "page_key": "fund_requests",
        "cluster": "finance",
        "description": "Submit this week's advance and follow its approval.",
    },
    {
        "key": "work_plan",
        "label": "Work Plan",
        "url": "/work-plan",
        "page_key": "work_plan",
        "cluster": "finance",
        "description": "The monthly work plan and its costs, for approval.",
    },
]

MY_PERFORMANCE_SECTIONS = [
    {
        "key": "priorities",
        "label": "Priorities",
        "url": "/priorities",
        "page_key": "priorities_master",
        "cluster": "my_performance",
        "description": "Your agreed priorities and performance conversations.",
    },
    {
        "key": "targets",
        "label": "Targets",
        "url": "/my-targets",
        "page_key": "my_target",
        "cluster": "my_performance",
        "description": "Your monthly, quarterly and yearly targets.",
    },
    {
        "key": "development",
        # The page's own title. The Priorities page already has a
        # "Professional Development" tab (that section of the agreement); a
        # second link of the same name beside it read as the same place.
        "label": "My Professional Development",
        "url": "/my-professional-development",
        "page_key": "my_professional_development",
        "cluster": "my_performance",
        "description": "Your courses, requests and development fund.",
    },
]

# Every multi-page workspace, keyed by the eyebrow its section strip shows.
WORKSPACE_CLUSTER_LABELS = {
    # The Impact Assessment workspace, by the role description (2026-09-13).
    "overview": "Overview",
    "framework": "Framework & Strategy",
    "collection": "Baseline & Field Data",
    "progress": "School Progress",
    "learning": "Analysis & Learning",
    "accountability": "Reporting & Accountability",
    "data_quality": "Data Quality & Verification",
}

WORKSPACES = {
    "ia": {"label": "Impact Assessment", "sections": IA_SECTIONS},
    "leave": {"label": "Leave", "sections": LEAVE_SECTIONS},
    # `visible_to` narrows a workspace to the roles whose navigation it
    # organises; HR and the CD open the same pages from their own groups.
    "team_performance": {
        "label": "Performance & Coaching",
        "sections": TEAM_PERFORMANCE_SECTIONS,
        "visible_to": {PL},
    },
    "team_assignments": {
        "label": "Team Assignments",
        "sections": TEAM_ASSIGNMENT_SECTIONS,
        "visible_to": {PL},
    },
    "regional_lead": {
        "label": "Regional Lead",
        "sections": REGIONAL_LEAD_SECTIONS,
        "visible_to": {PL},
    },
    # The Project Coordinator's folded pages (PROJECT_WORK_SECTIONS above).
    "project_work": {
        "label": "Dashboard",
        "sections": PROJECT_WORK_SECTIONS,
        "visible_to": {PROJECT_COORDINATOR},
    },
    "project_portfolio": {
        "label": "Projects",
        "sections": PROJECT_PORTFOLIO_SECTIONS,
        "visible_to": {PROJECT_COORDINATOR},
    },
    "project_monitoring": {
        "label": "Project Monitoring",
        "sections": PROJECT_MONITORING_SECTIONS,
        "visible_to": {PROJECT_COORDINATOR},
    },
    "project_plan": {
        "label": "My Plan",
        "sections": PROJECT_PLAN_SECTIONS,
        "visible_to": {PROJECT_COORDINATOR},
    },
    "finance": {
        "label": "Finance",
        "sections": FINANCE_SECTIONS,
        "visible_to": {PROJECT_COORDINATOR},
    },
    "my_performance": {
        "label": "My Performance",
        "sections": MY_PERFORMANCE_SECTIONS,
        "visible_to": {PROJECT_COORDINATOR},
    },
}

#: Sidebar entries that stand for several pages for a role (owner,
#: 2026-09-30, the Project Coordinator): host page_key -> the entries folded
#: into it (left out of that role's sidebar), the paths that keep the host lit,
#: and the host's name for that role.
NAV_FOLDS: dict[str, dict[str, dict]] = {
    PROJECT_COORDINATOR: {
        "dashboard": {
            "folds": ("todos", "my_actions"),
            "paths": ("/todos", "/actions/mine"),
        },
        "project_monitoring": {"folds": (), "paths": ("/projects/analytics",)},
        "my_plan": {"folds": ("calendar",), "paths": ("/calendar",)},
        "monthly_budget": {
            "label": "Finance",
            "folds": ("weekly_fund_request", "work_plan"),
            "paths": ("/fund-requests/weekly", "/work-plan"),
        },
        "priorities_master": {
            "label": "My Performance",
            "folds": ("my_performance", "my_target", "my_professional_development"),
            "paths": ("/my-performance", "/my-targets", "/my-professional-development"),
        },
    },
}


def _folded_page_keys(role: str) -> set[str]:
    return {key for fold in NAV_FOLDS.get(role, {}).values() for key in fold["folds"]}


def _path_matches(url: str, path: str, match: str = "prefix") -> bool:
    """True when `path` is inside `url`, ignoring trailing slashes."""
    url = url.rstrip("/") or "/"
    path = (path or "").rstrip("/") or "/"
    if match == "exact":
        return path == url
    return path == url or path.startswith(url + "/")


def build_sections(registry, user, current_path: str = "") -> list[dict]:
    """The sections of one workspace this user may open, in workspace order.

    Returns [] for a role with no access to any of them, so the caller knows
    not to render a sub-navigation at all.
    """
    role = get_user_role_slug(user)
    if not role:
        return []

    from apps.core.acting import page_withheld

    sections = []
    previous_cluster = None
    for section in registry:
        if role != ADMIN and role not in PAGE_PERMISSIONS.get(
            section["page_key"], set()
        ):
            continue
        if page_withheld(user, section["page_key"]):
            continue
        if role == PARTNER and _withheld_from_team_member(user, section["page_key"]):
            continue
        url = section.get("role_urls", {}).get(role, section["url"])
        match = section.get("match", "prefix")
        # A role_urls override adds a destination, it does not close the
        # generic one.
        active = _path_matches(url, current_path, match) or (
            url != section["url"] and _path_matches(section["url"], current_path, match)
        )
        # Admin can inspect every role-specific destination directly. Those
        # are role overrides for their owning users rather than separate
        # navigation sections, so without this check an Admin on one lost the
        # workspace strip entirely.
        if role == ADMIN and not active:
            active = any(
                _path_matches(role_url, current_path, match)
                for role_url in section.get("role_urls", {}).values()
            )
        sections.append(
            {
                "key": section["key"],
                "label": section["label"],
                "url": url,
                "description": section["description"],
                "active": active,
                "cluster": section["cluster"],
                "cluster_label": WORKSPACE_CLUSTER_LABELS.get(
                    section["cluster"],
                    section["cluster"].replace("_", " ").title(),
                ),
                # First item of a new cluster gets the divider before it.
                "starts_cluster": previous_cluster is not None
                and section["cluster"] != previous_cluster,
            }
        )
        previous_cluster = section["cluster"]

    return sections


def build_workspace(user, current_path: str = "") -> dict | None:
    """The workspace `current_path` belongs to, with its sections resolved.

    None when the path is not a section of any workspace, or when the user can
    reach fewer than two of its sections — a one-item strip is decoration, not
    navigation.
    """
    role = get_user_role_slug(user)
    workspaces = list(WORKSPACES.items())
    # `/reports`, the Decision Log and the other pages Impact Assessment reads
    # are intentionally shared routes. IA sees them inside its own workspace
    # (IA_SECTIONS); other roles reach them from their sidebar. Admin and the
    # Country Director get the IA workspace on explicitly IA-prefixed pages.
    if role != IA and not (current_path or "").startswith("/ia/"):
        workspaces = [item for item in workspaces if item[0] != "ia"]

    for key, workspace in workspaces:
        audience = workspace.get("visible_to")
        if audience is not None and role not in audience:
            continue
        sections = build_sections(workspace["sections"], user, current_path)
        if len(sections) > 1 and any(s["active"] for s in sections):
            groups_by_key: dict[str, dict] = {}
            for section in sections:
                cluster = section["cluster"]
                group = groups_by_key.setdefault(
                    cluster,
                    {
                        "key": cluster,
                        "label": section["cluster_label"],
                        "sections": [],
                        "active": False,
                    },
                )
                group["sections"].append(section)
                group["active"] = group["active"] or section["active"]
            groups = list(groups_by_key.values())
            # Each area has one durable destination in the primary strip. Its
            # individual analyses remain real permission-scoped routes and are
            # exposed by the compact view menu in the shared template. This
            # keeps the information architecture small without flattening
            # distinct datasets into one misleading client-side tab panel.
            for group in groups:
                active_section = next(
                    (section for section in group["sections"] if section["active"]),
                    None,
                )
                group["active_section"] = active_section or group["sections"][0]
                group["url"] = group["active_section"]["url"]
            active_group = next(
                (group["key"] for group in groups if group["active"]),
                groups[0]["key"],
            )
            active_group_detail = next(
                group for group in groups if group["key"] == active_group
            )
            return {
                "key": key,
                "label": workspace["label"],
                "sections": sections,
                "groups": groups,
                "active_group": active_group,
                "active_group_detail": active_group_detail,
            }
    return None


# Grouped list of all sidebar links in their categories
SIDEBAR_ITEMS = [
    {
        "group_label": "MY WORK",
        "items": [
            {
                "label": "Dashboard",
                "url": "/dashboard",
                "page_key": "dashboard",
                # A partner's home IS their assigned work. Impact Assessment's
                # home is its own dashboard: /dashboard only redirected there,
                # so the link cost a round trip and lit nothing on arrival
                # (IA review, 2026-09-13).
                "role_urls": {
                    PARTNER: "/partner/assigned-schools",
                    IA: "/ia/dashboard/",
                    # Country Oversight is the Country Director's dashboard
                    # (owner, 2026-09-28): planning coverage and execution &
                    # completion, with Who's Online under the planning tab.
                    CD: "/country-planning-oversight/",
                    # An MFI's home is its portal dashboard (/dashboard only
                    # redirected there); one link, not two "Dashboard" rows.
                    MFI_ADMIN: "/mfi-portal/dashboard",
                    MFI_OFFICER: "/mfi-portal/dashboard",
                    BUSINESS_TRANSFORMATION: "/business-transformation/overview",
                },
            },
            {
                # Directly under the Dashboard for the people who follow
                # planning and delivery every day (owner, 2026-09-29). The
                # Programme Lead reads it on their dashboard instead, in place
                # of Leadership Attention (owner, 2026-09-29: "the content in
                # them are not big"), and IA as Planning Oversight tabs (owner,
                # 2026-09-30), so it is in neither's sidebar.
                "label": "Planning Monitor",
                "url": "/planning-monitor/",
                "page_key": "planning_monitor",
                "visible_to": {CD},
            },
            {
                "label": "Planning",
                "url": "/planning",
                "page_key": "planning",
                "visible_to": {CCEO, PL, IA, CD, ACCOUNTANT, PROJECT_COORDINATOR}
                | REGIONAL_PLANNERS,
                "role_urls": {PROJECT_COORDINATOR: "/projects/planning"},
            },
            {
                "label": "My Plan",
                "url": "/my-plan",
                "page_key": "my_plan",
                "visible_to": {CCEO, PL, PARTNER, PROJECT_COORDINATOR}
                | REGIONAL_PLANNERS,
                "role_urls": {
                    PROJECT_COORDINATOR: "/projects/my-plan",
                },
            },
            {
                # The owner's regional briefs of 2026-12-28 name it in the
                # menu; the country roles open theirs from My Plan.
                "label": "Completed Activities",
                "url": "/completed-activities",
                "page_key": "completed_activities",
                "visible_to": REGIONAL_PLANNERS,
            },
            {
                "label": "School Directory",
                "url": "/schools",
                "page_key": "schools",
                "visible_to": {
                    CCEO,
                    PL,
                    IA,
                    CD,
                    RETL,
                    OTC,
                    RVP,
                    HR,
                    ACCOUNTANT,
                    ADMIN,
                    PROJECT_COORDINATOR,
                },
            },
            {
                "label": "Clusters",
                "url": "/clusters",
                "page_key": "clusters",
                "visible_to": {CCEO, PL, CD},
            },
            {
                "label": "Partner Oversight",
                "url": "/partner-oversight/",
                "page_key": "partner_oversight",
                "extra_active_paths": ("/partners",),
            },
            # ONE entry for the clusters analysed: Cluster Management became
            # Cluster Oversight on 2026-10-17. Its sections are tabs on the
            # page, not links here: the sidebar keeps the length the owner set
            # on 2026-10-02.
            {
                "label": "Cluster Oversight",
                "url": "/cluster-oversight/",
                "page_key": "cluster_oversight",
                "visible_to": {CCEO, PL, IA, CD, RPL, RVP, ACCOUNTANT, ADMIN},
                "extra_active_paths": ("/cluster-management",),
            },
            {
                "label": "Planning Oversight",
                "url": "/team-planning-oversight/",
                "page_key": "team_planning_oversight",
                "visible_to": {PL, IA, CD, RPL, RVP, ADMIN},
                "extra_active_paths": ("/team-targets",),
            },
            {
                "label": "Calendar",
                "url": "/calendar",
                "page_key": "calendar",
            },
            {
                "label": "Core Schools",
                "url": "/core-schools",
                "page_key": "core_schools",
                "visible_to": {CCEO, PL},
            },
            {
                "label": "Core School Oversight",
                "url": "/core-schools-oversight/",
                "page_key": "core_schools_oversight",
                "visible_to": {CCEO, PL, IA, CD, RPL, RVP, ADMIN},
            },
            {
                # Beside Core Schools, because that is the programme these
                # three types came out of (owner, 2026-09-21).
                "label": "Programme Schools",
                "url": "/programme-schools",
                "page_key": "programme_schools",
            },
            {
                # The Country Director reaches this page as their Dashboard
                # (owner, 2026-09-28), so it is listed here for the others.
                "label": "Country Oversight",
                "url": "/country-planning-oversight/",
                "page_key": "country_planning_oversight",
                "visible_to": {IA, RPL, RVP, ADMIN},
            },
            {
                # The country map, with the country portfolio under it —
                # the portfolio left Country Oversight's tabs (owner,
                # 2026-09-28).
                "label": "Country Map",
                "url": "/country-map/",
                "page_key": "country_map",
                "visible_to": {IA, CD, RPL, RVP, ADMIN},
            },
            {
                # The Programme Lead reads their team's log on the dashboard
                # (owner, 2026-09-29), so it is not in their sidebar.
                "label": "Staff Activity",
                "url": "/staff-activity",
                "page_key": "staff_activity",
                "visible_to": {CD, ADMIN},
            },
            {
                # Read-only watching of a coordinator's project work. It sits
                # here, not beside Projects under SCHOOLS & FIELD, because
                # that group is the field roles' own (FIELD_NAV_ROLES) and
                # Impact Assessment — who the owner named first for this page
                # — would have had no door to it at all (owner, 2026-09-21).
                "label": "Project Monitoring",
                "url": "/projects/monitoring",
                "page_key": "project_monitoring",
            },
            {
                "label": "Closed Schools",
                "url": "/schools/closed",
                "page_key": "closed_schools",
                "visible_to": {CD},
            },
            {
                "label": "Priorities",
                "url": "/priorities",
                "page_key": "priorities_master",
                "visible_to": PAGE_PERMISSIONS["priorities_master"] - {PL, IA},
                "role_urls": {
                    CD: "/target-distribution",
                    ADMIN: "/target-distribution",
                    RPL: "/priorities/master",
                    HR: "/priorities/master",
                },
            },
            {
                "label": "Extra Work",
                "url": "/extra-work",
                "page_key": "extra_work",
                "visible_to": PAGE_PERMISSIONS["extra_work"] - {PL},
            },
            {
                "label": "My Professional Development",
                "url": "/my-professional-development",
                "page_key": "my_professional_development",
                # The Programme Lead's and Impact Assessment's copies sit in MY
                # PERFORMANCE, beside the agreement it develops.
                "visible_to": PAGE_PERMISSIONS["my_professional_development"]
                - {PL, IA},
            },
            {
                "label": "To-Do",
                "url": "/todos",
                "page_key": "todos",
            },
            {
                # Sits under My Work, beside To-Do, because that is what it
                # is: work someone handed you by name. Every role can be sent
                # a school action, so it is not restricted.
                "label": "My Actions",
                "url": "/actions/mine",
                "page_key": "my_actions",
                # For a Programme Lead these are the Country Director's and the
                # Regional Lead's asks, so they sit in COLLABORATION. Nothing on
                # the platform sends one to Impact Assessment, so the page was
                # always empty for them (IA review, 2026-09-13); a deep link
                # still opens it.
                "visible_to": PAGE_PERMISSIONS["my_actions"] - {PL, IA},
            },
            {
                # The CD's flags to Program Leads (apps.flags). Permitted for
                # years, reachable from nowhere: no sidebar item registered
                # the page for any role.
                "label": "Quality Flags",
                "url": "/quality-checks",
                "page_key": "quality_checks",
                "icon_key": "todos",
                # Admin is listed now that the Programme Lead's copy lives in
                # COLLABORATION: an override only yields to a duplicate.
                # Impact Assessment can neither raise a flag nor act on one,
                # so the board was a dead end in its sidebar (IA review,
                # 2026-09-13).
                "visible_to": {CD, ADMIN},
            },
            {
                # The other end of the same rows. Only the roles that can send
                # have anything to monitor here; no Impact Assessment surface
                # sends a school action (IA review, 2026-09-13).
                "label": "Actions Sent",
                "url": "/actions/sent",
                "page_key": "actions_sent",
                "visible_to": {CD, RVP, RPL, ADMIN},
            },
            {
                # The CCE Regional Lead's coaching conversations, meetings,
                # visits and training observations (owner, 2026-09-13).
                "label": "Engagement Log",
                "url": "/cce-leadership/engagements",
                "page_key": "cce_engagements",
                "visible_to": {RPL},
            },
            {
                "label": "CCE Reports",
                "url": "/cce-leadership/reports",
                "page_key": "cce_reports",
                "visible_to": {RPL, RVP},
            },
            {
                # Where a Programme Lead acknowledges the Regional Lead's
                # observation of their team's training; the Country Director
                # reads the feedback on their country.
                "label": "Training Feedback",
                "url": "/cce-leadership/feedback",
                "page_key": "cce_training_feedback",
                "visible_to": {CD, ADMIN},
            },
            {
                # Impact Assessment's reports: the Country Director reviews
                # leadership releases and answers recommendations; the RVP
                # approves donor versions (IA review, 2026-09-13).
                "label": "Impact Reports",
                "url": "/ia/impact-reports/",
                "page_key": "impact_reports",
                "visible_to": {CD, RVP, ADMIN},
            },
            {
                "label": "Upload Center",
                "url": "/uploads",
                "page_key": "uploads",
                "visible_to": {
                    CD,
                    RVP,
                    IA,
                    HR,
                },
            },
            {
                "label": "Field Debrief",
                "url": "/debriefs",
                "page_key": "daily_debrief",
                # A field submission tool. The people and capacity signals HR
                # needs from it are summarised on the HR dashboard. Impact
                # Assessment reads it as qualitative field evidence, from
                # BASELINE & FIELD DATA.
                "visible_to": PAGE_PERMISSIONS["daily_debrief"] - {HR, PL, IA},
            },
            {
                # Everyone who can raise or decide an escalation: the field
                # (CCEO, Project Coordinator) raises to the PL, the PL to the
                # CD, the CD to the RVP.
                "label": "Escalations",
                "url": "/escalations",
                "page_key": "escalations",
                "visible_to": {CCEO, PROJECT_COORDINATOR, CD, RVP, ADMIN},
            },
            {
                "label": "Leave & Personal Time Off",
                "url": "/personal-time-off/",
                "page_key": "personal_time_off",
                "visible_to": PAGE_PERMISSIONS["personal_time_off"] - {PL, IA},
            },
            {
                "label": "Leave Approvals",
                "url": "/leave/approvals",
                "page_key": "leave_approvals",
                "visible_to": PAGE_PERMISSIONS["leave_approvals"] - {PL},
            },
            {
                # The Country Director appoints here; Human Resources and
                # Admin read the record. The Programme Lead's entry is in
                # TEAM LEADERSHIP. Admin is named, not left to the super-role
                # override: the page is registered twice, and the override
                # yields on a page it could offer twice, so with neither
                # entry naming Admin the sidebar offered it none.
                "label": "Acting Leadership",
                "url": "/acting-leadership",
                "page_key": "acting_leadership",
                "visible_to": {CD, HR, ADMIN},
            },
            {
                # Leave administration: the roster, balances and cover across
                # the director's countries. Registered in SCHOOLS & FIELD for
                # the field roles, which HR cannot see.
                "label": "Leave Tracker",
                "url": "/leave/tracker",
                "page_key": "leave_tracker",
                "visible_to": {HR},
            },
        ],
    },
    {
        "group_label": "MY FIELD WORK",
        "visible_to": {PARTNER},
        "items": [
            {
                "label": "Assigned Schools",
                "url": "/partner/assigned-schools",
                "page_key": "partner_schools",
                "icon_key": "schools",
            },
            {
                "label": "Assigned Activities",
                "url": "/partner/assigned-activities",
                "page_key": "partner_assignments",
            },
            {
                "label": "Evidence",
                "url": "/partner/evidence",
                "page_key": "partner_evidence",
                "icon_key": "uploads",
            },
            {
                "label": "Completed & Payments",
                "url": "/partner/completed",
                "page_key": "partner_activities",
                "icon_key": "disbursements",
            },
            {
                # The Partner Admin adds team members here (owner,
                # 2026-11-06: "Add the button for add new member of the
                # partner portal under users"). The platform Admin has its
                # own Users entry, so it is not offered this one as well.
                "label": "Users",
                "url": "/partner/users",
                "page_key": "partner_users",
                "icon_key": "users",
                "visible_to": {PARTNER},
                "admin_override": False,
            },
        ],
    },
    {
        "group_label": "SCHOOLS & FIELD",
        "visible_to": FIELD_NAV_ROLES,
        "items": [
            {
                # Its own entry, not a filter on the directory. The rule is
                # that closed schools do not appear there, and a hidden filter
                # default is a promise that breaks the first time somebody
                # clears it or arrives from a saved link.
                "label": "Closed Schools",
                "url": "/schools/closed",
                "page_key": "closed_schools",
                # CCEO, Programme Lead, IA and CD (owner, 2026-09-15; it was
                # left out of the Programme Lead's sidebar on 2026-09-13).
                "visible_to": PAGE_PERMISSIONS["closed_schools"],
            },
            {
                # One Partners entry, not a directory beside an oversight page
                # answering the same question from two places in the sidebar.
                #
                # It stays on `/partners` — ALL_ROLES, so nobody loses the link
                # — and the view redirects whoever may open Partner Oversight.
                # Pointing the item straight at `/partner-oversight/` would
                # have offered it to HR, the RVP and the Project Coordinator,
                # who hold `partners` but not `partner_oversight`, and to the
                # partner organisations themselves. `extra_active_paths` keeps
                # the entry highlighted once the redirect has happened.
                "label": "Partners",
                "url": "/partners",
                "page_key": "partners",
                "extra_active_paths": ["/partner-oversight/"],
                # Training partners are a Programme Lead's collaboration, so
                # their copy sits in COLLABORATION.
                "visible_to": PAGE_PERMISSIONS["partners"] - {PL},
            },
            {
                "label": "Projects",
                "url": "/projects",
                "page_key": "projects",
                # A Programme Lead staffs no projects; project links from the
                # school drawer still open (2026-09-13).
                "visible_to": PAGE_PERMISSIONS["projects"] - {PL},
            },
            {
                "label": "Project Capacity",
                "url": "/projects/capacity",
                "page_key": "project_capacity",
                "visible_to": {PROJECT_COORDINATOR},
            },
            {
                "label": "Coverage",
                "url": "/coverage",
                "page_key": "coverage",
            },
            # Leave Tracker and Team Availability were registered here for the
            # Programme Lead alone; they are sections of the Leave workspace now,
            # reached from TEAM LEADERSHIP > Team Leave (2026-09-13). Team
            # Availability stays registered for Admin, whose only link it was.
            {
                "label": "Team Availability",
                "url": "/leave/team-availability",
                "page_key": "team_availability",
                "visible_to": PAGE_PERMISSIONS["team_availability"] - {PL},
            },
        ],
    },
    {
        "group_label": "BUSINESS TRANSFORMATION",
        "visible_to": ALL_ROLES,
        "items": [
            {
                "label": "BT Overview",
                "url": "/business-transformation/overview",
                "page_key": "business_transformation",
                "visible_to": {BUSINESS_TRANSFORMATION},
            },
            {
                "label": "Loans",
                "url": "/loans",
                "page_key": "loans",
                # Impact Assessment's copy sits in ANALYSIS & LEARNING, beside
                # the lending evidence it verifies.
                "visible_to": {BUSINESS_TRANSFORMATION, CCEO, CD, RVP},
            },
            {
                "label": "Business Accounting & Finance",
                "url": "/business-transformation/business-accounting-finance",
                "page_key": "business_transformation_finance",
                "icon_key": "country_budget",
                "visible_to": {BUSINESS_TRANSFORMATION},
            },
            {
                "label": "Government Requirements",
                "url": "/business-transformation/government-requirements",
                "page_key": "business_transformation_government",
                "icon_key": "compliance_register",
                "visible_to": {BUSINESS_TRANSFORMATION},
            },
            {
                "label": "Impact & Reports",
                "url": "/business-transformation/impact-reports",
                "page_key": "business_transformation_reports",
                "icon_key": "reports",
                "visible_to": {BUSINESS_TRANSFORMATION},
            },
            {
                "label": "Dashboard",
                "url": "/mfi-portal/dashboard",
                "page_key": "mfi_portal",
                "icon_key": "dashboard",
                "visible_to": {MFI_ADMIN, MFI_OFFICER},
            },
            {
                "label": "Loans",
                "url": "/mfi-portal/loans",
                "page_key": "mfi_portal",
                "icon_key": "loans",
                "visible_to": {MFI_ADMIN, MFI_OFFICER},
            },
            {
                "label": "Monthly Portfolio Return",
                "url": "/mfi-portal/monthly-return",
                "page_key": "mfi_portal",
                "icon_key": "monthly_request",
                "visible_to": {MFI_ADMIN, MFI_OFFICER},
            },
            {
                "label": "Data Issues",
                "url": "/mfi-portal/data-issues",
                "page_key": "mfi_portal",
                "icon_key": "ia_duplicates",
                "visible_to": {MFI_ADMIN, MFI_OFFICER},
            },
            {
                # Not the bare "Reports": that is the programme's Reports
                # entry, which an MFI reader may not open.
                "label": "MFI Reports",
                "url": "/mfi-portal/reports",
                "page_key": "mfi_portal",
                "icon_key": "reports",
                "visible_to": {MFI_ADMIN, MFI_OFFICER},
            },
        ],
    },
    {
        # The individual's own performance workspace — the agreement drives the
        # targets, so My Targets belongs here rather than in the general work
        # list. Each link is a distinct path so exactly one highlights.
        "group_label": "MY PERFORMANCE",
        "items": [
            {
                # Was labelled "Priority Dashboard", which named a surface the
                # platform does not have: this is the individual's own
                # performance agreement. /priorities is the one canonical
                # priority page, and two things called a priority dashboard is
                # how two pages end up answering the same question differently.
                # Priority Setting used to override this slot for the RVP and
                # the CD, which gave them two priority links in two different
                # groups — the second one filed under MY PERFORMANCE, which is
                # not what it is. It is a tab of the Priorities page now
                # (owner, 2026-09-07: "they should be one page separated by
                # tabs… the idea is to reduce to many menu links"), so this
                # slot is the personal agreement for everyone, and the pair of
                # entries that existed to undo the override is one entry again.
                "label": "My Performance Agreement",
                "url": "/my-performance",
                "page_key": "my_performance",
            },
            {
                "label": "My Targets",
                "url": "/my-targets",
                "page_key": "my_target",
            },
            # The coaching and feedback the officer's Programme Lead shared with
            # them, to read and acknowledge (2026-09-13).
            {
                "label": "My Coaching",
                "url": "/my-coaching",
                "page_key": "my_coaching",
                "visible_to": {CCEO},
            },
            # The Programme Lead's and Impact Assessment's own development and
            # leave sit with their own agreement, so MY WORK holds only the
            # day's work (2026-09-13).
            {
                "label": "My Professional Development",
                "url": "/my-professional-development",
                "page_key": "my_professional_development",
                "visible_to": {PL, IA},
            },
            {
                "label": "Leave & Personal Time Off",
                "url": "/personal-time-off/",
                "page_key": "personal_time_off",
                "visible_to": {PL, IA},
            },
        ],
    },
    # ── The Regional Human Resource Director's programmes ───────────────────
    # Grouped by the role description (owner, 2026-09-12): staffing,
    # recruiting and retention; performance, talent and development; employee
    # relations (disciplinary matters, disputes and investigations); rewards
    # and wellbeing; policy and compliance with employment law.
    {
        "group_label": "PEOPLE & STAFFING",
        "items": [
            {
                "label": "HR Today",
                "url": "/hr-today",
                "page_key": "hr_today",
            },
            {
                "label": "People Directory",
                "url": "/staff",
                "page_key": "staff",
                # A Programme Lead's people are their team, on My Team.
                "visible_to": PAGE_PERMISSIONS["staff"] - {PL},
            },
            {
                "label": "Organization Structure",
                "url": "/org-structure",
                "page_key": "org_structure",
            },
            {
                "label": "Workforce Planning",
                "url": "/workforce-planning",
                "page_key": "workforce_planning",
            },
            {
                # HR's Analytics tab until the Analytics entry was retired
                # (owner, 2026-10-19: "Give HR a People Analytics sidebar
                # entry (/hr-analytics) in their monthly group").
                "label": "People Analytics",
                "url": "/hr-analytics",
                "page_key": "hr_analytics",
                "visible_to": {HR},
            },
            {
                "label": "Recruitment",
                "url": "/recruitment",
                "page_key": "recruitment",
                # The Regional Vice President comes from a notice or a To-Do.
                "visible_to": PAGE_PERMISSIONS["recruitment"] - {RVP},
            },
            {
                "label": "Candidate Pipeline",
                "url": "/candidate-pipeline",
                "page_key": "candidate_pipeline",
            },
            {
                "label": "Onboarding",
                "url": "/onboarding",
                "page_key": "onboarding",
                "visible_to": {HR, ADMIN},
            },
            {
                "label": "Offboarding",
                "url": "/offboarding",
                "page_key": "offboarding",
            },
        ],
    },
    {
        "group_label": "PERFORMANCE & TALENT",
        "items": [
            {
                "label": "Performance Cycle",
                "url": "/hr/performance-cycle",
                "page_key": "performance_console",
            },
            # A Programme Lead reaches these three as sections of their own
            # Performance & Coaching workspace (2026-09-13).
            {
                "label": "Performance Reviews",
                "url": "/performance-reviews",
                "page_key": "performance_reviews",
                "visible_to": PAGE_PERMISSIONS["performance_reviews"] - {PL},
            },
            {
                "label": "Recovery Plans",
                "url": "/recovery-plans",
                "page_key": "recovery_plans",
                "visible_to": PAGE_PERMISSIONS["recovery_plans"] - {PL},
            },
            {
                "label": "CPD & Learning",
                "url": "/cpd-learning",
                "page_key": "cpd_learning",
                "visible_to": PAGE_PERMISSIONS["cpd_learning"] - {PL},
            },
        ],
    },
    {
        "group_label": "EMPLOYEE RELATIONS",
        "items": [
            {
                "label": "Employee Relations",
                "url": "/employee-relations",
                "page_key": "employee_relations",
            },
        ],
    },
    {
        "group_label": "REWARDS & WELLBEING",
        "items": [
            {
                "label": "Compensation & Benefits",
                "url": "/compensation-benefits",
                "page_key": "compensation_benefits",
            },
            {
                "label": "Recognition",
                "url": "/recognition",
                "page_key": "recognition",
            },
            {
                "label": "Staff Pulse Surveys",
                "url": "/pulse-surveys",
                "page_key": "pulse_surveys",
            },
            {
                "label": "Health & Safety",
                "url": "/health-safety",
                "page_key": "health_safety",
            },
        ],
    },
    {
        "group_label": "POLICY & COMPLIANCE",
        "items": [
            {
                "label": "Policies & Documents",
                "url": "/policies",
                "page_key": "policies",
            },
            {
                "label": "Policy Compliance",
                "url": "/policy-compliance",
                "page_key": "policy_compliance",
                "visible_to": PAGE_PERMISSIONS["policy_compliance"] - {PL},
            },
            {
                "label": "Employment Compliance",
                "url": "/compliance-register",
                "page_key": "compliance_register",
            },
            {
                "label": "Leave Policies",
                "url": "/leave/policies",
                "page_key": "leave_policies",
                "visible_to": {HR},
            },
            {
                "label": "HR Audit Log",
                "url": "/hr-audit-log",
                "page_key": "hr_audit_log",
            },
        ],
    },
    {
        "group_label": "FINANCE & BUDGET",
        "items": [
            {
                # The FY Work Plan is the source plan for projected activity
                # costs, so keep it beside the requests and budgets it drives.
                "label": "Work Plan",
                "url": "/work-plan",
                "page_key": "work_plan",
                # A programme activity plan; the Regional HR Director plans
                # none (HR audit, 2026-09-12).
                # The Programme Lead's copy sits in STRATEGIC DIRECTION: for them
                # it is the country plan they help set, not a finance queue.
                # Impact Assessment measures the plan's results and plans none
                # of it (IA review, 2026-09-13).
                "visible_to": PAGE_PERMISSIONS["work_plan"] - {HR, PL, IA},
            },
            {
                "label": "Weekly Advance Request",
                "url": "/fund-requests/weekly",
                "page_key": "weekly_fund_request",
                # The Accountant's advance requests live on the disbursement
                # workspace (owner, 2026-09-04): one page for the money desk.
                "role_urls": {ACCOUNTANT: "/disbursements"},
            },
            {
                "label": "Fund Approvals",
                "url": "/fund-approvals",
                "page_key": "fund_approvals",
            },
            {
                # For the CD and RVP this IS the country budget: /budget forces
                # the country scope for them and /country-budget redirects
                # here. Named accordingly, and the mobile bar asks for this
                # key rather than a `country_budget` item nobody registers.
                "label": "Budget",
                "url": "/budget",
                "page_key": "monthly_budget",
                "icon_key": "my_budget",
                # No Impact Assessment flow reads the country budget; IA keeps
                # only the advance for its own assessment visits here (IA
                # review, 2026-09-13).
                "visible_to": PAGE_PERMISSIONS["monthly_budget"] - {IA},
            },
            {
                "label": "Cost Settings",
                "url": "/cost-settings",
                "page_key": "cost_settings",
            },
            {
                "label": "Fiscal Year Planning",
                "url": "/planning/fiscal-years",
                "page_key": "fy_planning_policy",
            },
            {
                "label": "Cost Intelligence",
                "url": "/cost-intelligence",
                "page_key": "cost_intelligence",
                "visible_to": {RVP, ACCOUNTANT},
            },
        ],
    },
    {
        "group_label": "FINANCE OPERATIONS",
        "items": [
            # "Advances Queue" (/accounts/advances/) and "Accountability"
            # (/accounts/accountability/) intentionally NOT linked here as of
            # the 2026-07-15 finance-unification mandate — both pages' sole
            # actions (mark_disbursed_action, netsuite_id_action) are
            # retired: disbursing an advance and entering its NetSuite
            # Expense ID now happen exclusively through the canonical weekly/
            # advance flow (Disbursement Dashboard, /disbursements +
            # apps.fund_requests.advance_service), where the RESPONSIBLE
            # EMPLOYEE — never the Accountant — originates the NetSuite ID.
            # The two legacy pages still exist for historical/read access at
            # their URLs; they are just no longer a sidebar dead end.
            {
                # The Accountant's primary workspace had NO sidebar entry at
                # all — it was reachable only by one button on one page.
                "label": "Disbursement Dashboard",
                "url": "/disbursements",
                "page_key": "disbursements",
                # The Accountant reaches the same workspace through "Weekly
                # Advance Request" above; one entry, not two, for one page.
                "visible_to": {ADMIN},
            },
            {
                "label": "Partner Payments",
                "url": "/accounts/partner-payments/",
                "page_key": "finance_partner_payments",
            },
            # "Reimbursements" (/accounts/reimbursements/, ReimbursementClaim-
            # backed) intentionally NOT linked here — ReimbursementService.
            # claim_reimbursement() has zero production callers (only tests
            # create a ReimbursementClaim), so this queue is permanently
            # empty. The real, fully-wired reimbursement flow (self-funded
            # activities AND advance-funded over-spend) lives on
            # AdvanceRequest (advance_service.submit_reimbursement/reimburse/
            # confirm_reimbursement_receipt, status REIMBURSEMENT_SUBMITTED ->
            # REIMBURSEMENT_DISBURSED -> REIMBURSED) and is already surfaced
            # in the Disbursement Dashboard queue via
            # disbursement_dashboard_service._reimbursement_items(). Keeping
            # a sidebar link to the dead queue would be a permanent-empty-
            # state trap for every Accountant.
            {
                "label": "Batch Payments",
                "url": "/accounts/batch-payments/",
                "page_key": "finance_batch_payments",
            },
            {
                "label": "Approval History",
                "url": "/accounts/approval-history/",
                "page_key": "finance_approval_history",
            },
        ],
    },
    {
        # The Country Director's fallback-verifier doors (and Admin's). Impact
        # Assessment reaches every one of these pages from its own groups and
        # workspace strip below, so the originals exclude IA and no page is
        # offered twice (IA review, 2026-09-13).
        "group_label": "VERIFICATION",
        "items": [
            {
                "label": "Verification Queue",
                "url": "/ia/verification/",
                "page_key": "ia_verification_queue",
                "visible_to": PAGE_PERMISSIONS["ia_verification_queue"] - {IA},
            },
            {
                "label": "Duplicate Review",
                "url": "/ia/duplicates/",
                "page_key": "ia_duplicates",
                "visible_to": PAGE_PERMISSIONS["ia_duplicates"] - {IA},
            },
            {
                "label": "Evidence Compare",
                "url": "/ia/compare/",
                "page_key": "ia_compare",
                "visible_to": PAGE_PERMISSIONS["ia_compare"] - {IA},
            },
            {
                "label": "Returned Activities",
                "url": "/ia/returned/",
                "page_key": "ia_returned",
                "visible_to": PAGE_PERMISSIONS["ia_returned"] - {IA},
            },
            {
                "label": "Verification History",
                "url": "/ia/history/",
                "page_key": "ia_history",
                "visible_to": PAGE_PERMISSIONS["ia_history"] - {IA},
            },
            {
                "label": "Verification Analytics",
                "url": "/ia/analytics/",
                "page_key": "ia_verification_analytics",
                "icon_key": "analytics",
                "visible_to": PAGE_PERMISSIONS["ia_verification_analytics"] - {IA},
            },
            {
                "label": "Sample Checks",
                "url": "/ia/samples/",
                "page_key": "ia_samples",
                "icon_key": "ia_compare",
                "visible_to": PAGE_PERMISSIONS["ia_samples"] - {IA},
            },
            {
                # Impact attribution became the Training tab of Programme
                # Learning (IA review, 2026-09-13); /ia/attribution/ redirects.
                "label": "Programme Learning",
                "url": "/ia/learning/",
                "page_key": "ia_learning",
                "icon_key": "impact_analytics",
                "visible_to": PAGE_PERMISSIONS["ia_learning"] - {IA},
            },
        ],
    },
    # ── Impact Assessment, by role description (owner, 2026-09-13) ─────────
    # "Framework development and strategy; baseline and field data collection;
    # evaluating school progress; data analysis and performance tracking;
    # stakeholder reporting and accountability" — one group per
    # responsibility, then the data quality and verification work every
    # judgement rests on (ROLE_SIDEBAR_GROUP_ORDER). A few doors per group;
    # every other IA page, and the shared analytics pages IA reads, sit in the
    # Impact Assessment workspace strip (IA_SECTIONS), which is IA's one door
    # into analytics. Shared pages are registered again here with
    # `visible_to: {IA}` and their original entries exclude IA, so each page
    # appears once.
    {
        "group_label": "FRAMEWORK & STRATEGY",
        "visible_to": {IA},
        "items": [
            {
                "label": "Measurement Framework",
                "url": "/ia/framework/",
                "page_key": "ia_framework",
                "visible_to": {IA},
                # The measurement rules moved into the framework (IA-F); the
                # old register URL still belongs to this door.
                "extra_active_paths": ("/priorities/ssa-mapping",),
            },
            {
                # One link to the tabbed Priorities page (owner, 2026-09-07):
                # IA distributes the approved master and approves the spreads.
                "label": "Priorities",
                "url": "/target-distribution",
                "page_key": "priorities_master",
                "visible_to": {IA},
                "extra_active_paths": ("/strategic-priorities",),
            },
        ],
    },
    {
        "group_label": "BASELINE & FIELD DATA",
        "visible_to": {IA},
        "items": [
            {
                # Where an uploaded school that matched no staff profile waits
                # for an owner. Until one is attached the row is in nobody's
                # portfolio, and if its district did not match either it is in
                # no country lens — so the person who ran the upload is exactly
                # the person who needs to see it (owner, 2026-09-18: a school
                # "attached to the staff" is one they can then edit and give a
                # district to, which is what returns it to every country lens).
                "label": "Unassigned Schools",
                "url": "/admin-panel/staff-setup-queue",
                "page_key": "staff_setup_queue",
                "visible_to": {IA},
                "icon_key": "users",
            },
            {
                # The archive beside the directory IA keeps (owner, 2026-09-15:
                # Closed Schools for the CCEO, Programme Lead, IA and CD).
                "label": "Closed Schools",
                "url": "/schools/closed",
                "page_key": "closed_schools",
                "visible_to": {IA},
            },
            {
                # Qualitative field evidence IA reads; it never writes one.
                "label": "Field Debrief",
                "url": "/debriefs",
                "page_key": "daily_debrief",
                "visible_to": {IA},
            },
        ],
    },
    {
        "group_label": "SCHOOL PROGRESS",
        "visible_to": {IA},
        "items": [
            {
                # SSA Performance, Declining Schools and Core School Health are
                # sections of the workspace strip, reached from any IA page.
                "label": "Most Significant Change",
                "url": "/ia/stories/",
                "page_key": "ia_stories",
                "visible_to": {IA},
            },
        ],
    },
    {
        "group_label": "ANALYSIS & LEARNING",
        "visible_to": {IA},
        "items": [
            {
                "label": "Programme Learning",
                "url": "/ia/learning/",
                "page_key": "ia_learning",
                "visible_to": {IA},
                # Attribution merges into the learning workspace (IA-L).
                "extra_active_paths": ("/ia/attribution/",),
            },
            {
                "label": "Lending Evidence",
                "url": "/ia/lending-evidence/",
                "page_key": "ia_lending_evidence",
                "visible_to": {IA},
            },
            {
                "label": "Loans",
                "url": "/loans",
                "page_key": "loans",
                "visible_to": {IA},
            },
        ],
    },
    {
        "group_label": "REPORTING & ACCOUNTABILITY",
        "visible_to": {IA},
        "items": [
            {
                "label": "Impact Reports",
                "url": "/ia/impact-reports/",
                "page_key": "impact_reports",
                "visible_to": {IA},
            },
        ],
    },
    {
        "group_label": "DATA QUALITY & VERIFICATION",
        "visible_to": {IA},
        "items": [
            {
                # Country Oversight — every team's planned and delivered work,
                # read only (owner, 2026-09-17). IA held the page and had no
                # door to it: its only registration was the workspace strip
                # (IA_SECTIONS), where it is one of several sections sharing
                # the Data Quality group's single durable destination, so it
                # was reachable only from the strip's overflow menu and only
                "label": "Verification Queue",
                "url": "/ia/verification/",
                "page_key": "ia_verification_queue",
                "visible_to": {IA},
                # Evidence Compare and the audit trail open from queue rows.
                "extra_active_paths": ("/ia/compare/",),
            },
            {
                "label": "Partner Evidence",
                "url": "/ia/partner-evidence/",
                "page_key": "ia_partner_evidence",
                "icon_key": "partners",
                "visible_to": {IA},
            },
            {
                "label": "SSA Verification",
                "url": "/ssa/verification/",
                "page_key": "ssa",
                "visible_to": {IA},
            },
            {
                "label": "Returned Activities",
                "url": "/ia/returned/",
                "page_key": "ia_returned",
                "visible_to": {IA},
            },
            {
                # Duplicates, unmatched SSA rows, sample checks, history and
                # verification analytics are sections of the workspace strip.
                "label": "Data Quality",
                "url": "/admin-panel/data-quality-center",
                "page_key": "data_quality_center",
                "icon_key": "ia_duplicates",
                "visible_to": {IA},
                "extra_active_paths": ("/ssa/unmatched", "/ia/duplicates/"),
            },
        ],
    },
    # ── The Programme Lead, by role description (owner, 2026-09-13) ─────────
    # "Strategic direction; team leadership and management; performance
    # management; programme implementation; collaboration." One group per
    # responsibility, in that order (ROLE_SIDEBAR_GROUP_ORDER). Shared pages are
    # registered again here with `visible_to: {PL}`, and their original entries
    # exclude the PL, so each page appears once; Admin's override skips these
    # copies because each duplicates a page Admin already has.
    {
        "group_label": "STRATEGIC DIRECTION",
        "visible_to": {PL},
        "items": [
            {
                # One link to the tabbed Priorities page (owner, 2026-09-07):
                # Priority Setting, Target Distribution, My Team and Team
                # Guidance. /priorities would open the lead's own agreement,
                # which MY PERFORMANCE already links.
                "label": "Priorities",
                "url": "/priorities/master",
                "page_key": "priorities_master",
                "visible_to": {PL},
                "extra_active_paths": (
                    "/strategic-priorities",
                    "/target-distribution/team",
                    "/priorities/guidance",
                ),
            },
            {
                "label": "Work Plan",
                "url": "/work-plan",
                "page_key": "work_plan",
                "visible_to": {PL},
            },
        ],
    },
    {
        "group_label": "TEAM LEADERSHIP",
        "visible_to": {PL},
        "items": [
            {
                # The team home: every officer with their delivery, targets,
                # reviews, coaching and leave, and what waits on the lead.
                "label": "My Team",
                "url": "/my-team",
                "page_key": "my_team",
                "visible_to": {PL},
            },
            {
                "label": "Team Leave",
                "url": "/leave/approvals",
                "page_key": "leave_approvals",
                "visible_to": {PL},
                "extra_active_paths": ("/leave/tracker", "/leave/team-availability"),
            },
            {
                "label": "Acting Leadership",
                "url": "/acting-leadership",
                "page_key": "acting_leadership",
                "visible_to": {PL},
            },
            {
                "label": "Field Debrief",
                "url": "/debriefs",
                "page_key": "daily_debrief",
                "visible_to": {PL},
            },
            {
                "label": "Escalations",
                "url": "/escalations",
                "page_key": "escalations",
                "visible_to": {PL},
            },
            {
                # Actions Sent and Extra Work, one workspace strip.
                "label": "Team Assignments",
                "url": "/actions/sent",
                "page_key": "actions_sent",
                "icon_key": "extra_work",
                "visible_to": {PL},
                "extra_active_paths": ("/extra-work",),
            },
        ],
    },
    {
        "group_label": "PERFORMANCE & COACHING",
        "visible_to": {PL},
        "items": [
            {
                "label": "Coaching",
                "url": "/team/coaching",
                "page_key": "team_coaching",
                "visible_to": {PL},
            },
            {
                # The FY27 Weekly Report, its sheets as tabs (owner,
                # 2026-10-20: "Team performance page, replace everything
                # there with" the workbook).
                "label": "Team Performance",
                "url": "/team-performance/",
                "page_key": "team_performance",
                "visible_to": {PL},
            },
            {
                # Performance Reviews, Recovery Plans, Professional Development
                # and Policy Compliance, one workspace strip: their own entry
                # since Team Performance became the report (owner, 2026-10-20).
                "label": "Performance Reviews",
                "url": "/performance-reviews",
                "page_key": "performance_reviews",
                "visible_to": {PL},
                "extra_active_paths": (
                    "/recovery-plans",
                    "/cpd-learning",
                    "/policy-compliance",
                ),
            },
        ],
    },
    {
        "group_label": "PROGRAMME IMPLEMENTATION",
        "visible_to": {PL},
        "items": [
            {
                # Off the Programme Lead's sidebar (owner, 2026-10-14): their
                # register is on the Execution & Completion tab their
                # dashboard carries, and /pl/review-queue lands there. The
                # Admin, who has no such dashboard, keeps the page.
                "label": "Completion Reviews",
                "url": "/pl/review-queue",
                "page_key": "pl_review_queue",
                "visible_to": {ADMIN},
            },
            {
                "label": "Programme Rollout",
                "url": "/programme-rollout",
                "page_key": "programme_rollout",
                "visible_to": {PL},
            },
        ],
    },
    {
        "group_label": "COLLABORATION",
        "visible_to": {PL},
        "items": [
            {
                # Training feedback and the coaching the Regional Lead shares.
                "label": "Regional Lead",
                "url": "/cce-leadership/feedback",
                "page_key": "cce_training_feedback",
                "visible_to": {PL},
                "extra_active_paths": ("/cce-leadership/coaching",),
            },
            {
                # The Country Director's flags to this lead.
                "label": "Quality Flags",
                "url": "/quality-checks",
                "page_key": "quality_checks",
                "icon_key": "todos",
                "visible_to": {PL},
            },
            {
                "label": "My Actions",
                "url": "/actions/mine",
                "page_key": "my_actions",
                "visible_to": {PL},
            },
            {
                # Local training organisations: delivery oversight and the
                # partnership work that builds their capacity.
                "label": "Partners",
                "url": "/partners",
                "page_key": "partners",
                "visible_to": {PL},
                "extra_active_paths": ["/partner-oversight/"],
            },
        ],
    },
    {
        "group_label": "QUALITY & INSIGHTS",
        "items": [
            # The Analytics entry is retired (owner, 2026-10-19): its analyses
            # are the profiles' and the oversight pages', and the three tools
            # it also held have entries of their own, each shown to whoever
            # may open its page.
            {
                # The Programme Lead opens it under PERFORMANCE & COACHING. A
                # CCEO reads only their own figures there, so it is theirs
                # (owner, 2026-10-24: "it should be My performance").
                "label": "Team Performance",
                "role_labels": {CCEO: "My Performance"},
                "url": "/team-performance/",
                "page_key": "team_performance",
                "visible_to": PAGE_PERMISSIONS["team_performance"] - {PL},
            },
            {
                "label": "Reports",
                "url": "/reports",
                "page_key": "reports",
                "icon_key": "reports",
            },
            {
                "label": "Decision Log",
                "url": "/decision-log",
                "page_key": "decision_log",
                "icon_key": "decision_log",
            },
            {
                "label": "Closure Quality",
                "url": "/analytics/closure-quality",
                "page_key": "closure_quality",
                "icon_key": "analytics",
            },
        ],
    },
    {
        # Admin's home. Placed before ADMINISTRATION so the first thing a
        # Platform Operations Administrator sees is their own operating queue,
        # not the user table.
        "group_label": "PLATFORM OPERATIONS",
        "visible_to": {ADMIN},
        "items": [
            {
                "label": "Admin My Plan",
                "url": "/admin-ops/my-plan",
                "page_key": "admin_my_plan",
            },
            {
                "label": "Admin Planning",
                "url": "/admin-ops/planning",
                "page_key": "admin_planning",
            },
            {
                "label": "Team Plans",
                "url": "/admin-ops/team-plans",
                "page_key": "admin_team_plans",
            },
            {
                "label": "Support Tickets",
                "url": "/admin-ops/support",
                "page_key": "admin_support_queue",
            },
            {
                "label": "System Incidents",
                "url": "/admin-ops/incidents",
                "page_key": "admin_incidents",
            },
            {
                "label": "Maintenance Calendar",
                "url": "/admin-ops/maintenance",
                "page_key": "admin_maintenance",
            },
            {
                "label": "Data Repair Center",
                "url": "/data-repair",
                "page_key": "data_repair",
            },
            {
                "label": "Upload Center",
                "url": "/uploads",
                "page_key": "uploads",
            },
        ],
    },
    {
        "group_label": "ADMINISTRATION",
        "items": [
            {
                "label": "Users",
                "url": "/admin-panel/users",
                "page_key": "users",
            },
            {
                "label": "Ownership Transfers",
                "url": "/ownership-transfers/",
                "page_key": "ownership_transfers",
            },
            {
                "label": "Roles & Permissions",
                "url": "/admin-panel/roles-permissions",
                "page_key": "roles_permissions",
            },
            {
                "label": "System Health",
                "url": "/system-health",
                "page_key": "system_health",
            },
            {
                # HR reaches it from POLICY & COMPLIANCE.
                "label": "Leave Policies",
                "url": "/leave/policies",
                "page_key": "leave_policies",
                "visible_to": {ADMIN},
            },
        ],
    },
]


# Navigation follows the operational journey, independent of the authoring
# order of the registry below. Python's sort is stable, so every unlisted
# section keeps its existing relative position after these three priorities.
SIDEBAR_GROUP_PRIORITY = {
    "SCHOOLS & FIELD": 0,
    "MY WORK": 1,
    "FINANCE & BUDGET": 2,
    "BUSINESS TRANSFORMATION": 3,
}


# A role whose work is not field-first registers its pages in the order of its
# own role description. The Programme Lead leads a team before working a
# portfolio (owner, 2026-09-13), so their responsibility groups come first and
# their own schools after. Groups not listed keep the global order after them.
# Since 2026-09-14 the sidebar is shown in visit-frequency groups
# (_regroup_by_visit); this order only breaks ties between pages of equal rank.
ROLE_SIDEBAR_GROUP_ORDER: dict[str, tuple[str, ...]] = {
    PL: (
        "MY WORK",
        "STRATEGIC DIRECTION",
        "TEAM LEADERSHIP",
        "PERFORMANCE & COACHING",
        "PROGRAMME IMPLEMENTATION",
        "COLLABORATION",
        "SCHOOLS & FIELD",
        "FINANCE & BUDGET",
        "MY PERFORMANCE",
        "QUALITY & INSIGHTS",
    ),
    # Impact Assessment reads its sidebar in the order of its role description
    # (owner, 2026-09-13): the day's work, then the five responsibilities, then
    # the verification work beneath them, then its own finance and performance.
    IA: (
        "MY WORK",
        "FRAMEWORK & STRATEGY",
        "BASELINE & FIELD DATA",
        "SCHOOL PROGRESS",
        "ANALYSIS & LEARNING",
        "REPORTING & ACCOUNTABILITY",
        "DATA QUALITY & VERIFICATION",
        "FINANCE & BUDGET",
        "MY PERFORMANCE",
    ),
}


def _sidebar_sections_in_display_order(role: str | None = None) -> list[dict]:
    ordered = sorted(
        SIDEBAR_ITEMS,
        key=lambda section: SIDEBAR_GROUP_PRIORITY.get(section["group_label"], 3),
    )
    preferred = ROLE_SIDEBAR_GROUP_ORDER.get(role or "")
    if not preferred:
        return ordered
    rank = {label: index for index, label in enumerate(preferred)}
    return sorted(
        ordered, key=lambda section: rank.get(section["group_label"], len(rank))
    )


# Legacy name retained for compatibility. Admin is the super-role and the
# sidebar builder no longer restricts it to this set.
ADMIN_NAV_PAGE_KEYS: set[str] = {
    # Admin home
    "dashboard",
    "todos",
    "admin_my_plan",
    "admin_planning",
    "admin_team_plans",
    # Support and operations
    "admin_support_queue",
    "admin_incidents",
    "admin_maintenance",
    "data_repair",
    "uploads",
    "system_health",
    # School data administration: Admin uploads schools and SSA files and
    # edits school records, so it needs to reach every school.
    "schools",
    "school_directory",
    "school_upload",
    "ia_upload_center",
    "data_quality_center",
    "upload_history",
    # Access and security
    "users",
    "roles_permissions",
    "audit_log",
    # Platform configuration
    "workflow_rules",
    "page_access_matrix",
    "region_district_setup",
    "notifications_mgmt",
}


def _withheld_from_team_member(user, page_key) -> bool:
    """A partner page the Partner Admin keeps and a team member is not
    offered (apps.partners.member_scope)."""
    from apps.partners.member_scope import page_withheld

    return bool(page_key) and page_withheld(user, page_key)


def build_sidebar_for_user(user, current_path: str) -> list[dict]:
    """Generates the grouped list of visible sidebar links for the given user."""
    from apps.core.acting import page_withheld

    from apps.core.permissions import RolePermissionService

    role = get_user_role_slug(user)
    if not role:
        return []

    folds = NAV_FOLDS.get(role, {})
    folded = _folded_page_keys(role)

    # An item may declare a narrower nav audience than route authorization
    # (see the `visible_to` note below). Admin overrides that so the super-role
    # is offered everything — but when the SAME page is registered in two
    # groups, and one of them deliberately excludes this role precisely so it
    # is not advertised twice, the override turned that intent into the
    # duplicate it was written to prevent: Admin was offered Upload Center in
    # two groups at once.
    #
    # So the override yields only when it would produce a duplicate. Nothing
    # disappears from Admin's sidebar — an excluded item is still shown when it
    # is the only registration of that page — but no page is ever offered
    # twice in one sidebar.
    _page_key_counts: dict[str, int] = {}
    ordered_sections = _sidebar_sections_in_display_order(role)

    for _sec in ordered_sections:
        _audience = _sec.get("visible_to")
        if role != ADMIN and _audience is not None and role not in _audience:
            continue
        for _item in _sec["items"]:
            _key = _item.get("page_key")
            if _key:
                _page_key_counts[_key] = _page_key_counts.get(_key, 0) + 1

    sections = []
    for sec in ordered_sections:
        section_audience = sec.get("visible_to")
        if (
            role != ADMIN
            and section_audience is not None
            and role not in section_audience
        ):
            continue

        visible_items = []
        for item in sec["items"]:
            # A page this role reads as a tab of another entry (NAV_FOLDS).
            if item.get("page_key") in folded:
                continue
            # A page an acting appointment leaves with the substantive leader
            # is not offered to the acting capacity (apps.core.acting).
            if page_withheld(user, item.get("page_key")):
                continue
            # A partner's team member is offered Assigned Schools and My Plan
            # (owner, 2026-11-06; apps.partners.member_scope).
            if role == PARTNER and _withheld_from_team_member(
                user, item.get("page_key")
            ):
                continue
            # Staff have one direct Partner Oversight entry; the Partners
            # directory remains available to its other audiences.
            if (
                item["page_key"] == "partners"
                and role in PAGE_PERMISSIONS["partner_oversight"]
            ):
                continue
            # A navigation audience may intentionally be narrower than route
            # authorization. This lets a page remain reachable from the right
            # workspace or a deep link without advertising it in an unrelated
            # role's sidebar.
            allowed = item.get(
                "visible_to",
                PAGE_PERMISSIONS.get(item["page_key"], set()),
            )
            explicitly_scoped = "visible_to" in item
            in_audience = role in allowed
            # Admin's override stands unless it would duplicate a page that
            # another group already offers this role.
            overridden = (
                role == ADMIN
                and not in_audience
                and item.get("admin_override", True)
                and item.get("page_key") not in BT_SPECIALIST_NAV_PAGES
                and not (
                    explicitly_scoped
                    and _page_key_counts.get(item.get("page_key"), 0) > 1
                )
            )
            if in_audience or overridden:
                # Per-role URL override (e.g. a Project Coordinator's "Planning"
                # points to the project-scoped planning page).
                url = item.get("role_urls", {}).get(role, item["url"])
                if url == "/schools" and not RolePermissionService.can_view_page(
                    user, "school_directory"
                ):
                    continue
                # Active check: exact match for the dashboard and the /projects
                # hub (whose children — /projects/planning etc. — are their own
                # nav items); prefix match for everything else.
                if url == "/dashboard":
                    is_active = current_path == url or current_path == "/"
                elif url in {"/projects", "/ssa"}:
                    # Exact match where a sibling route owns its own active
                    # state. /my-performance left this set when its tab
                    # deep-links did: with no siblings to swallow, the
                    # dashboard should highlight on /my-performance/* too.
                    is_active = current_path == url
                else:
                    is_active = _path_matches(url, current_path)

                # An item whose view redirects elsewhere still owns the page it
                # sends you to. "Partners" points at /partners and bounces
                # staff to /partner-oversight/, and without this the sidebar
                # would highlight nothing once they arrived — the one entry for
                # partner work looking unselected on the partner page.
                if not is_active:
                    is_active = any(
                        _path_matches(extra, current_path)
                        for extra in item.get("extra_active_paths", ())
                    )
                # The pages folded into this entry for this role keep it lit.
                fold = folds.get(item["page_key"], {})
                if not is_active and fold:
                    is_active = any(
                        _path_matches(path, current_path) for path in fold["paths"]
                    )

                visible_items.append(
                    {
                        "label": fold.get("label")
                        or item.get("role_labels", {}).get(role, item["label"]),
                        "url": url,
                        "icon": ICONS.get(
                            item.get("icon_key", item["page_key"]),
                            DEFAULT_SIDEBAR_ICON,
                        ),
                        "active": is_active,
                        # Carried so the mobile bottom navigation can select
                        # destinations by page rather than by matching labels,
                        # which roles override. Unused by the sidebar template.
                        "page_key": item["page_key"],
                    }
                )

        # Only show the section if it has at least one visible item inside it
        if visible_items:
            has_active_item = any(item["active"] for item in visible_items)
            # A collapsed heading hiding a single link is a click that buys the
            # user nothing — it is spent revealing what the heading already
            # said. Those sections render as the link itself, for any group a
            # given role happens to see only one item in.
            standalone = len(visible_items) == 1
            sections.append(
                {
                    "label": sec["group_label"],
                    "items": visible_items,
                    "active": has_active_item,
                    "standalone": standalone,
                    # Keep the personal workspace available on first load;
                    # every other group opens only when it contains the page.
                    "expanded": (
                        has_active_item or standalone or sec["group_label"] == "MY WORK"
                    ),
                }
            )

    # Longest match wins. Two items can both prefix-match one path — on
    # /schools/closed, "Schools" (/schools) and "Closed Schools"
    # (/schools/closed) were both lit, which reads as being in two places at
    # once. The deeper URL is where the user actually is; the shallower item
    # stays active for its own pages (/schools, /schools/<pk>) because on
    # those paths no deeper sibling matches. Section expansion recomputes
    # afterwards so a group does not stay open for a highlight it lost.
    sections = _regroup_by_visit(sections, role)
    lit = [item for sec in sections for item in sec["items"] if item["active"]]
    for shallow in lit:
        shallow_url = shallow["url"].rstrip("/") + "/"
        if any(
            deep is not shallow and deep["url"].startswith(shallow_url) for deep in lit
        ):
            shallow["active"] = False
    for index, sec in enumerate(sections):
        sec["active"] = any(item["active"] for item in sec["items"])
        # The most visited group stays open on first load; every other group
        # opens when it holds the page being viewed.
        sec["expanded"] = sec["active"] or sec["standalone"] or index == 0

    return sections


def _regroup_by_visit(sections: list[dict], role: str) -> list[dict]:
    """The role's sidebar regrouped by how often each page is visited (owner,
    2026-09-14): daily work first, then weekly, monthly, the planning cycle and
    reference pages, most visited first inside each group
    (apps.core.nav_cadence). Items keep their order from the registry where
    two rank the same."""
    from apps.core.nav_cadence import TIERS, visit_rank

    # Two registrations of one destination are one link: the specific page
    # (a partner's Assigned Schools, an MFI's portal Dashboard) is kept rather
    # than the generic Dashboard entry pointing at it, at the better rank of
    # the two, so the mobile bar still finds the page it asks for by key.
    by_url: dict[str, list] = {}
    order = 0
    for sec in sections:
        for item in sec["items"]:
            rank = visit_rank(role, item.get("page_key"), item["url"])
            entry = by_url.get(item["url"])
            if entry is None:
                by_url[item["url"]] = [rank, order, item]
                order += 1
                continue
            entry[0] = min(entry[0], rank)
            if entry[2].get("page_key") == "dashboard" and item.get("page_key"):
                entry[2] = {
                    **item,
                    "active": item["active"] or entry[2]["active"],
                    # Still the role's home for the phone's Dashboard slot.
                    "alias_keys": ("dashboard",),
                }
    ranked = [
        (rank[0], rank[1], position, item) for rank, position, item in by_url.values()
    ]
    grouped: dict[int, list[dict]] = {}
    for tier, _weight, _order, item in sorted(ranked, key=lambda r: r[:3]):
        grouped.setdefault(tier, []).append(item)
    result = [
        {
            "label": TIERS[tier],
            "items": items,
            "active": any(item["active"] for item in items),
            "standalone": len(items) == 1,
            "expanded": False,
        }
        for tier, items in sorted(grouped.items())
    ]

    oversight_keys = (
        "team_planning_oversight",
        "country_planning_oversight",
        # The country map carries the country portfolio that was Country
        # Oversight's third tab (owner, 2026-09-28), so it sits beside it.
        "country_map",
        "cluster_oversight",
        "core_schools_oversight",
        "partner_oversight",
        "project_monitoring",
    )
    oversight_items = [
        item
        for group in result
        for item in group["items"]
        if item["page_key"] in oversight_keys
    ]
    for group in result:
        group["items"] = [
            i for i in group["items"] if i["page_key"] not in oversight_keys
        ]
        group["standalone"] = len(group["items"]) == 1
    result = [group for group in result if group["items"]]
    if oversight_items:
        oversight_items.sort(key=lambda i: oversight_keys.index(i["page_key"]))
        result.insert(
            1 if result and result[0]["label"] == "DAILY" else 0,
            {
                "label": "OVERSIGHT",
                "items": oversight_items,
                "active": any(i["active"] for i in oversight_items),
                "standalone": False,
                "expanded": False,
            },
        )
    return result


# ── Mobile bottom navigation ─────────────────────────────────────────────────
# A phone gets four primary destinations plus More; five is the ceiling before
# targets stop being thumb-sized.
MOBILE_NAV_MAX_PRIMARY = 4

# Destinations a phone needs that no sidebar section offers. Adding them to
# SIDEBAR_ITEMS instead would put them in every desktop sidebar as a side
# effect, which is not the intent. Authorization still comes from
# PAGE_PERMISSIONS, so these can advertise a page but never grant it.
#
#   home — the task-first Home screen; desktop keeps its Dashboard.
#   messages — on desktop this is a topbar drawer, so it is a sidebar item
#     nowhere, yet it is a primary destination for every role on a phone.
_MOBILE_NAV_STANDALONE = {
    "home": {"label": "Home", "url": "/home", "match": "exact"},
    "messages": {"label": "Messages", "url": "/messages", "match": "prefix"},
}

# Preference order per role. These are *requests*, not guarantees: a key is
# used only when the role can actually reach that page, so this table can never
# grant access, and §7's "no bottom navigation item for a page the role cannot
# access" holds by construction. Anything unavailable is skipped and the slot
# is backfilled from the role's own sidebar order.
#
# Every bar is Home, the role's two key pages, then Messages. Home is the
# approved mockup's first tab (owner, 2026-10-21); the notification bell stays
# in the top bar and Messages in the bar, where they were (owner, same day).
# The role's own home — its Dashboard, IA's dashboard, Country Oversight, a
# Partner's Assigned Schools — is the first shortcut on Home rather than a tab
# (HOME_SHORTCUTS_BY_ROLE).
MOBILE_NAV_BY_ROLE: dict[str, tuple[str, ...]] = {
    # Field execution — the phone IS the field device.
    CCEO: ("home", "my_plan", "schools", "messages"),
    # A Partner is not authorized for the school directory at all; their
    # schools are the Assigned Schools intake.
    PARTNER: ("home", "my_plan", "partner_schools", "messages"),
    # A PL's second surface is the team, not their own plan alone.
    PL: ("home", "my_plan", "team_planning_oversight", "messages"),
    # Projects lead for the coordinator; their planning is project-scoped.
    PROJECT_COORDINATOR: ("home", "projects", "my_plan", "messages"),
    # The day's queue, then the verification queue that is most of it on a
    # phone (IA review, 2026-09-13).
    IA: ("home", "todos", "ia_verification_queue", "messages"),
    # Finance operates queues, not dashboards.
    ACCOUNTANT: (
        "home",
        "weekly_fund_request",
        "finance_partner_payments",
        "messages",
    ),
    # People work: the directory and the approvals that block others.
    HR: ("home", "staff", "leave_approvals", "messages"),
    # Leadership decides on budget and reads the reports.
    CD: ("home", "monthly_budget", "reports", "messages"),
    RVP: ("home", "monthly_budget", "reports", "messages"),
    # Platform operations: the incoming queue and the health of the system.
    ADMIN: ("home", "admin_support_queue", "system_health", "messages"),
    # The MFI portal and the Business Transformation workspace are those
    # roles' dashboards; they follow Home.
    MFI_ADMIN: ("home", "dashboard", "todos", "messages"),
    MFI_OFFICER: ("home", "dashboard", "todos", "messages"),
    BUSINESS_TRANSFORMATION: ("home", "dashboard", "todos", "messages"),
}

# Used for a role with no entry above, and to fill any slot a role's preferred
# key could not supply.
_MOBILE_NAV_FALLBACK = ("home", "my_plan", "todos", "messages")

# Home's Quick access row: up to four more of the role's own pages, never one
# already in the bar unless the owner named it (HOME_SHORTCUTS_AS_SET). Like
# the bar these are requests resolved against the role's sidebar, so a
# shortcut can only ever be a page the role may open.
HOME_SHORTCUTS_MAX = 4
HOME_SHORTCUTS_BY_ROLE: dict[str, tuple[str, ...]] = {
    # Owner, 2026-10-24: "Quick Access should be Dashboard, Cluster, My Plan,
    # Calendar" for the CCEO and the Programme Lead.
    CCEO: ("dashboard", "clusters", "my_plan", "calendar"),
    PARTNER: ("partner_schools", "partner_assignments", "partner_evidence", "todos"),
    PL: ("dashboard", "clusters", "my_plan", "calendar"),
    PROJECT_COORDINATOR: ("dashboard", "calendar", "todos", "schools"),
    IA: ("dashboard", "ssa", "ia_partner_evidence", "schools"),
    ACCOUNTANT: ("dashboard", "todos", "monthly_budget", "schools"),
    HR: ("dashboard", "hr_today", "todos", "calendar"),
    CD: ("dashboard", "team_planning_oversight", "todos", "schools"),
    RVP: ("dashboard", "todos", "calendar", "schools"),
    ADMIN: ("dashboard", "todos", "users", "schools"),
}
_HOME_SHORTCUTS_FALLBACK = ("dashboard", "todos", "calendar", "my_plan", "schools")
#: Roles whose four shortcuts the owner named: shown as named, a page that is
#: also a tab in the bar included (My Plan). Still only pages the role's
#: sidebar offers.
HOME_SHORTCUTS_AS_SET = frozenset({CCEO, PL})

# Sidebar labels are written for a 240px column and truncate to nonsense in a
# 78px tab — "Disbursement Dashboard" renders as "Disburseme…". These are the
# same destinations named for the space a phone actually has. Only keys that
# need shortening appear; anything absent keeps its sidebar label.
MOBILE_NAV_SHORT_LABELS = {
    "admin_support_queue": "Support",
    "country_budget": "Budget",
    "disbursements": "Disburse",
    "finance_partner_payments": "Payments",
    "ia_verification_queue": "Verify",
    "leave_approvals": "Leave",
    "partner_schools": "Schools",
    "my_professional_development": "PD",
    # One line in a phone's tab (owner, 2026-09-27): "School Directory" either
    # ended "School Dir…" or took two lines, and a navigation label never wraps.
    "schools": "Schools",
    "staff": "People",
    "system_health": "Health",
    "team_planning_oversight": "Oversight",
    "weekly_fund_request": "Funds",
}


def _mobile_catalogue(
    role: str, current_path: str, sections: list[dict]
) -> tuple[dict[str, dict], list[str]]:
    """Every destination this role's sidebar offers, by page key, plus the
    phone-only standalone pages the role may open, and the sidebar's order.

    The one source both the bottom bar and Home's shortcuts choose from, so
    neither can offer a page the role's sidebar would not.
    """
    catalogue: dict[str, dict] = {}
    order: list[str] = []
    for section in sections:
        for item in section["items"]:
            key = item.get("page_key")
            # First registration wins. A page listed in two groups resolves to
            # the same URL either way, and taking the first keeps mobile order
            # matching the sidebar the user already knows.
            if key and key not in catalogue:
                catalogue[key] = item
                order.append(key)
            for alias in item.get("alias_keys", ()):
                catalogue.setdefault(alias, item)

    for key, spec in _MOBILE_NAV_STANDALONE.items():
        if role not in PAGE_PERMISSIONS.get(key, set()):
            continue
        url = spec.get("role_urls", {}).get(role, spec["url"])
        catalogue.setdefault(
            key,
            {
                "label": spec["label"],
                "url": url,
                "icon": ICONS.get(key, DEFAULT_SIDEBAR_ICON),
                "active": _path_matches(url, current_path, spec["match"]),
                "page_key": key,
            },
        )
    return catalogue, order


def _pick(
    catalogue: dict[str, dict],
    preferences: tuple[tuple[str, ...] | list[str], ...],
    limit: int,
    exclude_urls: frozenset[str] = frozenset(),
) -> list[dict]:
    """Up to `limit` distinct catalogue items, taking each preference list in
    turn and skipping any key the catalogue lacks or a URL already taken."""
    chosen: list[dict] = []
    seen: set[str] = set()
    taken_urls = set(exclude_urls)
    for keys in preferences:
        for key in keys:
            if len(chosen) >= limit:
                return chosen
            item = catalogue.get(key)
            if key in seen or item is None:
                continue
            if any(picked is item for picked in chosen) or item["url"] in taken_urls:
                continue
            seen.add(key)
            taken_urls.add(item["url"])
            chosen.append(item)
    return chosen


def build_mobile_nav_for_user(
    user, current_path: str, sections: list[dict] | None = None
) -> list[dict]:
    """Primary phone destinations for this user, in order.

    Derived from ``build_sidebar_for_user`` rather than from a parallel table,
    so a role can never be offered a destination its sidebar would not show it.
    Route authorization still runs on the request; this only decides what to
    advertise.

    Pass ``sections`` when the caller has already built the sidebar for this
    request — the context processor has — so the registry is not walked twice
    on every page load. Omit it and the sections are built here, which is what
    tests and any standalone caller want.

    Returns up to ``MOBILE_NAV_MAX_PRIMARY`` items. The More control that opens
    the full navigation drawer is part of the template, not this list — it is
    always present and never role-dependent.
    """
    role = get_user_role_slug(user)
    if not role:
        return []

    if sections is None:
        sections = build_sidebar_for_user(user, current_path)

    catalogue, order = _mobile_catalogue(role, current_path, sections)
    # Still short only when the role sees very few pages at all; the sidebar's
    # own order fills it so the bar never renders half-empty.
    chosen = _pick(
        catalogue,
        (
            MOBILE_NAV_BY_ROLE.get(role, _MOBILE_NAV_FALLBACK),
            _MOBILE_NAV_FALLBACK,
            order,
        ),
        MOBILE_NAV_MAX_PRIMARY,
    )

    # Copied, never mutated in place: these dicts are the same objects the
    # sidebar is rendering from, and renaming them here would rename the
    # sidebar entry too.
    return [
        {**item, "label": MOBILE_NAV_SHORT_LABELS.get(item["page_key"], item["label"])}
        for item in chosen
    ]


def build_home_shortcuts_for_user(
    user, current_path: str, sections: list[dict] | None = None
) -> list[dict]:
    """Home's Quick access: up to ``HOME_SHORTCUTS_MAX`` of the role's own
    pages that are not already tabs in its bottom bar — or, for a role in
    ``HOME_SHORTCUTS_AS_SET``, the four the owner named, as named.

    Chosen from the same catalogue as the bar, so every shortcut is a page the
    role's sidebar offers; the page's own permission check still runs when it
    is opened.
    """
    role = get_user_role_slug(user)
    if not role:
        return []
    if sections is None:
        sections = build_sidebar_for_user(user, current_path)
    catalogue, order = _mobile_catalogue(role, current_path, sections)
    in_bar = (
        frozenset()
        if role in HOME_SHORTCUTS_AS_SET
        else frozenset(
            item["url"]
            for item in build_mobile_nav_for_user(user, current_path, sections)
        )
    )
    chosen = _pick(
        catalogue,
        (HOME_SHORTCUTS_BY_ROLE.get(role, ()), _HOME_SHORTCUTS_FALLBACK, order),
        HOME_SHORTCUTS_MAX,
        exclude_urls=in_bar,
    )
    return [
        {**item, "label": MOBILE_NAV_SHORT_LABELS.get(item["page_key"], item["label"])}
        for item in chosen
    ]
