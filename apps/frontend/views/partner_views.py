"""
GROUP 3 — Partner Views
Partner directory, partner detail, partner portal pages
"""

from apps.core.activity_types import (
    COMPLETED_WORK_STATUSES,
    NON_FUNDABLE_ACTIVITY_STATUSES,
    NOT_IN_PLAN_ACTIVITY_STATUSES,
    VISIT_TYPES,
)
from collections import Counter, defaultdict

from django.http import HttpResponse, HttpResponseForbidden
from django.shortcuts import render, get_object_or_404, redirect
from django.urls import reverse
from urllib.parse import urlencode
from apps.core.permissions import (
    RolePermissionService,
    render_access_denied,
    require_export_permission,
    require_page_permission,
)
from apps.core.rbac import EdifyRole
from apps.core.scoping import resolve_partner_ids
from django.db.models import CharField, F, Func, Q, Value
from datetime import date
from django.utils import timezone

from apps.core.fy import fy_options, get_fy_date_range, get_operational_fy
from apps.core.metrics import MetricValue, render_kpi_item
from apps.clusters.models import Cluster
from apps.geography.models import Region
from apps.partners import capabilities as partner_capabilities
from apps.partners.models import Partner, PartnerAssignment, PartnerRole
from apps.partners.purposes import visit_purpose_label
from apps.activities.completion_columns import OFFICER_COMPLETED_STATUSES
from apps.activities.models import Activity
from apps.evidence.models import EvidenceRecord
from apps.schools.models import School
from apps.schools.lifecycle_service import active_schools

#: Work a partner must not act on: stopped by staff, or already refused.
#: Named once so every partner-facing list excludes the same set —
#: "cancelled" alone would leave deferred and rejected work on somebody's day.
STOPPED_ACTIVITY_STATUSES = ("cancelled", "deferred", "rejected")

# Row-level scoping: a Partner-role login (no StaffProfile, no country/region
# scope) must only ever see their OWN partner org — matching what the REST
# endpoint already intends (PartnerListOnboardView/PartnerUpdateView require
# PARTNER_VIEW/PARTNER_MANAGE, permissions Partner roles don't hold at all).
# The browser routes are ALL_ROLES for every staff role, so the restriction
# has to be applied here rather than at the page-permission layer.
PARTNER_ROLES = (EdifyRole.PARTNER_ADMIN.value, EdifyRole.PARTNER_FIELD_OFFICER.value)


def _region_choices(stored=()) -> dict:
    """The regions a partner can be ticked for, and which of them are ticked.

    Options follow the Region list's order. A stored region is matched to its
    Region row ignoring case, so it shows ticked under the list's spelling. One
    the list no longer has (typed before the list existed, or renamed since) is
    offered too, ticked, so saving the drawer for some other reason does not
    silently drop it.
    """
    names = list(Region.objects.order_by("name").values_list("name", flat=True))
    by_key = {name.casefold(): name for name in names}
    selected = [by_key.get(name.casefold(), name) for name in stored]
    return {
        "region_options": names + [name for name in selected if name not in names],
        "selected_regions": selected,
    }


@require_page_permission("partners")
@require_export_permission
def partners_list_view(request):
    """Partner Activities workspace for partner organisations.

    Staff are redirected to Partner Oversight, which is now the single staff
    view of partner work. The two pages answered the same question — which
    schools are with which partner, who has scheduled, what it costs — from
    two sidebar entries, and a supervisor had no way to tell which one to
    trust. Oversight won because it also carries the withdrawal decisions and
    the per-item risks.

    The redirect is deliberately conditional rather than a route-level one.
    `/partners` is ALL_ROLES and Partner Oversight is not, so redirecting
    everybody would bounce three populations into a page that then refuses
    them: the external partner organisations, for whom this is the only
    directory they have, and HR, the RVP and the Project Coordinator, who hold
    `partners` but not `partner_oversight`.

    It asks `can_view_page` rather than listing roles, so the redirect and the
    destination's own gate can never disagree — a hardcoded list here would
    drift the first time either page's audience changed.
    """
    if RolePermissionService.can_view_page(request.user, "partner_oversight"):
        # Carry the filters both pages read under the same names, so a saved
        # link survives the merge — dropping them would silently reset somebody
        # to the current period and look like the data had changed.
        #
        # Named individually rather than forwarded wholesale. Passing the whole
        # query string put request data into a redirect target, which CodeQL
        # flagged: the fixed `/partner-oversight/?` prefix meant it could not
        # actually leave the site, but "cannot escape today" is a property of
        # the prefix rather than of the code, and the next edit owns it. An
        # allowlist cannot be argued with — and the directory's other params
        # (`q`, `status`, `region`) mean nothing on the destination anyway.
        carried = {
            key: value
            for key, value in ((k, request.GET.get(k)) for k in ("fy", "partner"))
            if value
        }
        target = reverse("frontend:partner_oversight")
        query = urlencode(carried)
        return redirect(f"{target}?{query}" if query else target)
    return _partner_workspace(request)


def _intervention_label(code) -> str:
    """The SSA intervention's own label for a stored code; "" for none."""
    if not code:
        return ""
    from apps.core.enums import SsaIntervention

    return (
        dict(SsaIntervention.choices).get(code) or str(code).replace("_", " ").title()
    )


def _partner_workspace(request):
    """The partner-facing workspace body.

    The former directory only named organisations. This view joins the
    assignment queue with scheduled partner work so a partner organisation can
    see what is assigned, scheduled, due, and funded without leaving the page.
    """
    search = request.GET.get("q", "").strip()
    selected_fy = request.GET.get("fy", get_operational_fy())
    if selected_fy not in fy_options():
        selected_fy = get_operational_fy()
    selected_region = request.GET.get("region", "").strip()
    selected_partner = request.GET.get("partner", "").strip()
    selected_status = request.GET.get("status", "").strip()

    partners_qs = Partner.objects.filter(deleted_at__isnull=True).order_by("name")
    if request.user.active_role in PARTNER_ROLES:
        partners_qs = partners_qs.filter(id__in=resolve_partner_ids(request.user))
    if search:
        # Partner Monitor is used to answer "who is working in this school" at
        # least as often as "where is this partner". Name and region alone
        # could not answer the first, so the school a partner is assigned to
        # now reaches the partner, resolved through the assignment table so a
        # partner with fifty schools still returns one row. Region matches any
        # region the partner works in, not only the first.
        partners_qs = partners_qs.annotate(
            regions_text=Func(
                F("region_names"),
                Value(" "),
                function="array_to_string",
                output_field=CharField(),
            )
        ).filter(
            Q(name__icontains=search)
            | Q(region_name__icontains=search)
            | Q(regions_text__icontains=search)
            | Q(
                id__in=PartnerAssignment.objects.filter(
                    Q(school__name__icontains=search)
                    | Q(school__school_id__icontains=search)
                    | Q(school__district__name__icontains=search)
                )
                .exclude(status__in=PartnerAssignment.RELEASED_STATUSES)
                .values("partner_id")
            )
        )
    if selected_partner:
        partners_qs = partners_qs.filter(id=selected_partner)

    partners = list(partners_qs)
    partner_ids = [partner.id for partner in partners]
    start, end = get_fy_date_range(selected_fy)
    start_date, end_date = start.date(), end.date()

    # Work the Partner holds. A school withdrawn from them, or handed back,
    # is no longer theirs, and a visit called off is nobody's: both used to
    # stay in the table and in every figure above it (owner, 2026-10-06: "it
    # should leave the list or tables where they have been withdrawn. It also
    # does not update the counts").
    activities_qs = (
        Activity.objects.filter(
            assigned_partner_id__in=partner_ids,
            deleted_at__isnull=True,
            fy=selected_fy,
        )
        .exclude(status__in=NON_FUNDABLE_ACTIVITY_STATUSES)
        .select_related("school__district", "cluster")
        .order_by("planned_date", "scheduled_date", "created_at")
    )
    assignments_qs = (
        PartnerAssignment.objects.filter(partner_id__in=partner_ids)
        .exclude(status__in=PartnerAssignment.RELEASED_STATUSES)
        .select_related("partner", "school__district", "cluster")
        .order_by("scheduled_date", "created_at")
    )
    if selected_region:
        activities_qs = activities_qs.filter(school__region_id=selected_region)
        assignments_qs = assignments_qs.filter(school__region_id=selected_region)

    if selected_status == "scheduled":
        activities_qs = activities_qs.filter(scheduled_date__isnull=False)
        assignments_qs = assignments_qs.filter(scheduled_date__isnull=False)
    elif selected_status == "yet_to_schedule":
        activities_qs = activities_qs.filter(scheduled_date__isnull=True)
        assignments_qs = assignments_qs.filter(scheduled_date__isnull=True)
    elif selected_status == "overdue":
        today = date.today()
        activities_qs = activities_qs.filter(scheduled_date__lt=today).exclude(
            status__in=COMPLETED_WORK_STATUSES
        )
        assignments_qs = assignments_qs.filter(scheduled_date__lt=today)

    # A date-less handoff remains visible in the queue because it still needs
    # a partner to set a delivery date. Dated handoffs must lie in the chosen
    # fiscal year unless an associated Activity already supplies the FY.
    assignments = list(
        assignments_qs.filter(
            Q(scheduled_date__isnull=True)
            | Q(scheduled_date__gte=start_date, scheduled_date__lt=end_date)
        )
    )
    activities = list(activities_qs)
    cluster_ids = (
        {activity.cluster_id for activity in activities if activity.cluster_id}
        | {assignment.cluster_id for assignment in assignments if assignment.cluster_id}
        | {
            assignment.school.cluster_id
            for assignment in assignments
            if assignment.school and assignment.school.cluster_id
        }
        | {
            activity.school.cluster_id
            for activity in activities
            if activity.school and activity.school.cluster_id
        }
    )
    clusters_by_id = {
        cluster.id: cluster
        for cluster in Cluster.objects.filter(id__in=cluster_ids).only("id", "name")
    }
    today = timezone.localdate()

    activities_by_partner: dict[str, list[Activity]] = defaultdict(list)
    activity_keys: set[tuple[str, str, str, date | None]] = set()
    for activity in activities:
        activities_by_partner[activity.assigned_partner_id].append(activity)
        activity_keys.add(
            (
                activity.assigned_partner_id,
                activity.school_id or activity.cluster_id or "",
                activity.activity_type,
                activity.planned_date,
            )
        )

    assignments_by_partner: dict[str, list[PartnerAssignment]] = defaultdict(list)
    for assignment in assignments:
        assignments_by_partner[assignment.partner_id].append(assignment)

    # Work handed over without a day is one hand-over yet to schedule. It is
    # written twice, as the hand-over and as its undated activity, and counts
    # once: as the hand-over.
    waiting = Counter(
        (
            assignment.partner_id,
            assignment.school_id or assignment.cluster_id or "",
            assignment.expected_activity_type or "school_visit",
        )
        for assignment in assignments
        if not assignment.scheduled_date
    )
    partner_cards = []
    all_rows = []
    for partner in partners:
        partner_rows = []
        partner_activities = activities_by_partner[partner.id]
        for activity in partner_activities:
            target = activity.school or activity.cluster
            scheduled_for = activity.planned_date or (
                timezone.localdate(activity.scheduled_date)
                if activity.scheduled_date
                else None
            )
            is_unscheduled = (
                activity.status == "assigned_to_partner" and not scheduled_for
            )
            if is_unscheduled:
                key = (
                    partner.id,
                    activity.school_id or activity.cluster_id or "",
                    activity.activity_type,
                )
                if waiting[key] > 0:
                    waiting[key] -= 1
                    continue
            is_complete = activity.status in COMPLETED_WORK_STATUSES
            # Finished work that waits for a check is not late: the Partner
            # did it.
            is_handed_in = (
                not is_complete and activity.status in OFFICER_COMPLETED_STATUSES
            )
            is_overdue = bool(
                scheduled_for
                and scheduled_for < today
                and not is_complete
                and not is_handed_in
            )
            status_label = (
                "Completed"
                if is_complete
                else "Awaiting verification"
                if is_handed_in
                else "Yet to schedule"
                if is_unscheduled
                else "Overdue"
                if is_overdue
                else "Scheduled"
                if scheduled_for
                else "Awaiting schedule"
            )
            status_tone = (
                "success"
                if status_label == "Completed"
                else "danger"
                if status_label == "Overdue"
                else "info"
                if status_label in ("Scheduled", "Awaiting verification")
                else "warning"
            )
            row = {
                "school_name": target.name if target else "Unassigned target",
                # Operational school code; empty when the target is a cluster.
                "school_code": getattr(target, "school_id", "") or "",
                "district_cluster": _partner_location_label(activity, clusters_by_id),
                "purpose": visit_purpose_label(
                    activity.purpose_type,
                    activity.get_activity_type_display(),
                ),
                "focus": activity.get_focus_intervention_display() or "General support",
                "date": scheduled_for,
                "status_label": status_label,
                "status_tone": status_tone,
                "cost": activity.est_cost_cents,
                "cost_pending": activity.cost_missing,
                "detail_url": _my_plan_activity_url(activity),
                "is_pending": is_unscheduled,
                "is_overdue": is_overdue,
            }
            partner_rows.append(row)

        for assignment in assignments_by_partner[partner.id]:
            assignment_type = assignment.expected_activity_type or "school_visit"
            target_id = assignment.school_id or assignment.cluster_id or ""
            assignment_key = (
                partner.id,
                target_id,
                assignment_type,
                assignment.scheduled_date,
            )
            if assignment.scheduled_date and assignment_key in activity_keys:
                continue
            target = assignment.school or assignment.cluster
            is_overdue = bool(
                assignment.scheduled_date and assignment.scheduled_date < today
            )
            status_label = "Overdue" if is_overdue else "Yet to schedule"
            row = {
                "school_name": target.name if target else "Unassigned target",
                # Operational school code; empty when the target is a cluster.
                "school_code": getattr(target, "school_id", "") or "",
                "district_cluster": _partner_assignment_location_label(
                    assignment, clusters_by_id
                ),
                "purpose": visit_purpose_label(
                    assignment.purpose_of_visit,
                    assignment.expected_activity_type.replace("_", " ").title()
                    if assignment.expected_activity_type
                    else "Partner support",
                ),
                # A hand-over's focus is a plain column with no choices, so
                # it has no get_…_display(): the page failed for every reader
                # as soon as one pending hand-over named a focus.
                "focus": _intervention_label(assignment.focus_intervention)
                or "General support",
                "date": assignment.scheduled_date,
                "status_label": status_label,
                "status_tone": "danger" if is_overdue else "warning",
                "cost": 0,
                "cost_pending": True,
                "detail_url": f"/partners/{partner.id}",
                "is_pending": True,
                "is_overdue": is_overdue,
            }
            partner_rows.append(row)

        if search:
            query = search.casefold()
            partner_rows = [
                row
                for row in partner_rows
                if query in row["school_name"].casefold()
                or query in row["purpose"].casefold()
                or query in row["focus"].casefold()
            ]
            # The organisation itself matching — by name, or by any region it
            # works in — keeps its card even when none of its rows do.
            partner_matches = query in partner.name.casefold() or any(
                query in region.casefold() for region in partner.regions
            )
            if not partner_rows and not partner_matches:
                continue
        if selected_status:
            partner_rows = [
                row
                for row in partner_rows
                if row["status_label"].casefold().replace(" ", "_") == selected_status
            ]
            if not partner_rows:
                continue

        partner_rows.sort(
            key=lambda row: (row["date"] is None, row["date"] or date.max)
        )
        scheduled_count = sum(not row["is_pending"] for row in partner_rows)
        pending_count = sum(row["is_pending"] for row in partner_rows)
        assigned_school_count = len(
            {
                assignment.school_id
                for assignment in assignments_by_partner[partner.id]
                if assignment.school_id
            }
            | {
                activity.school_id
                for activity in partner_activities
                if activity.school_id
            }
        )
        focus_values = [
            row["focus"] for row in partner_rows if row["focus"] != "General support"
        ]
        focus = (
            max(set(focus_values), key=focus_values.count)
            if focus_values
            else "General support"
        )
        partner_cards.append(
            {
                "partner": partner,
                "rows": partner_rows,
                "assigned_school_count": assigned_school_count,
                "scheduled_count": scheduled_count,
                "pending_count": pending_count,
                "focus": focus,
            }
        )
        all_rows.extend([{**row, "partner": partner} for row in partner_rows])

    scheduled_rows = [row for row in all_rows if not row["is_pending"]]
    pending_rows = [row for row in all_rows if row["is_pending"]]
    overdue_rows = [row for row in all_rows if row["is_overdue"]]
    total_cost = sum(row["cost"] for row in scheduled_rows)
    total_rows = len(scheduled_rows) + len(pending_rows)
    scheduled_pct = round((len(scheduled_rows) / total_rows) * 100) if total_rows else 0
    pending_pct = round((len(pending_rows) / total_rows) * 100) if total_rows else 0
    overdue_pct = round((len(overdue_rows) / total_rows) * 100) if total_rows else 0
    assigned_school_count = len(
        {assignment.school_id for assignment in assignments if assignment.school_id}
        | {activity.school_id for activity in activities if activity.school_id}
    )

    if request.GET.get("export") == "csv":
        response = HttpResponse(content_type="text/csv")
        response["Content-Disposition"] = (
            f'attachment; filename="partner-activities-fy-{selected_fy}.csv"'
        )
        from apps.core.excel import safe_csv_writer

        writer = safe_csv_writer(response)
        writer.writerow(
            [
                "Partner",
                # Owner, 2026-09-27: "All exported plan should have school ID."
                "School ID",
                "School / target",
                "District / cluster",
                "Purpose of Visit",
                "Intervention focus",
                "Scheduled date",
                "Status",
                "Cost (UGX)",
            ]
        )
        for row in all_rows:
            writer.writerow(
                [
                    row["partner"].name,
                    row.get("school_code") or "",
                    row["school_name"],
                    row["district_cluster"],
                    row["purpose"],
                    row["focus"],
                    row["date"] or "",
                    row["status_label"],
                    row["cost"],
                ]
            )
        return response

    context = {
        "partners": partners,
        "total": len(partners),
        "search": search,
        "partner_cards": partner_cards,
        "selected_fy": selected_fy,
        "selected_region": selected_region,
        "selected_partner": selected_partner,
        "selected_status": selected_status,
        "fy_options": fy_options(),
        "regions": Region.objects.order_by("name"),
        "kpis": {
            "partners": len(partner_cards),
            "assigned_schools": assigned_school_count,
            "scheduled": len(scheduled_rows),
            "pending": len(pending_rows),
            "cost": total_cost,
            "overdue": len(overdue_rows),
        },
        "status_breakdown": {
            "scheduled": len(scheduled_rows),
            "pending": len(pending_rows),
            "overdue": len(overdue_rows),
            "scheduled_pct": scheduled_pct,
            "pending_pct": pending_pct,
            "overdue_pct": overdue_pct,
        },
        "partner_kpi_items": [
            render_kpi_item(
                "partner_total_partners",
                MetricValue.measured(len(partner_cards)),
                helper="In this view",
            ),
            render_kpi_item(
                "partner_assigned_schools",
                MetricValue.measured(assigned_school_count),
                helper="Across all partners",
                tone="info",
            ),
            render_kpi_item(
                "partner_scheduled_activities",
                MetricValue.measured(len(scheduled_rows)),
                helper=f"{scheduled_pct}% of work",
                tone="success",
            ),
            render_kpi_item(
                "partner_activities_yet_to_schedule",
                MetricValue.measured(len(pending_rows)),
                helper=f"{pending_pct}% need a date",
                tone="warning",
            ),
            render_kpi_item(
                "partner_scheduled_activity_cost",
                MetricValue.measured(total_cost),
                helper="Scheduled work",
            ),
            render_kpi_item(
                "partner_high_risk_delays",
                MetricValue.measured(len(overdue_rows)),
                helper="Needs attention" if overdue_rows else "No late work",
                tone="danger" if overdue_rows else "success",
            ),
        ],
        "pending_reminders": pending_rows[:5],
        "upcoming_activities": sorted(
            [row for row in scheduled_rows if row["date"] and row["date"] >= today],
            key=lambda row: row["date"],
        )[:5],
    }
    # One persistent search: the top bar, attached to the page filter form.
    context["topbar_search"] = {
        "placeholder": "Search schools or support…",
        "name": "search",
        "value": request.GET.get("search", ""),
        "attach_to": "partner-activity-filters",
        "autosubmit": True,
    }
    return render(request, "pages/partners/index.html", context)


@require_page_permission("partners")
def create_partner_view(request):
    """Add a partner organisation — the organisation record only.

    Admin, the Country Director and Impact Assessment hold
    PARTNER_ORGANISATION_CREATE (owner, 2026-09-15). The role list that used to
    sit here named Admin and the CD only; the permission is the one rule, and
    the service checks it again. Nothing here creates a sign-in account.
    """
    from django.contrib import messages
    from django.utils.html import escape

    from apps.core.exceptions import BadRequest, ConflictError, Forbidden
    from apps.partners.services import (
        may_create_partner_organisation,
        may_manage_partner_users,
        onboard as onboard_partner_service,
    )

    is_htmx = request.headers.get("HX-Request") == "true"
    refusal = "Only an Admin, Country Director or Impact Assessment can add partner organisations."
    if not may_create_partner_organisation(request.user):
        if is_htmx:
            return HttpResponseForbidden(refusal)
        messages.error(request, refusal)
        return redirect("frontend:partners_list")

    # Where a saved organisation is looked at next: the Users directory for the
    # people who administer it, the organisation's own profile for everyone
    # else (Impact Assessment cannot open the Users page).
    directory_url = (
        "/admin-panel/users"
        if RolePermissionService.can_view_page(request.user, "users")
        and may_manage_partner_users(request.user)
        else None
    )

    if request.method == "POST":
        # Interventions and their activities are ticked, not chosen from one
        # dropdown: a partner doing three things used to be recorded as doing
        # one (owner, 2026-09-22). `capabilities` validates what comes back
        # against the list the form actually offered, and decides which single
        # intervention the old column keeps holding.
        chosen = partner_capabilities.selected_capabilities(
            request.POST.getlist("ssa_interventions"),
            request.POST.getlist("activity_codes"),
        )
        payload = {
            "name": request.POST.get("name", "").strip(),
            # Ticked, not chosen from one dropdown: most partners work in
            # more than one region (owner, 2026-09-23).
            "regionNames": request.POST.getlist("region_names"),
            "contactPerson": request.POST.get("contact_person", "").strip(),
            "email": request.POST.get("email", "").strip(),
            "phone": request.POST.get("phone", "").strip(),
            "notes": request.POST.get("notes", "").strip(),
            "expertiseAreas": request.POST.get("expertise", "").strip(),
            "ssaIntervention": chosen["ssa_intervention"],
            "ssaInterventions": chosen["ssa_interventions"],
            "activityCodes": chosen["activity_codes"],
            # Delivery Partner or Loan Partner (owner, 2026-11-06).
            "partnerRole": request.POST.get("partner_role", ""),
        }
        try:
            created = onboard_partner_service(payload, request.user)
        except (BadRequest, ConflictError, Forbidden) as exc:
            message = str(getattr(exc, "detail", exc))
            if is_htmx:
                return HttpResponse(
                    f'<p role="alert" class="edify-note" data-tone="danger">{escape(message)}</p>',
                    status=200,
                )
            messages.error(request, message)
            return redirect(directory_url or "frontend:partners_list")

        messages.success(
            request,
            f"Partner organisation '{created['name']}' added. "
            + (
                "Activate it when it is ready for work, and set up its login."
                if directory_url
                else "A user administrator has been asked to set up its logins."
            ),
        )
        target = directory_url or f"/partners/{created['id']}"
        if is_htmx:
            response = HttpResponse(
                f'<script>window.location.href = "{escape(target)}";</script>'
            )
            response["HX-Trigger"] = "close-drawer"
            return response
        return redirect(target)

    context = {
        **_region_choices(),
        "capability_groups": partner_capabilities.intervention_activity_options(),
        "selected_interventions": [],
        "selected_activities": [],
        "partner_roles": PartnerRole.choices,
        "selected_role": PartnerRole.DELIVERY,
        "can_manage_partner_users": may_manage_partner_users(request.user),
        "drawer_size": "md",
    }
    return render(request, "partials/partners/create_partner_drawer.html", context)


@require_page_permission("partners")
def partner_user_setup_drawer_view(request, partner_id):
    """Set up a partner organisation's login: link, invite, or not yet.

    User administration (PARTNER_USER_MANAGE with USER_MANAGE): Admin and the
    Country Director. Impact Assessment never reaches it — the page refuses
    and so does the service.
    """
    from django.contrib import messages

    from apps.core.exceptions import BadRequest, ConflictError, Forbidden, NotFoundError
    from apps.partners.services import (
        configure_partner_user,
        may_manage_partner_users,
        partner_login,
    )

    if not may_manage_partner_users(request.user):
        return HttpResponseForbidden(
            "Only a user administrator can set up partner logins."
        )
    partner = get_object_or_404(Partner, id=partner_id, deleted_at__isnull=True)

    def drawer(error=None, status=200):
        return render(
            request,
            "partials/partners/user_setup_drawer.html",
            {
                "partner": partner,
                "login": partner_login(partner),
                "validation_error": error,
                "drawer_size": "md",
            },
            status=status,
        )

    if request.method == "POST":
        try:
            updated = configure_partner_user(
                partner.id,
                {
                    "mode": request.POST.get("mode", "").strip(),
                    "email": request.POST.get("email", "").strip(),
                    "name": request.POST.get("login_name", "").strip(),
                    "password": request.POST.get("password", "").strip(),
                },
                request.user,
            )
        except (BadRequest, ConflictError, Forbidden, NotFoundError) as exc:
            return drawer(str(getattr(exc, "detail", exc)))
        label = {
            "configured": "login linked",
            "not_required": "marked as needing no login yet",
        }.get(updated["userSetupStatus"], "updated")
        messages.success(request, f"{partner.name}: {label}.")
        # A login that was just linked or invited opens on its own page, where
        # it is configured like a member of staff's: its status, the
        # invitation, a password set for it (owner, 2026-10-08). With no
        # login there is nothing to configure, and the directory is shown.
        partner.refresh_from_db()
        login = partner_login(partner)
        destination = (
            reverse("frontend:admin_user_detail", args=[login.id])
            if login is not None
            else "/admin-panel/users"
        )
        response = HttpResponse(
            f'<script>window.location.href = "{destination}";</script>'
        )
        response["HX-Trigger"] = "close-drawer"
        return response
    return drawer()


def _partner_location_label(
    activity: Activity, clusters_by_id: dict[str, Cluster]
) -> str:
    if activity.school:
        district = activity.school.district.name if activity.school.district else "—"
        cluster = activity.cluster or clusters_by_id.get(activity.school.cluster_id)
        cluster_name = cluster.name if cluster else "Unclustered"
        return f"{district} / {cluster_name}"
    return activity.cluster.name if activity.cluster else "—"


def _partner_assignment_location_label(
    assignment: PartnerAssignment, clusters_by_id: dict[str, Cluster]
) -> str:
    if assignment.school:
        district = (
            assignment.school.district.name if assignment.school.district else "—"
        )
        cluster = assignment.cluster or clusters_by_id.get(assignment.school.cluster_id)
        cluster_name = cluster.name if cluster else "Unclustered"
        return f"{district} / {cluster_name}"
    return assignment.cluster.name if assignment.cluster else "—"


def _my_plan_activity_url(activity: Activity) -> str:
    """Link to the week that contains a partner-delivered activity."""
    if not activity.planned_date:
        return "/my-plan"
    planned = activity.planned_date
    return (
        f"/my-plan?fy={activity.fy}&month={planned.month}"
        f"&week={min(5, (planned.day - 1) // 7 + 1)}&period=week"
    )


@require_page_permission("partner_detail")
def partner_detail_view(request, partner_id):
    """A partner organisation's profile — the school profile's shape, for the
    organisation that delivers to schools (owner, 2026-09-07).

    Everything a supervisor asks of a partner is here: what it has done (the
    full history of its activities, by kind, with each school or cluster a
    link), who does it (the roster of staff and volunteers, beside the names
    that appear on deliveries but not on the roster), and how much of what it
    was given is finished (completed, still assigned, not completed).
    """

    if request.user.active_role in PARTNER_ROLES and str(
        partner_id
    ) not in resolve_partner_ids(request.user):
        return HttpResponseForbidden("You may only view your own partner organization.")
    partner = get_object_or_404(Partner, id=partner_id, deleted_at__isnull=True)

    from apps.accounts.models import StaffProfile, User
    from apps.core.activity_types import (
        CLUSTER_MEETING_TYPES,
        SSA_TYPES,
        TRAINING_TYPES,
        VISIT_TYPES,
    )
    from apps.core.navigation import get_user_role_slug
    from apps.core.scoping import resolve_user_scope
    from apps.ssa.services import get_ssa_progress_by_fy

    # The whole history, not a window of it: this is the record. Work staff
    # took back from the partner is not part of it: the visit was called off
    # with the withdrawal, and it used to stay here as work the partner had
    # not completed, at a school it was then listed as supporting.
    taken_back = PartnerAssignment.objects.filter(
        partner=partner,
        status__in=PartnerAssignment.RELEASED_STATUSES,
        scheduled_activity_id__isnull=False,
    ).values("scheduled_activity_id")
    activities = list(
        Activity.objects.filter(assigned_partner_id=partner.id, deleted_at__isnull=True)
        .exclude(id__in=taken_back)
        .select_related("school", "cluster")
        .order_by("-planned_date", "-created_at")
    )

    # `responsible_staff_id` may hold a StaffProfile id or a User id (see
    # activities.services); resolve both in two queries rather than one per row.
    staff_ids = {a.responsible_staff_id for a in activities if a.responsible_staff_id}
    names: dict[str, str] = {}
    if staff_ids:
        for sp in StaffProfile.objects.filter(id__in=staff_ids).select_related("user"):
            names[sp.id] = sp.user.name
        for u in User.objects.filter(id__in=staff_ids - set(names)):
            names[u.id] = u.name

    incomplete_statuses = set(STOPPED_ACTIVITY_STATUSES) | {
        "returned",
        "returned_by_ia",
        "returned_by_pl",
    }

    def kind_of(a):
        t = a.activity_type
        if t in TRAINING_TYPES:
            return "Training"
        if t in VISIT_TYPES:
            return "School visit"
        if t in CLUSTER_MEETING_TYPES:
            return "Cluster meeting"
        if t in SSA_TYPES:
            return "SSA / assessment"
        return (t or "").replace("_", " ").title() or "Activity"

    def state_of(a):
        if a.status in COMPLETED_WORK_STATUSES:
            return "completed"
        if a.status in incomplete_statuses:
            return "incomplete"
        return "assigned"

    history = []
    counts = {"completed": 0, "assigned": 0, "incomplete": 0}
    kinds: dict[str, int] = {}
    for a in activities:
        state = state_of(a)
        counts[state] += 1
        kind = kind_of(a)
        kinds[kind] = kinds.get(kind, 0) + 1
        history.append(
            {
                "activity": a,
                "kind": kind,
                "state": state,
                "staff_name": names.get(a.responsible_staff_id or "", ""),
                "delivered_by": a.delivery_contact_name or "",
            }
        )

    # The roster, and the people named on deliveries who are not on it.
    members = list(partner.members.filter(active=True))
    roster_names = {m.name.casefold() for m in members}
    named_on_deliveries: dict[str, int] = {}
    for a in activities:
        n = (a.delivery_contact_name or "").strip()
        if n and n.casefold() not in roster_names:
            named_on_deliveries[n] = named_on_deliveries.get(n, 0) + 1

    assigned_school_ids = (
        PartnerAssignment.objects.filter(partner=partner)
        .exclude(status__in=PartnerAssignment.RELEASED_STATUSES)
        .values_list("school_id", flat=True)
    )
    partner_schools = active_schools().filter(id__in=assigned_school_ids)
    partner_progress = get_ssa_progress_by_fy(partner_schools)

    # The schools this organisation supports — every portfolio school it has
    # visited or trained (owner, 2026-09-07: "so that we can track all the
    # schools supported by the partner and how they are performing"). A
    # cluster training names its attendees in `attended_school_ids`, so both
    # halves are read, as the sign-in strip does. Performance is the school's
    # latest CONFIRMED SSA and the one before it; the delta is what "how they
    # are performing" means to a supervisor.
    from apps.ssa.models import SsaRecord

    support: dict[str, dict] = {}

    def touch(school_id, a, kind):
        if not school_id:
            return
        row = support.setdefault(
            school_id,
            {
                "visits": 0,
                "visits_done": 0,
                "trainings": 0,
                "trainings_done": 0,
                "last": None,
            },
        )
        row[kind] += 1
        if a.status in COMPLETED_WORK_STATUSES:
            row[kind + "_done"] += 1
        if a.planned_date and (row["last"] is None or a.planned_date > row["last"]):
            row["last"] = a.planned_date

    for a in activities:
        kind = (
            "visits"
            if a.activity_type in VISIT_TYPES
            else "trainings"
            if a.activity_type in TRAINING_TYPES
            else None
        )
        if not kind:
            continue
        touch(a.school_id, a, kind)
        for sid in a.attended_school_ids or []:
            if sid != a.school_id:
                touch(sid, a, kind)

    supported_schools = []
    if support:
        schools_by_id = {
            s.id: s
            for s in School.objects.filter(
                id__in=support.keys(), deleted_at__isnull=True
            ).select_related("district")
        }
        latest: dict[str, list] = {}
        for rec in (
            SsaRecord.objects.filter(
                school_id__in=schools_by_id.keys(),
                deleted_at__isnull=True,
                verification_status="confirmed",
            )
            .order_by("school_id", "-date_of_ssa")
            .values_list("school_id", "average_score", "date_of_ssa")
        ):
            bucket = latest.setdefault(rec[0], [])
            if len(bucket) < 2:
                bucket.append(rec)
        for sid, row in support.items():
            school = schools_by_id.get(sid)
            if school is None:
                continue
            scores = latest.get(sid, [])
            current = scores[0][1] if scores else None
            previous = scores[1][1] if len(scores) > 1 else None
            delta = (
                round(current - previous, 1)
                if current is not None and previous is not None
                else None
            )
            supported_schools.append(
                {
                    "school": school,
                    "district": school.district.name if school.district_id else "",
                    **row,
                    "score": current,
                    "score_date": scores[0][2] if scores else None,
                    "delta": delta,
                    "ssa_status": school.get_current_fy_ssa_status_display(),
                }
            )
        supported_schools.sort(
            key=lambda r: (r["last"] is None, r["last"] and -r["last"].toordinal())
        )

    role_slug = get_user_role_slug(request.user)
    scope = resolve_user_scope(request.user)
    # The organisation edits its own bio (owner, 2026-09-07); the roles that
    # run the directory edit any. Same rule services.update() enforces.
    from apps.core.permissions import has_permission
    from apps.core.rbac import Permission
    from apps.partners import profile_lists
    from apps.partners.services import may_manage_partner_users, partner_login

    onboarded_by_name = ""
    if partner.onboarded_by_user_id:
        onboarded_by_name = (
            User.objects.filter(id=partner.onboarded_by_user_id)
            .values_list("name", flat=True)
            .first()
            or ""
        )

    can_edit = (
        request.user.is_superuser
        or (
            scope.country_scope
            and has_permission(request.user, Permission.PARTNER_ORGANISATION_EDIT.value)
        )
        or partner.id in scope.partner_ids
    )
    can_manage_status = request.user.is_superuser or role_slug in {"ADMIN", "CD"}
    team = _team_roster(request, partner, members, named_on_deliveries)

    context = {
        "partner": partner,
        "history": history,
        "counts": counts,
        "kinds": sorted(kinds.items(), key=lambda kv: -kv[1]),
        "total": len(activities),
        "members": members,
        "named_on_deliveries": sorted(
            named_on_deliveries.items(), key=lambda kv: -kv[1]
        ),
        **team,
        "school_count": partner_schools.count(),
        "partner_progress": partner_progress,
        "supported_schools": supported_schools,
        "can_edit": can_edit,
        "can_manage_status": can_manage_status,
        # Partner logins are user administration (owner, 2026-09-15).
        "can_manage_partner_users": may_manage_partner_users(request.user),
        # The account its people sign in with, configured on the page a
        # member of staff's account is (owner, 2026-10-08).
        "partner_login": partner_login(partner),
        # The schools it has been given to visit and the trainings it is due
        # to facilitate (owner, 2026-10-08; apps.partners.profile_lists).
        "visit_schools": profile_lists.visit_schools(partner),
        "partner_trainings": profile_lists.trainings(partner),
        "onboarded_by_name": onboarded_by_name,
        # Kept for the older template contract.
        "activities": activities,
        "completed": counts["completed"],
    }

    # The partnership log for this organisation (owner, 2026-09-13): the
    # engagements the reader may read, the whole history, and the Record
    # button for the Programme Lead and the Country Director. A To-Do or a
    # notification opens a record or the record drawer on load
    # (?engagement=<id>&step=…, ?record=1&source=<observation>).
    from apps.frontend.views import partner_engagement_views

    engagement = partner_engagement_views.engagement_register(
        request, fy=get_operational_fy(), partner_id=partner.id
    )
    if engagement["can_record"] or engagement["rows"]:
        context["engagement"] = engagement
        context["engagement_autoload"] = partner_engagement_views.autoload_drawer(
            request, partner_id=partner.id
        )
    # Planned and completed work with its actions (owner, 2026-09-28).
    from apps.activities import profile_activities as profile_acts

    context["profile_activities"] = profile_acts.profile_activities(
        request, profile_acts.for_partner(partner.id), param="partner_acts"
    )
    # The Partner's assigned portfolio through the shared profile sections
    # (owner's brief, 2026-10-09): assigned, awaiting the Partner's date,
    # scheduled and completed stay four figures, and the work counted is the
    # work this Partner delivers.
    from apps.analytics import profile_intelligence
    from apps.frontend.views.profile_views import profile_context

    context["pi"] = profile_context(
        request,
        profile_intelligence.partner_scope(partner),
        f"/partners/{partner.id}",
        lead=(("profile", "Profile"),),
    )
    return render(request, "pages/partners/detail.html", context)


def _team_roster(request, partner, members=None, named_on_deliveries=None) -> dict:
    """The organisation's team as its table draws it: each person with their
    login and how many schools they look after, then the names on deliveries
    who are not on the roster. Shared by the profile and the Partner Admin's
    Users page (owner, 2026-11-06)."""
    from apps.partners import member_logins, school_team
    from apps.partners.services import manages_roster

    if members is None:
        members = list(partner.members.filter(active=True))
    named_on_deliveries = named_on_deliveries or {}
    # Whoever leads the team splits its schools and gives its people logins
    # (owner, 2026-10-09; apps.partners.member_logins).
    can_split_schools = school_team.may_split_schools(request.user, partner)
    member_school_counts = school_team.school_counts(partner)
    for member in members:
        member.school_count = member_school_counts.get(member.id, 0)
        member.login = member_logins.member_login(member)
    return {
        "roster_rows": [{"kind": "member", "member": m} for m in members]
        + [
            {"kind": "delivery", "name": name, "deliveries": count}
            for name, count in sorted(
                named_on_deliveries.items(), key=lambda kv: -kv[1]
            )
        ],
        "can_manage_roster": manages_roster(request.user, partner),
        "can_split_schools": can_split_schools,
        "can_configure_member_logins": can_split_schools,
    }


def _team_page_url(request, partner_id) -> str:
    """Where a change to the team returns: the Users page it was made from,
    or the organisation's profile."""
    from urllib.parse import urlparse

    came_from = urlparse(request.headers.get("HX-Current-URL") or "").path
    if request.POST.get("next") == "users" or came_from == "/partner/users":
        return reverse("frontend:partner_users")
    return reverse("frontend:partner_detail", kwargs={"partner_id": partner_id})


@require_page_permission("partner_users")
def partner_users_view(request):
    """The Partner Admin's Users page: the team, its logins and schools, and
    Add member (owner, 2026-11-06: "the partner admin ... can add new team
    members. Add the button for add new member of the partner portal under
    users"). A team member does not reach it (apps.partners.member_scope)."""
    from apps.partners.member_logins import leads_team

    partner = (
        Partner.objects.filter(
            id__in=resolve_partner_ids(request.user), deleted_at__isnull=True
        )
        .order_by("name")
        .first()
    )
    if partner is None or not leads_team(request.user, partner):
        return render_access_denied(
            request, "Only the organisation's Partner Admin runs its team."
        )
    team = _team_roster(request, partner)
    return render(
        request,
        "pages/partner/users.html",
        {
            "partner": partner,
            "members": [r["member"] for r in team["roster_rows"]],
            **team,
            "team_next": "users",
        },
    )


@require_page_permission("partner_detail")
def partner_edit_drawer_view(request, partner_id):
    """Edit an organisation's details — its own login may (owner, 2026-09-07:
    "the partner should be able to edit their bio data"), and so may the roles
    that run the directory. Region and SSA intervention are Edify's call, so
    they are editable only from the country-scoped side.

    Same contract as the school edit drawer: the form posts back to itself, a
    rejected submit re-renders the drawer with the reason, and a saved one
    reloads the profile.
    """

    from apps.core.exceptions import BadRequest, Forbidden, NotFoundError
    from apps.core.scoping import resolve_user_scope
    from apps.partners.services import update as update_partner

    partner = get_object_or_404(Partner, id=partner_id, deleted_at__isnull=True)
    scope = resolve_user_scope(request.user)
    from apps.core.permissions import has_permission
    from apps.core.rbac import Permission

    # Country reach is not edit authority: the Accountant and the RVP read
    # every partner and correct none (2026-09-15). The organisation editors
    # are Admin, the Country Director and Impact Assessment.
    country_side = bool(
        request.user.is_superuser
        or (
            scope.country_scope
            and has_permission(request.user, Permission.PARTNER_ORGANISATION_EDIT.value)
        )
    )
    if not (country_side or partner.id in scope.partner_ids):
        return HttpResponseForbidden("You may only edit your own partner organisation.")

    def drawer_context(validation_error=None, selected=None):
        chosen = selected or {}
        stored = list(partner.ssa_interventions or [])
        if not stored and partner.ssa_intervention:
            # Added before the tick-list: its one intervention is its answer.
            stored = [partner.ssa_intervention]
        return {
            "partner": partner,
            "country_side": country_side,
            **_region_choices(partner.regions),
            "capability_groups": partner_capabilities.intervention_activity_options(),
            "selected_interventions": chosen.get("ssa_interventions", stored),
            "selected_activities": chosen.get(
                "activity_codes", list(partner.activity_codes or [])
            ),
            "partner_roles": PartnerRole.choices,
            "selected_role": chosen.get("partner_role", partner.partner_role),
            "validation_error": validation_error,
        }

    if request.method == "POST":
        name = (request.POST.get("name") or "").strip()
        contact = (request.POST.get("contact_person") or "").strip()
        email = (request.POST.get("email") or "").strip().lower()
        phone = (request.POST.get("phone") or "").strip()
        notes = (request.POST.get("notes") or "").strip()
        expertise = (request.POST.get("expertise") or "").strip()
        # Nothing ticked is a valid answer, and the partner-side editor never
        # sees the tick-list at all, so the default is "no change asked for".
        chosen = {
            "ssa_intervention": None,
            "ssa_interventions": [],
            "activity_codes": [],
        }
        payload = {
            "contactPerson": contact,
            "email": email,
            "phone": phone,
            "notes": notes,
            "expertiseAreas": [x.strip() for x in expertise.split(",") if x.strip()],
        }
        if country_side:
            if not name:
                return render(
                    request,
                    "partials/partners/edit_drawer.html",
                    drawer_context("Organisation name is required."),
                )
            payload["name"] = name
            # Every ticked region; none ticked clears them, which is an answer.
            payload["regionNames"] = request.POST.getlist("region_names")
            # Delivery Partner or Loan Partner — Edify's call (owner,
            # 2026-11-06); `update()` links a Loan Partner to its lender.
            if request.POST.get("partner_role"):
                payload["partnerRole"] = request.POST["partner_role"]
            chosen = partner_capabilities.selected_capabilities(
                request.POST.getlist("ssa_interventions"),
                request.POST.getlist("activity_codes"),
            )
        try:
            update_partner(partner.id, payload, request.user)
            if country_side:
                # `update()` does not carry what the organisation does; it is
                # set here, on the country side only. Untick everything and it
                # is recorded as doing nothing in particular, which is an
                # answer — the field was never required.
                partner.ssa_intervention = chosen["ssa_intervention"]
                partner.ssa_interventions = chosen["ssa_interventions"]
                partner.activity_codes = chosen["activity_codes"]
                partner.save(
                    update_fields=[
                        "ssa_intervention",
                        "ssa_interventions",
                        "activity_codes",
                        "updated_at",
                    ]
                )
        except (BadRequest, Forbidden, NotFoundError) as exc:
            return render(
                request,
                "partials/partners/edit_drawer.html",
                drawer_context(str(getattr(exc, "detail", exc))),
            )
        return HttpResponse("<script>window.location.reload();</script>")

    return render(request, "partials/partners/edit_drawer.html", drawer_context())


@require_page_permission("partner_detail")
def partner_status_action(request, partner_id):
    """Activate or deactivate from the profile — the same toggle the directory
    has, for the reader who is already on the organisation's page."""

    from django.contrib import messages

    from apps.core.exceptions import BadRequest, Forbidden, NotFoundError
    from apps.partners.services import set_partner_status

    if request.method != "POST":
        return HttpResponseForbidden("POST required.")
    active = (request.POST.get("active") or "").strip() == "1"
    try:
        updated = set_partner_status(partner_id, active, request.user)
        messages.success(
            request,
            f"'{updated['name']}' {'activated' if active else 'deactivated'}.",
        )
    except (BadRequest, Forbidden, NotFoundError) as exc:
        messages.error(request, str(getattr(exc, "detail", exc)))
    return redirect("frontend:partner_detail", partner_id=partner_id)


@require_page_permission("partner_detail")
def partner_member_drawer(request, partner_id):
    """The Add to roster drawer."""

    partner = get_object_or_404(Partner, id=partner_id, deleted_at__isnull=True)
    from apps.partners.models import PartnerMemberRole

    return render(
        request,
        "partials/partners/member_drawer.html",
        {"partner": partner, "roles": PartnerMemberRole.choices},
    )


@require_page_permission("partner_detail")
def partner_member_action(request, partner_id):
    """Add a person to the roster, or remove one (`action=remove`)."""

    from django.contrib import messages

    from apps.core.exceptions import BadRequest, Forbidden, NotFoundError
    from apps.partners.services import add_member, remove_member

    if request.method != "POST":
        return HttpResponseForbidden("POST required.")
    try:
        if (request.POST.get("action") or "") == "remove":
            remove_member(
                partner_id, (request.POST.get("member_id") or "").strip(), request.user
            )
            messages.success(request, "Removed from the roster.")
        else:
            member = add_member(partner_id, request.POST.dict(), request.user)
            messages.success(request, f"{member.name} added to the roster.")
    except (BadRequest, Forbidden, NotFoundError) as exc:
        if request.headers.get("HX-Request") == "true":
            from apps.core.htmx_errors import error_fragment

            return error_fragment(exc, status=400)
        messages.error(request, str(getattr(exc, "detail", exc)))
    back = _team_page_url(request, partner_id)
    if request.headers.get("HX-Request") == "true":
        response = HttpResponse(status=204)
        response["HX-Redirect"] = back
        return response
    return redirect(back)


@require_page_permission("partner_detail")
def partner_member_login_view(request, partner_id, member_id):
    """A team member's own sign-in: set it up, reset its password, stop it
    or let it sign in again (owner, 2026-10-09: "partner admin onbosrd their
    thea members and configure their logins"; apps.partners.member_logins)."""
    from django.contrib import messages

    from apps.core.exceptions import BadRequest, ConflictError, Forbidden, NotFoundError
    from apps.partners import member_logins
    from apps.partners.models import PartnerMember

    partner = get_object_or_404(Partner, id=partner_id, deleted_at__isnull=True)
    if not member_logins.leads_team(request.user, partner):
        return HttpResponseForbidden(
            "Only the organisation's Partner Admin or an Edify Admin manages "
            "its team's logins."
        )
    member = get_object_or_404(PartnerMember, id=member_id, partner=partner)

    def drawer(error=None):
        member.refresh_from_db()
        return render(
            request,
            "partials/partners/member_login_drawer.html",
            {
                "partner": partner,
                "member": member,
                "login": member_logins.member_login(member),
                "validation_error": error,
                "drawer_size": "md",
            },
        )

    if request.method == "POST":
        action = (request.POST.get("action") or "").strip()
        try:
            if action == "create":
                result = member_logins.create_login(
                    partner.id,
                    member.id,
                    {
                        "email": request.POST.get("email", ""),
                        "password": request.POST.get("password", ""),
                    },
                    request.user,
                )
                said = (
                    f"{result['member']} was emailed an invitation to set a password."
                    if result["invited"]
                    else f"{result['member']} can sign in with {result['email']} "
                    "and will be asked to choose a new password."
                )
            elif action == "reset_password":
                result = member_logins.reset_password(
                    partner.id,
                    member.id,
                    request.POST.get("new_password", ""),
                    request.user,
                )
                said = f"Password reset for {result['member']}."
            elif action in ("activate", "deactivate"):
                result = member_logins.set_active(
                    partner.id, member.id, action == "activate", request.user
                )
                said = (
                    f"{result['member']} can sign in again."
                    if result["active"]
                    else f"{result['member']} can no longer sign in."
                )
            else:
                raise BadRequest("Choose what to do with this login.")
        except (BadRequest, ConflictError, Forbidden, NotFoundError) as exc:
            if request.headers.get("HX-Request") == "true":
                return drawer(str(getattr(exc, "detail", exc)))
            messages.error(request, str(getattr(exc, "detail", exc)))
            return redirect(_team_page_url(request, partner.id))
        messages.success(request, said)
        back = _team_page_url(request, partner.id)
        if request.headers.get("HX-Request") == "true":
            response = HttpResponse(status=204)
            response["HX-Redirect"] = back
            return response
        return redirect(back)
    return drawer()


@require_page_permission("partner_detail")
def partner_member_schools_view(request, partner_id, member_id):
    """The schools one team member looks after: the drawer and its save
    (owner, 2026-10-09; apps.partners.school_team)."""
    from django.contrib import messages

    from apps.core.exceptions import BadRequest, Forbidden, NotFoundError
    from apps.partners import school_team
    from apps.partners.models import PartnerMember

    partner = get_object_or_404(Partner, id=partner_id, deleted_at__isnull=True)
    if not school_team.may_split_schools(request.user, partner):
        return HttpResponseForbidden(
            "Only the organisation's Partner Admin or an Edify Admin assigns "
            "its schools to its team members."
        )
    member = get_object_or_404(PartnerMember, id=member_id, partner=partner)

    def drawer(error=None):
        holders = school_team.members_by_school(partner)
        rows = []
        for school in school_team.held_schools(partner):
            holder = holders.get(school.id)
            rows.append(
                {
                    "school": school,
                    "mine": holder is not None and holder.id == member.id,
                    "other": holder.name
                    if holder is not None and holder.id != member.id
                    else "",
                }
            )
        return render(
            request,
            "partials/partners/member_schools_drawer.html",
            {
                "partner": partner,
                "member": member,
                "schools": rows,
                "validation_error": error,
                "drawer_size": "md",
            },
        )

    if request.method == "POST":
        try:
            result = school_team.set_member_schools(
                partner.id, member.id, request.POST.getlist("school_ids"), request.user
            )
        except (BadRequest, Forbidden, NotFoundError) as exc:
            return drawer(str(getattr(exc, "detail", exc)))
        messages.success(
            request,
            f"{result['member']} now looks after {result['schools']} "
            f"school{'' if result['schools'] == 1 else 's'}.",
        )
        response = HttpResponse(status=204)
        response["HX-Redirect"] = _team_page_url(request, partner.id)
        return response
    return drawer()


@require_page_permission("partner_today")
def partner_today_view(request):
    """Retired 2026-08-20: the partner's home is Assigned Activities; their
    plan lives on My Plan. Old bookmarks land safely."""
    from django.shortcuts import redirect as _redirect

    return _redirect("/partner/assigned-schools")


#: The partner's Activity Log lists this many activities and assignments
#: awaiting a date; Assigned Activities reads this many assignments; both
#: count these statuses as awaiting the partner's schedule. Go's
#: internal/partnerassigned reads the same from rules.json.
PARTNER_LOG_LIMIT = 60
PARTNER_ASSIGNMENTS_LIMIT = 200
PARTNER_AWAITING_STATUSES = ("assigned", "pending_scheduling")


@require_page_permission("partner_schools")
def partner_schools_view(request):
    """Partner's assigned schools."""
    user = request.user
    partner_ids = resolve_partner_ids(user)
    # A school whose only work with the partner was called off is not one it
    # works with (owner, 2026-10-08: "the cancelled activities should not
    # remain counting").
    school_ids = (
        Activity.objects.filter(
            assigned_partner_id__in=partner_ids,
            deleted_at__isnull=True,
        )
        .exclude(status__in=NOT_IN_PLAN_ACTIVITY_STATUSES)
        .values_list("school_id", flat=True)
        .distinct()
    )
    schools = School.objects.filter(
        id__in=school_ids, deleted_at__isnull=True
    ).order_by("name")

    context = {"schools": schools, "total": schools.count()}
    return render(request, "pages/partner/schools.html", context)


@require_page_permission("partner_activities")
def partner_activities_view(request):
    """Partner activities log."""
    user = request.user
    status_filter = request.GET.get("status", "")
    partner_ids = resolve_partner_ids(user)
    activities = (
        Activity.objects.filter(
            assigned_partner_id__in=partner_ids,
            deleted_at__isnull=True,
        )
        .select_related("school", "cluster")
        # The id settles work planned for the same day, so the log's order
        # never falls to the query plan.
        .order_by("-planned_date", "-id")
    )
    if status_filter:
        activities = activities.filter(status=status_filter)
    else:
        # The log is the work the partner holds or has done. Work that was
        # called off is read by asking for it (`?status=cancelled`), and is
        # not in the count (owner, 2026-10-08).
        activities = activities.exclude(status__in=NOT_IN_PLAN_ACTIVITY_STATUSES)
    activities = list(activities[:PARTNER_LOG_LIMIT])
    assignments = list(
        PartnerAssignment.objects.filter(
            partner_id__in=partner_ids,
            status__in=PARTNER_AWAITING_STATUSES,
        )
        .select_related(
            "school",
            "cluster",
            "catalogue_item",
            "training_course",
            "source_ssa",
        )
        .prefetch_related("allowed_catalogue_items")
        .order_by("scheduled_date", "created_at")[:PARTNER_LOG_LIMIT]
    )
    context = {
        "activities": activities,
        "assignments": assignments,
        "total": len(activities),
        "status_filter": status_filter,
    }
    return render(request, "pages/partner/activities.html", context)


# Scheduling is reached from Assigned Schools, the page a team member keeps
# (owner, 2026-11-06), so it is that page's, not Completed & Payments'.
@require_page_permission("partner_schools")
def partner_schedule_assignment_drawer(request, assignment_id):
    from apps.partners.member_scope import narrow_to_member, sees_money

    partner_ids = resolve_partner_ids(request.user)
    assignment = get_object_or_404(
        narrow_to_member(
            PartnerAssignment.objects.select_related(
                "school", "cluster", "catalogue_item", "training_course", "source_ssa"
            ).prefetch_related("allowed_catalogue_items"),
            request.user,
        ),
        id=assignment_id,
        partner_id__in=partner_ids,
        status__in=["assigned", "pending_scheduling"],
    )
    _ensure_assignment_item(assignment)
    from apps.planning.visit_gate import visit_gates

    _annotate_schedule_gate(
        assignment,
        visit_gates([assignment.school]) if assignment.school_id else {},
    )
    if not assignment.can_schedule:
        # The queue greys the button out; a stale page still gets the reason
        # rather than a form the service will refuse.
        return render(
            request,
            "partials/schools/drawer_error.html",
            {"error": assignment.schedule_blocked_reason},
        )
    assignment.purpose_label = visit_purpose_label(assignment.purpose_of_visit, "")
    from apps.partners import delivery_team, school_team

    return render(
        request,
        "partials/partners/schedule_assignment_drawer.html",
        {
            "assignment": assignment,
            "approved_item": assignment.catalogue_item,
            # The Partner Admin is the only one shown what the work pays
            # (owner, 2026-11-06: "the scheduling drawer should not have the
            # cost (40000) labels" for a team member).
            "cost_preview": _partner_cost_preview(assignment)
            if sees_money(request.user)
            else None,
            # Who goes is chosen from the organisation's team (owner,
            # 2026-10-08), the person signed in among them.
            "team": delivery_team.team_names(assignment.partner, request.user),
            # The member the organisation gave this school to is offered
            # first (owner, 2026-10-09), else the person signed in.
            "chosen_member": school_team.member_for(
                assignment.partner, assignment.school_id
            )
            or request.user.name,
            # Work is scheduled today onwards (fy_policy.assert_date_plannable),
            # so the calendar offers no day before it.
            "earliest_day": timezone.localdate().isoformat(),
            "drawer_size": "md",
        },
    )


def _partner_cost_preview(assignment) -> dict | None:
    """What scheduling this handover will price it at — the same Cost
    Catalogue recipe the schedule applies (budget.costing_service.preview),
    read before the Partner commits to a date (2026-09-27 client partner
    review: the drawer said nothing of the payment, which the Partner only
    learnt from the invoice). None when the handover names no approved work.
    """
    item = assignment.catalogue_item
    if item is None:
        return None
    from apps.budget.costing_service import preview

    try:
        result = preview(
            {
                "activityType": item.workflow_kind
                or assignment.expected_activity_type
                or "school_visit",
                "catalogueItemId": item.id,
                "costingProfile": getattr(item, "costing_profile", None),
                "deliveryType": "partner",
                "fy": get_operational_fy(),
            }
        )
    except Exception:  # noqa: BLE001 - a preview never blocks scheduling
        return None
    return {
        "amount": result["amount"],
        "labels": [line["label"] for line in result["lines"] if line.get("amount")],
        "missing": bool(result["costMissing"]),
    }


@require_page_permission("partner_schools")
def partner_schedule_assignment_action(request, assignment_id):
    if request.method != "POST":
        return HttpResponse("Method not allowed", status=405)
    from apps.partners.member_scope import narrow_to_member

    partner_ids = resolve_partner_ids(request.user)
    assignment = get_object_or_404(
        narrow_to_member(PartnerAssignment.objects.all(), request.user),
        id=assignment_id,
        partner_id__in=partner_ids,
        status__in=["assigned", "pending_scheduling"],
    )
    try:
        from apps.partners import delivery_team
        from apps.partners.services import schedule_activity

        schedule_activity(
            assignment.id,
            {
                "scheduledDate": request.POST.get("scheduled_date"),
                # One of the organisation's team, as the team spells it.
                "deliveryContactName": delivery_team.on_team(
                    assignment.partner,
                    request.POST.get("delivery_contact_name"),
                    request.user,
                ),
                "requireCatalogue": True,
            },
            request.user,
        )
        from apps.frontend.views.planning_views import _saved_without_leaving

        return _saved_without_leaving(
            "Activity scheduled successfully.",
            plan_url="/my-plan",
            plan_link_label="Open My Plan",
        )
    except Exception as exc:
        from apps.core.htmx_errors import error_fragment

        return error_fragment(exc, status=400)


@require_page_permission("partner_activities")
def partner_delivery_member_view(request, activity_id):
    """Name, or change, the team member who delivers one of the organisation's
    activities (owner, 2026-10-08: the calendar "should show ... who is
    executing them from among the onboarded partner team member"). GET draws
    the drawer; POST saves and reloads the page it was opened from, which
    shows the name."""
    from django.contrib import messages

    from apps.core.htmx_errors import error_fragment
    from apps.partners import delivery_team

    partner_ids = resolve_partner_ids(request.user)
    activity = get_object_or_404(
        Activity.objects.select_related("school", "cluster"),
        Q(assigned_partner_id__in=partner_ids)
        | Q(facilitating_partner_id__in=partner_ids),
        id=activity_id,
        deleted_at__isnull=True,
    )
    partner = get_object_or_404(
        Partner, id=delivery_team.partner_of(activity, partner_ids)
    )
    from apps.partners.member_logins import leads_team

    if not leads_team(request.user, partner):
        return render(
            request,
            "partials/schools/drawer_error.html",
            {
                "error": "Your organisation's Partner Admin chooses who "
                "delivers each piece of work."
            },
            status=403 if request.method == "POST" else 200,
        )
    if request.method == "POST":
        try:
            result = delivery_team.name_member(
                activity.id, request.POST.get("delivery_contact_name"), request.user
            )
        except Exception as exc:  # noqa: BLE001 - said in the drawer
            return error_fragment(exc, status=400)
        messages.success(request, f"{result['deliveredBy']} will deliver this work.")
        response = HttpResponse(status=200)
        response["HX-Trigger"] = "close-drawer"
        response["HX-Refresh"] = "true"
        return response
    if not delivery_team.may_rename(activity):
        return render(
            request,
            "partials/schools/drawer_error.html",
            {
                "error": "This work is finished or was called off; who "
                "delivered it is part of its record now."
            },
        )
    from apps.core.activity_types import TRAINING_TYPES
    from apps.core.clock import local_day

    place = activity.school or activity.cluster
    return render(
        request,
        "partials/partners/delivery_member_drawer.html",
        {
            "activity": activity,
            "partner": partner,
            "team": delivery_team.team_names(partner, request.user),
            "work_noun": "training"
            if activity.activity_type in TRAINING_TYPES
            else "work",
            "work_title": activity.activity_name_snapshot
            or activity.get_activity_type_display(),
            "work_place": getattr(place, "name", ""),
            "work_date": local_day(activity.scheduled_date)
            if activity.scheduled_date
            else activity.planned_date,
            "drawer_size": "md",
        },
    )


@require_page_permission("partner_activities")
def partner_return_assignment_drawer(request, assignment_id):
    """The Return form. Scoped and state-checked here as well as in the service.

    The status filter is not decoration: without it the drawer would open for
    an already-scheduled assignment and offer an action the service will
    refuse, which reads to the partner as a broken button rather than a rule.
    """
    from apps.partners.models import PartnerAssignment, PartnerReturnReason
    from apps.partners.services import (
        RETURN_REASON_MAX_LENGTH,
        RETURN_REASON_MIN_LENGTH,
    )

    partner_ids = resolve_partner_ids(request.user)
    assignment = get_object_or_404(
        PartnerAssignment.objects.select_related(
            "school", "cluster", "catalogue_item", "training_course"
        ),
        id=assignment_id,
        partner_id__in=partner_ids,
        status__in=PartnerAssignment.UNSCHEDULED_STATUSES,
    )
    return render(
        request,
        "partials/partners/return_assignment_drawer.html",
        {
            "assignment": assignment,
            "reason_categories": PartnerReturnReason.choices,
            "reason_min": RETURN_REASON_MIN_LENGTH,
            "reason_max": RETURN_REASON_MAX_LENGTH,
            "drawer_size": "md",
        },
    )


@require_page_permission("partner_activities")
def partner_return_assignment_action(request, assignment_id):
    if request.method != "POST":
        return HttpResponse("Method not allowed", status=405)
    try:
        from apps.partners.services import return_assignment

        return_assignment(
            assignment_id,
            {
                "reason_category": request.POST.get("reason_category"),
                "reason": request.POST.get("reason"),
            },
            request.user,
        )
        # A returned assignment leaves the intake — show the updated list.
        response = HttpResponse(
            '<script>window.location.href="/partner/assigned-schools";</script>'
        )
        response["HX-Trigger"] = "close-drawer"
        return response
    except Exception as exc:
        from apps.core.htmx_errors import error_fragment

        return error_fragment(
            exc, action="Could not return this assignment", status=400
        )


@require_page_permission("partner_evidence")
def partner_evidence_view(request):
    """Partner evidence upload list."""
    user = request.user
    partner_ids = resolve_partner_ids(user)
    activity_ids = Activity.objects.filter(
        assigned_partner_id__in=partner_ids,
        deleted_at__isnull=True,
    ).values_list("id", flat=True)
    evidence = (
        EvidenceRecord.objects.filter(activity_id__in=activity_ids)
        .select_related("activity", "activity__school")
        .order_by("-created_at")[:50]
    )

    pending = Activity.objects.filter(
        assigned_partner_id__in=partner_ids,
        status__in=COMPLETED_WORK_STATUSES,
        evidence__isnull=True,
        deleted_at__isnull=True,
    ).select_related("school")[:10]

    context = {"evidence": evidence, "pending": pending}
    return render(request, "pages/partner/evidence.html", context)


@require_page_permission("partner_my_plan")
def partner_my_plan_view(request):
    """Redirect legacy partner plan view to unified my-plan view."""
    from django.shortcuts import redirect

    return redirect("/my-plan")


@require_page_permission("partner_my_plan")
def partner_invoice_drawer(request):
    """The partner's PERIOD invoice drawer. One invoice sums all their
    planned activity costs for the chosen week/month/quarter, grouped by
    category; the entered amount must equal the fetched period total."""
    from datetime import date as _date

    from apps.core.exceptions import BadRequest, Forbidden
    from apps.fund_requests.partner_invoices import invoice_basis

    kind = (request.GET.get("period_kind") or "month").strip()
    instalment = (request.GET.get("instalment") or "advance").strip()
    anchor_raw = (request.GET.get("anchor") or "").strip()
    try:
        anchor = _date.fromisoformat(anchor_raw[:10]) if anchor_raw else _date.today()
    except ValueError:
        anchor = _date.today()
    try:
        basis = invoice_basis(request.user, kind, anchor, instalment)
        basis_error = None
    except (BadRequest, Forbidden) as exc:
        basis, basis_error = None, str(exc)
    return render(
        request,
        "partials/partner/invoice_drawer.html",
        {
            "basis": basis,
            "basis_error": basis_error,
            "kind": kind,
            "instalment": instalment,
            "anchor": anchor.isoformat(),
        },
    )


@require_page_permission("partner_my_plan")
def partner_invoice_submit(request):
    """POST multipart — create the period invoice and route it to the PL."""
    from datetime import date as _date

    from django.http import HttpResponse

    from apps.core.exceptions import BadRequest, Forbidden
    from apps.fund_requests.partner_invoices import submit_invoice

    if request.method != "POST":
        return HttpResponse("Method not allowed", status=405)
    try:
        anchor = _date.fromisoformat((request.POST.get("anchor") or "")[:10])
        result = submit_invoice(
            request.user,
            (request.POST.get("period_kind") or "month").strip(),
            anchor,
            (request.POST.get("instalment") or "advance").strip(),
            # The platform totals the invoice; a total is checked only when
            # an older page still sends one.
            request.POST.get("entered_total"),
            request.FILES.get("invoice_file"),
        )
    except (BadRequest, Forbidden, ValueError) as exc:
        from django.utils.html import escape

        return HttpResponse(
            f'<div class="p-3 rounded-surface bg-rose-50 text-rose-700 '
            f'text-[12px] font-bold" role="alert">{escape(str(exc))}</div>',
            status=400,
        )
    from django.utils.html import escape

    label = "50% advance" if result["invoiceType"] == "advance" else "balance"
    count = len(result["invoices"])
    leads = [i["lead"] for i in result["invoices"] if i["lead"]]
    if count == 1:
        sent_to = (
            f"is with {escape(leads[0])}, the Programme Lead, for confirmation"
            if leads
            else "is with Edify's finance team for confirmation"
        )
        what = f"Invoice for {escape(result['label'])} sent"
    else:
        sent_to = "is with each Programme Lead for confirmation"
        what = f"{count} invoices for {escape(result['label'])} sent"
    response = HttpResponse(
        '<div class="p-3 rounded-surface bg-emerald-50 text-emerald-800 '
        f'text-[13px] font-bold" role="status">{what}: the {label} of UGX '
        f"{result['payable']:,} {sent_to}.</div>"
        "<script>window.setTimeout(function () {"
        'window.location.href = "/my-plan";'
        "}, 1100);</script>"
    )
    response["HX-Trigger"] = "close-drawer"
    return response


@require_page_permission("dashboard")
def partner_invoice_document_view(request, invoice_id):
    """An invoice as the platform wrote it, to read and to print: for the
    organisation it belongs to, the Programme Lead it is addressed to, and
    Finance (apps.fund_requests.partner_invoices.invoice_document)."""
    from django.http import Http404

    from apps.core.exceptions import BadRequest, Forbidden
    from apps.fund_requests.partner_invoices import invoice_document

    try:
        doc = invoice_document(invoice_id, request.user)
    except Forbidden:
        # The page's own words: what an exception carries is not written
        # into a response.
        return HttpResponseForbidden("This invoice is not yours to open.")
    except BadRequest:
        raise Http404("Invoice not found.")
    return render(request, "pages/partner/invoice_document.html", {"doc": doc})


@require_page_permission("partner_assignments")
def partner_assignments_view(request):
    """Assigned Activities — the partner's home. Everything assigned to
    their organisation: what still needs scheduling (with the schedule
    drawer), and what is already scheduled (which lives on in My Plan)."""
    partner_ids = resolve_partner_ids(request.user)
    assignments = list(
        PartnerAssignment.objects.filter(partner_id__in=partner_ids)
        .select_related("school", "cluster", "catalogue_item", "training_course")
        .order_by("-created_at")[:PARTNER_ASSIGNMENTS_LIMIT]
    )
    pending = [a for a in assignments if a.status in PARTNER_AWAITING_STATUSES]
    scheduled = [a for a in assignments if a.status == "partner_scheduled"]
    return render(
        request,
        "pages/partner/assignments.html",
        {
            "pending": pending,
            "scheduled": scheduled,
            "mobile_primary_action": {
                "label": "Schedule assigned work" if pending else "Open My Plan",
                "url": "/partner/assignments" if pending else "/partner/my-plan",
            },
        },
    )


# ── §2 classification: scope, not venue, decides the category ────────────────
_CLUSTER_SCOPE_TYPES = {
    "cluster_training",
    "cluster_meeting",
    "cluster_meeting_ssa_review",
    "cluster_training_ssa_collection",
    "training",
}


def _ensure_assignment_item(assignment):
    """The approved Catalogue Activity is the ASSIGNER's decision — the
    partner never chooses one. Rows written before the pin became mandatory
    self-heal from their recorded purpose (one active standard-support item
    per workflow kind, by DB constraint)."""
    if assignment.catalogue_item_id:
        return assignment
    from apps.activity_catalogue.services import resolve_assignment_item

    resolved = resolve_assignment_item(
        purpose_of_visit=assignment.purpose_of_visit or None,
        expected_activity_type=assignment.expected_activity_type or None,
    )
    if resolved is not None:
        assignment.catalogue_item = resolved
        assignment.catalogue_snapshot = resolved.snapshot()
        assignment.save(
            update_fields=["catalogue_item", "catalogue_snapshot", "updated_at"]
        )
    return assignment


def _assignment_is_school_scoped(assignment) -> bool:
    """One specific school = a School Visit, whatever the intervention.
    Cluster/group scope = an Assigned Activity, wherever it is held."""
    if assignment.cluster_id:
        return False
    if (assignment.expected_activity_type or "") in _CLUSTER_SCOPE_TYPES:
        return False
    return bool(assignment.school_id)


def _assigned_intake(request, *, school_scoped: bool):
    from apps.partners.member_scope import narrow_to_member

    partner_ids = resolve_partner_ids(request.user)
    # A team member reads only the schools given to them (owner, 2026-11-06).
    queue = narrow_to_member(
        PartnerAssignment.objects.filter(
            partner_id__in=partner_ids,
            status__in=["assigned", "pending_scheduling", "returned"],
        ),
        request.user,
    )
    assignments = [
        a
        for a in queue.select_related(
            "school", "school__district", "cluster", "catalogue_item"
        ).order_by("-created_at")[:300]
        if _assignment_is_school_scoped(a) is school_scoped
    ]
    from apps.accounts.models import User as _User

    names = dict(
        _User.objects.filter(
            id__in={a.assigning_staff_id for a in assignments if a.assigning_staff_id}
        ).values_list("id", "name")
    )
    from apps.accounts.models import StaffProfile as _SP

    sp_names = dict(
        _SP.objects.filter(
            id__in={a.assigning_staff_id for a in assignments if a.assigning_staff_id}
        ).values_list("id", "user__name")
    )
    # The school's own visit rule (owner, 2026-09-15): a client school is
    # a capped allowance, a core school's partner side holds two visits. The
    # Schedule button greys out with the reason; Return stays available.
    from apps.planning.visit_gate import visit_gates

    gate_map = visit_gates([a.school for a in assignments if a.school_id])
    for a in assignments:
        _annotate_schedule_gate(a, gate_map)
        a.assigned_by_name = (
            names.get(a.assigning_staff_id) or sp_names.get(a.assigning_staff_id) or "—"
        )
        # §2.3 — the partner sees the simple category; the governed subtype
        # stays authoritative underneath for evidence/costing/Salesforce.
        a.facing_category = "School Visit" if school_scoped else "Cluster Activity"
        _ensure_assignment_item(a)
        a.subtype_label = (
            a.catalogue_item.display_name
            if a.catalogue_item_id
            else (a.expected_activity_type or "").replace("_", " ").title()
        )
        # Coded purpose first ("SSA Support", never the ssa_support token);
        # the staff member's free-text reason only when nothing coded exists.
        a.purpose_label = (
            visit_purpose_label(a.purpose_of_visit, "") or a.purpose or "—"
        )
    return assignments


def _annotate_schedule_gate(assignment, gate_map) -> None:
    """``can_schedule`` / ``schedule_blocked_reason`` on a partner assignment,
    from the school's visit gate. Cluster work and returned rows are not
    gated here."""
    from apps.partners.handover_policy import past_school_rules
    from apps.planning.visit_gate import is_gated_visit

    assignment.can_schedule = True
    assignment.schedule_blocked_reason = ""
    gate = gate_map.get(assignment.school_id) if assignment.school_id else None
    if gate is None or assignment.status not in ("assigned", "pending_scheduling"):
        return
    # A project's hand-over goes past the gate's partner refusal for now
    # (owner, 2026-10-05), as the door that dates it does.
    if past_school_rules(project_id=assignment.project_id):
        return
    # An assignment with no recorded type is a school visit: that is what a
    # school-scoped handover is (see _assignment_is_school_scoped).
    activity_type = (
        assignment.catalogue_item.workflow_kind
        if assignment.catalogue_item_id
        else (
            assignment.expected_activity_type
            or ("core_visit" if gate.rule == "core" else "school_visit")
        )
    )
    if not is_gated_visit(gate.rule, activity_type, assignment.catalogue_item):
        return
    assignment.can_schedule = gate.partner_can_schedule
    assignment.schedule_blocked_reason = gate.partner_reason


@require_page_permission("partner_schools")
def partner_assigned_schools_view(request):
    """§3 Assigned Schools — school-based work awaiting the partner's
    Schedule-or-Return decision. One click opens the assignment detail."""
    from apps.partners.member_scope import is_team_member

    return render(
        request,
        "pages/partner/assigned_list.html",
        {
            "rows": _assigned_intake(request, school_scoped=True),
            "page_title": "Assigned Schools",
            "page_blurb": (
                "Schools Edify has assigned to your organisation. Open one to "
                "review the brief, then Schedule it or Return it."
            ),
            "school_scoped": True,
            "can_return": not is_team_member(request.user),
        },
    )


@require_page_permission("partner_assignments")
def partner_assigned_activities_view(request):
    """§4 Assigned Activities — cluster/group work awaiting the decision."""
    from apps.partners.member_scope import is_team_member

    return render(
        request,
        "pages/partner/assigned_list.html",
        {
            "rows": _assigned_intake(request, school_scoped=False),
            "page_title": "Assigned Activities",
            "page_blurb": (
                "Trainings, cluster meetings and other group work assigned to "
                "your organisation."
            ),
            "school_scoped": False,
            "can_return": not is_team_member(request.user),
        },
    )


# Opened from Assigned Schools as well as Assigned Activities, so it is the
# page a team member keeps (owner, 2026-11-06).
@require_page_permission("partner_schools")
def partner_assignment_detail_view(request, assignment_id):
    """§5 the assignment-acceptance surface: read-only brief with exactly two
    decisions — Schedule (primary) and Return (secondary). A team member is
    shown Schedule alone: their only work is to schedule (owner,
    2026-11-06)."""
    from apps.partners.member_scope import is_team_member, narrow_to_member

    partner_ids = resolve_partner_ids(request.user)
    assignment = get_object_or_404(
        narrow_to_member(
            PartnerAssignment.objects.select_related(
                "school", "school__district", "cluster", "catalogue_item", "source_ssa"
            ),
            request.user,
        ),
        id=assignment_id,
        partner_id__in=partner_ids,
    )
    school_scoped = _assignment_is_school_scoped(assignment)
    assignment.facing_category = "School Visit" if school_scoped else "Cluster Activity"
    _ensure_assignment_item(assignment)
    assignment.subtype_label = (
        assignment.catalogue_item.display_name
        if assignment.catalogue_item_id
        else (assignment.expected_activity_type or "").replace("_", " ").title()
    )
    assignment.purpose_label = (
        visit_purpose_label(assignment.purpose_of_visit, "")
        or assignment.purpose
        or "—"
    )
    can_decide = assignment.status in ("assigned", "pending_scheduling")
    from apps.planning.visit_gate import visit_gates

    _annotate_schedule_gate(
        assignment,
        visit_gates([assignment.school]) if assignment.school_id else {},
    )
    return render(
        request,
        "pages/partner/assignment_detail.html",
        {
            "a": assignment,
            "can_decide": can_decide,
            "can_return": not is_team_member(request.user),
            "back_url": "/partner/assigned-schools"
            if school_scoped
            else "/partner/assigned-activities",
        },
    )


@require_page_permission("partner_activities")
def partner_completed_payments_view(request):
    """§14 Completed & Payments — where every submitted school or activity
    stands: IA review, Salesforce, and payment, in partner-facing language."""
    partner_ids = resolve_partner_ids(request.user)
    tab = "activities" if request.GET.get("tab") == "activities" else "schools"
    activities = list(
        Activity.objects.filter(
            assigned_partner_id__in=partner_ids,
            deleted_at__isnull=True,
            status__in=[
                "completed",
                "submitted_to_ia",
                "awaiting_ia_verification",
                "returned",
                "returned_by_ia",
                "ia_verified",
                "accountant_confirmed",
                "closed",
            ],
        )
        .select_related("school", "cluster")
        .order_by("-scheduled_date")[:200]
    )
    from apps.fund_requests.finance_models import PartnerInvoiceItem, PartnerPayment

    payments: dict[str, list] = {}
    for payment in PartnerPayment.objects.filter(
        activity_id__in=[a.id for a in activities]
    ):
        payments.setdefault(payment.activity_id, []).append(payment)

    # §13.3 the in-flight invoice dimension: an activity sitting on a live
    # period invoice is "processing" (with the PL) or "awaiting the
    # accountant" (confirmed) — distinct from eligible-but-uninvoiced.
    invoice_stage: dict[str, str] = {}
    for item in PartnerInvoiceItem.objects.filter(
        activity_id__in=[a.id for a in activities],
        invoice__status__in=("submitted_to_pl", "confirmed_by_pl"),
    ).select_related("invoice"):
        stage = (
            "awaiting_accountant"
            if item.invoice.status == "confirmed_by_pl"
            else "processing"
        )
        # Awaiting-accountant outranks processing if both somehow exist.
        if invoice_stage.get(item.activity_id) != "awaiting_accountant":
            invoice_stage[item.activity_id] = stage

    rows = []
    for a in activities:
        school_scoped = bool(a.school_id) and a.activity_type not in (
            _CLUSTER_SCOPE_TYPES
        )
        if (tab == "schools") is not school_scoped:
            continue
        paid_rows = payments.get(a.id, [])
        paid_total = sum(p.amount_paid for p in paid_rows)
        cleared = any(p.payment_type == "clearance" for p in paid_rows)
        # §14.4 partner-facing language, three dimensions honest underneath.
        if a.status in ("awaiting_ia_verification", "submitted_to_ia", "completed"):
            ia_label, ia_tone = "Under IA Review", "info"
        elif a.status in ("returned", "returned_by_ia"):
            ia_label, ia_tone = "Returned for Correction", "danger"
        else:
            ia_label, ia_tone = "Verified", "success"
        sf_label = "Confirmed" if a.salesforce_activity_id else "Pending"
        stage = invoice_stage.get(a.id)
        if cleared:
            pay_label, pay_tone = "Paid", "success"
        elif stage == "awaiting_accountant":
            pay_label, pay_tone = "Awaiting Accountant", "warning"
        elif stage == "processing":
            pay_label, pay_tone = "Payment Processing", "info"
        elif paid_rows:
            pay_label, pay_tone = "Advance Paid — Balance Pending", "info"
        elif ia_label == "Verified":
            pay_label, pay_tone = "Awaiting Payment", "warning"
        else:
            pay_label, pay_tone = "Not Yet Eligible", "neutral"
        last_payment = paid_rows[-1] if paid_rows else None
        rows.append(
            {
                "activity": a,
                "ia_label": ia_label,
                "ia_tone": ia_tone,
                "sf_label": sf_label,
                "pay_label": pay_label,
                "pay_tone": pay_tone,
                "paid_total": paid_total,
                "payment_date": last_payment.payment_date if last_payment else None,
                "payment_reference": (
                    last_payment.payment_reference if last_payment else ""
                ),
            }
        )
    return render(
        request,
        "pages/partner/completed_payments.html",
        {"rows": rows, "tab": tab},
    )


# ── §9 The partner activity workroom ─────────────────────────────────────────
# One page per activity: Start → actuals + evidence → Submit Evidence to IA.
# The page adapts to the activity's state instead of scattering the flow
# across drawers, and it is the target of every partner To-Do link.

_WORKROOM_STARTABLE = (
    "scheduled",
    "partner_scheduled",
    "assigned_to_partner",
    "rescheduled",
)
_WORKROOM_OPEN = (
    "completion_started",
    "in_progress",
    "evidence_uploaded",
    "evidence_accepted",
    "salesforce_id_required",
    "returned",
    "returned_by_pl",
    "returned_by_ia",
)
_WORKROOM_SUBMITTED = ("awaiting_ia_verification",)
_WORKROOM_DONE = ("ia_verified", "accountant_confirmed", "completed", "closed")


def _own_partner_activity(request, activity_id):
    partner_ids = resolve_partner_ids(request.user)
    return get_object_or_404(
        Activity.objects.select_related("school", "school__district", "cluster"),
        id=activity_id,
        assigned_partner_id__in=partner_ids,
        delivery_type="partner",
        deleted_at__isnull=True,
    )


@require_page_permission("partner_evidence")
def partner_activity_workroom_view(request, activity_id):
    from apps.evidence import form_document
    from apps.evidence.requirements import checklist, evidence_optional
    from apps.activities.services import sf_kind_for_activity

    a = _own_partner_activity(request, activity_id)
    assignment = (
        PartnerAssignment.objects.select_related("source_ssa", "catalogue_item")
        .filter(scheduled_activity_id=a.id)
        .first()
    )
    evidence = list(
        EvidenceRecord.objects.filter(activity_id=a.id, quarantined=False).order_by(
            "-created_at"
        )
    )
    state = (
        "startable"
        if a.status in _WORKROOM_STARTABLE
        else "submitted"
        if a.status in _WORKROOM_SUBMITTED
        else "done"
        if a.status in _WORKROOM_DONE
        else "returned"
        if a.status in ("returned", "returned_by_pl", "returned_by_ia")
        else "open"
    )
    member_schools = []
    if a.cluster_id:
        member_schools = list(
            active_schools().filter(cluster_id=a.cluster_id).order_by("name")
        )
    visit_feedback = getattr(a, "school_visit_feedback", None)
    context = {
        "a": a,
        "assignment": assignment,
        "partner_org": Partner.objects.filter(id=a.assigned_partner_id).first(),
        "evidence": evidence,
        "evidence_checklist": checklist(a),
        # The form as one button that opens one PDF (owner, 2026-10-14).
        "uploaded_form": form_document.uploaded_form(a),
        "form_name": form_document.form_name(a),
        "evidence_is_optional": evidence_optional(a),
        "state": state,
        "is_training_kind": sf_kind_for_activity(a) == "training",
        "is_visit_kind": a.activity_type in VISIT_TYPES,
        "visit_feedback": visit_feedback,
        "member_schools": member_schools,
        "attended_ids": set(a.attended_school_ids or []),
        "back_url": "/my-plan",
    }
    return render(request, "pages/partner/activity_workroom.html", context)


@require_page_permission("partner_evidence")
def partner_activity_start_action(request, activity_id):
    """§9 Start Activity: in progress + start moment recorded, then straight
    to the evidence workroom. Starting never completes anything."""
    if request.method != "POST":
        return HttpResponse("Method not allowed", status=405)
    a = _own_partner_activity(request, activity_id)
    try:
        from apps.activities.services import start_completion

        start_completion(a.id, principal=request.user)
    except Exception as exc:
        from apps.core.htmx_errors import error_fragment

        return error_fragment(exc, status=400)
    from apps.audit.services import log as audit_log

    audit_log(
        action="partner_start_activity",
        subject_kind="Activity",
        subject_id=str(a.id),
        actor_id=str(request.user.id),
        actor_role=request.user.active_role,
        success=True,
        reason=f"Started from {request.META.get('HTTP_USER_AGENT', 'unknown device')[:120]}",
    )
    return redirect(f"/partner/activities/{a.id}/evidence")


@require_page_permission("partner_evidence")
def partner_activity_submit_action(request, activity_id):
    """§9.4 Submit Evidence to IA — the one authoritative gate (`complete`),
    with actuals and no Salesforce ID (IA enters that at confirmation)."""
    if request.method != "POST":
        return HttpResponse("Method not allowed", status=405)
    a = _own_partner_activity(request, activity_id)
    try:
        from apps.activities.services import complete

        def _num(name):
            raw = (request.POST.get(name) or "").strip()
            return int(raw) if raw.isdigit() else None

        complete(
            a.id,
            {
                "actualDeliveryDate": request.POST.get("actual_delivery_date") or None,
                "teachersAttended": _num("teachers_attended"),
                "leadersAttended": _num("leaders_attended"),
                "otherParticipants": _num("other_participants"),
                "attendedSchoolIds": request.POST.getlist("attended_school_ids")
                or None,
                "actualOutcome": request.POST.get("actual_outcome") or "",
                "actualObservations": request.POST.get("actual_observations") or "",
                "followUpNote": request.POST.get("follow_up_note") or "",
                **(
                    {
                        "feedbackFinding": request.POST.get(
                            "feedback_finding", ""
                        ).strip(),
                        "schoolImprovements": request.POST.get(
                            "school_improvements", ""
                        ).splitlines(),
                    }
                    if a.activity_type in VISIT_TYPES
                    else {}
                ),
            },
            request.user,
        )
    except Exception as exc:
        from apps.core.htmx_errors import error_fragment

        return error_fragment(exc, status=400)
    response = HttpResponse(
        '<script>try{localStorage.removeItem("partner-evidence-draft-"+%s)}catch(e){};window.location.href="/partner/completed";</script>'
        % repr(str(a.id))
    )
    response["HX-Trigger"] = "close-drawer"
    return response


# ── §8 The partner's My Plan: accepted implementation schedule ───────────────
# Five sections, one Actions menu per row. Submitted work leaves this page
# (it lives on Completed & Payments); stopped work never appears.

_PLAN_SCHEDULED = (
    "partner_scheduled",
    "scheduled",
    "rescheduled",
    "assigned_to_partner",
)
_PLAN_IN_PROGRESS = (
    "completion_started",
    "in_progress",
    "evidence_uploaded",
    "evidence_accepted",
    "salesforce_id_required",
)
_PLAN_RETURNED = ("returned", "returned_by_pl", "returned_by_ia")


def partner_plan_context(user):
    """The §8.1 sections. Every row carries what the table shows and the one
    Actions menu the far column renders."""
    from datetime import timedelta
    from apps.evidence.requirements import required_kinds_for_activity

    today = timezone.localdate()
    week_end = today + timedelta(days=6 - today.weekday())
    partner_ids = resolve_partner_ids(user)
    from apps.partners.member_logins import leads_team

    from apps.partners.member_scope import is_team_member, narrow_to_member

    leads_the_team = any(
        leads_team(user, org) for org in Partner.objects.filter(id__in=partner_ids)
    )
    # A team member's plan is the work at their own schools, and their only
    # work on it is to reschedule (owner, 2026-11-06: "Team members only
    # have access to schools assigned to them and their only work is to
    # schedule"; asked, "Schedule and My plan").
    member = is_team_member(user)
    acts = list(
        narrow_to_member(
            Activity.objects.filter(
                assigned_partner_id__in=partner_ids,
                delivery_type="partner",
                deleted_at__isnull=True,
                status__in=_PLAN_SCHEDULED + _PLAN_IN_PROGRESS + _PLAN_RETURNED,
            ),
            user,
        )
        .select_related("school", "school__district", "cluster")
        .order_by("planned_date", "created_at")[:200]
    )
    present = defaultdict(set)
    for activity_id, kind in EvidenceRecord.objects.filter(
        activity_id__in=[a.id for a in acts], quarantined=False
    ).values_list("activity_id", "kind"):
        present[activity_id].add(kind)

    sections = {
        "needs_attention": [],
        "in_progress": [],
        "due_today": [],
        "this_week": [],
        "later": [],
    }
    for a in acts:
        needed = required_kinds_for_activity(a)
        have = present[a.id]
        if needed:
            met = sum(1 for k in needed if k in have)
            evidence_summary = f"{met}/{len(needed)} evidence items"
        else:
            evidence_summary = f"{len(have)} file(s)" if have else "No evidence yet"

        # Complete and Cancel on every row still to be delivered (owner,
        # 2026-11-06: "On the action, can you add complete, cancel"). Complete
        # opens the work's upload and Submit to IA, the partner's completion.
        if a.status in _PLAN_RETURNED:
            bucket, actions = "needs_attention", ["correct"]
        elif a.status in _PLAN_IN_PROGRESS:
            bucket, actions = "in_progress", ["continue", "complete", "reschedule"]
        elif a.planned_date == today:
            bucket, actions = "due_today", ["start", "complete", "reschedule"]
        elif a.planned_date and a.planned_date < today:
            # Scheduled but the date passed unstarted — that IS attention.
            bucket, actions = "needs_attention", ["start", "complete", "reschedule"]
        elif a.planned_date and a.planned_date <= week_end:
            bucket, actions = "this_week", ["start", "complete", "reschedule"]
        else:
            bucket, actions = "later", ["start", "complete", "reschedule"]
        if a.status not in _PLAN_RETURNED:
            actions = [*actions, "cancel"]

        sections[bucket].append(
            {
                "a": a,
                "where": (
                    a.school.name
                    if a.school_id
                    else (a.cluster.name if a.cluster_id else "Field work")
                ),
                "location": (
                    a.school.district.name
                    if a.school_id and a.school.district_id
                    else ""
                ),
                "evidence_summary": evidence_summary,
                "return_reason": a.pl_review_note if a.status in _PLAN_RETURNED else "",
                # Any row here is unfinished work, so its team member may
                # still be named or changed (apps.partners.delivery_team),
                # by whoever leads the team (owner, 2026-10-09).
                "actions": (
                    [a for a in actions if a == "reschedule"]
                    if member
                    else [*actions, "team"]
                    if leads_the_team
                    else actions
                ),
                # The delivery workroom is the organisation's, not a team
                # member's.
                "opens_workroom": not member,
            }
        )
    section_list = [
        (
            "Needs Attention",
            "Returned evidence and overdue work — fix these first.",
            sections["needs_attention"],
            "danger",
        ),
        (
            "In Progress",
            "Started — finish the evidence and submit to IA.",
            sections["in_progress"],
            "info",
        ),
        ("Due Today", "On today's schedule.", sections["due_today"], "warning"),
        ("Planned This Week", "Coming up this week.", sections["this_week"], "neutral"),
        ("Planned Later", "Scheduled beyond this week.", sections["later"], "neutral"),
    ]
    return {
        "plan_sections": section_list,
        "plan_total": len(acts),
    }
