"""Country Director Analytics — the CD's national leadership-intelligence cockpit.

Country-wide oversight across every PL, CCEO, district, region, partner, cluster
and school. The CD SEES everything but ACTS only through oversight workflows
(review / recommend / assign-follow-up-to-PL / escalate / approve-return
finance) — never field execution (no scheduling, no evidence, no SF-ID entry).

All datasets are real backend queries. SSA impact is measured by verified ANNUAL
cycles (latest confirmed FY vs the previous confirmed FY) — never fake monthly
SSA movement; monthly filters only narrow operational data (activities, budgets,
evidence, finance). Reuses the shared SSA/status/type vocabulary and helpers from
apps.analytics.pl_analytics_service so counts never diverge across the app.
"""

from __future__ import annotations

import json

from apps.core.request_cache import scoped

from apps.core.metrics import render_precomputed_metric_for_source


from dataclasses import dataclass, field
from datetime import date

from django.db.models import Avg, Count, Q, Sum

from apps.accounts.models import (
    StaffProfile,
    StaffSchoolAssignment,
    StaffSupervisorAssignment,
    User,
)
from apps.activities.models import Activity
from apps.core.activity_types import NOT_IN_PLAN_ACTIVITY_STATUSES
from apps.core.fy import get_month_date_range, get_operational_fy
from apps.schools.models import School
from apps.ssa.models import SsaRecord, SsaScore

from apps.analytics.pl_analytics_service import (
    CLUSTER_MEETING_TYPES,
    COMPLETED_STATUSES,
    MONTHS_SHORT,
    PLANNED_STATUSES,
    SSA_INTERVENTIONS,
    TRAINING_TYPES,
    VERIFIED_STATUSES,
    VISIT_TYPES,
    _INTERVENTION_LABELS,
    _pct,
    _ssa_bar_pct,
    _ssa_score,
    ssa_band,
)
from apps.schools.lifecycle_service import active_schools

PARTNER_DELIVERY = "partner"


# ── Country scope ─────────────────────────────────────────────────────────────
@dataclass
class CDScope:
    fy: str
    quarter: str | None = None
    month: int | None = None
    filters: dict = field(default_factory=dict)
    # The country this scope is bounded to; "" is the whole deployment.
    country: str = ""
    # Set once per page by pl_oversight: True when no approved allocation
    # exists for this roster, so the per-lead contract lookups — each its own
    # queries, so a cost that grew with the number of Program Leads — are
    # skipped and the agreements pool as they did before allocations existed.
    contract_empty: bool | None = None

    @property
    def target_period(self):
        """What `_weighted_achievement` should measure over.

        A selected month narrows target performance to that one FY month;
        otherwise the quarter (or the whole FY) does. Every consumer of the
        achievement math passes this rather than `quarter`, so the KPI strip
        and the PL/CCEO tables beneath it always measure the same period —
        the headline used to stay FY-cumulative while every other tile moved
        with the month selector.
        """
        if self.month:
            # The selector sends a calendar month; `reporting_period` and the
            # target ledger count months of the financial year (1 = October).
            # Passing 11 through unconverted measured August for a November
            # selection (regression in a8474571).
            from datetime import date

            from apps.core.fy import get_fy_date_range
            from apps.targets.fy_calendar import FinancialYearCalendarService as TCal

            start = get_fy_date_range(self.fy)[0].date()
            year = start.year if int(self.month) >= start.month else start.year + 1
            return [TCal.month_of_fy_for(date(year, int(self.month), 1), self.fy)]
        return self.quarter

    school_ids: list = field(default_factory=list)  # all in-scope schools
    # What goes into `school_id__in=` filters. Same membership as school_ids,
    # but unevaluated: at 17,000 schools binding the materialised id list costs
    # ~80-160ms per query, the semi-join under 10ms. Python-side code (len, set
    # membership) must keep using school_ids. Defaults to the literal list, so a
    # CDScope built by hand behaves exactly as it did before this existed.
    school_ref: object = None
    cceo_user_ids: list = field(default_factory=list)  # scoped CCEO User ids
    cceo_staff_ids: list = field(default_factory=list)
    responsible_ids: set = field(default_factory=set)
    # Populated once per dashboard load (see get_dashboard/_prime_target_series)
    # so every PL/CCEO-level target-achievement read in this request pools
    # from the SAME pre-fetched per-user series instead of re-running
    # TargetAchievementService.rebuild() + the monthly_targets/achievements
    # query pair once per PL row AND again once per CCEO row.
    areas: list = field(default_factory=list)
    per_user_series: dict = field(default_factory=dict)
    # {Programme Lead user id: supervised-CCEO rows}, primed by the same call.
    # Four surfaces walk the whole Programme Lead list and ask _pl_cceos for
    # each one; resolving them together makes that a fixed number of queries
    # rather than three per Programme Lead. Keyed off this scope object, so
    # the school-set intersection can never be served from another scope.
    pl_cceos: dict = field(default_factory=dict)

    def __post_init__(self):
        if self.school_ref is None:
            self.school_ref = self.school_ids


def _initials(name):
    return "".join(p[0].upper() for p in (name or "").split() if p)[:2] or "—"


#: The advance statuses each Finance Health figure counts.
FINANCE_PENDING_STATUSES = (
    "pending_responsible_confirmation",
    "submitted",
    "submitted_to_pl",
    "submitted_to_cd",
)
FINANCE_CONFIRMED_STATUSES = ("confirmed_for_advance", "submitted_to_accountant")
#: Money that left the bank stays paid out while the Programme Lead and the
#: Accountant look at its accounts.
FINANCE_DISBURSED_STATUSES = (
    "disbursed",
    "accountability_pl_pending",
    "accountability_pending",
    "accounted",
)
FINANCE_ACCOUNTED_STATUSES = ("accounted",)


def country_for(user) -> str:
    """The country a principal's oversight is bounded to ("" = deployment)."""
    if user is None or not getattr(user, "active_role", None):
        return ""
    try:
        from apps.core.scoping import resolve_user_scope

        return resolve_user_scope(user).country
    except Exception:  # noqa: BLE001 - a bare principal in a unit test
        return ""


def resolve_cd_scope(fy, quarter=None, month=None, filters=None, country="") -> CDScope:
    """Country-wide scope, narrowed by the CD filters (pl / cceo / district /
    cluster / school_type). ``country`` bounds it to one country's regions
    and staff; empty keeps the whole deployment."""
    filters = filters or {}
    # The country's operating schools: a closed school is on the Closed
    # Schools page and in no current total.
    schools = active_schools()
    if country:
        schools = schools.filter(region__country=country)

    # PL filter → that PL's supervised CCEOs' schools.
    pl_filter = (filters.get("pl") or "").strip()
    cceo_filter = (filters.get("cceo") or "").strip()
    staff_ids = None
    if pl_filter:
        pl_sp = StaffProfile.objects.filter(user_id=pl_filter).first()
        sub = (
            StaffSupervisorAssignment.objects.filter(supervisor=pl_sp) if pl_sp else []
        )
        staff_ids = [a.supervisee_id for a in sub]
    if cceo_filter:
        sp = StaffProfile.objects.filter(user_id=cceo_filter).first()
        staff_ids = [sp.id] if sp else []
    if staff_ids is not None:
        assigned = list(
            StaffSchoolAssignment.objects.filter(staff_id__in=staff_ids).values_list(
                "school_id", flat=True
            )
        )
        schools = schools.filter(id__in=assigned)

    district = (filters.get("district") or "").strip()
    cluster = (filters.get("cluster") or "").strip()
    region = (filters.get("region") or "").strip()
    if region:
        schools = schools.filter(region_id=region)
    if district:
        schools = schools.filter(district_id=district)
    if cluster:
        schools = schools.filter(cluster_id=cluster)

    school_ids = list(schools.values_list("id", flat=True))

    # CCEO id sets (country-wide unless pl/cceo filtered).
    cceo_qs = User.objects.filter(roles__contains=["CCEO"], deleted_at__isnull=True)
    if country:
        cceo_qs = cceo_qs.filter(staff_profile__country=country)
    cceo_users = list(cceo_qs.values_list("id", flat=True))
    cceo_sps = list(
        StaffProfile.objects.filter(user__in=cceo_users).values_list("id", flat=True)
    )
    if staff_ids is None and (region or district or cluster):
        # A geography filter must narrow the people too. Every activity
        # reader admits work by school OR by responsible staff, so leaving
        # the staff set country-wide let a district filter match the whole
        # country's activities through the second half of that OR.
        staff_ids = list(
            StaffSchoolAssignment.objects.filter(school_id__in=school_ids)
            .values_list("staff_id", flat=True)
            .distinct()
        )
    if staff_ids is not None:
        # Narrow the CCEO set to the filtered staff.
        cceo_sps = [s for s in cceo_sps if s in set(staff_ids)]
        keep = set(
            StaffProfile.objects.filter(id__in=cceo_sps).values_list(
                "user_id", flat=True
            )
        )
        cceo_users = [u for u in cceo_users if u in keep]

    responsible = set(cceo_users) | set(cceo_sps)
    return CDScope(
        fy=fy,
        quarter=quarter or None,
        month=month or None,
        filters=filters,
        country=country or "",
        school_ids=school_ids,
        # The same queryset that produced school_ids, left unevaluated.
        school_ref=schools.values("id"),
        cceo_user_ids=cceo_users,
        cceo_staff_ids=cceo_sps,
        responsible_ids=responsible,
    )


def _country_activities(cd: CDScope):
    # Called-off work is not planned work (NOT_IN_PLAN_ACTIVITY_STATUSES).
    qs = Activity.objects.filter(fy=cd.fy, deleted_at__isnull=True).exclude(
        status__in=NOT_IN_PLAN_ACTIVITY_STATUSES
    )
    if cd.country:
        qs = qs.filter(
            Q(school__region__country=cd.country)
            | Q(cluster__district__region__country=cd.country)
            | (
                Q(school__isnull=True, cluster__isnull=True)
                & Q(
                    responsible_staff_id__in=StaffProfile.objects.filter(
                        country=cd.country
                    ).values("id")
                )
            )
        )
    # School-scope when a school-narrowing filter is active; else all activities.
    if (
        cd.filters.get("pl")
        or cd.filters.get("cceo")
        or cd.filters.get("region")
        or cd.filters.get("district")
        or cd.filters.get("cluster")
    ):
        qs = qs.filter(
            Q(school_id__in=cd.school_ref)
            | Q(responsible_staff_id__in=cd.responsible_ids)
        )
    if cd.quarter and not cd.month:
        qs = qs.filter(quarter=cd.quarter)
    if cd.month:
        start, end = get_month_date_range(cd.fy, cd.month)
        qs = qs.filter(planned_date__gte=start.date(), planned_date__lt=end.date())
    atype = (cd.filters.get("activity_type") or "").strip()
    if atype:
        qs = qs.filter(activity_type=atype)
    partner = (cd.filters.get("partner") or "").strip()
    if partner:
        qs = qs.filter(assigned_partner_id=partner)
    return qs


# ── SSA annual-cycle helpers (country-wide) ──────────────────────────────────
def _cycle_fys(school_ids, fy, school_ref=None):
    """Latest + previous confirmed SSA FY for a school set. Memoized per
    request — the CD dashboard asks four times for the same country-wide set,
    and each call drags the whole id list into a DISTINCT query (~350ms at
    15,000 schools).

    `school_ids` identifies the set (it is the cache key); `school_ref` is what
    the query filters on. They describe the same schools, but the ref may be an
    unevaluated subquery, which a dict key cannot be."""
    from apps.core.request_cache import memoize

    ids = school_ids if isinstance(school_ids, (list, set, frozenset)) else None
    ref = school_ids if school_ref is None else school_ref
    if ids is None:
        return _cycle_fys_uncached(ref, fy)
    return memoize(
        ("cd_cycle_fys", len(ids), hash(frozenset(ids)), fy),
        lambda: _cycle_fys_uncached(ref, fy),
    )


def _cycle_fys_uncached(school_ids, fy):
    fys = sorted(
        SsaRecord.objects.filter(
            school_id__in=school_ids, verification_status="confirmed", fy__lte=fy
        )
        .order_by("fy")
        .values_list("fy", flat=True)
        .distinct(),
        reverse=True,
    )
    return (fys[0] if fys else None), (fys[1] if len(fys) > 1 else None)


def _prime_pl_cceos(cd: CDScope) -> None:
    """Populate cd.pl_cceos for every Programme Lead in one go.

    `_pl_cceos` was memoised per Programme Lead, which removed the repeat for
    one PL but left the cost growing with the number of them: four Country
    Director surfaces walk the full list, so each additional Programme Lead
    added three more queries to every one of those pages. Resolving the whole
    list here is a fixed number of queries regardless of how many there are.

    On the scope object rather than the request memo deliberately: the answer
    depends on cd.school_ids, so keying it off the scope makes serving one
    scope's answer under another impossible, and it works identically in a
    management command, where there is no request cache at all."""
    pls = CDAnalyticsService._pls()
    cd.pl_cceos = CDAnalyticsService._pl_cceos_batch(pls, cd) if pls else {}


def _prime_target_series(cd: CDScope) -> None:
    """Populate the per-request derived data every CD surface shares.

    cd.areas/cd.per_user_series: fetches every in-scope CCEO's monthly
    target/achieved series exactly once each (the ledger is kept current by
    apps.targets.ledger_sync; apps.targets.my_targets.per_user_monthly_series).
    Every _weighted_achievement() call in this same request then pools from this
    cached data (apps.targets.my_targets.pool_series — pure Python, no DB)
    instead of re-rebuilding + re-fetching per PL row AND again per CCEO row,
    which is what made target_by_pl_cceo/pl_oversight/kpis each independently
    re-derive the same people's numbers.

    cd.pl_cceos: see _prime_pl_cceos. Primed here rather than at each of the
    six call sites, because every caller that needs one needs the other, and
    a site that forgot would silently reintroduce the growth."""
    from apps.targets.my_targets import agreed_target_areas, per_user_monthly_series

    _prime_pl_cceos(cd)
    if not cd.cceo_user_ids:
        cd.areas = []
        cd.per_user_series = {}
        return
    roster = list(User.objects.filter(id__in=cd.cceo_user_ids))
    # CONFLICT-001, decided: the Country Director weights against the areas
    # their people have AGREED, not the whole TargetArea catalogue. The
    # catalogue fallback counted a CCEO's work against targets nobody had
    # assigned, so a team with no signed agreements read 200% here while its
    # own Programme Lead honestly read "Not Assigned". The CD still oversees
    # everyone -- breadth of scope is the roster above, not the denominator.
    cd.areas = agreed_target_areas(roster, cd.fy)
    cd.per_user_series = per_user_monthly_series(roster, cd.fy, areas=cd.areas)


class CDAnalyticsService:
    """Country Director analytics facade. Every method takes (user, fy, quarter,
    month, filters). CD role is enforced at the view layer."""

    @staticmethod
    @scoped()
    def get_dashboard(
        user,
        fy=None,
        quarter=None,
        month=None,
        filters=None,
        *,
        include_regional_map=False,
    ) -> dict:
        fy = fy or get_operational_fy()
        filters = dict(filters or {})
        quarter = (quarter or filters.get("quarter") or "").strip() or None
        month = month or (
            int(filters["month"])
            if (filters.get("month") or "").strip().isdigit()
            else None
        )
        cd = resolve_cd_scope(fy, quarter, month, filters, country=country_for(user))
        acts = _country_activities(cd)
        map_context = {}
        if include_regional_map:
            from apps.analytics.country_map_context import country_map_context

            map_context = country_map_context(fy)
        _prime_target_series(cd)

        # Computed once, reused below AND passed into recommended_actions —
        # it used to fully re-run both of these expensive scans a second
        # time just to derive two counts from them.
        partner_performance = CDAnalyticsService.partner_performance(cd, acts)
        pl_oversight = CDAnalyticsService.pl_oversight(cd, acts)

        return {
            "fy": fy,
            "quarter": quarter,
            "month": month,
            "filters": filters,
            "kpi_strip_items": CDAnalyticsService.kpis(cd, acts),
            "performance_vs_target": CDAnalyticsService.performance_vs_target(cd),
            "ssa_interventions": CDAnalyticsService.ssa_interventions(cd),
            "target_by_pl": CDAnalyticsService.target_by_pl_cceo(cd, acts),
            "district_heatmap": CDAnalyticsService.district_heatmap(cd),
            "partner_performance": partner_performance,
            "cluster_performance": CDAnalyticsService.cluster_performance(cd, acts),
            "recommended_actions": CDAnalyticsService.recommended_actions(
                cd,
                acts,
                partner_rows=partner_performance["rows"],
                pl_rows=pl_oversight["rows"],
            ),
            "pl_oversight": pl_oversight,
            "cceo_snapshot": CDAnalyticsService.cceo_snapshot(cd, acts),
            # Country-wide weighted ranking. cceo_snapshot ranks by overdue
            # count and caps at 12, so the CD's strongest and weakest field
            # officers by actual validated achievement were not visible on any
            # single surface.
            "cceo_leaderboard": CDAnalyticsService.cceo_leaderboard(cd),
            "impact_summary": CDAnalyticsService.impact_summary(cd, acts),
            "regional_summary": CDAnalyticsService.regional_summary(cd),
            **map_context,
            "budget_finance": CDAnalyticsService.budget_finance_health(cd),
            "operational_risk": CDAnalyticsService.operational_risk(cd, acts),
            "filter_options": CDAnalyticsService.filter_options(cd),
            "scope_meta": {
                "pl_count": len(CDAnalyticsService._pls()),
                "cceo_count": len(cd.cceo_user_ids),
                "school_count": len(cd.school_ids),
            },
        }

    # ── PL / CCEO helpers ────────────────────────────────────────────────────
    @staticmethod
    def _pls():
        from apps.core.request_cache import memoize

        # Memoised per request: eight KPI tiles each asked for the roster
        # (2026-09-06).
        return list(
            memoize(
                "cd_analytics:_pls",
                lambda: list(
                    User.objects.filter(
                        roles__contains=["Program Lead"], deleted_at__isnull=True
                    ).order_by("name")
                ),
            )
        )

    @staticmethod
    def _pl_cceos(pl_user, cd=None):
        """Supervised CCEOs of a PL → list of {staff_id, user_id, name, school_ids}.

        School ids are intersected with the active, in-scope school set (`cd`) so
        stale/deleted/duplicate assignment rows never inflate counts.

        Memoised per request. Three separate surfaces on the Country Director
        dashboard walk the same list of Programme Leads and ask this for each of
        them, so the answer for one PL was being recomputed several times inside
        a single page — a StaffProfile lookup plus the assignment reads behind
        it, every time. Measured at 62 StaffProfile queries on one render.

        Safe to memoise because supervision cannot change while a request is
        being handled, and apps.core.request_cache is scoped to exactly that:
        outside a request it falls through to the live query, so management
        commands and jobs behave as if the cache were not there.
        """
        from apps.core.request_cache import memoize

        # The memo is keyed per PL, so a country with more Programme Leads
        # simply missed more often — the cache hid the repetition on one PL
        # without ever removing it. `_prime_pl_cceos` resolves the whole list
        # onto the scope in a fixed number of queries; consult that first.
        uid = getattr(pl_user, "id", None)
        if cd is not None and uid in cd.pl_cceos:
            return cd.pl_cceos[uid]
        # Inside a request, resolve EVERY lead on the first singular call and
        # serve the rest from the per-lead memo: the KPI strip asked for four
        # leads one at a time before anything had primed them (2026-09-06).
        from apps.core.request_cache import store

        if store() is not None and uid is not None:
            batch = CDAnalyticsService._pl_cceos_batch(CDAnalyticsService._pls(), cd)
            if uid in batch:
                return batch[uid]

        # cd participates in the key: the same PL yields a different school set
        # under a different scope, and returning one for the other would be a
        # scope leak rather than a slow page.
        key = (
            "cd_analytics:_pl_cceos",
            uid,
            tuple(sorted(cd.school_ids)) if cd is not None else None,
        )
        return memoize(key, lambda: CDAnalyticsService._pl_cceos_uncached(pl_user, cd))

    @staticmethod
    def _pl_cceos_uncached(pl_user, cd=None):
        uid = getattr(pl_user, "id", pl_user)
        return CDAnalyticsService._pl_cceos_batch([pl_user], cd).get(uid) or []

    @staticmethod
    def _pl_cceos_batch(pl_users, cd=None):
        """Memoised per request: the KPI strip, the leads table and the
        attention band each asked for the same PL→CCEO map (2026-09-06)."""
        from apps.core.request_cache import store

        users = list(pl_users)
        ids = [getattr(u, "id", u) for u in users]
        bucket = store()
        if bucket is None:
            return CDAnalyticsService._pl_cceos_batch_uncached(users, cd)
        scope = (
            getattr(cd, "fy", None),
            getattr(cd, "month", None),
            len(getattr(cd, "school_ids", ()) or ()),
        )
        known = bucket.setdefault(("cd_analytics:_pl_cceos_batch", scope), {})
        missing = [u for u, pl_id in zip(users, ids) if pl_id not in known]
        if missing:
            known.update(CDAnalyticsService._pl_cceos_batch_uncached(missing, cd))
        return {pl_id: known.get(pl_id, []) for pl_id in ids}

    @staticmethod
    def _pl_cceos_batch_uncached(pl_users, cd=None) -> dict:
        """{Programme Lead user id: supervised-CCEO rows} for several PLs at once.

        The single definition of the answer — `_pl_cceos_uncached` asks this
        for a list of one — so one Programme Lead and a whole country can
        never disagree about who a PL supervises.

        Three queries for the whole set, which is what one Programme Lead cost
        on its own before — so a country of them is now the same price as one.
        """
        ids = [getattr(u, "id", u) for u in pl_users]
        out = {pl_id: [] for pl_id in ids}
        if not ids:
            return out

        sp_by_user = {}
        for sp in StaffProfile.objects.filter(user_id__in=ids):
            sp_by_user.setdefault(sp.user_id, sp)  # .first() semantics
        if not sp_by_user:
            return out

        scope_ids = (
            set(cd.school_ids)
            if cd is not None
            else set(active_schools().values_list("id", flat=True))
        )
        # The supervised profiles come back off the link rows themselves, so
        # this stays the single joined read it was. `supervisee__deleted_at`
        # is spelled out because select_related joins the table directly and
        # so does not go through StaffProfile's soft-delete manager, which is
        # what excluded deleted profiles when this filtered on StaffProfile.
        links = (
            StaffSupervisorAssignment.objects.filter(
                supervisor_id__in=[sp.id for sp in sp_by_user.values()],
                supervisee__deleted_at__isnull=True,
            )
            .select_related("supervisee", "supervisee__user")
            .order_by("supervisee_id")
        )
        supervised = {}
        for link in links:
            supervised.setdefault(link.supervisor_id, []).append(link.supervisee)
        if not supervised:
            return out

        staff_ids = [s.id for group in supervised.values() for s in group]
        assign = StaffSchoolAssignment.objects.filter(
            staff_id__in=staff_ids
        ).values_list("staff_id", "school_id")
        per = {}
        for sid, schid in assign:
            if (
                schid in scope_ids
            ):  # active, in-scope schools only (dedup + drop stale rows)
                per.setdefault(sid, set()).add(schid)

        for user_id, sp in sp_by_user.items():
            out[user_id] = [
                {
                    "staff_id": s.id,
                    "user_id": s.user_id,
                    "name": (s.user.name if s.user else s.title) or "CCEO",
                    "school_ids": per.get(s.id, set()),
                }
                for s in supervised.get(sp.id, [])
            ]
        return out

    @staticmethod
    def _completion_vs_target(staff_id, completed_qs, fy, quarter=None, user_id=None):
        """(achievement_pct, achieved, target) for ONE CCEO from the SAME
        validated-ledger + TargetArea.weight math as the Overall Target
        Achievement KPI (`_weighted_overall`) — a per-row table can never
        show a different definition of "earned target credit" than the KPI
        strip above it. `completed_qs` is accepted for call-site
        compatibility but no longer read: achievement now comes only from
        the validated TargetAchievementLedger, never a raw completed-status
        count. Pass `user_id` when already known to avoid a lookup."""
        if user_id is None:
            user_id = (
                StaffProfile.objects.filter(id=staff_id)
                .values_list("user_id", flat=True)
                .first()
            )
        return CDAnalyticsService._weighted_achievement(
            fy,
            quarter,
            [user_id] if user_id else [],
            [staff_id] if staff_id else [],
        )

    # ── KPI strip (10) ───────────────────────────────────────────────────────
    @staticmethod
    def kpis(cd, acts):
        completed = acts.filter(status__in=COMPLETED_STATUSES)
        schools = School.objects.filter(id__in=cd.school_ref)

        # Overall target achievement — weighted across the five official
        # target areas from the validated achievement ledger (mandate §6):
        # high-volume visits cannot hide failure on strategic targets.
        overall_target, total_a, total_t = CDAnalyticsService._weighted_overall(cd)

        reached_school_ids = set(
            completed.exclude(school_id__isnull=True).values_list(
                "school_id", flat=True
            )
        )
        schools_impacted = len(reached_school_ids)
        teachers = (
            completed.filter(activity_type__in=TRAINING_TYPES).aggregate(
                s=Sum("teachers_attended")
            )["s"]
            or 0
        )
        leaders = (
            completed.filter(activity_type__in=TRAINING_TYPES).aggregate(
                s=Sum("leaders_attended")
            )["s"]
            or 0
        )
        activities_completed = completed.count()

        active_pls = CDAnalyticsService._active_pl_count(cd, acts)
        total_pls = len(CDAnalyticsService._pls())
        active_cceos = min(
            acts.filter(responsible_staff_id__in=cd.responsible_ids)
            .values("responsible_staff_id")
            .distinct()
            .count(),
            len(cd.cceo_user_ids),
        )
        total_cceos = len(cd.cceo_user_ids)

        latest_fy, _ = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        avg_ssa = None
        if latest_fy:
            avg_ssa = _ssa_score(
                SsaRecord.objects.filter(
                    school_id__in=cd.school_ref,
                    verification_status="confirmed",
                    fy=latest_fy,
                ).aggregate(a=Avg("average_score"))["a"]
            )

        total_districts = (
            schools.exclude(district__isnull=True)
            .values("district_id")
            .distinct()
            .count()
        )
        reached_districts = (
            School.objects.filter(id__in=reached_school_ids)
            .exclude(district__isnull=True)
            .values("district_id")
            .distinct()
            .count()
        )
        from apps.clusters.models import Cluster

        total_clusters = Cluster.objects.filter(deleted_at__isnull=True).count()
        active_clusters = (
            acts.exclude(cluster_id__isnull=True)
            .exclude(cluster_id="")
            .values("cluster_id")
            .distinct()
            .count()
        )

        budget_util = CDAnalyticsService._budget_utilization(cd)

        def card(key, icon, label, value, variant, helper):
            # `key` is the stable identifier other services address this card
            # by. CDDashboardService used to reach in by display label
            # (`analytics["Overall Target Achievement"]`), so rewording a card
            # would have broken the Country Director dashboard with a KeyError
            # that no test covered.
            return render_precomputed_metric_for_source(
                "apps.analytics.cd_analytics_service:kpis.card",
                label,
                value,
                key=key,
                icon=icon,
                variant=variant,
                helper=helper,
            )

        return [
            card(
                "country_overall_target_achievement_pct",
                "target",
                "Overall Target Achievement",
                # No target is not zero per cent. With nothing approved and no
                # signed agreement the pooled figure comes back 0 of 0, and the
                # card read "0%" directly under the Performance overview strip
                # saying "No Target Set" for the same measure (2026-10-01).
                f"{overall_target}%"
                if overall_target is not None and total_t
                else "No Target Set",
                "primary",
                "approved country allocations · verified delivery",
            ),
            card(
                "country_schools_impacted_count",
                "school",
                "Schools Impacted",
                f"{schools_impacted:,}",
                "info",
                "verified activity",
            ),
            card(
                "country_teachers_trained_count",
                "users",
                "Teachers Trained",
                f"{int(teachers):,}",
                "success",
                "verified attendance",
            ),
            card(
                "country_school_leaders_trained_count",
                "users",
                "School Leaders Trained",
                f"{int(leaders):,}",
                "violet",
                "verified attendance",
            ),
            card(
                "country_activities_completed_count",
                "calendar",
                "Total Activities Completed",
                f"{activities_completed:,}",
                "info",
                "this period",
            ),
            card(
                "country_active_pls_and_cceos",
                "users",
                "Active PLs / Active CCEOs",
                f"{active_pls} / {active_cceos}",
                "info",
                f"of {total_pls} PLs · {total_cceos} CCEOs",
            ),
            card(
                "country_average_verified_ssa_score",
                "chart",
                "Average SSA Score",
                (f"{avg_ssa}/10" if avg_ssa is not None else "No SSA"),
                "success",
                "latest verified cycle",
            ),
            card(
                "country_districts_covered",
                "calendar",
                "Districts Covered",
                f"{reached_districts} / {total_districts}",
                "info",
                "with verified activity",
            ),
            card(
                "country_clusters_covered",
                "shield",
                "Clusters Covered",
                f"{active_clusters} / {total_clusters}",
                "violet",
                "with activity",
            ),
            card(
                "country_budget_utilisation_pct",
                "currency",
                "Budget Utilization",
                f"{budget_util}%",
                "finance",
                # `_budget_utilization` divides by Sum("amount") -- the
                # *requested* pipeline, not the approved total. The helper
                # claimed "disbursed / approved"; since requested >= approved,
                # a reader taking the figure as approved-basis utilisation
                # reads it as worse than the approved basis would actually be.
                "disbursed / requested",
            ),
        ]

    @staticmethod
    def _weighted_overall(cd):
        """Country weighted validated achievement across the five official
        target areas — the KPI strip's canonical number. Thin wrapper over
        `_weighted_achievement` so every other consumer that needs the SAME
        math for a narrower set of CCEOs (a PL's team, a single CCEO) reads
        from one place instead of recomputing its own definition."""
        from apps.hr.accountability import allocation_priorities

        month = cd.target_period[0] if isinstance(cd.target_period, list) else None
        contract = allocation_priorities(
            None,
            cd.fy,
            country=cd.country,
            quarter=cd.quarter,
            month=month,
            include_plans=False,
        )
        if contract.get("rows") and contract.get("pct") is not None:
            narrowed = any(
                value not in (None, "", "All")
                for key, value in cd.filters.items()
                if key not in {"quarter", "month", "fy"}
            )
            pct = None if narrowed else contract["pct"]
            return pct, 0, len(contract["rows"])

        # Nothing approved for the period: the signed agreements pool, as they
        # did before allocations existed (CONFLICT-001), so the headline and
        # the PL rows beneath it keep agreeing.
        return CDAnalyticsService._weighted_achievement(
            cd.fy,
            cd.target_period,
            cd.cceo_user_ids,
            cd.cceo_staff_ids,
            areas=cd.areas or None,
            per_user_series=cd.per_user_series or None,
        )

    @staticmethod
    def cceo_leaderboard(cd, limit=None):
        """Every CCEO ranked by the *weighted validated* achievement — the same
        number the country KPI is built from.

        This did not exist anywhere. `cceo_snapshot` ranks by raw overdue count
        and truncates to 12, and the weighted per-CCEO figure was only ever
        assembled inside a single PL's drilldown — so "who are my strongest and
        weakest field officers this quarter" could not be answered on one
        screen, which is the question a Country Director actually asks.
        """
        supervisors = CDAnalyticsService._cceo_supervisor_map(cd)
        rows = []
        contract_empty = CDAnalyticsService._resolve_contract_empty(cd)
        for staff_id, user_id, name in CDAnalyticsService._cceo_identities(cd):
            pct, achieved, target = CDAnalyticsService._weighted_achievement(
                cd.fy,
                cd.target_period,
                [user_id] if user_id else [],
                [staff_id],
                areas=cd.areas or None,
                per_user_series=cd.per_user_series or None,
                contract_known_empty=contract_empty,
            )
            rows.append(
                {
                    "staff_id": staff_id,
                    "user_id": user_id,
                    "name": name,
                    "initials": _initials(name),
                    "pct": pct,
                    "achieved": achieved,
                    "target": target,
                    "supervisor": supervisors.get(staff_id, "—"),
                    "band": CDAnalyticsService._achievement_band(pct),
                    # A CCEO with no target set is not a poor performer — it is
                    # a setup gap, and conflating the two would put the wrong
                    # person in a performance conversation.
                    "unset": target <= 0,
                }
            )

        ranked = sorted(
            rows, key=lambda r: (r["unset"], -(r["pct"] or 0), r["name"] or "")
        )
        measured = [r for r in ranked if not r["unset"]]
        return {
            "rows": ranked[:limit] if limit else ranked,
            "top": measured[:5],
            "bottom": list(reversed(measured[-5:])) if len(measured) > 5 else [],
            "measured_count": len(measured),
            "unset_count": sum(1 for r in ranked if r["unset"]),
            "country_median": (measured[len(measured) // 2]["pct"] if measured else 0),
        }

    @staticmethod
    def _achievement_band(pct):
        if pct >= 90:
            return "Strong"
        if pct >= 75:
            return "On Track"
        if pct >= 50:
            return "Watch"
        return "Critical"

    @staticmethod
    def _cceo_identities(cd):
        """(staff_id, user_id, name) for every in-scope CCEO."""
        out = []
        for sp in StaffProfile.objects.filter(
            id__in=list(cd.cceo_staff_ids or [])
        ).select_related("user"):
            out.append((sp.id, sp.user_id, getattr(sp.user, "name", None) or "—"))
        return out

    @staticmethod
    def _cceo_supervisor_map(cd):
        """staff_id → supervising PL name, so a weak row names who owns it."""
        links = StaffSupervisorAssignment.objects.filter(
            supervisee_id__in=list(cd.cceo_staff_ids or [])
        ).select_related("supervisor__user")
        return {
            link.supervisee_id: getattr(link.supervisor.user, "name", "—")
            for link in links
            if link.supervisor and link.supervisor.user_id
        }

    @staticmethod
    def _activity_rows(cd, acts) -> list:
        """The scoped activities as plain rows, once per request, so the
        per-lead tables count in Python instead of five queries per lead
        (2026-09-06)."""
        from apps.core.request_cache import memoize

        key = ("cd_analytics:_activity_rows", cd.fy, cd.month, len(cd.school_ids))
        return memoize(
            key,
            lambda: list(
                acts.values_list(
                    "id",
                    "school_id",
                    "responsible_staff_id",
                    "status",
                    "activity_type",
                    "salesforce_activity_id",
                )
            ),
        )

    @staticmethod
    def _team_rows(cd, acts, ids, school_ids) -> list:
        ids = set(ids)
        school_ids = set(school_ids)
        return [
            row
            for row in CDAnalyticsService._activity_rows(cd, acts)
            if row[2] in ids or row[1] in school_ids
        ]

    @staticmethod
    def _pl_budget_by_user(cd_fy, uids) -> dict:
        """Requested and disbursed per responsible user in one grouped query,
        memoised per request; `_pl_budget` sums its team from it."""
        from apps.core.request_cache import store
        from apps.fund_requests.models import AdvanceRequest

        wanted = {u for u in uids if u}
        bucket = store()
        known = (
            bucket.setdefault(("cd_analytics:_pl_budget_by_user", cd_fy), {})
            if bucket is not None
            else {}
        )
        missing = wanted - known.keys()
        if missing:
            for row in (
                AdvanceRequest.objects.filter(
                    activity__fy=cd_fy, responsible_user_id__in=missing
                )
                .values("responsible_user_id")
                .annotate(requested=Sum("amount"), disbursed=Sum("disbursed_amount"))
            ):
                known[row["responsible_user_id"]] = (
                    int(row["requested"] or 0),
                    int(row["disbursed"] or 0),
                )
            for u in missing:
                known.setdefault(u, (0, 0))
        return {u: known.get(u, (0, 0)) for u in wanted}

    @staticmethod
    def _users_by_id(user_ids) -> list:
        """User rows for a set of ids, memoised PER USER for the request: the
        28 rosters a CD render resolves are subsets of the same people, so
        each person is loaded once and only unseen ids reach the database."""
        from apps.core.request_cache import store

        wanted = {u for u in user_ids if u}
        bucket = store()
        if bucket is None:
            return list(User.objects.filter(id__in=wanted))
        known = bucket.setdefault("cd_analytics:_users_by_id", {})
        missing = wanted - known.keys()
        if missing:
            for user in User.objects.filter(id__in=missing):
                known[user.id] = user
            for user_id in missing:
                known.setdefault(user_id, None)
        return [known[u] for u in wanted if known.get(u) is not None]

    @staticmethod
    def _staff_user_ids(staff_ids) -> frozenset:
        """StaffProfile ids → the User ids behind them, memoised per staff id.

        `_weighted_achievement` runs 28 times on one CD Analytics render -- once
        for the country, once per PL team and once per CCEO row -- and each ran
        its own StaffProfile lookup. Keying the memo on the whole roster barely
        helped, because those 28 rosters are mostly *different* subsets of the
        same nine people: eighteen of them are a single CCEO each, so eighteen
        distinct keys each missed.

        Keying per staff member instead means a person is resolved once however
        many subsets they appear in, and only genuinely unseen ids reach the
        database -- in one query, not one each.
        """
        from apps.core.request_cache import store

        wanted = {s for s in staff_ids if s}
        if not wanted:
            return frozenset()

        bucket = store()
        if bucket is None:
            # Outside a request (jobs, commands, direct calls in tests) there is
            # no store, so behave exactly as the uncached code did.
            return frozenset(
                StaffProfile.objects.filter(id__in=wanted)
                .exclude(user_id__isnull=True)
                .values_list("user_id", flat=True)
            )

        known = bucket.setdefault("cd_analytics:_staff_user_ids", {})
        missing = wanted - known.keys()
        if missing:
            found = dict(
                StaffProfile.objects.filter(id__in=missing).values_list("id", "user_id")
            )
            # Record misses too, so a staff member with no user is not looked
            # up again on every later subset that contains them.
            for staff_id in missing:
                known[staff_id] = found.get(staff_id)

        return frozenset(
            user_id for s in wanted if (user_id := known.get(s)) is not None
        )

    @staticmethod
    def _resolve_contract_empty(cd, *, pls=None, staff_ids=None) -> bool:
        """Whether no allocation is approved this year for anyone on the
        country roster: the leads, their teams, and every CCEO.

        Asked once per page. When it is true, every per-person contract lookup
        (a query and two prefetches each, for each lead, each lead's team and
        each CCEO on the leaderboard) would come back empty.
        """
        if cd.contract_empty is not None:
            return cd.contract_empty
        from apps.hr.models import MilestoneAllocation

        pls = pls if pls is not None else CDAnalyticsService._pls()
        if staff_ids is None:
            teams = CDAnalyticsService._pl_cceos_batch(pls, cd)
            staff_ids = {
                c["staff_id"]
                for members in teams.values()
                for c in members
                if c.get("staff_id")
            }
        roster = set(staff_ids) | {
            staff_id
            for staff_id, _user_id, _name in CDAnalyticsService._cceo_identities(cd)
            if staff_id
        }
        pl_staff = set(
            StaffProfile.objects.filter(
                user_id__in=[pl.id for pl in pls], deleted_at__isnull=True
            ).values_list("id", flat=True)
        )
        cd.contract_empty = not (
            MilestoneAllocation.objects.filter(
                status="approved",
                milestone__priority__fy=cd.fy,
                milestone__active=True,
                milestone__definition_status="approved",
            )
            .filter(
                Q(allocated_to_type="employee", employee_id__in=roster | pl_staff)
                | Q(allocated_to_type="team", team_id__in=pl_staff)
            )
            .exists()
        )
        return cd.contract_empty

    @staticmethod
    def _weighted_achievement(
        fy,
        quarter,
        user_ids,
        staff_ids,
        areas=None,
        per_user_series=None,
        principal=None,
        contract_known_empty=False,
    ) -> tuple:
        """(weighted %, total validated achieved, total target) for the given
        user_id/staff_id sets, across the five official target areas.

        CANONICAL CALCULATION SOURCE: this is a thin scope-resolution wrapper
        around apps.targets.my_targets.pooled_monthly_series() +
        apps.targets.my_targets.weighted_period_pct() — the exact same
        per-user series (MyTargetQueryService.monthly_targets/
        monthly_achievements, explicit-then-annual-fallback target
        resolution, TargetAchievementLedger-validated achievement) and the
        exact same weighting formula that My Targets and PL Team Targets
        use. Do NOT reimplement target-proration, ledger aggregation, or
        weighting here — call the shared helpers so CD/RVP Analytics can
        never disagree with what a PL sees on their own Team Targets page
        for the same people/period.
        """
        if not contract_known_empty:
            from apps.hr.accountability import allocation_priorities

            # The profiles named by either identifier, resolved from one
            # request-wide map rather than a query per call: every per-person
            # call used to make its own, forty-two on one seed load of the CD
            # analytics page. Same rule as the query it replaces: a profile
            # whose id or user id was given, deleted profiles excluded.
            from apps.core.request_cache import memoize

            pairs = memoize(
                ("cd_analytics.profile_pairs",),
                lambda: list(StaffProfile.objects.values_list("id", "user_id")),
            )
            known_staff = {s for s in staff_ids if s}
            wanted_users = {u for u in user_ids if u}
            ids = [
                profile_id
                for profile_id, profile_user_id in pairs
                if profile_id in known_staff or profile_user_id in wanted_users
            ]
            month = (
                quarter[0]
                if isinstance(quarter, (list, tuple)) and len(quarter) == 1
                else None
            )
            period = quarter if isinstance(quarter, str) else None
            contract = allocation_priorities(
                principal,
                fy,
                recipient_ids=ids if principal is None else None,
                quarter=period,
                month=month,
                include_plans=False,
            )
            if contract.get("rows") and contract.get("pct") is not None:
                units = {row["unit"] for row in contract["rows"]}
                if len(units) == 1:
                    return (
                        contract["pct"],
                        sum(row["actual"] for row in contract["rows"]),
                        sum(row["target"] for row in contract["rows"]),
                    )
                return contract["pct"], contract["pct"], 100

        from apps.targets.fy_calendar import FinancialYearCalendarService as TCal
        from apps.targets.my_targets import (
            agreed_target_areas,
            per_user_monthly_series,
            team_weighted_pct,
        )

        resolved_user_ids = {u for u in user_ids if u}
        staffs = [s for s in staff_ids if s]
        if staffs:
            resolved_user_ids |= CDAnalyticsService._staff_user_ids(staffs)
        if not resolved_user_ids:
            return 0, 0, 0

        if isinstance(quarter, (list, tuple)):
            months = [int(m) for m in quarter]
        elif quarter:
            months = TCal.months_of_quarter(quarter)
        else:
            months = list(range(1, 13))
        users = None
        if areas is None:
            users = CDAnalyticsService._users_by_id(resolved_user_ids)
            areas = agreed_target_areas(users, fy)
        if not areas:
            return 0, 0, 0
        if per_user_series is None:
            if users is None:
                users = list(User.objects.filter(id__in=resolved_user_ids))
            per_user_series = per_user_monthly_series(users, fy, areas=areas)
        return team_weighted_pct(
            list(resolved_user_ids),
            per_user_series,
            months,
            lambda _user_id: areas,
        )

    @staticmethod
    def _area_achievement_rows(cd, user_ids, per_user_series=None):
        """Verified progress per approved milestone, with each unit kept separate.

        `per_user_series`, when given, is `per_user_monthly_series` over a
        roster containing `user_ids` with `areas=cd.areas`: each person's
        series depends on that person alone, so pooling a team from it is what
        `pooled_monthly_series` over the team computes."""
        from apps.hr.accountability import allocation_priorities

        period = cd.target_period
        if cd.contract_empty:
            contract = {"rows": []}
        else:
            ids = StaffProfile.objects.filter(user_id__in=user_ids).values_list(
                "id", flat=True
            )
            contract = allocation_priorities(
                None,
                cd.fy,
                recipient_ids=list(ids),
                quarter=period if isinstance(period, str) else None,
                month=period[0] if isinstance(period, list) else None,
                include_plans=False,
            )
        if contract.get("rows"):
            return [
                {
                    "key": row["id"],
                    "label": row["title"],
                    "short_label": row["title"],
                    "weight": row["weight"],
                    "target": row["target"],
                    "achieved": row["actual"],
                    "pct": row["pct"],
                    "tone": "neutral"
                    if row["pct"] is None
                    else "success"
                    if row["pct"] >= 100
                    else "info",
                }
                for row in contract["rows"]
            ]

        from apps.targets.fy_calendar import FinancialYearCalendarService as TCal
        from apps.targets.my_targets import (
            pool_series,
            pooled_monthly_series,
        )

        areas = cd.areas
        resolved_user_ids = {user_id for user_id in user_ids if user_id}
        months = (
            TCal.months_of_quarter(cd.quarter) if cd.quarter else list(range(1, 13))
        )
        series = cd.per_user_series or per_user_series
        if series:
            targets, achieved = pool_series(resolved_user_ids, series, areas)
        else:
            targets, achieved = pooled_monthly_series(
                User.objects.filter(id__in=resolved_user_ids),
                cd.fy,
                areas=areas,
            )

        short_labels = {
            "school_visits": "VIS",
            "cluster_meetings": "MEET",
            "cluster_trainings": "TRN",
            "ssa_completed": "SSA",
            "mscs": "MSCS",
        }
        rows = []
        for area in areas:
            target = sum(targets[area.key][month - 1] for month in months)
            done = sum(achieved[area.key][month - 1] for month in months)
            pct = round(done / target * 100) if target else None
            tone = (
                "neutral"
                if pct is None
                else "success"
                if pct >= 90
                else "info"
                if pct >= 75
                else "warning"
                if pct >= 50
                else "danger"
            )
            rows.append(
                {
                    "key": area.key,
                    "label": area.label,
                    "short_label": short_labels.get(area.key, area.label),
                    "weight": area.weight,
                    "target": target,
                    "achieved": done,
                    "pct": pct,
                    "tone": tone,
                }
            )
        return rows

    @staticmethod
    def _active_pl_count(cd, acts):
        owners = set(
            acts.exclude(responsible_staff_id__isnull=True).values_list(
                "responsible_staff_id", flat=True
            )
        )
        n = 0
        for pl in CDAnalyticsService._pls():
            cceos = CDAnalyticsService._pl_cceos(pl, cd)
            ids = set()
            for c in cceos:
                ids.add(c["staff_id"])
                if c["user_id"]:
                    ids.add(c["user_id"])
            if ids & owners:
                n += 1
        return n

    @staticmethod
    def _advance_qs(cd):
        """Activity-level advance pipeline (the real country finance volume),
        scoped to the CD filter set."""
        from apps.fund_requests.models import AdvanceRequest

        qs = AdvanceRequest.objects.filter(
            activity__fy=cd.fy, activity__deleted_at__isnull=True
        )
        if (
            cd.filters.get("pl")
            or cd.filters.get("cceo")
            or cd.filters.get("region")
            or cd.filters.get("district")
            or cd.filters.get("cluster")
        ):
            qs = qs.filter(
                Q(activity__school_id__in=cd.school_ref)
                | Q(responsible_user_id__in=cd.responsible_ids)
            )
        if cd.quarter:
            qs = qs.filter(activity__quarter=cd.quarter)
        if cd.month:
            start, end = get_month_date_range(cd.fy, cd.month)
            qs = qs.filter(planned_date__gte=start.date(), planned_date__lt=end.date())
        return qs

    @staticmethod
    def _budget_utilization(cd):
        return CDAnalyticsService.budget_utilisation_detail(cd)["pct"]

    @staticmethod
    def budget_utilisation_detail(cd) -> dict:
        """Disbursed against the APPROVED envelope, falling back to requested.

        Utilisation used to divide by the request pipeline, which is what
        people asked for rather than what the RVP approved. The approved
        envelope is the sum of the monthly work-plan budgets the RVP has
        signed (or that have gone on to the Accountant), narrowed to the
        selected month when there is one. Where no envelope exists yet the
        requested basis is kept, and the helper says so.
        """
        from apps.monthly_work_plan.models import MonthlyWorkPlanBudget

        from apps.core.request_cache import memoize

        qs = CDAnalyticsService._advance_qs(cd)
        # One aggregate for both sums, memoised per request with the envelope:
        # four KPI tiles each ran these three sums (2026-09-06).
        memo_key = (
            "cd_analytics:budget_utilisation",
            cd.fy,
            cd.month,
            tuple(sorted(cd.school_ids))[:50],
            len(cd.school_ids),
        )
        sums = memoize(
            memo_key,
            lambda: qs.aggregate(
                requested=Sum("amount"), disbursed=Sum("disbursed_amount")
            ),
        )
        requested = int(sums["requested"] or 0)
        disbursed = int(sums["disbursed"] or 0)

        def _approved():
            envelopes = MonthlyWorkPlanBudget.objects.filter(
                fy=cd.fy,
                status__in=(
                    "approved_by_rvp",
                    "sent_to_accountant",
                    "disbursed",
                    "closed",
                ),
            )
            if cd.month:
                envelopes = envelopes.filter(
                    month_key__endswith=f"-{int(cd.month):02d}"
                )
            return int(envelopes.aggregate(s=Sum("total_amount"))["s"] or 0)

        approved = memoize(
            ("cd_analytics:approved_envelope", cd.fy, cd.month), _approved
        )
        if approved:
            return {
                "pct": _pct(disbursed, approved),
                "basis": "approved",
                "approved": approved,
                "requested": requested,
                "disbursed": disbursed,
                "helper": "disbursed vs approved envelope",
            }
        return {
            "pct": _pct(disbursed, requested),
            "basis": "requested",
            "approved": 0,
            "requested": requested,
            "disbursed": disbursed,
            "helper": "disbursed vs requested (no approved envelope yet)",
        }

    # ── 1. Performance vs target over time ───────────────────────────────────
    @staticmethod
    def performance_vs_target(cd):
        acts = _country_activities(
            CDScope(
                fy=cd.fy,
                filters=cd.filters,
                school_ids=cd.school_ids,
                school_ref=cd.school_ref,
                cceo_user_ids=cd.cceo_user_ids,
                cceo_staff_ids=cd.cceo_staff_ids,
                responsible_ids=cd.responsible_ids,
            )
        )  # full FY timeline
        labels, planned, completed, pct = [], [], [], []
        from apps.hr.accountability import allocation_priorities

        monthly_contracts = [
            allocation_priorities(
                None, cd.fy, country=cd.country, month=m, include_plans=False
            )
            for m in range(1, 13)
        ]
        # One grouped pass instead of 36 per-month counts — the same
        # equivalence as country_performance: get_month_date_range() yields
        # contiguous first-of-month boundaries, so TruncMonth partitions the
        # FY into exactly the twelve sets the per-month filters selected.
        from django.db.models import Count
        from django.db.models.functions import TruncMonth

        fy_start, _ = get_month_date_range(cd.fy, 1)
        _, fy_end = get_month_date_range(cd.fy, 12)
        buckets = {
            row["month_bucket"]: row
            for row in acts.filter(
                planned_date__gte=fy_start.date(), planned_date__lt=fy_end.date()
            )
            .annotate(month_bucket=TruncMonth("planned_date"))
            .values("month_bucket")
            .annotate(
                planned_n=Count("id", filter=Q(status__in=PLANNED_STATUSES)),
                completed_n=Count("id", filter=Q(status__in=COMPLETED_STATUSES)),
            )
        }
        for m in range(1, 13):
            start, _end = get_month_date_range(cd.fy, m)
            labels.append(MONTHS_SHORT[start.month])
            row = buckets.get(start.date()) or {}
            planned.append(row.get("planned_n", 0))
            completed.append(row.get("completed_n", 0))
            pct.append(monthly_contracts[m - 1]["pct"])
        return {
            "labels": labels,
            "planned": planned,
            "completed": completed,
            "pct": pct,
            "pct_json": json.dumps(pct),
            "has_target": any(c["pct"] is not None for c in monthly_contracts),
        }

    # ── 2. SSA by intervention (annual) ──────────────────────────────────────
    @staticmethod
    def ssa_interventions(cd):
        latest, prev = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        rows = []
        if not latest:
            for v, label, code in SSA_INTERVENTIONS:
                b = ssa_band(None)
                rows.append(
                    {
                        "value": v,
                        "label": label,
                        "code": code,
                        "score": None,
                        "bar_pct": 0,
                        "delta": None,
                        "band": b[0],
                        "color": b[1],
                        "tone": b[2],
                    }
                )
            return {"rows": rows, "latest_fy": None, "prev_fy": None, "has_data": False}

        def by_int(cfy):
            rids = SsaRecord.objects.filter(
                school_id__in=cd.school_ref, verification_status="confirmed", fy=cfy
            ).values_list("id", flat=True)
            return {
                r["intervention"]: r["a"]
                for r in SsaScore.objects.filter(ssa_record_id__in=rids)
                .values("intervention")
                .annotate(a=Avg("score"))
            }

        cur, old = by_int(latest), (by_int(prev) if prev else {})
        for v, label, code in SSA_INTERVENTIONS:
            current_score = _ssa_score(cur.get(v))
            previous_score = _ssa_score(old.get(v)) if prev else None
            delta = (
                round(current_score - previous_score, 1)
                if current_score is not None and previous_score is not None
                else None
            )
            b = ssa_band(current_score)
            rows.append(
                {
                    "value": v,
                    "label": label,
                    "code": code,
                    "score": current_score,
                    # Last cycle's score, drawn inside this cycle's bar.
                    "previous": previous_score,
                    "bar_pct": _ssa_bar_pct(current_score),
                    "delta": delta,
                    "band": b[0],
                    "color": b[1],
                    "tone": b[2],
                }
            )
        rows.sort(key=lambda r: (r["score"] is None, -(r["score"] or 0)))
        return {"rows": rows, "latest_fy": latest, "prev_fy": prev, "has_data": True}

    # ── 3. Target achievement by PL & CCEO ───────────────────────────────────
    @staticmethod
    def target_by_pl_cceo(cd, acts):
        rows = []
        for pl in CDAnalyticsService._pls():
            cceos = CDAnalyticsService._pl_cceos(pl, cd)
            if not cceos:
                continue
            # Team-pooled weighted pct — the SAME math as the KPI strip,
            # scoped to this PL's CCEOs (never a re-ratio of already-weighted
            # per-CCEO numbers, which would silently unweight the team total).
            contract_empty = CDAnalyticsService._resolve_contract_empty(cd)
            pl_pct, _pl_a, _pl_t = CDAnalyticsService._weighted_achievement(
                cd.fy,
                cd.target_period,
                [pl.id, *[c["user_id"] for c in cceos if c["user_id"]]],
                [c["staff_id"] for c in cceos],
                principal=pl,
                areas=cd.areas or None,
                per_user_series=cd.per_user_series or None,
                contract_known_empty=contract_empty,
            )
            cceo_pcts = []
            for c in cceos:
                pct, _a, t = CDAnalyticsService._weighted_achievement(
                    cd.fy,
                    cd.target_period,
                    [c["user_id"]] if c["user_id"] else [],
                    [c["staff_id"]],
                    areas=cd.areas or None,
                    per_user_series=cd.per_user_series or None,
                    contract_known_empty=contract_empty,
                )
                if t:
                    cceo_pcts.append(pct)
            cceo_avg = round(sum(cceo_pcts) / len(cceo_pcts)) if cceo_pcts else 0
            rows.append(
                {"id": pl.id, "name": pl.name, "pl_pct": pl_pct, "cceo_avg": cceo_avg}
            )
        rows.sort(key=lambda r: -r["pl_pct"])
        return {"rows": rows}

    # ── 4. SSA heatmap, at whichever geography you ask for ───────────────────
    # The same eight-intervention grid answers a different question at each
    # level: a region tells you where to send a Program Lead, a sub-county
    # tells you which communities are actually underserved. They were one
    # district-only card; they are now one card with a level selector, and each
    # level is fetched on demand rather than all four being computed for every
    # page load.
    #
    # `unassigned` is carried per level and is not decoration. Sub-county is
    # unset on ~96% of schools today and cluster on ~95%, so a mean taken over
    # the assigned few would read as a national figure while describing a
    # rounding error. The template states the coverage next to the number.
    HEATMAP_LEVELS = {
        "region": ("region_id", "region__name", "Region"),
        # Reached through the district rather than School.sub_region_id, which
        # is a denormalised CharField that is empty on every row. The real
        # hierarchy is SubCounty -> District -> SubRegion -> Region, so joining
        # gives sub-region the same coverage as district (52 of 16,974 missing)
        # instead of the 100% gap the column would report. subregion_analytics
        # resolves it the same way.
        "sub_region": (
            "district__sub_region_id",
            "district__sub_region__name",
            "Sub-Region",
        ),
        "district": ("district_id", "district__name", "District"),
        "sub_county": ("sub_county_id", "sub_county__name", "Sub-County"),
        "cluster": ("cluster_id", None, "Cluster"),
    }
    # Levels `drilldown` can actually open a drawer for. Sub-county has no
    # branch there, so its rows stay inert rather than pretending otherwise.
    HEATMAP_DRILLABLE = frozenset({"region", "district", "cluster"})

    @staticmethod
    def district_heatmap(cd):
        """Back-compat wrapper. The card defaults to district."""
        return CDAnalyticsService.ssa_heatmap(cd, "district")

    @staticmethod
    def ssa_heatmap(cd, level="district"):
        if level not in CDAnalyticsService.HEATMAP_LEVELS:
            level = "district"
        group_field, name_field, label = CDAnalyticsService.HEATMAP_LEVELS[level]
        latest, _ = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        schools = School.objects.filter(id__in=cd.school_ref)
        cols = SSA_INTERVENTIONS  # all 8
        # `school_ids` is the materialised form of this very queryset, so the
        # total is already in hand — counting it again is a full scan for a
        # number we are holding.
        total_schools = len(cd.school_ids)
        unassigned = schools.filter(**{f"{group_field}__isnull": True}).count()
        empty = {
            "rows": [],
            "codes": [c[2] for c in cols],
            "labels": [c[1] for c in cols],
            "level": level,
            "level_label": label,
            "unassigned": unassigned,
            "total_schools": total_schools,
            "drillable": level in CDAnalyticsService.HEATMAP_DRILLABLE,
        }
        if not latest:
            return empty

        assigned = schools.exclude(**{f"{group_field}__isnull": True})
        if name_field:
            districts = list(
                assigned.values(group_field, name_field)
                .annotate(n=Count("id"))
                .order_by("-n")
            )
        else:
            # cluster_id is a plain CharField, not a relation, so the name has
            # to be resolved separately rather than joined.
            districts = list(
                assigned.values(group_field).annotate(n=Count("id")).order_by("-n")
            )
            from apps.clusters.models import Cluster

            names = dict(
                Cluster.objects.filter(
                    id__in=[d[group_field] for d in districts]
                ).values_list("id", "name")
            )
            for d in districts:
                d[name_field or "name"] = names.get(d[group_field]) or "Unnamed cluster"

        # The grouping is the database's job. This used to fetch the school→group
        # map, every confirmed record and every intervention score for the whole
        # country and group them in Python — 176,000 rows transferred to produce
        # 100 rows of 8 means, and that transfer was most of the page's time.
        # Two GROUP BYs return the same numbers in at most `groups × 8` rows.
        #
        # `deleted_at__isnull=True` is spelled out on the score query because a
        # join through `ssa_record__` does NOT apply SsaRecord's default manager.
        # Without it a tombstoned assessment would silently re-enter the mean,
        # which the record query above excludes.
        record_group = f"school__{group_field}"
        by_group = {
            r[record_group]: r
            for r in SsaRecord.objects.filter(
                school_id__in=cd.school_ref,
                verification_status="confirmed",
                fy=latest,
            )
            .values(record_group)
            .annotate(
                avg=Avg("average_score"),
                # Distinct: a school assessed twice in a cycle is one school
                # covered, not two.
                covered=Count("school_id", distinct=True),
            )
            if r[record_group] is not None
        }

        score_group = f"ssa_record__school__{group_field}"
        group_intervention: dict = {}  # group_id -> {intervention: mean}
        for s in (
            SsaScore.objects.filter(
                ssa_record__school_id__in=cd.school_ref,
                ssa_record__verification_status="confirmed",
                ssa_record__fy=latest,
                ssa_record__deleted_at__isnull=True,
            )
            .values(score_group, "intervention")
            .annotate(mean=Avg("score"))
        ):
            gid = s[score_group]
            if gid is None:
                continue
            group_intervention.setdefault(gid, {})[s["intervention"]] = s["mean"]

        rows = []
        for d in districts:
            did = d[group_field]
            by = group_intervention.get(did, {})
            cells = []
            # `col_label` rather than `label` — the outer `label` is the level's
            # own name and shadowing it here would title every tab "Enrolment".
            for v, col_label, code in cols:
                score = _ssa_score(by.get(v))
                cells.append({"score": score, "tone": ssa_band(score)[2]})
            group_totals = by_group.get(did) or {}
            avg = _ssa_score(group_totals.get("avg"))
            covered = group_totals.get("covered") or 0
            n_schools = d["n"]
            rows.append(
                {
                    "id": did,
                    "name": d[name_field] if name_field else d.get("name"),
                    "cells": cells,
                    "avg": avg,
                    "avg_tone": ssa_band(avg)[2],
                    "coverage": f"{covered} of {n_schools}",
                    "coverage_pct": round(covered / n_schools * 100)
                    if n_schools
                    else 0,
                    "low_coverage": bool(n_schools) and covered / n_schools < 0.6,
                }
            )
        return {
            "rows": rows,
            "codes": [c[2] for c in cols],
            "labels": [c[1] for c in cols],
            "level": level,
            "level_label": label,
            # Carried so the card can say how much of the country this covers.
            # At sub-county that is currently 4%, and a mean over 4% presented
            # without its denominator is the kind of number that gets quoted.
            "unassigned": unassigned,
            "total_schools": total_schools,
            # `drilldown` has branches for region, district and cluster but not
            # sub-county. Rows only become clickable where a drawer exists —
            # a click target that opens nothing is worse than a plain row.
            "drillable": level in CDAnalyticsService.HEATMAP_DRILLABLE,
        }

    # ── 5. Partner performance (impact-weighted) ─────────────────────────────
    @staticmethod
    def partner_performance(cd, acts):
        """Every partner's delivery and SSA movement, from grouped queries.

        This looped over the partners running six queries each — counts,
        verified counts, two SSA averages — so the To-Do page paid thirty-six
        queries for six partners and grew with every partner added. The same
        figures now come from one grouped activity query, one assignment
        query and one SSA query, and are assembled per partner in Python.
        """
        from django.db.models import Count, Q

        from apps.partners.models import Partner, PartnerAssignment

        latest, prev = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        partners = list(Partner.objects.all().order_by("name"))
        if not partners:
            return {"rows": []}
        partner_ids = [p.id for p in partners]

        schools_by_partner: dict = {pid: set() for pid in partner_ids}
        for pid, sid in (
            PartnerAssignment.objects.filter(
                partner_id__in=partner_ids, school__isnull=False
            )
            # A school withdrawn from a partner is not one of its schools.
            .exclude(status__in=PartnerAssignment.RELEASED_STATUSES)
            .values_list("partner_id", "school_id")
        ):
            schools_by_partner[pid].add(sid)

        counts = {
            row["assigned_partner_id"]: row
            for row in acts.filter(assigned_partner_id__in=partner_ids)
            .values("assigned_partner_id")
            .annotate(
                planned=Count("id"),
                done=Count("id", filter=Q(status__in=COMPLETED_STATUSES)),
                verified=Count("id", filter=Q(status__in=VERIFIED_STATUSES)),
                touched=Count("school_id", distinct=True),
            )
        }

        # SSA improvement across each partner's schools (annual delta): the
        # mean of every confirmed record in the latest cycle against the
        # previous one, per partner — the same figure the per-partner
        # aggregate produced, from one query.
        sums: dict = {}
        if latest and prev:
            all_school_ids = set().union(*schools_by_partner.values())
            if all_school_ids:
                for sid, fy, score in SsaRecord.objects.filter(
                    school_id__in=all_school_ids,
                    verification_status="confirmed",
                    fy__in=[latest, prev],
                ).values_list("school_id", "fy", "average_score"):
                    if score is None:
                        continue
                    for pid, ids in schools_by_partner.items():
                        if sid in ids:
                            bucket = sums.setdefault(
                                pid, {latest: [0.0, 0], prev: [0.0, 0]}
                            )
                            bucket[fy][0] += float(score)
                            bucket[fy][1] += 1

        rows = []
        for p in partners:
            p_school_ids = schools_by_partner.get(p.id, set())
            row = counts.get(p.id) or {}
            planned = row.get("planned", 0)
            done = row.get("done", 0)
            target_pct = _pct(done, planned)
            verified = row.get("verified", 0)
            ssa_improve = None
            bucket = sums.get(p.id)
            if bucket and bucket[latest][1] and bucket[prev][1]:
                cur = bucket[latest][0] / bucket[latest][1]
                old = bucket[prev][0] / bucket[prev][1]
                ssa_improve = round(cur - old, 1)
            rec = CDAnalyticsService._partner_recommendation(
                target_pct, ssa_improve, planned
            )
            rows.append(
                {
                    "id": p.id,
                    "name": p.name,
                    "target_pct": target_pct,
                    "schools_supported": len(p_school_ids) or row.get("touched", 0),
                    "ssa_improve": ssa_improve,
                    "verified": verified,
                    "recommendation": rec[0],
                    "rec_tone": rec[1],
                }
            )
        rows.sort(key=lambda r: -r["target_pct"])
        return {"rows": rows}

    @staticmethod
    def _partner_recommendation(target_pct, ssa_improve, planned):
        if planned == 0:
            return ("Insufficient Data", "neutral")
        if ssa_improve is None:
            return ("Insufficient Data", "neutral")
        if ssa_improve < 0:
            return ("Drop / Do Not Renew", "danger")
        if target_pct >= 70 and ssa_improve >= 0.5:
            return ("Assign More Schools", "success")
        if target_pct >= 70 and ssa_improve < 0.5:
            return ("Quality Review", "warning")
        if target_pct < 55 and ssa_improve >= 0.5:
            return ("Capacity Review", "warning")
        if target_pct < 55 and ssa_improve < 0.5:
            return ("Drop / Replace", "danger")
        return ("Keep Active", "success")

    # ── 6. Cluster performance ───────────────────────────────────────────────
    @staticmethod
    def cluster_performance(cd, acts):
        latest, prev = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        names, cluster_school = CDAnalyticsService._cluster_membership(cd, acts)

        # Training and visit counts were two COUNTs per cluster inside the loop
        # below -- thirty-six queries here on the seed. They key on
        # `acts.cluster_id`, which is unambiguous, so one grouped read answers
        # every cluster at once.
        #
        # The SSA figures above them are deliberately NOT batched the same way:
        # `_cluster_membership` unions School.cluster_id with activity-derived
        # (cluster, school) pairs, so a school can belong to a cluster its own
        # `cluster_id` column does not name. Grouping the SSA aggregates by
        # `school__cluster_id` in SQL would quietly use a different membership
        # and change the numbers.
        activity_counts = {
            row["cluster_id"]: row
            for row in acts.exclude(cluster_id__isnull=True)
            .exclude(cluster_id="")
            .values("cluster_id")
            .annotate(
                trainings=Count(
                    "id",
                    filter=Q(
                        activity_type__in=TRAINING_TYPES + CLUSTER_MEETING_TYPES,
                        status__in=COMPLETED_STATUSES,
                    ),
                ),
                visits=Count(
                    "id",
                    filter=Q(
                        activity_type__in=VISIT_TYPES, status__in=COMPLETED_STATUSES
                    ),
                ),
            )
        }

        # The SSA figures, read once for every member school of every cluster
        # and folded per cluster below by that cluster's OWN membership (the
        # union described above), so the numbers are those the three queries a
        # cluster used to make produced — without making them per cluster.
        #
        # Read as plain rows, not model instances: a country is ~45,000
        # records and ~360,000 prefetched scores, and building an object for
        # each was ~4 s of a 5.6 s section (2026-09-24 A+ audit). Each record
        # is (average_score, [(intervention, score), ...]) in the order the
        # instances and their prefetched scores arrived in, so every list
        # below is built in the same order from the same values.
        records_by_school: dict = {}
        if latest:
            from apps.core.scoping import id_array

            all_member_ids = {sid for ids in cluster_school.values() for sid in ids}
            latest_records = SsaRecord.objects.filter(
                school_id__in=id_array(all_member_ids),
                verification_status="confirmed",
                fy=latest,
            )
            scores_of: dict = {}
            for record_id, intervention, score in SsaScore.objects.filter(
                ssa_record_id__in=latest_records.values("id")
            ).values_list("ssa_record_id", "intervention", "score"):
                scores_of.setdefault(record_id, []).append((intervention, score))
            for record_id, school_id, average_score in latest_records.values_list(
                "id", "school_id", "average_score"
            ):
                records_by_school.setdefault(school_id, []).append(
                    (average_score, scores_of.get(record_id, ()))
                )

        rows = []
        for idx, cid in enumerate(sorted(cluster_school.keys()), start=1):
            c_ids = list(cluster_school[cid])
            avg = weak = None
            weak_label = "—"
            if latest and c_ids:
                records = [
                    record for sid in c_ids for record in records_by_school.get(sid, [])
                ]
                averages = [
                    average for average, _scores in records if average is not None
                ]
                avg = _ssa_score(sum(averages) / len(averages)) if averages else None
                by_intervention: dict = {}
                for _average, record_scores in records:
                    for intervention, score in record_scores:
                        if score is not None:
                            by_intervention.setdefault(intervention, []).append(score)
                if by_intervention:
                    code, values = min(
                        by_intervention.items(),
                        key=lambda item: (sum(item[1]) / len(item[1]), item[0]),
                    )
                    weak_label = _INTERVENTION_LABELS.get(code, (code, ""))[0]
                    weak = _ssa_score(sum(values) / len(values))
            counts = activity_counts.get(cid) or {}
            trainings = counts.get("trainings", 0)
            visits = counts.get("visits", 0)
            b = ssa_band(avg)
            rows.append(
                {
                    "index": idx,
                    "id": cid,
                    "name": names.get(cid, f"Cluster {idx}"),
                    "avg_ssa": avg,
                    "ssa_tone": b[2],
                    "weakest_label": weak_label,
                    "weakest_score": weak,
                    "trainings": trainings,
                    "visits": visits,
                    "schools": len(c_ids),
                    "next_action": CDAnalyticsService._cluster_next(avg, bool(c_ids)),
                    "risk": b[0],
                }
            )
        rows.sort(key=lambda r: (r["avg_ssa"] is None, r["avg_ssa"] or 0))
        unclustered = School.objects.filter(
            id__in=cd.school_ref, cluster_status="unclustered"
        ).count()
        return {"rows": rows, "unclustered": unclustered}

    @staticmethod
    def _cluster_membership(cd, acts):
        """Cluster → set(school_ids). Every cluster that runs activity surfaces as a
        row; school membership is attached only where it genuinely exists (School
        .cluster_id survives, or an activity ties a school to a cluster). Most seed
        schools are 'unclustered', so many clusters honestly carry no SSA yet."""
        from apps.clusters.models import Cluster

        cluster_school = {}
        # Every operational cluster (has meetings/trainings) is a real row.
        for cid in (
            acts.exclude(cluster_id__isnull=True)
            .exclude(cluster_id="")
            .values_list("cluster_id", flat=True)
            .distinct()
        ):
            cluster_school.setdefault(cid, set())
        # Real school linkage where present.
        for cid, sid in (
            acts.exclude(cluster_id__isnull=True)
            .exclude(cluster_id="")
            .exclude(school_id__isnull=True)
            .values_list("cluster_id", "school_id")
        ):
            cluster_school.setdefault(cid, set()).add(sid)
        for sid, cid in (
            School.objects.filter(id__in=cd.school_ref)
            .exclude(cluster_id__isnull=True)
            .exclude(cluster_id="")
            .values_list("id", "cluster_id")
        ):
            cluster_school.setdefault(cid, set()).add(sid)
        from apps.core.scoping import id_list

        names = dict(
            Cluster.objects.filter(id__in=id_list(cluster_school.keys())).values_list(
                "id", "name"
            )
        )
        return names, cluster_school

    @staticmethod
    def _cluster_next(avg, has_schools=True):
        if not has_schools:
            return "Complete Clustering"
        if avg is None:
            return "Schedule SSA Collection"
        if avg < 40:
            return "Escalate — Recovery Plan"
        if avg < 60:
            return "Assign PL Follow-up"
        return "Monitor"

    # ── 7. Recommended actions ───────────────────────────────────────────────
    @staticmethod
    def recommended_actions(cd, acts, partner_rows=None, pl_rows=None):
        """`partner_rows`/`pl_rows`: pass the already-computed
        partner_performance()["rows"]/pl_oversight()["rows"] when the caller
        (get_dashboard) has already run them — avoids fully re-running those
        two expensive scans a second time just to derive two counts from
        them. Omit to compute fresh (e.g. a standalone caller)."""
        schools = School.objects.filter(id__in=cd.school_ref)
        no_ssa = schools.exclude(current_fy_ssa_status="done").count()
        latest, _ = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)

        # Batch-fetch once instead of ~2 queries per district (school-scoped
        # district list, one confirmed-SSA query, one leadership-score query
        # per record set) — grouped in Python instead of re-queried per district.
        low_lship_districts = 0
        if latest:
            school_district = dict(
                schools.exclude(district__isnull=True).values_list("id", "district_id")
            )
            record_district = {}
            for sid, rec_id in SsaRecord.objects.filter(
                school_id__in=cd.school_ref,
                verification_status="confirmed",
                fy=latest,
            ).values_list("school_id", "id"):
                did = school_district.get(sid)
                if did is not None:
                    record_district[rec_id] = did
            district_leadership_scores: dict = {}
            # One array, not 6,700 placeholders: the latest record of every
            # school in the country.
            from apps.core.scoping import id_list

            for rec_id, score in SsaScore.objects.filter(
                ssa_record_id__in=id_list(record_district.keys()),
                intervention="leadership",
            ).values_list("ssa_record_id", "score"):
                did = record_district.get(rec_id)
                if did is not None:
                    district_leadership_scores.setdefault(did, []).append(score)
            for scores in district_leadership_scores.values():
                vals = [s for s in scores if s is not None]
                if vals and _ssa_score(sum(vals) / len(vals)) < 5:
                    low_lship_districts += 1

        if partner_rows is None:
            partner_rows = CDAnalyticsService.partner_performance(cd, acts)["rows"]
        if pl_rows is None:
            pl_rows = CDAnalyticsService.pl_oversight(cd, acts)["rows"]
        partners_followup = sum(
            1
            for r in partner_rows
            if r["recommendation"]
            in ("Quality Review", "Capacity Review", "Put Under Review")
        )
        underperf_pl = sum(
            1 for r in pl_rows if r["risk"] in ("High Risk", "Critical Risk")
        )
        low_budget = 1 if CDAnalyticsService._budget_utilization(cd) < 50 else 0

        items = [
            {
                "issue": "Schools without SSA",
                "count": no_ssa,
                "severity": "danger",
                "owner": "PL",
                "link": "?drill=risk&issue=no_ssa",
            },
            {
                "issue": "Districts with low Leadership scores (<5.0/10)",
                "count": low_lship_districts,
                "severity": "warning",
                "owner": "PL",
                "link": "?drill=district_low_lship",
            },
            {
                "issue": "Partners needing follow-up",
                "count": partners_followup,
                "severity": "warning",
                "owner": "CD",
                "link": "?drill=partner",
            },
            {
                "issue": "Underperforming CCEO teams (Ach. <55%)",
                "count": underperf_pl,
                "severity": "warning",
                "owner": "PL",
                "link": "?drill=pl",
            },
            {
                "issue": "Budget risks & low utilization (<50%)",
                "count": low_budget,
                "severity": "info",
                "owner": "CD",
                "link": "?drill=budget",
            },
        ]
        return {"items": [i for i in items if i["count"]]}

    # ── 8. PL oversight summary ──────────────────────────────────────────────
    @staticmethod
    def pl_oversight(cd, acts):
        latest, _ = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        rows = []
        # Warm the per-request memos ONCE for every team before the per-lead
        # loop: each lead's roster is a different subset of the same people,
        # so resolving staff ids, users, profile ids and agreed areas inside
        # the loop cost four rounds of each (2026-09-06).
        pls = CDAnalyticsService._pls()
        teams = CDAnalyticsService._pl_cceos_batch(pls, cd)
        all_staff = {
            c["staff_id"]
            for members in teams.values()
            for c in members
            if c.get("staff_id")
        }
        all_user_ids = set(CDAnalyticsService._staff_user_ids(all_staff))
        all_user_ids |= {
            c["user_id"]
            for members in teams.values()
            for c in members
            if c.get("user_id")
        }
        # The lead is on their own team's roster below (`[pl.id, *cceos]`), so
        # warm the leads too — otherwise each one is fetched, attached and
        # has their agreed areas resolved inside the loop, four queries per
        # Program Lead (a8474571 added the lead to the roster; this did not
        # follow).
        all_user_ids |= {pl.id for pl in pls}
        if all_user_ids:
            from apps.accounts.models import attach_staff_profile_ids
            from apps.targets.my_targets import priority_target_areas_for_users

            roster = CDAnalyticsService._users_by_id(all_user_ids)
            attach_staff_profile_ids(roster)
            priority_target_areas_for_users(roster, cd.fy)
        # One roster-wide question before the per-lead loop: is ANY allocation
        # approved for these people (or their teams) this year? When none is,
        # every per-lead contract lookup below would return nothing after its
        # own handful of queries — a cost that grew with the number of
        # Program Leads (test_the_cost_does_not_grow_with_the_number_of_program_leads).
        CDAnalyticsService._resolve_contract_empty(cd, pls=pls, staff_ids=all_staff)
        # Three per-lead reads answered once for the whole country before the
        # loop (2026-09-24 A+ audit: a query per lead each, and a pass over
        # every activity in the country per lead):
        # - which of every team's schools have no SSA done this year, so each
        #   lead's count is an intersection rather than its own COUNT;
        # - every team member's advance totals, warming `_pl_budget_by_user`'s
        #   per-user memo, whose rows are per user whatever the batch;
        # - the country's activity rows in a backlog status, so each lead's
        #   backlog is counted over those rather than over every row.
        from apps.core.scoping import id_array

        _pending_statuses = {
            "returned_by_pl",
            "returned_by_ia",
            "salesforce_id_required",
            "awaiting_ia_verification",
        }
        lead_teams = [(pl, teams.get(pl.id, [])) for pl in pls]
        every_team_school = set()
        for _pl, members in lead_teams:
            for c in members:
                every_team_school |= c["school_ids"]
        ssa_not_done = (
            set(
                School.objects.filter(id__in=id_array(every_team_school))
                .exclude(current_fy_ssa_status="done")
                .values_list("id", flat=True)
            )
            if every_team_school
            else set()
        )
        CDAnalyticsService._pl_budget_by_user(
            cd.fy,
            [c["user_id"] for _pl, members in lead_teams for c in members],
        )
        backlog_rows = [
            row
            for row in CDAnalyticsService._activity_rows(cd, acts)
            if row[3] in _pending_statuses
        ]
        # Opened without the dashboard's primed series (the drilldown), each
        # lead's area rows pooled their team with a ledger rebuild and three
        # reads of their own — sixteen of each for a country, ~3 s. With no
        # allocation contract every lead takes that path, so the series is
        # read once for exactly the people those sixteen calls rebuilt.
        team_series = None
        if not cd.per_user_series and cd.contract_empty:
            from apps.targets.my_targets import per_user_monthly_series

            team_user_ids = {
                c["user_id"] for _pl, members in lead_teams for c in members
            } - {None, ""}
            if team_user_ids:
                team_series = per_user_monthly_series(
                    User.objects.filter(id__in=team_user_ids),
                    cd.fy,
                    areas=cd.areas,
                )
        for pl, cceos in lead_teams:
            all_school_ids = set()
            for c in cceos:
                all_school_ids |= c["school_ids"]
            # Same weighted validated-ledger math as the KPI strip's Overall
            # Target Achievement, pooled across this PL's team — so this
            # per-row table can never disagree with the KPI above it.
            pl_pct, pl_a, pl_t = CDAnalyticsService._weighted_achievement(
                cd.fy,
                cd.target_period,
                [pl.id, *[c["user_id"] for c in cceos if c["user_id"]]],
                [c["staff_id"] for c in cceos],
                principal=pl,
                areas=cd.areas or None,
                per_user_series=cd.per_user_series or None,
                contract_known_empty=bool(cd.contract_empty),
            )
            area_rows = CDAnalyticsService._area_achievement_rows(
                cd,
                [c["user_id"] for c in cceos if c["user_id"]],
                per_user_series=team_series,
            )
            schools_at_risk = len(all_school_ids & ssa_not_done)
            resp_ids = set()
            for c in cceos:
                resp_ids.add(c["staff_id"])
                if c["user_id"]:
                    resp_ids.add(c["user_id"])
            # `_team_rows(cd, acts, resp_ids, all_school_ids)` filtered to the
            # backlog statuses: the same rows, counted once each.
            backlog = sum(
                1
                for row in backlog_rows
                if row[2] in resp_ids or row[1] in all_school_ids
            )
            budget_util = CDAnalyticsService._pl_budget(cceos, cd.fy)
            risk = CDAnalyticsService._pl_risk(
                pl_pct, pl_t, schools_at_risk, len(all_school_ids), backlog
            )
            rows.append(
                {
                    "id": pl.id,
                    "name": pl.name,
                    "cceos": len(cceos),
                    "target_pct": pl_pct,
                    # Same split as the CD dashboard — four delivery counts in
                    # the badge cell, the story count in its own column, so a
                    # fifth badge cannot wrap under the fourth.
                    "areas": [a for a in area_rows if a["key"] != "mscs"],
                    "mscs": next((a for a in area_rows if a["key"] == "mscs"), None),
                    "schools_at_risk": schools_at_risk,
                    "budget_util": budget_util,
                    "backlog": backlog,
                    "risk": risk[0],
                    "risk_tone": risk[1],
                }
            )
        rows.sort(key=lambda r: r["target_pct"])
        return {"rows": rows}

    @staticmethod
    def _pl_budget(cceos, fy):
        uids = [c["user_id"] for c in cceos if c["user_id"]]
        if not uids:
            return 0
        per_user = CDAnalyticsService._pl_budget_by_user(fy, uids)
        requested = sum(r for r, _ in per_user.values())
        disbursed = sum(d for _, d in per_user.values())
        return _pct(disbursed, requested)

    @staticmethod
    def _pl_risk(pct, target_total, schools_at_risk, n_schools, backlog):
        score = 0
        if target_total and pct < 40:
            score += 2
        elif target_total and pct < 55:
            score += 1
        if n_schools and schools_at_risk / max(1, n_schools) > 0.6:
            score += 2
        elif n_schools and schools_at_risk / max(1, n_schools) > 0.3:
            score += 1
        if backlog >= 10:
            score += 1
        if score >= 4:
            return ("Critical Risk", "danger")
        if score >= 2:
            return ("High Risk", "warning")
        if score >= 1:
            return ("Medium Risk", "amber")
        return ("Low Risk", "success")

    # ── 9. CCEO snapshot ─────────────────────────────────────────────────────
    @staticmethod
    def cceo_snapshot(cd, acts):
        from collections import defaultdict

        latest, prev = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        pls = CDAnalyticsService._pls()
        pl_cceos = {pl.id: CDAnalyticsService._pl_cceos(pl, cd) for pl in pls}
        overdue_statuses = (
            "scheduled",
            "in_progress",
            "completion_started",
            "rescheduled",
        )
        today = date.today()

        # Bulk activity lookup — one query regardless of CCEO count, indexed
        # by both membership predicates (responsible staff, assigned school)
        # so each CCEO's matching set is built in Python, not a DB filter.
        staff_to_ids = defaultdict(set)
        school_to_ids = defaultdict(set)
        activity_info = {}
        for a in acts.values(
            "id", "responsible_staff_id", "school_id", "status", "planned_date"
        ):
            aid = a["id"]
            activity_info[aid] = a
            if a["responsible_staff_id"]:
                staff_to_ids[a["responsible_staff_id"]].add(aid)
            if a["school_id"]:
                school_to_ids[a["school_id"]].add(aid)

        # Bulk verified-SSA cycle scores for every school assigned to any
        # CCEO — two queries total instead of two per CCEO. Grouped by
        # school (not collapsed) so the per-CCEO average exactly replicates
        # the prior per-CCEO Avg() aggregate.
        all_school_ids = set()
        for cceos in pl_cceos.values():
            for c in cceos:
                all_school_ids |= c["school_ids"]
        cur_by_school = defaultdict(list)
        old_by_school = defaultdict(list)
        if latest and prev and all_school_ids:
            from apps.core.scoping import id_array

            # One array parameter: every CCEO's schools is the country, and
            # compiling a placeholder per id cost more than the reads.
            school_array = id_array(all_school_ids)
            for sid, sc in SsaRecord.objects.filter(
                school_id__in=school_array, verification_status="confirmed", fy=latest
            ).values_list("school_id", "average_score"):
                cur_by_school[sid].append(sc)
            for sid, sc in SsaRecord.objects.filter(
                school_id__in=school_array, verification_status="confirmed", fy=prev
            ).values_list("school_id", "average_score"):
                old_by_school[sid].append(sc)

        rows = []
        for pl in pls:
            for c in pl_cceos[pl.id]:
                ids = {c["staff_id"]}
                if c["user_id"]:
                    ids.add(c["user_id"])
                matching_ids = set()
                for sid in ids:
                    matching_ids |= staff_to_ids.get(sid, set())
                for schid in c["school_ids"]:
                    matching_ids |= school_to_ids.get(schid, set())

                done = sum(
                    1
                    for aid in matching_ids
                    if activity_info[aid]["status"] in COMPLETED_STATUSES
                )
                overdue = sum(
                    1
                    for aid in matching_ids
                    if activity_info[aid]["planned_date"] is not None
                    and activity_info[aid]["planned_date"] < today
                    and activity_info[aid]["status"] in overdue_statuses
                )

                ssa_improve = None
                if latest and prev and c["school_ids"]:
                    cur_vals = [
                        v
                        for schid in c["school_ids"]
                        for v in cur_by_school.get(schid, [])
                    ]
                    old_vals = [
                        v
                        for schid in c["school_ids"]
                        for v in old_by_school.get(schid, [])
                    ]
                    cur = sum(cur_vals) / len(cur_vals) if cur_vals else None
                    old = sum(old_vals) / len(old_vals) if old_vals else None
                    if cur is not None and old is not None:
                        ssa_improve = round(cur - old, 1)
                risk = "danger" if overdue >= 4 else ("amber" if overdue else "success")
                rows.append(
                    {
                        "staff_id": c["staff_id"],
                        "name": c["name"],
                        "initials": _initials(c["name"]),
                        "schools": len(c["school_ids"]),
                        "completed": done,
                        "ssa_improve": ssa_improve,
                        "overdue": overdue,
                        "owner_pl": pl.name,
                        "risk_tone": risk,
                    }
                )
        rows.sort(key=lambda r: (-r["overdue"], -r["completed"]))
        return {"rows": rows[:12], "total": len(rows)}

    # ── 10. Impact summary ───────────────────────────────────────────────────
    @staticmethod
    def impact_summary(cd, acts):
        completed = acts.filter(status__in=COMPLETED_STATUSES)
        reached = set(
            completed.exclude(school_id__isnull=True).values_list(
                "school_id", flat=True
            )
        )
        students = (
            School.objects.filter(id__in=reached).aggregate(s=Sum("enrollment"))["s"]
            or 0
        )
        teachers = (
            completed.filter(activity_type__in=TRAINING_TYPES).aggregate(
                s=Sum("teachers_attended")
            )["s"]
            or 0
        )
        leaders = (
            completed.filter(activity_type__in=TRAINING_TYPES).aggregate(
                s=Sum("leaders_attended")
            )["s"]
            or 0
        )
        improved, champions = CDAnalyticsService._improved_and_champions(cd)
        return {
            "students_impacted": int(students),
            "teachers_trained": int(teachers),
            "leaders_trained": int(leaders),
            "schools_improved": improved,
            "champion_candidates": champions,
        }

    @staticmethod
    def _improved_and_champions(cd):
        latest, prev = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        if not latest:
            return 0, 0
        cur = dict(
            SsaRecord.objects.filter(
                school_id__in=cd.school_ref, verification_status="confirmed", fy=latest
            ).values_list("school_id", "average_score")
        )
        improved = 0
        if prev:
            old = dict(
                SsaRecord.objects.filter(
                    school_id__in=cd.school_ref,
                    verification_status="confirmed",
                    fy=prev,
                ).values_list("school_id", "average_score")
            )
            for sid, sc in cur.items():
                if (
                    sid in old
                    and sc is not None
                    and old[sid] is not None
                    and sc > old[sid]
                ):
                    improved += 1
        # Champion candidates: latest avg >= 8.0 and positive delta.
        champions = 0
        old = (
            dict(
                SsaRecord.objects.filter(
                    school_id__in=cd.school_ref,
                    verification_status="confirmed",
                    fy=prev,
                ).values_list("school_id", "average_score")
            )
            if prev
            else {}
        )
        for sid, sc in cur.items():
            if (
                sc is not None
                and sc >= 8.0
                and (sid not in old or old[sid] is None or sc >= old[sid])
            ):
                champions += 1
        return improved, champions

    # ── 11. Regional summary ─────────────────────────────────────────────────
    @staticmethod
    def regional_summary(cd):
        from apps.geography.models import Region

        latest, prev = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        schools = School.objects.filter(id__in=cd.school_ref)
        region_ids = list(
            schools.exclude(region__isnull=True)
            .order_by("region_id")
            .values_list("region_id", flat=True)
            .distinct()
        )
        names = dict(Region.objects.filter(id__in=region_ids).values_list("id", "name"))

        # Batch-fetch once instead of ~5 queries per region (this also fixed
        # a pre-existing bug: "cur" was recomputed via a 4th, wholly redundant
        # query identical to "avg" above it). School->region/district maps,
        # both FY cycles' confirmed SSA records in one query, grouped in Python.
        school_region = dict(
            schools.exclude(region__isnull=True).values_list("id", "region_id")
        )
        district_by_region: dict = {}
        for sid, did in schools.exclude(district__isnull=True).values_list(
            "id", "district_id"
        ):
            rid = school_region.get(sid)
            if rid is not None:
                district_by_region.setdefault(rid, set()).add(did)

        region_scores: dict = {}  # (region_id, fy) -> [average_score, ...]
        if latest:
            fys = [latest] if not prev else [latest, prev]
            for sid, fy, score in SsaRecord.objects.filter(
                school_id__in=cd.school_ref,
                verification_status="confirmed",
                fy__in=fys,
            ).values_list("school_id", "fy", "average_score"):
                rid = school_region.get(sid)
                if rid is not None:
                    region_scores.setdefault((rid, fy), []).append(score)

        def _mean(values):
            values = [v for v in values if v is not None]
            return (sum(values) / len(values)) if values else None

        rows = []
        for rid in region_ids:
            avg = trend = None
            if latest:
                avg = _ssa_score(_mean(region_scores.get((rid, latest), [])))
                if prev:
                    cur = _mean(region_scores.get((rid, latest), []))
                    old = _mean(region_scores.get((rid, prev), []))
                    if cur is not None and old is not None:
                        trend = round(cur - old, 1)
            n_districts = len(district_by_region.get(rid, set()))
            rows.append(
                {
                    "id": rid,
                    "name": names.get(rid, "Region"),
                    "avg_ssa": avg,
                    "avg_tone": ssa_band(avg)[2],
                    "districts": n_districts,
                    "trend": trend,
                }
            )
        rows.sort(key=lambda r: (r["avg_ssa"] is None, -(r["avg_ssa"] or 0)))
        return {"rows": rows, "latest_fy": latest, "prev_fy": prev}

    # ── 12. Budget & finance health ──────────────────────────────────────────
    @staticmethod
    def budget_finance_health(cd):
        """Country finance health from the real activity-advance pipeline
        (AdvanceRequest → cost lines). Utilization = disbursed / requested."""
        qs = CDAnalyticsService._advance_qs(cd)

        def amt(field_name, statuses=None):
            q = qs.filter(status__in=statuses) if statuses else qs
            return int(q.aggregate(s=Sum(field_name))["s"] or 0)

        requested = amt("amount")
        pending = amt("amount", list(FINANCE_PENDING_STATUSES))
        confirmed = amt("amount", list(FINANCE_CONFIRMED_STATUSES))
        disbursed = amt("disbursed_amount", list(FINANCE_DISBURSED_STATUSES))
        accounted = amt("accounted_amount", list(FINANCE_ACCOUNTED_STATUSES))
        returned = amt("returned_amount")

        # Quarterly disbursement trend for the tabbed line chart.
        quarter_labels, quarter_vals = [], []
        for q in ("Q1", "Q2", "Q3", "Q4"):
            quarter_labels.append(q)
            quarter_vals.append(
                int(qs.filter(activity__quarter=q).aggregate(s=Sum("amount"))["s"] or 0)
            )

        return {
            "utilization_pct": _pct(disbursed, requested),
            "requested": requested,
            "disbursed": disbursed,
            "accounted": accounted,
            "quarter_labels": quarter_labels,
            "quarter_vals": quarter_vals,
            "statuses": [
                {"label": "Requested (pipeline)", "amount": requested, "tone": "info"},
                {"label": "Pending Confirmation", "amount": pending, "tone": "warning"},
                {"label": "Confirmed for Advance", "amount": confirmed, "tone": "info"},
                {"label": "Disbursed", "amount": disbursed, "tone": "success"},
                {"label": "Accounted", "amount": accounted, "tone": "success"},
                {"label": "Returned", "amount": returned, "tone": "danger"},
            ],
        }

    # ── 13. Operational risk ─────────────────────────────────────────────────
    @staticmethod
    def operational_risk(cd, acts):
        schools = School.objects.filter(id__in=cd.school_ref)
        completed = acts.filter(status__in=COMPLETED_STATUSES)
        latest, _ = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        date.today()

        no_ssa = schools.exclude(current_fy_ssa_status="done").count()
        visited = set(
            completed.filter(activity_type__in=VISIT_TYPES)
            .exclude(school_id__isnull=True)
            .values_list("school_id", flat=True)
        )
        trained = set(
            completed.filter(activity_type__in=TRAINING_TYPES)
            .exclude(school_id__isnull=True)
            .values_list("school_id", flat=True)
        )
        all_ids = set(schools.values_list("id", flat=True))
        no_visit = len(all_ids - visited)
        no_training = len(all_ids - trained)
        low_ssa = 0
        if latest:
            low_ssa = (
                SsaRecord.objects.filter(
                    school_id__in=cd.school_ref,
                    verification_status="confirmed",
                    fy=latest,
                    average_score__lt=5.0,
                )
                .values("school_id")
                .distinct()
                .count()
            )
        evidence_pending = (
            acts.filter(
                status__in=COMPLETED_STATUSES,
                activity_type__in=VISIT_TYPES + TRAINING_TYPES,
            )
            .exclude(evidence_status="accepted")
            .count()
        )
        ia_pending = acts.filter(status="awaiting_ia_verification").count()
        finance_pending = (
            acts.filter(
                advance_requests__status__in=["disbursed", "accountability_pending"]
            )
            .exclude(status__in=COMPLETED_STATUSES)
            .distinct()
            .count()
        )
        # Program proof vs money proof — never merged (mandate: Activity SF ID
        # is program evidence; the NetSuite code closes accountability).
        sf_id_pending = (
            acts.filter(
                status__in=COMPLETED_STATUSES,
                activity_type__in=VISIT_TYPES + TRAINING_TYPES + CLUSTER_MEETING_TYPES,
            )
            .filter(
                Q(salesforce_activity_id__isnull=True) | Q(salesforce_activity_id="")
            )
            .count()
        )
        from apps.fund_requests.models import AdvanceRequest as _Adv

        accountability_pending = _Adv.objects.filter(
            fy=cd.fy,
            status__in=["disbursed", "accountability_pending"],
            accounted_amount=0,
        ).count()

        def card(label, count, tone, aging="", link=""):
            return {
                "label": label,
                "count": count,
                "tone": tone,
                "aging": aging,
                "link": link,
            }

        return [
            card("No SSA Schools", no_ssa, "danger", "", "?drill=risk&issue=no_ssa"),
            card(
                "No Visit",
                no_visit,
                "warning",
                "60+ days",
                "?drill=risk&issue=no_visit",
            ),
            card(
                "No Training",
                no_training,
                "warning",
                "90+ days",
                "?drill=risk&issue=no_training",
            ),
            card(
                "Low SSA (<5.0/10)",
                low_ssa,
                "warning",
                "",
                "?drill=risk&issue=low_ssa",
            ),
            card(
                "Evidence Pending",
                evidence_pending,
                "info",
                "",
                "?drill=risk&issue=evidence",
            ),
            card(
                "Activity SF ID Pending",
                sf_id_pending,
                "warning",
                "7+ days",
                "?drill=risk&issue=sf_id",
            ),
            card(
                "Verification Pending",
                ia_pending,
                "info",
                "30+ days",
                "?drill=risk&issue=ia",
            ),
            # These two previously pointed at the generic budget drill, which
            # showed finance totals rather than the stalled work the card
            # counted. They now open their own rows.
            card(
                "Finance Pending",
                finance_pending,
                "info",
                "",
                "?drill=risk&issue=finance",
            ),
            card(
                "Accountability Pending",
                accountability_pending,
                "info",
                "14+ days",
                "?drill=risk&issue=accountability",
            ),
        ]

    # ── filter options ───────────────────────────────────────────────────────
    @staticmethod
    def filter_options(cd):
        from apps.core.fy import fy_options
        from apps.core.scoping import id_list as _id_list
        from apps.geography.models import District
        from apps.clusters.models import Cluster
        from apps.partners.models import Partner

        schools = active_schools()
        district_ids = list(
            schools.exclude(district__isnull=True)
            .order_by("district_id")
            .values_list("district_id", flat=True)
            .distinct()
        )
        cluster_ids = list(
            schools.exclude(cluster_id__isnull=True)
            .exclude(cluster_id="")
            .order_by("cluster_id")
            .values_list("cluster_id", flat=True)
            .distinct()
        )
        return {
            "fy_options": fy_options(),
            "quarters": ["Q1", "Q2", "Q3", "Q4"],
            "pls": [{"id": p.id, "name": p.name} for p in CDAnalyticsService._pls()],
            "regions": list(
                __import__("apps.geography.models", fromlist=["Region"])
                .Region.objects.filter(
                    id__in=schools.exclude(region__isnull=True)
                    .values_list("region_id", flat=True)
                    .distinct()
                )
                .values("id", "name")
                .order_by("name")
            ),
            "districts": list(
                District.objects.filter(id__in=district_ids)
                .values("id", "name")
                .order_by("name")
            ),
            "clusters": list(
                Cluster.objects.filter(id__in=_id_list(cluster_ids))
                .values("id", "name")
                .order_by("name")
            ),
            "partners": list(
                Partner.objects.all().values("id", "name").order_by("name")
            ),
            "activity_types": [
                ("school_visit", "School Visits"),
                ("training", "Trainings"),
                ("cluster_meeting", "Cluster Meetings"),
                ("partner_activity", "Partner"),
            ],
        }

    # ── Export ───────────────────────────────────────────────────────────────
    @staticmethod
    def export_rows(user, fy=None, quarter=None, month=None, filters=None):
        """PL-oversight roster for CSV export (read-only)."""
        fy = fy or get_operational_fy()
        cd = resolve_cd_scope(
            fy, quarter, month, filters or {}, country=country_for(user)
        )
        acts = _country_activities(cd)
        _prime_target_series(cd)
        return CDAnalyticsService.pl_oversight(cd, acts)["rows"]

    # ── Leadership To-Dos (derived live — oversight workflows only) ───────────
    @staticmethod
    def cd_todos(user, fy=None, quarter=None, month=None, filters=None) -> list[dict]:
        """Country oversight signals surfaced as CD leadership To-Dos, derived
        live from state (no storage; auto-close when the state resolves). Every
        To-Do routes to an oversight workflow — never field execution."""
        fy = fy or get_operational_fy()
        cd = resolve_cd_scope(
            fy, quarter, month, filters or {}, country=country_for(user)
        )
        acts = _country_activities(cd)
        # Prime the per-user target series once for the whole roster.
        #
        # `pl_oversight` below asks `_weighted_achievement` for one subset per
        # Program Lead. Given a primed series it pools those subsets in Python;
        # without one it re-fetches the ledger per PL, so the cost of the To-Do
        # page grew with the size of the country's PL bench. Every other caller
        # of pl_oversight (get_dashboard, export_rows) already primes -- this
        # one was simply missed, which is why /todos measured 501 queries and
        # breached its latency budget while the analytics page did not.
        _prime_target_series(cd)
        todos = []

        # High/critical-risk PL teams → request a recovery plan.
        for r in CDAnalyticsService.pl_oversight(cd, acts)["rows"]:
            if r["risk"] in ("High Risk", "Critical Risk"):
                todos.append(
                    {
                        "id": f"cd-recovery-{r['id']}",
                        "title": "Request Recovery Plan from PL",
                        "description": f"{r['name']}'s team is {r['risk']} — {r['schools_at_risk']} schools at risk.",
                        "category": "PL Oversight",
                        "priority": "high",
                        "owner": "PL",
                        "action_label": "Review PL",
                        "action_url": f"/staff/{r['id']}",
                    }
                )

        # Recommended actions → leadership To-Dos (owner CD or PL).
        for a in CDAnalyticsService.recommended_actions(cd, acts)["items"]:
            todos.append(
                {
                    "id": f"cd-rec-{a['issue'][:20]}",
                    "title": a["issue"],
                    "description": f"{a['count']} flagged — responsible: {a['owner']}.",
                    "category": "Recommended Action",
                    "priority": "high" if a["severity"] == "danger" else "medium",
                    "owner": a["owner"],
                    "action_label": "Review",
                    "action_url": f"/analytics/country-director/drilldown{a['link']}&fy={fy}",
                }
            )

        # Weekly fund requests escalated to the CD → approve.
        from apps.fund_requests.models import WeeklyFundRequest

        awaiting = WeeklyFundRequest.objects.filter(
            fy=fy, status="submitted_to_cd"
        ).count()
        if awaiting:
            todos.append(
                {
                    "id": "cd-weekly-approve",
                    "title": "Approve PL Weekly Fund Request",
                    "description": f"{awaiting} weekly fund request(s) awaiting your approval.",
                    "category": "Finance",
                    "priority": "high",
                    "owner": "CD",
                    "action_label": "Open Approvals",
                    "action_url": "/fund-requests/weekly",
                }
            )

        # Country budget under-utilization → review.
        if CDAnalyticsService._budget_utilization(cd) < 50:
            todos.append(
                {
                    "id": "cd-budget-util",
                    "title": "Review Budget Underutilization",
                    "description": "Country disbursement is below 50% of the requested pipeline.",
                    "category": "Finance",
                    "priority": "medium",
                    "owner": "CD",
                    "action_label": "Review Budget",
                    "action_url": "/budget",
                }
            )
        return todos[:8]

    # ── Drill-downs (oversight-only — never field execution) ─────────────────
    #
    # Every drawer is a read/oversight view. CD actions surfaced here route to
    # oversight workflows only (view / recommend / assign-follow-up-to-PL /
    # message / escalate / review-budget). No drawer ever exposes schedule-visit,
    # start-activity, upload-evidence or enter-SF-ID actions.
    # Every oversight action carries the surface that performs it. These were
    # previously bare label strings with nothing behind them — a cockpit full
    # of buttons that did nothing, including "Escalate to RVP", for which no
    # mechanism existed anywhere in the platform until the escalation channel
    # was built. An action with no destination does not belong in this list.
    _OVERSIGHT_ACTIONS = {
        "pl": [
            {"label": "Review Team Targets", "href": "/team-targets/"},
            {"label": "Request Recovery Plan", "href": "/team-targets/"},
            {"label": "Flag to Program Lead", "href": "/quality-checks"},
            {"label": "Message PL", "href": "/messages"},
            {"label": "Review General Budget", "href": "/country-budget/"},
        ],
        "cceo": [
            {"label": "View Performance", "href": "/team-targets/"},
            {"label": "Flag to Program Lead", "href": "/quality-checks"},
            {"label": "Message Owner PL", "href": "/messages"},
        ],
        "district": [
            {"label": "Flag to Program Lead", "href": "/quality-checks"},
            {"label": "Country Profile SSA", "href": "/country-profile?tab=ssa"},
            {"label": "Send Message", "href": "/messages"},
        ],
        "region": [
            {"label": "Country Profile SSA", "href": "/country-profile?tab=ssa"},
            {"label": "Flag to Program Lead", "href": "/quality-checks"},
            {"label": "Escalate to RVP", "href": "/escalations"},
        ],
        "partner": [
            {"label": "Review Partner", "href": "/partners"},
            {"label": "Flag to Program Lead", "href": "/quality-checks"},
            {"label": "Escalate to RVP", "href": "/escalations"},
        ],
        "cluster": [
            {"label": "Flag to Program Lead", "href": "/quality-checks"},
            {"label": "Country Profile SSA", "href": "/country-profile?tab=ssa"},
        ],
        "risk": [
            {"label": "Flag to Program Lead", "href": "/quality-checks"},
            {"label": "Request Recovery Plan", "href": "/team-targets/"},
            {"label": "Send Message", "href": "/messages"},
        ],
        "budget": [
            {"label": "Review General Budget", "href": "/country-budget/"},
            {"label": "Update Cost Catalogue", "href": "/cost-settings"},
            {"label": "Escalate to RVP", "href": "/escalations"},
        ],
        "ssa": [
            {"label": "Flag to Program Lead", "href": "/quality-checks"},
            {"label": "Country Profile SSA", "href": "/country-profile?tab=ssa"},
        ],
    }

    @staticmethod
    def drilldown(user, drill, params, fy=None, quarter=None, month=None, filters=None):
        """A drawer whose actions know what they are about.

        The action chips used to be static hrefs — "Flag to Program Lead"
        opened an empty flag form, "Escalate to RVP" an empty escalation —
        so the director re-typed the entity they had just drilled into. Each
        chip now carries the entity (and, for a Program Lead, the assignee)
        into the form it opens.
        """
        payload = CDAnalyticsService._drilldown_raw(
            user, drill, params, fy=fy, quarter=quarter, month=month, filters=filters
        )
        entity_id = str(
            params.get("id") or params.get("issue") or params.get("intervention") or ""
        )
        title = str(payload.get("title") or "")
        payload["actions"] = [
            CDAnalyticsService._contextual_action(a, drill, entity_id, title)
            for a in payload.get("actions", [])
        ]
        return payload

    @staticmethod
    def _contextual_action(
        action: dict, drill: str, entity_id: str, title: str
    ) -> dict:
        from urllib.parse import urlencode

        href = action.get("href", "")
        scope = {"scope_type": drill, "scope_id": entity_id, "scope_name": title}
        if href == "/quality-checks":
            params = dict(scope)
            if drill == "pl" and entity_id:
                params["assign_to"] = entity_id
            return {**action, "href": f"/quality-checks?{urlencode(params)}"}
        if href == "/escalations":
            params = {**scope, "subject": title[:120]}
            return {**action, "href": f"/escalations?{urlencode(params)}"}
        return action

    @staticmethod
    def _drilldown_raw(
        user, drill, params, fy=None, quarter=None, month=None, filters=None
    ):
        fy = fy or get_operational_fy()
        cd = resolve_cd_scope(
            fy, quarter, month, filters or {}, country=country_for(user)
        )
        acts = _country_activities(cd)
        actions = CDAnalyticsService._OVERSIGHT_ACTIONS.get(
            drill,
            [
                {"label": "Flag to Program Lead", "href": "/quality-checks"},
                {"label": "Send Message", "href": "/messages"},
            ],
        )
        # Echo the full filter context so drawers never lose FY/quarter/month/
        # PL/district/partner selections when opened or closed.
        base = {
            "actions": actions,
            "oversight_only": True,
            "fy": fy,
            "quarter": quarter,
            "month": month,
            "filters": filters or {},
        }

        if drill == "pl":
            # Target math is read here — refresh so a drilldown opened
            # without a preceding full dashboard load never shows stale credit.
            _prime_target_series(cd)
            return {**base, **CDAnalyticsService._drill_pl(cd, acts, params.get("id"))}
        if drill == "cceo":
            return {
                **base,
                **CDAnalyticsService._drill_cceo(cd, acts, params.get("id")),
            }
        if drill == "district":
            return {
                **base,
                **CDAnalyticsService._drill_district(cd, acts, params.get("id")),
            }
        if drill == "region":
            return {
                **base,
                **CDAnalyticsService._drill_region(cd, acts, params.get("id")),
            }
        if drill == "partner":
            return {
                **base,
                **CDAnalyticsService._drill_partner(cd, acts, params.get("id")),
            }
        if drill == "cluster":
            return {
                **base,
                **CDAnalyticsService._drill_cluster(cd, acts, params.get("id")),
            }
        if drill == "ssa":
            return {
                **base,
                **CDAnalyticsService._drill_ssa(cd, params.get("intervention")),
            }
        if drill == "budget":
            return {
                **base,
                "title": "Budget & Finance Health",
                "subtitle": "Country activity-advance pipeline",
                "finance": CDAnalyticsService.budget_finance_health(cd),
                "kind": "budget",
            }
        if drill == "risk":
            return {
                **base,
                **CDAnalyticsService._drill_risk(cd, acts, params.get("issue")),
            }
        # KPI / generic fallback — country oversight summary.
        return {
            **base,
            "title": "Country Oversight",
            "subtitle": "Leadership summary",
            "kind": "generic",
            "rows": CDAnalyticsService.pl_oversight(cd, acts)["rows"],
        }

    @staticmethod
    def _drill_pl(cd, acts, pl_id):
        pl = User.objects.filter(id=pl_id).first()
        if not pl:
            return {"title": "PL", "subtitle": "Not found", "kind": "pl", "cceos": []}
        cceos = CDAnalyticsService._pl_cceos(pl, cd)
        acts.filter(status__in=COMPLETED_STATUSES)
        latest, prev = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        rows = []
        all_school_ids = set()
        for c in cceos:
            all_school_ids |= c["school_ids"]
            ids = {c["staff_id"]}
            if c["user_id"]:
                ids.add(c["user_id"])
            c_acts = acts.filter(
                Q(responsible_staff_id__in=ids) | Q(school_id__in=c["school_ids"])
            )
            pct, a, t = CDAnalyticsService._weighted_achievement(
                cd.fy,
                cd.target_period,
                [c["user_id"]] if c["user_id"] else [],
                [c["staff_id"]],
                areas=cd.areas or None,
                per_user_series=cd.per_user_series or None,
            )
            rows.append(
                {
                    "name": c["name"],
                    "schools": len(c["school_ids"]),
                    "planned": c_acts.count(),
                    "completed": c_acts.filter(status__in=COMPLETED_STATUSES).count(),
                    "verified": c_acts.filter(status__in=VERIFIED_STATUSES).count(),
                    "target_pct": pct,
                    "areas": CDAnalyticsService._area_achievement_rows(
                        cd, [c["user_id"]] if c["user_id"] else []
                    ),
                }
            )
        at_risk = (
            School.objects.filter(id__in=all_school_ids)
            .exclude(current_fy_ssa_status="done")
            .count()
        )
        ssa_improve = None
        if latest and prev and all_school_ids:
            cur = SsaRecord.objects.filter(
                school_id__in=all_school_ids, verification_status="confirmed", fy=latest
            ).aggregate(a=Avg("average_score"))["a"]
            old = SsaRecord.objects.filter(
                school_id__in=all_school_ids, verification_status="confirmed", fy=prev
            ).aggregate(a=Avg("average_score"))["a"]
            if cur is not None and old is not None:
                ssa_improve = round(cur - old, 1)
        return {
            "title": pl.name,
            "subtitle": "PL performance — oversight view",
            "kind": "pl",
            "cceos": rows,
            "schools": len(all_school_ids),
            "schools_at_risk": at_risk,
            "budget_util": CDAnalyticsService._pl_budget(cceos, cd.fy),
            "ssa_improve": ssa_improve,
            "recommended": "Request recovery plan"
            if at_risk > len(all_school_ids) * 0.5
            else "Monitor & support",
        }

    @staticmethod
    def _drill_cceo(cd, acts, staff_id):
        sp = StaffProfile.objects.filter(id=staff_id).select_related("user").first()
        name = sp.user.name if sp and sp.user else "CCEO"
        ids = {staff_id}
        if sp and sp.user_id:
            ids.add(sp.user_id)
        school_ids = set(
            StaffSchoolAssignment.objects.filter(staff_id=staff_id).values_list(
                "school_id", flat=True
            )
        ) & set(cd.school_ids)
        c_acts = acts.filter(
            Q(responsible_staff_id__in=ids) | Q(school_id__in=school_ids)
        )
        rows = [
            {
                "type": _INTERVENTION_LABELS.get(
                    r["activity_type"], (r["activity_type"], "")
                )[0]
                if False
                else r["activity_type"],
                "count": r["n"],
            }
            for r in c_acts.values("activity_type")
            .annotate(n=Count("id"))
            .order_by("-n")
        ]
        return {
            "title": name,
            "subtitle": "CCEO performance — read-only",
            "kind": "cceo",
            "schools": len(school_ids),
            "completed": c_acts.filter(status__in=COMPLETED_STATUSES).count(),
            "activity_rows": rows,
        }

    @staticmethod
    def _drill_district(cd, acts, district_id):
        from apps.geography.models import District

        d = District.objects.filter(id=district_id).first()
        d_school_ids = list(
            School.objects.filter(
                id__in=cd.school_ref, district_id=district_id
            ).values_list("id", flat=True)
        )
        latest, _ = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        cells = []
        if latest:
            rids = list(
                SsaRecord.objects.filter(
                    school_id__in=d_school_ids,
                    verification_status="confirmed",
                    fy=latest,
                ).values_list("id", flat=True)
            )
            by = {
                r["intervention"]: r["a"]
                for r in SsaScore.objects.filter(ssa_record_id__in=rids)
                .values("intervention")
                .annotate(a=Avg("score"))
            }
            for v, label, code in SSA_INTERVENTIONS:
                score = _ssa_score(by.get(v))
                cells.append(
                    {
                        "label": label,
                        "score": score,
                        "bar_pct": _ssa_bar_pct(score),
                        "tone": ssa_band(score)[2],
                    }
                )
        at_risk = (
            School.objects.filter(id__in=d_school_ids)
            .exclude(current_fy_ssa_status="done")
            .count()
        )
        return {
            "title": (d.name if d else "District"),
            "subtitle": "District performance — oversight view",
            "kind": "district",
            "schools": len(d_school_ids),
            "schools_at_risk": at_risk,
            "cells": cells,
        }

    @staticmethod
    def _drill_region(cd, acts, region_id):
        from apps.geography.models import Region

        r = Region.objects.filter(id=region_id).first()
        r_school_ids = list(
            School.objects.filter(
                id__in=cd.school_ref, region_id=region_id
            ).values_list("id", flat=True)
        )
        latest, prev = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        avg = (
            _ssa_score(
                SsaRecord.objects.filter(
                    school_id__in=r_school_ids,
                    verification_status="confirmed",
                    fy=latest,
                ).aggregate(a=Avg("average_score"))["a"]
            )
            if latest
            else None
        )
        districts = list(
            School.objects.filter(id__in=r_school_ids)
            .exclude(district__isnull=True)
            .values("district__name")
            .annotate(n=Count("id"))
            .order_by("-n")
        )
        return {
            "title": (r.name if r else "Region"),
            "subtitle": "Regional drill-down — oversight view",
            "kind": "region",
            "schools": len(r_school_ids),
            "avg_ssa": avg,
            "districts": [
                {"name": x["district__name"], "schools": x["n"]} for x in districts
            ],
        }

    @staticmethod
    def _drill_partner(cd, acts, partner_id):
        from apps.partners.models import Partner

        rows = CDAnalyticsService.partner_performance(cd, acts)["rows"]
        row = next((r for r in rows if r["id"] == partner_id), None)
        p = Partner.objects.filter(id=partner_id).first()
        return {
            "title": (p.name if p else "Partner"),
            "subtitle": "Partner impact — recommendation review",
            "kind": "partner",
            "detail": row,
        }

    @staticmethod
    def _drill_cluster(cd, acts, cluster_id):
        from apps.clusters.models import Cluster

        _, cluster_school = CDAnalyticsService._cluster_membership(cd, acts)
        c_ids = list(cluster_school.get(cluster_id, set()))
        latest, _ = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        cells = []
        if latest and c_ids:
            rids = list(
                SsaRecord.objects.filter(
                    school_id__in=c_ids, verification_status="confirmed", fy=latest
                ).values_list("id", flat=True)
            )
            by = {
                r["intervention"]: r["a"]
                for r in SsaScore.objects.filter(ssa_record_id__in=rids)
                .values("intervention")
                .annotate(a=Avg("score"))
            }
            for v, label, code in SSA_INTERVENTIONS:
                score = _ssa_score(by.get(v))
                cells.append(
                    {
                        "label": label,
                        "score": score,
                        "bar_pct": _ssa_bar_pct(score),
                        "tone": ssa_band(score)[2],
                    }
                )
        c = Cluster.objects.filter(id=cluster_id).first()
        c_acts = acts.filter(cluster_id=cluster_id)
        return {
            "title": (c.name if c else "Cluster"),
            "subtitle": "Cluster SSA & activity — oversight view",
            "kind": "cluster",
            "schools": len(c_ids),
            "cells": cells,
            "trainings": c_acts.filter(
                activity_type__in=TRAINING_TYPES + CLUSTER_MEETING_TYPES,
                status__in=COMPLETED_STATUSES,
            ).count(),
            "visits": c_acts.filter(
                activity_type__in=VISIT_TYPES, status__in=COMPLETED_STATUSES
            ).count(),
        }

    @staticmethod
    def _drill_ssa(cd, intervention):
        latest, prev = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        label = _INTERVENTION_LABELS.get(
            intervention, (intervention or "Intervention", "")
        )[0]
        rows = []
        if latest and intervention:
            schools = School.objects.filter(id__in=cd.school_ref)
            for d in (
                schools.exclude(district__isnull=True)
                .order_by("district_id")
                .values("district_id", "district__name")
                .distinct()
            ):
                d_ids = list(
                    schools.filter(district_id=d["district_id"]).values_list(
                        "id", flat=True
                    )
                )
                rids = SsaRecord.objects.filter(
                    school_id__in=d_ids, verification_status="confirmed", fy=latest
                ).values_list("id", flat=True)
                a = SsaScore.objects.filter(
                    ssa_record_id__in=rids, intervention=intervention
                ).aggregate(x=Avg("score"))["x"]
                score = _ssa_score(a)
                rows.append(
                    {
                        "name": d["district__name"],
                        "score": score,
                        "bar_pct": _ssa_bar_pct(score),
                        "tone": ssa_band(score)[2],
                    }
                )
            rows.sort(key=lambda r: (r["score"] is None, r["score"] or 0))
        return {
            "title": f"SSA — {label}",
            "subtitle": "Intervention weakness by district",
            "kind": "ssa",
            "rows": rows,
        }

    @staticmethod
    def _drill_risk(cd, acts, issue):
        schools = School.objects.filter(id__in=cd.school_ref)
        completed = acts.filter(status__in=COMPLETED_STATUSES)
        latest, _ = _cycle_fys(cd.school_ids, cd.fy, cd.school_ref)
        title = {
            "no_ssa": "Schools without SSA",
            "no_visit": "Schools with No Visit",
            "no_training": "Schools with No Training",
            "low_ssa": "Low-SSA Schools (<5.0/10)",
            "evidence": "Evidence Pending",
            "ia": "Verification Pending",
            "finance": "Finance Pending",
            "accountability": "Accountability Pending",
            "sf_id": "Salesforce ID Missing",
        }.get(issue, "Operational Risk")
        rows = []
        if issue == "no_ssa":
            qs = schools.exclude(current_fy_ssa_status="done")[:200]
            rows = [
                {
                    "school_id": s.id,
                    "school": s.name,
                    "district": (
                        s.district.name if s.district_id and s.district else "—"
                    ),
                    "detail": "No verified SSA this cycle",
                }
                for s in qs
            ]
        elif issue == "low_ssa" and latest:
            low_ids = SsaRecord.objects.filter(
                school_id__in=cd.school_ref,
                verification_status="confirmed",
                fy=latest,
                average_score__lt=5.0,
            ).values_list("school_id", flat=True)[:200]
            for s in School.objects.filter(id__in=list(low_ids)):
                rows.append(
                    {
                        "school_id": s.id,
                        "school": s.name,
                        "district": (
                            s.district.name if s.district_id and s.district else "—"
                        ),
                        "detail": "SSA below 5.0/10",
                    }
                )
        elif issue in ("no_visit", "no_training"):
            atype = VISIT_TYPES if issue == "no_visit" else TRAINING_TYPES
            reached = set(
                completed.filter(activity_type__in=atype)
                .exclude(school_id__isnull=True)
                .values_list("school_id", flat=True)
            )
            miss = [sid for sid in cd.school_ids if sid not in reached][:200]
            for s in School.objects.filter(id__in=miss):
                rows.append(
                    {
                        "school_id": s.id,
                        "school": s.name,
                        "district": (
                            s.district.name if s.district_id and s.district else "—"
                        ),
                        "detail": (
                            "No visit" if issue == "no_visit" else "No training"
                        ),
                    }
                )
        elif issue in ("evidence", "ia", "finance", "accountability", "sf_id"):
            # These four cards existed on the risk strip and linked to a drill
            # that had no branch, so every one of them opened an empty drawer.
            # Each is a workflow backlog: work that is done in the field but
            # stuck before it can count.
            rows = CDAnalyticsService._workflow_backlog_rows(acts, issue)
        return {
            "title": title,
            "subtitle": f"{len(rows)} shown — assign follow-up to responsible PL",
            "kind": "risk",
            "rows": rows,
        }

    @staticmethod
    def _workflow_backlog_rows(acts, issue):
        """Activities stalled at one workflow gate — work done in the field
        that cannot yet count.

        Each branch mirrors the *same* filter the matching risk-strip card
        counts with (see operational_risk), so the drawer never disagrees with
        the number the CD clicked on.
        """
        if issue == "evidence":
            qs = acts.filter(
                status__in=COMPLETED_STATUSES,
                activity_type__in=VISIT_TYPES + TRAINING_TYPES,
            ).exclude(evidence_status="accepted")
            detail = "Completed but evidence not accepted"
        elif issue == "ia":
            qs = acts.filter(status="awaiting_ia_verification")
            detail = "Awaiting Impact Assessment verification"
        elif issue == "sf_id":
            qs = acts.filter(
                status__in=COMPLETED_STATUSES,
                activity_type__in=VISIT_TYPES + TRAINING_TYPES + CLUSTER_MEETING_TYPES,
            ).filter(
                Q(salesforce_activity_id__isnull=True) | Q(salesforce_activity_id="")
            )
            detail = "Completed but no Salesforce ID — cannot be credited"
        elif issue in ("finance", "accountability"):
            qs = (
                acts.filter(
                    advance_requests__status__in=["disbursed", "accountability_pending"]
                )
                .exclude(status__in=COMPLETED_STATUSES)
                .distinct()
            )
            detail = "Funded but not yet completed or accounted for"
        else:
            return []

        rows = []
        for a in qs.select_related("school", "school__district").order_by(
            "-planned_date"
        )[:200]:
            school = getattr(a, "school", None)
            rows.append(
                {
                    "school": getattr(school, "name", None) or "—",
                    "district": (
                        school.district.name
                        if school and school.district_id and school.district
                        else "—"
                    ),
                    "detail": detail,
                }
            )
        return rows
