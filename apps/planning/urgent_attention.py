"""Schools Needing Urgent Attention — the one resolver.

The card answers: among the schools PLANNED FOR THIS MONTH, which need the
most urgent attention, and why? Portfolio-wide risk analysis lives elsewhere.

Strict precedence, SSA first:

  1. No SSA        (critical) — and NO intervention conclusion may render:
                    without a current verified SSA there is no basis for one.
  2. No Visit or Training (critical)
  3. No Training   (high)
  4. No Visit      (high)
  5. The canonical engine's top unresolved recommendation.

One school appears once, under its highest issue. Everything is delegated:
SSA validity = confirmed current-FY record; a visit counts once IA_VERIFIED;
"trained" is `activities.cluster_attendance.trained_school_ids` — the school's
own training or its attendance at a cluster session, the one definition every
surface shares (Programme Lead alignment, 2026-09-13); entitlement = client one
visit + one training per FY, core = package slots; ranking =
ssa.recommendation_engine. Nothing is recomputed here.
"""

from __future__ import annotations

from datetime import date

from apps.core.activity_types import VISIT_TYPES
from apps.targets.my_targets import IA_VERIFIED_STATUSES

_PRECEDENCE = {
    "no_ssa": 0,
    "no_visit_or_training": 1,
    "no_training": 2,
    "no_visit": 3,
    "intervention_critical": 4,
    "intervention_warning": 5,
    "intervention_follow_up": 6,
}

_VISIT_TYPES = tuple(str(t) for t in VISIT_TYPES)
_TRAINING_TYPES = (
    "training",
    "in_school_training",
    "school_improvement_training",
    "core_training",
)
_LIVE = ("cancelled", "rejected", "deferred")


def condition_key(school_id: str, issue_key: str, fy: str, area: str = "") -> str:
    """The stable identity of a *condition* — what dedup, To-Dos and
    auto-resolution all key off.

    Deliberately excludes the assignee. The condition "school 184 has no SSA in
    FY2026" is the same condition whoever happens to own the school, so if
    ownership changes mid-flight a staff-keyed identity would let a second
    action open against a problem that is already assigned. Who owns it is a
    column on TeamAction; what is wrong is this key.

    `area` distinguishes intervention issues from each other: a school can be
    Critical in two areas and those are two conditions, not one.
    """
    parts = [f"school:{school_id}", f"issue:{issue_key}", f"fy:{fy}"]
    if area:
        parts.append(f"area:{area}")
    return "|".join(parts)


def _month_bounds(fy: str, month: int) -> tuple[date, date]:
    year = int(fy) - 1 if month >= 10 else int(fy)
    start = date(year, month, 1)
    end = date(year + 1, 1, 1) if month == 12 else date(year, month + 1, 1)
    return start, end


def _schedule_context(month_activities, kinds) -> str | None:
    """Secondary text: a scheduled-but-incomplete activity is not absent."""
    for a in month_activities:
        if a.activity_type not in kinds:
            continue
        if a.status in ("assigned_to_partner", "partner_pending_schedule"):
            return "Partner yet to schedule"
        if a.planned_date:
            return f"scheduled for {a.planned_date.strftime('%-d %b')}"
    return None


def support_facts(school_ids, fy: str) -> dict[str, set[str]]:
    """What the precedence below needs to know about many schools, in bulk.

    ``{"ssa": ..., "visited": ..., "trained": ...}`` — each the set of school
    ids for which it holds this FY. Five queries whatever the number of
    schools, where asking one school at a time cost three per school on every
    card and oversight page that lists them. Pass the result to
    `resolve_urgent_issue(..., facts=...)`.

    Trained reads `trained_school_ids`, so a school that sat through a verified
    cluster training no longer reads "No Training" here while its profile and
    the analytics cockpit call it trained.
    """
    from apps.activities.cluster_attendance import trained_school_ids
    from apps.activities.models import Activity
    from apps.ssa.models import SsaRecord

    ids = [i for i in dict.fromkeys(school_ids) if i]
    if not ids:
        return {"ssa": set(), "visited": set(), "trained": set()}
    return {
        "ssa": set(
            SsaRecord.objects.filter(
                school_id__in=ids,
                fy=fy,
                verification_status="confirmed",
                deleted_at__isnull=True,
            ).values_list("school_id", flat=True)
        ),
        "visited": set(
            Activity.objects.filter(
                school_id__in=ids,
                activity_type__in=_VISIT_TYPES,
                fy=fy,
                status__in=IA_VERIFIED_STATUSES,
                deleted_at__isnull=True,
            ).values_list("school_id", flat=True)
        ),
        "trained": trained_school_ids(ids, fy=fy),
    }


def resolve_urgent_issue(
    school, fy: str, month_activities: list, *, facts: dict | None = None
) -> dict:
    """The mandate's decision logic, verbatim in precedence.

    Stamps every issue with its `condition_key` so callers never have to
    reconstruct one — a key built in two places is a key that drifts, and a
    drifted key silently defeats both deduplication and auto-resolution.

    `facts` is `support_facts` for a set containing this school. Callers that
    resolve many schools pass it; one school on its own computes its own.
    """
    issue = _resolve_issue(school, fy, month_activities, facts=facts)
    issue["condition_key"] = condition_key(
        school.id, issue["key"], fy, issue.get("intervention", "")
    )
    return issue


def _resolve_issue(
    school, fy: str, month_activities: list, *, facts: dict | None = None
) -> dict:
    if facts is None:
        facts = support_facts([school.id], fy)

    has_current_ssa = school.id in facts["ssa"]

    if not has_current_ssa:
        ssa_planned = any("ssa" in (a.activity_type or "") for a in month_activities)
        return {
            "key": "no_ssa",
            "label": "No SSA",
            "severity": "critical",
            "detail": (
                "Current verified SSA is required before intervention "
                "performance can be determined."
            ),
            "context": _schedule_context(month_activities, _VISIT_TYPES),
            "action_label": "Complete SSA" if ssa_planned else "Schedule SSA",
            "action_url": f"/planning/schedule-modal?school_id={school.school_id}",
            "action_mode": "drawer",
        }

    visit_done = school.id in facts["visited"]
    # A Champion school takes no training (the planning rulebook): none is
    # owed, so none is missing. Core Graduate is read like a client school
    # (owner, 2026-10-02).
    from apps.planning.country_oversight import rules

    school_type = getattr(school, "school_type", None)
    training_done = school.id in facts["trained"] or (
        school_type is not None and not rules.takes_training(school_type)
    )

    if not visit_done and not training_done:
        return {
            "key": "no_visit_or_training",
            "label": "No Visit or Training",
            "severity": "critical",
            "detail": "Verified SSA exists, but no required support is completed.",
            "context": _schedule_context(
                month_activities, _VISIT_TYPES + _TRAINING_TYPES
            ),
            "action_label": "Open Planning",
            "action_url": f"/planning/schedule-modal?school_id={school.school_id}",
            "action_mode": "drawer",
        }
    if not training_done:
        return {
            "key": "no_training",
            "label": "No Training",
            "severity": "high",
            "detail": None,
            "context": _schedule_context(month_activities, _TRAINING_TYPES),
            "action_label": "Plan Training",
            "action_url": f"/planning/schedule-modal?school_id={school.school_id}",
            "action_mode": "drawer",
        }
    if not visit_done:
        return {
            "key": "no_visit",
            "label": "No Visit",
            "severity": "high",
            "detail": None,
            "context": _schedule_context(month_activities, _VISIT_TYPES),
            "action_label": "Plan Visit",
            "action_url": f"/planning/schedule-modal?school_id={school.school_id}",
            "action_mode": "drawer",
        }

    from apps.core.enums import SsaIntervention, ssa_score_band
    from apps.ssa.recommendation_engine import prioritized_interventions

    ranked = prioritized_interventions(school, n=1)
    if not ranked:
        return {
            "key": "intervention_follow_up",
            "label": "Support complete",
            "severity": "normal",
            "detail": None,
            "context": None,
            "action_label": "View School",
            "action_url": f"/schools/{school.id}",
            "action_mode": "link",
        }
    top = ranked[0]
    score = top.get("score")
    band = ssa_score_band(score)[0] if score is not None else ""
    key = (
        "intervention_critical"
        if band == "Critical"
        else "intervention_warning"
        if band == "Warning"
        else "intervention_follow_up"
    )
    label = dict(SsaIntervention.choices).get(top["intervention"], top["intervention"])
    return {
        "key": key,
        # Carried so the condition key can distinguish two Critical areas at
        # one school. Without it they collapse into a single condition and
        # fixing one would resolve an action raised about the other.
        "intervention": top["intervention"],
        "label": f"{label} · {score} {band}".strip(),
        "severity": "critical" if key == "intervention_critical" else "warning",
        "detail": None,
        "context": None,
        "action_label": "View Recommendation",
        "action_url": f"/schools/{school.id}",
        "action_mode": "link",
    }


def monthly_urgent_schools(
    user, fy: str | None = None, month: int | None = None, limit: int = 7
) -> dict:
    """Card rows: unique schools planned this month, highest issue first."""
    from apps.activities.models import Activity
    from apps.core.fy import get_operational_fy
    from apps.core.scoping import resolve_user_scope, school_queryset
    from apps.planning.action_models import ACTIVE_STATES, TeamAction

    fy = fy or get_operational_fy()
    today = date.today()
    month = int(month or today.month)
    start, end = _month_bounds(fy, month)

    scope = resolve_user_scope(user)
    schools = school_queryset(scope)
    planned = (
        Activity.objects.filter(
            school__in=schools,
            fy=fy,
            planned_date__gte=start,
            planned_date__lt=end,
            deleted_at__isnull=True,
        )
        .exclude(status__in=_LIVE)
        # The row reads school.district.name; without the join that was one
        # district fetch per planned school on every CCEO dashboard load.
        .select_related("school", "school__district")
        # Only the activity columns the rows and the classifier read; the
        # school and its district load whole.
        .only(
            "id",
            "school",
            "planned_date",
            "activity_type",
            "status",
        )
        .order_by("planned_date")
    )
    by_school: dict[str, list] = {}
    for a in planned:
        by_school.setdefault(a.school_id, []).append(a)

    facts = support_facts(list(by_school), fy)
    rows = []
    for school_id, acts in by_school.items():
        school = acts[0].school
        issue = resolve_urgent_issue(school, fy, acts, facts=facts)
        first = acts[0]
        rows.append(
            {
                "school_id": school.id,
                "name": school.name,
                "where": getattr(getattr(school, "district", None), "name", "") or "",
                # Real column on School; blank for schools whose address was
                # never captured, and shown as such rather than invented.
                "shipping_address": school.shipping_address or "",
                "planned": (
                    f"{first.activity_type.replace('_', ' ').title()}: "
                    f"{first.planned_date.strftime('%-d %b')}"
                    if first.planned_date
                    else ""
                ),
                "planned_date": first.planned_date,
                **issue,
            }
        )
    rows.sort(
        key=lambda r: (
            _PRECEDENCE.get(r["key"], 9),
            r["planned_date"] or date.max,
            r["name"],
        )
    )
    # "Support complete" rows are not urgent — the card shows problems only.
    rows = [
        r
        for r in rows
        if r["key"] != "intervention_follow_up" or r["severity"] != "normal"
    ]

    # This card is now an UNASSIGNED queue. A school someone already owns has
    # left the queue — it has not gone away, it has moved to Actions Sent, and
    # showing it here would invite a second person to send it again.
    #
    # Excluded per school rather than per condition key, matching the PL card
    # in apps/analytics/pl_analytics_service.py. One row here is one school
    # under its highest issue, so once that school has an owner it is not
    # unassigned — and two cards using two different exclusion rules would be
    # a drift waiting to happen. Dedup of the ACTIONS themselves still uses
    # the precise condition key, so two genuinely distinct problems at one
    # school remain two separate tracked responsibilities.
    assigned = set(
        TeamAction.objects.filter(
            school_id__in=[r["school_id"] for r in rows],
            fy=fy,
            state__in=ACTIVE_STATES,
        ).values_list("school_id", flat=True)
    )
    unassigned = [r for r in rows if r["school_id"] not in assigned]

    return {
        "rows": unassigned[:limit],
        # The count now means "unassigned", matching what the card shows. The
        # assigned tally is returned alongside so the card can say where the
        # rest went instead of appearing to have silently lost schools.
        "total_schools": len(unassigned),
        "assigned_count": len(assigned),
        "month": month,
        "fy": fy,
    }
