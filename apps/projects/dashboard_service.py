"""Special Projects command-center dashboard — real, scope-constrained aggregation.

Everything here is computed from the live engine (Project / ProjectSchoolAssignment /
ProjectPartnerAssignment / Activity / ActivityScheduleCostLine), scoped to the caller
via `resolve_user_scope`:

  • Project Coordinator → only projects they manage (`Project.manager_staff_id`).
  • Country roles (CD/Admin/IA/Accountant) → all projects.

No fabricated numbers: where a source genuinely does not exist yet the value is 0 / "—".
Derived bands (completion %, status, planning-readiness labels) come from real data.
"""

from __future__ import annotations

from urllib.parse import urlencode

from apps.core.metrics import render_precomputed_metric_item

from django.db.models import Q, Sum
from django.utils import timezone

from apps.core.scoping import resolve_user_scope

from apps.core.enums import SsaIntervention
from apps.core.activity_types import (
    NOT_IN_PLAN_ACTIVITY_STATUSES,
    TRAINING_TYPES,
    VISIT_TYPES,
)
from apps.core.fy import fy_options, get_operational_fy

from .models import (
    Project,
    ProjectCategory,
    ProjectPartnerAssignment,
    ProjectSchoolAssignment,
)


# ── Activity lifecycle groupings (values from apps.core.enums.ActivityStatus) ──
DELIVERED_STATUSES = ["ia_verified", "accountant_confirmed", "completed", "closed"]
NOT_IN_PLAN_STATUSES = ["not_planned", "closed", "cancelled", "rejected", "deferred"]
SSA_TYPES = [
    "ssa_activity",
    "baseline_ssa_visit",
    "partner_ssa_collection",
    "cluster_training_ssa_collection",
    "cluster_meeting_ssa_review",
    "core_assessment_visit",
]


def _fmt_ugx(amount: int | None) -> str:
    """Compact UGX formatter: 2_480_000_000 -> 'UGX 2.48B'."""
    a = int(amount or 0)
    if a >= 1_000_000_000:
        return f"UGX {a / 1_000_000_000:.2f}B"
    if a >= 1_000_000:
        return f"UGX {a / 1_000_000:.1f}M"
    if a >= 1_000:
        return f"UGX {a / 1_000:.0f}K"
    return f"UGX {a:,}"


def _coordinator_name(staff_id: str | None) -> str:
    if not staff_id:
        return "Unassigned"
    try:
        from apps.accounts.models import StaffProfile

        sp = StaffProfile.objects.filter(id=staff_id).select_related("user").first()
        if sp:
            return (
                getattr(sp, "name", None)
                or getattr(getattr(sp, "user", None), "name", None)
                or "Assigned"
            )
    except Exception:  # noqa: BLE001
        pass
    return "Assigned"


def _status_band(completion_pct: int, total_activities: int) -> tuple[str, str]:
    """Derived (not fabricated) delivery status from real completion."""
    if total_activities == 0:
        return "Planning", "neutral"
    if completion_pct >= 60:
        return "On Track", "success"
    if completion_pct >= 30:
        return "At Risk", "warning"
    return "Behind", "danger"


# Filter value → the derived `_status_band` labels it matches. Used by the
# dashboard's status filter (status is derived, not stored, so it is applied
# against the computed portfolio rows rather than at the SQL level).
STATUS_FILTER_LABELS: dict[str, set[str]] = {
    "planning": {"Planning"},
    "on_track": {"On Track"},
    "at_risk": {"At Risk"},
    "behind": {"Behind"},
}

# Ordered (value, label) list for the status filter dropdown.
STATUS_FILTER_OPTIONS = [
    ("on_track", "On Track"),
    ("at_risk", "At Risk"),
    ("behind", "Behind"),
    ("planning", "Planning"),
]


def _clean_choice(value: str | None, allowed: set[str], default: str = "") -> str:
    """Whitelist a single-choice query param; fall back to `default`."""
    return value if value in allowed else default


def _resolve_filters(raw: dict | None) -> dict:
    """Sanitize the projects-page filter params into a trusted dict.

    `fy`     defaults to the operational FY (the page shows current-FY work).
    `type`   validated against ``ProjectCategory`` values.
    `status` validated against ``STATUS_FILTER_LABELS`` keys; applied later
             on the derived portfolio rows (status is not stored).
    """
    raw = raw or {}
    fy = _clean_choice(raw.get("fy"), set(fy_options()), default=get_operational_fy())
    ptype = _clean_choice(raw.get("type"), set(ProjectCategory.values))
    status = _clean_choice(raw.get("status"), set(STATUS_FILTER_LABELS))
    return {"fy": fy, "type": ptype, "status": status}


def get_dashboard(
    principal,
    selected_project_id: str | None = None,
    filters: dict | None = None,
) -> dict:
    from apps.activities.models import Activity, ActivityScheduleCostLine

    scope = resolve_user_scope(principal)
    filters = _resolve_filters(filters)
    selected_fy = filters["fy"]

    # ── Scoped project set ────────────────────────────────────────────────────
    projects_qs = Project.objects.filter(deleted_at__isnull=True)
    if not scope.country_scope:
        staff_id = getattr(principal, "staff_profile_id", None)
        projects_qs = (
            projects_qs.filter(
                Q(manager_staff_id=staff_id)
                | Q(
                    staff_assignments__staff_id=staff_id,
                    staff_assignments__is_active=True,
                )
            ).distinct()
            if staff_id
            else projects_qs.none()
        )
    # Type filter narrows the project set itself, so KPIs / budget / impact
    # all recompute against the filtered portfolio.
    if filters["type"]:
        projects_qs = projects_qs.filter(category=filters["type"])
    projects = list(projects_qs.order_by("name"))
    project_ids = [p.id for p in projects]
    project_names = {p.id: p.name for p in projects}
    project_by_id = {p.id: p for p in projects}

    # ── Base querysets (all scoped to those projects) ─────────────────────────
    psa = ProjectSchoolAssignment.objects.filter(
        project_id__in=project_ids
    ).select_related("school", "school__district", "school__region")
    # FY is an attribute of activities/cost lines, not of the project itself,
    # so it constrains the activity-derived figures (KPIs, completion, budget)
    # rather than the project queryset — mirrors impact_service.
    fy_q = Q(fy=selected_fy) | Q(fiscal_year=selected_fy)
    acts = Activity.objects.filter(
        deleted_at__isnull=True, project_id__in=project_ids
    ).filter(fy_q)
    # Deleted work and work called off ask for no money.
    lines = (
        ActivityScheduleCostLine.objects.filter(activity__project_id__in=project_ids)
        .filter(activity__fy=selected_fy, activity__deleted_at__isnull=True)
        .exclude(activity__status__in=NOT_IN_PLAN_ACTIVITY_STATUSES)
    )

    school_ids = list({a.school_id for a in psa if a.school_id})
    partner_links = ProjectPartnerAssignment.objects.filter(
        project_id__in=project_ids
    ).select_related("partner")

    # ── Headline KPIs ─────────────────────────────────────────────────────────
    active_project_ids = set(
        acts.exclude(status__in=NOT_IN_PLAN_STATUSES).values_list(
            "project_id", flat=True
        )
    )
    delivered = acts.filter(status__in=DELIVERED_STATUSES)
    delivered_school_ids = set(delivered.values_list("school_id", flat=True))

    teachers_trained = (
        delivered.filter(activity_type__in=TRAINING_TYPES).aggregate(
            n=Sum("teachers_attended")
        )["n"]
        or 0
    )
    leaders_trained = (
        delivered.filter(activity_type__in=TRAINING_TYPES).aggregate(
            n=Sum("leaders_attended")
        )["n"]
        or 0
    )
    from apps.schools.models import School

    learners_reached = (
        School.objects.filter(id__in=delivered_school_ids).aggregate(
            n=Sum("enrollment")
        )["n"]
        or 0
    )
    budget_generated = lines.aggregate(n=Sum("amount"))["n"] or 0
    activities_in_plan = acts.exclude(status__in=NOT_IN_PLAN_STATUSES).count()
    evidence_pending = (
        acts.filter(
            Q(status__in=["in_progress", "completion_started"])
            | Q(evidence_status__in=["uploaded", "returned"])
        )
        .exclude(status__in=["closed", "cancelled", "rejected"])
        .distinct()
        .count()
    )
    ia_pending = (
        acts.filter(
            Q(status="awaiting_ia_verification")
            | Q(status="returned_by_ia")
            | Q(ia_verification_status="flagged")
        )
        .exclude(status__in=["closed", "cancelled", "rejected"])
        .distinct()
        .count()
    )
    closed_activities = acts.filter(status="closed").count()

    kpis = [
        render_precomputed_metric_item(
            "projects_dashboard_service_total_projects",
            str(len(project_ids)),
            icon="briefcase",
            variant="primary",
            helper="In your scope",
        ),
        render_precomputed_metric_item(
            "projects_dashboard_service_active_projects",
            str(len(active_project_ids)),
            icon="chart",
            variant="primary",
            helper="With in-flight work",
        ),
        render_precomputed_metric_item(
            "projects_dashboard_service_project_schools",
            str(len(school_ids)),
            icon="school",
            variant="info",
            helper="Assigned cohorts",
            link="/planning",
        ),
        render_precomputed_metric_item(
            "projects_dashboard_service_teachers_trained",
            f"{teachers_trained:,}",
            icon="users",
            variant="info",
            helper="Verified trainings",
        ),
        render_precomputed_metric_item(
            "projects_dashboard_service_leaders_trained",
            f"{leaders_trained:,}",
            icon="users",
            variant="info",
            helper="Verified trainings",
        ),
        render_precomputed_metric_item(
            "projects_dashboard_service_learners_reached",
            f"{learners_reached:,}",
            icon="users",
            variant="success",
            helper="At schools visited",
        ),
        render_precomputed_metric_item(
            "projects_dashboard_service_assigned_partners",
            str(partner_links.values("partner_id").distinct().count()),
            icon="briefcase",
            variant="analytics",
            helper="Delivery partners",
        ),
        render_precomputed_metric_item(
            "projects_dashboard_service_budget_generated",
            _fmt_ugx(budget_generated),
            icon="finance",
            variant="success",
            helper="Auto from schedules",
            link="/fund-requests/weekly",
        ),
        render_precomputed_metric_item(
            "projects_dashboard_service_activities_in_my_plan",
            f"{activities_in_plan:,}",
            icon="calendar",
            variant="primary",
            helper="In the pipeline",
            link="/my-plan",
        ),
        render_precomputed_metric_item(
            "projects_dashboard_service_evidence_pending",
            f"{evidence_pending:,}",
            icon="document",
            variant="warning",
            helper="Awaiting proof",
        ),
        render_precomputed_metric_item(
            "projects_dashboard_service_ia_pending",
            f"{ia_pending:,}",
            icon="shield",
            variant="warning",
            helper="Awaiting verification",
        ),
        render_precomputed_metric_item(
            "projects_dashboard_service_closed_activities",
            f"{closed_activities:,}",
            icon="check",
            variant="success",
            helper="Fully cleared",
        ),
    ]

    # ── Per-project portfolio + geography map ─────────────────────────────────
    schools_by_project: dict[str, int] = {}
    districts_by_project: dict[str, set] = {}
    regions_by_project: dict[str, set] = {}
    for a in psa:
        schools_by_project[a.project_id] = schools_by_project.get(a.project_id, 0) + 1
        if a.school and a.school.district_id:
            districts_by_project.setdefault(a.project_id, set()).add(
                a.school.district.name
            )
        if a.school and a.school.region_id:
            regions_by_project.setdefault(a.project_id, set()).add(a.school.region.name)

    partners_by_project: dict[str, list] = {}
    for link in partner_links:
        partners_by_project.setdefault(link.project_id, []).append(link.partner.name)

    budget_by_project = {
        row["activity__project_id"]: row["n"]
        for row in lines.values("activity__project_id").annotate(n=Sum("amount"))
    }
    act_counts: dict[str, dict[str, int]] = {}
    # Work called off is not work left to finish.
    standing = acts.exclude(status__in=NOT_IN_PLAN_ACTIVITY_STATUSES)
    for row in standing.values("project_id", "status"):
        d = act_counts.setdefault(row["project_id"], {"total": 0, "closed": 0})
        d["total"] += 1
        if row["status"] == "closed":
            d["closed"] += 1

    # Next upcoming scheduled activity per project (for the "Next Follow-Up"
    # column). Computed in one query over the already-scoped `acts` set so the
    # project table does not issue a per-row query (spec §31: no per-project
    # activity query loop).
    from django.utils import timezone as _tz

    _now = _tz.now()
    upcoming_by_project: dict[str, object] = {}
    for row in (
        acts.filter(
            scheduled_date__gte=_now, status__in=[*NOT_IN_PLAN_STATUSES, "in_progress"]
        )
        .exclude(status__in=["closed", "cancelled", "rejected"])
        .order_by("scheduled_date")
        .values("project_id", "scheduled_date")[:200]
    ):
        upcoming_by_project.setdefault(row["project_id"], row["scheduled_date"])

    focus_label_map = dict(SsaIntervention.choices)
    cat_labels = dict(ProjectCategory.choices)
    portfolio = []
    for p in projects:
        counts = act_counts.get(p.id, {"total": 0, "closed": 0})
        completion = (
            round(counts["closed"] / counts["total"] * 100) if counts["total"] else 0
        )
        status_label, status_tone = _status_band(completion, counts["total"])
        districts = sorted(districts_by_project.get(p.id, set()))
        regions = sorted(regions_by_project.get(p.id, set()))
        prs = partners_by_project.get(p.id, [])
        interventions = [
            focus_label_map.get(i, i.replace("_", " ").title())
            for i in p.target_intervention_list()
        ]
        next_date = upcoming_by_project.get(p.id)
        portfolio.append(
            {
                "id": p.id,
                "name": p.name,
                "code": p.code or "",
                "type": cat_labels.get(p.category, p.category or "—"),
                "region": regions[0] if regions else "—",
                "district": (
                    districts[0]
                    if len(districts) == 1
                    else (f"{len(districts)} districts" if districts else "—")
                ),
                "schools": schools_by_project.get(p.id, 0),
                "partner": prs[0] if prs else "—",
                "partner_extra": max(0, len(prs) - 1),
                "budget": _fmt_ugx(budget_by_project.get(p.id, 0)),
                "completion": completion,
                "status": status_label,
                "status_tone": status_tone,
                "interventions": interventions,
                "next_follow_up": next_date,
            }
        )

    at_risk_projects = []
    for row in portfolio:
        project = project_by_id[row["id"]]
        planned = int(budget_by_project.get(row["id"], 0) or 0)
        ceiling = int(project.budget_ceiling_ugx or 0)
        is_over_budget = bool(ceiling and planned > ceiling)
        if row["status"] not in {"At Risk", "Behind"} and not is_over_budget:
            continue
        if is_over_budget:
            reason = f"Planned cost is {_fmt_ugx(planned - ceiling)} over the ceiling."
        elif row["status"] == "Behind":
            reason = "Delivery is behind the current project plan."
        else:
            reason = "Delivery needs a coordinator review."
        at_risk_projects.append(
            {
                **row,
                "reason": reason,
                "action_url": (
                    f"/projects/{row['id']}#budget-execution"
                    if is_over_budget
                    else f"/projects/planning?{urlencode({'project': row['id']})}"
                ),
            }
        )

    # Status is derived (not stored), so it is applied to the built portfolio
    # rows, not the project queryset. The right-rail selection still resolves
    # from the unfiltered `projects` set so a selected project stays visible.
    if filters["status"]:
        allowed_labels = STATUS_FILTER_LABELS[filters["status"]]
        portfolio = [row for row in portfolio if row["status"] in allowed_labels]

    # ── Selected project (right rail) ─────────────────────────────────────────
    selected = None
    sel = next(
        (p for p in projects if p.id == selected_project_id),
        projects[0] if projects else None,
    )
    if sel:
        counts = act_counts.get(sel.id, {"total": 0, "closed": 0})
        completion = (
            round(counts["closed"] / counts["total"] * 100) if counts["total"] else 0
        )
        status_label, status_tone = _status_band(completion, counts["total"])
        sel_school_ids = [a.school_id for a in psa if a.project_id == sel.id]
        no_ssa = School.objects.filter(
            id__in=sel_school_ids, current_fy_ssa_status="not_done"
        ).count()
        sel_acts = acts.filter(project_id=sel.id)
        start_dates = [
            a.start_date for a in psa if a.project_id == sel.id and a.start_date
        ]
        intervention_label = sel.get_intervention_display() if sel.intervention else "—"
        sel_delivered = sel_acts.filter(status__in=DELIVERED_STATUSES)
        selected = {
            "id": sel.id,
            "name": sel.name,
            "code": sel.code or "",
            "type": cat_labels.get(sel.category, sel.category or "—"),
            "coordinator": _coordinator_name(sel.manager_staff_id),
            "focus": intervention_label,
            "regions": ", ".join(sorted(regions_by_project.get(sel.id, set()))) or "—",
            "start_date": min(start_dates) if start_dates else None,
            "status": status_label,
            "status_tone": status_tone,
            "completion": completion,
            "attention": {
                "no_ssa": no_ssa,
                "partner_pending": sel_acts.filter(
                    status="assigned_to_partner"
                ).count(),
                "evidence_overdue": sel_acts.filter(
                    Q(status__in=["in_progress", "completion_started"])
                    | Q(evidence_status__in=["uploaded", "returned"])
                )
                .exclude(status__in=["closed", "cancelled", "rejected"])
                .distinct()
                .count(),
                "ia_returns": sel_acts.filter(
                    Q(status="returned_by_ia") | Q(ia_verification_status="flagged")
                ).count(),
            },
            "impact": {
                "schools_improved": sel_delivered.values("school_id")
                .distinct()
                .count(),
                "teachers_trained": sel_delivered.filter(
                    activity_type__in=TRAINING_TYPES
                ).aggregate(n=Sum("teachers_attended"))["n"]
                or 0,
                "learners_reached": School.objects.filter(
                    id__in=set(sel_delivered.values_list("school_id", flat=True))
                ).aggregate(n=Sum("enrollment"))["n"]
                or 0,
            },
            "next_step": (
                f"Schedule SSA visits for {no_ssa} school{'s' if no_ssa != 1 else ''} "
                "without a current assessment."
                if no_ssa
                else "All project schools have a current SSA — schedule support activities."
            ),
            "next_step_cta": "Go to Planning",
            "next_step_href": f"/projects/planning?{urlencode({'project': sel.id})}",
        }

    # ── Project Planning Queue (real readiness from stored fields) ─────────────
    queue = []
    for a in psa:
        s = a.school
        if not s:
            continue
        ssa = s.current_fy_ssa_status
        readiness = s.planning_readiness
        if ssa == "not_done":
            state, tone, action = (
                "SSA Required",
                "warning",
                "Schedule SSA",
            )
        elif readiness == "in_my_plan":
            state, tone, action = (
                "In My Plan",
                "info",
                "View in My Plan",
            )
        elif readiness == "ready_for_partner_assignment":
            state, tone, action = (
                "Partner Pending Schedule",
                "purple",
                "Assign",
            )
        elif readiness == "scheduled":
            state, tone, action = (
                "Scheduled",
                "success",
                "View School",
            )
        elif readiness == "requires_cluster":
            state, tone, action = (
                "Cluster Required",
                "neutral",
                "Add to Cluster",
            )
        else:
            state, tone, action = (
                "Ready for Support",
                "success",
                "Schedule",
            )
        queue.append(
            {
                "project_id": a.project_id,
                "project": project_names.get(a.project_id, "Project"),
                "school": s.name,
                "school_id": s.school_id,
                "district": s.district.name if s.district_id else "—",
                "contact": s.primary_contact_name or s.headteacher_name or "—",
                "phone": s.primary_contact_phone or "",
                "state": state,
                "tone": tone,
                "action": action,
                "href": (
                    f"/projects/my-plan?{urlencode({'project': a.project_id, 'q': s.name})}"
                    if state == "In My Plan"
                    else "/clusters"
                    if state == "Cluster Required"
                    else f"/projects/planning?{urlencode({'project': a.project_id, 'q': s.name})}"
                ),
            }
        )
    # Surface schools needing action first.
    queue.sort(key=lambda r: r["state"] in ("In My Plan", "Scheduled"))
    queue_total = len(queue)

    # ── Coordinator action centre ────────────────────────────────────────────
    # The role home should answer "what needs me now?" rather than forcing the
    # coordinator to reconcile Planning, My Plan and notifications by hand.
    # These rows remain projections over the canonical school/activity state;
    # completing the underlying workflow makes the item disappear naturally.
    today = timezone.localdate()
    action_queue = []
    for project in projects:
        planned = int(budget_by_project.get(project.id, 0) or 0)
        ceiling = int(project.budget_ceiling_ugx or 0)
        if not ceiling or planned <= ceiling:
            continue
        action_queue.append(
            {
                "id": f"budget-{project.id}",
                "title": project.name,
                "project": project.name,
                "issue": "Budget variance",
                "detail": f"Planned cost is {_fmt_ugx(planned - ceiling)} over the project ceiling.",
                "tone": "danger",
                "priority": 0,
                "priority_label": "Urgent",
                "due": None,
                "url": f"/projects/{project.id}#budget-execution",
                "action_label": "Review budget",
            }
        )
    action_activities = list(
        acts.select_related("school")
        .exclude(status__in=["closed", "cancelled", "rejected", "deferred"])
        .order_by("planned_date", "created_at")[:200]
    )
    for activity in action_activities:
        issue = ""
        detail = ""
        tone = "info"
        priority = 3
        if activity.status in {"returned", "returned_by_pl", "returned_by_ia"}:
            issue = "Returned for correction"
            detail = "Review the return reason and correct the activity."
            tone = "danger"
            priority = 0
        elif (
            activity.planned_date
            and activity.planned_date < today
            and activity.status in {"scheduled", "rescheduled", "in_progress"}
        ):
            issue = "Overdue activity"
            detail = "The planned date has passed without completion."
            tone = "danger"
            priority = 0
        elif activity.evidence_status in {"returned", "rejected"}:
            issue = "Evidence needs correction"
            detail = "Update the evidence requested by the reviewer."
            tone = "danger"
            priority = 0
        elif (
            activity.status in {"completed", "evidence_uploaded"}
            and activity.evidence_status != "accepted"
        ):
            issue = "Evidence needs attention"
            detail = "Delivery is recorded, but the evidence workflow is incomplete."
            tone = "warning"
            priority = 1
        elif (
            activity.delivery_type == "partner"
            and activity.status == "assigned_to_partner"
        ):
            issue = "Partner confirmation pending"
            detail = "Follow up with the assigned partner on delivery readiness."
            tone = "warning"
            priority = 1
        elif activity.status == "awaiting_ia_verification":
            issue = "IA review pending"
            detail = "The activity is waiting for verification."
            tone = "info"
            priority = 2
        if not issue:
            continue
        school_name = activity.school.name if activity.school_id else "Project activity"
        action_queue.append(
            {
                "id": activity.id,
                "title": school_name,
                "project": project_names.get(activity.project_id, "Project"),
                "issue": issue,
                "detail": detail,
                "tone": tone,
                "priority": priority,
                "priority_label": "Urgent" if priority == 0 else "Needs review",
                "due": activity.planned_date,
                "url": f"/my-plan/{activity.id}",
                "action_label": "Review activity",
            }
        )

    # Readiness work has no Activity yet, so add it from the school-project
    # queue after activity exceptions. This closes the former gap between
    # "unscheduled school" and the coordinator's home.
    for row in queue:
        if row["state"] in {"In My Plan", "Scheduled"}:
            continue
        action_queue.append(
            {
                "id": f"school-{row['school_id']}-{row['project_id']}",
                "title": row["school"],
                "project": row["project"],
                "issue": row["state"],
                "detail": "Move this school to its next project-planning step.",
                "tone": row["tone"],
                "priority": 1 if row["state"] == "SSA Required" else 2,
                "priority_label": "Needs planning",
                "due": None,
                "url": row["href"],
                "action_label": row["action"],
            }
        )
    action_queue.sort(
        key=lambda item: (
            item["priority"],
            item["due"] or today,
            item["project"].casefold(),
            item["title"].casefold(),
        )
    )

    today_agenda = [
        {
            "id": activity.id,
            "title": activity.school.name if activity.school_id else "Project activity",
            "project": project_names.get(activity.project_id, "Project"),
            "purpose": activity.activity_purpose_text
            or activity.get_activity_type_display(),
            "url": f"/my-plan/{activity.id}",
        }
        for activity in action_activities
        if activity.planned_date == today
    ][:6]

    # ── Partner Assignment & Delivery ─────────────────────────────────────────
    partner_rows = []
    seen_partner = set()
    for link in partner_links:
        if link.partner_id in seen_partner:
            continue
        seen_partner.add(link.partner_id)
        pacts = acts.filter(assigned_partner_id=link.partner_id)
        p_total = pacts.count()
        p_closed = pacts.filter(status="closed").count()
        p_completion = round(p_closed / p_total * 100) if p_total else 0
        ev_ok = pacts.filter(evidence_status__in=["accepted"]).count()
        partner_rows.append(
            {
                "name": link.partner.name,
                "schools": pacts.values("school_id").distinct().count(),
                "scheduled": pacts.exclude(status__in=NOT_IN_PLAN_STATUSES).count(),
                "evidence": f"{ev_ok}/{p_total}" if p_total else "—",
                "ia_status": (
                    "On Track"
                    if p_completion >= 50
                    else ("Pending" if p_total else "—")
                ),
                "completion": p_completion,
            }
        )

    # ── Budget & Execution Summary ────────────────────────────────────────────
    def _bucket_sum(types):
        return (
            lines.filter(activity__activity_type__in=types).aggregate(n=Sum("amount"))[
                "n"
            ]
            or 0
        )

    total_budget = budget_generated
    disbursed = (
        lines.filter(
            activity__payment_status__in=[
                "accountant_cleared",
                "paid",
                "closed",
                "netsuite_accountability",
            ]
        ).aggregate(n=Sum("amount"))["n"]
        or 0
    )
    budget_summary = {
        "total": _fmt_ugx(total_budget),
        "buckets": [
            {"label": "Visits", "value": _fmt_ugx(_bucket_sum(VISIT_TYPES))},
            {"label": "Trainings", "value": _fmt_ugx(_bucket_sum(TRAINING_TYPES))},
            {"label": "SSA Collection", "value": _fmt_ugx(_bucket_sum(SSA_TYPES))},
            {
                "label": "Partner Activities",
                "value": _fmt_ugx(
                    _bucket_sum(["partner_activity", "project_activity"])
                ),
            },
        ],
        "utilization": round(disbursed / total_budget * 100) if total_budget else 0,
    }

    # ── Impact & Intervention Performance (real delivered counts by focus) ────
    focus_labels = dict(SsaIntervention.choices)
    by_focus: dict[str, dict[str, int]] = {}
    for row in delivered.values("focus_intervention", "delivery_type"):
        fi = row["focus_intervention"] or "unspecified"
        d = by_focus.setdefault(fi, {"staff": 0, "partner": 0})
        d[row["delivery_type"] or "staff"] += 1
    impact_bars = [
        {
            "label": focus_labels.get(fi, fi.replace("_", " ").title()),
            "staff": d["staff"],
            "partner": d["partner"],
            "total": d["staff"] + d["partner"],
        }
        for fi, d in sorted(
            by_focus.items(), key=lambda kv: -(kv[1]["staff"] + kv[1]["partner"])
        )[:6]
    ]
    impact_max = max((b["total"] for b in impact_bars), default=0)

    delivery_home_kpis = [
        {**kpis[1], "link": "/projects"},
        {**kpis[8], "link": "/projects/my-plan"},
        {**kpis[9], "link": "/projects/my-plan#project-attention"},
        {**kpis[7], "link": "/projects/planning"},
    ]

    return {
        "kpis": kpis,
        "delivery_home_kpis": delivery_home_kpis,
        "active_project_count": len(active_project_ids),
        "activities_in_plan": activities_in_plan,
        "evidence_pending": evidence_pending,
        "portfolio": portfolio,
        "selected": selected,
        "workspace_project": sel,
        "queue": queue[:6],
        "queue_total": queue_total,
        "action_queue": action_queue,
        "action_count": len(action_queue),
        "today_agenda": today_agenda,
        "at_risk_projects": at_risk_projects[:4],
        "partner_rows": partner_rows,
        "budget_summary": budget_summary,
        "impact_bars": impact_bars,
        "impact_max": impact_max,
        "has_projects": bool(project_ids),
        "is_country": scope.country_scope,
        # ── Filter state (for the dropdown form + drawer) ────────────────────
        "fy_options": fy_options(),
        "category_choices": ProjectCategory.choices,
        "status_filter_options": STATUS_FILTER_OPTIONS,
        "selected_fy": selected_fy,
        "selected_type": filters["type"],
        "selected_status": filters["status"],
        "filters_active": bool(filters["type"] or filters["status"]),
    }
