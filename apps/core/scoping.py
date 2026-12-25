"""
Data-access scope resolution — faithful port of ScopeService.resolveUserScope.

EVERY query that returns operational records must be constrained by the resolved
scope — never return all rows and filter on the client. The scope captures the
role's reach:

  • Country roles (CD, IA, Accountant, Admin) → whole country.
  • RVP → summary-only, scoped to assigned region(s); NO school-level rows.
  • CCEO/PL → own assigned schools (+, for PL, the supervised-staff team lens).
  • Partner → only their own partner.

The capability flags (canViewFinancialData, canApprove, …) gate feature
surfaces. `school_queryset` / `aggregate_school_filter` produce the ORM
constraints matching the legacy schoolWhere / aggregateSchoolWhere.
"""

from __future__ import annotations

import logging

from dataclasses import dataclass, field
from typing import Iterable

from django.db.models import F, Lookup, Q

from apps.core.rbac import EdifyRole, Permission

logger = logging.getLogger(__name__)


COUNTRY_ROLES = {
    EdifyRole.COUNTRY_DIRECTOR.value,
    EdifyRole.IMPACT_ASSESSMENT.value,
    EdifyRole.PROGRAM_ACCOUNTANT.value,
    EdifyRole.BUSINESS_TRANSFORMATION_OFFICER.value,
    EdifyRole.ADMIN.value,
}
# Seeing the whole country is not the same as running it. Impact Assessment and
# the Programme Accountant need country-wide *visibility* to do their jobs —
# verifying completed work, confirming and paying accountabilities — and that is
# what COUNTRY_ROLES grants. Neither owns programme decisions about a school, so
# a guard that spends COUNTRY_ROLES as write authority hands them the Country
# Director's powers as a side effect of letting them read.
COUNTRY_WRITE_ROLES = {
    EdifyRole.COUNTRY_DIRECTOR.value,
    EdifyRole.ADMIN.value,
    # Owner, 2026-11-02: Impact Assessment has the Admin's operational reach,
    # the School Directory and school data among it.
    EdifyRole.IMPACT_ASSESSMENT.value,
}
# Who may place field work anywhere in the country. Impact Assessment does its
# own field work — school visits and assessment training — so it schedules; the
# Programme Accountant observes, pays and follows up accountabilities, and never
# schedules anything. The two roles share country-wide *visibility* and split on
# this, which is exactly why one set cannot serve both questions: reading
# COUNTRY_ROLES here gave the Accountant a planning power that is not part of
# the job, and reading COUNTRY_WRITE_ROLES would have taken IA's own work away.
COUNTRY_SCHEDULING_ROLES = {
    EdifyRole.COUNTRY_DIRECTOR.value,
    EdifyRole.IMPACT_ASSESSMENT.value,
    EdifyRole.ADMIN.value,
}
SUMMARY_ONLY_ROLES = {EdifyRole.REGIONAL_VICE_PRESIDENT.value}
# Roles bounded to the region(s) assigned to them, with school-level detail
# inside it. The Regional Programme Lead reads the work of the Programme Leads
# in their region and of the CCEOs those Leads supervise (owner, 2026-09-12);
# unlike the RVP they need the rows, not just the summary.
REGION_ROLES = {
    EdifyRole.REGIONAL_PROGRAM_LEAD.value,
    EdifyRole.REGIONAL_EDTECH_LEAD.value,
    EdifyRole.ONLINE_TRAINING_COORDINATOR.value,
}
# Country roles with no portfolio of their own. A cluster meeting, a group
# training and a core school's trainings are the programme of the CCEO or
# Programme Lead who holds them, and these three roles never plan one, owned or
# not. What they DO is go to schools, so the school visit is the one piece of
# field work the set does not govern — see `SCHOOL_VISIT_ROLES` below and
# `apps.planning.visit_requests.refuse_cluster`.
VISIT_ONLY_ROLES = {
    EdifyRole.COUNTRY_DIRECTOR.value,
    EdifyRole.IMPACT_ASSESSMENT.value,
    EdifyRole.PROGRAM_ACCOUNTANT.value,
}
# Whose school visit still waits for the school owner's yes.
#
# Owner, 2026-09-21: "some roles are not able to schedule client school visits
# while others can ... lift all the restrictions", for the CCEO, the Country
# Director, the Programme Lead, Impact Assessment and the Project Coordinator.
# The Country Director and Impact Assessment were in this set and are now in
# `SCHOOL_VISIT_ROLES`: their visit is scheduled outright rather than filed as
# a request nobody had decided on. The Programme Accountant, who was not named
# in the lift, keeps the request path exactly as it was — they observe, pay and
# follow up accountabilities, and schedule no field work of their own.
#
# The queue and the approve/decline decisions in `apps.planning.visit_requests`
# stay whatever this set holds: requests filed before today are still waiting
# on their owners.
VISIT_REQUEST_ROLES = {
    EdifyRole.PROGRAM_ACCOUNTANT.value,
}
# Who may put a school visit in the calendar, at ANY school, with nobody's
# approval (owner, 2026-09-21 — the five roles named above).
#
# This is the one place the answer lives. Before today it was spread across six
# surfaces that each re-derived it: the drawer's own permission check, the
# school resolver behind the drawer and its POST, the activity service's
# create-time target check, the request detour that turned a Country Director's
# visit into somebody else's decision, and the per-school visit counts in
# `apps.planning.visit_gate`. A role was refused at whichever of them it
# reached first, which is why the same person could see a Schedule button and
# still be told the visit could not be saved.
#
# Deliberately a list of roles rather than a portfolio test. The restriction
# being lifted IS the portfolio test: a Programme Lead could not schedule at a
# school of a CCEO they supervise, and a CCEO could not schedule at a school
# they cover but do not hold. Partner and MFI logins are not here — they belong
# to outside organisations, reach their own work through `partner_ids`, and
# keep the partner queue they already had.
SCHOOL_VISIT_ROLES = {
    EdifyRole.CCEO.value,
    EdifyRole.COUNTRY_PROGRAM_LEAD.value,
    EdifyRole.COUNTRY_DIRECTOR.value,
    EdifyRole.IMPACT_ASSESSMENT.value,
    EdifyRole.PROJECT_COORDINATOR.value,
}


@dataclass
class UserScope:
    """The resolved data-access scope for a user + active role."""

    user_id: str
    active_role: str
    permissions: list[str] = field(default_factory=list)
    country_scope: bool = False
    # The country a country-scoped role is bounded to, read from their staff
    # profile. Empty means "not bounded": Admin, or a country role with no
    # country on file, which keeps today's deployment-wide reach.
    country: str = ""
    region_ids: list[str] = field(default_factory=list)
    district_ids: list[str] = field(default_factory=list)
    cluster_ids: list[str] = field(default_factory=list)
    school_ids: list[str] = field(default_factory=list)  # union own + team
    own_school_ids: list[str] = field(default_factory=list)
    team_school_ids: list[str] = field(default_factory=list)
    core_school_ids: list[str] = field(default_factory=list)
    # The direct-portfolio twins of the three fields above. `district_ids`,
    # `cluster_ids` and `core_school_ids` are derived from the own+team union,
    # so a Programme Lead inherits the districts, clusters and core schools of
    # every CCEO they supervise — which is how supervision leaked into cluster
    # planning and the Core Schools list. Everything that *writes* reads these.
    own_district_ids: list[str] = field(default_factory=list)
    own_cluster_ids: list[str] = field(default_factory=list)
    own_core_school_ids: list[str] = field(default_factory=list)
    staff_ids: list[str] = field(default_factory=list)
    supervised_staff_ids: list[str] = field(default_factory=list)
    managed_staff_ids: list[str] = field(default_factory=list)
    # Every staff id whose StaffSchoolAssignment rows produced school_ids —
    # self + active coverage + supervisees. Lets consumers rebuild the school
    # set as a subquery instead of shipping thousands of literal ids.
    assignment_staff_ids: list[str] = field(default_factory=list)
    partner_ids: list[str] = field(default_factory=list)
    # The acting appointment this scope was resolved under, when the person
    # is working in one (apps.core.acting); empty in their own role. The
    # leader whose seat it delegates is `acting_seat_staff_id`.
    acting_assignment_id: str = ""
    acting_seat_staff_id: str = ""

    # Capability flags.
    can_view_summary_only: bool = False
    # True when a summary-only role (RVP) has real geography assigned and its
    # queries should be narrowed to `region_ids`. False means "no geography
    # configured — oversee the whole deployment". Consumers must branch on this
    # instead of testing `region_ids` for emptiness, which conflated
    # "unassigned" with "assigned to nothing" and emptied the RVP's pages.
    rvp_region_scoped: bool = False
    # True when this role reads a region's rows (REGION_ROLES) — the lens
    # oversight and analytics narrow to `region_ids`.
    region_scope: bool = False
    # The countries a region role oversees, and whether an administrator
    # assigned them (False: none assigned, so every country is in reach).
    region_countries: list[str] = field(default_factory=list)
    region_assigned: bool = False
    can_view_school_level_detail: bool = True
    can_view_partner_data: bool = False
    can_view_financial_data: bool = False
    can_view_own: bool = False
    can_view_team: bool = False
    can_view_country: bool = False
    can_approve: bool = False
    can_assign: bool = False
    can_export: bool = False


# Sentinel meaning "no rows match" — matches the legacy `['__none__']` idiom.
_NONE = ["__none__"]

# What a supervisor is told when they reach past oversight into a supervisee's
# work. One sentence, used by every guard, because the *reason* is the whole
# point: the record is not hidden from them and the answer is not "try again",
# it is "this is someone else's to do and you can ask them to do it".
OVERSIGHT_ONLY_MESSAGE = (
    "You have read-only supervisory oversight of this record. Operational "
    "planning must be completed by the responsible CCEO."
)
# The Country Director's answer to the same question (owner, 2026-10-08): the
# team's calendars and plans are theirs to read, and an officer's scheduled
# work is the officer's to edit, move or cancel.
TEAM_READ_ONLY_MESSAGE = (
    "You can see this activity but not change it: a team member's scheduled "
    "work is edited, rescheduled or cancelled by the person responsible for it."
)


def _uniq(items: Iterable[str]) -> list[str]:
    seen: dict[str, None] = {}
    for x in items:
        if x and x not in seen:
            seen[x] = None
    return list(seen.keys())


def _derive_from_schools(school_ids: list[str], own_school_ids: list[str]) -> dict:
    """Geography, clusters and the core subset, for the whole scope and for the
    direct portfolio alone.

    One pass over one query. The two answers have to come from the same rows:
    computing the direct set with a second query is how it drifts from the
    first, and the direct set is the one that decides what may be written.
    """
    empty = {
        "district_ids": [],
        "region_ids": [],
        "cluster_ids": [],
        "core_school_ids": [],
        "own_district_ids": [],
        "own_cluster_ids": [],
        "own_core_school_ids": [],
    }
    if not school_ids:
        return empty
    school_model = _get_school_model()
    if school_model is None:  # pragma: no cover - app not ready
        return empty
    rows = list(
        school_model.objects.filter(id__in=school_ids).values(
            "id", "district_id", "region_id", "cluster_id", "school_type"
        )
    )
    own = set(own_school_ids)
    mine = [r for r in rows if r["id"] in own]
    return {
        "district_ids": _uniq([r["district_id"] for r in rows]),
        "region_ids": _uniq([r["region_id"] for r in rows]),
        "cluster_ids": _uniq([r["cluster_id"] for r in rows if r["cluster_id"]]),
        "core_school_ids": [r["id"] for r in rows if r["school_type"] == "core"],
        "own_district_ids": _uniq([r["district_id"] for r in mine]),
        "own_cluster_ids": _uniq([r["cluster_id"] for r in mine if r["cluster_id"]]),
        "own_core_school_ids": [r["id"] for r in mine if r["school_type"] == "core"],
    }


def _regional_reach(assigned_region_ids) -> tuple[list[str], list[str], bool]:
    """The regions, countries and assignment state of a region role.

    A Regional Programme Lead is the Regional Lead for Christ-Centered
    Education (owner, 2026-09-12): they direct and coach the country programme
    teams of their region, "across multiple operational countries". Their
    reach is therefore whole countries. The geography rows an administrator
    writes name where they work, and every region of those countries is in
    reach. With none assigned they read every country on the platform, which
    is the RVP's rule for the same gap (see `rvp_region_scoped`), and their
    pages say so rather than silently showing nothing.
    """
    try:
        from apps.geography.models import Region
    except Exception:  # noqa: BLE001 - geography may not be ready
        return list(assigned_region_ids), [], bool(assigned_region_ids)

    countries = (
        _uniq(
            Region.objects.filter(id__in=assigned_region_ids)
            .order_by("country")
            .values_list("country", flat=True)
        )
        if assigned_region_ids
        else []
    )
    assigned = bool(countries)
    if not countries:
        countries = _uniq(
            Region.objects.order_by("country").values_list("country", flat=True)
        )
    region_ids = _uniq(
        Region.objects.filter(country__in=countries)
        .order_by("name")
        .values_list("id", flat=True)
    )
    return region_ids, countries, assigned


def _overseen_by_impact_assessment(assignment_model, staff_id) -> bool:
    """Whether an IA officer holds a supervisor link over this staff member.

    Deliberately *not* the reporting line. `StaffSupervisorAssignment` carries
    two kinds of row and says so: "PL→CCEO and CD→PL rows are direct reporting
    lines. IA/RVP rows are overlapping management oversight." The reporting line
    for every Impact Assessment officer runs to the Country Director
    (`apps.hr.review_authority.REVIEWER_ROLE_FOR`), so reading it would make an
    assistant impossible to express. An IA officer's assurance oversight of
    another is exactly the relationship "this person works inside that officer's
    remit", which is what the narrowed scope means.

    Read through the supervisor's held roles rather than `active_role`, which is
    whichever hat they have on right now: an oversight link does not lapse when
    its holder switches tabs.
    """
    from django.db.models import Q

    ia = EdifyRole.IMPACT_ASSESSMENT.value
    return (
        assignment_model.objects.filter(
            supervisee_id=staff_id,
            supervisor__deleted_at__isnull=True,
            supervisor__user__deleted_at__isnull=True,
        )
        .filter(
            Q(supervisor__user__active_role=ia)
            | Q(supervisor__user__roles__contains=[ia])
        )
        .exists()
    )


def resolve_user_scope(user) -> UserScope:
    """Resolve the scope for an AuthPrincipal. Defensive about missing apps —
    schools/partners/staff may not exist yet during the build; return an empty
    scope of the right shape so the country/summary-only paths keep working.

    Memoized per request (apps.core.request_cache): a Program Lead dashboard
    resolves scope five times, and at 15,000 schools each resolution walks the
    full assignment tree. Scope inputs (role, assignments, geography) cannot
    change mid-request; outside a request there is no cache."""
    from apps.core.request_cache import memoize

    return memoize(_scope_memo_key(user), lambda: _resolve_user_scope_uncached(user))


def _scope_memo_key(user) -> tuple:
    from apps.core.acting import acting_context

    context = acting_context(user)
    return (
        "user_scope",
        getattr(user, "pk", None),
        user.active_role,
        context.assignment_id if context is not None else "",
    )


def forget_user_scope(user) -> None:
    """Drop this request's memoized scope for the user.

    For the rare request that changes one of the scope's own inputs and then
    asks a scope question: a staff member who hands their school to a
    colleague and is then asked whether they may still open it. Without this
    the answer is the one from before the change.
    """
    from apps.core.request_cache import store

    bucket = store()
    if bucket is not None:
        bucket.pop(_scope_memo_key(user), None)


def _resolve_user_scope_uncached(user) -> UserScope:
    from apps.core.acting import (
        SCOPE_COUNTRY,
        SCOPE_PL_TEAM,
        acting_context,
        effective_permissions,
        seat as acting_seat,
    )

    role = user.active_role
    # In an acting appointment: the acting role's keys less the withheld
    # ones, and the seat of the leader who made the appointment.
    perms = effective_permissions(user)
    has = lambda p: p in perms  # noqa: E731
    acting = acting_context(user)
    team_seat = acting_seat(user, SCOPE_PL_TEAM)
    country_seat = acting_seat(user, SCOPE_COUNTRY)

    country_scope = role in COUNTRY_ROLES
    summary_only = role in SUMMARY_ONLY_ROLES

    region_ids: list[str] = []
    district_ids: list[str] = []
    cluster_ids: list[str] = []
    school_ids: list[str] = []
    own_school_ids: list[str] = []
    team_school_ids: list[str] = []
    assignment_staff_ids: list[str] = []
    core_school_ids: list[str] = []
    own_district_ids: list[str] = []
    own_cluster_ids: list[str] = []
    own_core_school_ids: list[str] = []
    supervised_staff_ids: list[str] = []
    managed_staff_ids: list[str] = []
    partner_ids: list[str] = []

    staff_id = user.staff_profile_id

    try:
        from apps.accounts.models import (
            StaffGeographyAssignment,
            StaffProfile,
            StaffSchoolAssignment,
            StaffSupervisorAssignment,
        )
    except Exception:  # noqa: BLE001 - accounts may not be ready in some unit contexts
        StaffGeographyAssignment = None  # type: ignore
        StaffProfile = None  # type: ignore
        StaffSchoolAssignment = None  # type: ignore
        StaffSupervisorAssignment = None  # type: ignore

    # Impact Assessment officers normally operate at country scope. An IA
    # assistant is different: they do field work inside one officer's remit and
    # the portfolio is the access boundary. Keeping the distinction data-driven
    # lets the country IA officer retain oversight while an assistant sees only
    # the schools assigned to them.
    #
    # The discriminator is an IA officer's oversight link, not
    # `StaffSchoolAssignment`. That table is *account ownership*, and the school
    # upload writes a row into it for every uploaded school whose account-owner
    # cell matches a staff profile by name — so a country IA officer named as
    # the owner on a single row of their own upload demoted themselves out of
    # the country, silently, in the same request that loaded it. One row of 16k
    # collapsed the lens to that row: no directory, no SSA, no country
    # oversight, and no error to say why. Ownership is written by an import;
    # the oversight link is set deliberately by CD, HR or Admin
    # (`apps.accounts.supervisor_service`), so only that can narrow the reach.
    if (
        role == EdifyRole.IMPACT_ASSESSMENT.value
        and staff_id
        and StaffSupervisorAssignment
        and _overseen_by_impact_assessment(StaffSupervisorAssignment, staff_id)
    ):
        country_scope = False

    if (summary_only or role in REGION_ROLES) and staff_id and StaffGeographyAssignment:
        # RVP sees summary performance — scope to assigned region(s). No
        # school-level rows (see school_queryset); analytics get country counts.
        #
        # An RVP with no region assignment oversees the whole deployment rather
        # than nothing: region rows are optional (the staff-setup UI writes
        # district assignments, and the seed writes none), and treating an
        # empty list as "no data" silently emptied /analytics, /impact and /ssa
        # for the very role those pages are built for. `rvp_region_scoped`
        # records which of the two applies so callers never have to re-derive
        # it from an empty list.
        geo = StaffGeographyAssignment.objects.filter(
            staff_id=staff_id, region_id__isnull=False
        ).values_list("region_id", flat=True)
        region_ids = _uniq(geo)
        # Fall back to any region reachable through assigned districts before
        # concluding this RVP has no geography at all — the staff-setup UI
        # writes district rows, not region rows.
        if not region_ids:
            district_ids_assigned = _uniq(
                StaffGeographyAssignment.objects.filter(
                    staff_id=staff_id, district_id__isnull=False
                ).values_list("district_id", flat=True)
            )
            if district_ids_assigned:
                try:
                    from apps.geography.models import District

                    region_ids = _uniq(
                        District.objects.filter(
                            id__in=district_ids_assigned
                        ).values_list("region_id", flat=True)
                    )
                except Exception:  # noqa: BLE001 - geography may not be ready
                    region_ids = []
    elif country_scope:
        # Country roles are not row-constrained by geography here.
        pass
    elif (
        role
        in (
            EdifyRole.CCEO.value,
            EdifyRole.COUNTRY_PROGRAM_LEAD.value,
            EdifyRole.IMPACT_ASSESSMENT.value,
        )
        and staff_id
        and StaffSchoolAssignment
    ):
        from django.utils import timezone
        from apps.accounts.models import TemporaryCoverageAssignment

        now = timezone.now()
        active_coverages = TemporaryCoverageAssignment.objects.filter(
            covering_staff_id=staff_id,
            start_datetime__lte=now,
            end_datetime__gte=now,
            status="active",
        )
        covered_staff_ids = list(
            active_coverages.values_list("original_staff_id", flat=True)
        )

        own_query = Q(staff_id=staff_id)
        if covered_staff_ids:
            own_query |= Q(staff_id__in=covered_staff_ids)

        # Own assigned schools (personal field work).
        own = StaffSchoolAssignment.objects.filter(own_query).values_list(
            "school_id", flat=True
        )
        own_school_ids = _uniq(own)

        # PL also supervises CCEOs — their schools form the TEAM lens (distinct
        # from own, so the three PL layers — own / team / combined — are real).
        has_pl_coverage = False
        if covered_staff_ids:
            from apps.accounts.models import StaffProfile
            from apps.core.role_holding import holds_role_q

            has_pl_coverage = StaffProfile.objects.filter(
                holds_role_q(EdifyRole.COUNTRY_PROGRAM_LEAD),
                id__in=covered_staff_ids,
            ).exists()

        if (
            role == EdifyRole.COUNTRY_PROGRAM_LEAD.value or has_pl_coverage
        ) and StaffSupervisorAssignment:
            supervisor_query = Q(supervisor_id=staff_id)
            if covered_staff_ids:
                supervisor_query |= Q(supervisor_id__in=covered_staff_ids)
            if team_seat is not None:
                # An Acting Programme Lead reads the team of the Lead who
                # appointed them, from the reporting line as it stands today.
                supervisor_query |= Q(supervisor_id=team_seat.seat_staff_id)

            # Departed staff are not supervisees. Offboarding soft-deletes the
            # profile but leaves the supervisor link standing, and this query
            # had no `deleted_at` filter — so `supervised_staff_ids` kept
            # returning people who had left. That set is consumed by ~15
            # services including `can_view_record`, which meant a live Program
            # Lead retained access to a departed employee's records, and every
            # team headline (span of control, team targets) counted them.
            supervisees = StaffSupervisorAssignment.objects.filter(
                supervisor_query, supervisee__deleted_at__isnull=True
            ).values_list("supervisee_id", flat=True)
            supervised_staff_ids = _uniq(supervisees)
            if team_seat is not None:
                # The whole team including the substantive Lead, and never
                # the acting leader themself: their own work stays their own
                # (`own_school_ids`), so nobody oversees themselves.
                supervised_staff_ids = _uniq(
                    [
                        *(i for i in supervised_staff_ids if i != staff_id),
                        team_seat.seat_staff_id,
                    ]
                )
            if supervised_staff_ids and StaffSchoolAssignment:
                team = StaffSchoolAssignment.objects.filter(
                    staff_id__in=supervised_staff_ids
                ).values_list("school_id", flat=True)
                team_school_ids = [s for s in _uniq(team) if s not in own_school_ids]

        school_ids = _uniq([*own_school_ids, *team_school_ids])
        assignment_staff_ids = _uniq(
            [staff_id, *covered_staff_ids, *supervised_staff_ids]
        )

        # Derive geography + clusters + core subset from the in-scope schools,
        # and the direct-portfolio twin of each from the own schools alone.
        derived = _derive_from_schools(school_ids, own_school_ids)
        district_ids = derived["district_ids"]
        region_ids = derived["region_ids"]
        cluster_ids = derived["cluster_ids"]
        core_school_ids = derived["core_school_ids"]
        own_district_ids = derived["own_district_ids"]
        own_cluster_ids = derived["own_cluster_ids"]
        own_core_school_ids = derived["own_core_school_ids"]
    elif role == EdifyRole.PROJECT_COORDINATOR.value and staff_id:
        try:
            from apps.projects.models import Project, ProjectSchoolAssignment

            project_ids = list(
                Project.objects.filter(
                    Q(manager_staff_id=staff_id)
                    | Q(
                        staff_assignments__staff_id=staff_id,
                        staff_assignments__is_active=True,
                    )
                )
                .distinct()
                .values_list("id", flat=True)
            )
            own_school_ids = list(
                ProjectSchoolAssignment.objects.filter(
                    project_id__in=project_ids
                ).values_list("school_id", flat=True)
            )
            school_ids = _uniq(own_school_ids)
            derived = _derive_from_schools(school_ids, school_ids)
            district_ids = derived["district_ids"]
            region_ids = derived["region_ids"]
            cluster_ids = derived["cluster_ids"]
            core_school_ids = derived["core_school_ids"]
            own_district_ids = derived["own_district_ids"]
            own_cluster_ids = derived["own_cluster_ids"]
            own_core_school_ids = derived["own_core_school_ids"]
        except Exception:
            # Logged, not swallowed. A scope that fails to compute falls
            # through to an empty one, and an empty scope is indistinguishable
            # from "this coordinator manages nothing" — the page renders 200
            # with no schools and nobody is told why. The fall-through is the
            # safe behaviour (no data beats wrong data); the silence was not.
            logger.exception(
                "Project Coordinator scope computation failed for user %s; "
                "falling back to an empty scope",
                getattr(user, "user_id", None),
            )
    elif role in (EdifyRole.PARTNER_ADMIN.value, EdifyRole.PARTNER_FIELD_OFFICER.value):
        # Partner users see ONLY their own partner's activities.
        partner_ids = resolve_partner_ids(user)
        if partner_ids:
            try:
                from apps.partners.models import PartnerAssignment

                # Schools the partner holds. One withdrawn from them, or
                # handed back, is no longer theirs to read: it used to stay
                # in their scope, and so in their school counts, for good.
                assigned_schools = list(
                    PartnerAssignment.objects.filter(partner_id__in=partner_ids)
                    .exclude(status__in=PartnerAssignment.RELEASED_STATUSES)
                    .values_list("school_id", flat=True)
                )
                school_ids = _uniq(assigned_schools)
                # `own_school_ids` stays empty for partner users, as it always
                # has: a partner delivers work at a school, it does not own the
                # school record. The direct-portfolio twins follow it, so this
                # narrowing changes nothing for partners.
                derived = _derive_from_schools(school_ids, own_school_ids)
                district_ids = derived["district_ids"]
                region_ids = derived["region_ids"]
                cluster_ids = derived["cluster_ids"]
                core_school_ids = derived["core_school_ids"]
                own_district_ids = derived["own_district_ids"]
                own_cluster_ids = derived["own_cluster_ids"]
                own_core_school_ids = derived["own_core_school_ids"]
            except Exception:
                # Same reasoning as the coordinator branch above: a partner
                # seeing an empty workspace and a partner whose scope query
                # blew up look identical from the outside.
                logger.exception(
                    "Partner scope computation failed for user %s; falling "
                    "back to an empty scope",
                    getattr(user, "user_id", None),
                )

    # Organisational management can overlap a direct reporting line. Program
    # Leads keep `supervised_staff_ids` for approvals and school scope, while
    # this list also represents IA/RVP oversight and the CD's automatic
    # country-wide management responsibility.
    management_roles = {
        EdifyRole.COUNTRY_PROGRAM_LEAD.value,
        EdifyRole.COUNTRY_DIRECTOR.value,
        EdifyRole.IMPACT_ASSESSMENT.value,
        EdifyRole.REGIONAL_VICE_PRESIDENT.value,
    }
    if staff_id and role in management_roles and StaffProfile:
        if role == EdifyRole.COUNTRY_DIRECTOR.value:
            # An Acting Country Director reads the country of the Director
            # who appointed them, not whatever their own profile names.
            manager_country = (
                country_seat.country
                if country_seat is not None
                else StaffProfile.objects.filter(id=staff_id)
                .values_list("country", flat=True)
                .first()
            )
            country_team_roles = [
                EdifyRole.COUNTRY_PROGRAM_LEAD.value,
                EdifyRole.IMPACT_ASSESSMENT.value,
                EdifyRole.PROGRAM_ACCOUNTANT.value,
                EdifyRole.CCEO.value,
            ]
            if manager_country:
                managed_staff_ids = _uniq(
                    StaffProfile.objects.filter(
                        country=manager_country,
                        deleted_at__isnull=True,
                        user__deleted_at__isnull=True,
                    )
                    .exclude(id=staff_id)
                    .filter(
                        Q(user__active_role__in=country_team_roles)
                        | Q(user__roles__overlap=country_team_roles)
                    )
                    .values_list("id", flat=True)
                )
        elif StaffSupervisorAssignment:
            managed_staff_ids = _uniq(
                StaffSupervisorAssignment.objects.filter(
                    supervisor_id=staff_id,
                    supervisee__deleted_at__isnull=True,
                    supervisee__user__deleted_at__isnull=True,
                ).values_list("supervisee_id", flat=True)
            )
            if role == EdifyRole.COUNTRY_PROGRAM_LEAD.value:
                managed_staff_ids = _uniq([*managed_staff_ids, *supervised_staff_ids])

    region_countries: list[str] = []
    region_assigned = False
    if role in REGION_ROLES:
        region_ids, region_countries, region_assigned = _regional_reach(region_ids)

    country = ""
    if country_scope and role != EdifyRole.ADMIN.value and staff_id:
        # `staff_profile_id` above already fetched and cached the reverse
        # one-to-one, so this is a free attribute read, not a second query.
        try:
            country = (user.staff_profile.country or "").strip()
        except Exception:  # noqa: BLE001 - no profile, no country
            country = ""
    if country_scope and country_seat is not None:
        # Bounded to the appointing Director's country, always: an acting
        # appointment without one resolves no acting capacity at all
        # (apps.acting.services.still_valid), so this is never blank.
        country = country_seat.country

    return UserScope(
        user_id=user.user_id,
        active_role=role,
        permissions=perms,
        country_scope=country_scope,
        country=country,
        region_ids=region_ids,
        district_ids=district_ids,
        cluster_ids=cluster_ids,
        school_ids=school_ids,
        own_school_ids=own_school_ids,
        team_school_ids=team_school_ids,
        assignment_staff_ids=assignment_staff_ids,
        core_school_ids=core_school_ids,
        own_district_ids=own_district_ids,
        own_cluster_ids=own_cluster_ids,
        own_core_school_ids=own_core_school_ids,
        staff_ids=[staff_id] if staff_id else [],
        supervised_staff_ids=supervised_staff_ids,
        managed_staff_ids=managed_staff_ids,
        partner_ids=partner_ids,
        acting_assignment_id=acting.assignment_id if acting is not None else "",
        acting_seat_staff_id=acting.seat_staff_id if acting is not None else "",
        can_view_summary_only=summary_only,
        rvp_region_scoped=bool(summary_only and region_ids),
        region_scope=role in REGION_ROLES,
        region_countries=region_countries,
        region_assigned=region_assigned,
        can_view_school_level_detail=not summary_only,
        can_view_partner_data=has(Permission.PARTNER_VIEW.value),
        can_view_financial_data=has(Permission.BUDGET_VIEW_DETAIL.value)
        or has(Permission.PAYMENT_ACT.value),
        can_view_own=bool(own_school_ids) or (not country_scope and not summary_only),
        can_view_team=bool(managed_staff_ids)
        or (role == EdifyRole.COUNTRY_PROGRAM_LEAD.value)
        or country_scope,
        can_view_country=country_scope,
        can_approve=has(Permission.BUDGET_APPROVE.value)
        or has(Permission.IA_VERIFY.value),
        can_assign=has(Permission.ACTIVITY_ASSIGN.value),
        can_export=has(Permission.EXPORT.value),
    )


def resolve_partner_ids(user) -> list[str]:
    """Resolve the partner id(s) a partner user acts as.

    1) canonical FK — a partner field officer authenticates as Partner.userId.
    2) demo role-bridge fallback — the seed never sets Partner.userId, and the
       FE partner demo user maps by ROLE; pin to the first active partner.
       Disable in production once real linkage exists (PARTNER_ROLE_BRIDGE=false).
    """
    from django.conf import settings

    partner_model = _get_partner_model()
    if partner_model is None:
        return []
    linked = (
        partner_model.objects.filter(user_id=user.user_id, active_status=True)
        .order_by("created_at")
        .first()
    )
    if linked:
        return [linked.id]
    # 1b) a team member the organisation gave a login of their own (owner,
    # 2026-10-09) signs in as that organisation.
    # Asked only of a partner role: staff pay no query for it.
    membership = None
    if getattr(user, "active_role", "") in ("PartnerAdmin", "PartnerFieldOfficer"):
        from apps.partners.models import PartnerMember

        membership = (
            PartnerMember.objects.filter(
                user_id=user.user_id, active=True, partner__active_status=True
            )
            .values_list("partner_id", flat=True)
            .first()
        )
    if membership:
        return [membership]
    if getattr(settings, "PARTNER_ROLE_BRIDGE", False):
        first = (
            partner_model.objects.filter(active_status=True)
            .order_by("created_at")
            .first()
        )
        if first:
            return [first.id]
    return []


def may_write_school(scope: UserScope, school) -> bool:
    """Return whether this person may change the record of `school` itself.

    The one place the direct-portfolio rule is expressed for schools, so that
    every write surface asks the same question. Planning asks it through
    `_assert_target_in_scope` and cluster membership through
    `set_school_cluster_membership`; anything that edits the school row —
    graduating it to Champion, changing its type — asks it here rather than
    growing a fourth private copy that can drift from the other three.

    The Country Director and Admin act everywhere, because the programme is
    their remit. Everyone else acts on the schools in their own portfolio.

    Two roles are deliberately absent from both halves. **Supervisors**: a
    Programme Lead sees a CCEO's school on oversight and asks about it, which
    is the whole distinction §7 draws. **Impact Assessment and the Programme
    Accountant**: they hold country-wide visibility so they can verify and pay,
    which is why this reads `COUNTRY_WRITE_ROLES` and not `country_scope` —
    the latter would have let a verifier graduate a school.

    Summary-only roles (RVP) are readers by construction and get nothing here —
    `own_school_ids` is empty for them, so they fall through to False.
    """
    if getattr(scope, "active_role", None) in COUNTRY_WRITE_ROLES:
        return True
    school_id = getattr(school, "id", school)
    return bool(scope.own_school_ids) and school_id in scope.own_school_ids


def assert_may_write_school(principal, school, *, action: str = "change") -> None:
    """Raise Forbidden unless `principal` owns `school` (or works country-wide)."""
    from apps.core.exceptions import Forbidden

    if not may_write_school(resolve_user_scope(principal), school):
        # A school nobody holds has no owner to ask: the country's field
        # staff may complete its record (owner, 2026-10-10).
        from apps.schools.data_gaps import open_to

        if open_to(principal, school.id):
            return
        raise Forbidden(
            f"You can only {action} a school in your own portfolio. "
            "This one belongs to another staff member — ask its owner, or a "
            "country role, to act."
        )


def cluster_owner_ids(scope: UserScope, *, direct_only: bool = False) -> set[str]:
    """Every id a cluster this person is responsible for could be filed under.

    Two expansions, both load-bearing:

    * **Both id spaces.** `Cluster.responsible_staff_id` is a plain CharField.
      The edit drawer writes a *User* id; other paths write a StaffProfile id.
      A set built from one space silently disowns the clusters filed under the
      other — the trap `owner_ids` exists for.
    * **The team.** A Programme Lead can *see* their CCEOs' clusters, so their
      supervisees' ids belong in the same set rather than in a second branch
      that could drift from this one.

    `direct_only` drops the second expansion. Seeing a cluster and being able
    to plan a meeting in it are different questions, and answering both from
    one set is what let a Programme Lead schedule cluster work inside a CCEO's
    portfolio. Every write asks with `direct_only=True`; reads ask without it.
    """
    ids = {scope.user_id} | set(scope.staff_ids)
    if not direct_only:
        ids |= set(scope.supervised_staff_ids)
    ids = {i for i in ids if i}
    if not ids:
        return set()
    try:
        from apps.accounts.models import StaffProfile  # type: ignore
    except Exception:  # noqa: BLE001 - accounts may not be ready
        return ids
    # Profile id → user id, and user id → profile id, so either space resolves.
    pairs = StaffProfile.objects.filter(Q(id__in=ids) | Q(user_id__in=ids)).values_list(
        "id", "user_id"
    )
    for profile_id, user_id in pairs:
        ids.update({i for i in (profile_id, user_id) if i})
    return ids


def cluster_in_scope(scope: UserScope, cluster, *, direct_only: bool = False) -> bool:
    """Return whether a cluster is inside an operational user's scope.

    **A cluster belongs to the person responsible for it, not to a district.**
    The rule used to be geographic — anyone with a school in the district could
    work every cluster in it — which meant four CCEOs sharing Mukono each saw
    all fifteen of its clusters and could move a school into any of them. A
    cluster is somebody's portfolio; sharing a district is not sharing it.

    Country roles (CD, IA, Accountant, Admin) and summary-only roles (RVP) see
    every cluster, because their job is the whole picture. Everyone else sees
    the clusters they are responsible for — a Programme Lead's set includes
    their CCEOs' — plus any cluster already holding one of their schools, which
    is how a cluster becomes theirs in practice even before the column is set.

    **Ownership binds only once it is set.** A cluster with no responsible
    staff is unassigned, not somebody else's, and it stays reachable from its
    district so it can be picked up. Without that carve-out the rule would have
    been retroactive: every cluster created before the column was captured — all
    of them — would have belonged to nobody and been schedulable by nobody, and
    `test_cceo_can_schedule_a_cluster_in_their_assigned_district` says in as
    many words that a not-yet-populated cluster must remain schedulable.
    """
    # Soft-deleted first, and for everyone: `cluster_queryset` filters these
    # out, so a predicate that let them through disagreed with its own set
    # form — a retired cluster answered "in scope" to every caller that asked
    # the question one record at a time.
    if getattr(cluster, "deleted_at", None) is not None:
        return False
    if scope.country_scope:
        if not country_bound(scope):
            return True
        cluster_model = _get_cluster_model()
        return bool(
            cluster_model
            and cluster_model.objects.filter(
                cluster_country_q(scope), id=getattr(cluster, "id", None)
            ).exists()
        )
    if scope.can_view_summary_only:
        return True
    # Which of the two portfolios the question is about. `cluster_ids` and
    # `district_ids` are both derived from the own+team school union, so
    # reading them for a write would have re-opened through geography exactly
    # what dropping the supervisees from `cluster_owner_ids` closes.
    in_cluster_ids = scope.own_cluster_ids if direct_only else scope.cluster_ids
    in_district_ids = scope.own_district_ids if direct_only else scope.district_ids
    if getattr(cluster, "id", None) in in_cluster_ids:
        return True
    owner = (getattr(cluster, "responsible_staff_id", "") or "").strip()
    if owner:
        return owner in cluster_owner_ids(scope, direct_only=direct_only)
    return bool(
        getattr(cluster, "district_id", None) and cluster.district_id in in_district_ids
    )


def cluster_queryset(scope: UserScope, base=None, *, direct_only: bool = False):
    """The clusters this user may pick, as a queryset.

    The set form of `cluster_in_scope`, and it must stay the set form: four
    pickers each re-derived "which clusters can I offer" and they did not
    agree. The activity picker offered **every cluster in the country**, so a
    CCEO chose one, and the service then refused it — the drawer promising what
    the service rejects is precisely what `cluster_in_scope` says this rule
    exists to prevent.

    Fails closed. The repeated inline version read

        if not scope.country_scope and scope.district_ids:
            clusters = clusters.filter(district_id__in=scope.district_ids)

    which skips the filter entirely when a user has no districts — so the one
    person with no geography at all saw everyone's clusters. `cluster_in_scope`
    returns False for that user, and this returns nothing, so the two agree.
    Somebody with no clusters yet can still create one; the drawer's "new
    cluster" path does not go through here.

    A cluster with an owner reaches that owner's chain only. One with no owner
    is unassigned rather than somebody else's, so it stays visible from its
    district and can be picked up — `list_ownerless_clusters` names them.

    `direct_only` is the set form of `cluster_in_scope(..., direct_only=True)`
    — the clusters this person may *plan in*, which for a supervisor is a
    strictly smaller set than the ones they may read. Every picker that leads
    to a write passes it, so the drawer offers exactly what the service will
    accept.
    """
    cluster_model = _get_cluster_model()
    if cluster_model is None:  # pragma: no cover - app not ready
        return None

    qs = base if base is not None else cluster_model.objects.all()
    qs = qs.filter(deleted_at__isnull=True)
    if scope.country_scope:
        return qs.filter(cluster_country_q(scope))
    if scope.can_view_summary_only:
        return qs
    in_cluster_ids = scope.own_cluster_ids if direct_only else scope.cluster_ids
    in_district_ids = scope.own_district_ids if direct_only else scope.district_ids
    unassigned = Q(responsible_staff_id__isnull=True) | Q(responsible_staff_id="")
    return qs.filter(
        Q(responsible_staff_id__in=cluster_owner_ids(scope, direct_only=direct_only))
        # One array: an officer's clusters run to a thousand ids, and this
        # filter is in every statement that reads their clusters.
        | Q(id__in=id_list(in_cluster_ids))
        | (unassigned & Q(district_id__in=in_district_ids))
    )


# ── ORM query constraints (legacy schoolWhere / aggregateSchoolWhere) ────────
def _operationally_active(qs):
    """Not deleted, and not closed.

    Kept here rather than imported from apps.schools so core.scoping does not
    take a dependency on an app it is scoping — the status values are a small
    stable vocabulary and duplicating the tuple is cheaper than the import
    cycle. The health check asserts the two agree.
    """
    return qs.filter(
        deleted_at__isnull=True,
        operational_status__in=("active", "reopened"),
    )


# ── Country boundary ─────────────────────────────────────────────────────────
# "Country scope" used to mean the whole deployment. A Country Director,
# Impact Assessment officer or Accountant is bounded to *their* country: the
# one on their staff profile, matched against the region a school or cluster
# sits in and the profile of whoever is responsible for an activity. Admin and
# a country role with no country on file stay deployment-wide, so a single-
# country deployment behaves exactly as before.
def country_bound(scope: UserScope) -> bool:
    return bool(scope.country_scope and scope.country)


def school_country_q(scope: UserScope, prefix: str = "") -> Q:
    """Q for a School queryset (or one reached through ``prefix``).

    A school carries no country of its own; it inherits one through
    `region -> country`. An upload row whose district cell matched no district
    leaves `region` null, and `region__country` matches nothing — so on the
    region arm alone such a row sits in *no* country lens at all, invisible to
    every country role at once (the failure named in "Impact Assessment can
    reach the schools its uploads could not attach"). That is not a boundary,
    it is a hole: the uploader cannot see, count, assess or place the rows they
    just loaded, and the only role that runs the school upload is the one it
    hides them from.

    So an unplaced school is reached through its account owner instead, exactly
    as `activity_country_q` reaches an activity that has neither school nor
    cluster. With no owner to place it either, it is offered to every country
    lens rather than to none: a row belonging to nobody has to be somebody's to
    fix, and placing it (a district, or an owner in the Staff Setup Queue) is
    what moves it onto the region arm for good.
    """
    if not country_bound(scope):
        return Q()
    return school_in_country_q(scope.country, prefix)


def school_in_country_q(country: str, prefix: str = "") -> Q:
    """The same boundary from a plain country name, for the callers that hold
    one rather than a scope (`apps.hr.contribution_scope.scope_activities`).

    One implementation, two entry points: two spellings of a boundary
    eventually disagree about which rows are inside it, and the disagreement
    shows up as a page whose total does not match the list below it.
    """
    if not country:
        return Q()
    return Q(**{f"{prefix}region__country": country}) | unplaced_school_q(
        country, prefix
    )


def unplaced_school_q(country: str, prefix: str = "") -> Q:
    """The region-less schools a country lens reaches (see above).

    Exported because "unplaced" is a condition the directory, the analytics
    dashboard and the SSA upload all need to name, and three spellings of one
    condition eventually disagree about which rows are in it.
    """
    from apps.accounts.models import StaffProfile

    owner = f"{prefix}account_owner_id"
    here = StaffProfile.objects.filter(country=country).values("id")
    # A staff profile with no country on file places nobody, so a school it
    # owns is as unplaced as one owned by nobody.
    stateless = StaffProfile.objects.filter(
        Q(country__isnull=True) | Q(country="")
    ).values("id")
    # `prefix` reaches a *nullable* school on an activity, and a null FK makes
    # every field behind it read null across the outer join — so without this
    # first clause "the school has no region" also matched "there is no school",
    # and a country lens would have swept up every cluster training in every
    # other country. The condition is "an unplaced school", not "no school";
    # the row with no school at all is placed by the third arm of
    # `activity_country_q` instead. On a School queryset the clause is the
    # primary key, always true and never a join.
    return (
        Q(**{f"{prefix}id__isnull": False})
        & Q(**{f"{prefix}region__isnull": True})
        & (
            Q(**{f"{owner}__in": here})
            | Q(**{f"{owner}__isnull": True})
            | Q(**{owner: ""})
            | Q(**{f"{owner}__in": stateless})
        )
    )


def cluster_country_q(scope: UserScope, prefix: str = "") -> Q:
    """A cluster carries its own region and a district; either places it."""
    if not country_bound(scope):
        return Q()
    return Q(**{f"{prefix}region__country": scope.country}) | Q(
        **{f"{prefix}district__region__country": scope.country}
    )


def country_staff_ids(scope: UserScope):
    """Staff profile ids in the scope's country, as an unevaluated subquery."""
    from apps.accounts.models import StaffProfile

    return StaffProfile.objects.filter(country=scope.country).values("id")


def country_user_ids(scope: UserScope):
    """User ids of the staff in the scope's country, unevaluated.

    Finance records (fund requests, weekly requests, cost lines) hang off a
    responsible *user*, not a school, so the country boundary reaches them
    through the person.
    """
    from apps.accounts.models import StaffProfile

    return StaffProfile.objects.filter(country=scope.country).values("user_id")


def person_country_q(scope: UserScope, field: str) -> Q:
    """Q bounding a user-id field to the scope's country (no-op unbounded)."""
    if not country_bound(scope):
        return Q()
    return Q(**{f"{field}__in": country_user_ids(scope)})


def activity_country_q(scope: UserScope) -> Q:
    """An activity is in the country through its school, its cluster, or —
    when it has neither — the person responsible for it."""
    if not country_bound(scope):
        return Q()
    return (
        school_country_q(scope, "school__")
        | cluster_country_q(scope, "cluster__")
        | (
            Q(school__isnull=True, cluster__isnull=True)
            & Q(responsible_staff_id__in=country_staff_ids(scope))
        )
    )


def school_queryset(scope: UserScope, *, direct_only: bool = False):
    """Return the base queryset for the School model, scope-constrained.

    Summary-only roles (RVP) receive NO school-level rows — they use aggregate
    summaries only. Returns None if the schools app isn't installed yet.

    `direct_only` narrows the result to schools assigned to this person, dropping
    the supervised team's schools that `scope.school_ids` unions in. It exists
    for the School Directory and its bulk actions, where a supervising Program
    Lead was operating on CCEO-owned schools as if they were their own: on
    production a PL's directory listed 2171 schools of which 1030 (47.4%)
    belonged to two supervised CCEOs, offering the same edit, cluster, project
    and staff-match controls on all of them. Supervision is not ownership.

    It is deliberately opt-in. The flat own+team scope is correct for the
    surfaces that read it — team targets, PL analytics, the review queue — and
    ~15 services depend on it, so this changes the directory alone rather than
    the meaning of `school_ids`.

    Country-scope roles are unaffected: they hold no per-school assignment rows,
    so `own_school_ids` is empty for them and narrowing would blank their
    directory rather than restrict it.
    """
    school_model = _get_school_model()
    if school_model is None:
        return None
    # Operationally active only. This is the directory-and-planning queryset,
    # and a school that has closed must not be offered for new work, counted
    # in a current total, or listed as somebody's to visit. History does not
    # come through here — `scoped_school_queryset` serves the analytics
    # surfaces, and it deliberately keeps closed schools so a report about
    # last quarter still counts a school that was open then.
    qs = _operationally_active(school_model.objects.all())
    if scope.active_role == "CountryDirector":
        from django.conf import settings

        if not getattr(settings, "ALLOW_CD_OPERATIONAL_PLANNING", False):
            return qs.none()
    if scope.country_scope:
        return qs.filter(school_country_q(scope))
    if scope.region_scope:
        # A region role READS the schools of its countries and operates on
        # none of them: it holds no school, planning, cluster or funding
        # authority (see rbac.py, EdifyRole.REGIONAL_PROGRAM_LEAD). Its reach
        # is resolved in `_regional_reach`.
        return (
            qs.filter(region_id__in=scope.region_ids) if scope.region_ids else qs.none()
        )
    if scope.can_view_summary_only:
        return qs.none()
    if direct_only:
        # No own_school_ids means no directly-assigned schools, which is an
        # empty directory — not a fall-through to the team's.
        return qs.filter(_school_ids(scope.own_school_ids))
    if scope.school_ids:
        return qs.filter(_school_ids(scope.school_ids))
    return qs.none()


def or_empty(queryset, model):
    """``queryset``, or an empty queryset of ``model`` when the scope gives none.

    The scope helpers return ``None`` for "no rows at all". Callers wrote
    ``direct_portfolio_schools(scope) or School.objects.none()``, but ``or``
    asks the QuerySet for its truth value, and Django answers that by fetching
    every row: a Country Director's planning page read all ~16,000 schools,
    60 columns each, only to decide the queryset was not empty before
    filtering it (performance rescue, 2026-09-23). This tests for ``None``.
    """
    return queryset if queryset is not None else model.objects.none()


def id_array(ids):
    """``ids`` as one array parameter, for an ``__in`` lookup on a text key.

    ``field__in=[...]`` binds one placeholder per id. A country reader's
    scope is tens of thousands of ids, and a statement that size costs more
    to build, adapt and plan than to run: ~0.2 s per query at 16,000 ids,
    several queries a page (performance rescue, 2026-09-23; 2026-09-24
    audit at 50,000 schools). ``field__in=id_array(ids)`` returns the same
    rows with one parameter.
    """
    from django.db.models.expressions import RawSQL

    return RawSQL("SELECT unnest(%s::varchar[])", [[str(i) for i in ids]])


def id_list(ids):
    """``ids`` for a ``field__in=`` lookup: one array parameter, or ``[]``.

    `id_array` for any list that holds something. An empty list is returned
    as it is, because Django answers ``field__in=[]`` without a statement and
    `id_array` of nothing would send one: a person with no clusters would
    pay for the questions nobody needed asked.
    """
    ids = [str(i) for i in ids]
    return id_array(ids) if ids else ids


class _AnyId(Lookup):
    """``lhs = ANY(%s::varchar[])``, built by `any_id`; never registered."""

    lookup_name = "any_id"
    prepare_rhs = False

    def as_sql(self, compiler, connection):
        lhs, lhs_params = self.process_lhs(compiler, connection)
        return f"{lhs} = ANY(%s::varchar[])", [*lhs_params, self.rhs]


def any_id(field: str, ids):
    """``field`` equal to one of ``ids``: ``.filter(any_id("school_id", ids))``.

    The same rows as ``field__in=id_array(ids)``, also bound as one array. The
    difference is the plan: behind ``IN (SELECT unnest(...))`` the planner
    guesses 200 distinct ids and probes an index once per id, which for tens
    of thousands of ids is a loop of index probes and a spilled aggregate. ``=
    ANY`` is estimated from the array itself: a long list becomes one hashed
    scan, a short one still uses the index (2026-09-24 audit at 50,000 schools:
    a country's cost-line totals 372 ms -> 99 ms of execution). For a few
    thousand ids, such as a country's clusters, the two measured the same or
    `id_array` slightly quicker, so those callers keep it.
    """
    return _AnyId(F(field), [str(i) for i in ids])


def _school_ids(ids):
    """A scope's schools as a filter on ``School.id``, bound as one array.

    A Programme Lead's scope is their own schools and their team's: about
    4,700 ids at production size. Written as ``id__in=[...]`` that is 4,700
    placeholders in every statement that reads through the scope, and a page
    reads through it dozens of times: Core Schools oversight sent 165,000
    values in 107 statements and spent most of a second building, adapting
    and parsing them (2026-10-08). The rows are the same.

    An empty list stays ``id__in=[]``: Django answers that without asking
    the database at all, which a Programme Lead who holds no school of their
    own relies on four times on the School Directory alone.
    """
    if not ids:
        return Q(id__in=[])
    return any_id("id", ids)


def direct_portfolio_schools(scope: UserScope, base=None):
    """The schools this person may operate on — the direct portfolio.

    Named, rather than left as `school_queryset(scope, direct_only=True)` at
    twenty call sites, so the two questions have two names. Everything that
    schedules, assigns, edits, uploads or exports operational rows asks this
    one; `team_oversight_schools` answers the other half, and no surface may
    use one where it means the other.
    """
    qs = school_queryset(scope, direct_only=True)
    if qs is None:  # pragma: no cover - schools app not ready
        return None
    return qs if base is None else qs.filter(id__in=base.values("id"))


def team_oversight_schools(scope: UserScope, base=None):
    """The schools this person may *watch* but not operate on.

    A supervisor's supervisees' portfolios, and nothing else — deliberately
    disjoint from `direct_portfolio_schools` so an oversight page can never be
    quietly re-pointed at a writable set, and so a count of one can never be
    presented as a count of the other. Non-supervisors get an empty queryset,
    which is the honest answer rather than a fall-through to their own work.
    """
    school_model = _get_school_model()
    if school_model is None:  # pragma: no cover - app not ready
        return None
    qs = base if base is not None else school_model.objects.all()
    qs = qs.filter(deleted_at__isnull=True)
    if not scope.team_school_ids:
        return qs.none()
    return qs.filter(_school_ids(scope.team_school_ids))


def may_plan_school(scope: UserScope, school) -> bool:
    """Whether this person may place operational work at `school`.

    The one predicate behind every planning surface. It reads the direct
    portfolio and nothing else: supervision, approval authority, team
    analytics, a shared district and an urgent alert all leave it False, which
    is the rule this module exists to hold.

    Country *scheduling* roles are the exception, and they are named rather
    than derived from `country_scope` — Impact Assessment does its own field
    work, the Programme Accountant schedules nothing, and one flag cannot tell
    those two apart.
    """
    if getattr(scope, "active_role", None) in COUNTRY_SCHEDULING_ROLES:
        return True
    if scope.country_scope or scope.can_view_summary_only:
        return False
    school_id = getattr(school, "id", school)
    return bool(scope.own_school_ids) and school_id in scope.own_school_ids


def may_schedule_school_visit(scope: UserScope, school=None) -> bool:
    """Whether this person may schedule a visit at `school`.

    The school-visit answer, read by the drawer, by the resolver behind it and
    by the activity service, so those three can no longer disagree about the
    same person and the same school (owner, 2026-09-21: "lift all the
    restrictions"). `may_plan_school` stays the answer for everything else a
    portfolio owner does — editing the school, the core package, the cluster
    programme — which is why this is a second predicate rather than a widening
    of the first.

    `school` is accepted and unused: the rule is deliberately the same at every
    school in the country, and a caller that has the row should not have to
    know that.
    """
    return getattr(scope, "active_role", None) in SCHOOL_VISIT_ROLES


def may_request_school_visit(scope: UserScope, school) -> bool:
    """Whether this person's visit must wait for the school owner's yes.

    The request path, which since 2026-09-21 is the Programme Accountant's
    alone: the Country Director and Impact Assessment were lifted out of it
    and now schedule directly (`may_schedule_school_visit`).
    """
    # Any school: where it has an owner the visit waits for their approval,
    # where it has none it is simply scheduled (owner, 2026-09-02).
    return getattr(scope, "active_role", None) in VISIT_REQUEST_ROLES


def schedules_visits_only(scope: UserScope) -> bool:
    """Whether school visits are the whole of this person's field programme.

    The cluster meeting, the group training and a core school's trainings stay
    with the CCEO or Programme Lead who holds them. Separated from
    `may_request_school_visit` on 2026-09-21: until then one set answered both
    "must this visit be approved?" and "may this role plan a cluster?", so
    lifting the approval off the Country Director and Impact Assessment would
    have handed them the cluster programme as a side effect.
    """
    return getattr(scope, "active_role", None) in VISIT_ONLY_ROLES


def assert_may_plan_school(principal, school) -> None:
    """Raise Forbidden unless `principal` may plan operational work at `school`."""
    from apps.core.exceptions import Forbidden

    if not may_plan_school(resolve_user_scope(principal), school):
        raise Forbidden(OVERSIGHT_ONLY_MESSAGE)


def scope_cache_fingerprint(scope: UserScope) -> str:
    """A short hash of everything that decides what this person may reach.

    Every cached portfolio snapshot must carry it. Keys built from
    ``user.id + active_role`` alone survive a change of portfolio, which is
    precisely the stale-access case §11 names: a school moves to another CCEO,
    a supervisor is reassigned, or a temporary coverage expires, and the old
    answer keeps being served under the same key until its TTL runs out.

    Self-invalidating rather than hook-driven. The inputs are recomputed from
    the database on every request (see `resolve_user_scope`), so the moment
    any of them changes the key changes and the stale entry is simply never
    read again — no signal has to fire, and no invalidation call site can be
    forgotten when a new surface starts caching.

    Direct and oversight scope are hashed as *separate* fields, not as a
    merged set, so a school moving from a supervisee's portfolio to the
    supervisor's own changes the fingerprint even though the union did not.
    """
    import hashlib
    import json

    inputs = {
        "role": scope.active_role,
        "country": scope.country_scope,
        "country_name": scope.country,
        "summary_only": scope.can_view_summary_only,
        "own": sorted(scope.own_school_ids),
        "team": sorted(scope.team_school_ids),
        "own_clusters": sorted(scope.own_cluster_ids),
        "supervised": sorted(scope.supervised_staff_ids),
        "coverage": sorted(scope.assignment_staff_ids),
        "regions": sorted(scope.region_ids),
        "partners": sorted(scope.partner_ids),
        # A partner owns no school: what it may reach is the schools
        # handed to it, which none of the fields above name. Without them
        # a school withdrawn from a partner stayed in its cached figures
        # until they lapsed.
        "held": sorted(scope.school_ids) if scope.partner_ids else [],
    }
    if scope.acting_assignment_id:
        # An acting leader reads the seat less what the appointment
        # withholds, so a snapshot built for them is never the substantive
        # leader's, nor the other way round. Absent in a person's own role,
        # which keeps every existing key as it was.
        inputs["acting"] = scope.acting_assignment_id
    payload = json.dumps(inputs, sort_keys=True).encode("utf-8")
    return hashlib.sha256(payload).hexdigest()[:16]


def owner_ids(principal) -> list[str]:
    """Both identifiers a person's work can be attributed to.

    `Activity.responsible_staff_id` holds a StaffProfile id when the row was
    written through `activities.services.create`, and a User id when it came
    from the seeder or an older path. Both exist in live data, so any check
    that compares against only one of them silently disowns most of a field
    worker's activities — which is exactly what `can_upload_evidence` and
    `can_view_record` did, refusing the CCEO access to ~94% of their own work.

    One helper, used everywhere, so the two id spaces stop being a per-module
    guess.
    """
    return [
        i
        for i in (
            getattr(principal, "user_id", None) or getattr(principal, "id", None),
            getattr(principal, "staff_profile_id", None),
        )
        if i
    ]


def scoped_school_queryset(scope: UserScope, base=None):
    """The school rows an *analytics* surface may aggregate over.

    One rule, used by every intelligence surface (SSA performance, impact
    analytics, leadership boards) so a role means the same thing everywhere:

      • country roles → the whole country;
      • summary-only (RVP) with geography → its assigned regions;
      • summary-only without geography → the whole deployment (it oversees
        everything; see `rvp_region_scoped`). Row *identity* is still withheld
        separately via `can_view_school_level_detail`.
      • everyone else → their assigned schools, else nothing.

    Note this is deliberately distinct from `school_queryset`, which governs
    the *operational* directory and returns nothing for CD/RVP by design.
    """
    school_model = _get_school_model()
    if school_model is None:
        return None
    qs = (
        base
        if base is not None
        else school_model.objects.filter(deleted_at__isnull=True)
    )
    if scope.country_scope:
        return qs.filter(school_country_q(scope))
    if scope.region_scope:
        # A Regional Programme Lead's intelligence covers the countries they
        # oversee (owner, 2026-09-12: SSA performance "by staff, district,
        # cluster, partner, country overall"); the pages' own region and
        # district filters narrow it. The same reach as their operational
        # reads, resolved once in `_regional_reach`.
        return (
            qs.filter(region_id__in=scope.region_ids) if scope.region_ids else qs.none()
        )
    if scope.can_view_summary_only:
        if scope.rvp_region_scoped:
            return qs.filter(region_id__in=scope.region_ids)
        return qs
    if scope.school_ids:
        return qs.filter(_school_ids(scope.school_ids))
    return qs.none()


def aggregate_school_filter(scope: UserScope) -> Q:
    """An ORM Q to apply to aggregate analytics. Summary-only roles see
    country-wide counts (their purpose) but never row-level detail."""
    if scope.country_scope:
        return school_country_q(scope)
    if scope.region_scope:
        # Without this branch a Regional Programme Lead fell through to "no
        # schools", and every aggregate on /analytics read zero for them.
        return (
            Q(region_id__in=scope.region_ids) if scope.region_ids else Q(id__in=_NONE)
        )
    if scope.can_view_summary_only:
        return Q()
    if scope.school_ids:
        return Q(id__in=scope.school_ids)
    return Q(id__in=_NONE)


# ── Lazy model accessors (apps may not be installed during the build) ────────
def _get_school_model():
    try:
        from apps.schools.models import School  # type: ignore

        return School
    except Exception:  # noqa: BLE001
        return None


def _get_cluster_model():
    try:
        from apps.clusters.models import Cluster  # type: ignore

        return Cluster
    except Exception:  # noqa: BLE001
        return None


def _get_partner_model():
    try:
        from apps.partners.models import Partner  # type: ignore

        return Partner
    except Exception:  # noqa: BLE001
        return None


__all__ = [
    "UserScope",
    "OVERSIGHT_ONLY_MESSAGE",
    "TEAM_READ_ONLY_MESSAGE",
    "resolve_user_scope",
    "forget_user_scope",
    "cluster_in_scope",
    "cluster_owner_ids",
    "cluster_queryset",
    "resolve_partner_ids",
    "school_queryset",
    "direct_portfolio_schools",
    "team_oversight_schools",
    "may_plan_school",
    "assert_may_plan_school",
    "may_schedule_school_visit",
    "may_request_school_visit",
    "schedules_visits_only",
    "SCHOOL_VISIT_ROLES",
    "VISIT_ONLY_ROLES",
    "VISIT_REQUEST_ROLES",
    "may_write_school",
    "assert_may_write_school",
    "scope_cache_fingerprint",
    "scoped_school_queryset",
    "aggregate_school_filter",
    "owner_ids",
]
