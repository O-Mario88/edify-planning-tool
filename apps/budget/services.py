"""
Budget service — the cost spine. Ports the legacy budget.service.

CD-owned cost-settings CRUD (with append-only version history), the costing
preview surface, schedule-derived annual budget, weekly fund-request line items,
and the monthly budget board.
"""

from __future__ import annotations

import re

from datetime import date, timedelta

from django.db import transaction
from django.db.models import Max, Sum, Q
from django.utils import timezone

from apps.core.exceptions import BadRequest, Forbidden
from apps.core.fy import get_operational_fy
from apps.core.scoping import activity_country_q, resolve_user_scope

from .models import (
    CostCatalogue,
    CostSetting,
    CostSettingHistory,
    RateCardStatus,
)
from .reference import CANONICAL_RATE_KEYS, RETIRED_COST_SETTING_KEYS
from apps.core.activity_types import TRAINING_TYPES, NON_FUNDABLE_ACTIVITY_STATUSES

# Calendar month → fiscal quarter (Oct-start FY: Q1 Oct–Dec … Q4 Jul–Sep),
# matching apps/core/fy.py::get_quarter_for_date.
_FISCAL_QUARTER_BY_MONTH = {
    10: "Q1",
    11: "Q1",
    12: "Q1",
    1: "Q2",
    2: "Q2",
    3: "Q2",
    4: "Q3",
    5: "Q3",
    6: "Q3",
    7: "Q4",
    8: "Q4",
    9: "Q4",
}


# ── Rate card ────────────────────────────────────────────────────────────────
def visible_rates(catalogue):
    """The rows a rate card SHOWS: the canonical registry plus every cost the
    Country Director added for one activity."""
    from django.db.models import Q

    return CostSetting.objects.filter(catalogue=catalogue).filter(
        Q(key__in=CANONICAL_RATE_KEYS) | Q(catalogue_item__isnull=False)
    )


def pricing_rates(catalogue):
    """The rows a rate card PRICES with: what it shows, plus any row still
    under a key the 2026-09-06 list renamed, so a card seeded before the
    list (a saved snapshot's, a test's) answers for the new key."""
    from django.db.models import Q

    from apps.budget.reference import RATE_ALIASES

    old_keys = {old for olds in RATE_ALIASES.values() for old in olds}
    return CostSetting.objects.filter(catalogue=catalogue).filter(
        Q(key__in=CANONICAL_RATE_KEYS | old_keys) | Q(catalogue_item__isnull=False)
    )


def linked_rate_key(catalogue_item, label: str) -> str:
    """The stable key of a cost added for one activity: the item's code and
    the cost's name, so two costs on one activity never collide."""
    slug = re.sub(r"[^a-z0-9]+", "_", (label or "").strip().lower()).strip("_")[:48]
    if not slug:
        raise BadRequest("Give the cost a name.")
    return f"activity:{catalogue_item.stable_code.lower()}:{slug}"


def list_cost_settings(principal, query: dict) -> dict:
    # The registry is an allow-list, rather than merely excluding known old
    # keys. This prevents an ad-hoc alias from creating another editable source
    # for an allowance that already exists.
    from .costing_service import active_catalogue

    catalogue = active_catalogue(query.get("fy"))
    qs = CostSetting.objects.none()
    if catalogue is not None:
        qs = visible_rates(catalogue).select_related("catalogue_item").order_by("label")
    settings_list = [
        {
            "id": c.id,
            "key": c.key,
            "label": c.label,
            "unit": c.unit,
            "unitCost": c.unit_cost,
            "approvedMinimum": c.approved_minimum,
            "fy": c.fy,
            "version": c.version,
            "catalogueItemId": c.catalogue_item_id,
            "catalogueItemName": c.catalogue_item.display_name
            if c.catalogue_item_id
            else None,
        }
        for c in qs
    ]
    return {
        "settings": settings_list,
        "count": len(settings_list),
    }


def upsert_cost_setting(data: dict, principal) -> dict:
    """CD upserts a rate. Bumps version + appends to history on change."""
    if getattr(principal, "active_role", None) != "CountryDirector":
        raise Forbidden(
            "Only the Country Director may publish an operational rate change."
        )
    key = data.get("key")
    if not key:
        raise BadRequest("key is required.")
    if key in RETIRED_COST_SETTING_KEYS:
        raise BadRequest(
            "This is a retired cost item retained only for historical audit. "
            "Update its canonical Cost Catalogue item instead."
        )
    # A cost added for one activity is keyed "activity:<code>:<name>" and
    # carries the item; it is as editable as a canonical rate.
    linked_item = data.get("catalogueItem")
    if (
        key not in CANONICAL_RATE_KEYS
        and linked_item is None
        and not key.startswith("activity:")
    ):
        raise BadRequest(
            "Unknown cost item. Cost settings must be registered in the "
            "canonical Cost Catalogue or added for an activity before they can be edited."
        )
    label = data.get("label") or key.replace("_", " ").title()
    new_cost = data.get("unitCost")
    if new_cost is None:
        raise BadRequest("unitCost is required.")
    try:
        new_cost = int(str(new_cost).replace(",", ""))
    except (TypeError, ValueError):
        raise BadRequest("unitCost must be a whole UGX value.") from None
    if new_cost < 0:
        raise BadRequest("unitCost cannot be negative.")
    reason = str(data.get("reason") or "").strip()
    if not reason:
        raise BadRequest("An adjustment reason is required for every rate change.")
    fy = data.get("fy")

    from .costing_service import active_catalogue

    catalogue = active_catalogue(fy)
    if catalogue is None:
        raise BadRequest(
            "No active CD Cost Catalogue exists for this fiscal year. "
            "Publish the catalogue before setting rates."
        )

    with transaction.atomic():
        catalogue = CostCatalogue.objects.select_for_update().get(id=catalogue.id)
        existing = CostSetting.objects.filter(key=key, catalogue=catalogue).first()
        if key not in CANONICAL_RATE_KEYS and existing is None and linked_item is None:
            raise BadRequest("Unknown cost item. Add it for an activity first.")
        if existing is not None and existing.catalogue_item_id:
            linked_item = existing.catalogue_item
        old_minimum = existing.approved_minimum if existing else None
        new_minimum = data.get("approvedMinimum", old_minimum)
        if new_minimum in (None, ""):
            new_minimum = None
        else:
            try:
                new_minimum = int(str(new_minimum).replace(",", ""))
            except (TypeError, ValueError):
                raise BadRequest(
                    "Minimum viable cost must be a whole UGX value."
                ) from None
            if new_minimum < 0:
                raise BadRequest("Minimum viable cost cannot be negative.")
        if new_minimum is not None and new_cost < new_minimum:
            raise BadRequest(
                "The country operational rate is below the approved minimum "
                "viable cost. Revise the activity scope, delivery method, or "
                "rate before publishing."
            )
        old_cost = existing.unit_cost if existing else None
        now = timezone.now()
        next_version = (
            CostCatalogue.objects.filter(
                country=catalogue.country,
                fy=catalogue.fy,
                kind=catalogue.kind,
            ).aggregate(max_version=Max("version"))["max_version"]
            or 0
        ) + 1
        catalogue.is_active = False
        catalogue.status = RateCardStatus.SUPERSEDED
        catalogue.superseded_at = now
        catalogue.save(
            update_fields=["is_active", "status", "superseded_at", "updated_at"]
        )
        next_catalogue = CostCatalogue.objects.create(
            country=catalogue.country,
            fy=catalogue.fy,
            kind=catalogue.kind,
            version=next_version,
            is_active=True,
            status=RateCardStatus.PUBLISHED,
            label=catalogue.label,
            effective_from=catalogue.effective_from,
            effective_to=catalogue.effective_to,
            currency=catalogue.currency,
            created_by=principal.user_id,
            approved_by=principal.user_id,
            published_by=principal.user_id,
            published_at=now,
            activated_at=now,
            notes=reason,
            material_difference_threshold_bps=catalogue.material_difference_threshold_bps,
            required_school_visits_per_day=catalogue.required_school_visits_per_day,
        )
        cloned = []
        for rate in CostSetting.objects.filter(catalogue=catalogue):
            is_target = rate.key == key
            if is_target and existing is not None:
                # Preserve the target row's identity for legacy callers while
                # moving it to the newly-published card. A replacement copy
                # with the old value remains on the superseded card, so its
                # historical version is still complete and immutable.
                continue
            cloned.append(
                CostSetting(
                    catalogue=next_catalogue,
                    key=rate.key,
                    label=label if is_target else rate.label,
                    unit_cost=new_cost if is_target else rate.unit_cost,
                    fy=next_catalogue.fy,
                    version=rate.version + 1 if is_target else rate.version,
                    unit=rate.unit,
                    approved_minimum=rate.approved_minimum,
                    geographic_scope=rate.geographic_scope,
                    costing_profile_scope=rate.costing_profile_scope,
                    catalogue_item=rate.catalogue_item,
                    created_by=principal.user_id,
                )
            )
        if existing is None:
            from apps.budget.reference import RATE_UNITS

            cloned.append(
                CostSetting(
                    catalogue=next_catalogue,
                    key=key,
                    label=label,
                    unit=data.get("unit") or RATE_UNITS.get(key, "per activity"),
                    unit_cost=new_cost,
                    fy=next_catalogue.fy,
                    version=1,
                    approved_minimum=new_minimum,
                    catalogue_item=linked_item,
                    created_by=principal.user_id,
                )
            )
        CostSetting.objects.bulk_create(cloned)
        if existing is not None:
            old_state = {
                "label": existing.label,
                "unit_cost": existing.unit_cost,
                "fy": existing.fy,
                "version": existing.version,
                "unit": existing.unit,
                "approved_minimum": existing.approved_minimum,
                "geographic_scope": existing.geographic_scope,
                "costing_profile_scope": existing.costing_profile_scope,
                "catalogue_item": existing.catalogue_item,
                "created_by": existing.created_by,
            }
            existing.catalogue = next_catalogue
            existing.label = label
            existing.unit_cost = new_cost
            existing.approved_minimum = new_minimum
            existing.fy = next_catalogue.fy
            existing.version += 1
            existing.created_by = principal.user_id
            existing.save()
            CostSetting.objects.create(
                catalogue=catalogue,
                key=key,
                **old_state,
            )
            setting = existing
        else:
            setting = CostSetting.objects.get(catalogue=next_catalogue, key=key)
        CostSettingHistory.objects.create(
            key=key,
            label=label,
            old_unit_cost=old_cost,
            new_unit_cost=new_cost,
            old_approved_minimum=old_minimum,
            new_approved_minimum=new_minimum,
            version=setting.version,
            fy=next_catalogue.fy,
            changed_by_user_id=principal.user_id,
            reason=reason,
        )
        from apps.audit.services import log as audit_log

        audit_log(
            action="rate_card.operational.version.published",
            subject_kind="CostCatalogue",
            subject_id=next_catalogue.id,
            actor_id=principal.user_id,
            actor_role=getattr(principal, "active_role", None),
            payload={
                "supersedes": catalogue.id,
                "version": next_catalogue.version,
                "changedKey": key,
                "oldUnitCost": old_cost,
                "newUnitCost": new_cost,
                "oldApprovedMinimum": old_minimum,
                "newApprovedMinimum": new_minimum,
            },
            required=True,
        )
    # The plans already made follow the catalogue (owner, 2026-10-05: "I still
    # see the old cost being fetched ... even when the cost is changed"):
    # open, unpaid work priced with the old rate is re-priced now, and its
    # draft weekly and monthly requests with it (apps.budget.repricing).
    from apps.budget.repricing import reprice_after_catalogue_change

    return {
        "id": setting.id,
        "key": setting.key,
        "label": setting.label,
        "unitCost": setting.unit_cost,
        "fy": setting.fy,
        "version": setting.version,
        "catalogueItemId": setting.catalogue_item_id,
        "repricing": reprice_after_catalogue_change(),
    }


def add_linked_cost(data: dict, principal) -> dict:
    """The Country Director adds a cost for one activity (owner, 2026-09-06).

    `data`: catalogueItemId, label, unitCost, approvedMinimum, reason. The
    cost is keyed to the activity and priced on every schedule of it.
    """
    from apps.activity_catalogue.models import ActivityCatalogueItem

    item_id = str(data.get("catalogueItemId") or "").strip()
    if not item_id:
        raise BadRequest("Choose the activity this cost belongs to.")
    item = ActivityCatalogueItem.objects.filter(id=item_id).first()
    if item is None:
        raise BadRequest("Choose the activity this cost belongs to.")
    label = str(data.get("label") or "").strip()
    key = linked_rate_key(item, label)
    return upsert_cost_setting(
        {
            "key": key,
            "label": label,
            "unit": "per activity",
            "unitCost": data.get("unitCost"),
            "approvedMinimum": data.get("approvedMinimum"),
            "reason": data.get("reason"),
            "fy": data.get("fy"),
            "catalogueItem": item,
        },
        principal,
    )


def cost_setting_history(key: str, principal) -> list[dict]:
    qs = CostSettingHistory.objects.filter(key=key).order_by("-changed_at")
    return [
        {
            "key": h.key,
            "label": h.label,
            "oldUnitCost": h.old_unit_cost,
            "newUnitCost": h.new_unit_cost,
            "oldApprovedMinimum": h.old_approved_minimum,
            "newApprovedMinimum": h.new_approved_minimum,
            "version": h.version,
            "fy": h.fy,
            "changedByUserId": h.changed_by_user_id,
            "reason": h.reason,
            "changedAt": h.changed_at.isoformat() if h.changed_at else None,
        }
        for h in qs
    ]


# ── Costing preview ──────────────────────────────────────────────────────────
def cost_preview(data: dict, principal) -> dict:
    """Preview the cost of a notional activity.

    Delegates to the canonical CostingService preview (active catalogue +
    FY-aware rate resolution) instead of keeping a second, unfiltered rate
    card here — the old local copy read every CostSetting row including
    retired keys, so previews could disagree with the engine that actually
    prices scheduled activities."""
    from .costing_service import preview as costing_preview

    result = costing_preview(data)
    return {
        "amount": result["amount"],
        "lines": [
            {
                "label": line["label"],
                "key": line["key"],
                "unit": line["unit"],
                "qty": line["qty"],
                "amount": line["amount"],
                "missing": line["missing"],
            }
            for line in result["lines"]
        ],
        "costMissing": result["costMissing"],
        "missingItems": result["missingItems"],
        "canSchedule": result["canSchedule"],
    }


# ── Schedule-derived budget ──────────────────────────────────────────────────
def from_schedule(principal, query: dict) -> dict:
    """Annual budget derived from the caller's scheduled activities.

    Sums the persisted ActivityScheduleCostLine amounts (the authoritative
    schedule-time snapshot) with a single prefetch — no per-activity line query.
    Returns the full contract the frontend monthly/quarterly/FY budget views need:
    per-month totals + counts (every activity type: visits, training, cluster
    meetings), per-type, per-delivery, and cost-missing counts."""
    from apps.activities.models import Activity

    fy = query.get("fy") or get_operational_fy()
    scope = resolve_user_scope(principal)
    qs = (
        Activity.objects.filter(deleted_at__isnull=True, fy=fy)
        .exclude(status__in=NON_FUNDABLE_ACTIVITY_STATUSES)
        .exclude(delivery_type="partner", planned_date__isnull=True)
    )
    if not scope.country_scope:
        if scope.staff_ids:
            qs = qs.filter(responsible_staff_id__in=scope.staff_ids)
        elif scope.partner_ids:
            qs = qs.filter(assigned_partner_id__in=scope.partner_ids)
        else:
            qs = qs.none()
    else:
        qs = qs.filter(activity_country_q(scope))
    activities = list(qs.prefetch_related("schedule_cost_lines"))

    MONTH_LABELS = {
        1: "Jan",
        2: "Feb",
        3: "Mar",
        4: "Apr",
        5: "May",
        6: "Jun",
        7: "Jul",
        8: "Aug",
        9: "Sep",
        10: "Oct",
        11: "Nov",
        12: "Dec",
    }

    total = 0
    scheduled_total = 0
    cost_missing_count = 0
    unscheduled_count = 0
    unscheduled_amount = 0
    by_type: dict[str, int] = {}
    by_type_count: dict[str, int] = {}
    by_month_amount: dict[int, int] = {}
    by_month_count: dict[int, int] = {}
    by_month_trainings: dict[int, int] = {}
    staff_amount = staff_count = 0
    partner_amount = partner_count = 0

    for a in activities:
        amount = sum(line.amount for line in a.schedule_cost_lines.all())
        # NO est_cost_cents fallback: authoritative totals come from canonical
        # cost lines only. A scheduled activity with no lines is a System
        # Health signal (missing_cost_lines_count), not a number to guess —
        # the estimate could double-count once lines are later snapshotted.
        total += amount
        if a.cost_missing:
            cost_missing_count += 1
        if not a.scheduled_date:
            unscheduled_count += 1
            unscheduled_amount += amount
        else:
            scheduled_total += amount
        # By activity type.
        by_type[a.activity_type] = by_type.get(a.activity_type, 0) + amount
        by_type_count[a.activity_type] = by_type_count.get(a.activity_type, 0) + 1
        # By month (1-12 calendar month, from the schedule-time snapshot that
        # costing_service.apply_to_activity always writes). The legacy
        # planned_month field is only populated when a caller happens to pass
        # plannedMonth explicitly and silently under-counts otherwise — a.month
        # is set reliably, from the same scheduled_date, every time. No month
        # means unscheduled.
        if a.month:
            by_month_amount[a.month] = by_month_amount.get(a.month, 0) + amount
            by_month_count[a.month] = by_month_count.get(a.month, 0) + 1
            if a.activity_type in TRAINING_TYPES:
                by_month_trainings[a.month] = by_month_trainings.get(a.month, 0) + 1
        # By delivery.
        if a.delivery_type == "partner":
            partner_amount += amount
            partner_count += 1
        else:
            staff_amount += amount
            staff_count += 1

    by_month = [
        {
            "month": m,
            "label": MONTH_LABELS.get(m, str(m)),
            "amount": by_month_amount.get(m, 0),
            "count": by_month_count.get(m, 0),
            "trainings": by_month_trainings.get(m, 0),
        }
        for m in range(1, 13)
        if by_month_count.get(m, 0) > 0
    ]
    by_type_list = [
        {"type": t, "amount": amt, "count": by_type_count.get(t, 0)}
        for t, amt in by_type.items()
    ]

    active_months = [m for m in by_month if m["amount"] > 0]
    avg_amount = (
        (sum(m["amount"] for m in active_months) / len(active_months))
        if active_months
        else 0
    )

    busy_months = []
    slow_months = []

    for m in by_month:
        amt = m["amount"]
        if amt > 0:
            if avg_amount > 0 and amt > avg_amount * 1.15:
                busy_months.append(
                    {
                        "month": m["month"],
                        "amount": amt,
                        "count": m["count"],
                        "insight": f"{m['label']} is a busy month with above-average scheduled activity.",
                    }
                )
            elif avg_amount > 0 and amt < avg_amount * 0.85:
                slow_months.append(
                    {
                        "month": m["month"],
                        "amount": amt,
                        "count": m["count"],
                        "insight": f"{m['label']} is a slow month with below-average activity.",
                    }
                )

    return {
        "fy": fy,
        "role": scope.active_role,
        "scope": "country"
        if scope.country_scope
        else ("team" if scope.can_view_team else "own"),
        "total": total,
        "scheduledTotal": scheduled_total,
        "activityCount": len(activities),
        "costMissingCount": cost_missing_count,
        "unscheduledCount": unscheduled_count,
        "unscheduledAmount": unscheduled_amount,
        "byMonth": by_month,
        "byQuarter": _by_quarter_from_activities(activities),
        "byType": by_type_list,
        "byActivityType": by_type,  # legacy field kept for older consumers
        "byDelivery": {
            "staff": {"amount": staff_amount, "count": staff_count},
            "partner": {"amount": partner_amount, "count": partner_count},
        },
        "avgMonthlyCost": round(total / 12) if total else 0,
        "busyMonths": busy_months,
        "slowMonths": slow_months,
    }


def _by_quarter_from_activities(activities) -> list[dict]:
    """Per-quarter amount + count across all activity types."""
    amt: dict[str, int] = {}
    cnt: dict[str, int] = {}
    for a in activities:
        amount = sum(line.amount for line in a.schedule_cost_lines.all())
        q = a.quarter
        amt[q] = amt.get(q, 0) + amount
        cnt[q] = cnt.get(q, 0) + 1
    return [
        {"quarter": q, "amount": amt.get(q, 0), "count": cnt.get(q, 0)}
        for q in ("Q1", "Q2", "Q3", "Q4")
        if cnt.get(q, 0)
    ]


def weekly(principal, query: dict) -> dict:
    """Weekly fund-request rollup for a month. Returns the full BeBudgetWeekly contract."""
    from apps.activities.models import Activity

    fy = query.get("fy") or get_operational_fy()
    month_val = query.get("month")
    month = int(month_val) if month_val else 1
    scope = resolve_user_scope(principal)

    qs = (
        Activity.objects.filter(deleted_at__isnull=True, fy=fy, month=month)
        .exclude(status__in=["cancelled", "rejected", "deferred"])
        .exclude(delivery_type="partner", planned_date__isnull=True)
    )
    if not scope.country_scope:
        if scope.staff_ids:
            qs = qs.filter(responsible_staff_id__in=scope.staff_ids)
        elif scope.partner_ids:
            qs = qs.filter(assigned_partner_id__in=scope.partner_ids)
        else:
            qs = qs.none()
    else:
        qs = qs.filter(activity_country_q(scope))

    activities = list(
        qs.select_related("school", "cluster").prefetch_related("schedule_cost_lines")
    )

    lines = []
    total_cents = 0
    cost_missing_count = 0

    # Weeks rollup, bucketed by the Monday-anchored week_start_date the cost
    # lines themselves carry (the same anchor costing_service.apply_to_activity
    # persists everywhere else). The old day-of-month formula
    # min(5, (day-1)//7 + 1) disagreed with those stored weeks: e.g. a
    # Wednesday-the-1st and the Monday before it are the same operational week
    # but landed in different buckets.
    week_amounts: dict[date, int] = {}
    week_counts: dict[date, int] = {}

    def _monday_for(a) -> date | None:
        for line in a.schedule_cost_lines.all():
            if line.week_start_date:
                return line.week_start_date
        if a.week_start_date:
            return a.week_start_date
        if a.planned_date:
            return a.planned_date - timedelta(days=a.planned_date.weekday())
        return None

    for a in activities:
        amount = sum(line.amount for line in a.schedule_cost_lines.all())
        total_cents += amount
        if a.cost_missing:
            cost_missing_count += 1

        monday = _monday_for(a)
        if monday is not None:
            week_amounts[monday] = week_amounts.get(monday, 0) + amount
            week_counts[monday] = week_counts.get(monday, 0) + 1

        # Serialize cost lines
        cost_lines = [
            {
                "label": line.label,
                "key": line.cost_setting_key,
                "unit": line.unit_cost,
                "qty": line.quantity,
                "amount": line.amount,
                "missing": False,
            }
            for line in a.schedule_cost_lines.all()
        ]

        lines.append(
            {
                "id": a.id,
                "activityType": a.activity_type,
                "deliveryType": a.delivery_type,
                "status": a.status,
                "month": a.month,
                "weekStart": monday.isoformat() if monday else None,
                "scheduledDate": a.scheduled_date.isoformat()
                if a.scheduled_date
                else None,
                "place": a.school.name
                if a.school
                else (a.cluster.name if a.cluster else ""),
                "district": a.school.district.name
                if a.school and a.school.district
                else "",
                "staff": a.responsible_staff_id or "",
                "partner": a.assigned_partner_id or "",
                "amount": amount,
                "costMissing": a.cost_missing,
                "lines": cost_lines,
                "paymentStatus": a.payment_status,
                "iaVerificationStatus": a.ia_verification_status,
            }
        )

    ordered_mondays = sorted(week_amounts)
    week_index = {monday: i + 1 for i, monday in enumerate(ordered_mondays)}
    weeks = [
        {
            "key": monday.isoformat(),
            "label": f"Week of {monday:%d %b}",
            "weekStart": monday.isoformat(),
            "month": month,
            "week": week_index[monday],
            "amount": week_amounts[monday],
            "count": week_counts[monday],
        }
        for monday in ordered_mondays
    ]
    for entry in lines:
        monday_iso = entry["weekStart"]
        entry["week"] = (
            week_index.get(date.fromisoformat(monday_iso)) if monday_iso else None
        )

    return {
        "fy": fy,
        "role": scope.active_role or "",
        "total": total_cents,
        "count": len(activities),
        "costMissingCount": cost_missing_count,
        "weeks": weeks,
        "lines": lines,
    }


def board(principal, query: dict) -> dict:
    from apps.activities.models import Activity
    from apps.core.fy import get_operational_fy

    fy = query.get("fy") or get_operational_fy()
    scope = resolve_user_scope(principal)
    qs = (
        Activity.objects.filter(deleted_at__isnull=True, fy=fy)
        .exclude(status__in=NON_FUNDABLE_ACTIVITY_STATUSES)
        .exclude(delivery_type="partner", planned_date__isnull=True)
    )

    lens = query.get("lens", "own")
    if not scope.country_scope:
        if lens == "team" and scope.supervised_staff_ids:
            qs = qs.filter(responsible_staff_id__in=scope.supervised_staff_ids)
        elif scope.staff_ids:
            qs = qs.filter(responsible_staff_id__in=scope.staff_ids)
        elif scope.partner_ids:
            qs = qs.filter(assigned_partner_id__in=scope.partner_ids)
        else:
            qs = qs.none()
    else:
        qs = qs.filter(activity_country_q(scope))

    activities = list(qs.prefetch_related("schedule_cost_lines"))

    total_fy = 0
    cost_missing_count = 0

    month_data = {}
    category_data = {}

    # Monday-anchored week windows in local time — ISO week numbers gated on
    # the calendar year broke across the 52/53-week year boundary, and raw-UTC
    # .date() could shift an evening activity into the wrong week.
    today = timezone.localdate()
    this_week_start = today - timedelta(days=today.weekday())
    next_week_start = this_week_start + timedelta(days=7)

    this_week_total = 0
    next_week_total = 0
    this_month_total = 0
    this_quarter_total = 0

    MONTH_NAMES = {
        1: "Jan",
        2: "Feb",
        3: "Mar",
        4: "Apr",
        5: "May",
        6: "Jun",
        7: "Jul",
        8: "Aug",
        9: "Sep",
        10: "Oct",
        11: "Nov",
        12: "Dec",
    }

    category_groups = {}
    activity_index = 1

    for a in activities:
        amount = sum(line.amount for line in a.schedule_cost_lines.all())
        # NO est_cost_cents fallback — canonical cost lines only (see
        # from_schedule above for the rationale).

        total_fy += amount
        if a.cost_missing:
            cost_missing_count += 1

        m = a.month
        if m:
            if m not in month_data:
                month_data[m] = {"amount": 0, "count": 0}
            month_data[m]["amount"] += amount
            month_data[m]["count"] += 1

        cat = a.activity_type.replace("_", " ").title()
        category_data[cat] = category_data.get(cat, 0) + amount

        if a.scheduled_date:
            act_date = timezone.localtime(a.scheduled_date).date()
            act_week_start = act_date - timedelta(days=act_date.weekday())
            if act_week_start == this_week_start:
                this_week_total += amount
            elif act_week_start == next_week_start:
                next_week_total += amount

        if a.month:
            if a.month == today.month:
                this_month_total += amount

            # Fiscal quarters (Oct-start FY, matching apps/core/fy.py and the
            # period_total map below) — the old calendar map here contradicted
            # the fiscal one a few lines down.
            this_q = _FISCAL_QUARTER_BY_MONTH.get(today.month, "Q1")
            if _FISCAL_QUARTER_BY_MONTH.get(a.month) == this_q:
                this_quarter_total += amount

        if cat not in category_groups:
            category_groups[cat] = []

        resp = a.responsible_staff_id or a.assigned_partner_id or "—"

        category_groups[cat].append(
            {
                "index": activity_index,
                "activity": a.activity_type.replace("_", " ").title(),
                "schoolCount": 1 if a.school_id else 0,
                "responsible": resp,
                "unitCost": amount,
                "total": amount,
                "costMissing": a.cost_missing,
            }
        )
        activity_index += 1

    by_category = []
    for cat, amt in category_data.items():
        by_category.append(
            {
                "label": cat,
                "amount": amt,
                "pct": round(amt / total_fy * 100) if total_fy else 0,
            }
        )
    by_category.sort(key=lambda x: x["amount"], reverse=True)

    by_month = []
    for m in range(1, 13):
        m_info = month_data.get(m, {"amount": 0, "count": 0})
        by_month.append(
            {
                "month": m,
                "label": MONTH_NAMES[m],
                "amount": m_info["amount"],
                "count": m_info["count"],
            }
        )

    grouped = []
    for cat, rows in category_groups.items():
        grouped.append(
            {
                "category": cat,
                "rows": rows,
                "amount": category_data.get(cat, 0),
            }
        )

    period_total = total_fy
    req_month = query.get("month")
    req_quarter = query.get("quarter")
    if req_month:
        period_total = month_data.get(int(req_month), {}).get("amount", 0)
    elif req_quarter:
        q_months = {
            "Q1": [10, 11, 12],
            "Q2": [1, 2, 3],
            "Q3": [4, 5, 6],
            "Q4": [7, 8, 9],
        }.get(req_quarter, [])
        period_total = sum(month_data.get(m, {}).get("amount", 0) for m in q_months)

    role_str = scope.active_role or "CCEO"
    scope_str = (
        "country" if scope.country_scope else ("team" if scope.can_view_team else "own")
    )
    view_mode_str = (
        "country_summary"
        if role_str == "RegionalVicePresident"
        else (
            "team"
            if role_str == "Program Lead"
            else ("own" if role_str == "CCEO" else "country")
        )
    )

    workflow = [
        {
            "step": 1,
            "label": "Plan & cost from catalogue",
            "detail": "Staff schedule activities; costs auto-calculated.",
        },
        {
            "step": 2,
            "label": "CCEO → PL review",
            "detail": "CCEO plans route to Program Lead.",
        },
        {
            "step": 3,
            "label": "PL / IA / Accountant → CD",
            "detail": "Other roles route to Country Director.",
        },
        {
            "step": 4,
            "label": "CD approval + admin cost",
            "detail": "CD adds administrative costs.",
        },
        {
            "step": 5,
            "label": "RVP final approval",
            "detail": "Country consolidation for RVP sign-off.",
        },
    ]

    return {
        "fy": fy,
        "role": role_str,
        "scope": scope_str,
        "viewMode": view_mode_str,
        "lens": query.get("lens", "month"),
        "lensLabel": f"FY{fy} Budget",
        "period": {
            "month": int(req_month) if req_month else None,
            "quarter": req_quarter,
        },
        "summary": {
            "thisWeek": this_week_total,
            "nextWeek": next_week_total,
            "thisMonth": this_month_total,
            "thisQuarter": this_quarter_total,
            "fiscalYear": total_fy,
            "periodTotal": period_total,
            "activityCount": len(activities),
            "costMissingCount": cost_missing_count,
        },
        "grouped": grouped,
        "byCategory": by_category,
        "byMonth": by_month,
        "workflow": workflow,
    }


# ── My Budget workspace ─────────────────────────────────────────────────────
def _workspace_owner_ids(principal, scope, *, include_team: bool) -> list[str] | None:
    """Return ledger owners for a personal or Program Lead team budget."""
    if scope.country_scope:
        return None

    from apps.accounts.models import StaffProfile

    user_id = getattr(principal, "user_id", None) or getattr(principal, "id", None)
    owner_ids = {user_id}
    owner_ids.update(
        StaffProfile.objects.filter(user_id=user_id).values_list("id", flat=True)
    )
    if (
        include_team
        and scope.active_role == "Program Lead"
        and scope.supervised_staff_ids
    ):
        owner_ids.update(scope.supervised_staff_ids)
        owner_ids.update(
            StaffProfile.objects.filter(id__in=scope.supervised_staff_ids).values_list(
                "user_id", flat=True
            )
        )
    return [owner_id for owner_id in owner_ids if owner_id]


def _month_start_for_key(month_key: str | None) -> date | None:
    try:
        year, month = (int(part) for part in (month_key or "").split("-", 1))
        return date(year, month, 1)
    except (TypeError, ValueError):
        return None


def _calendar_periods(fy: str, anchor: date) -> dict[str, dict]:
    """Build the four budget periods around one selected planning date."""
    from apps.core.fy import (
        get_fy_date_range,
        get_quarter_date_range,
        get_quarter_for_date,
    )

    week_start = anchor - timedelta(days=anchor.weekday())
    week_end = week_start + timedelta(days=6)
    month_start = anchor.replace(day=1)
    next_month = (month_start.replace(day=28) + timedelta(days=4)).replace(day=1)
    month_end = next_month - timedelta(days=1)
    quarter = get_quarter_for_date(anchor)
    quarter_start_dt, quarter_end_dt = get_quarter_date_range(fy, quarter)
    fy_start_dt, fy_end_dt = get_fy_date_range(fy)
    quarter_start = quarter_start_dt.date()
    quarter_end = (quarter_end_dt - timedelta(days=1)).date()
    fy_start = fy_start_dt.date()
    fy_end = (fy_end_dt - timedelta(days=1)).date()
    return {
        "week": {
            "key": "week",
            "label": "Week",
            "title": f"Week of {week_start:%d %b} – {week_end:%d %b %Y}",
            "start": week_start,
            "end": week_end,
        },
        "month": {
            "key": "month",
            "label": "Month",
            "title": anchor.strftime("%B %Y"),
            "start": month_start,
            "end": month_end,
        },
        "quarter": {
            "key": "quarter",
            "label": "Quarter",
            "title": f"{quarter} FY {fy} · {quarter_start:%d %b} – {quarter_end:%d %b %Y}",
            "start": quarter_start,
            "end": quarter_end,
        },
        "fy": {
            "key": "fy",
            "label": "Fiscal Year",
            "title": f"FY {fy} · {fy_start:%d %b %Y} – {fy_end:%d %b %Y}",
            "start": fy_start,
            "end": fy_end,
        },
    }


# Everything budget_workspace and budget_groups read from a selected line.
_LEDGER_LINE_FIELDS = (
    "activity_id",
    "responsible_user",
    "amount",
    "label",
    "cost_setting_key",
    "line_item_type",
    "quantity",
    "unit_cost",
    "planned_date",
    "partner_id",
)
_LEDGER_ACTIVITY_FIELDS = (
    "id",
    "activity_type",
    "programme_activity_type",
    "delivery_type",
    "teachers_attended",
    "leaders_attended",
    "other_participants",
    "expected_participants",
    "daily_visit_batch_id",
)


def cost_line_rows(lines, line_fields, activity_fields) -> list:
    """Read schedule cost lines as plain rows rather than models.

    Each row carries ``line_fields`` as attributes and ``row.activity`` carries
    ``activity_fields``. A country month is ~7,000 lines, and building a full
    cost line plus a 114-column Activity per line was most of the Budget
    page's CPU. A read of an unlisted field raises AttributeError rather than
    silently querying per row.
    """
    from collections import namedtuple

    line_row = namedtuple("CostLineRow", (*line_fields, "activity"))
    activity_row = namedtuple("CostLineActivity", activity_fields)
    split = len(line_fields)
    return [
        line_row(*values[:split], activity_row(*values[split:]))
        for values in lines.values_list(
            *line_fields, *(f"activity__{field}" for field in activity_fields)
        )
    ]


def _activity_choice_label(field_name: str, value) -> str:
    """Activity.get_<field_name>_display() for a bare value, computed exactly
    as Model._get_FIELD_display does, so plain rows get the same label."""
    from apps.activities.models import Activity
    from apps.core.choice_labels import label_for

    return label_for(Activity, field_name, value)


#: The ledger's training and meeting tables (they count sessions and
#: participants), and the lines whose quantity is a headcount.
LEDGER_TRAINING_TYPES = frozenset(
    {
        "training",
        "in_school_training",
        "school_improvement_training",
        "cluster_training",
        "core_training",
        "cluster_training_ssa_collection",
    }
)
LEDGER_MEETING_TYPES = frozenset({"cluster_meeting", "cluster_meeting_ssa_review"})
LEDGER_PARTICIPANT_LINE_TYPES = frozenset(
    {
        "participant_meals",
        "cluster_meeting_participant_meals",
        "mobilisation",
    }
)
LEDGER_PARTICIPANT_SETTING_KEYS = frozenset(
    {
        "group_training_participant_meal_cost_per_head",
        "cluster_meeting_participant_meal_cost_per_head",
        "meals_per_participant",
        "mobilisation_per_participant",
        "cluster_meeting_cost",
    }
)


def budget_groups(
    selected_lines,
    user_names,
    *,
    admin_lines=(),
    selected=None,
    include_admin=False,
    selected_period="week",
):
    """One activity/item ledger for planned budgets and submitted snapshots."""
    # A training or meeting is funded by the headcount confirmed at scheduling
    # time.  Actual attendance takes precedence after completion; historical
    # cost lines remain a fallback for pre-headcount records created before the
    # dedicated Activity.expected_participants field was introduced.
    training_types = LEDGER_TRAINING_TYPES
    meeting_types = LEDGER_MEETING_TYPES
    participant_line_types = LEDGER_PARTICIPANT_LINE_TYPES
    participant_setting_keys = LEDGER_PARTICIPANT_SETTING_KEYS

    def table_kind(activity) -> str:
        # A non-school programme activity keeps the operational workflow type
        # needed by costing (for example ``partner_activity``) as well as the
        # leadership reporting category selected from the governed catalogue.
        # The reporting category must win for an Admin programme item; treating
        # every unfamiliar workflow type as ``standard`` put Admin money in the
        # School Visits tile even though the schedule and catalogue both called
        # it Admin.
        if activity.programme_activity_type == "admin":
            return "admin"
        activity_type = activity.activity_type
        if activity_type in meeting_types:
            return "meeting"
        if activity_type in training_types:
            return "training"
        return "standard"

    scheduled_participants: dict[str, int] = {}
    for line in selected_lines:
        activity = line.activity
        actual_attendance = sum(
            int(value or 0)
            for value in (
                activity.teachers_attended,
                activity.leaders_attended,
                activity.other_participants,
            )
        )
        if actual_attendance:
            scheduled_participants[activity.id] = actual_attendance
            continue
        if activity.expected_participants:
            scheduled_participants[activity.id] = int(activity.expected_participants)
            continue
        if table_kind(activity) in {"training", "meeting"} and (
            line.line_item_type in participant_line_types
            or line.cost_setting_key in participant_setting_keys
        ):
            scheduled_participants[activity.id] = max(
                scheduled_participants.get(activity.id, 0), int(line.quantity or 0)
            )

    # A day's transport, lunch and night are one rate shared among the day's
    # activities, so a line holds a share and the shares of two days differ
    # with the number of schools on each. "Rate / Unit" is the rate the day
    # fetched (the batch's own snapshot), not the share: a row then reads
    # the Primary or the Secondary district's rate, and never "Mixed" for a
    # reason that has nothing to do with districts (owner, 2026-10-12: "Only
    # those that are crossing from primary to secondary on the same day can
    # be mixed"). An item bought at two rates is two rows.
    from apps.daily_visit_batches.models import DailyVisitBatch
    from apps.daily_visit_batches.pricing import KEY_LABELS as day_rate_keys

    batch_ids = {
        batch_id
        for line in selected_lines
        if line.cost_setting_key in day_rate_keys
        and (batch_id := getattr(line.activity, "daily_visit_batch_id", None))
    }
    day_rates = (
        dict(
            DailyVisitBatch.objects.filter(id__in=batch_ids).values_list(
                "id", "rate_snapshot"
            )
        )
        if batch_ids
        else {}
    )

    def rate_of(line) -> int:
        """The rate the line was priced at (owner, 2026-10-12: "Pick the
        actual rate from the cost catalogue and as calculated"): the rate
        its day fetched from the Cost Catalogue when it was priced, which
        the day keeps; a line that shares no day carries its rate itself."""
        key = line.cost_setting_key
        if key in day_rate_keys:
            snapshot = day_rates.get(
                getattr(line.activity, "daily_visit_batch_id", None)
            )
            if snapshot and snapshot.get(key):
                return int(snapshot[key])
        return int(line.unit_cost or 0)

    # One label lookup per activity type rather than per line: each lookup
    # rebuilds the field's whole choices dict.
    labels: dict[tuple, str] = {}
    groups: dict[str, dict] = {}
    for line in selected_lines:
        activity = line.activity
        label_key = (activity.programme_activity_type, activity.activity_type)
        if label_key not in labels:
            labels[label_key] = (
                _activity_choice_label(
                    "programme_activity_type", activity.programme_activity_type
                )
                if activity.programme_activity_type
                else _activity_choice_label("activity_type", activity.activity_type)
            )
        activity_label = labels[label_key]
        group = groups.setdefault(
            activity_label,
            {
                "label": activity_label,
                "table_kind": table_kind(activity),
                "rows": {},
                "total": 0,
                "staff_total": 0,
                "vendor_total": 0,
                "activity_ids": set(),
            },
        )
        item_label = line.label or line.cost_setting_key.replace("_", " ").title()
        # A partner-delivered training's lump sum IS the facilitation fee for
        # that session (owner, 2026-08-18): one table row for both delivery
        # channels, with the partner share carried by vendor_total rather than
        # a second look-alike line item. The ledger keys stay distinct — only
        # the display row merges.
        if line.cost_setting_key == "partner_training_lump_sum":
            item_label = "Facilitation fee"
        # One row per item AND rate: every row then states the one rate it
        # was priced at, and no row needs a word in place of a figure.
        line_rate = rate_of(line)
        row = group["rows"].setdefault(
            (item_label, line_rate),
            {
                "item": item_label,
                "dates": set(),
                "activity_ids": set(),
                "activity_people": {},
                "rates": set(),
                "owners": set(),
                "staff_total": 0,
                "vendor_total": 0,
                "total": 0,
            },
        )
        row["dates"].add(line.planned_date)
        participant_count = scheduled_participants.get(activity.id, 1)
        row["activity_people"].setdefault(activity.id, participant_count)
        row["activity_ids"].add(activity.id)
        row["rates"].add(line_rate)
        if line.responsible_user:
            row["owners"].add(user_names.get(line.responsible_user, "Staff"))
        is_vendor = activity.delivery_type == "partner" or line.partner_id is not None
        amount = int(line.amount or 0)
        if is_vendor:
            row["vendor_total"] += amount
            group["vendor_total"] += amount
        else:
            row["staff_total"] += amount
            group["staff_total"] += amount
        row["total"] += amount
        group["total"] += amount
        group["activity_ids"].add(activity.id)

    if include_admin and selected_period != "week":
        admin_group = None
        for line in admin_lines:
            planned = _month_start_for_key(line.monthly_budget.month_key)
            if not planned or not (selected["start"] <= planned <= selected["end"]):
                continue
            if admin_group is None:
                admin_group = {
                    "label": "Country Admin Plan",
                    "table_kind": "admin",
                    "rows": {},
                    "total": 0,
                    "staff_total": 0,
                    "vendor_total": 0,
                    "activity_ids": set(),
                    "is_admin": True,
                }
                groups[admin_group["label"]] = admin_group
            item_label = (
                line.description or line.cost_category.replace("_", " ").title()
            )
            row = admin_group["rows"].setdefault(
                (item_label, int(line.unit_cost or 0)),
                {
                    "item": item_label,
                    "dates": set(),
                    "activity_ids": set(),
                    "activity_people": {},
                    "rates": set(),
                    "owners": {"Country admin"},
                    "staff_total": 0,
                    "vendor_total": 0,
                    "total": 0,
                    "admin_quantity": 0,
                },
            )
            amount = int(line.total_cost or 0)
            row["dates"].add(planned)
            row["rates"].add(int(line.unit_cost or 0))
            row["admin_quantity"] += line.quantity
            row["staff_total"] += amount
            row["total"] += amount
            admin_group["staff_total"] += amount
            admin_group["total"] += amount

    formatted_groups = []
    for group in groups.values():
        rows = []
        for row in group["rows"].values():
            rates = sorted(row["rates"])
            rows.append(
                {
                    "item": row["item"],
                    "days": row.get("admin_quantity") or len(row["dates"]),
                    "activity_count": len(row["activity_ids"]),
                    "people": sum(row["activity_people"].values()) or "—",
                    "rate": rates[0] if len(rates) == 1 else None,
                    "mixed_rate": len(rates) > 1,
                    "owners": ", ".join(sorted(row["owners"])) or "—",
                    "staff_total": row["staff_total"],
                    "vendor_total": row["vendor_total"],
                    "total": row["total"],
                }
            )
        formatted_groups.append(
            {
                "label": group["label"],
                "table_kind": group["table_kind"],
                "rows": sorted(
                    rows,
                    key=lambda item: (-item["total"], item["item"], item["rate"] or 0),
                ),
                "total": group["total"],
                "staff_total": group["staff_total"],
                "vendor_total": group["vendor_total"],
                "activity_count": len(group["activity_ids"]),
                "is_admin": group.get("is_admin", False),
            }
        )
    formatted_groups.sort(key=lambda item: (-item["total"], item["label"]))

    return formatted_groups


def weekly_request_budget(wfr):
    """Render the submitted cost-line snapshot, never reprice an approved request."""
    from copy import copy

    lines = []
    for snapshot in wfr.lines.select_related("activity_budget_line__activity"):
        line = copy(snapshot.activity_budget_line)
        line.label = snapshot.description
        line.quantity = snapshot.quantity
        line.unit_cost = snapshot.unit_cost
        line.amount = snapshot.total_cost
        line.line_item_type = snapshot.line_item_type
        lines.append(line)
    groups = budget_groups(lines, {})
    return {
        "groups": groups,
        "total": sum(g["total"] for g in groups),
        "staff_total": sum(g["staff_total"] for g in groups),
    }


def planned_period_q(start, end) -> Q:
    """Use actual cost dates; legacy month-only rows belong to whole months.

    A legacy monthly amount cannot be assigned to an invented week. Such rows
    remain in monthly/quarterly/annual totals, with their recorded fiscal year.
    """
    import calendar

    months = []
    cursor = start.replace(day=1)
    while cursor <= end:
        last = cursor.replace(day=calendar.monthrange(cursor.year, cursor.month)[1])
        if start <= cursor and last <= end:
            months.append(cursor.month)
        cursor = last + timedelta(days=1)
    return Q(planned_date__range=(start, end)) | Q(
        planned_date__isnull=True, month__in=months
    )


def planned_lines_for_period(lines, start, end):
    """The cost lines planned in [start, end]; see planned_period_q."""
    return lines.filter(planned_period_q(start, end))


#: The roles authorised to read the national ledger whatever their scope.
COUNTRY_LEDGER_ROLES = (
    "CountryDirector",
    "Admin",
    "RegionalVicePresident",
    "Accountant",
)


def scoped_budget_lines(principal, query: dict, *, fiscal_years=None) -> dict:
    """The cost lines a Budget page reads for this principal and query, before
    the period is cut: role scope, My/Team/Country, the `staff` and `district`
    narrowing, and never a cancelled or deleted activity's line.

    One place, so the Budget page and the Budget export (owner, 2026-10-12:
    "make sure the budget is an accurate extract from the actual planned
    activities for that period") read the same lines. ``fiscal_years`` lets
    an export whose period crosses 1 October read both years; the page reads
    its own year (and the two a crossing week touches).
    """
    from apps.activities.models import ActivityScheduleCostLine

    scope = resolve_user_scope(principal)
    try:
        anchor = (
            date.fromisoformat(str(query.get("date"))[:10])
            if query.get("date")
            else None
        )
    except ValueError:
        anchor = None
    anchor = anchor or timezone.localdate()
    fy = query.get("fy") or get_operational_fy(anchor)
    periods = _calendar_periods(fy, anchor)
    selected_period = query.get("period") if query.get("period") in periods else "week"
    selected = periods[selected_period]
    is_program_lead = scope.active_role == "Program Lead"
    requested_scope = query.get("budget_scope")
    # The Consolidated Fund Allocation page asks for the whole-country roll-up.
    # Honour it only for roles authorised to see national finance data, so a
    # personal My Budget page cannot be widened by a query parameter.
    country_allowed = (
        scope.country_scope
        or getattr(principal, "active_role", "") in COUNTRY_LEDGER_ROLES
    )
    admin_allowed = getattr(principal, "active_role", "") in (
        "CountryDirector",
        "Admin",
    )
    if requested_scope == "admin" and admin_allowed:
        budget_scope = "admin"
    elif requested_scope == "country" and country_allowed:
        budget_scope = "country"
    elif is_program_lead and requested_scope == "team":
        budget_scope = "team"
    else:
        budget_scope = "my"

    if budget_scope == "country":
        # No owner filter → every scheduled, costed activity nationally.
        # The CD's administrative plan is included as its own "Country Admin
        # Plan" category so the Monthly Fund Request shows the full monthly
        # envelope the RVP is approving.
        owner_ids = None
        include_admin = True
    elif budget_scope == "admin":
        # The CD's operating budget is a separate ledger.  It is deliberately
        # empty of activity cost lines so "Admin Budget" cannot quietly become
        # another country-programme total.
        owner_ids = []
        include_admin = True
    else:
        owner_ids = _workspace_owner_ids(
            principal, scope, include_team=budget_scope == "team"
        )
        include_admin = False

    # A manager reviewing one member at a time: `staff` narrows the ledger to
    # that owner. Validated here, never trusted from the URL — outside country
    # scope only the viewer themselves or someone they supervise is honoured,
    # so a query parameter cannot widen a personal budget.
    requested_staff = str(query.get("staff") or "").strip()
    if requested_staff and budget_scope != "admin":
        if country_allowed:
            staff_ok = True
        else:
            team_ids = _workspace_owner_ids(principal, scope, include_team=True) or []
            staff_ok = requested_staff in team_ids
        if staff_ok:
            from apps.accounts.models import StaffProfile

            owner_ids = [
                requested_staff,
                *StaffProfile.objects.filter(user_id=requested_staff).values_list(
                    "id", flat=True
                ),
            ]

    # A week is its seven days, whichever fiscal years they fall in. The one
    # week a year that crosses 1 October (Mon 28 Sep - Sun 4 Oct 2026) holds
    # lines of two years; cut to the page's year alone it showed only its
    # October days on the Weekly Advance page and only its September days on
    # the Budget page, and neither agreed with the request the week raises,
    # which takes every line in the week by date
    # (apps.fund_requests.weekly_service.generate_weekly_fund_request).
    # The month, quarter and year stay one fiscal year's (`in_year` below),
    # and so does the week when the page is on a year it does not touch.
    week_touches = {
        str(get_operational_fy(periods["week"]["start"])),
        str(get_operational_fy(periods["week"]["end"])),
    }
    week_years = {str(fy)} | (week_touches if str(fy) in week_touches else set())
    if fiscal_years:
        week_years = {str(year) for year in fiscal_years}
    in_year = Q(fiscal_year__in=sorted(week_years))
    base_lines = (
        ActivityScheduleCostLine.objects.filter(
            fiscal_year__in=week_years,
            activity__deleted_at__isnull=True,
        )
        .filter(
            Q(activity__scheduled_date__isnull=False)
            | Q(activity__planned_date__isnull=False)
        )
        .exclude(activity__status__in=NON_FUNDABLE_ACTIVITY_STATUSES)
    )
    if owner_ids is not None:
        base_lines = base_lines.filter(
            Q(responsible_user__in=owner_ids)
            | Q(
                activity__delivery_type="partner",
                activity__monitored_by_staff_id__in=owner_ids,
            )
            | (Q(responsible_user__isnull=True) | Q(responsible_user=""))
            & (
                Q(activity__responsible_staff_id__in=owner_ids)
                | Q(
                    activity__delivery_type="partner",
                    activity__monitored_by_staff_id__in=owner_ids,
                )
            )
        )

    # Staff-funds surfaces (the Fund Requests workspace) exclude partner-
    # delivered work entirely: partners are paid directly through the MOU
    # partner-payment channel (50% advance + verified clearance), never
    # through a staff advance. Budget ROLL-UPS (country/monthly views) keep
    # partner costs — they are real money the organisation pays.
    if query.get("exclude_partner"):
        base_lines = base_lines.exclude(activity__delivery_type="partner").filter(
            partner_id__isnull=True
        )

    # CCEO viewers see only the money they personally receive: vendor-direct
    # mission costs (school-visit transport, Finance-booked accommodation)
    # are hidden — they see arrangement status instead of vendor rates.
    if query.get("staff_channel_only"):
        from apps.fund_requests.fundable import vendor_direct_filter

        base_lines = base_lines.exclude(vendor_direct_filter())

    # Budgets are submitted to districts, so every horizon of this ledger can
    # be narrowed to one district. Cost lines carry the school directly; an
    # unknown district id simply yields an empty (honest) ledger. The country
    # admin plan has no district, so a district submission excludes it rather
    # than inventing an allocation.
    requested_district = str(query.get("district") or "").strip()
    if requested_district:
        base_lines = base_lines.filter(
            Q(school__district_id=requested_district)
            | Q(activity__school__district_id=requested_district)
            | Q(activity__cluster__district_id=requested_district)
            | Q(activity__event_district_id=requested_district)
        )
        include_admin = False

    return {
        "scope": scope,
        "anchor": anchor,
        "fy": fy,
        "periods": periods,
        "selected_period": selected_period,
        "selected": selected,
        "is_program_lead": is_program_lead,
        "country_allowed": country_allowed,
        "admin_allowed": admin_allowed,
        "budget_scope": budget_scope,
        "owner_ids": owner_ids,
        "include_admin": include_admin,
        "requested_staff": requested_staff,
        "week_years": week_years,
        "in_year": in_year,
        "base_lines": base_lines,
        "requested_district": requested_district,
    }


def budget_workspace(principal, query: dict) -> dict:
    """Return a role-scoped budget ledger backed by authoritative cost rows.

    Canonical schedule cost lines supply every amount.  Weekly and monthly
    fund requests are snapshots of those lines, so their counts are surfaced
    for traceability but their totals are never added again. This keeps the
    page mathematically correct while still showing that scheduled work has
    reached the funding workflow.
    """
    from apps.accounts.models import User
    from apps.fund_requests.models import (
        FundRequest,
        FundRequestPeriod,
        WeeklyFundRequest,
    )
    from apps.monthly_work_plan.models import AdminBudgetLine

    scoped = scoped_budget_lines(principal, query)
    anchor = scoped["anchor"]
    fy = scoped["fy"]
    periods = scoped["periods"]
    selected_period = scoped["selected_period"]
    selected = scoped["selected"]
    is_program_lead = scoped["is_program_lead"]
    budget_scope = scoped["budget_scope"]
    owner_ids = scoped["owner_ids"]
    include_admin = scoped["include_admin"]
    week_years = scoped["week_years"]
    in_year = scoped["in_year"]
    base_lines = scoped["base_lines"]

    if query.get("plan_only"):
        include_admin = False
    admin_lines = []
    if include_admin:
        admin_lines = list(
            AdminBudgetLine.objects.filter(
                monthly_budget__fy=fy, status="active"
            ).select_related("monthly_budget")
        )

    def admin_total(period):
        # Admin plans are monthly costs. A weekly split would be invented, so
        # show them exactly in the Month, Quarter, and FY where they are planned.
        if not include_admin or period["key"] == "week":
            return 0
        return sum(
            int(line.total_cost or 0)
            for line in admin_lines
            if (planned := _month_start_for_key(line.monthly_budget.month_key))
            and period["start"] <= planned <= period["end"]
        )

    # Every horizon's total in one pass over the lines, not one SUM query each.
    # (Suffixed aliases: a bare "month" alias would shadow the month column
    # the period filters read.)
    operational_totals = base_lines.aggregate(
        **{
            f"{key}_total": Sum(
                "amount",
                filter=planned_period_q(period["start"], period["end"])
                & (Q() if key == "week" else in_year),
            )
            for key, period in periods.items()
        }
    )

    comparison = []
    for key in ("week", "month", "quarter", "fy"):
        period = periods[key]
        program_total = int(operational_totals[f"{key}_total"] or 0)
        admin_amount = admin_total(period)
        comparison.append(
            {
                **period,
                "program_total": program_total,
                "admin_total": admin_amount,
                "total": program_total + admin_amount,
                "selected": key == selected_period,
            }
        )

    selected_lines = cost_line_rows(
        planned_lines_for_period(
            base_lines if selected_period == "week" else base_lines.filter(in_year),
            selected["start"],
            selected["end"],
        ),
        _LEDGER_LINE_FIELDS,
        _LEDGER_ACTIVITY_FIELDS,
    )
    user_names = dict(
        User.objects.filter(
            id__in={
                line.responsible_user
                for line in selected_lines
                if line.responsible_user
            }
        ).values_list("id", "name")
    )
    # A supervisor needs a quick view of each person's total without having to
    # scan staff names repeated beneath every cost item.  Keep this separate
    # from the activity/item ledger so the detail table stays easy to read.
    team_summary_by_owner: dict[str, dict] = {}
    if budget_scope == "team":
        for line in selected_lines:
            owner_id = line.responsible_user or "unassigned"
            summary = team_summary_by_owner.setdefault(
                owner_id,
                {
                    "name": user_names.get(owner_id, "Unassigned work"),
                    "activity_ids": set(),
                    "total": 0,
                },
            )
            summary["activity_ids"].add(line.activity_id)
            summary["total"] += int(line.amount or 0)
    formatted_groups = budget_groups(
        selected_lines,
        user_names,
        admin_lines=admin_lines,
        selected=selected,
        include_admin=include_admin,
        selected_period=selected_period,
    )

    # A week's request is filed under the year its Monday falls in.
    weekly_requests = WeeklyFundRequest.objects.filter(
        fy__in=week_years if selected_period == "week" else {str(fy)},
        week_start_date__lte=selected["end"],
        week_end_date__gte=selected["start"],
    )
    monthly_requests = FundRequest.objects.filter(
        fy=fy, period=FundRequestPeriod.MONTHLY
    )
    if owner_ids is not None:
        weekly_requests = weekly_requests.filter(responsible_user__in=owner_ids)
        monthly_requests = monthly_requests.filter(submitted_by_user_id__in=owner_ids)
    if budget_scope == "admin":
        weekly_requests = weekly_requests.none()
        monthly_requests = monthly_requests.none()
    if selected_period in ("week", "month"):
        monthly_requests = monthly_requests.filter(period_key=f"{fy}-M{anchor.month}")

    selected_program_total = sum(
        group["total"] for group in formatted_groups if not group["is_admin"]
    )
    selected_admin_total = sum(
        group["total"] for group in formatted_groups if group["is_admin"]
    )
    selected_staff_total = sum(group["staff_total"] for group in formatted_groups)
    selected_vendor_total = sum(group["vendor_total"] for group in formatted_groups)
    team_summary = [
        {
            "name": summary["name"],
            "activity_count": len(summary["activity_ids"]),
            "total": summary["total"],
        }
        for summary in team_summary_by_owner.values()
    ]
    team_summary.sort(key=lambda item: (-item["total"], item["name"]))
    workspace_title = {
        "admin": "Admin Budget",
        "country": "General Budget",
        "team": "Team Budget",
        "my": "My Budget",
    }[budget_scope]
    source_description = {
        "admin": "Country Director administrative plan",
        "country": "Scheduled planned activities",
        "team": "Team planned activities",
        "my": "My planned activities",
    }[budget_scope]
    empty_title = (
        "No admin budget items in this period"
        if budget_scope == "admin"
        else "No costed planned activities in this period"
    )
    empty_help = (
        "Add an administrative item for the selected month."
        if budget_scope == "admin"
        else "Choose another time view or schedule an activity to create its budget automatically."
    )
    # The budget workspaces carried a box labelled "Search planned activities…"
    # that was wired to nothing, so it fell through to the platform's global
    # search and navigated the user off their budget. The rows are already
    # materialised for the selected period, so the query filters them in place.
    #
    # Item and owner are what the table prints, so they are what a typed query
    # matches. A group that keeps no rows is dropped rather than left as an
    # empty category heading, and the totals below are deliberately untouched:
    # they describe the month's budget, not the current search, and a total
    # that moved with a filter would misreport what was actually committed.
    search_q = str(query.get("q") or "").strip().casefold()
    if search_q:
        narrowed = []
        for group in formatted_groups:
            kept = [
                row
                for row in group["rows"]
                if search_q in str(row.get("item", "")).casefold()
                or search_q in str(row.get("owners", "")).casefold()
            ]
            if kept:
                narrowed.append({**group, "rows": kept})
        formatted_groups = narrowed

    return {
        "fy": fy,
        "anchor": anchor,
        "selected_period": selected_period,
        "selected": selected,
        "comparison": comparison,
        "q": query.get("q") or "",
        "groups": formatted_groups,
        "program_total": selected_program_total,
        "admin_total": selected_admin_total,
        "staff_total": selected_staff_total,
        "vendor_total": selected_vendor_total,
        "total": selected_program_total + selected_admin_total,
        "weekly_request_count": weekly_requests.count(),
        "monthly_request_count": monthly_requests.count(),
        "role": getattr(principal, "active_role", ""),
        "scope_label": {
            "admin": "Administrative",
            "country": "Country",
            "team": "Team",
            "my": "My",
        }[budget_scope],
        "budget_scope": budget_scope,
        "workspace_title": workspace_title,
        "workspace_kind": budget_scope,
        "workspace_base_url": "/budgets/monthly",
        "source_description": source_description,
        "empty_title": empty_title,
        "empty_help": empty_help,
        "is_program_lead": is_program_lead,
        "team_summary": team_summary,
        "admin_weekly_note": include_admin and selected_period == "week",
        "admin_item_count": len(admin_lines),
    }


# ── Program + admin budget aggregation (monthly / quarterly / FY) ────────────
def _admin_lines_total(fy: str, *, month_key: str | None = None) -> int:
    """Sum CD admin budget lines for a period (FY or a month_key 'YYYY-MM').

    Only status="active" lines count — matching budget_workspace() above;
    removed/superseded admin lines must not inflate the period totals."""
    from apps.monthly_work_plan.models import AdminBudgetLine

    qs = AdminBudgetLine.objects.filter(monthly_budget__fy=fy, status="active")
    if month_key:
        qs = qs.filter(monthly_budget__month_key=month_key)
    return int(qs.aggregate(total=Sum("total_cost"))["total"] or 0)


def _admin_lines_totals_by_month(fy: str) -> dict[str, int]:
    """Map of month_key -> admin lines sum for the entire FY in one query."""
    from apps.monthly_work_plan.models import AdminBudgetLine

    qs = AdminBudgetLine.objects.filter(monthly_budget__fy=fy, status="active")
    rows = qs.values("monthly_budget__month_key").annotate(total=Sum("total_cost"))
    return {r["monthly_budget__month_key"]: int(r["total"] or 0) for r in rows}


_REQUESTED_ADVANCE_STATUSES = [
    "pending_responsible_confirmation",
    "confirmed_for_advance",
    "submitted_to_accountant",
    "disbursed",
    "accountability_pl_pending",
    "accountability_pending",
    "accounted",
]
_APPROVED_ADVANCE_STATUSES = [
    "confirmed_for_advance",
    "submitted_to_accountant",
    "disbursed",
    "accountability_pl_pending",
    "accountability_pending",
    "accounted",
]
_DISBURSED_ADVANCE_STATUSES = [
    "disbursed",
    "accountability_pl_pending",
    "accountability_pending",
    "accounted",
    "reimbursement_submitted",
    "reimbursement_disbursed",
    "reimbursed",
]
_ACCOUNTED_ADVANCE_STATUSES = ["accounted", "reimbursed"]


def _rollup_base(fy: str):
    """The FY's cost lines every budget rollup reads, before its period."""
    from apps.activities.models import ActivityScheduleCostLine

    return ActivityScheduleCostLine.objects.filter(
        activity__deleted_at__isnull=True, activity__fy=fy
    ).exclude(activity__delivery_type="partner", activity__planned_date__isnull=True)


def _rollup_sums():
    """The aggregates of `get_budget_rollup`, as (fundable, money) kwargs."""
    return (
        {
            "planned": Sum("amount"),
            "requested": Sum(
                "amount",
                filter=Q(advance_requests__status__in=_REQUESTED_ADVANCE_STATUSES),
            ),
            "approved": Sum(
                "amount",
                filter=Q(advance_requests__status__in=_APPROVED_ADVANCE_STATUSES),
            ),
        },
        {
            "disbursed": Sum(
                "advance_requests__disbursed_amount",
                filter=Q(advance_requests__status__in=_DISBURSED_ADVANCE_STATUSES),
            ),
            "accounted": Sum(
                "advance_requests__accounted_amount",
                filter=Q(advance_requests__status__in=_ACCOUNTED_ADVANCE_STATUSES),
            ),
        },
    )


def _rollup_from(agg: dict, activity_count: int) -> dict:
    planned = int(agg.get("planned") or 0)
    requested = int(agg.get("requested") or 0)
    approved = int(agg.get("approved") or 0)
    disbursed = int(agg.get("disbursed") or 0)
    accounted = int(agg.get("accounted") or 0)
    cleared = accounted
    pending = planned - cleared
    variance = planned - cleared

    return {
        "planned": planned,
        "requested": requested,
        "approved": approved,
        "disbursed": disbursed,
        "accounted": accounted,
        "cleared": cleared,
        "pending": pending,
        "variance": variance,
        "activity_count": activity_count,
    }


def get_budget_rollups(fy: str, *, by: str) -> dict:
    """`get_budget_rollup` for every month (``by="month"``, keyed by month of
    FY 1..12) or every quarter (``by="quarter"``, keyed "Q1".."Q4") at once.

    The same filters, joins and sums as one `get_budget_rollup(fy, month=m)`
    or `(fy, quarter=q)` call, grouped by the column that call filters on, so
    each group is exactly that call's rows. The budget overview made seventeen
    of those calls, each scanning the year's cost lines three times: ~2.3 s of
    SQL for a Country Director at production scale (2026-09-24 A+ audit).
    Every sum is of whole amounts, so grouping cannot change a total.
    """
    from django.db.models import Count

    if by == "month":
        column = "month"
        keys = {_calendar_month_of_fy(fy, m): m for m in range(1, 13)}
    elif by == "quarter":
        column = "activity__quarter"
        keys = {q: q for q in ("Q1", "Q2", "Q3", "Q4")}
    else:  # pragma: no cover - programming error
        raise ValueError(f"unknown rollup grouping: {by}")

    base = _rollup_base(fy)
    qs = base.exclude(activity__status__in=NON_FUNDABLE_ACTIVITY_STATUSES)
    fundable_sums, money_sums = _rollup_sums()
    grouped: dict = {key: {} for key in keys}
    for row in qs.values(column).order_by().annotate(**fundable_sums):
        if row[column] in grouped:
            grouped[row[column]].update(row)
    for row in base.values(column).order_by().annotate(**money_sums):
        if row[column] in grouped:
            grouped[row[column]].update(row)
    counts = {
        row[column]: row["n"]
        for row in qs.values(column)
        .order_by()
        .annotate(n=Count("activity_id", distinct=True))
    }
    return {
        label: _rollup_from(grouped[key], int(counts.get(key) or 0))
        for key, label in keys.items()
    }


def get_budget_rollup(
    fy: str, *, quarter: str | None = None, month: int | None = None
) -> dict:
    base = _rollup_base(fy)
    if quarter:
        base = base.filter(activity__quarter=quarter)
    if month is not None:
        # `month` here is FY-relative (1=Oct...12=Sep — see monthly_budget()'s
        # callers), but ActivityScheduleCostLine.month is a calendar month
        # (set from planned_date in costing_service.apply_to_activity).
        # Activity.planned_month, which used to be filtered on here, is a
        # separate legacy field only populated when a caller happens to pass
        # plannedMonth explicitly, so it silently under-counted real activity.
        base = base.filter(month=_calendar_month_of_fy(fy, month))

    # PLANNED/requested/approved describe live, fundable work — cancelled,
    # rejected and deferred activities leave those totals.
    qs = base.exclude(activity__status__in=NON_FUNDABLE_ACTIVITY_STATUSES)

    fundable_sums, money_sums = _rollup_sums()
    agg = qs.aggregate(**fundable_sums)
    # DISBURSED/accounted describe money that actually left the account, so
    # they must NOT apply the status exclusion: cancelling an activity after
    # its advance was disbursed preserves the advance (it settles through
    # return/accountability), and the cash-out figure vanishing from the
    # rollup while the money was still in the field is exactly the
    # under-reporting the 2026-08-12 audit flagged (H-3). Amounts come from
    # the AdvanceRequest ledger, not the planned line amount — a partial
    # disbursement previously showed as fully disbursed on every surface.
    agg.update(base.aggregate(**money_sums))
    return _rollup_from(agg, qs.values("activity_id").distinct().count())


def monthly_budget(query: dict) -> dict:
    """Monthly budget = program activity budget lines for the month + CD admin
    items for that month. The auto-generated program portion + the CD-added
    administrative portion."""
    fy = query.get("fy") or get_operational_fy()
    month = int(query.get("month") or 1)
    return _monthly_budget_from(fy, month, get_budget_rollup(fy, month=month))


def monthly_budgets(fy: str) -> list[dict]:
    """`monthly_budget` for months 1..12 of the FY, from one grouped rollup."""
    rollups = get_budget_rollups(fy, by="month")
    admin_totals = _admin_lines_totals_by_month(fy)
    return [
        _monthly_budget_from(
            fy,
            month,
            rollups[month],
            admin_total=admin_totals.get(_month_key(fy, month), 0),
        )
        for month in range(1, 13)
    ]


def _monthly_budget_from(
    fy: str, month: int, rollup: dict, *, admin_total: int | None = None
) -> dict:
    month_key = _month_key(fy, month)
    if admin_total is None:
        admin_total = _admin_lines_total(fy, month_key=month_key)
    return {
        "fy": fy,
        "month": month,
        "monthKey": month_key,
        "programTotal": rollup["planned"],
        "adminTotal": admin_total,
        "total": rollup["planned"] + admin_total,
        "activityCount": rollup["activity_count"],
        "plannedBudget": rollup["planned"],
        "requestedBudget": rollup["requested"],
        "approvedBudget": rollup["approved"],
        "disbursedAmount": rollup["disbursed"],
        "accountedAmount": rollup["accounted"],
        "clearedAmount": rollup["cleared"],
        "pendingAmount": rollup["pending"],
        "variance": rollup["variance"],
    }


def quarterly_budget(query: dict) -> dict:
    """Quarterly budget = program lines + admin items for the quarter."""
    fy = query.get("fy") or get_operational_fy()
    quarter = query.get("quarter") or "Q1"
    # Admin items are monthly; approximate the quarter as the union of its months.
    quarter_months = _quarter_months(quarter)
    admin_totals = _admin_lines_totals_by_month(fy)
    admin_total = sum(admin_totals.get(_month_key(fy, m), 0) for m in quarter_months)
    rollup = get_budget_rollup(fy, quarter=quarter)
    return {
        "fy": fy,
        "quarter": quarter,
        "programTotal": rollup["planned"],
        "adminTotal": admin_total,
        "total": rollup["planned"] + admin_total,
        "activityCount": rollup["activity_count"],
        "plannedBudget": rollup["planned"],
        "requestedBudget": rollup["requested"],
        "approvedBudget": rollup["approved"],
        "disbursedAmount": rollup["disbursed"],
        "accountedAmount": rollup["accounted"],
        "clearedAmount": rollup["cleared"],
        "pendingAmount": rollup["pending"],
        "variance": rollup["variance"],
    }


def fy_budget(query: dict) -> dict:
    """FY budget (RVP summary) = all program lines + all admin items in the FY,
    with by-quarter and by-activity-type breakdowns."""
    from apps.activities.models import ActivityScheduleCostLine

    fy = query.get("fy") or get_operational_fy()
    admin_total = _admin_lines_total(fy)
    rollup = get_budget_rollup(fy)

    by_quarter = {
        q: q_rollup["planned"]
        for q, q_rollup in get_budget_rollups(fy, by="quarter").items()
    }

    by_activity_type = {}
    type_qs = (
        ActivityScheduleCostLine.objects.filter(
            activity__deleted_at__isnull=True, activity__fy=fy
        )
        .values("activity__activity_type")
        .annotate(total=Sum("amount"))
    )
    for row in type_qs:
        by_activity_type[row["activity__activity_type"]] = int(row["total"])

    return {
        "fy": fy,
        "programTotal": rollup["planned"],
        "adminTotal": admin_total,
        "total": rollup["planned"] + admin_total,
        "activityCount": rollup["activity_count"],
        "byQuarter": by_quarter,
        "byActivityType": by_activity_type,
        "plannedBudget": rollup["planned"],
        "requestedBudget": rollup["requested"],
        "approvedBudget": rollup["approved"],
        "disbursedAmount": rollup["disbursed"],
        "accountedAmount": rollup["accounted"],
        "clearedAmount": rollup["cleared"],
        "pendingAmount": rollup["pending"],
        "variance": rollup["variance"],
    }


# month_of_fy (1=Oct) → calendar month; quarter → its months-of-fy.
_FY_START_MONTH = 10  # October


def _month_key(fy: str, month_of_fy: int) -> str:
    """month_of_fy (1=Oct) → 'YYYY-MM' calendar key."""
    fy_int = int(fy)
    cal_month = _FY_START_MONTH + (month_of_fy - 1)
    cal_year = fy_int - 1
    while cal_month > 12:
        cal_month -= 12
        cal_year += 1
    return f"{cal_year:04d}-{cal_month:02d}"


def _calendar_month_of_fy(fy: str, month_of_fy: int) -> int:
    """month_of_fy (1=Oct...12=Sep) -> the calendar month number (1=Jan...12=Dec)
    that ActivityScheduleCostLine.month/Activity.month actually store."""
    return int(_month_key(fy, month_of_fy).split("-")[1])


def _quarter_months(quarter: str) -> list[int]:
    """Quarter → the 3 months-of-fy it spans (1-based, Oct=1)."""
    return {"Q1": [1, 2, 3], "Q2": [4, 5, 6], "Q3": [7, 8, 9], "Q4": [10, 11, 12]}[
        quarter
    ]


def _snapshot_lines(a) -> list[dict]:
    return [
        {
            "label": line.label,
            "costSettingKey": line.cost_setting_key,
            "unitCost": line.unit_cost,
            "quantity": line.quantity,
            "amount": line.amount,
            "costSettingVersion": line.cost_setting_version,
        }
        for line in a.schedule_cost_lines.all()
    ]


__all__ = [
    "list_cost_settings",
    "upsert_cost_setting",
    "cost_setting_history",
    "cost_preview",
    "from_schedule",
    "weekly",
    "board",
    "budget_workspace",
]


# ── The Budget export ────────────────────────────────────────────────────────
#: The cost line fields the export reads, and the activity fields beside them.
_EXPORT_LINE_FIELDS = (
    "activity_id",
    "responsible_user",
    "amount",
    "label",
    "cost_setting_key",
    "line_item_type",
    "quantity",
    "unit_cost",
    "planned_date",
    "partner_id",
    "fiscal_year",
)
_EXPORT_ACTIVITY_FIELDS = (
    "id",
    "activity_type",
    "status",
    "planned_date",
    "delivery_type",
    "programme_delivery_mode",
    "fy",
    "activity_purpose_text",
    "school__school_id",
    "school__name",
    "school__district__name",
    "cluster__name",
    "cluster__district__name",
    "event_district__name",
    "assigned_partner_id",
    # What budget_groups reads, so the export's first sheet is the page's
    # own ledger rather than a second grouping of the same lines.
    "programme_activity_type",
    "teachers_attended",
    "leaders_attended",
    "other_participants",
    "expected_participants",
    "daily_visit_batch_id",
)

ACTIVITY_SHEET_HEADERS = (
    "Activity ID",
    "Financial Year",
    "Planned Date",
    "Activity Type",
    "Delivery",
    "Purpose",
    "School ID",
    "School",
    "District",
    "Cluster",
    "Responsible",
    "Partner",
    "Activity Status",
    "Budget (UGX)",
)
LINE_SHEET_HEADERS = (
    "Activity ID",
    "Planned Date",
    "Activity Type",
    "School ID",
    "School",
    "District",
    "Cost Item",
    "Cost Key",
    "Quantity",
    "Unit Cost (UGX)",
    "Amount (UGX)",
    "Responsible",
)
SUMMARY_SHEET_HEADERS = ("Activity Type", "Activities", "Budget (UGX)")
MONEY = "#,##0"
#: The Budget page prints every amount as "UGX 6,061,000"; the sheet shows
#: the same and keeps the cell a number.
UGX_MONEY = '"UGX" #,##0'
COST_PLAN_SHEET_TITLE = "Activity cost plan"
COST_PLAN_CAPTION = (
    "Costs come directly from scheduled planned activities and are grouped by "
    "activity and item. Training and meeting tables show sessions and "
    "participants."
)
#: The ledger's last three columns on every table of the page.
COST_PLAN_MONEY_HEADERS = ("Rate / Unit", "Staff cost", "Activity")


def cost_plan_column_headers(table_kind: str) -> list[str]:
    """The six column headings of one activity type's table, word for word
    as partials/budgets/budget_group_tables.html prints them."""
    if table_kind == "meeting":
        counts = ("Meetings", "Participants")
    elif table_kind == "training":
        counts = ("Training sessions", "Participants")
    elif table_kind == "admin":
        counts = ("Quantity", "—")
    else:
        counts = ("No. of Days", "No. of Persons")
    return ["Item", *counts, *COST_PLAN_MONEY_HEADERS]


def cost_plan_sheet(groups: list[dict], *, period_label: str = "") -> dict:
    """The Budget page's "Activity cost plan" as one sheet, laid out as the
    page lays it out (owner, 2026-10-12: "make sure the budget is exported
    exactly in the budget format"): the title and Grand total, then for each
    activity type a band with its name and number of activities, that table's
    column headings, an item a row, and its subtotal; a Grand total closes
    the sheet. ``groups`` is `budget_groups`' own return, so a cell here is
    the cell the page prints.
    """
    total = sum(group["total"] for group in groups)
    staff_total = sum(group["staff_total"] for group in groups)
    rows: list[list] = [
        [COST_PLAN_SHEET_TITLE, None, None, None, "Grand total", total],
        [COST_PLAN_CAPTION],
        [period_label],
        [],
    ]
    row_styles = {1: "title", 2: "caption", 3: "caption"}
    for group in groups:
        count = group["activity_count"]
        rows.append(
            [f"{group['label']} · {count} activit{'y' if count == 1 else 'ies'}"]
        )
        row_styles[len(rows)] = "band"
        rows.append(cost_plan_column_headers(group["table_kind"]))
        row_styles[len(rows)] = "columns"
        sessions = group["table_kind"] in ("meeting", "training")
        for row in group["rows"]:
            rows.append(
                [
                    row["item"],
                    row["activity_count"] if sessions else row["days"],
                    row["people"],
                    row["rate"],
                    "—"
                    if row["vendor_total"] and not row["staff_total"]
                    else row["staff_total"],
                    row["total"],
                ]
            )
        rows.append(
            [
                f"{group['label']} subtotal",
                None,
                None,
                None,
                group["staff_total"],
                group["total"],
            ]
        )
        row_styles[len(rows)] = "subtotal"
    if not groups:
        rows.append(["No costed activities in this period."])
        row_styles[len(rows)] = "caption"
    rows.append(["Grand total", None, None, None, staff_total, total])
    row_styles[len(rows)] = "total"
    return {
        "title": COST_PLAN_SHEET_TITLE,
        "headers": [],
        "rows": rows,
        "row_styles": row_styles,
        "widths": [44, 18, 18, 18, 20, 20],
        "number_formats": {4: UGX_MONEY, 5: UGX_MONEY, 6: UGX_MONEY},
        "align": {2: "center", 3: "center", 4: "right", 5: "right", 6: "right"},
        "filter": False,
        "freeze": None,
    }


def budget_export_sheets(
    principal, query: dict, *, start: date, end: date, kind: str = "all", status=""
) -> list[dict]:
    """The planned activities of [start, end] and their budget, as the sheets
    of one workbook: the Budget page's Activity cost plan first, in the
    page's own layout (`cost_plan_sheet`), then the detail behind it — an
    activity a row with its budget, every cost line, and the total by
    activity type.

    Every figure is the sum of the activity's own cost lines — the lines the
    Budget page sums and the fund request snapshots — read through
    ``scoped_budget_lines``, so the export cannot name an activity the page
    would not, nor a shilling the plan does not hold. An in-school training
    costs nothing of its own (its visit carries the day) and an online group
    training has no lines, so neither inflates a total. ``kind`` is one of
    ``apps.core.export_kinds``; ``status`` keeps completed work, or work not
    yet completed, or everything.
    """
    from apps.accounts.models import User

    lines = export_lines(
        principal, query, start=start, end=end, kind=kind, status=status
    )
    return _budget_export_book(
        lines, start=start, end=end, kind=kind, status=status, User=User
    )


def export_lines(
    principal, query: dict, *, start: date, end: date, kind: str = "all", status=""
) -> list:
    """The cost lines a Budget export holds: the planned activities of
    [start, end] the page's scope reads, of the drawer's kind and Plan
    Status. The workbook is laid out from them, and one of the five lists of
    schools (owner, 2026-10-26) lists their activities as My Plan does."""
    from apps.core import export_kinds

    years = sorted({str(get_operational_fy(start)), str(get_operational_fy(end))})
    scoped = scoped_budget_lines(
        principal, {**query, "fy": query.get("fy") or years[0]}, fiscal_years=years
    )
    lines = cost_line_rows(
        planned_lines_for_period(scoped["base_lines"], start, end).order_by(
            "planned_date", "activity_id", "id"
        ),
        _EXPORT_LINE_FIELDS,
        _EXPORT_ACTIVITY_FIELDS,
    )

    def wanted(line) -> bool:
        activity = line.activity
        if not export_kinds.keeps(
            kind,
            activity.activity_type,
            online=(activity.programme_delivery_mode or "") == "online",
        ):
            return False
        # The drawer's status: completed work, everything, or (any other
        # choice) the work not yet completed.
        return status in ("", "all") or export_kinds.keeps_status(
            status, activity.status
        )

    return [line for line in lines if wanted(line)]


def _budget_export_book(
    lines, *, start: date, end: date, kind: str, status: str, User
) -> list:
    """The Budget workbook laid out from ``export_lines``."""
    from apps.core import export_kinds

    names = dict(
        User.objects.filter(
            id__in={line.responsible_user for line in lines if line.responsible_user}
        ).values_list("id", "name")
    )
    from apps.partners.models import Partner

    partners = dict(
        Partner.objects.filter(
            id__in={
                line.activity.assigned_partner_id
                for line in lines
                if line.activity.assigned_partner_id
            }
        ).values_list("id", "name")
    )

    def district_of(activity) -> str:
        return (
            activity.school__district__name
            or activity.cluster__district__name
            or activity.event_district__name
            or ""
        )

    def delivery_of(activity) -> str:
        words = []
        if activity.delivery_type == "partner":
            words.append("Partner")
        if (activity.programme_delivery_mode or "") == "online":
            words.append("Online")
        return " ".join(words) or "Staff"

    activities: dict[str, dict] = {}
    line_rows = []
    for line in lines:
        activity = line.activity
        day = line.planned_date or activity.planned_date
        kind_label = _activity_choice_label("activity_type", activity.activity_type)
        row = activities.get(activity.id)
        if row is None:
            row = activities[activity.id] = {
                "id": activity.id,
                "fy": activity.fy or line.fiscal_year or "",
                "date": day,
                "kind": kind_label,
                "delivery": delivery_of(activity),
                "purpose": activity.activity_purpose_text or "",
                "school_id": activity.school__school_id or "",
                "school": activity.school__name or "",
                "district": district_of(activity),
                "cluster": activity.cluster__name or "",
                "responsible": names.get(line.responsible_user or "", ""),
                "partner": partners.get(activity.assigned_partner_id or "", ""),
                "status": _activity_choice_label("status", activity.status),
                "budget": 0,
            }
        row["budget"] += int(line.amount or 0)
        line_rows.append(
            [
                activity.id,
                day,
                kind_label,
                activity.school__school_id or "",
                activity.school__name or "",
                district_of(activity),
                line.label or line.line_item_type or "",
                line.cost_setting_key or "",
                line.quantity,
                line.unit_cost,
                int(line.amount or 0),
                names.get(line.responsible_user or "", ""),
            ]
        )

    by_kind: dict[str, list] = {}
    for row in activities.values():
        by_kind.setdefault(row["kind"], [0, 0])
        by_kind[row["kind"]][0] += 1
        by_kind[row["kind"]][1] += row["budget"]
    summary = [[k, n, total] for k, (n, total) in sorted(by_kind.items())]
    summary.append(
        ["Total", len(activities), sum(r["budget"] for r in activities.values())]
    )

    period_label = f"Period: {start:%-d %b %Y} – {end:%-d %b %Y}"
    if kind != export_kinds.ALL:
        period_label += f" · {dict(export_kinds.KIND_CHOICES).get(kind, kind)}"
    if status and status != "all":
        period_label += f" · {export_kinds.STATUS_LABELS.get(status, status)}"
    return [
        cost_plan_sheet(budget_groups(lines, names), period_label=period_label),
        {
            "title": "Planned Activities",
            "headers": list(ACTIVITY_SHEET_HEADERS),
            "rows": [
                [
                    r["id"],
                    r["fy"],
                    r["date"],
                    r["kind"],
                    r["delivery"],
                    r["purpose"],
                    r["school_id"],
                    r["school"],
                    r["district"],
                    r["cluster"],
                    r["responsible"],
                    r["partner"],
                    r["status"],
                    r["budget"],
                ]
                for r in activities.values()
            ],
            "number_formats": {3: "d mmm yyyy", 14: MONEY},
        },
        {
            "title": "Cost Lines",
            "headers": list(LINE_SHEET_HEADERS),
            "rows": line_rows,
            "number_formats": {2: "d mmm yyyy", 10: MONEY, 11: MONEY},
        },
        {
            "title": "Summary",
            "headers": list(SUMMARY_SHEET_HEADERS),
            "rows": summary,
            "number_formats": {3: MONEY},
        },
    ]
