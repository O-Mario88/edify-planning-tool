from apps.core.metrics import render_precomputed_metric_item
from apps.core.activity_types import COMPLETED_WORK_STATUSES
from urllib.parse import urlencode

from django.shortcuts import render, redirect
from django.db.models import Q
from django.http import HttpResponse
from django.utils import timezone
from datetime import timedelta
from django.contrib.auth.decorators import login_required
from django.views.decorators.http import require_POST

from apps.activities.models import Activity
from apps.command_center.planning_progress import (
    normalise_period as normalise_progress_period,
)
from apps.core.cards import render_card
from apps.core.clock import local_clock, local_day
from apps.core.navigation import get_user_role_slug
from apps.core.permissions import RolePermissionService, require_page_permission
from apps.core.enums import SsaIntervention
from apps.command_center.dashboard_service import DashboardMetricsService
from apps.core.activity_types import VISIT_TYPES
from apps.core.metrics import MetricValue, render_kpi_item
from apps.frontend.views.dashboard_view_state import (
    dashboard_view_tabs,
    remember_dashboard_view,
    resolve_dashboard_view,
)


def _export_hr_dashboard(data, *, fy, country, department, excel):
    """Export the dashboard's figures as they were computed for this viewer.

    Aggregates only: the file carries counts per section and per country, never
    a named person, because a file leaves the platform's access rules behind.
    The page's Export button asks for the Excel workbook (owner, 2026-09-27:
    "It should be export in excel not csv"); ``?export=csv`` still answers CSV.
    """
    rows = []
    # The Context column reports the scope actually applied, never the scope
    # requested: the figures behind it once were organisation-wide.
    context = " · ".join(
        value for value in (data.get("scope_label", ""), f"FY {fy}") if value
    )
    for item in data.get("kpi_strip_items", []):
        rows.append(
            ["People pulse", item.get("label", ""), item.get("value", ""), context]
        )
    for row in data.get("workforce_by_country", []):
        where = f"{context} · {row['country']}"
        for label, key in (
            ("Headcount", "headcount"),
            ("Joiners this FY", "joiners"),
            ("Leavers this FY", "leavers"),
            ("Voluntary exits this FY", "voluntary"),
            ("Turnover this FY (%)", "turnover"),
            ("Leaving soon", "leaving_soon"),
        ):
            value = row.get(key)
            rows.append(
                ["Staffing by country", label, "" if value is None else value, where]
            )
    for stage in data.get("recruitment_funnel", []):
        rows.append(["Recruitment pipeline", stage["stage"], stage["count"], context])
    for stage in data.get("performance", {}).get("stages", []):
        rows.append(["Review cycle", stage["label"], stage["count"], context])
    for row in data.get("motivation_rows", []):
        where = f"{context} · {row['country']}"
        morale = row.get("morale") or {}
        for label, value in (
            ("Morale score (of 5)", morale.get("score", "")),
            ("Sick-leave days this FY", row["sick_days"]),
            ("Open grievances and disputes", row["grievances"]),
            ("Open disciplinary matters", row["disciplinary"]),
            ("Open safety incidents", row["safety_open"]),
            ("Recognitions this FY", row["recognitions"]),
        ):
            rows.append(["Wellbeing by country", label, value, where])
    for row in data.get("compliance_status", []):
        where = f"{context} · {row['country']}"
        for label in ("compliant", "due_soon", "expired", "missing"):
            rows.append(
                [
                    "Employment compliance",
                    f"{row['requirement']}: {label.replace('_', ' ')}",
                    row[label],
                    where,
                ]
            )
    stem = f"hr_director_dashboard_fy{fy}"
    headers = ["Section", "Metric", "Value", "Context"]
    if excel:
        from apps.core.excel import workbook_response

        return workbook_response(
            f"{stem}.xlsx",
            [{"title": "HR dashboard", "headers": headers, "rows": rows}],
        )
    response = HttpResponse(content_type="text/csv")
    response["Content-Disposition"] = f'attachment; filename="{stem}.csv"'
    from apps.core.excel import safe_csv_writer

    writer = safe_csv_writer(response)
    writer.writerow(headers)
    writer.writerows(rows)
    return response


# Activity-type groupings shared by the agenda-building helpers below.
_VISIT_TYPES = {
    "school_visit",
    "follow_up_visit",
    "coaching_visit",
    "core_visit",
    "core_assessment_visit",
    "baseline_ssa_visit",
    "school_visit_ssa_collection",
    "in_school_support",
    "donor_visit",
    "story_gathering_visit",
    "school_invitation",
    "social_visit",
    "training_follow_up_visit",
    "in_school_coaching_visit",
}
_TRAINING_TYPES = {
    "training",
    "in_school_training",
    "school_improvement_training",
    "cluster_training",
    "cluster_training_ssa_collection",
    "core_training",
}
_MEETING_TYPES = {"cluster_meeting", "cluster_meeting_ssa_review"}
_SSA_TYPES = {"ssa_activity", "partner_ssa_collection"}
_PARTNER_TYPES = {"partner_activity"}
_PROJECT_TYPES = {"project_activity"}


def _agenda_icon(activity_type):
    """Inline SVG line icon per activity family (1em, currentColor — scales
    with the surrounding text and adapts to theme)."""
    from django.utils.safestring import mark_safe

    def svg(path):
        # Every call site below passes an SVG path literal defined in this
        # function. No caller-supplied value, and no request data, ever
        # reaches this string — `activity_type` is only ever compared, never
        # interpolated. Suppressed unqualified because B308 is a blacklist
        # check and ignores a test-id list.
        return mark_safe(  # nosec B308 B703
            '<svg class="inline-block h-[1em] w-[1em] align-[-0.12em]" fill="none" '
            'viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.9" '
            f'aria-hidden="true">{path}</svg>'
        )

    if activity_type in _VISIT_TYPES:
        return svg(
            '<path stroke-linecap="round" stroke-linejoin="round" d="M12 14l9-5-9-5-9 5 9 5zm0 0v7m-5-4v4a5 5 0 0010 0v-4"/>'
        )
    if activity_type in _TRAINING_TYPES:
        return svg(
            '<path stroke-linecap="round" stroke-linejoin="round" d="M12 6.3C10.5 5.3 8.6 5 6.5 5c-1.1 0-2.2.1-3.2.4v13c1-.3 2.1-.4 3.2-.4 2.1 0 4 .3 5.5 1.3 1.5-1 3.4-1.3 5.5-1.3 1.1 0 2.2.1 3.2.4v-13c-1-.3-2.1-.4-3.2-.4-2.1 0-4 .3-5.5 1.3zm0 0V19"/>'
        )
    if activity_type in _MEETING_TYPES:
        return svg(
            '<path stroke-linecap="round" stroke-linejoin="round" d="M17 20h5v-2a4 4 0 00-3-3.87M9 20H4v-2a4 4 0 013-3.87m6-1.13a4 4 0 10-4-4 4 4 0 004 4zm6-2a3 3 0 10-2-5.24"/>'
        )
    if activity_type in _SSA_TYPES:
        return svg(
            '<path stroke-linecap="round" stroke-linejoin="round" d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2"/>'
        )
    if activity_type in _PARTNER_TYPES:
        return svg(
            '<path stroke-linecap="round" stroke-linejoin="round" d="M17 20h5v-2a4 4 0 00-3-3.87M9 20H4v-2a4 4 0 013-3.87m6-1.13a4 4 0 10-4-4 4 4 0 004 4zm6-2a3 3 0 10-2-5.24"/>'
        )
    if activity_type in _PROJECT_TYPES:
        return svg(
            '<path stroke-linecap="round" stroke-linejoin="round" d="M12 21a9 9 0 100-18 9 9 0 000 18zm0-4a5 5 0 100-10 5 5 0 000 10zm0-3a2 2 0 100-4 2 2 0 000 4z"/>'
        )
    return svg(
        '<path stroke-linecap="round" stroke-linejoin="round" d="M9 12h6m-6 4h6m2 5H7a2 2 0 01-2-2V5a2 2 0 012-2h5.6L18 7.4V19a2 2 0 01-2 2z"/>'
    )


def _agenda_status_pill(activity, today):
    """Completed once the work is done (verified work included: it used to
    read "Overdue" the day after its date), In Progress from the moment it is
    started until it is verified, Overdue only for work not yet started whose
    date has passed."""
    from apps.core.activity_types import (
        NOT_STARTED_ACTIVITY_STATUSES,
        UNDER_WAY_ACTIVITY_STATUSES,
    )

    if activity.status in COMPLETED_WORK_STATUSES:
        return "Completed", "bg-emerald-50 text-emerald-700 border-emerald-200"
    if activity.status in UNDER_WAY_ACTIVITY_STATUSES:
        return "In Progress", "bg-amber-50 text-amber-700 border-amber-200"
    if (
        activity.planned_date
        and activity.planned_date < today
        and activity.status in NOT_STARTED_ACTIVITY_STATUSES
    ):
        return "Overdue", "bg-rose-50 text-rose-700 border-rose-200"
    return "Planned", "bg-slate-50 text-slate-500 border-slate-200"


def _agenda_title_and_location(activity):
    """Real title/location strings sourced from the activity's actual school/cluster."""
    title_base = activity.get_activity_type_display()
    if activity.school_id and activity.school:
        title = f"{title_base} — {activity.school.name}"
        district_name = (
            activity.school.district.name if activity.school.district_id else None
        )
        location = (
            f"{activity.school.name} &bull; {district_name} District"
            if district_name
            else activity.school.name
        )
        short_location = (
            f"{district_name} District" if district_name else activity.school.name
        )
    elif activity.cluster_id and activity.cluster:
        title = f"{title_base} — {activity.cluster.name} Cluster"
        district_name = (
            activity.cluster.district.name if activity.cluster.district_id else None
        )
        location = (
            f"{activity.cluster.name} Cluster &bull; {district_name} District"
            if district_name
            else f"{activity.cluster.name} Cluster"
        )
        short_location = (
            f"{district_name} District"
            if district_name
            else f"{activity.cluster.name} Cluster"
        )
    else:
        title = title_base
        location = "Field Activity"
        short_location = "Field Activity"
    return title, location, short_location


def _pl_map_context(user, fy, filters) -> dict:
    """The district table under the Program Lead's map: the same district
    performance rows PL Analytics shows, with each district's region."""
    from apps.analytics.pl_analytics_service import PLAnalyticsService, resolve_pl_scope
    from apps.geography.models import District

    pls = resolve_pl_scope(user, filters)
    rows = list(
        PLAnalyticsService.district_performance(pls, fy, None, filters).get("rows")
        or []
    )
    regions = {
        d["id"]: d["region__name"]
        for d in District.objects.filter(
            id__in=[r["id"] for r in rows if r.get("id")]
        ).values("id", "region__name")
    }
    table_rows = [{**r, "region": regions.get(r.get("id"))} for r in rows]
    table_rows.sort(
        key=lambda r: (
            r.get("pct") if r.get("pct") is not None else -1,
            r.get("name") or "",
        )
    )
    return {"pl_map_rows": table_rows}


def _cceo_week(request, user, *, past_due_total: int | None = None) -> dict:
    """The officer's This Week (apps.analytics.pl_week_service, solo). The
    page passes the past-due count it has already read."""
    from apps.analytics.pl_week_service import build_week
    from apps.core.fy import get_operational_fy

    return build_week(
        user,
        fy=get_operational_fy(),
        who=(request.GET.get("who") or "").strip(),
        week=request.GET.get("week"),
        solo=True,
        past_due_total=past_due_total,
        show=request.GET.get("show", ""),
    )


def _program_lead_dashboard(request, avatar_initials: str):
    """The Program Lead dashboard.

    A fixed team pulse strip above one view at a time: This Week (the default,
    owner 2026-09-26 — what the lead and their CCEOs are working on this week,
    one tab per person, and the partners' week), Map, Priorities, Team,
    Coaching, Programmes or Collaboration, one per responsibility in the role
    description (owner, 2026-09-13). The service builds only the fixed part and
    the chosen view; a tab click builds the view alone, and a click on one of
    the week's own tabs builds only the week. "operations", the old second
    view, still resolves from an explicit bookmark to Team, and "today" to the
    week's Me tab, where the lead's Today workbench now lives. Returning
    without a view always opens This Week, regardless of an older saved tab.
    """
    from apps.analytics.pl_dashboard_service import (
        DEFAULT_VIEW,
        TEAM_OVERSIGHT_URL,
        VIEW_ALIASES,
        VIEW_TABS,
        VIEWS,
        ProgramLeadDashboardService,
        normalise_view,
    )
    from apps.core.fy import fy_options, get_operational_fy

    user = request.user
    fy = (request.GET.get("fy") or "").strip()
    if fy not in fy_options():
        fy = get_operational_fy()
    raw_urgent_page = (request.GET.get("urgent_page") or "").strip()
    urgent_page = int(raw_urgent_page) if raw_urgent_page.isdigit() else 1
    asked, explicit = resolve_dashboard_view(
        request,
        role_key="pl",
        default=DEFAULT_VIEW,
        allowed=(*VIEWS, *VIEW_ALIASES),
        use_saved_view=False,
    )
    view = normalise_view(asked)
    # Explicit legacy bookmarks retain their Team destination.
    remember = explicit or asked != view
    hx_target = request.headers.get("HX-Target")
    week = None
    if view == "week":
        from apps.analytics.pl_week_service import ME, build_week

        # "today" (the /today redirect, "Open Today" notifications) meant the
        # lead's own day, which is the week's Me tab.
        who = (request.GET.get("who") or "").strip() or (ME if asked == "today" else "")
        week = build_week(
            user,
            fy=fy,
            who=who,
            week=request.GET.get("week"),
            show=request.GET.get("show", ""),
        )
        if hx_target == "pl-week-panel":
            # One of the week's own tabs or arrows: the panel alone.
            return render(
                request,
                "partials/dashboards/pl/week_panel.html",
                {"week": week, "fy": fy},
            )
    tab_swap = hx_target == "pl-dashboard-view-shell"
    data = ProgramLeadDashboardService.get_dashboard(
        user,
        fy=fy,
        view=view,
        urgent_page=urgent_page,
        include_fixed=not tab_swap,
    )
    attention = data.get("leadership_attention") or []
    first = attention[0] if attention else None
    from apps.frontend.views.dashboard_embed import PLANNING_MONITOR
    from apps.my_plan.past_due_service import get_past_due_dashboard_context

    # ?plans=own|team opens the overdue table on whose plans Home's row named.
    past_due_data = get_past_due_dashboard_context(
        user, scope=(request.GET.get("plans") or "").strip()
    )
    context = {
        **data,
        **past_due_data,
        "role": user.active_role,
        "user_name": user.name,
        "avatar_initials": avatar_initials,
        "fy": fy,
        "fy_options": fy_options(),
        "dashboard_view": view,
        "week": week,
        # Opened for one table (Home's Priority actions: ?plans= or a carried
        # monitor table): the team's past-due popup does not cover it.
        "opened_for_table": bool(
            past_due_data.get("past_due_scope")
            or request.GET.get(PLANNING_MONITOR.param)
        ),
        "mobile_status_label": f"Needs attention: {len(attention)}",
        # The phone opens on the most pressing thing the lead has to do; with
        # nothing waiting, on the team's plans.
        "mobile_primary_action": (
            {"label": first["action"], "url": first["url"]}
            if first
            else {
                "label": "Open Planning Oversight",
                "url": f"{TEAM_OVERSIGHT_URL}?fy={fy}",
            }
        ),
    }
    context["dashboard_tabs"] = dashboard_view_tabs(
        request,
        active=view,
        panel_id="pl-dashboard-view",
        view_template="partials/dashboards/pl/view.html",
        tabs=list(VIEW_TABS),
        keep=("fy",),
        values={"fy": fy},
    )
    if view == "map":
        from apps.analytics.country_map_context import country_map_context

        context.update(country_map_context(fy))
        context.update(_pl_map_context(user, fy, {}))
    if view == "week":
        # The Planning Monitor and the Staff Activity Log, carried on This
        # Week (owner, 2026-09-29). Each section fetches its page's fragment
        # after the week paints, on the filters a link carried for it.
        from apps.frontend.views import dashboard_embed

        context["pl_monitor_query"] = dashboard_embed.carried_query(
            request, dashboard_embed.PLANNING_MONITOR, fy=fy
        )
        context["pl_staff_activity_query"] = dashboard_embed.carried_query(
            request, dashboard_embed.STAFF_ACTIVITY
        )
    if tab_swap:
        response = render(
            request,
            "partials/dashboards/_view_tabs.html",
            {**context, "dashboard_tabs_inner": True},
        )
    elif request.headers.get("HX-Request") == "true":
        response = render(request, "partials/dashboards/pl/body.html", context)
    else:
        response = render(request, "pages/dashboards/pl.html", context)
    if remember:
        remember_dashboard_view(response, role_key="pl", view=view)
    return response


def _regional_lead_dashboard(request):
    """The Regional Programme Lead dashboard.

    Figures come from RegionalLeadDashboardService, which folds the same
    oversight rows Team Oversight lists; the KPI panel is the oversight page's
    own registered metrics, so the two pages cannot disagree.
    """
    from apps.analytics.rpl_dashboard_service import RegionalLeadDashboardService
    from apps.core.cache_utils import cached_role_dashboard
    from apps.core.fy import fy_options, get_operational_fy
    from apps.frontend.views.oversight_views import _kpi_items

    user = request.user
    fy = (request.GET.get("fy") or "").strip()
    if fy not in fy_options():
        fy = get_operational_fy()
    # The lead's own engagements and reports feed the rhythm, report and
    # training sections; keying the snapshot on their last change shows a
    # conversation just logged or a report just submitted at once, instead of
    # after the five-minute snapshot expires.
    from django.db.models import Max

    from apps.cce_leadership.models import RegionalCceReport, RegionalEngagement

    own_records = tuple(
        str(
            model.objects.filter(author_id=user.id).aggregate(last=Max("updated_at"))[
                "last"
            ]
        )
        for model in (RegionalEngagement, RegionalCceReport)
    )
    data = cached_role_dashboard(
        "rpl",
        user,
        (fy, *own_records),
        lambda: RegionalLeadDashboardService.get_dashboard(user, fy=fy),
    )
    countries = data["reach"]["countries"]
    if len(countries) == 1:
        reach_label = countries[0]
    elif countries:
        reach_label = f"{len(countries)} countries"
    else:
        reach_label = "No countries"
    first = (data["attention"] or [None])[0]
    names = (user.name or "").split()
    context = {
        **data,
        "role": user.active_role,
        "user_name": user.name,
        "avatar_initials": "".join(n[0].upper() for n in names[:2]) or "US",
        "fy_options": fy_options(),
        "reach_label": reach_label,
        "kpi_strip_items": _kpi_items(data["summary"], country=False, region=True),
        "mobile_primary_action": (
            {"label": first["action"], "url": first["url"]}
            if first
            else {
                "label": "Open Planning Oversight",
                "url": f"/team-planning-oversight/?fy={fy}",
            }
        ),
    }
    from apps.frontend.views.dashboard_view_state import (
        dashboard_view_tabs,
        remember_dashboard_view,
        resolve_dashboard_view,
    )

    selected_view, explicit = resolve_dashboard_view(
        request,
        role_key="rpl",
        default="overview",
        allowed=("overview", "coaching", "programmes", "reporting"),
    )
    context["dashboard_live"] = True
    context["dashboard_view"] = selected_view
    context["mobile_status_label"] = f"Needs attention: {len(data['attention'])}"
    context["dashboard_tabs"] = dashboard_view_tabs(
        request,
        active=selected_view,
        panel_id="rpl-dashboard-view",
        view_template="partials/dashboards/rpl/view.html",
        tabs=[
            ("overview", "Overview", "Regional programme priorities and progress"),
            ("coaching", "Coaching", "Coach Programme Leads and track follow-ups"),
            (
                "programmes",
                "Programmes",
                "Use school needs to guide training and evaluate delivery",
            ),
            (
                "reporting",
                "Reporting",
                "Prepare regional reports and review programme impact",
            ),
        ],
        keep=("fy",),
        values={"fy": fy},
    )
    if request.headers.get("HX-Target") == "rpl-dashboard-view-shell":
        response = render(
            request,
            "partials/dashboards/_view_tabs.html",
            {**context, "dashboard_tabs_inner": True},
        )
    else:
        response = render(request, "pages/dashboards/rpl.html", context)
    if explicit:
        remember_dashboard_view(response, role_key="rpl", view=selected_view)
    return response


def _cd_dashboard_ready(user, fy, month, view) -> bool:
    """Whether the CD dashboard's figures, and its map when the map is the
    view, are already built, so the page can render whole without waiting."""
    from apps.analytics.cd_dashboard_service import CDDashboardService
    from apps.analytics.country_map_context import country_map_ready

    if not CDDashboardService.is_ready(user, fy=fy, month=month, view=view):
        return False
    return view != "map" or country_map_ready(fy)


@require_page_permission("dashboard")
def dashboard_view(request):
    user = request.user
    role = user.active_role

    # The three redirects below need none of the page data, so they come first.
    # They used to sit under it, which meant an Accountant, IA or Partner
    # loading /dashboard paid for the full alerts + today + metrics build and
    # then threw all of it away on the way to another URL.
    if role == "Accountant":
        return redirect("/accounts")

    if role == "ImpactAssessment":
        return redirect("/ia/dashboard/")

    # The Country Director's dashboard is Country Oversight (owner,
    # 2026-09-28): planning coverage and execution & completion, with Who's
    # Online under the planning tab. The former command dashboard's Map and
    # Operations views still answer when a link names them, and the map has
    # its own page (/country-map/).
    if (
        role == "CountryDirector"
        and (request.GET.get("view") or "").strip().lower() not in ("map", "operations")
        and request.headers.get("HX-Request") != "true"
    ):
        return redirect("/country-planning-oversight/")

    # The Regional Programme Lead's home: the Regional Lead for
    # Christ-Centered Education's coaching and reporting view over their
    # region's country programmes (owner, 2026-09-12).
    if role == "RegionalProgramLead":
        return _regional_lead_dashboard(request)

    # The Regional Vice President's other officers work from their regional
    # workspace, which only the new platform serves (docs/migration/192). Here
    # their home is their own performance, never the country's admin cards.
    if role in ("AssociateCountryDirector", "RegionalEducationTechnologyLead", "OnlineTrainingCoordinator"):
        return redirect("/my-performance")

    if role in ("PartnerAdmin", "PartnerFieldOfficer"):
        # Partner logins have no StaffProfile/country-cluster scope, so the
        # generic internal-staff dashboard below (schools/clusters/team
        # targets) is meaningless to them. Send them to the existing
        # partner-scoped landing page (their org's today/upcoming activities)
        # instead of building a second parallel dashboard.
        return redirect("/partner/today")

    if role == "BusinessTransformationOfficer":
        # The governed loan dashboard is the operating cockpit for these
        # roles. Sending them through the generic Admin dashboard attempts to
        # render country-admin cards outside their authority and gives them no
        # useful MFI/loan workflow.
        return redirect("/business-transformation/overview")

    if role in ("MfiPartnerAdmin", "MfiLoanOfficer"):
        return redirect("/mfi-portal/dashboard")

    # Get user avatar initials
    names = user.name.split()
    avatar_initials = "".join([n[0].upper() for n in names[:2]]) if names else "US"

    if role == "CountryDirector":
        # Country Director Command Dashboard — the CD's national operating
        # cockpit (what must the CD act on today). Country-wide, oversight-only;
        # all section math reuses CDAnalyticsService so figures never diverge
        # from /analytics/country-director.
        from apps.analytics.cd_dashboard_service import CDDashboardService
        from apps.core.fy import fy_options, get_operational_fy

        fy = (request.GET.get("fy") or "").strip() or get_operational_fy()
        raw_month = (request.GET.get("month") or "").strip()
        month = int(raw_month) if raw_month.isdigit() else None
        dashboard_view, view_explicit = resolve_dashboard_view(
            request, role_key="cd", default="map"
        )
        # A cold dashboard takes seconds to build. Paint the header and
        # filters first and let the body fetch itself, as the filter form
        # already does (P-2, owner-approved 2026-09-25). A warm one renders
        # whole, exactly as before.
        is_htmx = request.headers.get("HX-Request") == "true"
        deferred_body = not is_htmx and not _cd_dashboard_ready(
            request.user, fy, month, dashboard_view
        )
        if deferred_body:
            data = {
                "fy": fy,
                "month": month,
                "scope_meta": CDDashboardService.scope_meta(
                    request.user, fy=fy, month=month
                ),
            }
        else:
            data = CDDashboardService.get_dashboard(
                request.user, fy=fy, month=month, view=dashboard_view
            )
        _fy_months = [
            "Oct",
            "Nov",
            "Dec",
            "Jan",
            "Feb",
            "Mar",
            "Apr",
            "May",
            "Jun",
            "Jul",
            "Aug",
            "Sep",
        ]
        context = {
            **data,
            "role": role,
            "user_name": user.name,
            "avatar_initials": avatar_initials,
            "fy_options": fy_options(),
            "month_options": [(str(i + 1), lbl) for i, lbl in enumerate(_fy_months)],
            "deferred_body": deferred_body,
            "mobile_primary_action": None
            if deferred_body
            else {
                # The most pressing card, wherever it is shown: the region
                # card lives on the Operations view, the rest above the tabs.
                "label": (
                    (
                        (data.get("region_attention") or [])
                        + (data.get("leadership_attention") or [])
                        or [{}]
                    )[0].get("action")
                    or "Open Country Profile"
                ),
                "url": (
                    (
                        (data.get("region_attention") or [])
                        + (data.get("leadership_attention") or [])
                        or [{}]
                    )[0].get("link")
                    or "/country-profile"
                ),
            },
        }
        context["dashboard_view"] = dashboard_view
        context["dashboard_tabs"] = dashboard_view_tabs(
            request,
            active=dashboard_view,
            panel_id="cd-dashboard-view",
            view_template="partials/dashboards/cd/view.html",
            tabs=[
                ("map", "Map", "The country shaded by delivery, backlog or money"),
                (
                    "operations",
                    "Operations",
                    "Performance, Program Leads, verification and risk",
                ),
            ],
        )
        if dashboard_view == "map" and not deferred_body:
            from apps.analytics.country_map_context import country_map_context

            context.update(country_map_context(fy))
        if request.headers.get("HX-Target") == "cd-dashboard-view-shell":
            response = render(
                request,
                "partials/dashboards/_view_tabs.html",
                {**context, "dashboard_tabs_inner": True},
            )
        elif is_htmx and request.GET.get("fill"):
            response = render(request, "partials/dashboards/cd/body_fill.html", context)
        elif is_htmx:
            response = render(request, "partials/dashboards/cd/body.html", context)
        else:
            response = render(request, "pages/dashboards/cd.html", context)
        if view_explicit:
            remember_dashboard_view(response, role_key="cd", view=dashboard_view)
        return response

    elif role == "Program Lead":
        # The Programme Lead's home, organised around the five
        # responsibilities of the role (owner, 2026-09-13).
        return _program_lead_dashboard(request, avatar_initials)

    elif role == "RegionalVicePresident":
        # RVP Dashboard — the regional approval cockpit: country monthly
        # budgets awaiting RVP decision, recent decisions, and a read-only
        # country oversight pulse (PL performance, regional SSA coverage).
        from apps.analytics.rvp_dashboard_service import RVPDashboardService
        from apps.core.fy import fy_options, get_operational_fy

        fy = (request.GET.get("fy") or "").strip() or get_operational_fy()
        data = RVPDashboardService.get_dashboard(request.user, fy=fy)
        context = {
            **data,
            "role": role,
            "user_name": user.name,
            "avatar_initials": avatar_initials,
            "fy_options": fy_options(),
            "mobile_primary_action": {
                "label": (
                    (data.get("attention") or [{}])[0].get("action")
                    or "Open executive reports"
                ),
                "url": "/rvp/approvals"
                if (data.get("attention") or [{}])[0].get("drill") == "approvals"
                else "/reports",
            },
        }
        dashboard_view, view_explicit = resolve_dashboard_view(
            request, role_key="rvp", default="map"
        )
        context["dashboard_view"] = dashboard_view
        context["dashboard_tabs"] = dashboard_view_tabs(
            request,
            active=dashboard_view,
            panel_id="rvp-dashboard-view",
            view_template="partials/dashboards/rvp/view.html",
            tabs=[
                ("map", "Map", "The country map and the region ranking"),
                (
                    "operations",
                    "Operations",
                    "Budgets, directors, projects, approvals and notes",
                ),
            ],
            keep=("fy",),
        )
        if dashboard_view == "map":
            from apps.analytics.country_map_context import country_map_context

            context.update(country_map_context(fy))
        if request.headers.get("HX-Target") == "rvp-dashboard-view-shell":
            response = render(
                request,
                "partials/dashboards/_view_tabs.html",
                {**context, "dashboard_tabs_inner": True},
            )
        else:
            response = render(request, "pages/dashboards/rvp.html", context)
        if view_explicit:
            remember_dashboard_view(response, role_key="rvp", view=dashboard_view)
        return response

    elif role == "HumanResources":
        # The Regional HR Director Dashboard (owner role description,
        # 2026-09-12): staffing and retention, performance and talent,
        # employee relations and wellbeing, policy and compliance, leave, pay
        # and benefits, all bounded by apps.hr.reach.
        from apps.accounts.hr_dashboard_service import HRDashboardService
        from apps.core.fy import fy_options, get_operational_fy

        fy = (request.GET.get("fy") or "").strip() or get_operational_fy()
        if fy not in fy_options():
            fy = get_operational_fy()
        options = HRDashboardService.filter_options(request.user)
        country = (request.GET.get("country") or "").strip() or None
        if country and country not in options["countries"]:
            country = None
        department = (request.GET.get("department") or "").strip() or None
        if department and department not in options["departments"]:
            department = None

        data = HRDashboardService.get_dashboard(
            request.user, fy=fy, country=country, department=department
        )
        export = (request.GET.get("export") or "").strip().lower()
        if export in {"csv", "xlsx", "excel"}:
            return _export_hr_dashboard(
                data,
                fy=fy,
                country=country,
                department=department,
                excel=export != "csv",
            )
        # The phone opening names the most serious matter, then the review
        # cycle, then the director's own queue.
        if data.get("attention"):
            first = data["attention"][0]
            mobile_action = {"label": first["action"], "url": first["url"]}
        elif data.get("reviews_due"):
            mobile_action = {
                "label": "Open performance reviews",
                "url": "/performance-reviews",
            }
        else:
            mobile_action = {"label": "Open HR Today", "url": "/hr-today"}
        context = {
            **data,
            "role": role,
            "user_name": user.name,
            "avatar_initials": avatar_initials,
            "fy": fy,
            "country": country,
            "department": department,
            "fy_options": fy_options(),
            "country_options": options["countries"],
            "department_options": options["departments"],
            "mobile_primary_action": mobile_action,
        }
        dashboard_view, view_explicit = resolve_dashboard_view(
            request,
            role_key="hr",
            default="operations",
            allowed=(
                "operations",
                "staffing",
                "talent",
                "wellbeing",
                "compliance",
                "rewards",
                "map",
            ),
        )
        context["dashboard_live"] = True
        context["mobile_status_label"] = f"Needs attention: {len(data['attention'])}"
        context["dashboard_view"] = dashboard_view
        context["dashboard_tabs"] = dashboard_view_tabs(
            request,
            active=dashboard_view,
            panel_id="hr-dashboard-view",
            view_template="partials/dashboards/hr/view.html",
            tabs=[
                (
                    "operations",
                    "Operations",
                    "Staffing, performance, relations, wellbeing and compliance",
                ),
                ("staffing", "Staffing", "Recruit, onboard and retain employees"),
                (
                    "talent",
                    "Talent",
                    "Performance reviews, recovery plans and professional development",
                ),
                ("wellbeing", "Wellbeing", "Employee relations, safety and morale"),
                ("compliance", "Compliance", "Policy and employment-law obligations"),
                ("rewards", "Pay & leave", "Leave, compensation and benefits"),
                ("map", "Map", "The country map and its distribution table"),
            ],
            keep=("fy", "country", "department"),
            values={"fy": fy, "country": country, "department": department},
        )
        if dashboard_view == "map":
            from apps.analytics.country_map_context import country_map_context
            from apps.core.fy import get_operational_fy

            context.update(
                country_map_context(context.get("fy") or get_operational_fy())
            )
        if request.headers.get("HX-Target") == "hr-dashboard-view-shell":
            response = render(
                request,
                "partials/dashboards/_view_tabs.html",
                {**context, "dashboard_tabs_inner": True},
            )
        elif request.headers.get("HX-Request") == "true":
            response = render(request, "partials/dashboards/hr/body.html", context)
        else:
            response = render(request, "pages/dashboards/hr.html", context)
        if view_explicit:
            remember_dashboard_view(response, role_key="hr", view=dashboard_view)
        return response

    elif role == "CCEO":
        # The officer's This Week (owner, 2026-09-26): the Programme Lead's
        # week in its solo mode — the officer's own overdue and due work,
        # their days, and the partners they assigned schools to. Its own tabs
        # and arrows ask for the panel alone, before the dashboard's reads.
        if request.headers.get("HX-Target") == "pl-week-panel":
            from apps.core.fy import get_operational_fy

            return render(
                request,
                "partials/dashboards/pl/week_panel.html",
                {"week": _cceo_week(request, user), "fy": get_operational_fy()},
            )
        # CCEO Field Officer Dashboard Context — all figures are scoped to
        # this CCEO's own activities/fund requests, no fabricated fallbacks.
        today = timezone.localdate()
        week_start = today - timedelta(days=today.weekday())
        week_end = week_start + timedelta(days=6)

        # Scope activities to this CCEO across both identifier spaces
        # (responsible_staff_id is stamped as either the StaffProfile or User
        # CUID) plus the partner work they monitor — matches the To-Do queue.
        from apps.core.scoping import resolve_user_scope
        from apps.core.fy import get_operational_fy

        _scope = resolve_user_scope(user)
        _owner_ids = [
            i for i in {*(_scope.staff_ids or []), user.staff_profile_id, user.id} if i
        ]
        cc_activities = Activity.objects.filter(deleted_at__isnull=True).filter(
            Q(responsible_staff_id__in=_owner_ids)
            | Q(monitored_by_staff_id__in=_owner_ids, delivery_type="partner")
        )

        # Owner-scoped urgent-school decision queue. It deliberately reuses
        # the same SSA/activity risk contract as the PL dashboard, then exposes
        # both valid CCEO responses: schedule direct support or hand it to a
        # partner. The drawers enforce object scope and permissions again.
        from apps.analytics.pl_analytics_service import PLScope

        _dashboard_fy = get_operational_fy()
        _risk_scope = PLScope(
            user=user,
            pl_staff_id=user.staff_profile_id,
            responsible_ids=set(_owner_ids),
            school_ids=list(_scope.own_school_ids),
            district_ids=list(_scope.district_ids),
            cluster_ids=list(_scope.cluster_ids),
        )
        # SSA-first, month-scoped, deduplicated — the canonical resolver.
        # risk_list ranked the whole portfolio and would happily label a
        # school "Financial Health — Critical" with no current verified SSA
        # at all; the card now answers only "among the schools planned THIS
        # MONTH, what needs me first", with No SSA outranking everything and
        # suppressing every intervention conclusion.
        from apps.planning.urgent_attention import monthly_urgent_schools

        _urgent = monthly_urgent_schools(user, fy=_dashboard_fy, limit=8)
        urgent_schools = [
            {
                "id": r["school_id"],
                "school_id": r["school_id"],
                "school": r["name"],
                "district": r["where"],
                "issue": r["label"],
                "severity": r["severity"],
                "issue_context": r.get("context") or "",
                "shipping_address": r.get("shipping_address") or "",
                "weakest_intervention": "",
                "weakest_intervention_code": "",
                "recommended_activity_label": r.get("planned") or "",
                "recommended_activity_type": "school_visit",
                "owner_kind": "pl",
                "owner_name": user.name,
                "action_label": r["action_label"],
                "action_url": r["action_url"],
                # Whether the action opens the scheduling drawer in place or
                # navigates. The planning actions used to link to the Planning
                # PAGE with a school_id it never reads, so "Schedule SSA"
                # landed the user on an unfiltered list with the school to find
                # again. schedule-modal is the endpoint that reads it.
                "action_mode": r.get("action_mode", "link"),
            }
            for r in _urgent["rows"]
        ]
        for row in urgent_schools:
            schedule_query = {
                "school_id": row["id"],
                "recommended_activity_type": row["recommended_activity_type"],
            }
            partner_query = {"school_id": row["id"]}
            if row["weakest_intervention_code"]:
                schedule_query["focus_intervention"] = row["weakest_intervention_code"]
                partner_query["focus_intervention"] = row["weakest_intervention_code"]
            row["schedule_url"] = (
                f"/planning/schedule-modal?{urlencode(schedule_query)}"
            )
            row["partner_url"] = (
                f"/planning/assign-partner-modal?{urlencode(partner_query)}"
            )

        # The four tiles split the person's live work, and each activity is
        # in exactly one (apps.core.activity_types): done; under way, from
        # the moment it is started until it is verified; not started and
        # still ahead; not started with its date passed. "Overdue" used to
        # be "date passed and not completed or closed", which counted work
        # already verified, and "Planned" every scheduled activity, the
        # overdue ones included, so the same activity sat in two tiles.
        from apps.core.activity_types import (
            NOT_STARTED_ACTIVITY_STATUSES,
            UNDER_WAY_ACTIVITY_STATUSES,
        )

        completed_cnt = cc_activities.filter(status__in=COMPLETED_WORK_STATUSES).count()
        in_progress_cnt = cc_activities.filter(
            status__in=UNDER_WAY_ACTIVITY_STATUSES
        ).count()
        not_started = cc_activities.filter(status__in=NOT_STARTED_ACTIVITY_STATUSES)
        overdue_cnt = not_started.filter(planned_date__lt=today).count()
        planned_cnt = not_started.exclude(planned_date__lt=today).count()

        # ── "This Week's Plan" — three real, actionable operating lists ────────
        _interv = dict(SsaIntervention.choices)
        from apps.my_plan.past_due_service import RETURNED_STATUSES

        CLUSTER_TYPES = CCEO_CLUSTER_TYPES
        DONE_STATUSES = CCEO_DONE_STATUSES

        # 1) Overdue From Last Week — uncompleted visits + cluster work now past
        #    due (combined into one list), each with a fix/reschedule action.
        overdue_last_week = []
        for a in (
            cc_activities.filter(
                planned_date__lt=today,
                planned_date__gte=today - timedelta(days=21),
            )
            .exclude(status__in=DONE_STATUSES)
            .select_related("school", "school__district", "cluster")
            .order_by("planned_date")[:8]
        ):
            if a.status == "in_progress":
                st, tone, lbl, url, primary = (
                    "Unsuccessful",
                    "warning",
                    "Complete",
                    f"/activities/{a.id}/complete",
                    True,
                )
            elif a.status in RETURNED_STATUSES:
                st, tone, lbl, url, primary = (
                    "Returned",
                    "danger",
                    "Complete",
                    f"/activities/{a.id}/complete",
                    True,
                )
            else:
                st, tone, lbl, url, primary = (
                    "Not Completed",
                    "danger",
                    "Reschedule",
                    f"/my-plan/{a.id}",
                    False,
                )
            overdue_last_week.append(
                {
                    "id": a.id,
                    # The row offers all three routes out of an overdue
                    # activity: finish it, move it, or talk about it. Complete
                    # and Reschedule are drawers; Discuss is the daily debrief
                    # carrying this activity in as its subject.
                    "complete_url": f"/activities/{a.id}/complete",
                    "reschedule_url": f"/my-plan/{a.id}/reschedule-drawer",
                    "discuss_url": f"/debriefs/submit?activity={a.id}",
                    "icon": _agenda_icon(a.activity_type),
                    "activity": a.get_activity_type_display(),
                    "where": a.school.name
                    if a.school_id
                    else (a.cluster.name if a.cluster_id else "—"),
                    "due": a.planned_date.strftime("%b %-d, %Y (%a)"),
                    "status": st,
                    "status_tone": tone,
                    "action_label": lbl,
                    "action_url": url,
                    "action_primary": primary,
                }
            )

        # 2) School Visits — schools scheduled for a visit this week.
        school_visits_week = []
        for a in (
            cc_activities.filter(
                planned_date__range=[today, week_end],
                activity_type__in=VISIT_TYPES,
                school__isnull=False,
            )
            .exclude(status__in=DONE_STATUSES)
            .select_related("school", "school__district")
            .order_by("planned_date")[:8]
        ):
            is_today = a.planned_date == today and a.status in (
                "scheduled",
                "rescheduled",
            )
            school_visits_week.append(
                {
                    "school_id": a.school_id,
                    "school": a.school.name,
                    "code": a.school.school_id,
                    "district": a.school.district.name if a.school.district_id else "—",
                    "purpose": a.activity_purpose_text or a.get_activity_type_display(),
                    "date": a.planned_date.strftime("%b %-d, %Y (%a)"),
                    "action_label": "Start Visit" if is_today else "View Details",
                    "action_url": f"/activities/{a.id}/start"
                    if is_today
                    else f"/my-plan/{a.id}",
                    "action_primary": is_today,
                }
            )

        # 3) Cluster Activities This Week — meetings + trainings combined.
        cluster_activities_week = []
        for a in (
            cc_activities.filter(
                planned_date__range=[today, week_end],
                activity_type__in=CLUSTER_TYPES,
                cluster__isnull=False,
            )
            .exclude(status__in=DONE_STATUSES)
            .select_related("cluster")
            .order_by("planned_date")[:8]
        ):
            is_today = a.planned_date == today and a.status in (
                "scheduled",
                "rescheduled",
            )
            is_training = "training" in a.activity_type
            cluster_activities_week.append(
                {
                    "cluster": a.cluster.name,
                    "type_label": a.get_activity_type_display(),
                    "type_tone": "success" if is_training else "info",
                    "focus": _interv.get(a.focus_intervention, "—")
                    if a.focus_intervention
                    else "—",
                    "date": " ".join(
                        part
                        for part in (
                            f"{local_day(a.scheduled_date):%b %-d (%a)}",
                            local_clock(a.scheduled_date),
                        )
                        if part
                    )
                    if a.scheduled_date
                    else a.planned_date.strftime("%b %-d (%a)"),
                    "action_label": "Start" if is_today else "View Details",
                    "action_url": f"/activities/{a.id}/start"
                    if is_today
                    else f"/my-plan/{a.id}",
                    "action_primary": is_today,
                }
            )

        cceo_kpi_items = [
            render_precomputed_metric_item(
                metric,
                str(count),
                helper=helper,
                icon=icon,
                variant=variant,
                drilldown_url=CCEO_KPI_LINKS.get(metric),
            )
            for (metric, helper, icon, variant), count in zip(
                CCEO_KPI_METRICS,
                (completed_cnt, in_progress_cnt, planned_cnt, overdue_cnt),
            )
        ]

        if overdue_last_week:
            mobile_primary_action = {
                "label": overdue_last_week[0]["action_label"],
                "url": overdue_last_week[0]["action_url"],
            }
        elif school_visits_week:
            mobile_primary_action = {
                "label": school_visits_week[0]["action_label"],
                "url": school_visits_week[0]["action_url"],
            }
        elif cluster_activities_week:
            mobile_primary_action = {
                "label": cluster_activities_week[0]["action_label"],
                "url": cluster_activities_week[0]["action_url"],
            }
        else:
            mobile_primary_action = {
                "label": "Plan this week",
                "url": "/planning",
            }

        # Only what pages/dashboards/cceo.html renders. The keys that fed the
        # removed right rail (alerts, an At-a-Glance donut and its percentages,
        # Upcoming This Week, Pending Approvals, the To-Do queue and the
        # unread-notification badge the context processor already supplies)
        # went with it; each one was queries the template threw away.
        from apps.my_plan.past_due_service import get_past_due_dashboard_context

        past_due_data = get_past_due_dashboard_context(user)
        context = {
            **past_due_data,
            "role": role,
            "user_name": user.name,
            "avatar_initials": avatar_initials,
            "today": today,
            "current_week_number": today.isocalendar()[1],
            "overdue_last_week": overdue_last_week,
            "school_visits_week": school_visits_week,
            "cluster_activities_week": cluster_activities_week,
            "week_plan_total": len(overdue_last_week)
            + len(school_visits_week)
            + len(cluster_activities_week),
            "kpi_strip_items": cceo_kpi_items,
            "urgent_schools": urgent_schools,
            # Whether to offer "Assign" on each urgent row — handing the visit
            # to a partner is the alternative to doing it yourself, and the
            # same permission governs both.
            "can_assign_partner": RolePermissionService.can_assign_to_partner(
                request.user
            ),
            "mobile_primary_action": mobile_primary_action,
        }
        # No HTMX partial: nothing on cceo.html hx-gets the dashboard body
        # (its only hx-get targets are the drawers), so there is no fragment
        # for an HX-Request to ask for.
        # Today and Dashboard are one page; Today opens first (owner,
        # 2026-09-14).
        # This Week opens the dashboard, as the Programme Lead's does; "today"
        # (bookmarks, notifications, a remembered tab) is the week's My
        # activities tab, which opens with the officer's Today workbench.
        dashboard_view, view_explicit = resolve_dashboard_view(
            request,
            role_key="cceo",
            default="week",
            allowed=("week", "today", "operations", "map"),
        )
        if dashboard_view == "today":
            dashboard_view = "week"
        if dashboard_view == "week":
            context["week"] = _cceo_week(
                request, user, past_due_total=context.get("past_due_total_count")
            )
        context["dashboard_view"] = dashboard_view
        context["dashboard_tabs"] = dashboard_view_tabs(
            request,
            active=dashboard_view,
            panel_id="cceo-dashboard-view",
            view_template="partials/dashboards/cceo/view.html",
            tabs=list(CCEO_VIEW_TABS),
            keep=(),
        )
        if dashboard_view == "map":
            from apps.analytics.country_map_context import country_map_context
            from apps.core.fy import get_operational_fy

            context.update(
                country_map_context(context.get("fy") or get_operational_fy())
            )
        if request.headers.get("HX-Target") == "cceo-dashboard-view-shell":
            response = render(
                request,
                "partials/dashboards/_view_tabs.html",
                {**context, "dashboard_tabs_inner": True},
            )
        else:
            response = render(request, "pages/dashboards/cceo.html", context)
        if view_explicit:
            remember_dashboard_view(response, role_key="cceo", view=dashboard_view)
        return response

    elif role == "ProjectCoordinator":
        from apps.projects.dashboard_service import get_dashboard

        delivery_context = get_dashboard(
            request.user,
            request.GET.get("project"),
            request.GET,
        )
        from apps.command_center.todo_service import get_cached_todos

        # Pull system To-Dos (including directed actions and escalations) into
        # the same queue as project readiness and activity exceptions. The
        # source workflows remain canonical; this is a coordinator-facing
        # projection with duplicate destinations collapsed.
        action_queue = list(delivery_context["action_queue"])
        seen_destinations = {item["url"] for item in action_queue}
        priority_order = {"critical": 0, "high": 1, "medium": 2, "low": 3}
        from apps.notifications.models import Notification

        for notification in Notification.objects.filter(
            recipient_id=request.user.id,
            status="unread",
            resolved_at__isnull=True,
            action_required=True,
        ).order_by("-priority", "created_at")[:20]:
            destination = notification.target_route or "/notifications/"
            if destination in seen_destinations:
                continue
            seen_destinations.add(destination)
            action_queue.append(
                {
                    "id": f"notification-{notification.id}",
                    "title": notification.title,
                    "project": "Notification",
                    "issue": "Action requested",
                    "detail": notification.body or notification.title,
                    "tone": (
                        "danger"
                        if notification.priority == "urgent"
                        else "warning"
                        if notification.priority == "high"
                        else "info"
                    ),
                    "priority": (
                        0
                        if notification.priority == "urgent"
                        else 1
                        if notification.priority == "high"
                        else 2
                    ),
                    "priority_label": notification.get_priority_display(),
                    "due": None,
                    "url": destination,
                    "action_label": notification.action_label or "Open",
                }
            )
        for todo in get_cached_todos(request.user)["todos"]:
            destination = todo.get("action_url") or "/todos"
            if destination in seen_destinations:
                continue
            seen_destinations.add(destination)
            action_queue.append(
                {
                    "id": todo["id"],
                    "title": todo.get("linked") or todo["title"],
                    "project": todo.get("category") or "To-Do",
                    "issue": todo.get("status_label") or todo["priority_label"],
                    "detail": todo.get("description") or todo["title"],
                    "tone": todo.get("status_tone", "info"),
                    "priority": priority_order.get(todo.get("priority"), 3),
                    "priority_label": todo.get("priority_label", "Needs review"),
                    "due": None,
                    "url": destination,
                    "action_label": todo.get("action_label") or "Open",
                }
            )
        action_queue.sort(key=lambda item: item["priority"])
        delivery_context["action_queue"] = action_queue[:8]
        delivery_context["action_count"] = len(action_queue)
        first_action = next(iter(delivery_context["action_queue"]), None)
        context = {
            **delivery_context,
            "role": role,
            "user_name": user.name,
            "avatar_initials": avatar_initials,
            "total_projects": len(delivery_context["portfolio"]),
            "kpi_strip_items": delivery_context["delivery_home_kpis"],
            "mobile_primary_action": {
                "label": "Review next action"
                if first_action
                else "Open project portfolio",
                "url": first_action["url"] if first_action else "/projects",
            },
        }
        # Today and Dashboard are one page; Today opens first (owner,
        # 2026-09-14).
        dashboard_view, view_explicit = resolve_dashboard_view(
            request,
            role_key="projects",
            default="today",
            allowed=("today", "operations", "map"),
        )
        context["dashboard_view"] = dashboard_view
        context["dashboard_tabs"] = dashboard_view_tabs(
            request,
            active=dashboard_view,
            panel_id="projects-dashboard-view",
            view_template="partials/dashboards/special_projects/view.html",
            tabs=[
                (
                    "today",
                    "Today",
                    "Your route, the next action and what waits on you",
                ),
                ("operations", "Operations", "Portfolio, impact, partners and actions"),
                ("map", "Map", "The country map and its distribution table"),
            ],
            keep=(),
            # The Coordinator's day queue and school actions are tabs of the
            # dashboard, not sidebar pages of their own (owner, 2026-09-30:
            # "fold To-Do and My Actions into the Dashboard").
            links=PROJECT_DASHBOARD_LINK_TABS,
        )
        if dashboard_view == "map":
            from apps.analytics.country_map_context import country_map_context
            from apps.core.fy import get_operational_fy

            context.update(
                country_map_context(context.get("fy") or get_operational_fy())
            )
        if request.headers.get("HX-Target") == "projects-dashboard-view-shell":
            response = render(
                request,
                "partials/dashboards/_view_tabs.html",
                {**context, "dashboard_tabs_inner": True},
            )
        else:
            response = render(
                request, "pages/dashboards/special_projects.html", context
            )
        if view_explicit:
            remember_dashboard_view(response, role_key="projects", view=dashboard_view)
        return response

    # Every role above returns from its own branch with its own figures, and
    # this is the only reader of `metrics`. Built at the top of the view, it
    # cost 54-62 queries and 73-110 ms that were discarded on every CD, PL,
    # RVP, HR, CCEO and Project Coordinator dashboard load.
    # The Planning Progress card's Week/Month/Quarter/FY switch. Read from the
    # query string so the chosen period survives a reload, a bookmark and a
    # shared link -- and so the tabs can be real links rather than the
    # decorative spans they used to be.
    progress_period = normalise_progress_period(request.GET.get("progress_period"))
    metrics = DashboardMetricsService.get_dashboard_metrics(user, progress_period)

    context = {
        "role": role,
        "user_name": user.name,
        "avatar_initials": avatar_initials,
        # Computed metrics
        "kpis": metrics["kpis"],
        "kpi_strip_items": metrics.get("kpi_strip_items", []),
        "signals": metrics["signals"],
        "priorities": metrics["priorities"],
        "weekly_progress": metrics["weekly_progress"],
        "progress_period": metrics["progress_period"],
        "progress_tabs": metrics["progress_tabs"],
        "progress_description": metrics["progress_description"],
        "best_interventions": metrics["best_interventions"],
        "weakest_interventions": metrics["weakest_interventions"],
        "ssa_years": metrics.get("ssa_years", {}),
        "team_targets": metrics["team_targets"],
        "priority_schools": metrics["priority_schools"],
        "cluster_performance": metrics["cluster_performance"],
        "support_overview": metrics["support_overview"],
        "budget_snapshot": metrics["budget_snapshot"],
        "execution_summary": metrics["execution_summary"],
        "upcoming_today": metrics["upcoming_today"],
        "attention_items": metrics.get("attention_items", []),
        "recommended_action": metrics.get("recommended_action"),
        "use_dark_sidebar": False,
    }
    context["country_kpi_items"] = list(context["kpi_strip_items"]) + [
        render_kpi_item(
            "country_schools_needing_attention",
            MetricValue.measured(context["signals"]["needs_attention"]),
            helper="Schools",
            tone="danger",
            drilldown_url="/schools?readiness=attention",
        ),
        render_kpi_item(
            "country_schools_ready_for_action",
            MetricValue.measured(context["signals"]["ready_for_action"]),
            helper="Schools",
            tone="warning",
            drilldown_url="/planning",
        ),
        render_kpi_item(
            "country_operational_health_rate",
            MetricValue.measured(
                context["signals"]["operational_health"], denominator=100
            ),
            helper="System score",
            tone="success",
            drilldown_url="/system-health",
        ),
    ]
    context["dashboard_kpi_items"] = context["country_kpi_items"]
    context["dashboard_kpi_title"] = "Country operational summary"

    # Registry identities for this page's cards. The bodies below stay as they
    # are; each section takes on its `data-card-key` and its canonical title
    # through `components/registered_card_attrs.html`, so the duplication guard
    # has something to grep and a rename is a one-line change in the registry.
    recommended = metrics.get("recommended_action")
    role_slug = get_user_role_slug(user)
    context["cards"] = {
        name: render_card(key, records, role_slug=role_slug).as_dict()
        for name, key, records in (
            ("todays_priorities", "admin_todays_priorities", metrics["priorities"]),
            (
                "planning_progress",
                "admin_planning_progress",
                metrics["weekly_progress"],
            ),
            (
                "ssa_snapshot",
                "admin_ssa_intervention_extremes",
                [*metrics["best_interventions"], *metrics["weakest_interventions"]],
            ),
            ("team_targets", "admin_team_target_progress", metrics["team_targets"]),
            ("priority_schools", "admin_priority_schools", metrics["priority_schools"]),
            (
                "cluster_performance",
                "admin_cluster_performance",
                metrics["cluster_performance"],
            ),
            (
                "partner_support",
                "admin_partner_support_overview",
                metrics["support_overview"],
            ),
            (
                "budget_snapshot",
                "admin_budget_and_fund_request_snapshot",
                metrics["budget_snapshot"],
            ),
            ("upcoming_today", "admin_upcoming_today", metrics["upcoming_today"]),
            (
                "attention_needed",
                "admin_attention_needed",
                metrics.get("attention_items", []),
            ),
            (
                "recommended_action",
                "admin_next_recommended_action",
                [recommended] if recommended else [],
            ),
            ("quick_actions", "admin_quick_actions", [1]),
            (
                "execution_summary",
                "admin_execution_summary",
                metrics["execution_summary"],
            ),
        )
    }

    if role == "Admin":
        # Admin's home is a Platform Operations command centre, not a country
        # programme dashboard: incidents, tickets, overdue platform work and
        # security alerts come first. The observability sections below stay --
        # Admin still needs to see whether the business surfaces are working --
        # but they are diagnostic context, not Admin's own scorecard.
        from apps.admin_ops.services import AdminOpsDashboardService

        from apps.accounts.presence import presence_filters

        admin_ops = AdminOpsDashboardService.summary(
            request.user, presence_filters=presence_filters(request)
        )
        context["admin_ops"] = admin_ops
        context["admin_ops_kpi_items"] = [
            render_kpi_item(
                "admin_critical_incidents",
                MetricValue.measured(admin_ops["critical_incidents"]),
                helper=f"{admin_ops['unacknowledged_incidents']} open and unacknowledged",
                tone="danger" if admin_ops["critical_incidents"] else "success",
                drilldown_url="/admin-ops/incidents",
            ),
            render_kpi_item(
                "admin_open_support_tickets",
                MetricValue.measured(admin_ops["open_tickets"]),
                helper=f"{admin_ops['untriaged_tickets']} awaiting triage",
                tone="warning" if admin_ops["untriaged_tickets"] else "neutral",
                drilldown_url="/admin-ops/support",
            ),
            render_kpi_item(
                "admin_overdue_work",
                MetricValue.measured(admin_ops["overdue_admin_work"]),
                helper=f"{admin_ops['unscheduled_work']} still unscheduled",
                tone="danger" if admin_ops["overdue_admin_work"] else "neutral",
                drilldown_url="/admin-ops/my-plan",
            ),
            render_kpi_item(
                "admin_background_job_incidents",
                MetricValue.measured(admin_ops["job_incidents"]),
                helper="Failed or overdue jobs",
                tone="warning" if admin_ops["job_incidents"] else "neutral",
                drilldown_url="/admin-ops/incidents",
            ),
            render_kpi_item(
                "admin_unhealthy_routes",
                MetricValue.measured(admin_ops["performance_incidents"]),
                helper="Open SLO breaches",
                tone="warning" if admin_ops["performance_incidents"] else "neutral",
                drilldown_url="/admin-ops/incidents",
            ),
            render_kpi_item(
                "admin_security_alerts",
                MetricValue.measured(admin_ops["security_alerts"]),
                helper="Open security incidents",
                tone="danger" if admin_ops["security_alerts"] else "success",
                drilldown_url="/admin-ops/incidents",
            ),
            render_kpi_item(
                "admin_maintenance_due",
                MetricValue.measured(admin_ops["maintenance_due"]),
                helper="Templates at or past their date",
                tone="warning" if admin_ops["maintenance_due"] else "neutral",
                drilldown_url="/admin-ops/maintenance",
            ),
        ]
        context["dashboard_kpi_items"] = context["admin_ops_kpi_items"]
        context["dashboard_kpi_title"] = "Platform operations summary"
        context["mobile_primary_action"] = {
            "label": "Resolve critical platform work"
            if admin_ops["critical_now"]
            else "Open admin work plan",
            "url": "/admin-ops/incidents"
            if admin_ops["critical_now"]
            else "/admin-ops/my-plan",
        }

    dashboard_view, view_explicit = resolve_dashboard_view(
        request, role_key="admin", default="operations"
    )
    context["dashboard_view"] = dashboard_view
    context["dashboard_tabs"] = dashboard_view_tabs(
        request,
        active=dashboard_view,
        panel_id="admin-dashboard-view",
        view_template="partials/dashboards/admin/view.html",
        tabs=[
            ("operations", "Operations", "Platform operations and business overview"),
            ("map", "Map", "The country map and its distribution table"),
        ],
        keep=(),
    )
    if dashboard_view == "map":
        from apps.analytics.country_map_context import country_map_context
        from apps.core.fy import get_operational_fy

        context.update(country_map_context(context.get("fy") or get_operational_fy()))
    if request.headers.get("HX-Target") == "admin-dashboard-view-shell":
        response = render(
            request,
            "partials/dashboards/_view_tabs.html",
            {**context, "dashboard_tabs_inner": True},
        )
    else:
        response = render(request, "pages/dashboards/main.html", context)
    if view_explicit:
        remember_dashboard_view(response, role_key="admin", view=dashboard_view)
    return response


#: The work a field officer's Home lists under its cluster activities this
#: week (the Go gateway reads it through export_dashboard_rules).
CCEO_CLUSTER_TYPES = [
    "cluster_meeting",
    "cluster_training",
    "cluster_training_ssa_collection",
    "cluster_meeting_ssa_review",
    "core_training",
]
#: The states a field officer's Home leaves out of Do next's three lists:
#: done, closed or cancelled.
CCEO_DONE_STATUSES = [
    "completed",
    "closed",
    "cancelled",
    "ia_verified",
    "accountant_confirmed",
    "submitted_to_pl",
    "awaiting_ia_verification",
]
#: The four figures of a field officer's "Week at a glance", in order.
#: Each is (metric, helper line, icon, variant).
CCEO_KPI_METRICS = (
    (
        "frontend_views_dashboard_views_completed_tasks",
        "Activities done",
        "check",
        "success",
    ),
    (
        "frontend_views_dashboard_views_in_progress",
        "Started, not yet verified",
        "clock",
        "info",
    ),
    (
        "frontend_views_dashboard_views_planned_tasks",
        "Not started, date ahead",
        "calendar",
        "warning",
    ),
    (
        "frontend_views_dashboard_views_overdue_tasks",
        "Not started, date passed",
        "warning",
        "danger",
    ),
)
#: Where a tile of the week at a glance opens. Overdue Tasks opens "What
#: needs you now", whose scope line counts the same not-started work beside
#: the rest of what is past due (implementation brief 2026-11-21).
CCEO_KPI_LINKS = {
    "frontend_views_dashboard_views_overdue_tasks": "/dashboard?view=week#what-needs-you-now",
}
#: A field officer's Home views: (key, label, description).
CCEO_VIEW_TABS = (
    (
        "week",
        "This Week",
        "Your overdue and this week's work, your days and your partners' week",
    ),
    ("operations", "Urgent schools", "Schools needing urgent attention this month"),
    ("map", "Map", "The country map and its distribution table"),
)


#: Pages the Project Coordinator reads as tabs of their dashboard (owner,
#: 2026-09-30). apps.core.navigation.PROJECT_WORK_SECTIONS draws the same
#: rail on the pages themselves.
PROJECT_DASHBOARD_LINK_TABS = [
    ("todos", "To-Do", "Everything waiting on you, by priority", "/todos"),
    ("my_actions", "My Actions", "School issues assigned to you", "/actions/mine"),
]


@require_page_permission("dashboard")
def program_lead_dashboard_view(request):
    """Stable Program Lead dashboard URL for direct links and bookmarks."""
    if request.user.active_role not in ("Program Lead", "Admin"):
        from django.http import HttpResponseForbidden

        return HttpResponseForbidden("Program Lead only.")
    return dashboard_view.__wrapped__(request)


@require_page_permission("dashboard")
def whos_online_view(request):
    """Who's Online became the Staff Activity Log (owner, 2026-09-29). Its old
    address — an open tab's pager, a bookmark — goes to the log."""
    from django.shortcuts import redirect

    destination = "/staff-activity"
    if request.headers.get("HX-Request") == "true":
        response = HttpResponse(status=204)
        response["HX-Redirect"] = destination
        return response
    return redirect(destination)


# ── Program Lead Command Dashboard — drill-downs + inline approve ────────────
@require_page_permission("dashboard")
def pl_dashboard_drilldown_view(request):
    """The drawers the Program Lead dashboard's views open, scoped to the
    lead's own team (ProgramLeadDashboardService.drilldown)."""
    if request.user.active_role not in ("Program Lead", "Admin"):
        from django.http import HttpResponseForbidden

        return HttpResponseForbidden("Program Lead only.")
    from apps.analytics.pl_dashboard_service import ProgramLeadDashboardService
    from apps.core.fy import get_operational_fy

    drill = (request.GET.get("drill") or "").strip()
    fy = (request.GET.get("fy") or "").strip() or get_operational_fy()
    payload = ProgramLeadDashboardService.drilldown(request.user, drill, fy=fy)
    return render(
        request,
        "partials/dashboards/pl/drilldown.html",
        {"drawer_size": "lg", "fy": fy, **payload},
    )


@require_page_permission("dashboard")
def pl_urgent_schools_page_view(request):
    """Return one compact, role-scoped page of urgent schools for HTMX."""
    from django.http import HttpResponseForbidden

    if request.user.active_role not in ("Program Lead", "Admin"):
        return HttpResponseForbidden("Program Lead only.")

    from apps.analytics.pl_dashboard_service import (
        DashboardContext,
        ProgramLeadDashboardService,
    )
    from apps.core.fy import get_operational_fy

    fy = (request.GET.get("fy") or "").strip() or get_operational_fy()
    raw_page = (request.GET.get("urgent_page") or "").strip()
    page = int(raw_page) if raw_page.isdigit() else 1
    ctx = DashboardContext(request.user, fy)
    urgent_pagination = ProgramLeadDashboardService.urgent_schools_page(
        request.user, ctx.pls, fy, {}, page=page
    )
    return render(
        request,
        "partials/dashboards/pl/urgent_schools_page.html",
        {
            "fy": fy,
            "urgent_schools": urgent_pagination["rows"],
            "urgent_pagination": urgent_pagination,
            "urgent_pagination_query": urlencode({"fy": fy, "view": "programmes"}),
            "can_assign_partner": RolePermissionService.can_assign_to_partner(
                request.user
            ),
        },
    )


@require_page_permission("dashboard")
def pl_dashboard_approve_view(request):
    """Retired: the dashboard no longer approves anything in place.

    Approving a weekly fund request from the dashboard drawer re-rendered the
    page body without its view rail, and decided the request without its week,
    its lines or a way to return it with a reason. Fund Approvals is where a
    lead decides a request (Program Lead alignment, 2026-09-13). A stale page
    that still posts here is sent there, and nothing is approved on the way.
    """
    if (
        request.user.active_role not in ("Program Lead", "Admin")
        or request.method != "POST"
    ):
        from django.http import HttpResponseForbidden

        return HttpResponseForbidden("Not allowed.")
    from apps.analytics.pl_dashboard_service import FUND_APPROVALS_URL

    if request.headers.get("HX-Request") == "true":
        response = HttpResponse(status=204)
        response["HX-Redirect"] = FUND_APPROVALS_URL
        return response
    return redirect(FUND_APPROVALS_URL)


@require_page_permission("dashboard")
def pl_send_urgent_action_view(request):
    """Delegate one currently urgent school to the staff member who owns it.

    Every part of the send — the TeamAction, the notification, the message
    thread and the audit event — happens inside `send_action`'s transaction.
    The school leaves the unassigned card because that record now exists, so
    there is no window in which it has been removed from the queue without
    anyone actually having been made responsible for it.
    """
    from django.http import HttpResponseBadRequest, HttpResponseForbidden

    # IA sends the issues assurance finds; PL sends the ones supervision
    # finds. Both are delegating the same condition to the same owner.
    if (
        request.user.active_role
        not in (
            "Program Lead",
            "ImpactAssessment",
            "Admin",
        )
        or request.method != "POST"
    ):
        return HttpResponseForbidden("Program Lead or Impact Assessment only.")

    from apps.core.fy import get_operational_fy
    from apps.core.scoping import resolve_user_scope
    from apps.planning.action_service import ActionError, send_action
    from apps.planning.urgent_attention import resolve_urgent_issue
    from apps.schools.models import School

    school_id = (request.GET.get("school_id") or "").strip()
    fy = (request.GET.get("fy") or "").strip() or get_operational_fy()
    note = (request.POST.get("note") or "").strip()

    scope = resolve_user_scope(request.user)
    # IA has assurance oversight of the whole portfolio; a PL may only
    # delegate within their own span of control.
    permitted = (
        set(scope.school_ids)
        if request.user.active_role in ("ImpactAssessment", "Admin")
        else set(scope.team_school_ids)
    )
    if not school_id or school_id not in permitted:
        return HttpResponseForbidden("This school is not in your scope.")

    school = School.objects.filter(id=school_id).first()
    if not school:
        return HttpResponseBadRequest("School not found.")

    # Re-resolve rather than trusting anything the page posted. The card the
    # user clicked may be minutes stale, and delegating an issue that has
    # since been fixed would put a pointless demand on someone's desk.
    issue = resolve_urgent_issue(school, fy, [])
    supervised = (
        None
        if request.user.active_role in ("ImpactAssessment", "Admin")
        else list(scope.supervised_staff_ids)
    )

    try:
        action = send_action(
            sender=request.user,
            school=school,
            issue=issue,
            fy=fy,
            note=note,
            within_staff_ids=supervised,
        )
    except ActionError as exc:
        # A refusal is information the user needs, not a server error. Rendered
        # into the row so the reason lands where they clicked.
        return render(
            request,
            "partials/dashboards/pl/urgent_action_error.html",
            {"school": school, "error": str(exc)},
            status=200,
        )

    return render(
        request,
        "partials/dashboards/pl/urgent_action_sent.html",
        {
            "owner_name": _action_recipient_name(action),
            "school": school,
            "action": action,
        },
    )


def _action_recipient_name(action) -> str:
    from apps.accounts.models import User

    return (
        User.objects.filter(id=action.recipient_id)
        .values_list("name", flat=True)
        .first()
        or "the school's owner"
    )


@require_page_permission("cd_analytics")
def cd_dashboard_return_view(request):
    """Return an escalated weekly fund request with a reason, from the CD
    dashboard. Approve had no counterpart here, so a request the CD would
    not sign had to be hunted down on the weekly page by staff tab and week."""
    if (
        request.user.active_role not in ("CountryDirector", "Admin")
        or request.method != "POST"
    ):
        from django.http import HttpResponseForbidden

        return HttpResponseForbidden("Not allowed.")
    from apps.analytics.cd_dashboard_service import CDDashboardService
    from apps.core.fy import fy_options, get_operational_fy
    from apps.fund_requests.weekly_service import return_weekly_request

    rid = request.GET.get("id")
    fy = (request.GET.get("fy") or "").strip() or get_operational_fy()
    reason = (request.POST.get("reason") or "").strip()
    error = None
    if not reason:
        error = "Give the requester a reason for returning their request."
    elif rid:
        try:
            return_weekly_request(rid, {"reason": reason}, request.user)
        except Exception as e:  # noqa: BLE001
            error = str(e)
    data = CDDashboardService.get_dashboard(request.user, fy=fy)
    context = {
        **data,
        "fy_options": fy_options(),
        "approve_error": error,
        "role": "CountryDirector",
        "user_name": request.user.name,
    }
    return render(request, "partials/dashboards/cd/body.html", context)


@require_page_permission("cd_analytics")
def cd_dashboard_approve_view(request):
    """Approve an escalated weekly fund request straight from the CD command
    dashboard, then re-render the dashboard body. The service enforces that
    only the CD may approve submitted_to_cd requests (and never their own)."""
    if (
        request.user.active_role not in ("CountryDirector", "Admin")
        or request.method != "POST"
    ):
        from django.http import HttpResponseForbidden

        return HttpResponseForbidden("Not allowed.")
    from apps.analytics.cd_dashboard_service import CDDashboardService
    from apps.core.fy import fy_options, get_operational_fy
    from apps.fund_requests.weekly_service import approve_weekly_request

    rid = request.GET.get("id")
    fy = (request.GET.get("fy") or "").strip() or get_operational_fy()
    error = None
    if rid:
        try:
            approve_weekly_request(rid, request.user)
        except Exception as e:  # noqa: BLE001
            error = str(e)
    data = CDDashboardService.get_dashboard(request.user, fy=fy)
    context = {
        **data,
        "fy_options": fy_options(),
        "approve_error": error,
        "role": "CountryDirector",
        "user_name": request.user.name,
    }
    return render(request, "partials/dashboards/cd/body.html", context)


@require_page_permission("dashboard")
def planning_progress_fragment_view(request):
    """The Planning Progress chart for one period, for the card's tabs.

    Renders the same partial the full page uses, so the two cannot drift. The
    tabs also carry a plain href, so the period still switches with htmx
    unavailable -- the fragment is an optimisation, not the mechanism.
    """
    period = normalise_progress_period(request.GET.get("progress_period"))
    metrics = DashboardMetricsService.get_dashboard_metrics(request.user, period)
    return render(
        request,
        "partials/dashboards/admin/_planning_progress_body.html",
        {
            "weekly_progress": metrics["weekly_progress"],
            "progress_period": metrics["progress_period"],
            "progress_description": metrics["progress_description"],
        },
    )


@login_required
@require_page_permission("dashboard")
def pl_past_due_popup_view(request):
    """The team's past-due plans, in the popup the Lead's dashboard opens.

    Owner, 2026-09-24: "All past due activities planned should popup on the
    program leads main dashboard with the button send to {CCEO name} and when
    they work on it, it should disappear." The rows are the dashboard's own
    past-due rows (apps.my_plan.past_due_service), team only and oldest first,
    so a plan leaves the popup the moment its officer completes, reschedules
    or cancels it — nothing here is stored.
    """
    from django.http import HttpResponseForbidden

    from apps.my_plan.past_due_service import get_past_due_dashboard_context

    if getattr(request.user, "active_role", "") != "Program Lead":
        return HttpResponseForbidden("The past-due popup is the Programme Lead's.")
    data = get_past_due_dashboard_context(request.user)
    # Every past-due team plan, paged by the shared pager ({% paginate %}):
    # a slice builds only the page it shows (past_due_service.PastDueRows).
    team = data.get("past_due_team") or []
    context = {
        "rows": team,
        "total": len(team),
        "unsent": data.get("pl_team_past_due_unsent", 0),
        "drawer_size": "lg",
    }
    # The pager re-fetches its own fragment (static/js/table-pagination.js):
    # answer it with the table alone, not a second popup inside the first.
    if request.headers.get("HX-Target") == PAST_DUE_POPUP_TABLE_ID:
        return render(
            request, "partials/dashboards/pl/_past_due_popup_table.html", context
        )
    return render(request, "partials/dashboards/pl/past_due_popup.html", context)


#: The element the popup's pager swaps a new page into.
PAST_DUE_POPUP_TABLE_ID = "pl-past-due-table"


@login_required
@require_page_permission("dashboard")
@require_POST
def notify_past_due_activity(request, activity_id: str):
    """Dispatch a reminder notification to the responsible team member to complete, reschedule, or cancel a past-due activity."""
    from django.shortcuts import get_object_or_404
    from apps.activities.models import Activity

    from django.http import HttpResponseForbidden

    from apps.my_plan.past_due_service import team_past_due_activity

    get_object_or_404(Activity, id=activity_id, deleted_at__isnull=True)
    # Only the Lead the dashboard showed it to, and only while it is still
    # past due: any signed-in user could previously POST any activity id and
    # send its officer an "Action Required" notice.
    activity = team_past_due_activity(request.user, activity_id)
    if activity is None:
        return HttpResponseForbidden(
            "Only the officer's Programme Lead can send a past-due plan, and "
            "only while it is still past due."
        )
    return _send_lead_reminder(activity, due=False, sender=request.user)


def _send_lead_reminder(activity, *, due: bool, sender=None):
    """Send an officer the Lead's reminder for one activity, and answer with
    the "Sent to <officer>" button that replaces the one pressed.

    `due=False` is the past-due reminder "What needs you now" has always sent;
    `due=True` asks about work not yet past its day, from the Lead's This Week
    view (owner, 2026-09-26). Both raise the same notice, so completing,
    rescheduling or cancelling the work closes either
    (activities.services._resolve_overdue_reminder) and the Lead's lists read
    it as sent.
    """
    from django.http import HttpResponse
    from django.utils.html import escape

    from apps.accounts.models import StaffProfile, User
    from apps.my_plan.past_due_service import OVERDUE_REMINDER_EVENT
    from apps.notifications.services import WorkflowNotificationService

    recipient_id = activity.responsible_staff_id or activity.monitored_by_staff_id

    # Resolve recipient name and user
    recipient_name = "Team Member"
    recipient_first_name = "Team Member"
    if recipient_id:
        sp = StaffProfile.objects.filter(id=recipient_id).select_related("user").first()
        if sp and sp.user and sp.user.name:
            recipient_name = sp.user.name
            recipient_first_name = sp.user.name.split()[0]
        else:
            u = User.objects.filter(id=recipient_id).first()
            if u and u.name:
                recipient_name = u.name
                recipient_first_name = u.name.split()[0]

    school_or_cluster = (
        activity.school.name
        if activity.school_id and activity.school
        else (
            activity.cluster.name
            if activity.cluster_id and activity.cluster
            else "your assigned area"
        )
    )
    act_type = activity.get_activity_type_display()
    date_str = (
        activity.planned_date.strftime("%b %-d, %Y")
        if activity.planned_date
        else (
            timezone.localtime(activity.scheduled_date).strftime("%b %-d, %Y")
            if activity.scheduled_date
            else "the scheduled date"
        )
    )

    if due:
        title = f"Action Required: {act_type} due {date_str}"
        body = (
            f"Your activity for {school_or_cluster} is due on {date_str}. "
            "Please complete it — enter its Salesforce ID — or reschedule it."
        )
    else:
        title = f"Action Required: Overdue {act_type}"
        body = f"Your activity for {school_or_cluster} scheduled on {date_str} is past due. Please complete, reschedule, or cancel this activity."

    if recipient_id:
        WorkflowNotificationService.trigger(
            event_type=OVERDUE_REMINDER_EVENT,
            category="action_required",
            priority="high",
            title=title,
            body=body,
            context_type="activity",
            context_id=activity.id,
            recipients=[recipient_id],
            sender=sender,
        )

    btn_html = (
        f'<button type="button" disabled '
        f'class="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-control text-xs font-semibold bg-emerald-50 text-emerald-700 border border-emerald-200 cursor-default" '
        f'title="Reminder sent to {escape(recipient_name)}">'
        f'<svg class="w-3.5 h-3.5 text-emerald-600" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2.5"><path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7"/></svg>'
        f"Sent to {escape(recipient_first_name)} ✓"
        f"</button>"
    )
    return HttpResponse(btn_html)


@login_required
@require_page_permission("dashboard")
@require_POST
def pl_week_send_reminder(request, activity_id: str):
    """This Week's "Send to <officer>" (owner, 2026-09-26): remind an officer
    to complete work they have not completed — enter the Salesforce ID —
    whether it is past its day or due later this week.

    Only the officer's Programme Lead, only for work the officer delivers
    themselves, not yet completed, and due by the end of this week
    (pl_week_service.team_week_activity); anything else is refused.
    """
    from django.http import HttpResponseForbidden
    from django.utils import timezone as tz

    from apps.analytics.pl_week_service import activity_day, team_week_activity

    activity = team_week_activity(request.user, activity_id)
    if activity is None:
        return HttpResponseForbidden(
            "Only the officer's Programme Lead can send this, and only for "
            "work the officer has not completed that is due by the end of "
            "this week."
        )
    day = activity_day(activity)
    return _send_lead_reminder(
        activity, due=not (day and day < tz.localdate()), sender=request.user
    )
