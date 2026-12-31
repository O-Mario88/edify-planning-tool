"""
GROUPS 4-7 — SSA/FY, Districts/Reports, Admin, Specialised Views
"""

from apps.core.clock import local_day
from apps.core.metrics import render_precomputed_metric_item

from apps.core.donut import build_gauge
from apps.core.activity_types import (
    CLUSTER_MEETING_TYPES,
    COMPLETED_WORK_STATUSES,
    NOT_IN_PLAN_ACTIVITY_STATUSES,
    PROGRAMME_EVENT_TYPES,
    SSA_TYPES,
    TRAINING_TYPES,
    VISIT_TYPES,
)
from apps.core.enums import ActivityType, SsaIntervention
import calendar
import re
from collections import defaultdict
from urllib.parse import urlencode

from django.contrib import messages
from django.http import HttpResponse, HttpResponseForbidden
from django.shortcuts import render, redirect, get_object_or_404
from django.urls import reverse
from django.views.decorators.http import require_POST
from apps.core.permissions import (
    require_export_permission,
    require_page_permission,
    get_scoped_object_or_404,
    RolePermissionService,
)
from apps.core.scoping import (
    direct_portfolio_schools,
    resolve_user_scope,
    school_queryset,
)
from django.db.models import Q, Avg, Count, Sum
from datetime import date, timedelta

from apps.ssa.models import SsaRecord
from apps.schools.lifecycle_service import active_schools
from apps.schools.models import School
from apps.activities.completion_columns import OFFICER_COMPLETED_STATUSES
from apps.activities.closure_services import IA_VERIFIED_STATUSES
from apps.activities.day_off import day_off_marks
from apps.activities.models import Activity
from apps.geography.models import District, Region
from apps.accounts.models import (
    CalendarBlock,
    Leave,
    StaffProfile,
    User,
)
from apps.projects.models import Project, ProjectSchoolAssignment
from apps.core_schools.models import CorePlan, CoreActivitySlot
from apps.audit.models import AuditLog
from apps.clusters.models import Cluster
from apps.core.fy import get_operational_fy, get_quarter_for_date, fy_options
from apps.core.public_holidays import holidays_between
from apps.targets.models import TargetScopeType, TargetSetting, TargetType
from apps.core.rbac import EdifyRole


# Calendar visibility is intentionally narrower than country-level reporting.
# A leadership calendar reveals future staff movements and absences, so it
# follows the operational reporting line rather than the broader analytics
# scope used elsewhere in the platform.
_CALENDAR_ROLE_AUDIENCES = {
    EdifyRole.COUNTRY_DIRECTOR.value: (
        EdifyRole.COUNTRY_PROGRAM_LEAD.value,
        EdifyRole.PROGRAM_ACCOUNTANT.value,
        EdifyRole.IMPACT_ASSESSMENT.value,
    ),
    EdifyRole.REGIONAL_VICE_PRESIDENT.value: (
        EdifyRole.COUNTRY_DIRECTOR.value,
        EdifyRole.HUMAN_RESOURCES.value,
    ),
}


def _calendar_staff_audience(user) -> tuple[list[str] | None, list[str] | None]:
    """Return activity-owner and leave staff ids visible in Calendar.

    The Calendar is PERSONAL: every role sees only the work they themselves
    planned (owner rule, 2026-08-20). Team and country views live on Team
    Oversight and the analytics surfaces, not here. Admin stays unrestricted
    (operational maintenance). Activity ownership is a legacy dual-id field,
    so the owner contributes both their StaffProfile id and User id.
    """

    if user.active_role == EdifyRole.ADMIN.value:
        return None, None

    own_staff_id = user.staff_profile_id
    activity_owner_ids = {value for value in (user.id, own_staff_id) if value}
    leave_staff_ids = {own_staff_id} if own_staff_id else set()
    return sorted(activity_owner_ids), sorted(leave_staff_ids)


def off_calendar_done(activities):
    """Completed work is never drawn (owner, 2026-10-14: "All completed
    activities should be off the calendar completely"); My Plan and Planning
    Oversight list it, in green. Both calendars — this page's and Leave's —
    ask here, so neither can draw it again alone."""
    return activities.exclude(status__in=OFFICER_COMPLETED_STATUSES)


def _calendar_event_family(activity_type: str) -> str:
    """Colour family for one activity type. Order matters: core before the
    visit/training groups (core_visit is canonically a visit), cluster before
    training (cluster_training is canonically a training)."""

    if activity_type in PROGRAMME_EVENT_TYPES:
        return "programme"
    if activity_type == ActivityType.PROJECT_ACTIVITY:
        return "project"
    if activity_type in _CALENDAR_CORE_TYPES:
        return "core"
    if activity_type in _CALENDAR_CLUSTER_TYPES:
        return "cluster"
    if activity_type in TRAINING_TYPES:
        return "training"
    if activity_type in VISIT_TYPES:
        return "visit"
    return "activity"


def _calendar_range_label(start: date, end: date) -> str:
    """Human date-range label: "12–14 August 2026", "30 July – 2 August 2026"."""

    if start == end:
        return f"{start.day} {calendar.month_name[start.month]} {start.year}"
    if (start.year, start.month) == (end.year, end.month):
        return f"{start.day}–{end.day} {calendar.month_name[start.month]} {start.year}"
    if start.year == end.year:
        return (
            f"{start.day} {calendar.month_name[start.month]} – "
            f"{end.day} {calendar.month_name[end.month]} {end.year}"
        )
    return (
        f"{start.day} {calendar.month_name[start.month]} {start.year} – "
        f"{end.day} {calendar.month_name[end.month]} {end.year}"
    )


def _calendar_staff_names(activities) -> dict[str, str]:
    """Display names for the month's responsible/monitoring staff, resolved in
    two batch queries (no per-activity lookups). The ownership fields are a
    legacy dual-id (StaffProfile id or User id), so both are indexed."""

    keys = set()
    for activity in activities:
        for key in (activity.responsible_staff_id, activity.monitored_by_staff_id):
            if key:
                keys.add(key)
    if not keys:
        return {}

    names: dict[str, str] = {}
    profiles = StaffProfile.objects.filter(
        Q(id__in=keys) | Q(user_id__in=keys)
    ).select_related("user")
    for profile in profiles:
        display = profile.user.name if profile.user_id else ""
        if not display:
            continue
        names.setdefault(profile.id, display)
        names.setdefault(profile.user_id, display)

    unresolved = keys - set(names)
    if unresolved:
        for user_id, user_name in User.objects.filter(id__in=unresolved).values_list(
            "id", "name"
        ):
            if user_name:
                names[user_id] = user_name
    return names


# GROUP 4 — SSA, FY & Planning
# ═══════════════════════════════════════════════════════════════════════════════


@require_page_permission("planning")
def fy_overview_view(request):
    """Fiscal year overview — planning status, readiness, and timeline."""
    fy = get_operational_fy()

    total_schools = active_schools().count()
    ssa_done = (
        SsaRecord.objects.filter(fy=fy, deleted_at__isnull=True)
        .values("school_id")
        .distinct()
        .count()
    )
    # Work that was called off is nobody's plan (owner, 2026-10-08: "the
    # cancelled activities should not remain counting"): counted here it
    # lowered the completion rate each time a visit was cancelled.
    total_activities = (
        Activity.objects.filter(deleted_at__isnull=True)
        .exclude(status__in=NOT_IN_PLAN_ACTIVITY_STATUSES)
        .count()
    )
    completed_activities = Activity.objects.filter(
        status__in=COMPLETED_WORK_STATUSES, deleted_at__isnull=True
    ).count()

    context = {
        "fy": fy,
        "total_schools": total_schools,
        "ssa_done": ssa_done,
        "ssa_pending": total_schools - ssa_done,
        "total_activities": total_activities,
        "completed_activities": completed_activities,
        "completion_rate": round(completed_activities / max(total_activities, 1) * 100),
    }
    return render(request, "pages/fy/index.html", context)


# Removed audiences kept for reference are no longer needed — the
# Calendar is personal now.
_CALENDAR_STATUS_FAMILIES: dict[str, tuple[str, ...]] = {
    "scheduled": (
        "not_planned",
        "planned",
        "scheduled",
        "assigned_to_partner",
        "partner_scheduled",
        "rescheduled",
        "deferred",
    ),
    "in_progress": (
        "in_progress",
        "completion_started",
        "evidence_uploaded",
        "evidence_accepted",
        "salesforce_id_required",
        "returned_by_pl",
        "returned",
        "returned_by_ia",
    ),
    # Completed work is never drawn (OFFICER_COMPLETED_STATUSES, owner
    # 2026-10-14), so there is no "Completed" family to filter to.
    "cancelled": ("cancelled", "rejected"),
}

#: Never drawn unless "Cancelled / rejected" is asked for: called off, or a
#: visit still waiting for its owner's approval.
_CALENDAR_HIDDEN_STATUSES = ("cancelled", "rejected", "awaiting_owner_approval")
#: The event-type rail's values (the page's x-data eventFilter).
_CALENDAR_EVENT_KINDS = frozenset({"all", "activity", "leave", "holiday", "event"})
#: The years a ?year= may name; any other opens the month that holds today.
_CALENDAR_YEARS = (2000, 2100)
_CALENDAR_WEEKDAY_LABELS = ("Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun")
#: Who adds a country-wide organization event (the CD owns the country
#: calendar; Admin and Impact Assessment keep their operational override).
_CALENDAR_EVENT_ROLES = frozenset(
    {
        EdifyRole.COUNTRY_DIRECTOR.value,
        EdifyRole.ADMIN.value,
        EdifyRole.IMPACT_ASSESSMENT.value,
    }
)

_CALENDAR_STATUS_OPTIONS = (
    ("scheduled", "Scheduled"),
    ("in_progress", "In progress"),
    ("cancelled", "Cancelled / rejected"),
)

# Presentation families for calendar colouring. This is a display grouping,
# not a metric (apps/core/activity_types.py stays the canonical vocabulary):
# core and cluster work are pulled out of the canonical visit/training groups
# so each programme family reads as one colour on the grid and legend.
_CALENDAR_CORE_TYPES = (
    ActivityType.CORE_VISIT,
    ActivityType.CORE_TRAINING,
    ActivityType.CORE_ASSESSMENT_VISIT,
)
_CALENDAR_CLUSTER_TYPES = CLUSTER_MEETING_TYPES + (
    ActivityType.CLUSTER_TRAINING,
    ActivityType.CLUSTER_TRAINING_SSA_COLLECTION,
)


@require_page_permission("calendar")
def calendar_view(request):
    """Role-scoped operations calendar for activities, leave, and holidays."""
    from apps.core.clock import ClockService

    user = request.user
    today = ClockService.today()
    try:
        month = int(request.GET.get("month", today.month))
        year = int(request.GET.get("year", today.year))
    except (TypeError, ValueError):
        month, year = today.month, today.year
    if not 1 <= month <= 12 or not _CALENDAR_YEARS[0] <= year <= _CALENDAR_YEARS[1]:
        month, year = today.month, today.year

    view_mode = "agenda" if request.GET.get("view") == "agenda" else "month"
    selected_type = request.GET.get("activity_type", "")
    if selected_type not in ActivityType.values:
        selected_type = ""
    selected_status = request.GET.get("status", "")
    if selected_status not in _CALENDAR_STATUS_FAMILIES:
        selected_status = ""
    selected_event_kind = request.GET.get("event_kind", "all")
    if selected_event_kind not in _CALENDAR_EVENT_KINDS:
        selected_event_kind = "all"

    month_start = date(year, month, 1)
    month_end = date(
        year + (1 if month == 12 else 0), 1 if month == 12 else month + 1, 1
    ) - timedelta(days=1)

    activities = (
        Activity.objects.filter(deleted_at__isnull=True)
        .filter(
            Q(scheduled_date__date__range=(month_start, month_end))
            | Q(
                scheduled_date__isnull=True,
                planned_date__range=(month_start, month_end),
            )
            # Multi-day work that started before this month but is still
            # running inside it: end_date reaches the window even though the
            # start day does not.
            | (
                Q(end_date__gte=month_start)
                & (
                    Q(scheduled_date__date__lte=month_end)
                    | Q(scheduled_date__isnull=True, planned_date__lte=month_end)
                )
            )
        )
        .select_related("school", "cluster", "event_district")
        .order_by("planned_date", "scheduled_date", "created_at")
    )
    if selected_status == "cancelled":
        # Cancelled/rejected work is hidden by default; asking for it by name
        # is the one way to see it.
        activities = activities.filter(
            status__in=_CALENDAR_STATUS_FAMILIES["cancelled"]
        )
    else:
        # A visit still waiting for its owner's approval is not on anyone's
        # calendar yet — it becomes scheduled the moment it is approved.
        activities = activities.exclude(status__in=_CALENDAR_HIDDEN_STATUSES)
        activities = off_calendar_done(activities)
        if selected_status:
            activities = activities.filter(
                status__in=_CALENDAR_STATUS_FAMILIES[selected_status]
            )
    if selected_type:
        activities = activities.filter(activity_type=selected_type)

    scope = resolve_user_scope(user)
    activity_owner_ids, leave_staff_ids = _calendar_staff_audience(user)
    project_scope = request.GET.get("project_scope", "")
    selected_project = request.GET.get("project", "")
    if project_scope == "special":
        projects_qs = Project.objects.filter(deleted_at__isnull=True)
        if not scope.country_scope:
            if user.active_role == "ProjectCoordinator" and user.staff_profile_id:
                projects_qs = projects_qs.filter(manager_staff_id=user.staff_profile_id)
            elif scope.school_ids:
                projects_qs = projects_qs.filter(
                    school_assignments__school_id__in=scope.school_ids
                ).distinct()
            else:
                projects_qs = projects_qs.none()
        project_ids = list(projects_qs.values_list("id", flat=True))
        if selected_project in project_ids:
            project_ids = [selected_project]
        activities = activities.filter(project_id__in=project_ids)
        # projects_qs above is already scoped to what this user may see -- the
        # coordinator's own projects, or the projects covering their schools --
        # so project membership IS the entitlement here. Layering the staff
        # ownership filter on top as well hid partner-delivered work from the
        # coordinator running the project, because a partner activity has no
        # responsible staff and is only reachable through monitored_by_staff_id.
        activity_owner_ids = None
    # Whose calendar this is (owner, 2026-10-07): the reader's own first, and
    # for a Programme Lead a tab for each of their CCEOs, for the Country
    # Director a tab for every team (apps.activities.calendar_people). A
    # `person` who is not on the reader's own strip opens nobody's calendar
    # but the reader's.
    from apps.activities import calendar_people

    people_teams: list = []
    shown_team = shown_person = None
    month_activities = None
    if activity_owner_ids is not None:
        # The one rule both calendars read: a partner's plan is their
        # organisation's work, a staff member's is their own and the partner
        # work they monitor (apps.activities.calendar_scope).
        from apps.activities.calendar_scope import personal_plan, plan_of

        people_teams = calendar_people.teams_for(user)
        shown_team, shown_person = calendar_people.find(
            people_teams, request.GET.get("person", "")
        )
        month_activities = activities
        if shown_person:
            activities = plan_of(activities, shown_person.ids)
            # Their approved leave, as on their own calendar. A request still
            # waiting is theirs alone and is skipped below.
            leave_staff_ids = [shown_person.key]
        else:
            activities = personal_plan(activities, user)

    # One evaluation for the event loop and the name batch; the queryset
    # itself stays in context (scoping tests inspect it as a queryset).
    activity_rows = list(activities)
    staff_names = _calendar_staff_names(activity_rows)
    # A partner's calendar names the team member who delivers each entry
    # (owner, 2026-10-08: "who is executing them from among the onboarded
    # partner team member"), and lists today's on top.
    from apps.core.scoping import resolve_partner_ids

    partner_calendar = bool(resolve_partner_ids(user)) and not shown_person
    # Who delivers is the Partner Admin's to change (owner, 2026-10-09).
    partner_leads_team = False
    if partner_calendar:
        from apps.partners.member_logins import leads_team
        from apps.partners.models import Partner as _TeamPartner

        partner_leads_team = any(
            leads_team(user, org)
            for org in _TeamPartner.objects.filter(id__in=resolve_partner_ids(user))
        )

    events_by_date: dict[date, list[dict]] = defaultdict(list)
    event_counts = {"activity": 0, "leave": 0, "holiday": 0, "event": 0}

    # end_date > planned/scheduled start means the one Activity spans several
    # days; it renders on every day of its range inside the month window but
    # counts once.
    spans: dict[str, tuple[date, date]] = {}
    for activity in activity_rows:
        start_date = (
            local_day(activity.scheduled_date)
            if activity.scheduled_date
            else activity.planned_date
        )
        if start_date:
            spans[activity.id] = (
                start_date,
                activity.end_date
                if activity.end_date and activity.end_date > start_date
                else start_date,
            )
    # Planned work on a public holiday or on its owner's leave day is drawn
    # in the holiday's own colour and listed above the month (owner,
    # 2026-10-05; apps.activities.day_off).
    day_off_by_activity = day_off_marks(activity_rows, spans=spans)
    day_off_rows: list[dict] = []
    # A planned activity the reader may move or cancel carries a tick box, so
    # it is rescheduled from the calendar itself (owner, 2026-10-05).
    from apps.activities.group_actions import tickable_ids

    # Only on the reader's own calendar. Somebody else's is read, never run
    # (owner, 2026-10-07: "only the owners can make changes from the calendar.
    # calendar oversights are strictly read only"): it carries no tick box,
    # whoever reads it and whatever part they have in that person's work.
    tickable = set() if shown_person else tickable_ids(activity_rows, user)

    # On somebody else's calendar an activity is a link only where its record
    # opens for the reader. A Programme Lead reads their team's work, but is
    # refused a visit to a school outside the team's portfolios
    # (RolePermissionService.can_view_record), and a link to a refusal is
    # worse than a plain entry. A school in the reader's scope is that rule's
    # own first answer, taken here without its queries for each record.
    unopened: set[str] = set()
    if shown_person and not scope.country_scope:
        schools_in_scope = set(scope.school_ids or ())
        unopened = {
            activity.id
            for activity in activity_rows
            if activity.school_id not in schools_in_scope
            and not RolePermissionService.can_view_record(user, activity)
        }
    elif partner_calendar:
        # A training the organisation facilitates is the officer's record: it
        # is on the partner's calendar, and a link only where it opens.
        unopened = {
            activity.id
            for activity in activity_rows
            if activity.delivery_type != "partner"
            and not RolePermissionService.can_view_record(user, activity)
        }
    partner_today_rows: list[dict] = []

    for activity in activity_rows:
        if activity.id not in spans:
            continue
        start_date, end_date = spans[activity.id]
        first_day = max(start_date, month_start)
        last_day = min(end_date, month_end)
        if first_day > last_day:
            continue

        if activity.school_id:
            place = activity.school.name
        elif activity.cluster_id:
            place = activity.cluster.name
        elif activity.activity_type == ActivityType.PROGRAMME_EVENT:
            # Programme events have no school/cluster: the venue or district
            # is the place.
            place = activity.venue or (
                activity.event_district.name
                if activity.event_district_id
                else "Programme event"
            )
        else:
            place = "Edify activity"

        title = activity.activity_name_snapshot or activity.get_activity_type_display()
        status_label = activity.status.replace("_", " ").title()
        responsible = staff_names.get(activity.responsible_staff_id or "", "") or (
            staff_names.get(activity.monitored_by_staff_id or "", "")
        )
        total_days = (end_date - start_date).days + 1
        range_label = _calendar_range_label(start_date, end_date)
        tooltip = " · ".join(
            part
            for part in (
                title,
                range_label if total_days > 1 else "",
                responsible,
                status_label,
            )
            if part
        )
        family = _calendar_event_family(activity.activity_type)
        href = "" if activity.id in unopened else f"/my-plan/{activity.id}"
        day_off = day_off_by_activity.get(activity.id)
        if day_off:
            tooltip = f"{tooltip} · {day_off.advice}"
            day_off_rows.append(
                {
                    "id": activity.id,
                    "href": href,
                    "date": day_off.days[0].day,
                    "title": title,
                    "place": place,
                    "why": day_off.why,
                }
            )

        who = (activity.delivery_contact_name or "").strip()
        if partner_calendar:
            tooltip = f"{tooltip} · {who or 'Nobody named yet'}"
            if start_date <= today <= end_date:
                from apps.partners import delivery_team, profile_lists

                stage, tone = profile_lists.stage_of(activity)
                partner_today_rows.append(
                    {
                        "id": activity.id,
                        "title": title,
                        "school_id": activity.school_id or "",
                        "place": place,
                        "who": who,
                        "status": stage,
                        "tone": tone,
                        "href": href,
                        "can_name": delivery_team.may_rename(activity)
                        and partner_leads_team,
                    }
                )

        event_counts["activity"] += 1
        current_date = first_day
        while current_date <= last_day:
            day_number = (current_date - start_date).days + 1
            if total_days == 1:
                meta = place
            elif current_date == start_date:
                meta = f"{place} · {range_label}"
            else:
                meta = f"{place} · Day {day_number} of {total_days}"
            if partner_calendar:
                # First, because a month cell has room for a few words and
                # the person is the part this calendar is read for.
                meta = f"{who or 'Nobody named yet'} · {meta}"
            if day_off:
                meta = f"Reschedule: {day_off.label.lower()} · {meta}"
            events_by_date[current_date].append(
                {
                    "kind": "activity",
                    "family": family,
                    "title": title,
                    "meta": meta,
                    "href": href,
                    "status": status_label,
                    "tooltip": tooltip,
                    "continued": current_date > start_date,
                    "day_off": bool(day_off),
                    "pick_id": activity.id if activity.id in tickable else "",
                }
            )
            current_date += timedelta(days=1)

    # Approved leave is visible to the viewer's operational scope. A pending
    # request is private to its requester, so it appears only on their own
    # calendar and never exposes a colleague's pending absence.
    leave_qs = Leave.objects.filter(
        status__in=["approved", "pending"],
        start_date__lte=month_end.isoformat(),
        end_date__gte=month_start.isoformat(),
    ).select_related("staff__user")
    if leave_staff_ids is not None:
        if leave_staff_ids:
            leave_qs = leave_qs.filter(staff_id__in=leave_staff_ids)
        else:
            leave_qs = leave_qs.none()

    for leave in leave_qs:
        is_own_pending = (
            leave.status == "pending" and leave.staff_id == user.staff_profile_id
        )
        if leave.status == "pending" and not is_own_pending:
            continue
        try:
            leave_start = date.fromisoformat(leave.start_date)
            leave_end = date.fromisoformat(leave.end_date)
        except (TypeError, ValueError):
            continue
        current_date = max(leave_start, month_start)
        final_date = min(leave_end, month_end)
        label = leave.type.replace("_", " ").title()
        staff_name = (
            "Your" if leave.staff_id == user.staff_profile_id else leave.staff.user.name
        )
        leave_meta = f"{label}{' · Awaiting approval' if is_own_pending else ''}"
        while current_date <= final_date:
            events_by_date[current_date].append(
                {
                    "kind": "leave",
                    "title": f"{staff_name} leave",
                    "meta": leave_meta,
                    "href": "/personal-time-off",
                    "status": leave.status.title(),
                    "tooltip": f"{staff_name} leave · {leave_meta} · "
                    f"{leave.status.title()}",
                }
            )
            event_counts["leave"] += 1
            current_date += timedelta(days=1)

    # One calendar for every page (apps.core.public_holidays): the national
    # public holidays worked out for this year, the days recorded under
    # Holidays & Blackouts, and the observances nobody is off for.
    holiday_keys: set[tuple[date, str]] = set()
    for holiday in holidays_between(month_start, month_end):
        key = (holiday.date, holiday.name.strip().casefold())
        if key in holiday_keys:
            continue
        holiday_keys.add(key)
        detail = "Public holiday" if holiday.is_public else "Observance"
        events_by_date[holiday.date].append(
            {
                "kind": "holiday",
                "title": holiday.label,
                "meta": detail,
                "href": "",
                "status": "Holiday",
                "tooltip": f"{holiday.label} · {detail}",
            }
        )
        event_counts["holiday"] += 1

    # Country Director-created organization events are a distinct calendar
    # category, not activities: they consume the date and therefore block new
    # visits/trainings through SchedulingPolicyService, but never inflate work
    # plan or target achievement counts.
    organization_events = CalendarBlock.objects.filter(
        is_active=True,
        block_type="ORG_EVENT",
        start_date__lte=month_end,
        end_date__gte=month_start,
    )
    viewer_country = (
        StaffProfile.objects.filter(user=user).values_list("country", flat=True).first()
    )
    if viewer_country and user.active_role != EdifyRole.ADMIN.value:
        organization_events = organization_events.filter(country=viewer_country)

    for block in organization_events.order_by("start_date", "title"):
        current_date = max(block.start_date, month_start)
        final_date = min(block.end_date, month_end)
        range_label = _calendar_range_label(block.start_date, block.end_date)
        while current_date <= final_date:
            events_by_date[current_date].append(
                {
                    "kind": "event",
                    "title": block.title,
                    "meta": block.description or "Planning blocked",
                    "href": "",
                    "status": "Planning blocked",
                    "tooltip": f"{block.title} · {range_label} · Planning blocked",
                    "continued": current_date > block.start_date,
                }
            )
            event_counts["event"] += 1
            current_date += timedelta(days=1)

    event_order = {"event": 0, "holiday": 1, "leave": 2, "activity": 3}
    for day_events in events_by_date.values():
        day_events.sort(key=lambda event: (event_order[event["kind"]], event["title"]))

    def kind_counts(day_events):
        """Small per-day projection shared by the mobile grid and agenda."""
        return {
            # Activities with a tick box: a day with several has one box for
            # the day as well.
            "pick": sum(bool(event.get("pick_id")) for event in day_events),
            "all": len(day_events),
            "activity": sum(event["kind"] == "activity" for event in day_events),
            "leave": sum(event["kind"] == "leave" for event in day_events),
            "holiday": sum(event["kind"] == "holiday" for event in day_events),
            "event": sum(event["kind"] == "event" for event in day_events),
        }

    calendar_weeks = []
    for week in calendar.Calendar(firstweekday=0).monthdatescalendar(year, month):
        calendar_weeks.append(
            [
                {
                    "date": day,
                    "events": events_by_date.get(day, []),
                    "kind_counts": kind_counts(events_by_date.get(day, [])),
                    "is_current_month": day.month == month,
                    "is_today": day == today,
                    "has_day_off": any(
                        event.get("day_off") for event in events_by_date.get(day, [])
                    ),
                }
                for day in week
            ]
        )

    # Agenda view: the same month, the same events, listed chronologically and
    # grouped by day. It is also the automatic mobile rendering of month view.
    agenda_days = [
        {
            "date": day,
            "events": events_by_date[day],
            "kind_counts": kind_counts(events_by_date[day]),
            "is_today": day == today,
        }
        for day in sorted(events_by_date)
        if month_start <= day <= month_end and events_by_date[day]
    ]

    prev_month = month - 1 if month > 1 else 12
    prev_year = year if month > 1 else year - 1
    next_month = month + 1 if month < 12 else 1
    next_year = year if month < 12 else year + 1

    # One serialised copy of the non-date query state, so every navigation
    # link preserves the filters (and the filters preserve the month).
    keep_params = {}
    if shown_person:
        keep_params["person"] = shown_person.key
    if project_scope:
        keep_params["project_scope"] = project_scope
    if selected_project:
        keep_params["project"] = selected_project
    if selected_type:
        keep_params["activity_type"] = selected_type
    if selected_status:
        keep_params["status"] = selected_status
    if selected_event_kind != "all":
        keep_params["event_kind"] = selected_event_kind
    view_params = dict(keep_params)
    if view_mode == "agenda":
        keep_params["view"] = "agenda"

    people_tabs, member_tabs = _calendar_people_tabs(
        user,
        people_teams,
        shown_team,
        shown_person,
        month_activities,
        {"year": year, "month": month, **keep_params},
    )

    context = {
        "activities": activities,
        # Today's work, on the month that holds today.
        **(
            {"partner_today": {"date": today, "rows": partner_today_rows}}
            if partner_calendar and month_start <= today <= month_end
            else {}
        ),
        "calendar_people_tabs": people_tabs,
        "calendar_member_tabs": member_tabs,
        "calendar_team_name": shown_team.name if shown_team else "",
        "calendar_person": shown_person,
        "calendar_weeks": calendar_weeks,
        "agenda_days": agenda_days,
        "view_mode": view_mode,
        "month": month,
        "year": year,
        "today": today,
        "month_name": calendar.month_name[month],
        "month_last_day": month_end,
        "weekday_labels": _CALENDAR_WEEKDAY_LABELS,
        "event_counts": event_counts,
        "event_total": sum(event_counts.values()),
        "day_off_rows": sorted(day_off_rows, key=lambda row: row["date"]),
        "pickable_total": len(tickable),
        "project_scope": project_scope,
        "selected_project": selected_project,
        "activity_type_choices": ActivityType.choices,
        "status_options": _CALENDAR_STATUS_OPTIONS,
        "selected_type": selected_type,
        "selected_status": selected_status,
        "selected_event_kind": selected_event_kind,
        # A country event is added from the reader's own calendar: on
        # somebody else's tab the form would read as an entry in theirs.
        "can_add_calendar_event": shown_person is None
        and user.active_role in _CALENDAR_EVENT_ROLES,
        "filters_active": bool(
            selected_type or selected_status or selected_event_kind != "all"
        ),
        "prev_month": prev_month,
        "prev_year": prev_year,
        "next_month": next_month,
        "next_year": next_year,
        "prev_qs": urlencode({"year": prev_year, "month": prev_month, **keep_params}),
        "next_qs": urlencode({"year": next_year, "month": next_month, **keep_params}),
        "today_qs": urlencode(
            {"year": today.year, "month": today.month, **keep_params}
        ),
        "month_view_qs": urlencode({"year": year, "month": month, **view_params}),
        "agenda_view_qs": urlencode(
            {"year": year, "month": month, **view_params, "view": "agenda"}
        ),
        "clear_qs": urlencode(
            {
                "year": year,
                "month": month,
                **{
                    key: value
                    for key, value in keep_params.items()
                    if key not in ("activity_type", "status", "event_kind")
                },
            }
        ),
    }
    return render(request, "pages/calendar/index.html", context)


def _calendar_people_tabs(
    user, teams, shown_team, shown_person, month_activities, params
) -> tuple[list[dict], list[dict]]:
    """The strips that choose whose calendar is open, each tab with the
    number of activities its calendar draws for the month and filters shown.

    The first strip is the reader's own calendar and then their people: a
    Programme Lead's CCEOs, or for the Country Director one tab for each
    Programme Lead's team. The second is the people of the team the Country
    Director opened, the Lead first. Both are empty for a reader who opens
    nobody's calendar but their own, and the page draws no strip.
    """
    from apps.activities import calendar_people
    from apps.core.scoping import owner_ids

    if not teams:
        return [], []
    own = "mine"
    holders = {own: frozenset(str(i) for i in owner_ids(user))}
    for team in teams:
        for person in team.people:
            holders[person.key] = person.ids
    counts = calendar_people.plan_counts(month_activities, holders)
    own_params = {key: value for key, value in params.items() if key != "person"}

    def person_tab(person) -> dict:
        return {
            "label": person.name,
            "count": counts[person.key],
            "qs": urlencode({**own_params, "person": person.key}),
            "is_active": person is shown_person,
        }

    people_tabs = [
        {
            "label": calendar_people.OWN_LABEL,
            "count": counts[own],
            "qs": urlencode(own_params),
            "is_active": shown_person is None,
        }
    ]
    member_tabs: list[dict] = []
    for team in teams:
        if not team.name:
            # A Programme Lead's own team: its people are the tabs.
            people_tabs.extend(person_tab(person) for person in team.people)
            continue
        people_tabs.append(
            {
                "label": team.name,
                "count": sum(counts[person.key] for person in team.people),
                # A team opens on its first person: the Lead.
                "qs": urlencode({**own_params, "person": team.people[0].key}),
                "is_active": team is shown_team,
            }
        )
        if team is shown_team:
            member_tabs = [person_tab(person) for person in team.people]
    return people_tabs, member_tabs


@require_page_permission("calendar")
@require_POST
def calendar_event_create_view(request):
    """Add a country-wide organization event that blocks field planning.

    CD owns the country calendar; Admin retains its normal operational
    override. This is intentionally separate from Activity creation because a
    blocking event is context for the work plan, not completed programme work.
    """
    if request.user.active_role not in _CALENDAR_EVENT_ROLES:
        return HttpResponseForbidden(
            "Only the Country Director can add calendar events."
        )

    title = (request.POST.get("title") or "").strip()
    description = (request.POST.get("description") or "").strip()
    start_raw = (request.POST.get("start_date") or "").strip()
    end_raw = (request.POST.get("end_date") or "").strip() or start_raw

    if not title or not start_raw:
        messages.error(request, "Event name and start date are required.")
        return redirect("frontend:calendar")
    if len(title) > 255:
        messages.error(request, "Event name must be 255 characters or fewer.")
        return redirect("frontend:calendar")
    if len(description) > 2000:
        messages.error(request, "Event details must be 2,000 characters or fewer.")
        return redirect("frontend:calendar")

    try:
        start_date = date.fromisoformat(start_raw)
        end_date = date.fromisoformat(end_raw)
    except ValueError:
        messages.error(request, "Enter valid event dates.")
        return redirect("frontend:calendar")
    if end_date < start_date:
        messages.error(request, "End date cannot be before the start date.")
        return redirect("frontend:calendar")

    country = (
        StaffProfile.objects.filter(user=request.user)
        .values_list("country", flat=True)
        .first()
        or "Uganda"
    )
    block, created = CalendarBlock.objects.get_or_create(
        title=title,
        block_type="ORG_EVENT",
        start_date=start_date,
        end_date=end_date,
        country=country,
        defaults={
            "description": description,
            "applies_to_all_roles": True,
            "created_by": request.user.id,
            "is_active": True,
        },
    )
    if created:
        from apps.audit.services import log as audit_log

        audit_log(
            action="calendar.organization_event_created",
            subject_kind="CalendarBlock",
            subject_id=block.id,
            actor_id=request.user.id,
            actor_role=request.user.active_role,
            payload={
                "title": title,
                "start_date": start_date.isoformat(),
                "end_date": end_date.isoformat(),
                "country": country,
            },
        )
        messages.success(
            request,
            f"'{title}' added. Visits and trainings are blocked on the event date(s).",
        )
    else:
        messages.info(request, "That calendar event already exists.")

    return redirect(
        f"{reverse('frontend:calendar')}?year={start_date.year}&month={start_date.month}"
    )


# Gated on its own key rather than borrowing "planning": the sidebar
# advertises Work Plan to CD/IA/HR too (2026-07-30 Calendar-reinstatement
# mandate), and a link a role can see must open.
@require_page_permission("work_plan")
def work_plan_view(request):
    """Unified Work Plan — activities, owners, status and plan-derived cost.

    The data logic lives in apps.frontend.views.work_plan_page (imported
    lazily: that module reuses _calendar_staff_audience from this one)."""
    from apps.frontend.views.work_plan_page import build_work_plan_context

    context = build_work_plan_context(request.user, request.GET)
    return render(request, "pages/work_plan/index.html", context)


# ═══════════════════════════════════════════════════════════════════════════════
# GROUP 5 — Districts, Reports & Analytics
# ═══════════════════════════════════════════════════════════════════════════════


@require_page_permission("planning")
def districts_list_view(request):
    """Districts list — geographic view."""
    search = request.GET.get("q", "").strip()
    fy = get_operational_fy()
    # One query for every district: two per district (a school count and an
    # SSA average) made this page 417 queries at 136 districts (2026-09-06).
    districts = (
        District.objects.select_related("region")
        .annotate(
            school_count=Count(
                "schools", filter=Q(schools__deleted_at__isnull=True), distinct=True
            ),
            avg_ssa=Avg(
                "schools__ssa_records__average_score",
                filter=Q(
                    schools__ssa_records__fy=fy,
                    schools__ssa_records__deleted_at__isnull=True,
                    schools__deleted_at__isnull=True,
                ),
            ),
        )
        .order_by("name")
    )
    if search:
        districts = districts.filter(name__icontains=search)

    district_data = [
        {
            "id": d.id,
            "name": d.name,
            "region": d.region.name if d.region else "—",
            "school_count": d.school_count,
            "avg_ssa": round(d.avg_ssa, 2) if d.avg_ssa else None,
        }
        for d in districts
    ]

    context = {
        "districts": district_data,
        "total": len(district_data),
        "search": search,
        "topbar_search": {
            "placeholder": "Search districts…",
            "value": search,
            "action": "/districts",
        },
    }
    from apps.core.permissions import RolePermissionService

    context["may_open_country_profile"] = RolePermissionService.can_view_page(
        request.user, "country_planning_oversight"
    )
    return render(request, "pages/districts/index.html", context)


@require_page_permission("planning")
def district_detail_view(request, district_id):
    """The District profile: the shared profile sections over the district's
    schools (apps.analytics.profile_intelligence; owner's brief, 2026-10-09)."""
    from apps.activities import profile_activities as profile_acts
    from apps.analytics import profile_intelligence
    from apps.frontend.views.profile_views import profile_context

    district = get_object_or_404(District, id=district_id)
    scope = profile_intelligence.district_scope(district)
    pi = profile_context(
        request,
        scope,
        f"/districts/{district.id}",
        # Planned and completed work with its actions (owner, 2026-09-28),
        # as far as the reader's scope reaches.
        activities=profile_acts.visible_to(
            profile_acts.for_district(district.id), request.user
        ),
        activities_param="district_acts",
        activities_caption=(
            "Visits, trainings and cluster sessions in this district that "
            "your role oversees."
        ),
        subject=district,
    )
    return render(
        request,
        "pages/profiles/profile.html",
        {
            "pi": pi,
            "district": district,
            "profile_title": scope.name,
            "profile_lead": district.region.name if district.region_id else "",
            "back_href": "/districts",
            "back_label": "Districts",
        },
    )


def _reports_pct_class(pct):
    """Colour a percentage the same way everywhere on this page — real
    thresholds, not a per-row hand-picked colour."""
    if pct is None:
        return "text-slate-400"
    if pct >= 70:
        return "text-emerald-600"
    if pct >= 50:
        return "edify-primary-text"
    return "text-rose-600"


def _reports_pct_colour(pct):
    """The same thresholds as `_reports_pct_class`, as a stroke value.

    An SVG stroke cannot take a Tailwind text class, and the two must not be
    allowed to drift into disagreeing about what 69% looks like.
    """
    if pct is None:
        return "var(--edify-text-subtle)"
    if pct >= 70:
        return "var(--edify-success)"
    if pct >= 50:
        return "var(--edify-accent)"
    return "var(--edify-danger)"


# Areas of work with a defensible activity_type mapping — every bucket below
# corresponds to activity_type values that actually exist on the Activity
# model (apps.core.enums.ActivityType), and (where one exists) a real
# apps.targets.models.TargetType so the "target" side of the page can be
# backed by real TargetSetting rows instead of invented numbers.
#: The report says "verified", so it counts approved work only.
_REPORTS_ACHIEVED_STATUSES = IA_VERIFIED_STATUSES

_REPORTS_AREA_DEFS = [
    {
        "key": "school_visits",
        "label": "School Visits",
        "types": VISIT_TYPES,
        "target_type": TargetType.SCHOOL_VISIT,
    },
    {
        "key": "trainings",
        "label": "Trainings Delivered",
        "types": TRAINING_TYPES,
        "target_type": TargetType.TRAINING,
    },
    {
        "key": "ssa_activities",
        "label": "SSA Activities",
        # The confirmed assessments themselves: most are filed without an
        # ssa_activity of their own.
        "counts": "assessments",
        "types": SSA_TYPES,
        "target_type": TargetType.SSA,
    },
    {
        "key": "cluster_meetings",
        "label": "Cluster Meetings",
        "types": CLUSTER_MEETING_TYPES,
        "target_type": None,
    },
    {
        "key": "partner_activities",
        "label": "Partner Activities",
        # Partners deliver visits and trainings, which the areas above hold
        # too, so this area stays out of the overall total.
        "counts": "partner",
        "types": (),
        "target_type": TargetType.PARTNER_SUPPORT,
    },
]

# Real FY quarter definitions (apps.core.fy: FY runs Oct 1 -> Sep 30).
_REPORTS_QUARTER_PERIODS = [
    ("q1", "Q1", "Q1 (Oct - Dec)", 1),
    ("q2", "Q2", "Q2 (Jan - Mar)", 2),
    ("q3", "Q3", "Q3 (Apr - Jun)", 3),
    ("q4", "Q4", "Q4 (Jul - Sep)", 4),
]


def _reports_target_totals(fy, target_types, scope) -> dict:
    """Each type's target for the year.

    A country's target may also be shared out by region, team or person, and
    every share is a row of its own. Adding all of them counts one target
    several times, so only the widest level that sets one is added up."""
    levels = [str(level) for level in TargetScopeType.values]
    found: dict[str, dict[str, float]] = {}
    rows = TargetSetting.objects.filter(
        fy=fy, target_type__in=target_types, is_active=True, target_value__isnull=False
    )
    country = getattr(scope, "country", "") or ""
    if getattr(scope, "country_scope", False) and country:
        rows = rows.exclude(
            Q(scope_type="country", scope_id__isnull=False)
            & ~Q(scope_id="")
            & ~Q(scope_id__iexact=country)
        )
    for kind, level, total in (
        rows.values("target_type", "scope_type")
        .annotate(s=Sum("target_value"))
        .values_list("target_type", "scope_type", "s")
    ):
        found.setdefault(kind, {})[level] = total
    return {
        kind: next(by[level] for level in levels if level in by)
        for kind, by in found.items()
    }


@require_page_permission("reports")
def reports_view(request):
    """Reports overview — all roles.

    Achieved-vs-target figures are built from real Activity records against
    real apps.targets.models.TargetSetting rows for the selected FY. Where no
    TargetSetting row exists for a given area, the target/percentage are left
    unset (None) and the template renders an honest "no target configured"
    state instead of a made-up percentage.
    """
    operational_fy = get_operational_fy()
    fy_choices = fy_options()
    requested_fy = request.GET.get("fy")
    fy = requested_fy if requested_fy in fy_choices else operational_fy

    from apps.core.scoping import (
        activity_country_q,
        resolve_user_scope,
        scoped_school_queryset,
    )

    # The report is the country's, not the deployment's.
    scope = resolve_user_scope(request.user)
    total_schools = scoped_school_queryset(scope, active_schools()).count()
    in_country = Activity.objects.filter(deleted_at__isnull=True).filter(
        activity_country_q(scope)
    )
    total_activities = in_country.count()
    completed = in_country.filter(status__in=COMPLETED_WORK_STATUSES).count()

    activities_fy = in_country.filter(fy=fy)
    today = date.today()
    current_quarter = get_quarter_for_date(today) if fy == operational_fy else None
    quarter_order = {q[1]: q[3] for q in _REPORTS_QUARTER_PERIODS}
    current_quarter_order = quarter_order.get(current_quarter)

    # ── Period definitions (chevron row + matrix columns), in chronological
    # order: current Month -> Q1 -> Q2 -> Mid Year (Q1+Q2) -> Q3 -> Q4 -> FY.
    quarter_periods_by_key = {
        key: {
            "key": key,
            "chevron_label": label,
            "kind_label": f"Quarter {order}",
            "filter": Q(quarter=quarter_code),
            "dimmed": current_quarter_order is not None
            and order > current_quarter_order,
        }
        for key, quarter_code, label, order in _REPORTS_QUARTER_PERIODS
    }
    periods = [
        {
            "key": "month",
            "chevron_label": today.strftime("%b %Y"),
            "kind_label": "Monthly",
            "filter": Q(month=today.month),
            "dimmed": fy != operational_fy,
        },
        quarter_periods_by_key["q1"],
        quarter_periods_by_key["q2"],
        {
            "key": "mid",
            "chevron_label": "Mid Year (Oct - Mar)",
            "kind_label": "Cumulative",
            "filter": Q(quarter__in=["Q1", "Q2"]),
            "dimmed": current_quarter_order is not None and current_quarter_order < 2,
        },
        quarter_periods_by_key["q3"],
        quarter_periods_by_key["q4"],
        {
            "key": "fy",
            "chevron_label": f"FY {fy}",
            "kind_label": "Full Year",
            "filter": Q(),
            "dimmed": False,
        },
    ]

    target_types = [
        area["target_type"] for area in _REPORTS_AREA_DEFS if area.get("target_type")
    ]
    target_totals = _reports_target_totals(fy, target_types, scope)

    aggregations = {}
    for i, area in enumerate(_REPORTS_AREA_DEFS):
        for j, p in enumerate(periods):
            counts = area.get("counts", "activities")
            if counts == "assessments":
                continue
            kind = (
                Q(delivery_type="partner")
                if counts == "partner"
                else Q(activity_type__in=area["types"])
            )
            aggregations[f"c_{i}_{j}"] = Count(
                "id",
                filter=kind
                & Q(status__in=_REPORTS_ACHIEVED_STATUSES)
                & p["filter"],
            )
    achieved_counts = activities_fy.aggregate(**aggregations)
    assessments = SsaRecord.objects.filter(
        fy=fy,
        deleted_at__isnull=True,
        verification_status="confirmed",
        school__in=scoped_school_queryset(scope, School.objects.all()),
    )
    assessed = assessments.aggregate(
        **{
            f"p_{j}": Count(
                "id",
                filter=(
                    Q(date_of_ssa__month=today.month)
                    if p["key"] == "month"
                    else p["filter"]
                ),
            )
            for j, p in enumerate(periods)
        }
    )
    for i, area in enumerate(_REPORTS_AREA_DEFS):
        if area.get("counts") == "assessments":
            for j in range(len(periods)):
                achieved_counts[f"c_{i}_{j}"] = assessed[f"p_{j}"]
    any_target = any(target_totals.values())

    matrix_rows = []
    # Running totals across all areas, per period — backs the chevron row and
    # the "Overall Progress" summary line.
    period_totals = {
        p["key"]: {"achieved": 0, "target": 0, "has_target": False} for p in periods
    }

    for i, area in enumerate(_REPORTS_AREA_DEFS):
        target_total = target_totals.get(area["target_type"])
        row = {"area": area["label"], "periods": []}
        for j, p in enumerate(periods):
            achieved = achieved_counts.get(f"c_{i}_{j}", 0) or 0
            pct = round(achieved / target_total * 100) if target_total else None
            row["periods"].append(
                {
                    "achieved": achieved,
                    "target": target_total,
                    "pct": pct,
                    "has_target": target_total is not None,
                    "pct_class": _reports_pct_class(pct),
                }
            )
            # Like is compared with like: an area without a target adds
            # nothing to a total that is a share of targets.
            if area.get("counts") == "partner" or (any_target and not target_total):
                continue
            period_totals[p["key"]]["achieved"] += achieved
            if target_total:
                period_totals[p["key"]]["target"] += target_total
                period_totals[p["key"]]["has_target"] = True
        matrix_rows.append(row)

    # ── Chevron summary row (Monthly / Q1 .. Q4 / Mid Year / FY) ────────────
    for p in periods:
        totals = period_totals[p["key"]]
        target = totals["target"] if totals["has_target"] else None
        pct = round(totals["achieved"] / target * 100) if target else None
        p.update(
            {
                "achieved": totals["achieved"],
                "target": target,
                "pct": pct,
                "has_target": target is not None,
                "pct_class": _reports_pct_class(pct),
                # A period with no target has nothing to be a percentage of,
                # so it gets no ring rather than an empty one.
                "gauge": (
                    build_gauge(pct, label="Achieved", color=_reports_pct_colour(pct))
                    if target is not None
                    else None
                ),
            }
        )

    # ── Core target cards (FY-to-date per area) ─────────────────────────────
    card_colors = [
        "edify-primary-text",
        "text-emerald-600",
        "text-teal-600",
        "edify-primary-text",
        "text-violet-600",
    ]
    core_cards = []
    for i, area in enumerate(_REPORTS_AREA_DEFS):
        fy_cell = matrix_rows[i]["periods"][-1]
        core_cards.append(
            {
                "label": area["label"],
                "achieved": fy_cell["achieved"],
                "target": fy_cell["target"],
                "has_target": fy_cell["has_target"],
                "pct": fy_cell["pct"],
                "color": card_colors[i % len(card_colors)],
            }
        )
    core_kpi_items = []
    from apps.core.metrics import PresentationKpi

    for card in core_cards:
        if card["has_target"]:
            display_value = f"{card['achieved']} / {card['target']:.0f}"
            helper = f"{card['pct']}% of FY{fy} target"
            tone = (
                "success"
                if card["pct"] >= 70
                else "warning"
                if card["pct"] >= 50
                else "danger"
            )
        else:
            display_value = str(card["achieved"])
            helper = f"No FY{fy} target configured"
            tone = "neutral"
        core_kpi_items.append(
            PresentationKpi(
                label=card["label"],
                value=display_value,
                display_value=display_value,
                helper=helper,
                tone=tone,
                icon="target",
            )
        )

    # ── Achievement vs target donut — only areas with a real FY target can
    # honestly be classified as on/at-risk/off-track. ─────────────────────
    donut_on_track = donut_at_risk = donut_off_track = 0
    for i, area in enumerate(_REPORTS_AREA_DEFS):
        fy_cell = matrix_rows[i]["periods"][-1]
        if not fy_cell["has_target"]:
            continue
        pct = fy_cell["pct"] or 0
        if pct >= 70:
            donut_on_track += 1
        elif pct >= 50:
            donut_at_risk += 1
        else:
            donut_off_track += 1
    donut_total = donut_on_track + donut_at_risk + donut_off_track

    # ── Priorities — one real card per area, driven by the same FY figures
    # as the matrix/cards above. Areas with no configured target say so
    # honestly instead of inventing an achievement narrative. ──────────────
    priorities = []
    for i, area in enumerate(_REPORTS_AREA_DEFS):
        fy_cell = matrix_rows[i]["periods"][-1]
        if not fy_cell["has_target"]:
            priorities.append(
                {
                    "title": area["label"],
                    "desc": f"No FY{fy} target configured — set a target to track achievement.",
                    "status": "No Target",
                    "status_class": "bg-slate-100 text-slate-500 border-slate-200",
                }
            )
            continue
        pct = fy_cell["pct"] or 0
        if pct >= 70:
            status, status_class = (
                "On Track",
                "bg-emerald-50 text-emerald-700 border-emerald-300",
            )
        elif pct >= 50:
            status, status_class = (
                "At Risk",
                "bg-amber-50 text-amber-700 border-amber-300",
            )
        else:
            status, status_class = (
                "Off Track",
                "bg-rose-50 text-rose-700 border-rose-300",
            )
        priorities.append(
            {
                "title": area["label"],
                "desc": f"{pct}% achieved against the FY{fy} target ({fy_cell['achieved']} / {fy_cell['target']:.0f}).",
                "status": status,
                "status_class": status_class,
            }
        )

    context = {
        "fy": fy,
        "fy_choices": fy_choices,
        "total_schools": total_schools,
        "total_activities": total_activities,
        "completed": completed,
        "completion_rate": round(completed / max(total_activities, 1) * 100)
        if total_activities > 0
        else 0,
        "periods": periods,
        # The trend chart reads the periods as plain rows (2026-09-05).
        "reports_trend_payload": [
            {
                "label": p["chevron_label"],
                "pct": p["pct"] if p.get("has_target") else None,
            }
            for p in periods
        ],
        "core_cards": core_cards,
        "core_kpi_items": core_kpi_items,
        "matrix_rows": matrix_rows,
        "donut_total": donut_total,
        "donut_on_track": donut_on_track,
        "donut_at_risk": donut_at_risk,
        "donut_off_track": donut_off_track,
        "priorities": priorities,
    }
    from apps.frontend.views.analytics_render import render_analytics_section

    return render_analytics_section(
        request,
        "partials/analytics/panels/reports.html",
        context,
        section_key="reports",
        panel_title="Programme Output Reports",
        frame={
            "question": (
                "Are verified results accumulating fast enough to meet the "
                "approved reporting targets?"
            ),
            "evidence": "Verified delivery against approved FY targets",
            "freshness": "Selected financial year",
            "confidence": "Official reporting basis",
        },
    )


@require_page_permission("coverage")
def coverage_view(request):
    """Coverage overview — CD/IA.

    Reach is a fiscal-year question: a school visited two years ago has not
    been reached this year. The page therefore honours ``?fy=`` (defaulting
    to the operational year) and breaks reach down by district, which is the
    unit a Country Director actually redeploys people across.
    """
    fy_choices = fy_options()
    requested_fy = (request.GET.get("fy") or "").strip()
    fy = requested_fy if requested_fy in fy_choices else get_operational_fy()

    from apps.core.activity_types import VISIT_TYPES
    from apps.core.scoping import (
        cluster_queryset,
        resolve_user_scope,
        scoped_school_queryset,
    )

    scope = resolve_user_scope(request.user)
    # The CD's country, not the deployment.
    schools = scoped_school_queryset(scope, active_schools())
    total_schools = schools.count()
    visited_ids = set(
        Activity.objects.filter(
            # Every visit kind the platform counts as a visit, from the one
            # shared vocabulary. Three hand-picked types left core, SSA
            # collection and in-school support visits out of "reached"
            # (Programme Lead alignment, 2026-09-13).
            activity_type__in=VISIT_TYPES,
            status__in=COMPLETED_WORK_STATUSES,
            deleted_at__isnull=True,
            fy=fy,
            school_id__in=schools.values("id"),
        )
        .values_list("school_id", flat=True)
        .distinct()
    )
    visited = len(visited_ids)

    # School.cluster_id is the canonical cluster membership source. Build the
    # counts in one aggregate query instead of reading the legacy assignment
    # projection, which could diverge after an interrupted update.
    # The reader's clusters, by the same rule every cluster picker uses: the
    # table listed every cluster in the deployment beside school counts that
    # were already scoped, so a Country Director read other countries'
    # clusters as holding no schools.
    scoped_clusters = cluster_queryset(scope, base=Cluster.objects.all())
    if scoped_clusters is not None and scope.rvp_region_scoped:
        # The picker rule reads every cluster for a summary role; this table
        # sits beside a region-bounded school count, so it takes the region.
        scoped_clusters = scoped_clusters.filter(
            district__region_id__in=scope.region_ids
        )
    clusters = list(
        (scoped_clusters if scoped_clusters is not None else Cluster.objects.none())
        .select_related("district")
        .order_by("name")
    )
    school_counts = {
        row["cluster_id"]: row["count"]
        for row in schools.exclude(cluster_id__isnull=True)
        .exclude(cluster_id="")
        .values("cluster_id")
        .annotate(count=Count("id"))
    }
    for cluster in clusters:
        cluster.school_count = school_counts.get(cluster.id, 0)

    districts: dict = {}
    for school_id, district_name in schools.values_list("id", "district__name"):
        bucket = districts.setdefault(
            district_name or "No district",
            {"name": district_name or "No district", "total": 0, "visited": 0},
        )
        bucket["total"] += 1
        if school_id in visited_ids:
            bucket["visited"] += 1
    district_rows = []
    for bucket in districts.values():
        bucket["unvisited"] = bucket["total"] - bucket["visited"]
        bucket["pct"] = round(bucket["visited"] / max(bucket["total"], 1) * 100)
        district_rows.append(bucket)
    district_rows.sort(key=lambda row: (row["pct"], -row["total"], row["name"]))

    context = {
        "fy": fy,
        "fy_options": fy_choices,
        "total_schools": total_schools,
        "visited": visited,
        "unvisited": total_schools - visited,
        "coverage_pct": round(visited / max(total_schools, 1) * 100),
        "clusters": clusters,
        "districts": district_rows,
    }
    return render(request, "pages/coverage/index.html", context)


# ═══════════════════════════════════════════════════════════════════════════════
# GROUP 6 — Admin, Settings, Messages, Search
# ═══════════════════════════════════════════════════════════════════════════════


@require_page_permission("admin_dashboard")
def admin_panel_view(request):
    """Admin panel home."""
    from apps.system_health.services import missing_cost_lines_count

    user_count = User.objects.filter(deleted_at__isnull=True).count()
    active_users = User.objects.filter(status="active", deleted_at__isnull=True).count()
    pending_invites = User.objects.filter(
        status="pending_invited", deleted_at__isnull=True
    ).count()
    suspended_users = User.objects.filter(
        status="suspended", deleted_at__isnull=True
    ).count()

    # Same real signals surfaced on /system-health — reused here so the two
    # pages never disagree about what's actually broken.
    unmatched_staff_schools = School.objects.filter(
        account_owner_status="unmatched"
    ).count()
    missing_cost_lines = missing_cost_lines_count()

    context = {
        "user_count": user_count,
        "active_users": active_users,
        "pending_invites": pending_invites,
        "suspended_users": suspended_users,
        "unmatched_staff_schools": unmatched_staff_schools,
        "missing_cost_lines": missing_cost_lines,
    }
    return render(request, "pages/admin/index.html", context)


@require_page_permission("users")
def admin_users_view(request):
    """User and partner organisation management."""
    from django.contrib import messages
    from apps.geography.models import District
    from apps.core.navigation import get_user_role_slug
    from apps.core.rbac import EdifyRole

    from apps.partners.services import may_manage_partner_users

    can_manage_partners = request.user.is_superuser or get_user_role_slug(
        request.user
    ) in {"ADMIN", "CD"}

    if request.method == "POST":
        action = request.POST.get("action")
        if action in {
            "create_partner",
            "delete_partner",
            "activate_partner",
            "deactivate_partner",
            "purge_partner",
        }:
            from apps.core.exceptions import (
                BadRequest,
                ConflictError,
                Forbidden,
                NotFoundError,
            )
            from apps.partners.services import (
                delete_partner,
                onboard,
                purge_partner,
                set_partner_status,
            )

            if not can_manage_partners:
                messages.error(
                    request,
                    "Only an Admin or Country Director can manage partner organisations.",
                )
                return redirect("frontend:admin_users")

            try:
                if action == "create_partner":
                    payload = {
                        "name": request.POST.get("partner_name", "").strip(),
                        "regionName": request.POST.get("region_name", "").strip(),
                        "ssaIntervention": request.POST.get(
                            "ssa_intervention", ""
                        ).strip(),
                        "contactPerson": request.POST.get("contact_person", "").strip(),
                        "email": request.POST.get("partner_email", "").strip(),
                        "phone": request.POST.get("partner_phone", "").strip(),
                        "notes": request.POST.get("partner_notes", "").strip(),
                        "expertiseAreas": request.POST.get("partner_expertise", ""),
                    }
                    created = onboard(payload, request.user)
                    messages.success(
                        request,
                        f"Partner organisation '{created['name']}' added. "
                        "Activate it when it is ready to receive work.",
                    )
                elif action in {"activate_partner", "deactivate_partner"}:
                    # The routine lifecycle action (owner, 2026-09-07): the
                    # same button reads Activate on an organisation that has
                    # just been added and Deactivate once it is live.
                    updated = set_partner_status(
                        (request.POST.get("partner_id") or "").strip(),
                        action == "activate_partner",
                        request.user,
                    )
                    messages.success(
                        request,
                        f"Partner organisation '{updated['name']}' "
                        f"{'activated' if updated['activeStatus'] else 'deactivated'}.",
                    )
                elif action == "purge_partner":
                    # Permanent, Admin only, and refused when there is history
                    # to lose — see purge_partner().
                    purged = purge_partner(
                        (request.POST.get("partner_id") or "").strip(),
                        request.user,
                    )
                    messages.success(
                        request,
                        f"Partner organisation '{purged['name']}' deleted permanently.",
                    )
                else:
                    deleted = delete_partner(
                        (request.POST.get("partner_id") or "").strip(),
                        request.user,
                    )
                    messages.success(
                        request,
                        f"Partner organisation '{deleted['name']}' removed. "
                        "Historical assignments were retained.",
                    )
            except (BadRequest, ConflictError, Forbidden, NotFoundError) as exc:
                messages.error(request, str(getattr(exc, "detail", exc)))
            return redirect("frontend:admin_users")

        if action == "create":
            # Delegate to the canonical service instead of re-implementing it.
            # This branch was a hand-rolled copy of `admin_users.services.create`
            # that had drifted in three ways: it never wrote the
            # `admin.user_created` audit row the API sibling writes, so an
            # account provisioned from this page had no recorded origin; it
            # REQUIRED a provisioner-chosen plaintext password, making the
            # service's tokenised invitation path unreachable from the only
            # surface anyone actually uses; and it had no supervisor field, so
            # everyone created here started with no reporting line.
            from apps.admin_users.services import create as create_user_service
            from apps.core.exceptions import BadRequest, ConflictError, Forbidden

            payload = {
                "email": request.POST.get("email", "").lower().strip(),
                "name": request.POST.get("name", "").strip(),
                "phone": request.POST.get("phone", "").strip(),
                "role": request.POST.get("role"),
                "additionalRoles": request.POST.getlist("additional_roles"),
                "primaryDistrictId": request.POST.get("primary_district") or None,
                "additionalDistrictIds": [
                    d for d in request.POST.getlist("additional_districts") if d
                ],
                "supervisorStaffId": (
                    request.POST.get("supervisor_staff_id") or ""
                ).strip(),
                "managedStaffIds": request.POST.getlist("managed_staff_ids"),
                "country": (request.POST.get("country") or "").strip() or None,
                "department": (request.POST.get("department") or "").strip() or None,
            }
            # An empty password means "send an invitation" — the safer default,
            # and the one the service already supported.
            password = request.POST.get("password", "").strip()
            if password:
                payload["password"] = password

            if not payload["email"] or not payload["name"] or not payload["role"]:
                messages.error(request, "Name, email, and primary role are required.")
                return redirect("frontend:admin_users")

            try:
                create_user_service(payload, request.user)
            except (BadRequest, ConflictError, Forbidden) as exc:
                messages.error(request, str(getattr(exc, "detail", exc)))
                return redirect("frontend:admin_users")

            messages.success(
                request,
                f"User '{payload['name']}' created. "
                + (
                    "A temporary password notification was sent."
                    if password
                    else "An invitation to set their own password was sent."
                ),
            )
            return redirect("frontend:admin_users")

    search = request.GET.get("q", "").strip()
    selected_role = request.GET.get("role", "").strip()
    selected_status = request.GET.get("status", "").strip()

    from django.db.models import OuterRef, Subquery
    from django.db.models.functions import Coalesce

    from apps.partners.models import Partner as _Partner

    users = (
        User.objects.filter(deleted_at__isnull=True)
        .order_by("name")
        # A partner login carries a person's name; its row says whose it is.
        .annotate(
            # The organisation's own login, or a team member's (2026-10-09).
            partner_org_name=Coalesce(
                Subquery(
                    _Partner.objects.filter(user_id=OuterRef("pk")).values("name")[:1]
                ),
                Subquery(
                    _Partner.objects.filter(members__user_id=OuterRef("pk")).values(
                        "name"
                    )[:1]
                ),
            )
        )
    )
    # Country roles administer their country. Admin and superusers see the
    # deployment; everyone else was seeing every user in every country here
    # while /staff and HR Today scoped them correctly.
    viewer_is_admin = (
        request.user.is_superuser
        or getattr(request.user, "active_role", None) == EdifyRole.ADMIN.value
    )
    if not viewer_is_admin:
        from apps.hr.reach import people_reach, scope_users

        users = scope_users(users, people_reach(request.user))
    if search:
        users = users.filter(
            Q(name__icontains=search)
            | Q(email__icontains=search)
            | Q(active_role__icontains=search)
        )
    if selected_role:
        users = users.filter(
            Q(active_role=selected_role) | Q(roles__contains=[selected_role])
        )
    if selected_status == "active":
        users = users.filter(is_active=True, status="active")
    elif selected_status == "inactive":
        users = users.filter(Q(is_active=False) | Q(status="inactive"))

    districts = District.objects.all().order_by("name")
    # The form must not promise a role the service refuses: Admin grants are
    # rejected by admin_users.services for anyone but an Admin.
    roles = [r.value for r in EdifyRole if viewer_is_admin or r is not EdifyRole.ADMIN]
    partners = []
    partner_regions = []
    partner_interventions = []
    if can_manage_partners:
        from apps.core.enums import SsaIntervention
        from apps.partners.models import Partner

        from django.db.models import Count, F

        # `history_count` is what the Delete confirmation reads to say, before
        # the press, that an organisation with assignments cannot be deleted —
        # the service refuses anyway, but a button that opens a dialog only to
        # refuse is worse than one that says so up front.
        # Every organisation, including the ones that were removed: the
        # directory's Status column says active, inactive or deleted (owner,
        # 2026-09-07), so a tombstone is a row that says so, not a row that
        # vanished. `all_objects` is the manager that still sees them.
        partners = list(
            Partner.all_objects.select_related("user")
            .annotate(history_count=Count("school_assignments", distinct=True))
            # Live organisations first, then the deleted ones: Postgres sorts
            # NULL last on ascending, which put the tombstones at the top.
            .order_by(F("deleted_at").asc(nulls_first=True), "-active_status", "name")
        )
        from apps.partners.services import partner_login

        for partner in partners:
            # The account its people sign in with, which the row's Actions
            # menu opens to be configured like a member of staff's (owner,
            # 2026-10-08); None when nothing is linked, or what was linked
            # has been deleted.
            partner.login = partner_login(partner)
            # Presentation state only. Do not assign to the model's workflow
            # `status` name: the production-readiness scanner correctly treats
            # direct workflow-state writes in views as unsafe.
            partner.presentation_status = (
                "deleted"
                if partner.deleted_at
                else "active"
                if partner.active_status
                else "inactive"
            )
        partner_regions = Region.objects.order_by("name")
        partner_interventions = SsaIntervention.choices

    # Supervisor candidates for the create form. Only the roles that actually
    # supervise someone under the reporting-line rules in
    # `accounts.supervisor_service` (PL supervises CCEO, CD supervises PL).
    from apps.accounts.models import StaffProfile as _SP

    supervisor_options = [
        {
            "id": sp.id,
            "name": sp.user.name,
            "role": sp.user.active_role,
        }
        for sp in _SP.objects.filter(
            deleted_at__isnull=True,
            user__deleted_at__isnull=True,
            user__active_role__in=[
                "Program Lead",
                "CountryDirector",
                "RegionalVicePresident",
            ],
        )
        .select_related("user")
        .order_by("user__name")
    ]
    can_configure_management_team = get_user_role_slug(request.user) == "ADMIN"
    management_candidates = []
    if can_configure_management_team:
        excluded_management_roles = {
            EdifyRole.ADMIN.value,
            EdifyRole.PARTNER_ADMIN.value,
            EdifyRole.PARTNER_FIELD_OFFICER.value,
        }
        management_candidates = [
            {
                "id": sp.id,
                "name": sp.user.name,
                "email": sp.user.email,
                "role": sp.user.active_role,
                "country": sp.country,
            }
            for sp in _SP.objects.filter(
                deleted_at__isnull=True,
                user__deleted_at__isnull=True,
                country="Uganda",
            )
            .exclude(user__active_role__in=excluded_management_roles)
            .select_related("user")
            .order_by("user__name")
        ]

    context = {
        "users": users,
        "total": users.count(),
        "search": search,
        "selected_role": selected_role,
        "selected_status": selected_status,
        "districts": districts,
        "available_roles": roles,
        "supervisor_options": supervisor_options,
        "can_configure_management_team": can_configure_management_team,
        "management_candidates": management_candidates,
        "can_manage_partners": can_manage_partners,
        "can_manage_partner_users": can_manage_partners
        and may_manage_partner_users(request.user),
        # Permanent deletion is the Admin's alone (owner, 2026-09-07); a
        # Country Director deactivates.
        "can_purge_partners": request.user.is_superuser
        or get_user_role_slug(request.user) == "ADMIN",
        "partners": partners,
        "active_partner_count": sum(
            1 for p in partners if p.presentation_status == "active"
        ),
        "partner_regions": partner_regions,
        "partner_interventions": partner_interventions,
        "topbar_search": {
            "placeholder": "Search users by name, email, or role…",
            "name": "q",
            "value": search,
            "action": reverse("frontend:admin_users"),
            # Bound to the filter form, so a role or status change submits the
            # live search with it rather than dropping it.
            "attach_to": "admin-users-filters",
            "autosubmit": True,
        },
    }
    # Add User opens in the platform's drawer, the size of every other one
    # (owner, 2026-10-09), with the same options the page computed.
    if request.GET.get("drawer") == "add":
        return render(request, "partials/admin/add_user_drawer.html", context)
    return render(request, "pages/admin/users.html", context)


@require_page_permission("users")
def admin_user_detail_view(request, user_id):
    """User detail/edit/actions."""
    from django.contrib import messages

    member = get_object_or_404(User, id=user_id, deleted_at__isnull=True)

    # The list was scoped, the record was not: any holder of the Users page
    # could open, deactivate, lock or reset the password of any account in any
    # country by typing its URL — an Admin's included (HR audit, 2026-09-12).
    # A record outside the viewer's reach does not exist for them, and no one
    # but an Admin changes an Admin's account.
    viewer_is_admin = (
        request.user.is_superuser
        or getattr(request.user, "active_role", None) == "Admin"
    )
    # A partner's login is configured here like a member of staff's (owner,
    # 2026-10-08: "make sure admin can configure partner account, reset
    # password just like the staff"). It has no People record, so the staff
    # parts of the page do not apply to it and reach by country cannot find
    # it: whoever sets up partner logins reaches it.
    from apps.partners.services import (
        is_partner_login,
        login_organisation,
        may_manage_partner_users,
    )

    partner_login = is_partner_login(member)
    if not viewer_is_admin:
        from django.http import Http404

        from apps.hr.reach import user_in_reach

        if (
            member.id != request.user.id
            and not user_in_reach(request.user, member)
            and not (partner_login and may_manage_partner_users(request.user))
        ):
            raise Http404("User not found.")

    if request.method == "POST":
        action = request.POST.get("action")
        if not viewer_is_admin and action in {
            "activate",
            "deactivate",
            "delete",
            "invite",
            "reset_password",
            "unlock",
            "lock",
        }:
            from apps.admin_users.services import assert_may_administer
            from apps.core.exceptions import BadRequest as _BadRequest

            try:
                assert_may_administer(member, request.user)
            except _BadRequest as exc:
                messages.error(request, str(getattr(exc, "detail", exc)))
                return redirect("frontend:admin_user_detail", user_id=user_id)

        if action == "edit":
            email = request.POST.get("email", "").lower().strip()
            name = request.POST.get("name", "").strip()
            phone = request.POST.get("phone", "").strip()
            primary_role = request.POST.get("role")
            additional = request.POST.getlist("additional_roles")
            primary_district = request.POST.get("primary_district")
            additional_districts = request.POST.getlist("additional_districts")

            # Delegate identity/role mutation to the canonical service — it
            # holds the Admin-only guards against granting the Admin role or
            # touching another Admin's account, and self-role-change denial,
            # which a second hand-rolled copy here would silently diverge
            # from (that divergence is exactly how this hole was found).
            from apps.admin_users.services import update_user
            from apps.core.exceptions import BadRequest, ConflictError

            try:
                update_user(
                    member.id,
                    {
                        "email": email,
                        "name": name,
                        "phone": phone,
                        "role": primary_role,
                        "additionalRoles": additional,
                    },
                    request.user,
                )
            except (BadRequest, ConflictError) as exc:
                messages.error(request, str(exc.detail))
                return redirect("frontend:admin_user_detail", user_id=user_id)
            member.refresh_from_db()

            # A partner's login is not a member of staff: saving it must not
            # give it a People record or a district, which is what puts a
            # person on the staff pages.
            if not is_partner_login(member):
                from apps.accounts.models import (
                    StaffGeographyAssignment,
                    StaffProfile,
                )

                sp, _ = StaffProfile.objects.get_or_create(user=member)
                sp.primary_district_id = primary_district or None
                if primary_role:
                    sp.title = primary_role
                sp.save()

                # Sync assignments
                selected_districts = []
                if primary_district:
                    selected_districts.append(primary_district)
                for ad in additional_districts:
                    if ad:
                        selected_districts.append(ad)
                selected_districts = list(dict.fromkeys(selected_districts))

                StaffGeographyAssignment.objects.filter(staff=sp).delete()
                for d_id in selected_districts:
                    StaffGeographyAssignment.objects.create(staff=sp, district_id=d_id)

            messages.success(request, f"User '{member.name}' updated successfully.")

        elif action == "activate":
            from apps.admin_users.services import reactivate

            reactivate(member.id, request.user)
            member.refresh_from_db()
            messages.success(request, f"User '{member.name}' activated.")

        elif action == "deactivate":
            # Delegates to the canonical service, which also revokes live
            # refresh tokens (SEC-03 — a disabled user's refresh tokens must
            # not be able to mint new access tokens even during the window
            # before their current access token naturally expires) and
            # writes the audit event.
            from apps.admin_users.services import disable

            disable(member.id, request.user)
            member.refresh_from_db()
            messages.warning(request, f"User '{member.name}' deactivated.")

        elif action == "delete":
            from apps.admin_users.services import delete_user
            from apps.core.exceptions import BadRequest

            try:
                delete_user(member.id, request.user)
            except BadRequest as exc:
                messages.error(request, str(exc.detail))
                return redirect("frontend:admin_user_detail", user_id=user_id)
            messages.warning(
                request,
                f"User '{member.name}' deleted. Their access has been revoked; "
                "history and audit logs are retained.",
            )
            return redirect("frontend:admin_users")

        elif action == "invite":
            # Ensure email is valid and not a placeholder before sending invite
            if "pending" in member.email and "@edify.org" in member.email:
                messages.error(
                    request,
                    "Please update the placeholder email to a valid email address before sending the invitation.",
                )
                return redirect("frontend:admin_user_detail", user_id=user_id)

            from apps.admin_users.services import resend_invite

            resend_invite(member.id, request.user)
            messages.success(
                request, f"Invitation successfully sent to {member.email}."
            )

        elif action == "reset_password":
            from django.utils.html import format_html

            from apps.admin_users.services import set_temporary_password
            from apps.core.exceptions import BadRequest

            # The row's Reset password drawer saves in place (owner,
            # 2026-11-06: "too slow not saving", "no response"). It posted a
            # whole page and waited for the Users page to load again with
            # nothing on screen saying so, and one reset was sent about twelve
            # times in fifteen seconds. A refused password is said in the
            # drawer, where the Admin is looking, not at the top of a page.
            in_drawer = request.headers.get("HX-Request") == "true"

            def refused(reason: str):
                if in_drawer:
                    return HttpResponse(
                        format_html(
                            '<p role="alert" class="edify-note" data-tone="danger">{}</p>',
                            reason,
                        )
                    )
                messages.error(request, reason)
                return redirect("frontend:admin_user_detail", user_id=user_id)

            new_password = request.POST.get("new_password", "").strip()
            if not new_password:
                return refused("Password cannot be empty.")

            try:
                set_temporary_password(member.id, new_password, request.user)
            except BadRequest as exc:
                return refused(str(exc.detail if hasattr(exc, "detail") else exc))
            said = (
                f"Password reset for {member.name}. They will be required to "
                "change it on next login."
            )
            if in_drawer:
                from apps.core.htmx_saved import saved_in_place

                return saved_in_place(message=said)
            messages.success(request, said)

        elif action == "unlock":
            from apps.accounts.lockout_service import AuthenticationLockoutService

            AuthenticationLockoutService.admin_unlock(member.id, actor=request.user)
            messages.success(request, f"Account for '{member.name}' has been unlocked.")

        elif action == "lock":
            from apps.accounts.lockout_service import AuthenticationLockoutService

            reason = request.POST.get("reason", "").strip()
            AuthenticationLockoutService.admin_lock(
                member.id, actor=request.user, reason=reason
            )
            messages.success(request, f"Account for '{member.name}' has been locked.")

        elif action in {"configure_program_lead_team", "configure_managed_people"}:
            from apps.accounts.models import StaffProfile
            from apps.accounts.supervisor_service import configure_managed_people
            from apps.core.exceptions import BadRequest, Forbidden, NotFoundError

            staff_profile = StaffProfile.objects.filter(user=member).first()
            if not staff_profile:
                messages.error(
                    request,
                    "Save this user's profile before assigning managed people.",
                )
                return redirect("frontend:admin_user_detail", user_id=user_id)
            try:
                selected_staff_ids = request.POST.getlist("managed_staff_ids")
                if action == "configure_program_lead_team":
                    selected_staff_ids = request.POST.getlist("cceo_ids")
                result = configure_managed_people(
                    staff_profile.id,
                    selected_staff_ids,
                    request.user,
                )
            except (BadRequest, Forbidden, NotFoundError) as exc:
                messages.error(request, str(getattr(exc, "detail", exc)))
            else:
                messages.success(
                    request,
                    f"{result['managerName']}'s managed people were updated: "
                    f"{result['assignedCount']} staff member(s) assigned.",
                )

        # Pressed from a row of the Users page: back to the list.
        if request.POST.get("next") == "users":
            return redirect("frontend:admin_users")
        return redirect("frontend:admin_user_detail", user_id=user_id)

    if request.GET.get("drawer") == "password":
        return render(
            request,
            "partials/admin/reset_password_drawer.html",
            {
                "member": member,
                "partner_organisation": login_organisation(member)
                if partner_login
                else None,
            },
        )

    # Get available roles & districts
    from apps.core.rbac import EdifyRole
    from apps.geography.models import District
    from apps.accounts.models import StaffGeographyAssignment, StaffProfile

    roles = [r.value for r in EdifyRole]
    if partner_login:
        # The two roles a partner's people sign in with. A staff role is not
        # offered here: it would open the staff pages to an outside account.
        from apps.partners.services import partner_login_roles

        roles = [r for r in roles if r in partner_login_roles()]
    districts = District.objects.all().order_by("name")

    sp = StaffProfile.objects.filter(user=member).first()
    primary_district_id = sp.primary_district_id if sp else None
    assigned_districts = (
        list(
            StaffGeographyAssignment.objects.filter(staff=sp).values_list(
                "district_id", flat=True
            )
        )
        if sp
        else []
    )

    from django.utils import timezone

    is_locked = bool(
        member.lockout_escalated
        or (member.locked_until and member.locked_until > timezone.now())
    )

    from apps.core.navigation import get_user_role_slug

    can_configure_management_team = get_user_role_slug(request.user) == "ADMIN"
    management_team = None
    if can_configure_management_team and sp and not partner_login:
        from apps.accounts.supervisor_service import managed_people_team

        management_team = managed_people_team(sp)

    context = {
        "member": member,
        "partner_login": partner_login,
        # The organisation it signs in for; None for a partner account that
        # has not been linked to one yet (the page says so).
        "partner_org": login_organisation(member),
        "available_roles": roles,
        "districts": districts,
        "primary_district_id": primary_district_id,
        "assigned_districts": assigned_districts,
        "is_locked": is_locked,
        # The users page is shared with CD/HR, but deletion is Admin-only
        # (the service enforces it; this only controls the button).
        "can_delete_users": get_user_role_slug(request.user) == "ADMIN",
        "can_configure_management_team": can_configure_management_team,
        "management_team": management_team,
    }
    return render(request, "pages/admin/user_detail.html", context)


@require_page_permission("audit_log")
def audit_log_view(request):
    """Audit trail."""
    logs = AuditLog.objects.all().order_by("-created_at")[:100]
    context = {"logs": logs}
    return render(request, "pages/admin/audit_log.html", context)


@require_page_permission("settings")
def settings_view(request):
    """General settings."""
    from django.conf import settings as django_settings

    from apps.accounts.mfa_service import enrolment_state

    context = {
        "user": request.user,
        # Stated on the page rather than left as folklore: people notice being
        # signed out and should be able to find out why without asking.
        "session_idle_minutes": django_settings.SESSION_COOKIE_AGE // 60,
        **enrolment_state(request.user),
    }
    return render(request, "pages/settings/index.html", context)


#: The roles whose staff directory spans countries, so their search does too
#: (Go's internal/fieldpages reads the same set from rules.json).
EVERY_COUNTRY_SEARCH_ROLES = frozenset(
    {
        EdifyRole.ADMIN.value,
        EdifyRole.HUMAN_RESOURCES.value,
        EdifyRole.REGIONAL_VICE_PRESIDENT.value,
    }
)


def _searches_every_country(user) -> bool:
    role = getattr(user, "active_role", None)
    return bool(getattr(user, "is_superuser", False)) or role in (
        EVERY_COUNTRY_SEARCH_ROLES
    )


@require_page_permission("search")
def search_view(request):
    """Global search — open to every authenticated role (the topbar renders
    the search box everywhere), with each section scope-constrained:

      • Schools: same direct portfolio the school directory applies —
        a CCEO/PL only ever matches their own portfolio, never national rows.
      • Staff: rows deep-link to /staff/<id>, which only the staff-directory
        roles (HR/PL/CD/RVP/Admin) may open — other roles get no staff section
        instead of a national staff listing.
      • Activities: reuses the canonical scope-constrained list
        (apps.activities.services.list_activities).
    """
    from apps.activities.services import list_activities

    q = request.GET.get("q", "").strip()
    results = {"schools": [], "staff": [], "activities": []}
    if q:
        scope = resolve_user_scope(request.user)
        # Direct portfolio: these rows deep-link to the operational school
        # profile, so search must not reach past what the directory shows.
        results["schools"] = list(
            direct_portfolio_schools(scope).filter(
                name__icontains=q, deleted_at__isnull=True
            )[:10]
        )
        if RolePermissionService.can_view_page(request.user, "staff_directory"):
            staff = User.objects.filter(name__icontains=q, deleted_at__isnull=True)
            # A Country Director searching "Okello" must not be handed the
            # Kenya office. Only the roles whose directory spans countries
            # (Admin, HR, RVP) search across them.
            if not _searches_every_country(request.user):
                from apps.documents.services import country_of

                country = country_of(request.user)
                staff = (
                    staff.filter(staff_profile__country=country)
                    if country
                    else staff.none()
                )
            results["staff"] = list(staff[:10])
        results["activities"] = list(
            list_activities({}, request.user)
            .filter(Q(school__name__icontains=q) | Q(cluster__name__icontains=q))
            .select_related("school", "cluster")[:10]
        )

    context = {
        "q": q,
        "results": results,
        "has_results": any(results.values()),
        # This page used to render its own search box beside the top bar's,
        # both posting q to /search. The top bar is now the only control, so it
        # has to carry the active query — otherwise submitting from a results
        # page would search from an empty field.
        "topbar_search": {
            "placeholder": "Search schools, staff, activities…",
            "label": "Search schools, staff and activities",
            "name": "q",
            "value": q,
            "action": "/search",
        },
    }
    return render(request, "pages/search/index.html", context)


@require_page_permission("personal_time_off")
def leave_requests_view(request):
    """Redirect legacy leave requests view to new personal-time-off view."""
    from django.shortcuts import redirect

    return redirect("/personal-time-off/")


@require_page_permission("schools")
def map_view(request):
    """Geographic map — plots every IN-SCOPE school with real coordinates
    (verified SchoolGeoPoint overrides first, then upload lat/lng).

    This is a monitoring surface, not a selector: nothing on it writes, and
    every pin opens a read view. It therefore keeps the *read* scope, so a
    supervisor still sees where their team works — which is the point of a
    map. The directory, the pickers and search are narrower on purpose; this
    docstring used to claim parity with the directory and no longer does.
    Schools without coordinates are counted honestly and routed to location
    cleanup."""
    scope = resolve_user_scope(request.user)
    schools = list(
        school_queryset(scope)
        .filter(deleted_at__isnull=True)
        .select_related("district", "sub_county")
        .values(
            "id", "name", "latitude", "longitude", "district__name", "sub_county__name"
        )
    )
    try:
        from apps.routes.models import SchoolGeoPoint

        overrides = {
            g.school_id: (g.latitude, g.longitude) for g in SchoolGeoPoint.objects.all()
        }
    except Exception:  # noqa: BLE001
        overrides = {}

    points = []
    for s in schools:
        lat, lng = overrides.get(s["id"], (s["latitude"], s["longitude"]))
        if lat is not None and lng is not None:
            points.append(
                {
                    "name": s["name"],
                    "lat": lat,
                    "lng": lng,
                    "district": s["district__name"] or "",
                    "sub_county": s["sub_county__name"] or "",
                }
            )
    context = {
        # Passed as the object, not a pre-dumped string: the template renders
        # it through `json_script`, which escapes the characters that would
        # otherwise let an operator-supplied school name close the <script>
        # block it sits in.
        "points_payload": points,
        "with_coords": len(points),
        "without_coords": len(schools) - len(points),
        "total": len(schools),
    }
    return render(request, "pages/map/index.html", context)


# ═══════════════════════════════════════════════════════════════════════════════
# GROUP 7 — Specialised & Legacy
# ═══════════════════════════════════════════════════════════════════════════════


@require_page_permission("planning")
def core_school_detail_view(request, plan_id):
    """Core school detail."""
    from apps.core_schools.core_planning_services import package_marks

    plan = get_object_or_404(CorePlan, id=plan_id)
    kind_order = {"assessment": 0, "visit": 1, "training": 2}
    slots = sorted(
        CoreActivitySlot.objects.filter(core_plan=plan),
        key=lambda slot: (kind_order.get(slot.activity_type, 3), slot.sequence_number),
    )
    # Each slot named as every Core surface names it (A1, V1..V4, T1..T4) and
    # coloured by state — completed green, planned blue (owner, 2026-09-27).
    for slot, mark in zip(slots, package_marks(slots)):
        slot.mark = mark
    context = {"plan": plan, "slots": slots}
    return render(request, "pages/core_schools/detail.html", context)


def _can_configure_project_priorities(user):
    """Use the canonical RBAC permission for every Project creation surface."""
    from apps.core.permissions import has_permission
    from apps.core.rbac import Permission

    return has_permission(user, Permission.PROJECT_CONFIGURE_PRIORITIES.value)


def _projects_context(request):
    """Build the Projects dashboard context for both default and filtered views.

    The default view (``/projects``) and the filtered view
    (``/projects/filter``) render the same template/partial; the distinction
    lives in the URL dispatcher. Filters come through as GET params and are
    sanitized by ``get_dashboard._resolve_filters``.
    """
    from apps.projects.dashboard_service import get_dashboard

    context = get_dashboard(request.user, request.GET.get("project"), request.GET)
    context["can_create_projects"] = _can_configure_project_priorities(request.user)
    # One project a tab (owner, 2026-10-02: "all projects should be organized
    # in tabs not below each project table"). The cards used to sit one under
    # another, each opening its schools beneath it; the open tab's card is the
    # one drawn, already open, and the first project opens when none is asked
    # for. Every other filter on the page rides along in the tab's link.
    portfolio = context.get("portfolio") or []
    project_ids = [str(row["id"]) for row in portfolio]
    open_project = (request.GET.get("tab") or "").strip()
    if open_project not in project_ids:
        open_project = project_ids[0] if project_ids else ""
    kept = request.GET.copy()
    for key in ("tab", "portfolio_page"):
        kept.pop(key, None)
    context["open_project"] = open_project
    context["open_portfolio"] = [
        row for row in portfolio if str(row["id"]) == open_project
    ]
    context["project_tab_query"] = f"{kept.urlencode()}&" if kept else ""
    context["can_export"] = RolePermissionService.can_export(request.user, request.path)
    return context


@require_page_permission("projects")
def projects_list_view(request):
    """Special Projects command center — the default (unfiltered) view.

    No filter params are expected here; FY defaults to the operational year
    inside the service. HTMX swaps target the ``#project-list`` partial so a
    filter change does not reload the whole page.
    """
    context = _projects_context(request)
    if request.headers.get("HX-Target") == "project-list":
        return render(request, "partials/projects/portfolio_list.html", context)
    return render(request, "pages/projects/index.html", context)


@require_page_permission("projects")
def project_create_drawer_view(request):
    if not _can_configure_project_priorities(request.user):
        return HttpResponseForbidden(
            "Only a Special Project Coordinator, Impact Assessment, the Country "
            "Director, or Admin may create Projects."
        )
    from apps.activity_catalogue.services import effective_items
    from apps.projects.models import (
        PROJECT_INTERVENTION_CHOICES,
        ProjectCategory,
        ProjectSchoolFocus,
    )

    return render(
        request,
        "partials/projects/create_project_drawer.html",
        {
            "categories": ProjectCategory.choices,
            "school_focuses": ProjectSchoolFocus.choices,
            "interventions": PROJECT_INTERVENTION_CHOICES,
            "catalogue_items": effective_items()
            .filter(project_delivery_allowed=True)
            .order_by("display_name"),
            **_project_partner_choices(None),
        },
    )


@require_POST
@require_page_permission("projects")
def project_create_action_view(request):
    if not _can_configure_project_priorities(request.user):
        return HttpResponseForbidden(
            "Only a Special Project Coordinator, Impact Assessment, the Country "
            "Director, or Admin may create Projects."
        )
    from apps.projects.services import create_project

    payload = request.POST.dict()
    payload["targetInterventions"] = request.POST.getlist("targetInterventions")
    payload["catalogueItemIds"] = request.POST.getlist("catalogueItemIds")
    payload["partnerIds"] = request.POST.getlist("partnerIds")
    try:
        project = create_project(payload, request.user)
        response = HttpResponse(
            f'<script>window.location.href="/projects/{project["id"]}";</script>'
        )
        response["HX-Trigger"] = "close-drawer"
        return response
    except Exception as exc:
        from apps.core.htmx_errors import error_fragment

        return error_fragment(exc, status=400)


def _project_partner_choices(project) -> dict:
    """The partners a project drawer offers, and the ones it already has.

    Partners who may take new work, plus any the project already lists (a
    held partner stays visible so unticking it is a choice, not a surprise).
    """
    from apps.partners.models import Partner
    from apps.partners.services import assignable_partners

    chosen = set()
    if project is not None:
        chosen = set(project.partner_assignments.values_list("partner_id", flat=True))
    offered = list(assignable_partners()) + list(
        Partner.objects.filter(id__in=chosen, deleted_at__isnull=True).exclude(
            id__in=assignable_partners().values("id")
        )
    )
    return {
        "partner_choices": sorted(offered, key=lambda p: p.name.casefold()),
        "selected_partner_ids": chosen,
    }


def _project_for_editing(request, project_id):
    """The project this caller may edit; raises if they may not."""
    from apps.core.exceptions import NotFoundError
    from apps.projects.models import Project
    from apps.projects.services import _assert_project_owner

    project = Project.objects.filter(id=project_id, deleted_at__isnull=True).first()
    if not project:
        raise NotFoundError("Project not found.")
    _assert_project_owner(project, request.user)
    return project


@require_page_permission("projects")
def project_edit_drawer_view(request, project_id):
    """Edit the Project's own description.

    A project could be created and decided upon but never corrected: a typo in
    the name, a budget ceiling agreed afterwards, a measurement window that
    moved (owner, 2026-09-16). Its own coordinator edits it; a peer's cohort
    is refused by the service, not by this view.
    """
    from apps.core.exceptions import Forbidden, NotFoundError
    from apps.core.htmx_errors import error_fragment, error_message, refusal_drawer
    from apps.projects.models import (
        PROJECT_INTERVENTION_CHOICES,
        ProjectCategory,
        ProjectSchoolFocus,
    )
    from apps.projects.services import update_project

    try:
        project = _project_for_editing(request, project_id)
    except (Forbidden, NotFoundError) as exc:
        return refusal_drawer(request, error_message(exc), title="Project", status=403)

    if request.method == "POST":
        payload = request.POST.dict()
        payload["targetInterventions"] = request.POST.getlist("targetInterventions")
        payload.pop("partnerIds", None)
        if request.POST.get("partnerIdsSent"):
            payload["partnerIds"] = request.POST.getlist("partnerIds")
        try:
            update_project(project.id, payload, request.user)
        except Exception as exc:  # noqa: BLE001 — surfaced in the drawer
            return error_fragment(exc, status=400)
        response = HttpResponse(
            f'<script>window.location.href="/projects/{project.id}";</script>'
        )
        response["HX-Trigger"] = "close-drawer"
        return response

    return render(
        request,
        "partials/projects/edit_project_drawer.html",
        {
            "project": project,
            "categories": ProjectCategory.choices,
            "school_focuses": ProjectSchoolFocus.choices,
            "interventions": PROJECT_INTERVENTION_CHOICES,
            "selected_interventions": set(project.target_intervention_list()),
            **_project_partner_choices(project),
        },
    )


@require_POST
@require_page_permission("projects")
def project_delete_action_view(request, project_id):
    """Withdraw a project that never became work.

    Redirects to the fixed Projects list rather than anywhere derived from the
    request: the project it came from no longer exists.
    """
    from django.contrib import messages
    from django.utils.html import escape

    from apps.projects.services import delete_project

    is_htmx = request.headers.get("HX-Request") == "true"
    try:
        result = delete_project(
            project_id, request.user, reason=request.POST.get("reason", "")
        )
    except Exception as exc:  # noqa: BLE001 — the reason belongs on the page
        if is_htmx:
            # Into the panel beside the control, where the person is looking.
            return HttpResponse(
                f'<div class="edify-note" data-tone="danger" role="alert">'
                f'<p class="edify-note__body">{escape(str(exc))}</p></div>',
                status=400,
            )
        messages.error(request, str(exc))
        return redirect("frontend:project_detail", project_id=project_id)

    released = result["schoolsReleased"]
    messages.success(
        request,
        f"Deleted '{result['name']}'."
        + (
            f" {released} school{'s' if released != 1 else ''} released back to "
            "their portfolio."
            if released
            else ""
        ),
    )
    if is_htmx:
        response = HttpResponse(status=200)
        response["HX-Redirect"] = "/projects"
        return response
    return redirect("/projects")


@require_page_permission("projects")
def projects_filtered_view(request):
    """Filtered Projects view — a distinct URL from the default list.

    Reaching ``/projects/filter`` with no filter params is a user error (a
    bare filtered URL means "clear the filters"), so it redirects back to the
    default view rather than silently behaving identically to it.
    """
    from apps.projects.dashboard_service import _resolve_filters

    filters = _resolve_filters(request.GET)
    if not (filters["type"] or filters["status"]):
        # FY alone is not "a filter" — it always has a value. Redirect so the
        # address bar reflects the real (default) state, not a no-op filter URL.
        return redirect("frontend:projects_list")

    context = _projects_context(request)
    if request.headers.get("HX-Target") == "project-list":
        return render(request, "partials/projects/portfolio_list.html", context)
    return render(request, "pages/projects/index.html", context)


@require_page_permission("projects")
def projects_filters_drawer_view(request):
    """Render the advanced-filters drawer for the Projects page.

    Options are sourced from the dashboard service so the drawer's choices
    stay in sync with what the page actually filters on.
    """
    context = _projects_context(request)
    return render(request, "partials/projects/filters_drawer.html", context)


@require_page_permission("projects")
@require_export_permission
def special_projects_analytics_view(request):
    """Special Project Impact Intelligence — verified SSA movement, partner
    performance, classification and recommendations, all computed live."""

    from django.http import HttpResponse

    from apps.projects.impact_service import get_analytics

    query = {
        key: request.GET.get(key)
        for key in (
            "fy",
            "region",
            "district",
            "project",
            "partner",
            "intervention",
            "impact_status",
            "q",
        )
        if request.GET.get(key)
    }
    export_kind = request.GET.get("export")
    context = get_analytics(
        request.user,
        query,
        include_regional_map=export_kind not in {"csv", "snapshot"},
    )
    context["can_export"] = RolePermissionService.can_export(
        request.user, "special_projects"
    )
    context["is_htmx"] = request.headers.get("HX-Request") == "true"

    if export_kind in {"csv", "snapshot"}:
        response = HttpResponse(content_type="text/csv")
        filename = (
            "special-project-impact-snapshot.csv"
            if export_kind == "snapshot"
            else "special-project-impact-matrix.csv"
        )
        response["Content-Disposition"] = f'attachment; filename="{filename}"'
        from apps.core.excel import safe_csv_writer

        writer = safe_csv_writer(response)
        if export_kind == "snapshot":
            writer.writerow(
                ["Special Project Impact Snapshot", f"FY {context['selected']['fy']}"]
            )
            writer.writerow([])
            writer.writerow(["Metric", "Value", "Definition"])
            for item in context["kpis"]:
                writer.writerow([item["label"], item["value"], item["helper"]])
            writer.writerow([])
            writer.writerow(
                [
                    "Data provenance",
                    "IA-confirmed annual SSA and project-stamped verified activity workflow",
                ]
            )
        else:
            writer.writerow(
                [
                    "Project",
                    "Associated Interventions",
                    "Schools Assigned",
                    "Schools Supported",
                    "Verified Delivery Rate",
                    "Measurable Schools",
                    "Initial SSA Score",
                    "Latest Average",
                    "Annual SSA Delta",
                    "Impact Classification",
                    "Recommendation",
                    "Budget Used",
                    "Cost per Improved School",
                ]
            )
            for row in context["matrix"]:
                writer.writerow(
                    [
                        row["name"],
                        row["interventions"],
                        row["schools_assigned"],
                        row["schools_supported"],
                        f"{row['delivery_rate']}%",
                        row["measurable_schools"],
                        row["baseline_avg"] if row["baseline_avg"] is not None else "",
                        row["latest_avg"] if row["latest_avg"] is not None else "",
                        row["delta"] if row["delta"] is not None else "",
                        row["classification"],
                        row["recommendation"],
                        row["budget"],
                        row["cost_per_improved"],
                    ]
                )
        return response

    if context["is_htmx"]:
        return render(request, "partials/projects/analytics_workspace.html", context)
    # One persistent search: the top bar, bound to this workspace.
    context["topbar_search"] = {
        "placeholder": "Search projects, partners, schools…",
        "input_id": "topbar-search-input",
        "value": request.GET.get("q", ""),
        "hx_get": "/projects/analytics",
        "hx_target": "#spa-workspace",
        "hx_trigger": "keyup changed delay:350ms, search",
        "hx_include": "#spa-filters",
    }
    return render(request, "pages/projects/analytics.html", context)


@require_page_permission("projects")
@require_export_permission
def special_projects_planning_view(request):
    """Special Projects Planning — coordinator-scoped project schools with
    readiness + schedule / assign-to-partner (project-stamped) actions."""

    from django.http import HttpResponse

    from apps.projects.planning_service import get_planning

    query = {
        key: request.GET.get(key)
        for key in (
            "fy",
            "quarter",
            "region",
            "district",
            "staff",
            "project",
            "project_type",
            "partner_type",
            "activity_type",
            "tab",
            "q",
            "selected",
            "page",
            "per_page",
        )
        if request.GET.get(key)
    }
    context = get_planning(request.user, query)
    context["can_export"] = RolePermissionService.can_export(
        request.user, "special_projects"
    )
    context["is_htmx"] = request.headers.get("HX-Request") == "true"

    if request.GET.get("export") == "csv":
        response = HttpResponse(content_type="text/csv")
        response["Content-Disposition"] = (
            'attachment; filename="special-project-planning.csv"'
        )
        from apps.core.excel import safe_csv_writer

        writer = safe_csv_writer(response)
        writer.writerow(
            [
                "School ID",
                "School",
                "Region",
                "District",
                "Project",
                "Project Type",
                "SSA Score",
                "Planning Readiness",
                "Weakest Intervention",
                "SSA Average",
                "Recommended Action",
                "Partner",
            ]
        )
        for row in context["export_rows"]:
            writer.writerow(
                [
                    row["school_id"],
                    row["school_name"],
                    row["region"],
                    row["district"],
                    row["project_name"],
                    row["project_type"],
                    row["baseline_status"],
                    row["readiness"],
                    row["weakest"],
                    row["average"] if row["average"] is not None else "",
                    row["action"],
                    row["partner"],
                ]
            )
        return response

    # Project visits come out of the same 280 or 560 as every other visit
    # (owner, 2026-10-03): the planner's own share-out, as on Planning.
    from apps.planning import staff_plan

    context["workload"] = staff_plan.own_workload_or_none(request.user)
    if context["is_htmx"]:
        return render(request, "partials/projects/planning_workspace.html", context)
    # One persistent search: the top bar, bound to this workspace.
    context["topbar_search"] = {
        "placeholder": "Search schools, projects, districts…",
        "input_id": "topbar-search-input",
        "value": request.GET.get("q", ""),
        "hx_get": "/projects/planning",
        "hx_target": "#spp-workspace",
        "hx_trigger": "keyup changed delay:350ms, search",
        "hx_include": "#spp-filters",
    }
    return render(request, "pages/projects/planning.html", context)


@require_page_permission("projects")
@require_export_permission
def special_projects_my_plan_view(request):
    """Special-project My Plan — the coordinator's scheduled project activities
    (staff-owned actionable; partner-planned read-only monitoring)."""

    from django.http import HttpResponse

    from apps.projects.my_plan_service import get_my_plan

    query = {
        key: request.GET.get(key)
        for key in (
            "fy",
            "quarter",
            "month",
            "week",
            "region",
            "district",
            "project",
            "partner",
            "activity_type",
            "status",
            "period",
            "q",
        )
        if request.GET.get(key)
    }
    context = get_my_plan(request.user, query)
    context["can_export"] = RolePermissionService.can_export(
        request.user, "special_projects"
    )
    context["is_htmx"] = request.headers.get("HX-Request") == "true"
    if request.GET.get("export") == "csv":
        response = HttpResponse(content_type="text/csv")
        response["Content-Disposition"] = (
            'attachment; filename="special_project_my_plan.csv"'
        )
        from apps.core.excel import safe_csv_writer

        writer = safe_csv_writer(response)
        writer.writerow(
            [
                "Activity ID",
                "School ID",
                "School / Cluster",
                "District",
                "Project",
                "Planned Date",
                "Purpose",
                "Partner",
                "Status",
                # UPLOAD-OFF (owner, 2026-10-13): "Evidence",
                "Finance",
            ]
        )
        for row in (
            context["visits"] + context["trainings"] + context["partner_activities"]
        ):
            writer.writerow(
                [
                    row["id"],
                    row["school_code"],
                    row["school"],
                    row["district"],
                    row["project"],
                    row["planned_date"] or "",
                    row["purpose"],
                    row["partner"],
                    row["status"],
                    # UPLOAD-OFF (owner, 2026-10-13): row["evidence"],
                    row["finance"],
                ]
            )
        return response
    if context["is_htmx"]:
        return render(request, "partials/projects/my_plan_workspace.html", context)
    # One persistent search: the top bar, bound to this workspace.
    context["topbar_search"] = {
        "placeholder": "Search schools, projects, activities…",
        "input_id": "topbar-search-input",
        "value": request.GET.get("q", ""),
        "hx_get": "/projects/my-plan",
        "hx_target": "#special-project-plan-workspace",
        "hx_trigger": "keyup changed delay:350ms, search",
        "hx_include": "#sp-plan-filters",
    }
    return render(request, "pages/projects/my_plan.html", context)


@require_page_permission("todos")
def todos_view(request):
    """The dedicated To-Do operating queue — system-generated, role-scoped,
    auto-closing action items derived live from workflow state."""
    from apps.command_center.todo_groups import group_identical
    from apps.command_center.todo_service import get_cached_todos

    context = get_cached_todos(request.user)
    # Identical To-Dos are one entry that opens to them (owner, 2026-09-30).
    return render(
        request,
        "pages/todos/index.html",
        {**context, "todo_entries": group_identical(context.get("todos") or [])},
    )


@require_export_permission
@require_page_permission("fund_approvals")
def pl_fund_approvals_view(request):
    """PL Fund Approval — team-scoped fund plans derived from supervised CCEOs'
    scheduled activities. HTMX re-renders the root on filter/select/action."""
    from apps.fund_requests.pl_approval_service import get_pl_fund_approvals

    filters = {
        k: request.GET.get(k)
        for k in (
            "fy",
            "month",
            "week",
            "cceo",
            "status",
            "q",
            "region",
            "district",
            "sort",
        )
        if request.GET.get(k)
    }
    ctx = get_pl_fund_approvals(request.user, filters)
    if request.GET.get("export") == "csv":
        response = HttpResponse(content_type="text/csv")
        response["Content-Disposition"] = (
            f'attachment; filename="fund-approvals-{ctx["fy"]}-week-{ctx["week"]}.csv"'
        )
        from apps.core.excel import safe_csv_writer

        writer = safe_csv_writer(response)
        writer.writerow(
            [
                "CCEO",
                "District",
                "Region",
                "Week",
                "Requested (UGX)",
                "Status",
                "Visits",
                "Partner visits",
                "Clusters",
                "Trainings",
            ]
        )
        for card in ctx["queue"]:
            chips = card["chips"]
            writer.writerow(
                [
                    card["name"],
                    card["district"],
                    card["region"],
                    ctx["week_label"],
                    card["total"],
                    card["status"],
                    chips["visits"],
                    chips["partner"],
                    chips["clusters"],
                    chips["trainings"],
                ]
            )
        return response
    if request.headers.get("HX-Target") == "fund-approval-root":
        return render(request, "partials/fund_approvals/root.html", ctx)
    ctx["topbar_search"] = {
        "placeholder": "Search CCEO or district…",
        "name": "q",
        "value": request.GET.get("q", ""),
        "attach_to": "fa-filters",
        "autosubmit": True,
    }
    return render(request, "pages/fund_approvals/index.html", ctx)


@require_page_permission("fund_approvals")
def pl_fund_detail_view(request):
    """Just the selected detail panel for a selected CCEO — a light HTMX swap so
    clicking a CCEO in the queue instantly switches the funding breakdown without
    re-rendering the whole page."""
    from apps.fund_requests.pl_approval_service import get_pl_fund_approvals

    filters = {
        k: request.GET.get(k)
        for k in ("fy", "month", "week", "cceo")
        if request.GET.get(k)
    }
    ctx = get_pl_fund_approvals(request.user, filters)
    return render(request, "partials/fund_approvals/detail.html", ctx)


@require_page_permission("fund_approvals")
def pl_fund_return_modal_view(request):
    """The Return-for-review drawer (reason + comment)."""
    return render(
        request,
        "partials/fund_approvals/return_drawer.html",
        {
            "cceo": request.GET.get("cceo", ""),
            "name": request.GET.get("name", "this CCEO"),
            "fy": request.GET.get("fy", ""),
            "month": request.GET.get("month", ""),
            "week": request.GET.get("week", ""),
            "reasons": [
                "Cost mismatch",
                "Unplanned activity included",
                "Partner visit not linked to planned school",
                "Cluster participant count missing",
                "Training cost unclear",
                "Duplicate budget line",
                "Activity date outside selected period",
                "School not assigned to this CCEO",
                "Needs plan correction",
                "Other",
            ],
        },
    )


@require_page_permission("fund_approvals")
def pl_fund_action_view(request):
    """Approve / Return / Approve-All — mutate then re-render the root."""
    from django.http import HttpResponse

    from apps.core.exceptions import BadRequest, Forbidden
    from apps.core.fy import get_operational_fy
    from apps.fund_requests import pl_approval_service as svc

    if request.method != "POST":
        return HttpResponse("Method not allowed", status=405)
    action = request.POST.get("action")
    fy = request.POST.get("fy") or get_operational_fy()
    try:
        month = int(request.POST.get("month"))
    except (TypeError, ValueError):
        month = None
    week = request.POST.get("week")
    error = None
    try:
        if action == "approve":
            svc.approve(request.user, request.POST.get("cceo"), week)
        elif action == "return":
            svc.return_request(
                request.user,
                request.POST.get("cceo"),
                week,
                {
                    "reason": request.POST.get("reason"),
                    "comment": request.POST.get("comment"),
                },
            )
        elif action == "approve_all":
            svc.approve_all_valid(request.user, week)
    except (BadRequest, Forbidden) as e:
        error = str(e)

    ctx = svc.get_pl_fund_approvals(
        request.user,
        {
            "fy": fy,
            "month": month,
            "week": week,
            "cceo": request.POST.get("cceo"),
        },
    )
    ctx["action_error"] = error
    resp = render(request, "partials/fund_approvals/root.html", ctx)
    resp["HX-Trigger"] = "close-drawer"
    return resp


@require_page_permission("fund_approvals")
def pl_partner_invoice_action(request, invoice_id):
    """PL confirms or returns a partner invoice; the root re-renders."""
    from django.http import HttpResponse

    from apps.core.exceptions import BadRequest, Forbidden
    from apps.fund_requests import pl_approval_service as svc
    from apps.fund_requests.partner_invoices import confirm_invoice, return_invoice

    if request.method != "POST":
        return HttpResponse("Method not allowed", status=405)
    error = None
    try:
        if request.POST.get("action") == "confirm":
            confirm_invoice(invoice_id, request.user)
        else:
            return_invoice(invoice_id, request.POST.get("reason"), request.user)
    except (BadRequest, Forbidden) as exc:
        error = str(exc)
    ctx = svc.get_pl_fund_approvals(
        request.user,
        {
            k: request.POST.get(k)
            for k in ("fy", "month", "week", "cceo")
            if request.POST.get(k)
        },
    )
    ctx["action_error"] = error
    return render(request, "partials/fund_approvals/root.html", ctx)


@require_page_permission("fund_approvals")
def pl_partner_invoice_download(request, invoice_id):
    """PL downloads the partner's invoice to confirm it against the plan."""
    from django.http import FileResponse

    from apps.fund_requests.partner_invoices import invoice_file

    invoice, handle = invoice_file(invoice_id, request.user)
    return FileResponse(handle, as_attachment=True, filename=invoice.original_name)


@require_page_permission("projects")
def project_schools_partial(request, project_id):
    """The schools of one project, for its card on the Projects page.

    Loaded when the card is opened (owner, 2026-09-16), so a portfolio of
    twenty projects costs one page of headers rather than twenty rosters.
    `get_scoped_project` is the same scoping the project profile uses, so a
    project outside the caller's scope 404s here exactly as it does there.
    """
    from apps.projects.portfolio import portfolio_rows
    from apps.projects.scoping import enrollable_schools, get_scoped_project

    project = get_scoped_project(project_id, request.user)
    eligible = enrollable_schools(request.user)
    context = {
        "rows": portfolio_rows(project),
        "project_id": project.id,
        "project_name": project.name,
        # The same permissions the drawers these buttons open enforce, so a
        # control is present exactly when it works.
        "can_schedule": RolePermissionService.can_open_schedule_drawer(request.user),
        "can_assign_partner": RolePermissionService.can_assign_to_partner(request.user),
        "can_add_schools": bool(eligible),
    }
    return render(request, "partials/projects/project_schools_table.html", context)


@require_page_permission("projects")
def project_detail_view(request, project_id):
    """Project detail."""
    from apps.activities.models import ActivityScheduleCostLine
    from apps.projects.dashboard_service import _coordinator_name, _fmt_ugx
    from apps.projects.scoping import get_scoped_project
    from apps.projects.models import OPEN_PROJECT_STATUSES

    project = get_scoped_project(project_id, request.user)
    from apps.projects.models import current_enrolments

    school_assignments = (
        current_enrolments()
        .filter(project=project)
        .select_related("school")
        .order_by("school__name")
    )
    # The coordinator's project portfolio (owner, 2026-09-15): who added each
    # school, when, why it was eligible, its baseline, and where its planning,
    # visits, training and partner handover have reached.
    from apps.projects.portfolio import portfolio_rows

    portfolio = portfolio_rows(project)
    # Which rows this reader may tick to withdraw (owner, 2026-09-29): their
    # own enrolments or, for the coordinator, any, while no work has begun.
    from apps.frontend.views.project_capacity_views import mark_withdrawable

    can_bulk_withdraw = mark_withdrawable(request.user, project, portfolio)
    staff_assignments = (
        project.staff_assignments.filter(is_active=True)
        .select_related("staff__user")
        .order_by("staff__user__name")
    )
    assigned_count = school_assignments.count()
    project_activities = Activity.objects.filter(
        project_id=project.id,
        deleted_at__isnull=True,
    ).exclude(status__in=["not_planned", "cancelled", "rejected", "deferred"])
    activity_total = project_activities.count()
    activity_closed = project_activities.filter(status="closed").count()
    completion = round(activity_closed / activity_total * 100) if activity_total else 0
    planned_budget = (
        ActivityScheduleCostLine.objects.filter(
            activity__project_id=project.id
        ).aggregate(total=Sum("amount"))["total"]
        or 0
    )
    decision_maker = None
    if project.status_changed_by:
        decision_staff = (
            StaffProfile.objects.filter(id=project.status_changed_by)
            .select_related("user")
            .first()
        )
        decision_maker = (
            decision_staff.user.name
            if decision_staff
            else User.objects.filter(id=project.status_changed_by)
            .values_list("name", flat=True)
            .first()
        )
    intervention_labels = dict(SsaIntervention.choices)
    target_interventions = [
        intervention_labels.get(value, value.replace("_", " ").title())
        for value in project.target_intervention_list()
    ]
    budget_ceiling = int(project.budget_ceiling_ugx or 0)
    project_summary = {
        "status": project.get_status_display(),
        "status_tone": (
            "success"
            if project.status in {"active", "scaling"}
            else "warning"
            if project.status in {"proposed", "under_review", "paused"}
            else "neutral"
        ),
        "coordinator": _coordinator_name(project.manager_staff_id),
        "interventions": target_interventions,
        "measurement_window": (
            f"FY {project.measurement_start_fy} – FY {project.measurement_end_fy}"
            if project.measurement_start_fy and project.measurement_end_fy
            else f"From FY {project.measurement_start_fy}"
            if project.measurement_start_fy
            else "Not set"
        ),
        "budget_ceiling": _fmt_ugx(budget_ceiling) if budget_ceiling else "Not set",
        "planned_budget": _fmt_ugx(planned_budget),
        "budget_remaining": (
            _fmt_ugx(max(budget_ceiling - int(planned_budget), 0))
            if budget_ceiling
            else "—"
        ),
        "completion": completion,
        "activity_closed": activity_closed,
        "activity_total": activity_total,
        "decision_maker": decision_maker or "Not recorded",
        "decision_date": project.status_changed_at,
        "decision_reason": project.status_reason or "No leadership note recorded.",
    }
    kpi_strip_items = [
        render_precomputed_metric_item(
            "frontend_views_extended_views_assigned_schools",
            str(assigned_count),
            raw_value=assigned_count,
            helper="Cohort schools",
            icon="school",
            variant="primary",
        ),
        render_precomputed_metric_item(
            "frontend_views_extended_views_assigned_staff",
            str(staff_assignments.count()),
            raw_value=staff_assignments.count(),
            helper="Project priorities",
            icon="users",
            variant="primary",
        ),
    ]
    can_assign_staff = _can_configure_project_priorities(request.user)
    schools_needing_planning = sum(1 for row in portfolio if row["needs_planning"])
    staff_options = []
    if can_assign_staff:
        staff_options = list(
            StaffProfile.objects.filter(
                deleted_at__isnull=True,
                user__status="active",
                user__deleted_at__isnull=True,
            )
            .select_related("user")
            .order_by("user__name")
        )
    # Who may correct this project's own description, and whether deleting it
    # is still possible. A project that has been delivered against keeps its
    # activities, so the reason it cannot be deleted is on the control itself
    # rather than discovered after the press.
    from apps.core.exceptions import Forbidden
    from apps.projects.services import _assert_project_owner, project_activity_count

    try:
        _assert_project_owner(project, request.user)
        can_edit_project = True
    except Forbidden:
        can_edit_project = False
    delete_block = ""
    if can_edit_project:
        filed = project_activity_count(project)
        if filed:
            delete_block = (
                f"{filed} activit{'y has' if filed == 1 else 'ies have'} been "
                "filed against this Project, so it cannot be deleted. Ask the "
                "RVP to close it instead."
            )

    scope = resolve_user_scope(request.user)
    # A selector that leads to a cohort assignment, so it offers the direct
    # portfolio only.
    eligible_schools = school_queryset(scope, direct_only=True)
    if eligible_schools is not None:
        eligible_schools = list(
            eligible_schools.filter(deleted_at__isnull=True)
            .annotate(
                active_project_count=Count(
                    "project_assignments",
                    filter=Q(
                        project_assignments__project__deleted_at__isnull=True,
                        project_assignments__project__status__in=[
                            status.value for status in OPEN_PROJECT_STATUSES
                        ],
                    ),
                )
            )
            .order_by("name")[:300]
        )
    else:
        eligible_schools = []
    context = {
        "project": project,
        "school_assignments": school_assignments,
        "project_portfolio": portfolio,
        "can_bulk_withdraw": can_bulk_withdraw,
        "schools_needing_planning": schools_needing_planning,
        "staff_assignments": staff_assignments,
        "staff_options": staff_options,
        "eligible_schools": eligible_schools,
        "can_assign_staff": can_assign_staff,
        "assignment_fy": (project.measurement_start_fy or get_operational_fy()),
        # Also true for anyone holding schools of their own: the CCEO or
        # Programme Lead who owns a school decides which projects it joins,
        # whoever created the project (`_assert_staff_can_plan_project`).
        # Gating on running the project hid the control from the only people
        # who could use it (owner, 2026-09-16).
        "can_add_schools": (
            can_assign_staff
            or bool(eligible_schools)
            or str(project.manager_staff_id or "")
            == str(getattr(request.user, "staff_profile_id", None) or "")
            or project.staff_assignments.filter(
                staff_id=getattr(request.user, "staff_profile_id", None),
                is_active=True,
            ).exists()
        ),
        "kpi_strip_items": kpi_strip_items,
        "project_summary": project_summary,
        # Editing and deleting are the project owner's, not every role that
        # may read the page (owner, 2026-09-16).
        "can_edit_project": can_edit_project,
        "delete_block": delete_block,
        "can_export": RolePermissionService.can_export(request.user, request.path),
    }
    # Planned and completed project work with its actions (owner, 2026-09-28).
    from apps.activities import profile_activities as profile_acts

    context["profile_activities"] = profile_acts.profile_activities(
        request,
        profile_acts.for_project(project.id),
        param="project_acts",
        subject="auto",
    )
    # The project's schools and work through the shared profile sections
    # (owner, 2026-10-18: "make sure the existing analytics are integrated
    # into the profiles ... This should include project profiles"): the
    # project's own page is the first tab, the analysis the tabs after it.
    from apps.analytics import profile_intelligence
    from apps.frontend.views.profile_views import profile_context

    context["pi"] = profile_context(
        request,
        profile_intelligence.project_scope(project),
        f"/projects/{project.id}",
        # The project's navigation above already has an Overview: here the
        # page's own content is its delivery, the engine's overview the
        # summary of its schools, named as the cluster profile names it.
        lead=(("delivery", "Delivery"),),
        labels={"overview": "Summary"},
    )
    return render(request, "pages/projects/detail.html", context)


@require_POST
@require_page_permission("projects")
def project_assign_staff_action_view(request, project_id):
    from django.contrib import messages

    from apps.projects.services import assign_staff

    payload = request.POST.dict()
    payload["staffIds"] = request.POST.getlist("staffIds")
    payload["roleGroups"] = request.POST.getlist("roleGroups")
    try:
        result = assign_staff(project_id, payload, request.user)
        messages.success(
            request,
            f"Project assigned to {result['assigned']} staff member(s) as a priority.",
        )
    except Exception as exc:
        messages.error(request, str(exc))
    return redirect("frontend:project_detail", project_id=project_id)


@require_POST
@require_page_permission("projects")
def project_assign_school_action_view(request, project_id):
    from django.contrib import messages

    from apps.projects.services import assign_school

    try:
        result = assign_school(
            project_id,
            {
                "schoolId": request.POST.get("schoolId"),
                "reason": request.POST.get("reason"),
                "notes": request.POST.get("reason"),
            },
            request.user,
        )
        messages.success(
            request,
            f"School {result['schoolId']} added to this Project priority.",
        )
    except Exception as exc:
        messages.error(request, str(exc))
    return redirect("frontend:project_detail", project_id=project_id)


@require_page_permission("projects")
def project_bulk_assign_drawer_view(request, project_id):
    """Add several schools to a Project in one pass.

    The Project side had a one-at-a-time `<select>` while the Cluster side had
    a searchable checklist; filling a cohort of thirty schools meant thirty
    round trips (owner, 2026-09-16: "Bulk assign to project should work like
    the way cluster bulk assign works"). This is the Cluster drawer's shape,
    with the Project rules kept intact: each school still goes through
    `assign_school`, so scope, school focus and the caller's allocation all
    apply, and a school the service refuses is reported by name rather than
    silently dropped.
    """
    from apps.core.exceptions import BadRequest, Forbidden
    from apps.core.permissions import has_permission
    from apps.projects.models import OPEN_PROJECT_STATUSES
    from apps.projects.scoping import get_scoped_project
    from apps.projects.services import assign_school

    project = get_scoped_project(project_id, request.user)
    if not has_permission(request.user, "project.assignSchool"):
        return render(
            request,
            "partials/schools/drawer_error.html",
            {"error": "You do not have permission to assign projects."},
        )

    # Own portfolio and supervised team, the same set `assign_school` accepts:
    # a Programme Lead holds no school directly, so a direct-only list left
    # them a drawer with nothing in it (owner, 2026-09-16).
    from apps.projects.scoping import enrollable_schools

    writable = enrollable_schools(request.user)
    if writable is None:
        writable = School.objects.none()

    if request.method == "POST":
        if not project.accepts_new_work:
            # One refusal for the batch rather than the same BadRequest
            # repeated once per ticked school.
            response = render(
                request,
                "partials/schools/toast_success.html",
                {
                    "message": (
                        f"{project.name} is {project.status_label.lower()} — "
                        "no new schools can be added to it."
                    )
                },
            )
            return response
        reason = (request.POST.get("reason") or "").strip()
        schools = writable.filter(id__in=request.POST.getlist("school_ids"))
        # A selection larger than the caller's allocation has left is refused
        # whole, not filled in list order (brief, 2026-09-29).
        from apps.projects.capacity import assert_selection_fits

        try:
            assert_selection_fits(
                project,
                request.user,
                schools.exclude(
                    id__in=ProjectSchoolAssignment.objects.filter(
                        project=project
                    ).values("school_id")
                ),
            )
        except BadRequest as exc:
            return render(
                request,
                "partials/schools/toast_success.html",
                {"message": str(exc)},
            )
        assigned, duplicates, refused = [], [], []
        assigned_ids = []
        for school in schools:
            if ProjectSchoolAssignment.objects.filter(
                project=project, school=school
            ).exists():
                duplicates.append(school.name)
                continue
            try:
                assign_school(
                    project.id,
                    {
                        "schoolId": school.school_id,
                        "reason": reason,
                        "notes": reason,
                    },
                    request.user,
                )
            except (BadRequest, Forbidden) as exc:
                refused.append(f"{school.name}: {exc}")
                continue
            assigned.append(school.name)
            assigned_ids.append(school.id)

        # The enrolments this press made, for the confirmation's Undo (owner,
        # 2026-09-28). Schools already in the cohort were skipped above, so
        # every row here is new.
        enrolment_ids = list(
            ProjectSchoolAssignment.objects.filter(
                project=project, school_id__in=assigned_ids
            ).values_list("id", flat=True)
        )
        message = f"Added {len(assigned)} school(s) to {project.name}."
        if duplicates:
            message += f" {len(duplicates)} already in the cohort."
        if refused:
            shown = "; ".join(refused[:3])
            more = f" and {len(refused) - 3} more" if len(refused) > 3 else ""
            message += f" Skipped {len(refused)}: {shown}{more}."
        response = render(
            request,
            "partials/schools/toast_success.html",
            {
                "message": message,
                "undo_kind": "project",
                "undo_ids": ",".join(enrolment_ids),
            },
        )
        response["HX-Trigger"] = (
            f"project-schools-updated-{project.id}, schools-updated"
        )
        return response

    enrolled_ids = ProjectSchoolAssignment.objects.filter(project=project).values_list(
        "school_id", flat=True
    )
    candidates = (
        writable.exclude(id__in=enrolled_ids)
        .annotate(
            active_project_count=Count(
                "project_assignments",
                filter=Q(
                    project_assignments__project__deleted_at__isnull=True,
                    project_assignments__project__status__in=[
                        status.value for status in OPEN_PROJECT_STATUSES
                    ],
                ),
            )
        )
        .select_related("sub_county")
        .order_by("sub_county__name", "name")[:300]
    )
    from apps.projects.capacity import annotate_allocations

    (project,) = annotate_allocations([project], request.user)
    context = {
        "project": project,
        "schools": candidates,
        "accepts_new_work": project.accepts_new_work,
        "allocation": project.allocation,
        "capacity_left": project.capacity_remaining,
        "capacity_block": project.capacity_block,
        "drawer_type": "center",
        "drawer_size": "md",
    }
    return render(request, "partials/projects/bulk_assign_drawer.html", context)


@require_page_permission("quality_checks")
def quality_checks_view(request):
    """Quality checks — the CD-raised / PL-assigned flag handoff (apps.flags).
    IA monitors its own country's flags and Admin every flag; the CD sees (and raises) the
    flags they raised; the PL sees (and acts on) the flags assigned to them.
    Reuses apps.flags.services — the same logic the /api/flags/* endpoints
    use — rather than re-implementing the raise/acknowledge/resolve rules.

    Resolving takes a note (Program Lead alignment, 2026-09-13): the
    Programme Lead opens a one-column drawer (`?resolve=<flag id>`) and says
    what was done, and the Country Director reads it in the Resolution column.
    A refusal from the service is shown, never swallowed."""
    from django.contrib import messages
    from apps.flags import services as flag_services
    from apps.flags.models import CdFlagStatus
    from apps.core.rbac import EdifyRole
    from apps.core.exceptions import BadRequest, Forbidden, NotFoundError

    role = request.user.active_role
    is_cd = role in (EdifyRole.COUNTRY_DIRECTOR.value, EdifyRole.ADMIN.value)
    is_pl = role in (EdifyRole.COUNTRY_PROGRAM_LEAD.value, EdifyRole.ADMIN.value)

    if request.method == "POST":
        action = request.POST.get("action")
        try:
            if action == "raise":
                if not is_cd:
                    raise Forbidden("Only the Country Director may raise flags.")
                flag_services.raise_flag(
                    {
                        "assignedToUserId": request.POST.get("assigned_to_user_id"),
                        "category": request.POST.get("category", "general"),
                        "note": request.POST.get("note", ""),
                        "recommendedAction": request.POST.get("recommended_action"),
                        "priority": request.POST.get("priority", "normal"),
                        "dueDate": request.POST.get("due_date"),
                        "scopeType": request.POST.get("scope_type") or None,
                        "scopeId": request.POST.get("scope_id") or None,
                        "scopeName": request.POST.get("scope_name") or None,
                    },
                    request.user,
                )
                messages.success(
                    request, "Flag raised and assigned to the Program Lead."
                )
            elif action in ("acknowledge", "resolve"):
                # The service re-derives the flag from what this reader may
                # see and refuses anyone but the assignee (or Admin).
                flag_services.update_flag(
                    request.POST.get("flag_id") or "",
                    {"action": action, "note": request.POST.get("note")},
                    request.user,
                )
                messages.success(
                    request,
                    "Flag acknowledged. The Country Director has been told."
                    if action == "acknowledge"
                    else "Flag resolved. The Country Director has your note.",
                )
            else:
                messages.error(request, "Unknown flag action.")
        except (BadRequest, Forbidden, NotFoundError) as exc:
            messages.error(request, str(getattr(exc, "detail", exc)))
        return redirect("frontend:quality_checks")

    qs = flag_services.flags_visible_to(request.user)
    if role == EdifyRole.IMPACT_ASSESSMENT.value:
        # Country-bound (IA review, 2026-09-13): Impact Assessment monitors the
        # flags Country Directors of its own country raised, never another
        # country's accountability record. An officer with no country on file
        # keeps the deployment view (owner rule, 2026-09-03); Admin is
        # unaffected.
        from apps.accounts.models import StaffProfile
        from apps.impact.reports import reader_country

        country = reader_country(request.user)
        if country:
            qs = qs.filter(
                raised_by_user_id__in=StaffProfile.objects.filter(
                    country=country, deleted_at__isnull=True
                ).values("user_id")
            )

    resolve_id = (request.GET.get("resolve") or "").strip()
    autoload_drawer = ""
    if resolve_id and request.headers.get("HX-Request") != "true":
        # A To-Do link (?resolve=<id>) opens the page with the drawer on load.
        if qs.filter(id=resolve_id).exists():
            autoload_drawer = f"/quality-checks?resolve={resolve_id}"
        resolve_id = ""
    if resolve_id:
        from apps.frontend.views.hr_programme_views import _drawer, _field

        flag = qs.filter(id=resolve_id).first()
        subtitle = "Quality flag from the Country Director"
        if (
            not flag
            or not is_pl
            or (
                flag.assigned_to_user_id != request.user.id
                and role != EdifyRole.ADMIN.value
            )
            or flag.status == CdFlagStatus.RESOLVED
        ):
            return _drawer(
                request,
                title="Resolve flag",
                subtitle=subtitle,
                empty="Only the Programme Lead a flag is assigned to resolves it, "
                "and only while it is still open.",
            )
        return _drawer(
            request,
            title="Resolve flag",
            subtitle=subtitle,
            action="/quality-checks",
            submit="Resolve flag",
            facts=[
                {"label": "About", "value": flag.scope_name or flag.category},
                {"label": "Raised by", "value": flag.raised_by_name},
                {"label": "Flag", "value": flag.note},
                {"label": "Recommended action", "value": flag.recommended_action},
            ],
            fields=[
                _field("action", "", type="hidden", value="resolve"),
                _field("flag_id", "", type="hidden", value=flag.id),
                _field(
                    "note",
                    "Resolution note",
                    type="textarea",
                    required=True,
                    rows=4,
                    maxlength=2000,
                    help="What was done. The Country Director reads this.",
                ),
            ],
        )

    # Arriving from an analytics drill-down: the entity and, when known, the
    # Program Lead come along so the director does not re-type what they
    # just looked at.
    prefill = {
        key: (request.GET.get(key) or "").strip()
        for key in (
            "assign_to",
            "scope_type",
            "scope_id",
            "scope_name",
            "note",
            "category",
        )
    }
    flags = list(qs[:50])
    # The person each flag waits on, named in one query rather than per row.
    from apps.accounts.models import User as _User

    assignees = dict(
        _User.objects.filter(
            id__in={f.assigned_to_user_id for f in flags if f.assigned_to_user_id}
        ).values_list("id", "name")
    )
    status_tones = {
        CdFlagStatus.OPEN: "warning",
        CdFlagStatus.ACKNOWLEDGED: "info",
        CdFlagStatus.RESOLVED: "success",
    }
    rows = [
        {
            "flag": f,
            "assignee": assignees.get(f.assigned_to_user_id, ""),
            "status_label": CdFlagStatus(f.status).label
            if f.status in CdFlagStatus.values
            else f.status,
            "status_tone": status_tones.get(f.status, "neutral"),
            "may_act": is_pl
            and f.status != CdFlagStatus.RESOLVED
            and (
                f.assigned_to_user_id == request.user.id
                or role == EdifyRole.ADMIN.value
            ),
        }
        for f in flags
    ]
    context = {
        "flags": flags,
        "rows": rows,
        "can_raise": is_cd,
        "can_act": is_pl,
        "program_leads": flag_services.program_leads(request.user) if is_cd else [],
        "current_user_id": request.user.id,
        "prefill": prefill,
        "autoload_drawer": autoload_drawer,
    }
    return render(request, "pages/quality_checks/index.html", context)


def _humanize_rbac_token(token):
    """'budgetIntelligence' -> 'Budget Intelligence', 'resolve_duplicate' -> 'Resolve Duplicate'."""
    spaced = re.sub(r"(?<=[a-z0-9])(?=[A-Z])", " ", token).replace("_", " ").strip()
    return spaced[:1].upper() + spaced[1:] if spaced else token


@require_page_permission("roles_permissions")
def admin_roles_permissions_view(request):
    """Roles and permissions matrix, built from the real RBAC tables."""
    from apps.accounts.models import Permission, RolePermission
    from apps.core.rbac import EdifyRole

    db_roles = set(RolePermission.objects.values_list("role", flat=True).distinct())
    # Order roles as declared in EdifyRole (Admin last); append any unknown extras.
    role_values = [r.value for r in EdifyRole if r.value in db_roles]
    role_values += sorted(db_roles - set(role_values))
    roles = [{"value": r, "label": _humanize_rbac_token(r)} for r in role_values]

    granted = set(RolePermission.objects.values_list("permission__key", "role"))

    # Group permissions by their key namespace ("school.view" -> "School").
    groups_by_prefix = {}
    for perm in Permission.objects.order_by("key"):
        prefix, _, rest = perm.key.partition(".")
        group = groups_by_prefix.setdefault(
            prefix,
            {
                "name": _humanize_rbac_token(prefix),
                "permissions": [],
            },
        )
        group["permissions"].append(
            {
                "key": perm.key,
                "label": _humanize_rbac_token(rest)
                if rest
                else _humanize_rbac_token(prefix),
                "description": perm.description,
                "grants": {r: (perm.key, r) in granted for r in role_values},
            }
        )

    permission_groups = [groups_by_prefix[p] for p in sorted(groups_by_prefix)]

    context = {
        "roles": roles,
        "permission_groups": permission_groups,
    }
    return render(request, "pages/admin/roles_permissions.html", context)


@require_page_permission("staff_setup_queue")
def admin_staff_setup_queue_view(request):
    """Staff setup queue - matching raw uploaded staff to user profiles."""
    from apps.schools.models import School
    from apps.accounts.models import StaffProfile

    # Fetch unmatched schools
    unmatched_schools = (
        active_schools()
        .filter(account_owner_status__in=["pending", "unmatched"])
        .order_by("name")
    )

    # Fetch available staff to match
    staff_list = StaffProfile.objects.filter(deleted_at__isnull=True).select_related(
        "user"
    )

    if request.method == "POST":
        school_id = request.POST.get("school_id")
        staff_id = request.POST.get("staff_id")
        action = request.POST.get("action")

        school = get_scoped_object_or_404(School, request.user, id=school_id)
        if action == "match" and staff_id:
            staff = get_object_or_404(StaffProfile, id=staff_id)
            school.account_owner_id = staff.id
            school.account_owner_name_raw = staff.user.name
            school.account_owner_status = "matched"
            school.save()
            from apps.schools.ownership_transfer import hold_schools

            hold_schools([school.id], staff.id)
            from django.contrib import messages

            messages.success(
                request, f"Successfully matched '{school.name}' to {staff.user.name}."
            )
        elif action == "ignore":
            school.account_owner_status = "unmatched"
            school.save()
            from django.contrib import messages

            messages.success(request, f"Ignored matching for school '{school.name}'.")

        return redirect("/admin-panel/staff-setup-queue")

    context = {
        "unmatched_schools": unmatched_schools,
        "staff_list": staff_list,
    }
    return render(request, "pages/admin/staff_setup_queue.html", context)


@require_page_permission("upload_history")
def admin_school_upload_history_view(request):
    """School and SSA upload history batches."""
    from apps.schools.models import UploadBatch

    # Flags a batch as failed/cancelled for bookkeeping only — this does NOT
    # delete or revert any School row the batch created or updated. A real
    # data-reverting rollback would need to (a) delete schools this batch
    # newly created and (b) replay SchoolChangeLog in reverse for schools it
    # updated, which is a substantial feature with real data-integrity
    # implications (cascading School-dependent records) that needs explicit
    # product scoping, not a same-turn implementation. The UI/copy here must
    # not claim more than this actually does.
    if request.method == "POST" and "rollback_id" in request.POST:
        batch_id = request.POST.get("rollback_id")
        from apps.schools.upload_service import mark_upload_batch_inactive

        from django.http import Http404

        from apps.core.scoping import person_country_q, resolve_user_scope

        if (
            request.user.active_role != "Admin"
            and not UploadBatch.objects.filter(id=batch_id)
            .filter(
                person_country_q(resolve_user_scope(request.user), "uploaded_by")
                | Q(uploaded_by=request.user.user_id)
            )
            .exists()
        ):
            raise Http404("Upload batch not found.")
        batch = mark_upload_batch_inactive(batch_id, request.user)
        if batch:
            from django.contrib import messages

            messages.success(
                request,
                f"Marked upload batch '{getattr(batch, 'file_name', '') or batch.id}' as failed. "
                "This flags the batch record only — schools it already created or "
                "updated are NOT reverted. Correct affected schools directly in "
                "the School Directory if needed.",
            )
        return redirect("/admin-panel/school-upload-history")

    # Country-bound (IA review, 2026-09-13): an Impact Assessment officer reads
    # the batches uploaded by staff in their own country, and their own; Admin
    # and an officer with no country on file keep the deployment.
    from apps.core.scoping import person_country_q, resolve_user_scope

    history = UploadBatch.objects.all()
    if request.user.active_role != "Admin":
        history = history.filter(
            person_country_q(resolve_user_scope(request.user), "uploaded_by")
            | Q(uploaded_by=request.user.user_id)
        )
    batches = list(history.order_by("-created_at")[:50])
    # Batches store the uploader's user id; the page shows the person's name.
    from django.contrib.auth import get_user_model

    uploader_names = dict(
        get_user_model()
        .objects.filter(id__in={b.uploaded_by for b in batches if b.uploaded_by})
        .values_list("id", "name")
    )
    for batch in batches:
        batch.uploaded_by_name = uploader_names.get(batch.uploaded_by) or "Unknown user"

    context = {
        "batches": batches,
    }
    return render(request, "pages/admin/school_upload_history.html", context)


@require_page_permission("data_quality_center")
def admin_data_quality_center_view(request):
    """Data quality issues dashboard."""
    from apps.schools.data_quality import open_issues
    from apps.schools.models import UnmatchedSSARecord

    clean_count = active_schools().filter(data_quality_status="Clean").count()
    needs_review_count = (
        active_schools().filter(data_quality_status="Needs Review").count()
    )
    needs_cleanup_count = (
        active_schools().filter(data_quality_status="Needs Cleanup").count()
    )
    duplicate_risk_count = (
        active_schools().filter(data_quality_status="Duplicate Risk").count()
    )
    missing_critical_count = (
        active_schools().filter(data_quality_status="Missing Critical Data").count()
    )

    # Sub-queues issues
    missing_phone = (
        open_issues().filter(issue_type="missing_phone").select_related("school")
    )
    missing_contact = (
        open_issues().filter(issue_type="missing_contact").select_related("school")
    )
    missing_enrollment = (
        open_issues().filter(issue_type="missing_enrollment").select_related("school")
    )
    no_cluster = open_issues().filter(issue_type="no_cluster").select_related("school")
    unmatched_staff = (
        open_issues().filter(issue_type="unmatched_staff").select_related("school")
    )
    no_ssa = open_issues().filter(issue_type="no_ssa").select_related("school")
    unmatched_ssa_count = UnmatchedSSARecord.objects.filter(
        status__in=["pending", "hold"]
    ).count()

    kpi_items = [
        render_precomputed_metric_item(
            "frontend_views_extended_views_clean_schools",
            str(clean_count),
            helper="Fully complete verified roster",
            icon="check",
            variant="success",
        ),
        render_precomputed_metric_item(
            "frontend_views_extended_views_needs_review",
            str(needs_review_count),
            helper="Minor operational gaps",
            icon="chat",
            variant="info",
        ),
        render_precomputed_metric_item(
            "frontend_views_extended_views_needs_cleanup",
            str(needs_cleanup_count),
            helper="Moderate gaps present",
            icon="warning",
            variant="warning",
        ),
        render_precomputed_metric_item(
            "frontend_views_extended_views_duplicate_risk",
            str(duplicate_risk_count),
            helper="Potential duplicate entries",
            icon="danger",
            variant="danger",
        ),
        render_precomputed_metric_item(
            "frontend_views_extended_views_missing_critical_data",
            str(missing_critical_count),
            helper="Missing owner/cluster info",
            icon="danger",
            variant="red",
        ),
    ]

    context = {
        "clean_count": clean_count,
        "needs_review_count": needs_review_count,
        "needs_cleanup_count": needs_cleanup_count,
        "duplicate_risk_count": duplicate_risk_count,
        "missing_critical_count": missing_critical_count,
        "kpi_strip_items": kpi_items,
        "missing_phone": missing_phone,
        "missing_contact": missing_contact,
        "missing_enrollment": missing_enrollment,
        "no_cluster": no_cluster,
        "unmatched_staff": unmatched_staff,
        "no_ssa": no_ssa,
        "unmatched_ssa_count": unmatched_ssa_count,
    }
    return render(request, "pages/admin/data_quality_center.html", context)


@require_page_permission("data_quality_center")
def data_quality_issue_action_view(request, issue_id):
    """Resolve or assign a single Data Quality Center issue.

    POST action=resolve -> writes status="resolved" + resolved_at (and claims
    assigned_to if nobody had it yet), audit-logged.
    POST action=assign  -> writes assigned_to=request.user.id, audit-logged.

    Returns the re-rendered row partial so the calling `hx-post` swaps the
    row in place (HTMX partial refresh) rather than reloading the page.
    Re-saving the owning School regenerates a fresh "open" issue if the
    underlying data problem is still present (see
    apps.schools.models.create_data_quality_issues) — resolving here is an
    explicit human acknowledgement, not a guarantee the data got fixed.
    """
    from django.http import HttpResponse, HttpResponseNotAllowed
    from apps.core.exceptions import BadRequest, NotFoundError
    from apps.schools.services import triage_data_quality_issue

    if request.method != "POST":
        return HttpResponseNotAllowed(["POST"])

    action = request.POST.get("action")
    assignee_name = None

    try:
        issue = triage_data_quality_issue(issue_id, action, request.user)
    except NotFoundError as exc:
        return HttpResponse(str(exc.detail), status=404)
    except BadRequest as exc:
        return HttpResponse(str(exc.detail), status=409)
    if action == "assign":
        assignee_name = getattr(request.user, "name", None)

    context = {"issue": issue, "assignee_name": assignee_name}
    return render(request, "partials/data_quality/issue_row.html", context)


#: The rules the Workflow & Automation Rules page lists, each enforced in
#: code (Go's internal/adminpanel reads the same list from rules.json).
WORKFLOW_RULES = [
    {
        "key": "clustered_before_planning",
        "label": "School must be clustered before planning",
    },
    {"key": "ssa_required", "label": "SSA required before planning"},
    {
        "key": "auto_budget_lines",
        "label": "Activity scheduling creates budget automatically",
    },
    {
        "key": "evidence_mandatory",
        "label": "Evidence attachment required before completion",
    },
    {
        "key": "sf_id_mandatory",
        "label": "Activity Salesforce ID required before IA verification",
    },
    {
        "key": "ia_before_accounts",
        "label": "IA verification required before Accounts clearance",
    },
]


@require_page_permission("workflow_rules")
def admin_workflow_rules_view(request):
    """Workflow rules reference panel.

    There is no WorkflowRule model — these rules are enforced directly in code
    (apps.core.rbac / apps.activities.closure_services / apps.core.permissions),
    not as toggleable DB rows. This is intentionally a read-only reference: it
    used to offer fake toggle switches that didn't persist anything anywhere;
    that's been removed so the page stops lying about being configurable.
    """
    context = {
        "rules": WORKFLOW_RULES,
    }
    return render(request, "pages/admin/workflow_rules.html", context)


def access_matrix_pages() -> list[dict]:
    """The routed pages the Page & Feature Access Matrix lists: every view
    wrapped in @require_page_permission, one per page key (the shortest-prefix
    route), by path. Go's internal/adminpanel reads the same list from
    rules.json."""
    from django.urls import get_resolver

    def _discover_pages(patterns, prefix=""):
        found = []
        for pattern in patterns:
            full = prefix + str(pattern.pattern)
            if hasattr(pattern, "url_patterns"):
                found.extend(_discover_pages(pattern.url_patterns, full))
            else:
                page_key = getattr(
                    getattr(pattern, "callback", None), "page_permission", None
                )
                if page_key:
                    found.append((page_key, full))
        return found

    # Dedupe by page key, keeping the first (shortest-prefix) route seen for
    # display purposes.
    pages_by_key = {}
    for page_key, path in _discover_pages(get_resolver().url_patterns):
        pages_by_key.setdefault(page_key, "/" + path.lstrip("/"))

    return [
        {"key": key, "name": _humanize_rbac_token(key), "path": path}
        for key, path in sorted(pages_by_key.items(), key=lambda kv: kv[1])
    ]


@require_page_permission("page_access_matrix")
def admin_page_access_matrix_view(request):
    """Matrix displaying user page routing permissions.

    Built entirely from real data: the routed pages are discovered by walking
    the URL config for views wrapped in @require_page_permission (same
    decorator enforcing access on every request — see apps.core.permissions),
    and every cell is a live call to
    RolePermissionService.can_view_page(user, page), the same function that
    actually gates the route. No page names, role lists, or grants are
    hand-typed here, mirroring how admin_roles_permissions_view above builds
    its matrix from the real RolePermission table.
    """
    from apps.core.rbac import EdifyRole
    from apps.core.permissions import RolePermissionService

    class _RoleProbe:
        """Minimal stand-in for a user — can_view_page only reads active_role."""

        is_authenticated = True

        def __init__(self, role):
            self.active_role = role

    pages = access_matrix_pages()
    roles = [r.value for r in EdifyRole]

    matrix = {
        p["name"]: {
            r: RolePermissionService.can_view_page(_RoleProbe(r), p["key"])
            for r in roles
        }
        for p in pages
    }

    context = {
        "roles": roles,
        "pages": pages,
        "matrix": matrix,
    }
    return render(request, "pages/admin/page_access_matrix.html", context)


@require_page_permission("region_district_setup")
def admin_region_district_setup_view(request):
    """District/Region management page.

    Also the CD/Admin's classification surface for Daily Visit Batch costing:
    every district needs a primary/secondary district_type before staff school
    visits there can be scheduled (see apps.daily_visit_batches). Secondary
    District Groups named here label nearby districts often visited together;
    they never limit which districts share a day.
    """
    from django.contrib import messages
    from apps.geography.models import (
        SecondaryDistrictGroup,
        SecondaryDistrictGroupMember,
    )

    regions = Region.objects.all().prefetch_related("districts")

    if request.method == "POST":
        action = request.POST.get("action", "create_district")

        if action == "classify_district":
            district_id = request.POST.get("district_id")
            district_type = request.POST.get("district_type")
            district = get_object_or_404(District, id=district_id)
            if district_type in ("primary", "secondary"):
                district.district_type = district_type
                district.save(update_fields=["district_type", "updated_at"])
                messages.success(
                    request, f"'{district.name}' classified as {district_type}."
                )

        elif action == "create_group":
            group_name = request.POST.get("group_name", "").strip()
            if group_name:
                SecondaryDistrictGroup.objects.get_or_create(name=group_name)
                messages.success(
                    request, f"Secondary District Group '{group_name}' created."
                )

        elif action == "add_group_member":
            group = get_object_or_404(
                SecondaryDistrictGroup, id=request.POST.get("group_id")
            )
            district = get_object_or_404(District, id=request.POST.get("district_id"))
            if district.district_type != "secondary":
                messages.error(
                    request,
                    f"'{district.name}' is not classified as secondary — classify it first.",
                )
            else:
                SecondaryDistrictGroupMember.objects.get_or_create(
                    group=group, district=district
                )
                messages.success(request, f"Added '{district.name}' to '{group.name}'.")

        elif action == "remove_group_member":
            SecondaryDistrictGroupMember.objects.filter(
                id=request.POST.get("member_id")
            ).delete()

        elif action == "approve_group":
            from apps.core.exceptions import BadRequest, NotFoundError
            from apps.geography.services import approve_secondary_district_group

            try:
                group = approve_secondary_district_group(
                    request.POST.get("group_id"), request.user
                )
            except (BadRequest, NotFoundError) as exc:
                messages.error(request, str(exc.detail))
                return redirect("/admin-panel/region-district-setup")
            messages.success(request, f"'{group.name}' approved.")

        else:
            district_name = request.POST.get("district_name")
            region_id = request.POST.get("region_id")
            if district_name and region_id:
                region = get_object_or_404(Region, id=region_id)
                District.objects.create(name=district_name, region=region)
                messages.success(
                    request,
                    f"Successfully created district '{district_name}' inside region '{region.name}'.",
                )

        return redirect("/admin-panel/region-district-setup")

    context = {
        "regions": regions,
        "secondary_groups": SecondaryDistrictGroup.objects.all().prefetch_related(
            "members__district"
        ),
        "secondary_districts": District.objects.filter(
            district_type="secondary"
        ).order_by("name"),
        "unclassified_count": District.objects.filter(
            district_type__isnull=True
        ).count(),
    }
    return render(request, "pages/admin/region_district_setup.html", context)


@require_page_permission("notifications_mgmt")
def admin_notifications_mgmt_view(request):
    """Notification management logs.

    Read-only log view. There used to be a POST "resend" action here, but
    apps.notifications has no send/resend/dispatch service — it only supports
    mark_read/mark_all_read/resolve on notifications a user already has. The
    fake resend button (which just flashed a success message without sending
    anything) has been removed rather than pretend to resend.
    """
    from apps.notifications.models import Notification

    logs = list(Notification.objects.all().order_by("-created_at")[:50])
    from apps.activities.verification_analytics import _names

    _recipient_names = _names({log.recipient_id for log in logs})
    for log in logs:
        log.recipient_name = _recipient_names.get(log.recipient_id, log.recipient_id)

    context = {
        "logs": logs,
    }
    return render(request, "pages/admin/notifications_mgmt.html", context)


@require_page_permission("data_quality_center")
def duplicate_review_view(request):
    from apps.schools.models import DataQualityIssue
    from django.contrib import messages

    from apps.schools.data_quality import open_issues

    issues = open_issues().filter(issue_type="duplicate_risk").select_related("school")

    if request.method == "POST":
        issue_id = request.POST.get("issue_id")
        action = request.POST.get("action")
        issue = get_object_or_404(DataQualityIssue, id=issue_id) if issue_id else None

        if issue and action == "resolve_unique":
            school = issue.school
            school.duplicate_status = "not_duplicate"
            school.save()
            messages.success(
                request,
                f"School '{school.name}' marked as unique. Duplicate issue resolved.",
            )
            return redirect("/data-quality/duplicates")

    context = {
        "issues": issues,
    }
    return render(request, "pages/admin/duplicate_review.html", context)


@require_page_permission("data_quality_center")
def unmatched_ssa_queue_view(request):
    from apps.schools.models import School, UnmatchedSSARecord
    from django.contrib import messages
    from django.utils import timezone
    from apps.ssa import unmatched_service
    from apps.ssa.services import upload as upload_ssa
    from apps.core.exceptions import BadRequest, NotFoundError

    def record_matched_ssa(rec, school):
        """Send unmatched-row resolution through the canonical SSA writer.

        This path formerly constructed ``SsaRecord`` / ``SsaScore`` rows in
        the view, which skipped score completeness, provenance, current-FY
        readiness recomputation and timezone normalisation.  Resolution is
        now an ordinary staff SSA upload with the original unmatched date and
        scores, so it agrees with every other SSA source.
        """
        return upload_ssa(
            {
                "schoolId": school.school_id,
                "dateOfSsa": rec.date_of_ssa or timezone.now().isoformat(),
                "scores": [
                    {"intervention": intervention, "score": score}
                    for intervention, score in (rec.scores or {}).items()
                ],
                # Keyed by whoever resolves the row, and pending until a
                # different verifier confirms it (IA review, 2026-09-13).
                "collectorType": "ia"
                if request.user.active_role == "ImpactAssessment"
                else "staff",
            },
            request.user,
        )

    # Country-bound (IA review, 2026-09-13): unmatched rows are placed in the
    # country of whoever uploaded their batch (else of the suggested school),
    # matches go only to schools in the reader's reach, and a new school is
    # filed only under a district of the reader's country.
    from apps.analytics.ia_collection import unmatched_rows_in_reach
    from apps.core.scoping import country_bound, resolve_user_scope

    scope = resolve_user_scope(request.user)
    in_reach = unmatched_rows_in_reach(request.user, statuses=None)

    if request.method == "POST":
        record_id = request.POST.get("record_id")
        action = request.POST.get("action")
        rec = get_object_or_404(
            UnmatchedSSARecord.objects.filter(id__in=in_reach.values("id")),
            id=record_id,
        )

        if action == "match":
            school_pk = request.POST.get("school_id")
            school = get_scoped_object_or_404(
                School, request.user, id=school_pk, deleted_at__isnull=True
            )

            try:
                from apps.ssa.unmatched_service import transition_unmatched_record

                transition_unmatched_record(
                    rec.id,
                    "matched",
                    request.user,
                    on_match=lambda locked: record_matched_ssa(locked, school),
                )
            except (BadRequest, NotFoundError) as exc:
                messages.error(request, f"Cannot match SSA record: {exc}")
                return redirect("/ssa/unmatched")

            messages.success(
                request, f"Successfully matched SSA report to '{school.name}'."
            )
            return redirect("/ssa/unmatched")

        elif action == "create_school":
            # Extract and create a new school record
            school_id_numeric = "".join(c for c in rec.school_id if c.isdigit())
            if not school_id_numeric:
                messages.error(
                    request,
                    "Cannot create school: raw school ID must contain numeric digits.",
                )
                return redirect("/ssa/unmatched")

            from apps.geography.models import District

            # Lookup district by name — never fall back to an arbitrary
            # District/Region row: on a sparse database that silently filed
            # the school under whichever district happened to sort first
            # (or null geography on an empty one), corrupting the directory.
            district_obj = None
            if rec.district_raw:
                districts = District.objects.filter(name__icontains=rec.district_raw)
                if country_bound(scope):
                    districts = districts.filter(region__country=scope.country)
                district_obj = districts.first()
            if not district_obj:
                messages.error(
                    request,
                    f"Cannot create school: district '{rec.district_raw or '—'}' "
                    "does not match any District in the directory. Create or "
                    "correct the district first, then retry.",
                )
                return redirect("/ssa/unmatched")

            region_obj = district_obj.region

            # A failed canonical SSA validation must not leave behind a
            # seemingly-onboarded school with no valid baseline record.
            try:
                from apps.ssa.unmatched_service import transition_unmatched_record

                def create_and_import(locked_record):
                    school = School.objects.create(
                        school_id=school_id_numeric,
                        name=locked_record.school_name_raw
                        or f"School {school_id_numeric}",
                        district=district_obj,
                        region=region_obj,
                        school_type="client",
                        current_fy_ssa_status="not_done",
                    )
                    record_matched_ssa(locked_record, school)
                    return school

                _record, school = transition_unmatched_record(
                    rec.id,
                    "matched",
                    request.user,
                    on_match=create_and_import,
                )
            except (BadRequest, NotFoundError) as exc:
                messages.error(request, f"Cannot create school from SSA record: {exc}")
                return redirect("/ssa/unmatched")

            messages.success(
                request, f"Successfully created school '{school.name}' and matched SSA."
            )
            return redirect("/ssa/unmatched")

        elif action == "hold":
            from apps.ssa.unmatched_service import transition_unmatched_record

            try:
                transition_unmatched_record(rec.id, "hold", request.user)
            except (BadRequest, NotFoundError) as exc:
                messages.error(request, f"Cannot hold SSA record: {exc}")
                return redirect("/ssa/unmatched")
            messages.info(request, "Unmatched SSA record held for review.")
            return redirect("/ssa/unmatched")

        elif action == "ignore":
            from apps.ssa.unmatched_service import transition_unmatched_record

            try:
                transition_unmatched_record(rec.id, "ignored", request.user)
            except (BadRequest, NotFoundError) as exc:
                messages.error(request, f"Cannot ignore SSA record: {exc}")
                return redirect("/ssa/unmatched")
            messages.info(request, "Unmatched SSA record marked as ignored.")
            return redirect("/ssa/unmatched")

    # Suggested matches are computed ONCE at upload time (apps.ssa
    # .unmatched_service.compute_suggested_match, called from
    # apps.ssa.upload_service.import_ssa_batch) and stored on
    # UnmatchedSSARecord.suggested_school/match_confidence — no per-row
    # matching query here, just select_related (see get_unmatched_queue).
    filters = {
        "status": request.GET.get("status", ""),
        "batch": request.GET.get("batch", ""),
        "district": request.GET.get("district", ""),
        "school_id": request.GET.get("school_id", ""),
        "min_confidence": request.GET.get("min_confidence", ""),
        "date_from": request.GET.get("date_from", ""),
        "date_to": request.GET.get("date_to", ""),
    }
    try:
        page_number = int(request.GET.get("page", 1))
    except (TypeError, ValueError):
        page_number = 1

    records_page = unmatched_service.get_unmatched_queue(
        filters, page=page_number, base=in_reach
    )
    from apps.core.scoping import school_queryset

    reachable = school_queryset(scope)
    schools_list = (
        reachable.order_by("name") if reachable is not None else active_schools().none()
    )

    context = {
        "records_page": records_page,
        "records": records_page.object_list,
        "schools": schools_list,
        "filters": filters,
        "batch_options": unmatched_service.batch_options(base=in_reach),
        "status_choices": UnmatchedSSARecord.STATUSES,
    }
    return render(request, "pages/admin/unmatched_ssa_queue.html", context)


@require_page_permission("project_monitoring")
def project_monitoring_view(request):
    """Following a Special Project school by school.

    Owner, 2026-09-21 and 2026-09-24: every school the reader put into a
    project, grouped by project — whether it is planned (by the coordinator,
    or handed to a partner and scheduled by them), whether the work happened,
    and whether its focus SSA interventions moved. Everyone but the Project
    Coordinator reads; the coordinator also gets the controls they hold on
    Project Planning (schedule, assign to a partner) and the two decisions on
    partner work (withdraw or reassign, resolve a hand-back), which open
    drawers served by their own routes and are checked there and by the
    services behind them. The enrolment lens (apps.projects.monitoring)
    decides what each reader sees.
    """
    from django.http import HttpResponseNotAllowed

    from apps.projects import monitoring

    # Nothing here writes — the coordinator's controls open drawers served by
    # their own routes — so a POST is refused rather than quietly rendering as
    # though it had done something.
    if request.method != "GET":
        return HttpResponseNotAllowed(["GET"])

    fy = _monitoring_fy(request)
    selected_project = (request.GET.get("project") or "").strip()
    stages = dict(monitoring.STAGE_FILTERS)
    requested_stage = (request.GET.get("stage") or "").strip()
    selected_stage = requested_stage if requested_stage in stages else ""

    # One project a tab (owner, 2026-10-02: "the project assigned schools on
    # the project monitoring should be organized in tabs with each project in
    # its tab"). The projects used to sit one card under another, behind a
    # Project drop-down. Every project the reader may watch is read once, for
    # the strip and its counts; the open tab's card is the one drawn, and the
    # first project opens when none is asked for. The stage filter narrows
    # school rows, never projects, so every project keeps its tab.
    # The column filters (district, partner, training, purpose, activity
    # status) narrow the same rows the stage does, and travel with every link
    # that keeps the page's filters: the tabs, the exports, the refresh.
    picks = monitoring.row_picks(request.GET)
    result = monitoring.project_monitoring(
        request.user, fy=fy, stage=selected_stage, picks=picks
    )
    project_ids = [row.id for row in result.rows]
    if selected_project not in project_ids:
        selected_project = project_ids[0] if project_ids else ""
    project_tabs = [
        {
            "key": row.id,
            "label": row.name,
            "count": len(row.school_rows),
            "is_active": row.id == selected_project,
        }
        for row in result.rows
    ]
    return render(
        request,
        "pages/projects/monitoring.html",
        {
            "result": result,
            "rows": [row for row in result.rows if row.id == selected_project],
            "project_tabs": project_tabs,
            "selected_project": selected_project,
            "selected_stage": selected_stage,
            "monitor_fields": _project_monitoring_filters(
                monitoring.row_filter_options(result, picks),
                selected_stage,
                fy,
            ),
            "filter_query": urlencode(picks),
            # Clear takes the filters off and keeps the open project and year.
            "filter_reset_url": (
                "/projects/monitoring?"
                + urlencode({"project": selected_project, "fy": fy})
                if selected_stage or picks
                else ""
            ),
            "workload": _own_workload(request, fy),
            "fy": fy,
            # The country's projects as flat, exportable tables, for whoever
            # reads Country Planning Oversight (Impact Assessment, the
            # Country Director).
            "consolidated_tables_url": (
                f"/country-planning-oversight/table/projects?fy={fy}"
                if RolePermissionService.can_view_page(
                    request.user, "country_planning_oversight"
                )
                else ""
            ),
            "can_export": RolePermissionService.can_export(request.user, request.path),
        },
    )


def _project_monitoring_filters(column_filters, selected_stage, fy) -> list[dict]:
    """Project Monitoring's filter row, in the order it is read: where the
    schools are, where they stand, which year, then the table's other
    columns. A narrow screen folds the tail behind More filters, so the
    filters reached for most come first (owner, 2026-10-05: "add all other
    relevant filters like district")."""
    from apps.core.fy import fy_options
    from apps.projects import monitoring

    district, *others = column_filters
    return [
        district,
        {
            "key": "stage",
            "label": "School stage",
            "selected": selected_stage,
            "options": list(monitoring.STAGE_FILTERS),
        },
        {
            "key": "fy",
            "label": "Fiscal year",
            "selected": str(fy),
            "options": [(str(option), f"FY {option}") for option in fy_options()],
        },
        *others,
    ]


def _monitoring_fy(request) -> str:
    """The fiscal year Project Monitoring reads: the one asked for, if the FY
    selector offers it, else the operational year."""
    from apps.core.fy import fy_options, get_operational_fy

    requested = (request.GET.get("fy") or "").strip()
    return requested if requested in fy_options() else get_operational_fy()


@require_page_permission("project_monitoring")
def project_monitoring_school_view(request):
    """One school's project work, read only — the row's View drawer.

    Rebuilt through the page's own lens (``monitoring.find_school_row``), so a
    CCEO or Programme Lead opens only a school they added, and an enrolment id
    belonging to anyone else's school resolves to nothing.
    """
    from apps.projects import monitoring

    fy = _monitoring_fy(request)
    project, row = monitoring.find_school_row(
        request.user, (request.GET.get("enrolment") or "").strip(), fy=fy
    )
    if row is None:
        return render(
            request,
            "partials/projects/monitoring_school_drawer.html",
            {"row": None},
            status=404,
        )
    return render(
        request,
        "partials/projects/monitoring_school_drawer.html",
        {
            "row": row,
            "project": project,
            "controls": monitoring.controls_project_work(request.user),
            "drawer_size": "md",
        },
    )


def _coordinated_handover(user, handover_id: str):
    """The project partner handover this Project Coordinator decides on.

    Checked on the record rather than trusted from the URL: the reader must be
    a Project Coordinator and the handover must carry a project they run
    (apps.projects.authority). The withdrawal and resolve services check the
    same rule again.
    """
    from apps.partners.models import PartnerAssignment
    from apps.projects.authority import directs_project_work
    from apps.projects.monitoring import controls_project_work

    handover_id = (handover_id or "").strip()
    if not handover_id or not controls_project_work(user):
        return None
    handover = (
        PartnerAssignment.objects.select_related("project", "school", "partner")
        .filter(id=handover_id)
        .first()
    )
    if handover is None or not handover.project_id:
        return None
    if not directs_project_work(user, handover.project_id):
        return None
    return handover


def _awaits_coordinator_decision(handover) -> bool:
    """Project work handed back to staff with nothing decided yet. A
    withdrawal records its own decision when it takes effect, so a second one
    here could only duplicate it."""
    from apps.partners.models import PartnerAssignment

    return bool(
        handover is not None
        and handover.status == PartnerAssignment.STATUS_RETURNED_TO_STAFF
        and handover.resolved_at is None
    )


def _replacement_partners(handover) -> list[dict]:
    """Partners who can take the work instead: active, not on hold, and not
    the one it is being taken from."""
    from apps.partners.services import assignable_partners

    return [
        {"id": partner.id, "name": partner.name}
        for partner in assignable_partners().exclude(id=handover.partner_id)[:200]
    ]


def _monitoring_decision_response(request, message: str):
    """A recorded decision: close the drawer and redraw the page, so the row
    reads its new status at once. A plain post returns to the page."""
    if request.headers.get("HX-Request") == "true":
        from django.utils.html import escape

        response = HttpResponse(
            f'<p class="pill pill-success" role="status">{escape(message)}</p>'
        )
        response["HX-Trigger"] = "close-drawer"
        response["HX-Refresh"] = "true"
        return response
    messages.success(request, message)
    return redirect("/projects/monitoring")


@require_page_permission("project_monitoring")
def project_monitoring_withdraw_view(request):
    """Withdraw a project school's work from its partner, or reassign it.

    Owner, 2026-09-24: "the project coordinator can withdraw from the partner
    they assigned to and reassign to another partner." The same governed
    withdrawal Partner Monitoring uses — its preview, its reasons and its
    state-decided action — posted to this page's route, offered to the Project
    Coordinator who runs the project and nobody else.
    """
    from apps.partners import withdrawal_service
    from apps.partners.withdrawal_models import (
        WithdrawalDisposition,
        WithdrawalReason,
    )
    from apps.planning.partner_oversight_service import build_item_by_assignment

    handover = _coordinated_handover(request.user, request.GET.get("handover"))
    if handover is None:
        return render(
            request,
            "partials/oversight/withdrawal_drawer.html",
            {"preview": None},
            status=404,
        )
    # Project work returns to the coordinator's own planning, not a CCEO's.
    dispositions = [
        (
            value,
            "Return to Project Planning"
            if value == WithdrawalDisposition.RETURN_TO_PLANNING
            else label,
        )
        for value, label in WithdrawalDisposition.choices
    ]
    return render(
        request,
        "partials/oversight/withdrawal_drawer.html",
        {
            "preview": withdrawal_service.preview(request.user, handover.id),
            "item": build_item_by_assignment(handover.id),
            "reasons": WithdrawalReason.choices,
            "dispositions": dispositions,
            "partners": _replacement_partners(handover),
            "must_request": False,
            "submit_url": "/projects/monitoring/withdraw/submit",
        },
    )


@require_page_permission("project_monitoring")
@require_POST
def project_monitoring_withdraw_submit_view(request):
    """Record the coordinator's withdrawal through the withdrawal service,
    which decides the workflow from the record's state and checks the
    project's rule again."""
    from apps.core.exceptions import BadRequest, ConflictError, Forbidden, NotFoundError
    from apps.core.htmx_errors import error_fragment
    from apps.partners import withdrawal_service

    handover = _coordinated_handover(request.user, request.POST.get("assignment_id"))
    if handover is None:
        return error_fragment(
            Forbidden("That partner work is not in a project you coordinate."),
            status=403,
        )
    try:
        result = withdrawal_service.withdraw(
            handover.id,
            {
                "reason_category": request.POST.get("reason_category"),
                "partner_facing_reason": request.POST.get("partner_facing_reason"),
                "internal_note": request.POST.get("internal_note"),
                "disposition": request.POST.get("disposition"),
                "replacement_partner_id": request.POST.get("replacement_partner_id"),
            },
            request.user,
        )
    except (BadRequest, ConflictError, Forbidden, NotFoundError) as exc:
        return error_fragment(exc, status=400)
    return _monitoring_decision_response(
        request, f"{result.get_kind_display()} — {result.get_state_display()}."
    )


@require_page_permission("project_monitoring")
def project_monitoring_resolve_view(request):
    """Decide what happens to project work its partner handed back:
    another partner, the coordinator's own delivery, or close the support."""
    from apps.core.permissions import has_permission
    from apps.core.rbac import Permission
    from apps.partners.models import PartnerAssignment
    from apps.planning.partner_oversight_service import build_item_by_assignment

    handover = _coordinated_handover(request.user, request.GET.get("handover"))
    if not _awaits_coordinator_decision(handover):
        return render(
            request,
            "partials/oversight/resolve_return_drawer.html",
            {"item": None},
            status=404,
        )
    can_reassign = has_permission(
        request.user, Permission.PARTNER_ASSIGNMENT_REASSIGN.value
    )
    return render(
        request,
        "partials/oversight/resolve_return_drawer.html",
        {
            "item": build_item_by_assignment(handover.id),
            "drawer_size": "md",
            "can_reassign": can_reassign,
            "partners": _replacement_partners(handover) if can_reassign else [],
            "resolutions": PartnerAssignment.RESOLUTION_CHOICES,
            "submit_url": "/projects/monitoring/resolve/submit",
        },
    )


@require_page_permission("project_monitoring")
@require_POST
def project_monitoring_resolve_submit_view(request):
    from apps.core.exceptions import BadRequest, ConflictError, Forbidden, NotFoundError
    from apps.core.htmx_errors import error_fragment
    from apps.partners.services import resolve_returned_assignment

    handover = _coordinated_handover(request.user, request.POST.get("assignment_id"))
    if handover is None:
        return error_fragment(
            Forbidden("That partner work is not in a project you coordinate."),
            status=403,
        )
    if not _awaits_coordinator_decision(handover):
        return error_fragment(
            BadRequest(
                "This work is not waiting on a decision: what happens next "
                "has already been recorded."
            ),
            status=400,
        )
    try:
        result = resolve_returned_assignment(
            handover.id,
            {
                "resolution": request.POST.get("resolution"),
                "partner_id": request.POST.get("partner_id"),
                "note": request.POST.get("note"),
            },
            request.user,
        )
    except (BadRequest, ConflictError, Forbidden, NotFoundError) as exc:
        return error_fragment(exc, status=400)
    return _monitoring_decision_response(
        request,
        "Decision recorded"
        + (" — reassigned." if result.get("replacementAssignmentId") else "."),
    )


def _own_workload(request, fy=None):
    """The reader's own visits against their 280 or 560, for a project page
    (``staff_plan.own_workload``); None for a role that plans no visits."""
    from apps.planning import staff_plan

    return staff_plan.own_workload_or_none(request.user, fy)
