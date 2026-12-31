"""Program Lead Analytics — the PL's decision-intelligence cockpit.

Every dataset here is scoped to the PL's supervised team (the CCEOs the PL
supervises + the schools/clusters/districts assigned to those CCEOs). It never
returns country-wide data and never leaks another PL's portfolio. All analytics
are computed in the backend from real workflow state — no frontend math, no
fabricated values. When the underlying data is empty (no SSA, no targets set),
the honest empty/zero/"No SSA" state is returned rather than an invented number.

Scoping spine
-------------
resolve_user_scope(pl) gives, for a Program Lead:
  - supervised_staff_ids : StaffProfile ids of supervised CCEOs
  - school_ids           : schools assigned to those CCEOs (+ PL's own)
  - district_ids / cluster_ids : derived from those schools
Activity.responsible_staff_id is *canonically* a StaffProfile id, but legacy /
migrated rows key it by User.id, so the team activity set is the union of both
id forms OR the portfolio schools — see `_team_activity_qs`.

Two distinct measurement concepts, kept separate on purpose:
  - EXECUTION / completion  → COMPLETED_STATUSES over the team activity set.
    Answers "did the field work happen?" (KPI Activities Completed, the
    completed bars, activity tracking, staff-vs-partner, donor counts).
  - TEAM EXECUTION PROGRESS  → _cceo_target/_team_target below: completed
    (COMPLETED_STATUSES) vs StaffTargetProfile target, unweighted. Answers
    "how much of the raw field plan is done right now?" — deliberately NOT
    IA-verified, so a PL sees same-day progress. This is a DIFFERENT number
    from, and must never share a label with, the canonical weighted Team
    Target Achievement % on the Team Targets page (TargetAchievementLedger +
    TargetArea.weight — see apps.targets.my_targets.weighted_period_pct).
    Rendered here as "Team Execution Progress %", never "Team Target
    Achievement %".
"""

from __future__ import annotations

from apps.core.request_cache import scoped

from apps.core.metrics import render_precomputed_metric_for_source


from dataclasses import dataclass, field
from datetime import date

from django.db.models import Avg, Count, Q, Sum
from django.db.models.functions import TruncMonth

from apps.accounts.models import StaffProfile, StaffTargetProfile
from apps.activities.models import Activity
from apps.core.enums import SsaIntervention
from apps.core.fy import (
    get_fy_date_range,
    get_month_date_range,
    get_operational_fy,
)
from apps.core.scoping import id_list, resolve_user_scope
from apps.schools.lifecycle_service import active_schools
from apps.schools.models import School
from apps.ssa.models import SsaRecord, SsaScore
from apps.activities.cluster_attendance import trained_school_ids
from apps.planning.country_oversight.rules import TRAINED_TYPES
from apps.core.activity_types import (
    CLUSTER_MEETING_TYPES,
    NOT_IN_PLAN_ACTIVITY_STATUSES,
    TRAINING_TYPES,
    VISIT_TYPES,
)
# Target achievement is completed-vs-StaffTargetProfile (the spec's definition),
# computed inline; the stricter apps.targets.performance engine is intentionally
# not used here (it measures IA-verified achievement, not field execution).

# ── Status + type vocabularies (mirror the CD dashboard for consistency) ──────
# "Achieved / completed" for execution tracking — the field work is done or
# beyond. (The CD dashboard uses ["completed","closed"]; we also count the
# post-completion states so a verified/cleared activity still reads as done.)
COMPLETED_STATUSES = (
    "completed",
    "closed",
    "ia_verified",
    "accountant_confirmed",
    "salesforce_id_required",
    "awaiting_ia_verification",
    "submitted_to_pl",
    "evidence_accepted",
)
#: An officer's work waiting on a fix or a check (cceo_performance's backlog).
CCEO_BACKLOG_STATUSES = (
    "returned_by_pl",
    "returned_by_ia",
    "salesforce_id_required",
    "awaiting_ia_verification",
)
PLANNED_STATUSES = (
    "planned",
    "scheduled",
    "in_progress",
    "completion_started",
    "evidence_uploaded",
    "rescheduled",
    "returned_by_pl",
    "assigned_to_partner",
    "partner_scheduled",
)
#: Approved work: the accountant's confirmation comes after IA's.
VERIFIED_STATUSES = ("ia_verified", "accountant_confirmed", "closed")

SSA_COLLECTION_TYPES = (
    "ssa_activity",
    "baseline_ssa_visit",
    "school_visit_ssa_collection",
    "cluster_training_ssa_collection",
    "cluster_meeting_ssa_review",
    "partner_ssa_collection",
    "core_assessment_visit",
)
PARTNER_TYPES = ("partner_activity",)
PROJECT_TYPES = ("project_activity",)

# SSA interventions in the canonical CSV column order (2026-07-15
# clarification): (stored value, label, code).
# The codes are the platform's one abbreviation table
# (apps.core.interventions), so a heatmap column reads the same as a KPI.
from apps.core.interventions import INTERVENTION_ABBREVIATIONS as _ABBR  # noqa: E402

SSA_INTERVENTIONS = [
    ("christlike_behaviour", "Christlike Behaviour", _ABBR["christlike_behaviour"]),
    (
        "exposure_to_word_of_god",
        "Exposure to the Word of God",
        _ABBR["exposure_to_word_of_god"],
    ),
    ("financial_health", "Financial Health", _ABBR["financial_health"]),
    ("leadership", "Leadership", _ABBR["leadership"]),
    (
        "government_requirement",
        "Government Requirements",
        _ABBR["government_requirement"],
    ),
    ("learning_environment", "Learning Environment", _ABBR["learning_environment"]),
    ("teaching_environment", "Teacher's Environment", _ABBR["teaching_environment"]),
    ("enrolment", "Enrolment", _ABBR["enrolment"]),
]
_INTERVENTION_LABELS = {v: (label, code) for v, label, code in SSA_INTERVENTIONS}

MONTHS_SHORT = {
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


# ── SSA banding — the canonical mandate bands (§5): Critical 0-4.9 /
# Warning 5-5.9 / Improving 6-7.9 / Strong 8-10 on the native score. Analytics
# must never turn an SSA score into a percentage merely for presentation.
def ssa_band(score: float | None):
    """Classify a native 0-10 SSA score into the canonical four bands."""
    from apps.core.enums import ssa_score_band

    return ssa_score_band(score)


def _ssa_score(score: float | None) -> float | None:
    """Return a display-safe SSA score on its canonical 0-10 scale.

    The intermediate round to 6 places is not decoration. These means are
    computed both in Python (`sum/len`) and in SQL (`AVG`), and the two
    accumulate in different orders, so the same eight scores can land on 4.75
    one way and 4.749999999999999 the other. At one decimal that is 4.8 versus
    4.7 — a visibly different score for identical data, decided by where the
    average happened to be taken. Source scores carry one decimal, so anything
    below 6 places is float noise and never signal; absorbing it first makes
    the displayed number a function of the data alone.
    """
    return round(round(score, 6), 1) if score is not None else None


def map_score(score) -> float | None:
    """An SSA mean for the maps' hover cards and tables, to two decimals.

    The same absorption as `_ssa_score`, at the maps' precision. Their means
    come from PostgreSQL's AVG, which adds floats in whatever order the plan
    (a parallel aggregate, say) visits the rows, so a mean at a rounding edge
    read 5.42 on one load and 5.43 on the next (2026-09-24 A+ audit: four of
    2,560 sub-counties moved between two runs of the same code on the same
    data). Rounding to six places first makes it a function of the data.
    """
    return round(round(float(score), 6), 2) if score is not None else None


def score_order(score) -> float:
    """The key to rank SSA means by without their summation noise."""
    return round(float(score), 6)


def _ssa_bar_pct(score: float | None) -> float:
    """Convert a score to bar width only; this value is never display copy."""
    return round(max(0.0, min(10.0, score or 0.0)) * 10, 1)


# Re-exported under the old name because cd_dashboard_service and
# rvp_dashboard_service import `_pct` from here. The alias names what it
# does: an empty denominator renders as a real-looking 0%, which on these
# surfaces means "no targets set" reads as "0% achieved".
from apps.core.metrics import percentage_or_zero as _pct  # noqa: E402


def _sparkline(values: list[float]) -> str:
    """Build an inline-SVG polyline `points` string (viewBox 0 0 60 20) from a
    series — the same hand-built sparkline the finance KPI cards use."""
    if not values:
        return ""
    lo, hi = min(values), max(values)
    span = (hi - lo) or 1
    n = len(values)
    step = 60 / (n - 1) if n > 1 else 60
    pts = []
    for i, v in enumerate(values):
        x = round(i * step, 1)
        y = round(18 - ((v - lo) / span) * 16, 1)  # 2..18 padded band
        pts.append(f"{x},{y}")
    return " ".join(pts)


# ── PL team scope ─────────────────────────────────────────────────────────────
@dataclass
class PLScope:
    user: object
    pl_staff_id: str | None
    cceos: list = field(
        default_factory=list
    )  # [{staff_id,user_id,name,initials,school_ids,school_ref}]
    responsible_ids: set = field(default_factory=set)  # staff_ids ∪ user_ids
    school_ids: list = field(default_factory=list)
    # What goes into `school_id__in=` filters. Same membership as school_ids,
    # but when the portfolio is unfiltered it is an UNEVALUATED assignment
    # subquery: at 15,000 schools an IN-list of materialised ids costs
    # 130-190ms per query in bind+scan, the semi-join under 10ms. Python-side
    # code (len, set ops) must keep using school_ids.
    school_ref: object = None
    district_ids: list = field(default_factory=list)
    cluster_ids: list = field(default_factory=list)
    school_filtered: bool = False  # a district/cluster/type filter narrowed schools


def _initials(name: str) -> str:
    return "".join(p[0].upper() for p in (name or "").split() if p)[:2] or "CC"


def resolve_pl_scope(user, filters: dict | None = None) -> PLScope:
    """Resolve the supervised-team portfolio for a Program Lead, applying the
    school-narrowing filters (cceo / district / cluster / school_type).

    Memoized per request — the dashboard resolves the same portfolio twice,
    and at volume each resolution materialises thousands of school ids."""
    from apps.core.request_cache import memoize

    filters = filters or {}
    key = (
        "pl_scope",
        getattr(user, "pk", None),
        tuple(sorted((k, str(v)) for k, v in filters.items() if v)),
    )
    return memoize(key, lambda: _resolve_pl_scope_uncached(user, filters))


def _resolve_pl_scope_uncached(user, filters: dict) -> PLScope:
    scope = resolve_user_scope(user)
    pl_staff_id = getattr(user, "staff_profile_id", None)

    cceo_sps = list(
        StaffProfile.objects.filter(id__in=scope.supervised_staff_ids).select_related(
            "user"
        )
    )
    # Optional single-CCEO filter.
    cceo_filter = (filters.get("cceo") or "").strip()
    if cceo_filter:
        cceo_sps = [
            sp for sp in cceo_sps if sp.id == cceo_filter or sp.user_id == cceo_filter
        ]

    from apps.accounts.models import StaffSchoolAssignment

    cceos = []
    responsible_ids: set = set()
    cceo_sp_ids = [sp.id for sp in cceo_sps]
    # school ids per CCEO (for CCEO-scoped counts + the filter). Assignment
    # rows can be stale (duplicates / soft-deleted schools) — intersect with
    # the active school set so pure-Python len() counts can't inflate.
    assign = StaffSchoolAssignment.objects.filter(staff_id__in=cceo_sp_ids).values_list(
        "staff_id", "school_id"
    )
    assigned_ids = {school_id for _, school_id in assign}
    # Operating schools: one that has closed is no longer part of anybody's
    # portfolio (apps.schools.lifecycle_service.active_schools).
    # `id_list`: one array, not an id a placeholder (4,700 for a Lead's team).
    active_ids = set(
        active_schools(School.objects.filter(id__in=id_list(assigned_ids))).values_list(
            "id", flat=True
        )
    )
    per_cceo_schools: dict[str, set] = {}
    for staff_id, school_id in assign:
        if school_id in active_ids:
            per_cceo_schools.setdefault(staff_id, set()).add(school_id)

    for sp in cceo_sps:
        name = (sp.user.name if sp.user else None) or sp.title or "CCEO"
        responsible_ids.add(sp.id)
        if sp.user_id:
            responsible_ids.add(sp.user_id)
        cceos.append(
            {
                "staff_id": sp.id,
                "user_id": sp.user_id,
                "name": name,
                "initials": _initials(name),
                "school_ids": per_cceo_schools.get(sp.id, set()),
            }
        )

    # Base portfolio school set (own + team), active schools only. If a
    # single CCEO is selected, narrow to that CCEO's schools.
    if cceo_filter:
        school_ids = set()
        for c in cceos:
            school_ids |= c["school_ids"]
    else:
        school_ids = set(
            active_schools(
                School.objects.filter(id__in=id_list(set(scope.school_ids)))
            ).values_list("id", flat=True)
        )

    school_filtered = bool(cceo_filter)
    # District / cluster / school-type filters re-query School.
    district = (filters.get("district") or "").strip()
    cluster = (filters.get("cluster") or "").strip()
    school_type = (filters.get("school_type") or "").strip()
    if district or cluster or school_type:
        sq = School.objects.filter(id__in=school_ids)
        if district:
            sq = sq.filter(district_id=district)
        if cluster:
            sq = sq.filter(cluster_id=cluster)
        if school_type:
            sq = sq.filter(school_type=school_type)
        school_ids = set(sq.values_list("id", flat=True))
        school_filtered = True

    # Query-shaped refs for `school_id__in=` filters. Only the fully
    # unfiltered portfolio may use a subquery — it reproduces exactly the
    # assignment ∩ active-schools intersection computed above. Any narrowed
    # path keeps the literal id collection.
    if school_filtered:
        school_ref: object = school_ids
        for c in cceos:
            c["school_ref"] = c["school_ids"]
    else:
        # The portfolio is own + team + coverage, so the subquery must span the
        # same staff set resolve_user_scope used — not just the CCEOs.
        portfolio_staff = list(scope.assignment_staff_ids) or cceo_sp_ids
        school_ref = active_schools(
            School.objects.filter(
                id__in=StaffSchoolAssignment.objects.filter(
                    staff_id__in=portfolio_staff
                ).values("school_id")
            )
        ).values("id")
        for c in cceos:
            c["school_ref"] = active_schools(
                School.objects.filter(
                    id__in=StaffSchoolAssignment.objects.filter(
                        staff_id=c["staff_id"]
                    ).values("school_id")
                )
            ).values("id")

    return PLScope(
        user=user,
        pl_staff_id=pl_staff_id,
        cceos=cceos,
        responsible_ids=responsible_ids,
        school_ids=list(school_ids),
        school_ref=school_ref,
        district_ids=list(scope.district_ids),
        cluster_ids=list(scope.cluster_ids),
        school_filtered=school_filtered,
    )


def _team_activity_qs(pls: PLScope, fy: str, quarter: str | None, filters: dict):
    """The team's activity set for the period. When a school-narrowing filter
    is active, scope purely by the filtered schools (so the filter bites);
    otherwise use the union of team-owned OR portfolio-school activities."""
    # Called-off work is not planned work (NOT_IN_PLAN_ACTIVITY_STATUSES).
    base = Activity.objects.filter(fy=fy, deleted_at__isnull=True).exclude(
        status__in=NOT_IN_PLAN_ACTIVITY_STATUSES
    )
    if pls.school_filtered:
        base = base.filter(school_id__in=pls.school_ref)
    else:
        base = base.filter(
            Q(responsible_staff_id__in=pls.responsible_ids)
            | Q(delivery_type="partner", monitored_by_staff_id__in=pls.responsible_ids)
            | Q(school_id__in=pls.school_ref)
        )
    if quarter:
        base = base.filter(quarter=quarter)
    atype = (filters.get("activity_type") or "").strip()
    if atype:
        base = base.filter(activity_type=atype)
    partner = (filters.get("partner") or "").strip()
    if partner:
        base = base.filter(assigned_partner_id=partner)
    return base


#: The cockpit filters a drill-down must carry to describe the tile it opens.
DRILL_FILTER_KEYS = (
    "district",
    "cluster",
    "cceo",
    "partner",
    "school_type",
    "activity_type",
)


def _drill_filters(filters: dict) -> str:
    """The active cockpit filters as a query-string tail for a drill-down link.

    A tile is computed under the filters, so the list behind it must be too;
    without them "Schools Not Visited · 4" for one district opened the whole
    team's list.
    """
    from urllib.parse import urlencode

    pairs = [
        (key, str(filters.get(key)).strip())
        for key in DRILL_FILTER_KEYS
        if str(filters.get(key) or "").strip()
    ]
    return f"&{urlencode(pairs)}" if pairs else ""


# ── Facade ────────────────────────────────────────────────────────────────────
class PLAnalyticsService:
    """Single entry point for the PL Analytics cockpit. Every method is
    role-scoped through resolve_pl_scope and takes (user, fy, quarter, filters)
    — satisfying the PLAnalytics*Service contract from the spec as methods of
    one cohesive service."""

    @staticmethod
    @scoped()
    def get_dashboard(
        user,
        fy: str | None = None,
        quarter: str | None = None,
        filters: dict | None = None,
    ) -> dict:
        """Exactly the sections the cockpit renders, and nothing else.

        Three datasets used to be built here and never drawn (Programme Lead
        alignment, 2026-09-13): the country map (it moved to the home
        dashboard's Map view on 2026-09-05), the monthly team timeline and the
        per-CCEO table, whose partials no template included. The per-CCEO
        numbers still serve the CCEO drill-down and the analytics To-Dos, which
        ask `cceo_performance` directly; the cluster rows are built once and
        handed to the insights rather than folded twice.
        """
        fy = fy or get_operational_fy()
        filters = dict(filters or {})
        quarter = (quarter or filters.get("quarter") or "").strip() or None
        pls = resolve_pl_scope(user, filters)

        kpis = PLAnalyticsService.kpis(pls, fy, quarter, filters)
        cluster_performance = PLAnalyticsService.cluster_performance(
            pls, fy, quarter, filters
        )
        return {
            "fy": fy,
            "quarter": quarter,
            "filters": filters,
            "kpi_strip_items": kpis["items"],
            "ssa_interventions": PLAnalyticsService.ssa_interventions(pls, fy),
            "district_performance": PLAnalyticsService.district_performance(
                pls, fy, quarter, filters
            ),
            "cluster_performance": cluster_performance,
            "impact_summary": PLAnalyticsService.impact_summary(
                pls, fy, quarter, filters
            ),
            "insights": PLAnalyticsService.insights(
                pls, fy, quarter, filters, cluster_rows=cluster_performance["rows"]
            ),
            "activity_tracking": PLAnalyticsService.activity_tracking(
                pls, fy, quarter, filters
            ),
            "staff_partner": PLAnalyticsService.staff_partner_performance(
                pls, fy, quarter, filters
            ),
            "core_champion": PLAnalyticsService.core_champion(pls, fy),
            "risk_list": PLAnalyticsService.risk_list(pls, fy, quarter, filters),
            "donor_snapshot": PLAnalyticsService.donor_snapshot(
                pls, fy, quarter, filters
            ),
            "filter_options": PLAnalyticsService.filter_options(pls, user),
            "scope_meta": {
                "cceo_count": len(pls.cceos),
                "school_count": len(pls.school_ids),
                "district_count": len(pls.district_ids),
                "cluster_count": len(pls.cluster_ids),
            },
        }

    # ── Filter dropdown options (all scoped) ─────────────────────────────────
    @staticmethod
    def filter_options(pls: PLScope, user) -> dict:
        from apps.core.fy import fy_options
        from apps.geography.models import District
        from apps.clusters.models import Cluster
        from apps.partners.models import PartnerAssignment

        schools = School.objects.filter(id__in=pls.school_ref)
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
        districts = list(
            District.objects.filter(id__in=district_ids)
            .values("id", "name")
            .order_by("name")
        )
        clusters = list(
            Cluster.objects.filter(id__in=cluster_ids)
            .values("id", "name")
            .order_by("name")
        )
        # Partners active in the portfolio (assigned to portfolio schools/clusters).
        partner_ids = list(
            PartnerAssignment.objects.filter(
                Q(school_id__in=pls.school_ref) | Q(cluster_id__in=cluster_ids)
            )
            .exclude(status__in=PartnerAssignment.RELEASED_STATUSES)
            .values_list("partner_id", flat=True)
            .distinct()
        )
        from apps.partners.models import Partner

        partners = list(
            Partner.objects.filter(id__in=partner_ids)
            .values("id", "name")
            .order_by("name")
        )
        school_types = list(
            schools.exclude(school_type="")
            .order_by("school_type")
            .values_list("school_type", flat=True)
            .distinct()
        )
        return {
            "fy_options": fy_options(),
            "quarters": ["Q1", "Q2", "Q3", "Q4"],
            "districts": districts,
            "clusters": clusters,
            "cceos": [{"id": c["staff_id"], "name": c["name"]} for c in pls.cceos],
            "partners": partners,
            "school_types": sorted(school_types),
            "activity_types": [
                ("school_visit", "School Visits"),
                ("training", "Trainings"),
                ("cluster_meeting", "Cluster Meetings"),
                ("ssa_activity", "SSA Collection"),
                ("partner_activity", "Partner Activities"),
                ("project_activity", "Project Activities"),
            ],
        }

    # ── A/prev period helper ─────────────────────────────────────────────────
    @staticmethod
    def _prev_quarter(quarter: str | None) -> str | None:
        order = ["Q1", "Q2", "Q3", "Q4"]
        if quarter in order and order.index(quarter) > 0:
            return order[order.index(quarter) - 1]
        return None

    # ── KPI strip (12) ───────────────────────────────────────────────────────
    @staticmethod
    def kpis(pls: PLScope, fy: str, quarter: str | None, filters: dict) -> dict:
        drill = _drill_filters(filters)
        acts = _team_activity_qs(pls, fy, quarter, filters)
        completed = acts.filter(status__in=COMPLETED_STATUSES)
        schools = School.objects.filter(id__in=pls.school_ref)

        team_target_pct, cceos_on_track = PLAnalyticsService._team_target(
            pls, fy, quarter, filters
        )
        schools_total = schools.count()
        schools_without_ssa = schools.exclude(current_fy_ssa_status="done").count()

        visited_school_ids = set(
            completed.filter(activity_type__in=VISIT_TYPES)
            .exclude(school_id__isnull=True)
            .values_list("school_id", flat=True)
        )
        # Only portfolio schools can be "not visited": a completed visit the
        # team made elsewhere must not shrink this count, or the tile and the
        # list it opens would describe different sets.
        schools_not_visited = max(
            0, schools_total - len(visited_school_ids & set(pls.school_ids))
        )
        # Both routes, one answer. A cluster session has no school FK, so
        # filtering on school_id alone missed every school it trained.
        # Against the schools that take a training (Core, Client, Core
        # Trained and Core Graduate; the planning rulebook's TRAINED_TYPES):
        # a Champion school takes none, so it is never "not trained".
        training_schools = schools.filter(school_type__in=TRAINED_TYPES)
        trained_ids = trained_school_ids(training_schools.values("id"), fy=fy)
        schools_not_trained = max(0, training_schools.count() - len(trained_ids))

        def _rate(types):
            planned = acts.filter(activity_type__in=types).count()
            done = completed.filter(activity_type__in=types).count()
            return _pct(done, planned), done, planned

        # Every training the team delivers, not the cluster kind alone: an
        # in-school, school-improvement or core training is a training too, and
        # counting one type left most of the team's training work off the card
        # (Programme Lead alignment, 2026-09-13).
        ct_pct, _, _ = _rate(TRAINING_TYPES)
        cm_pct, _, _ = _rate(CLUSTER_MEETING_TYPES)
        pa_planned = acts.filter(
            Q(delivery_type="partner") | Q(activity_type__in=PARTNER_TYPES)
        ).count()
        pa_done = completed.filter(
            Q(delivery_type="partner") | Q(activity_type__in=PARTNER_TYPES)
        ).count()
        partner_pct = _pct(pa_done, pa_planned)

        budget_pct = PLAnalyticsService._budget_utilization(pls, fy)
        avg_ssa_score = PLAnalyticsService._avg_team_ssa(pls, fy)
        activities_completed = completed.count()

        # Trend vs previous quarter (only when a quarter is selected).
        prevq = PLAnalyticsService._prev_quarter(quarter)
        prev = None
        if prevq:
            prev = (
                _team_activity_qs(pls, fy, prevq, filters)
                .filter(status__in=COMPLETED_STATUSES)
                .count()
            )

        def trend_count(cur, prev_val):
            if prev_val is None:
                return None, None, None
            delta = cur - prev_val
            return (
                delta,
                ("up" if delta >= 0 else "down"),
                f"{'+' if delta >= 0 else ''}{delta} vs {prevq}",
            )

        act_delta, act_dir, act_help = trend_count(activities_completed, prev)

        def card(
            icon,
            label,
            value,
            variant,
            helper="",
            direction="neutral",
            trend_val="",
            spark=None,
            link="",
            raw=None,
        ):
            return render_precomputed_metric_for_source(
                "apps.analytics.pl_analytics_service:kpis.card",
                label,
                value,
                icon=icon,
                variant=variant,
                trend={"direction": direction, "value": trend_val},
                helper=helper,
                sparkline=_sparkline(spark) if spark else "",
                link=link,
                raw=raw,
            )

        items = [
            card(
                "target",
                "Team Execution Progress %",
                f"{team_target_pct}%",
                "primary",
                "field completions vs target (not IA-verified)",
                link=f"?drill=kpi&metric=target{drill}",
            ),
            card(
                "users",
                "CCEOs On Track",
                f"{cceos_on_track} / {len(pls.cceos)}",
                "success",
                "at or above pace",
                link=f"?drill=kpi&metric=cceos_on_track{drill}",
            ),
            card(
                "school",
                "Schools Assigned to Team",
                f"{schools_total}",
                "info",
                "in portfolio",
                link=f"?drill=kpi&metric=schools{drill}",
            ),
            card(
                "warning",
                "Schools Without SSA",
                f"{schools_without_ssa}",
                "warning" if schools_without_ssa else "success",
                "no verified SSA",
                link=f"?drill=kpi&metric=no_ssa{drill}",
            ),
            card(
                "map",
                "Schools Not Visited",
                f"{schools_not_visited}",
                "danger" if schools_not_visited else "success",
                "this period",
                link=f"?drill=kpi&metric=not_visited{drill}",
            ),
            card(
                "book",
                "Schools Not Trained",
                f"{schools_not_trained}",
                "danger" if schools_not_trained else "success",
                "this period",
                link=f"?drill=kpi&metric=not_trained{drill}",
            ),
            card(
                "graduation",
                # The registry key for this tile. It now counts TRAINING_TYPES;
                # the registry row's display label and definition follow it.
                "Cluster Trainings Completed",
                f"{ct_pct}%",
                "success",
                "all trainings · completed / planned",
            ),
            card(
                "users",
                "Cluster Meetings Completed",
                f"{cm_pct}%",
                "success",
                "completed / planned",
            ),
            card(
                "handshake",
                "Partner Activities Completed",
                f"{partner_pct}%",
                "info",
                "completed / assigned",
            ),
            card(
                "currency",
                "Team Budget Utilization",
                f"{budget_pct}%",
                "finance",
                "disbursed / approved",
            ),
            card(
                "chart",
                "Average Team SSA Score",
                f"{avg_ssa_score}/10" if avg_ssa_score is not None else "No SSA",
                "success" if (avg_ssa_score or 0) >= 7 else "warning",
                "latest verified cycle",
            ),
            card(
                "report",
                "Activities Completed",
                f"{activities_completed:,}",
                "primary",
                act_help or "this period",
                direction=act_dir or "neutral",
                trend_val=(
                    f"{'+' if (act_delta or 0) >= 0 else ''}{act_delta}"
                    if act_delta is not None
                    else ""
                ),
            ),
        ]
        return {
            "items": items,
            "team_target_pct": team_target_pct,
            "cceos_on_track": cceos_on_track,
        }

    # ── Target achievement ───────────────────────────────────────────────────
    # Per the spec: Team Execution Progress % = completed target items /
    # assigned target items × 100. "Completed" here is the broad field-execution
    # completion (COMPLETED_STATUSES), NOT the stricter IA-verified engine used
    # by the "My Targets" / "Team Targets" pages (TargetAchievementLedger,
    # weighted by TargetArea.weight — see targets.my_targets.weighted_period_pct).
    # A PL execution cockpit tracks what got done in the field right now, so it
    # deliberately does not wait for IA validation. Because this is a genuinely
    # different metric from the canonical weighted ledger %, it must NEVER reuse
    # the "Team Target Achievement" label — that label is reserved for the
    # canonical figure on the Team Targets page, so a PL never sees the same
    # label mean two different numbers in one session.
    # Targets come from StaffTargetProfile (visits / trainings / cluster
    # meetings / SSA). No target set → 0 with a "set targets" note (honest).
    @staticmethod
    def _cceo_target(
        cceo: dict, completed_qs, fy: str, quarter: str | None = None
    ) -> tuple[int, int, int]:
        """(achievement_pct, achieved_total, target_total) for one CCEO from
        real completed activities vs their StaffTargetProfile targets. A single
        quarter pro-rates the annual target to a quarter share (annual ÷ 4);
        no quarter = FY Cumulative."""
        tp = StaffTargetProfile.objects.filter(staff_id=cceo["staff_id"], fy=fy).first()
        target_total = 0
        if tp:
            target_total = (
                (tp.visits_target or 0)
                + (tp.trainings_target or 0)
                + (tp.cluster_meetings_target or 0)
                + (tp.ssa_target or 0)
            )
        if quarter in ("Q1", "Q2", "Q3", "Q4") and target_total:
            target_total = round(target_total * 0.25)
        ids = {cceo["staff_id"]}
        if cceo["user_id"]:
            ids.add(cceo["user_id"])
        # Attribute by ownership only. The previous OR-clause also credited
        # every activity performed AT this CCEO's schools — which meant a
        # partner's delivery, a Program Lead's own visit, and a colleague's
        # work at a shared school all raised this CCEO's number, and two CCEOs
        # sharing a school each counted the same activity. Ownership spans both
        # id spaces (see scoping.owner_ids), plus the monitoring staff member
        # on partner-delivered work, which is the one form of partner delivery
        # this person genuinely drove.
        c_done = completed_qs.filter(
            Q(responsible_staff_id__in=ids)
            | Q(responsible_staff_id__isnull=True, monitored_by_staff_id__in=ids)
        )
        achieved_total = (
            c_done.filter(activity_type__in=VISIT_TYPES).count()
            + c_done.filter(activity_type__in=TRAINING_TYPES).count()
            + c_done.filter(activity_type__in=CLUSTER_MEETING_TYPES).count()
            + c_done.filter(activity_type__in=SSA_COLLECTION_TYPES).count()
        )
        pct = round(achieved_total / target_total * 100) if target_total else 0
        return pct, achieved_total, target_total

    # Counting a whole team one CCEO at a time cost five queries per person
    # (one target profile + four type counts) and ran three times per PL
    # dashboard — 0.7s of the request on a 5-person team, and linear in team
    # size. This resolves the identical numbers in two queries total, using the
    # same ownership rule and the same per-bucket sum as _cceo_target above.
    @staticmethod
    def _cceo_targets_bulk(
        cceos, completed_qs, fy: str, quarter: str | None = None
    ) -> dict:
        """{staff_id: (pct, achieved_total, target_total)} for every CCEO."""
        if not cceos:
            return {}
        staff_ids = [c["staff_id"] for c in cceos]
        profiles = {
            tp.staff_id: tp
            for tp in StaffTargetProfile.objects.filter(staff_id__in=staff_ids, fy=fy)
        }
        targets: dict = {}
        for c in cceos:
            tp = profiles.get(c["staff_id"])
            total = 0
            if tp:
                total = (
                    (tp.visits_target or 0)
                    + (tp.trainings_target or 0)
                    + (tp.cluster_meetings_target or 0)
                    + (tp.ssa_target or 0)
                )
            if quarter in ("Q1", "Q2", "Q3", "Q4") and total:
                total = round(total * 0.25)
            targets[c["staff_id"]] = total

        # Both id spaces map back to the owning CCEO. staff_id and user_id are
        # each unique per person, so no activity can resolve to two CCEOs.
        owner_of: dict = {}
        for c in cceos:
            owner_of[c["staff_id"]] = c["staff_id"]
            if c["user_id"]:
                owner_of[c["user_id"]] = c["staff_id"]
        all_ids = set(owner_of)

        achieved: dict = {sid: 0 for sid in staff_ids}
        rows = completed_qs.filter(
            Q(responsible_staff_id__in=all_ids)
            | Q(responsible_staff_id__isnull=True, monitored_by_staff_id__in=all_ids)
        ).values_list("responsible_staff_id", "monitored_by_staff_id", "activity_type")
        buckets = (
            VISIT_TYPES,
            TRAINING_TYPES,
            CLUSTER_MEETING_TYPES,
            SSA_COLLECTION_TYPES,
        )
        for resp, mon, atype in rows.iterator(chunk_size=2000):
            # Mirror _cceo_target exactly: the monitoring fallback applies only
            # when responsible_staff_id is NULL, not merely falsy.
            owner = owner_of.get(mon) if resp is None else owner_of.get(resp)
            if owner is None:
                continue
            achieved[owner] += sum(1 for b in buckets if atype in b)

        out: dict = {}
        for sid in staff_ids:
            tgt = targets.get(sid, 0)
            ach = achieved.get(sid, 0)
            out[sid] = (round(ach / tgt * 100) if tgt else 0, ach, tgt)
        return out

    @staticmethod
    def _team_target(
        pls: PLScope, fy: str, quarter=None, filters=None
    ) -> tuple[int, int]:
        """Team target achievement % + count of CCEOs at/above the pace
        threshold (design: 'CCEOs On Track')."""
        pct, on_track, _measurable, _total_target = (
            PLAnalyticsService._team_target_status(pls, fy, quarter, filters)
        )
        return pct or 0, on_track

    @staticmethod
    def _team_target_status(
        pls: PLScope, fy: str, quarter=None, filters=None
    ) -> tuple[int | None, int, int, int]:
        """Target progress plus its denominator state.

        A CCEO with no configured target is not behind target.  Returning the
        measurable CCEO count and total target lets dashboards represent the
        absence of a denominator instead of fabricating a measured 0%.
        """
        from apps.hr.accountability import allocation_priorities
        from apps.accounts.models import User

        contract = allocation_priorities(
            pls.user, fy, quarter=quarter, include_plans=False
        )
        narrowed = any(
            value not in (None, "", "All")
            for key, value in (filters or {}).items()
            if key != "quarter"
        )
        scores = [
            allocation_priorities(user, fy, quarter=quarter, include_plans=False)
            for user in User.objects.filter(
                id__in=[c["user_id"] for c in pls.cceos if c["user_id"]]
            ).select_related("staff_profile")
        ]
        measurable = [score for score in scores if score["pct"] is not None]
        expected = 100 if quarter else PLAnalyticsService._expected_pace(fy)
        on_track = sum(score["pct"] >= expected for score in measurable)
        # The fourth value indicates whether a measurable target exists; it
        # never sums targets with different units into an invented count.
        return (
            None if narrowed else contract["pct"],
            on_track,
            len(measurable),
            len(contract["rows"]),
        )

    @staticmethod
    def _expected_pace(fy: str) -> int:
        """% of the FY elapsed (an activity is 'on track' at/above this)."""
        start, end = get_fy_date_range(fy)
        now = date.today()
        s, e = start.date(), end.date()
        if now <= s:
            return 0
        if now >= e:
            return 100
        return round((now - s).days / (e - s).days * 100)

    @staticmethod
    def _budget_utilization(pls: PLScope, fy: str) -> int:
        """Disbursed / approved for the team's weekly fund requests."""
        from apps.fund_requests.models import WeeklyFundRequest

        user_ids = [c["user_id"] for c in pls.cceos if c["user_id"]]
        if not user_ids:
            return 0
        qs = WeeklyFundRequest.objects.filter(fy=fy, responsible_user__in=user_ids)
        approved = (
            qs.filter(
                status__in=["confirmed_for_advance", "disbursed", "accounted"]
            ).aggregate(s=Sum("total_amount"))["s"]
            or 0
        )
        disbursed = (
            qs.filter(status__in=["disbursed", "accounted"]).aggregate(
                s=Sum("disbursed_amount")
            )["s"]
            or 0
        )
        return _pct(int(disbursed), int(approved))

    # ── SSA annual-cycle helpers ─────────────────────────────────────────────
    @staticmethod
    def _cycle_fys(pls: PLScope, fy: str) -> tuple[str | None, str | None]:
        """The latest confirmed annual SSA FY (<= selected fy) and the previous
        one, portfolio-wide. Annual cycle comparison, never monthly.

        Memoized per request: six identical calls per dashboard, and each one
        carries the full portfolio id list into a DISTINCT query — the single
        largest block of SQL time at 15,000 schools."""
        from apps.core.request_cache import memoize

        return memoize(
            ("pl_cycle_fys", len(pls.school_ids), hash(frozenset(pls.school_ids)), fy),
            lambda: PLAnalyticsService._cycle_fys_uncached(pls, fy),
        )

    @staticmethod
    def _cycle_fys_uncached(pls: PLScope, fy: str) -> tuple[str | None, str | None]:
        # NOTE: .order_by("fy") is required — SsaRecord has Meta ordering, and
        # values_list(...).distinct() otherwise includes the ordering column in
        # the SELECT and returns duplicate FYs (silently collapsing the annual
        # cycle comparison to latest==prev).
        fys = list(
            SsaRecord.objects.filter(
                school_id__in=pls.school_ref,
                verification_status="confirmed",
                fy__lte=fy,
            )
            .order_by("fy")
            .values_list("fy", flat=True)
            .distinct()
        )
        fys = sorted(fys, reverse=True)
        latest = fys[0] if fys else None
        prev = fys[1] if len(fys) > 1 else None
        return latest, prev

    @staticmethod
    def _avg_team_ssa(pls: PLScope, fy: str) -> float | None:
        latest, _ = PLAnalyticsService._cycle_fys(pls, fy)
        if not latest:
            return None
        avg = SsaRecord.objects.filter(
            school_id__in=pls.school_ref, verification_status="confirmed", fy=latest
        ).aggregate(a=Avg("average_score"))["a"]
        return _ssa_score(avg)

    @staticmethod
    def ssa_interventions(pls: PLScope, fy: str) -> dict:
        """Section B — average SSA per intervention for the latest verified
        annual cycle, with the delta from the previous cycle. Annual only."""
        latest, prev = PLAnalyticsService._cycle_fys(pls, fy)
        rows = []
        if not latest:
            for v, label, code in SSA_INTERVENTIONS:
                band = ssa_band(None)
                rows.append(
                    {
                        "value": v,
                        "label": label,
                        "code": code,
                        "score": None,
                        "bar_pct": 0,
                        "delta": None,
                        "band": band[0],
                        "color": band[1],
                        "tone": band[2],
                    }
                )
            return {"rows": rows, "latest_fy": None, "prev_fy": None, "has_data": False}

        def _by_intervention(cycle_fy):
            record_ids = SsaRecord.objects.filter(
                school_id__in=pls.school_ref,
                verification_status="confirmed",
                fy=cycle_fy,
            ).values_list("id", flat=True)
            data = {
                r["intervention"]: r["a"]
                for r in SsaScore.objects.filter(ssa_record_id__in=record_ids)
                .values("intervention")
                .annotate(a=Avg("score"))
            }
            return data

        cur = _by_intervention(latest)
        old = _by_intervention(prev) if prev else {}
        for v, label, code in SSA_INTERVENTIONS:
            current_score = _ssa_score(cur.get(v))
            previous_score = _ssa_score(old.get(v)) if prev else None
            delta = (
                round(current_score - previous_score, 1)
                if (current_score is not None and previous_score is not None)
                else None
            )
            band = ssa_band(current_score)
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
                    "band": band[0],
                    "color": band[1],
                    "tone": band[2],
                }
            )
        rows.sort(key=lambda r: (r["score"] is None, -(r["score"] or 0)))
        return {"rows": rows, "latest_fy": latest, "prev_fy": prev, "has_data": True}

    # ── A. Team performance (monthly planned vs completed + achievement line) ─
    @staticmethod
    def team_performance(
        pls: PLScope, fy: str, quarter: str | None, filters: dict
    ) -> dict:
        acts = _team_activity_qs(pls, fy, None, filters)  # full FY for the timeline
        labels, planned, completed = [], [], []
        # Annual team target for the cumulative achievement line.
        _, _, team_target_total = PLAnalyticsService._team_target_totals(
            pls, fy, None, filters
        )
        target_types = (
            VISIT_TYPES + TRAINING_TYPES + CLUSTER_MEETING_TYPES + SSA_COLLECTION_TYPES
        )
        # One grouped query for the whole timeline. Walking the 12 FY months and
        # firing three COUNTs each cost 36 round-trips per render, and every one
        # of them scanned `activity` — it was the single largest block of SQL
        # time on the PL dashboard.
        bounds = {m: get_month_date_range(fy, m) for m in range(1, 13)}
        fy_start = bounds[1][0].date()
        fy_end = bounds[12][1].date()
        by_month = {
            (r["m"].year, r["m"].month): r
            for r in acts.filter(planned_date__gte=fy_start, planned_date__lt=fy_end)
            .annotate(m=TruncMonth("planned_date"))
            .values("m")
            .annotate(
                p=Count("id", filter=Q(status__in=PLANNED_STATUSES)),
                c=Count("id", filter=Q(status__in=COMPLETED_STATUSES)),
                t=Count(
                    "id",
                    filter=Q(
                        status__in=COMPLETED_STATUSES,
                        activity_type__in=target_types,
                    ),
                ),
            )
        }
        cumulative_done = 0
        pct_line = []
        # FY runs Oct(1) → Sep(12).
        for m_of_fy in range(1, 13):
            start, _ = bounds[m_of_fy]
            cal_month = start.month
            labels.append(f"{MONTHS_SHORT[cal_month]}")
            row = by_month.get((start.year, cal_month))
            planned.append(row["p"] if row else 0)
            completed.append(row["c"] if row else 0)
            # The achievement line tracks cumulative target-relevant completions
            # against the annual team target (rises through the year).
            cumulative_done += row["t"] if row else 0
            pct_line.append(
                round(cumulative_done / team_target_total * 100)
                if team_target_total
                else 0
            )
        return {
            "labels": labels,
            "planned": planned,
            "completed": completed,
            "pct": pct_line,
            "has_target": team_target_total > 0,
        }

    @staticmethod
    def _team_target_totals(
        pls: PLScope, fy: str, quarter=None, filters=None
    ) -> tuple[int, int, int]:
        completed_qs = _team_activity_qs(pls, fy, quarter, filters or {}).filter(
            status__in=COMPLETED_STATUSES
        )
        total_target = total_achieved = 0
        bulk = PLAnalyticsService._cceo_targets_bulk(
            pls.cceos, completed_qs, fy, quarter
        )
        for c in pls.cceos:
            _, ach, tgt = bulk[c["staff_id"]]
            total_target += tgt
            total_achieved += ach
        pct = round(total_achieved / total_target * 100) if total_target else 0
        return pct, total_achieved, total_target

    # ── C. District performance ──────────────────────────────────────────────
    @staticmethod
    def district_performance(
        pls: PLScope, fy: str, quarter: str | None, filters: dict
    ) -> dict:
        schools = School.objects.filter(id__in=pls.school_ref)
        acts = _team_activity_qs(pls, fy, quarter, filters)
        latest_fy, _ = PLAnalyticsService._cycle_fys(pls, fy)
        by_district = (
            schools.exclude(district__isnull=True)
            .values("district_id", "district__name")
            .annotate(n=Count("id"))
            .order_by("-n")
        )

        # Batch-fetch once instead of ~4 queries per district (school-scoped
        # activity completed/planned counts, SSA average, SSA critical-count).
        # School->district map, all in-scope activities' (school_id, status),
        # and all confirmed SSA records for the latest cycle, grouped in Python.
        school_district = dict(
            schools.exclude(district__isnull=True).values_list("id", "district_id")
        )
        district_completed: dict = {}
        district_planned: dict = {}
        # School reach (owner, 2026-09-05): the distinct schools with planned
        # and with achieved work, from the same rows — no extra query.
        district_planned_schools: dict = {}
        district_achieved_schools: dict = {}
        for sid, status in acts.exclude(school_id__isnull=True).values_list(
            "school_id", "status"
        ):
            did = school_district.get(sid)
            if did is None:
                continue
            district_planned[did] = district_planned.get(did, 0) + 1
            district_planned_schools.setdefault(did, set()).add(sid)
            if status in COMPLETED_STATUSES:
                district_completed[did] = district_completed.get(did, 0) + 1
                district_achieved_schools.setdefault(did, set()).add(sid)

        district_scores: dict = {}  # district_id -> [average_score, ...]
        district_critical_schools: dict = {}  # district_id -> {school_id, ...}
        if latest_fy:
            for sid, score in SsaRecord.objects.filter(
                school_id__in=pls.school_ref,
                verification_status="confirmed",
                fy=latest_fy,
            ).values_list("school_id", "average_score"):
                did = school_district.get(sid)
                if did is None:
                    continue
                district_scores.setdefault(did, []).append(score)
                if score is not None and score < 5.0:
                    district_critical_schools.setdefault(did, set()).add(sid)

        def _mean(values):
            values = [v for v in values if v is not None]
            return (sum(values) / len(values)) if values else None

        rows = []
        team_pcts = []
        for d in by_district:
            did = d["district_id"]
            n_schools = d["n"]
            completed = district_completed.get(did, 0)
            planned_total = district_planned.get(did, 0)
            pct = _pct(completed, planned_total)
            avg_ssa = (
                _ssa_score(_mean(district_scores.get(did, []))) if latest_fy else None
            )
            critical = len(district_critical_schools.get(did, set()))
            band = ssa_band(avg_ssa)
            rows.append(
                {
                    "id": did,
                    "name": d["district__name"],
                    "pct": pct,
                    "schools": n_schools,
                    "schools_planned": len(district_planned_schools.get(did, set())),
                    "schools_achieved": len(district_achieved_schools.get(did, set())),
                    "schools_pct": _pct(
                        len(district_achieved_schools.get(did, set())), n_schools
                    ),
                    "planned": planned_total,
                    "completed": completed,
                    "critical": critical,
                    "avg_ssa": avg_ssa,
                    "bar_color": PLAnalyticsService._bar_color(pct),
                    "band": band[0],
                    "tone": band[2],
                }
            )
            team_pcts.append(pct)
        rows.sort(key=lambda r: -r["pct"])
        team_avg = round(sum(team_pcts) / len(team_pcts)) if team_pcts else 0
        return {"rows": rows, "team_avg": team_avg}

    @staticmethod
    def _bar_color(pct: int) -> str:
        if pct >= 75:
            return "bg-emerald-500"
        if pct >= 60:
            return "edify-primary-solid"
        if pct >= 40:
            return "bg-amber-500"
        return "bg-rose-500"

    # ── D. Cluster performance ───────────────────────────────────────────────
    @staticmethod
    def cluster_performance(
        pls: PLScope, fy: str, quarter: str | None, filters: dict
    ) -> dict:
        from apps.clusters.models import Cluster

        schools = School.objects.filter(id__in=pls.school_ref)
        cluster_ids = list(
            schools.exclude(cluster_id__isnull=True)
            .exclude(cluster_id="")
            .order_by("cluster_id")
            .values_list("cluster_id", flat=True)
            .distinct()
        )
        cluster_names = dict(
            Cluster.objects.filter(id__in=cluster_ids).values_list("id", "name")
        )
        cluster_districts = dict(
            Cluster.objects.filter(id__in=cluster_ids).values_list(
                "id", "district__name"
            )
        )
        acts = _team_activity_qs(pls, fy, quarter, filters)
        latest_fy, _ = PLAnalyticsService._cycle_fys(pls, fy)

        # Batch-fetch once instead of ~7 queries per cluster (SSA record ids,
        # SSA average, weakest-intervention average, and 4 activity counts).
        # School->cluster map, all confirmed SSA records + their intervention
        # scores, and all in-scope activities, grouped in Python.
        school_cluster = dict(
            schools.exclude(cluster_id__isnull=True)
            .exclude(cluster_id="")
            .values_list("id", "cluster_id")
        )

        def _mean(values):
            values = [v for v in values if v is not None]
            return (sum(values) / len(values)) if values else None

        cluster_scores: dict = {}  # cluster_id -> [average_score, ...]
        record_cluster: dict = {}  # ssa_record_id -> cluster_id
        if latest_fy:
            for rec_id, sid, score in SsaRecord.objects.filter(
                school_id__in=pls.school_ref,
                verification_status="confirmed",
                fy=latest_fy,
            ).values_list("id", "school_id", "average_score"):
                cid_ = school_cluster.get(sid)
                if cid_ is None:
                    continue
                record_cluster[rec_id] = cid_
                cluster_scores.setdefault(cid_, []).append(score)

        cluster_intervention_scores: dict = {}  # cluster_id -> {intervention: [score, ...]}
        if record_cluster:
            for rec_id, intervention, score in SsaScore.objects.filter(
                ssa_record_id__in=list(record_cluster.keys()),
            ).values_list("ssa_record_id", "intervention", "score"):
                cid_ = record_cluster.get(rec_id)
                if cid_ is None:
                    continue
                cluster_intervention_scores.setdefault(cid_, {}).setdefault(
                    intervention, []
                ).append(score)

        cluster_counts: dict = {}  # cluster_id -> {"visits_done": n, "visits_planned": n, ...}
        for sid, atype, status in acts.exclude(school_id__isnull=True).values_list(
            "school_id", "activity_type", "status"
        ):
            cid_ = school_cluster.get(sid)
            if cid_ is None:
                continue
            c = cluster_counts.setdefault(
                cid_,
                {
                    "visits_done": 0,
                    "visits_planned": 0,
                    "trainings_done": 0,
                    "trainings_planned": 0,
                },
            )
            done = status in COMPLETED_STATUSES
            if atype in VISIT_TYPES:
                c["visits_planned"] += 1
                if done:
                    c["visits_done"] += 1
            elif atype in TRAINING_TYPES:
                c["trainings_planned"] += 1
                if done:
                    c["trainings_done"] += 1

        rows = []
        for idx, cid in enumerate(cluster_ids, start=1):
            avg_ssa = None
            weakest = ("—", None)
            if latest_fy:
                avg_ssa = _ssa_score(_mean(cluster_scores.get(cid, [])))
                by_int = sorted(
                    (
                        (k, _mean(v))
                        for k, v in cluster_intervention_scores.get(cid, {}).items()
                    ),
                    key=lambda kv: (kv[1] is None, kv[1]),
                )
                if by_int:
                    w_key, w_avg = by_int[0]
                    label = _INTERVENTION_LABELS.get(w_key, (w_key, ""))[0]
                    weakest = (label, _ssa_score(w_avg))
            counts = cluster_counts.get(
                cid,
                {
                    "visits_done": 0,
                    "visits_planned": 0,
                    "trainings_done": 0,
                    "trainings_planned": 0,
                },
            )
            visits_done, visits_planned = (
                counts["visits_done"],
                counts["visits_planned"],
            )
            trainings_done, trainings_planned = (
                counts["trainings_done"],
                counts["trainings_planned"],
            )
            band = ssa_band(avg_ssa)
            rows.append(
                {
                    "index": idx,
                    "id": cid,
                    "name": cluster_names.get(cid, "Cluster"),
                    "district": cluster_districts.get(cid) or "Unassigned district",
                    "avg_ssa": avg_ssa,
                    "ssa_tone": band[2],
                    "ssa_band": band[0],
                    "weakest_label": weakest[0],
                    "weakest_score": weakest[1],
                    "visits_done": visits_done,
                    "visits_planned": visits_planned,
                    "trainings_done": trainings_done,
                    "trainings_planned": trainings_planned,
                    "next_action": PLAnalyticsService._cluster_next_action(
                        avg_ssa,
                        visits_done,
                        visits_planned,
                        trainings_done,
                        trainings_planned,
                    ),
                    "status": band[0],
                }
            )
        rows.sort(key=lambda r: (r["avg_ssa"] is None, -(r["avg_ssa"] or 0)))
        return {"rows": rows, "latest_fy": latest_fy}

    @staticmethod
    def _cluster_next_action(avg_ssa, vd, vp, td, tp) -> str:
        if avg_ssa is None:
            return "Schedule SSA Collection"
        if avg_ssa < 5:
            return "Review Cluster Support Plan"
        if vp and vd < vp:
            return "Complete Remaining Visits"
        if tp and td < tp:
            return "Complete Remaining Trainings"
        return "On Track — Monitor"

    # ── E. Impact summary ────────────────────────────────────────────────────
    @staticmethod
    def impact_summary(
        pls: PLScope, fy: str, quarter: str | None, filters: dict
    ) -> dict:
        completed = _team_activity_qs(pls, fy, quarter, filters).filter(
            status__in=COMPLETED_STATUSES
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
        reached_school_ids = set(
            completed.exclude(school_id__isnull=True).values_list(
                "school_id", flat=True
            )
        )
        students = (
            School.objects.filter(id__in=reached_school_ids).aggregate(
                s=Sum("enrollment")
            )["s"]
            or 0
        )
        schools_improved = PLAnalyticsService._schools_improved(pls, fy)
        # Which two years "improved" compares: the latest year with a
        # confirmed SSA and the one before it, which need not be the year the
        # page is open on. Without them the figure read as this year's.
        latest, prev = PLAnalyticsService._cycle_fys(pls, fy)
        return {
            "teachers_trained": int(teachers),
            "leaders_trained": int(leaders),
            "students_impacted": int(students),
            "schools_improved": schools_improved,
            "improved_from_fy": prev or "",
            "improved_to_fy": latest or "",
        }

    @staticmethod
    def _schools_improved(pls: PLScope, fy: str) -> int:
        """Schools with a positive annual SSA delta (latest cycle > previous)."""
        latest, prev = PLAnalyticsService._cycle_fys(pls, fy)
        if not (latest and prev):
            return 0
        cur = dict(
            SsaRecord.objects.filter(
                school_id__in=pls.school_ref, verification_status="confirmed", fy=latest
            ).values_list("school_id", "average_score")
        )
        old = dict(
            SsaRecord.objects.filter(
                school_id__in=pls.school_ref, verification_status="confirmed", fy=prev
            ).values_list("school_id", "average_score")
        )
        improved = 0
        for sid, score in cur.items():
            if (
                sid in old
                and score is not None
                and old[sid] is not None
                and score > old[sid]
            ):
                improved += 1
        return improved

    # ── F. CCEO performance ──────────────────────────────────────────────────
    @staticmethod
    def cceo_performance(
        pls: PLScope, fy: str, quarter: str | None, filters: dict
    ) -> dict:
        acts = _team_activity_qs(pls, fy, quarter, filters)
        completed_all = acts.filter(status__in=COMPLETED_STATUSES)
        latest_fy, _ = PLAnalyticsService._cycle_fys(pls, fy)
        bulk_targets = PLAnalyticsService._cceo_targets_bulk(
            pls.cceos, completed_all, fy, quarter
        )
        # One grouped SSA average for the whole team instead of one query per
        # CCEO. Schools can be shared between CCEOs, so this is averaged per
        # CCEO's own school set below rather than joined.
        # Carry sum AND count per school, not the per-school average: the
        # figure being reproduced is a flat mean over SSA *records*, so a
        # school with two confirmed records must weigh twice as much as one
        # with a single record. Averaging averages would silently reweight it.
        ssa_by_school: dict = {}
        if latest_fy:
            every_school = {sid for c in pls.cceos for sid in c["school_ids"]}
            if every_school:
                ssa_by_school = {
                    r["school_id"]: (r["s"] or 0, r["n"])
                    for r in SsaRecord.objects.filter(
                        school_id__in=id_list(every_school),
                        verification_status="confirmed",
                        fy=latest_fy,
                        average_score__isnull=False,
                    )
                    .values("school_id")
                    .annotate(s=Sum("average_score"), n=Count("id"))
                }
        # Four conditional counts per CCEO, every CCEO in ONE aggregate. Each
        # CCEO's own filter (their activities or their schools' activities)
        # is ANDed into each count, so the numbers are the ones the old
        # per-CCEO aggregate produced; the page just stops issuing one query
        # per officer on the team.
        measures = {
            "completed": Q(status__in=COMPLETED_STATUSES),
            "backlog": Q(status__in=CCEO_BACKLOG_STATUSES),
            "evidence_total": Q(activity_type__in=VISIT_TYPES + TRAINING_TYPES),
            "evidence_done": Q(evidence_status="accepted"),
        }
        team_counts = {}
        for index, c in enumerate(pls.cceos):
            ids = {c["staff_id"]}
            if c["user_id"]:
                ids.add(c["user_id"])
            mine = Q(responsible_staff_id__in=ids) | Q(school_id__in=c["school_ref"])
            for name, measure in measures.items():
                team_counts[f"{name}_{index}"] = Count("id", filter=mine & measure)
        totals = acts.aggregate(**team_counts) if team_counts else {}
        rows = []
        for index, c in enumerate(pls.cceos):
            counts = {name: totals[f"{name}_{index}"] for name in measures}
            completed = counts["completed"]
            backlog = counts["backlog"]
            target_pct, _, target_total = bulk_targets[c["staff_id"]]
            avg_ssa = None
            if latest_fy and c["school_ids"]:
                total = count = 0
                for sid in c["school_ids"]:
                    part = ssa_by_school.get(sid)
                    if part:
                        total += part[0]
                        count += part[1]
                avg_ssa = _ssa_score(total / count) if count else None
            evidence_total = counts["evidence_total"]
            evidence_done = counts["evidence_done"]
            evidence_pct = _pct(evidence_done, evidence_total)
            risk = PLAnalyticsService._cceo_risk(
                target_pct,
                target_total,
                backlog,
                avg_ssa,
                len(c["school_ids"]),
            )
            band = ssa_band(avg_ssa)
            rows.append(
                {
                    "staff_id": c["staff_id"],
                    "name": c["name"],
                    "initials": c["initials"],
                    "schools_managed": len(c["school_ids"]),
                    "completed": completed,
                    "backlog": backlog,
                    "avg_ssa": avg_ssa,
                    "ssa_tone": band[2],
                    "target_pct": target_pct,
                    "has_target": target_total > 0,
                    "evidence_pct": evidence_pct,
                    "risk": risk[0],
                    "risk_tone": risk[1],
                }
            )
        # Rank worst risk first, then lowest achievement.
        risk_order = {"Critical": 0, "High": 1, "Moderate": 2, "Low": 3}
        rows.sort(key=lambda r: (risk_order.get(r["risk"], 4), r["target_pct"]))
        return {"rows": rows}

    @staticmethod
    def _cceo_risk(
        target_pct, target_total, backlog, avg_ssa, schools
    ) -> tuple[str, str]:
        score = 0
        expected = 50
        if target_total and target_pct < expected * 0.5:
            score += 2
        elif target_total and target_pct < expected:
            score += 1
        if backlog >= 10:
            score += 2
        elif backlog >= 4:
            score += 1
        if avg_ssa is not None and avg_ssa < 4:
            score += 2
        elif avg_ssa is not None and avg_ssa < 6:
            score += 1
        if avg_ssa is None and schools:
            score += 1  # no SSA visibility at all
        if score >= 5:
            return ("Critical", "danger")
        if score >= 3:
            return ("High", "warning")
        if score >= 1:
            return ("Moderate", "amber")
        return ("Low", "success")

    # ── G. Insights / recommended actions ────────────────────────────────────
    @staticmethod
    def insights(
        pls: PLScope,
        fy: str,
        quarter: str | None,
        filters: dict,
        *,
        cluster_rows: list | None = None,
    ) -> dict:
        drill = _drill_filters(filters)
        schools = School.objects.filter(id__in=pls.school_ref)
        acts = _team_activity_qs(pls, fy, quarter, filters).filter(
            status__in=COMPLETED_STATUSES
        )
        no_ssa = schools.exclude(current_fy_ssa_status="done").count()
        visited = set(
            acts.filter(activity_type__in=VISIT_TYPES)
            .exclude(school_id__isnull=True)
            .values_list("school_id", flat=True)
        )
        not_visited = max(0, schools.count() - len(visited & set(pls.school_ids)))
        # Both routes, one answer. A cluster session has no school FK, so
        # filtering on school_id alone missed every school it trained.
        training_schools = schools.filter(school_type__in=TRAINED_TYPES)
        trained = trained_school_ids(training_schools.values("id"), fy=fy)
        not_trained = max(0, training_schools.count() - len(trained))
        cluster_data = (
            cluster_rows
            if cluster_rows is not None
            else PLAnalyticsService.cluster_performance(pls, fy, quarter, filters)[
                "rows"
            ]
        )
        weak_clusters = sum(
            1 for c in cluster_data if c["avg_ssa"] is not None and c["avg_ssa"] < 5
        )

        items = []
        if no_ssa:
            items.append(
                {
                    "severity": "danger",
                    "text": f"{no_ssa} schools are without SSA collection",
                    "action": "Schedule SSA Collection",
                    "link": f"?drill=risk&issue=no_ssa{drill}",
                }
            )
        if not_visited:
            items.append(
                {
                    "severity": "warning",
                    "text": f"{not_visited} schools not visited this period",
                    "action": "Plan Visits",
                    "link": f"?drill=risk&issue=not_visited{drill}",
                }
            )
        if not_trained:
            items.append(
                {
                    "severity": "warning",
                    "text": f"{not_trained} schools are behind on required trainings",
                    "action": "Plan Training",
                    "link": f"?drill=risk&issue=not_trained{drill}",
                }
            )
        if weak_clusters:
            items.append(
                {
                    "severity": "danger",
                    "text": f"{weak_clusters} clusters performing below 50% target",
                    "action": "Review Cluster Support Plan",
                    "link": f"?drill=cluster{drill}",
                }
            )
        return {
            "items": items[:6],
            "cta": "Review At-Risk Schools",
            "cta_link": f"?drill=risk{drill}",
        }

    # ── H. Activity tracking ─────────────────────────────────────────────────
    @staticmethod
    def activity_tracking(
        pls: PLScope, fy: str, quarter: str | None, filters: dict
    ) -> dict:
        acts = _team_activity_qs(pls, fy, quarter, filters)

        def card(label, types=None, partner=False, project=False):
            if partner:
                qs = acts.filter(
                    Q(delivery_type="partner") | Q(activity_type__in=PARTNER_TYPES)
                )
            elif project:
                qs = acts.filter(activity_type__in=PROJECT_TYPES)
            else:
                qs = acts.filter(activity_type__in=types)
            # One round trip per card instead of two: `card` is called six
            # times, so the pair of counts was twelve queries on its own.
            agg = qs.aggregate(
                planned=Count("id"),
                done=Count("id", filter=Q(status__in=COMPLETED_STATUSES)),
            )
            planned = agg["planned"]
            done = agg["done"]
            pct = _pct(done, planned)
            return {
                "label": label,
                "done": done,
                "planned": planned,
                "pct": pct,
                "bar_color": PLAnalyticsService._bar_color(pct),
            }

        return {
            "cards": [
                card("School Visits", VISIT_TYPES),
                # Every training type, as the headline tile counts them.
                card("Trainings", TRAINING_TYPES),
                card("Cluster Meetings", CLUSTER_MEETING_TYPES),
                card("SSA Support", SSA_COLLECTION_TYPES),
                card("Partner Activities", partner=True),
                card("Project Activities", project=True),
            ]
        }

    # ── I. Staff vs partner performance ──────────────────────────────────────
    @staticmethod
    def staff_partner_performance(
        pls: PLScope, fy: str, quarter: str | None, filters: dict
    ) -> dict:
        completed = _team_activity_qs(pls, fy, quarter, filters).filter(
            status__in=COMPLETED_STATUSES
        )

        def split(qs):
            # Called four times; one round trip each instead of two.
            # `exclude(delivery_type="partner")` keeps NULL rows, which a
            # `~Q(delivery_type="partner")` filter would drop, so the staff
            # side is counted as "total minus partner" to preserve that.
            agg = qs.aggregate(
                total=Count("id"),
                partner=Count("id", filter=Q(delivery_type="partner")),
            )
            return agg["total"] - agg["partner"], agg["partner"]

        v_s, v_p = split(completed.filter(activity_type__in=VISIT_TYPES))
        t_s, t_p = split(completed.filter(activity_type__in=TRAINING_TYPES))
        m_s, m_p = split(completed.filter(activity_type__in=CLUSTER_MEETING_TYPES))
        a_s, a_p = split(completed)
        return {
            "labels": ["Visits", "Trainings", "Meetings", "Activities"],
            "staff": [v_s, t_s, m_s, a_s],
            "partner": [v_p, t_p, m_p, a_p],
        }

    # ── J. Core & champion school performance ────────────────────────────────
    @staticmethod
    def core_champion(pls: PLScope, fy: str) -> dict:
        schools = School.objects.filter(id__in=pls.school_ref)
        core_ids = set(schools.filter(school_type="core").values_list("id", flat=True))
        champ_ids = set(
            schools.filter(school_type="champion").values_list("id", flat=True)
        )

        def trend(ids):
            if not ids:
                return {"count": 0, "labels": [], "series": []}
            # Every year's average in one grouped read (it was one per year).
            by_fy = {
                row["fy"]: row["a"]
                for row in SsaRecord.objects.filter(
                    school_id__in=ids, verification_status="confirmed"
                )
                .order_by()
                .values("fy")
                .annotate(a=Avg("average_score"))
            }
            labels, series = [], []
            for f in sorted(by_fy):
                labels.append(f"FY{f}")
                series.append(_ssa_score(by_fy[f]) or 0)
            return {"count": len(ids), "labels": labels, "series": series}

        return {"core": trend(core_ids), "champion": trend(champ_ids)}

    # ── K. School risk & attention list ──────────────────────────────────────
    @staticmethod
    def _last_training_dates(school_ids, fy: str) -> dict:
        """The most recent training date per school, by either route.

        The same two arms as `trained_school_ids` (and its legacy attendance
        array), so a school the list calls trained always has a date to show.
        Asked for the displayed page only.
        """
        from apps.activities.cluster_attendance import (
            CLUSTER_CREDIT_STATUSES,
            CLUSTER_TRAINING_TYPES,
            SCHOOL_TRAINING_TYPES,
        )
        from apps.activities.models import ClusterActivityAttendance
        from apps.core.activity_types import COMPLETED_WORK_STATUSES

        ids = [i for i in school_ids if i]
        latest: dict = {}
        if not ids:
            return latest

        def keep(school_id, day):
            if day and (school_id not in latest or day > latest[school_id]):
                latest[school_id] = day

        for school_id, day in Activity.objects.filter(
            school_id__in=ids,
            activity_type__in=SCHOOL_TRAINING_TYPES,
            status__in=COMPLETED_WORK_STATUSES,
            deleted_at__isnull=True,
            fy=fy,
        ).values_list("school_id", "planned_date"):
            keep(school_id, day)
        for school_id, day in ClusterActivityAttendance.objects.filter(
            school_id__in=ids,
            attended=True,
            activity__activity_type__in=CLUSTER_TRAINING_TYPES,
            activity__status__in=CLUSTER_CREDIT_STATUSES,
            activity__deleted_at__isnull=True,
            activity__fy=fy,
        ).values_list("school_id", "activity__planned_date"):
            keep(school_id, day)
        wanted = set(ids)
        for attended, day in Activity.objects.filter(
            activity_type__in=CLUSTER_TRAINING_TYPES,
            status__in=CLUSTER_CREDIT_STATUSES,
            deleted_at__isnull=True,
            fy=fy,
            attended_school_ids__overlap=ids,
        ).values_list("attended_school_ids", "planned_date"):
            for school_id in attended or []:
                if school_id in wanted:
                    keep(school_id, day)
        return latest

    #: Drill-down issue names → the machine keys risk rows carry.
    RISK_ISSUE_KEYS = {
        "no_ssa": "no_ssa",
        "low_ssa": "low_ssa",
        "not_visited": "no_visit",
        "not_trained": "no_training",
    }

    @staticmethod
    def risk_list(
        pls: PLScope,
        fy: str,
        quarter: str | None,
        filters: dict,
        limit: int = 12,
        offset: int = 0,
        issue: str = "",
    ) -> dict:
        """Schools carrying a problem, worst first, one row per school.

        "Not Trained" is `trained_school_ids` for the FY — the school's own
        training or its attendance at a verified cluster session — the answer
        the "Schools Not Trained" tile and every other surface give (Programme
        Lead alignment, 2026-09-13). Asking only activities filed against the
        school called every cluster-trained school untrained here while the
        tile beside it counted it trained.

        `issue` (no_ssa / low_ssa / not_visited / not_trained) narrows the rows
        BEFORE paging, so a drill-down's count and rows describe the same set.
        """
        acts = _team_activity_qs(pls, fy, quarter, filters).filter(
            status__in=COMPLETED_STATUSES
        )
        visited = {}
        for sid, d in (
            acts.filter(activity_type__in=VISIT_TYPES)
            .exclude(school_id__isnull=True)
            .values_list("school_id", "planned_date")
        ):
            if sid and (
                sid not in visited or (d and (visited[sid] is None or d > visited[sid]))
            ):
                visited[sid] = d
        trained_ids = trained_school_ids(pls.school_ref, fy=fy)
        latest_fy, _ = PLAnalyticsService._cycle_fys(pls, fy)
        # Ranking only needs each school's latest average — a thin values
        # query. Materialising every record WITH its prefetched scores to rank
        # 15,000 schools and then display twelve cost ~3s at volume; the full
        # records are fetched below for the displayed page only.
        low_ssa_ids = set()
        latest_avg: dict = {}
        if latest_fy:
            for sid, avg in (
                SsaRecord.objects.filter(
                    school_id__in=pls.school_ref,
                    verification_status="confirmed",
                    fy=latest_fy,
                )
                .order_by("school_id", "-date_of_ssa", "-created_at")
                .values_list("school_id", "average_score")
            ):
                latest_avg.setdefault(sid, avg)
            low_ssa_ids = {
                sid for sid, avg in latest_avg.items() if avg is not None and avg < 5.0
            }

        schools = list(
            School.objects.filter(id__in=pls.school_ref)
            .select_related("district")
            # school_id and district_id MUST be listed: the loop below reads
            # s.school_id and s.district.name, and a deferred field triggers a
            # fresh query per row — one query per school, measured at 703 on
            # a 700-school portfolio. Listing them made it 1.
            .only(
                "id",
                "school_id",
                "name",
                "district_id",
                "district__name",
                "current_fy_ssa_status",
                # Whether the school takes a training at all.
                "school_type",
                # Read per row by the urgent table; deferring it would restore
                # the per-row query this .only() list exists to prevent.
                "shipping_address",
            )
        )
        today = date.today()
        rows = []
        for s in schools:
            issues, actions = [], []
            # Machine-readable twins of `issues`, in the same order. `issue` is
            # a display string ("No SSA + Not Visited") and cannot be used to
            # build a condition key without parsing prose back into meaning.
            issue_keys: list[str] = []
            # Weakest-intervention labels are resolved after pagination, for
            # the displayed rows only; the ranking never used them.
            weakest_code = ""
            weakest_label = ""
            no_ssa = s.current_fy_ssa_status != "done"
            not_visited = s.id not in visited
            not_trained = s.school_type in TRAINED_TYPES and s.id not in trained_ids
            low_ssa = s.id in low_ssa_ids
            severity = 0
            if no_ssa:
                issues.append("No SSA")
                issue_keys.append("no_ssa")
                actions.append(
                    {
                        "label": "Complete SSA",
                        "activity_type": "baseline_ssa_visit",
                    }
                )
                severity += 2
            if low_ssa:
                issues.append("Low SSA")
                issue_keys.append("low_ssa")
                actions.append(
                    {
                        "label": (
                            f"Schedule {weakest_label} Coaching Visit"
                            if weakest_label
                            else "Schedule Coaching Visit"
                        ),
                        "activity_type": "coaching_visit",
                    }
                )
                severity += 2
            if not_visited:
                issues.append("Not Visited")
                issue_keys.append("no_visit")
                actions.append(
                    {
                        "label": "Schedule School Visit",
                        "activity_type": "school_visit",
                    }
                )
                severity += 1
            if not_trained:
                issues.append("Not Trained")
                issue_keys.append("no_training")
                actions.append(
                    {
                        "label": (
                            f"Schedule {weakest_label} Training"
                            if weakest_label
                            else "Schedule School Improvement Training"
                        ),
                        "activity_type": "school_improvement_training",
                    }
                )
                severity += 1
            if not issues:
                continue
            lv = visited.get(s.id)
            recommended = (
                actions[0]
                if actions
                else {
                    "label": "Review School",
                    "activity_type": "school_visit",
                }
            )
            rows.append(
                {
                    "id": s.id,
                    "school_id": s.school_id,
                    "school": s.name,
                    "district": s.district.name if s.district_id else "—",
                    # Real column on School; blank where it was never captured.
                    "shipping_address": s.shipping_address or "",
                    "issue": " + ".join(issues[:2]),
                    # The highest-precedence issue in machine-readable form.
                    # `issues` is appended in severity order, so the first
                    # entry is the one an action would be raised about, and
                    # `issue` itself is prose ("No SSA + Not Visited") that
                    # nothing downstream should have to parse back into meaning.
                    "issue_key": issue_keys[0] if issue_keys else "",
                    # Every issue, machine-readable, for the drill-downs: the
                    # display string keeps only the first two.
                    "issue_keys": issue_keys,
                    "last_visit": f"{(today - lv).days} days ago" if lv else "—",
                    # Filled for the displayed page below.
                    "last_training": "—",
                    "missed_visit": not_visited,
                    "missed_training": not_trained,
                    "next_action": recommended["label"],
                    "recommended_activity_label": recommended["label"],
                    "recommended_activity_type": recommended["activity_type"],
                    "weakest_intervention": weakest_label,
                    "weakest_intervention_code": weakest_code,
                    "severity": severity,
                }
            )
        rows.sort(key=lambda r: -r["severity"])

        # This list is an UNASSIGNED queue. A school somebody already owns has
        # moved to Actions Sent, and leaving it here would invite a second
        # person to delegate the same problem to the same CCEO.
        #
        # Excluded per SCHOOL, not per condition key. This list and the
        # canonical resolver rank by different models — this one calls "no
        # visit and no training" two issues, the resolver calls it one
        # (`no_visit_or_training`) — so matching on keys would silently fail
        # to hide exactly the schools that were just assigned. One row here is
        # one school, and once that school has an owner it is not unassigned
        # whichever of its problems got delegated.
        #
        # Filtered BEFORE the page slice: excluding afterwards would punch
        # holes in pages and make the total lie.
        school_ids = [r["id"] for r in rows]
        if school_ids:
            from apps.planning.action_models import ACTIVE_STATES, TeamAction

            assigned = set(
                TeamAction.objects.filter(
                    school_id__in=id_list(school_ids), fy=fy, state__in=ACTIVE_STATES
                ).values_list("school_id", flat=True)
            )
            if assigned:
                rows = [r for r in rows if r["id"] not in assigned]

        wanted_key = PLAnalyticsService.RISK_ISSUE_KEYS.get((issue or "").strip())
        if wanted_key:
            rows = [r for r in rows if wanted_key in r["issue_keys"]]

        offset = max(int(offset or 0), 0)
        page = rows[offset : offset + limit]

        # Resolve the weakest intervention for the displayed rows only.
        page_ids = [r["id"] for r in page]
        trained_on = PLAnalyticsService._last_training_dates(page_ids, fy)
        for r in page:
            day = trained_on.get(r["id"])
            if day:
                r["last_training"] = f"{(today - day).days} days ago"
        if latest_fy and page_ids:
            page_latest: dict = {}
            for record in (
                SsaRecord.objects.filter(
                    school_id__in=page_ids,
                    verification_status="confirmed",
                    fy=latest_fy,
                )
                .prefetch_related("scores")
                .order_by("school_id", "-date_of_ssa", "-created_at")
            ):
                page_latest.setdefault(record.school_id, record)
            labels = dict(SsaIntervention.choices)
            for r in page:
                record = page_latest.get(r["id"])
                if not record:
                    continue
                weakest_score = min(
                    record.scores.all(),
                    key=lambda sc: (sc.score, sc.intervention),
                    default=None,
                )
                if not weakest_score:
                    continue
                code = weakest_score.intervention
                label = labels.get(code, code)
                r["weakest_intervention"] = label
                r["weakest_intervention_code"] = code
                upgrades = {
                    "coaching_visit": f"Schedule {label} Coaching Visit",
                    "school_improvement_training": f"Schedule {label} Training",
                }
                new_label = upgrades.get(r["recommended_activity_type"])
                if new_label:
                    r["recommended_activity_label"] = new_label
                    r["next_action"] = new_label
        return {"rows": page, "total": len(rows)}

    # ── L. Donor / reporting snapshot ────────────────────────────────────────
    @staticmethod
    def donor_snapshot(
        pls: PLScope, fy: str, quarter: str | None, filters: dict
    ) -> dict:
        def snap(q):
            completed = _team_activity_qs(pls, fy, q, filters).filter(
                status__in=COMPLETED_STATUSES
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
            reached = set(
                completed.exclude(school_id__isnull=True).values_list(
                    "school_id", flat=True
                )
            )
            students = (
                School.objects.filter(id__in=reached).aggregate(s=Sum("enrollment"))[
                    "s"
                ]
                or 0
            )
            districts = (
                School.objects.filter(id__in=reached)
                .exclude(district__isnull=True)
                .values("district_id")
                .distinct()
                .count()
            )
            return {
                "teachers": int(teachers),
                "leaders": int(leaders),
                "students": int(students),
                "districts": districts,
                "schools": len(reached),
            }

        cur = snap(quarter)
        prevq = PLAnalyticsService._prev_quarter(quarter)
        prev = snap(prevq) if prevq else None

        def metric(label, key, fmt="int"):
            c = cur[key]
            p = prev[key] if prev else None
            delta_pct = None
            if p is not None and p:
                delta_pct = round((c - p) / p * 100)
            return {
                "label": label,
                "value": f"{c:,}" if fmt == "int" else str(c),
                "prev": f"{p:,}"
                if (p is not None and fmt == "int")
                else (str(p) if p is not None else None),
                "prev_label": prevq,
                "delta_pct": delta_pct,
                "up": (delta_pct is not None and delta_pct >= 0),
            }

        return {
            "metrics": [
                metric("Teachers Trained", "teachers"),
                metric("School Leaders Trained", "leaders"),
                metric("Students Impacted", "students"),
                metric("Districts Covered", "districts"),
                metric("Schools Impacted", "schools"),
            ],
        }

    # ── Export (scoped) ──────────────────────────────────────────────────────
    @staticmethod
    def export_rows(user, fy=None, quarter=None, filters=None) -> list[dict]:
        """Scoped rows for a CSV export — the at-risk school list for the PL's
        supervised portfolio. Never includes another PL's schools."""
        fy = fy or get_operational_fy()
        pls = resolve_pl_scope(user, filters or {})
        return PLAnalyticsService.risk_list(
            pls, fy, quarter, filters or {}, limit=5000
        )["rows"]

    # ── Analytics-driven To-Dos (derive-from-state, not stored) ──────────────
    @staticmethod
    def pl_todos(user, fy=None, quarter=None, filters=None) -> list[dict]:
        """Turn serious analytics signals into actionable PL To-Dos, derived
        live from current portfolio state. Emitted only when a threshold is
        crossed (no risk → no To-Do). Consumed by command_center.todo_service."""
        fy = fy or get_operational_fy()
        pls = resolve_pl_scope(user, filters or {})
        # The officers' schools, not the lead's own: these To-Dos ask the lead
        # to follow up with the people doing the work, and the lead's own
        # portfolio reaches them through their own planning To-Dos.
        team_school_ids = {sid for c in pls.cceos for sid in c["school_ids"]}
        no_ssa = (
            School.objects.filter(id__in=id_list(team_school_ids))
            .exclude(current_fy_ssa_status="done")
            .count()
            if team_school_ids
            else 0
        )
        clusters = PLAnalyticsService.cluster_performance(
            pls, fy, quarter, filters or {}
        )["rows"]
        weak = [c for c in clusters if c["avg_ssa"] is not None and c["avg_ssa"] < 5]
        cceos = PLAnalyticsService.cceo_performance(pls, fy, quarter, filters or {})[
            "rows"
        ]
        behind = [c for c in cceos if c["risk"] in ("High", "Critical")]

        # Supervision, not planning (Programme Lead alignment, 2026-09-13): the
        # lead does not schedule SSA collection or cluster sessions in an
        # officer's portfolio (owner-approved visit rule), so each To-Do names
        # the follow-up and lands where the lead can see who owes what —
        # Programme Rollout's SSA view, or that officer's plan on Team Oversight.
        todos = []
        if no_ssa:
            todos.append(
                {
                    "id": "pl-analytics-ssa",
                    "title": "Follow up SSA collection with CCEOs",
                    "description": (
                        f"{no_ssa} school{'s' if no_ssa != 1 else ''} in your "
                        "officers' portfolios "
                        f"{'have' if no_ssa != 1 else 'has'} no verified SSA this year."
                    ),
                    "category": "Programme implementation",
                    "priority": "high",
                    "action_label": "Review",
                    "action_url": "/programme-rollout?view=ssa",
                    "actionable": True,
                    "source": "PL Analytics",
                }
            )
        for c in weak[:3]:
            todos.append(
                {
                    "id": f"pl-analytics-cluster-{c['id']}",
                    "title": f"Follow up support for {c['name']}",
                    "description": (
                        f"{c['name']} averages {c['avg_ssa']}/10 on its latest "
                        "verified SSA, below 5.0. Agree the cluster's support "
                        "plan with the officer who holds it."
                    ),
                    "category": "Programme implementation",
                    "priority": "high",
                    "action_label": "Review",
                    "action_url": "/programme-rollout?view=ssa",
                    "actionable": True,
                    "source": "PL Analytics",
                }
            )
        for c in behind[:3]:
            todos.append(
                {
                    "id": f"pl-analytics-cceo-{c['staff_id']}",
                    "title": f"Follow up {c['name']}'s delivery",
                    "description": f"{c['name']} is behind target ({c['risk']} risk).",
                    "category": "Team leadership",
                    "priority": "medium",
                    "action_label": "Open plan",
                    "action_url": f"/team-planning-oversight/?owner={c['staff_id']}",
                    "actionable": True,
                    "source": "PL Analytics",
                }
            )
        return todos

    # ── Drill-downs (all role-scoped) ────────────────────────────────────────
    @staticmethod
    def drilldown(
        user, drill: str, params, fy=None, quarter=None, filters=None
    ) -> dict:
        """Return scoped drawer data for a drill-down. `params` is request.GET."""
        fy = fy or get_operational_fy()
        filters = dict(filters or {})
        pls = resolve_pl_scope(user, filters)

        if drill == "district":
            filters["district"] = (params.get("id") or "").strip()
            scoped = resolve_pl_scope(user, filters)
            schools = list(
                School.objects.filter(id__in=scoped.school_ids)
                .select_related("district")
                # district_id and the district's name are read below; deferring
                # them beside select_related raised FieldError (500 on every
                # district drill-down, Programme Lead walk 2026-09-14).
                .only(
                    "id",
                    "name",
                    "school_type",
                    "current_fy_ssa_status",
                    "district_id",
                    "district__name",
                )[:200]
            )
            name = "District"
            if schools and schools[0].district_id:
                name = schools[0].district.name
            return {
                "title": f"{name} — School Detail",
                "subtitle": f"{len(scoped.school_ids)} schools in scope",
                "schools": schools,
                "kind": "district",
            }

        if drill == "cluster":
            filters["cluster"] = (params.get("id") or "").strip()
            data = PLAnalyticsService.cluster_performance(pls, fy, quarter, filters)
            row = next((r for r in data["rows"] if r["id"] == filters["cluster"]), None)
            scoped = resolve_pl_scope(user, filters)
            schools = list(
                School.objects.filter(id__in=scoped.school_ids).only(
                    "id", "name", "current_fy_ssa_status"
                )[:200]
            )
            return {
                "title": (row["name"] if row else "Cluster") + " — Detail",
                "subtitle": "Cluster performance & member schools",
                "cluster": row,
                "schools": schools,
                "kind": "cluster",
            }

        if drill == "cceo":
            cid = (params.get("id") or "").strip()
            filters["cceo"] = cid
            data = PLAnalyticsService.cceo_performance(
                resolve_pl_scope(user, filters), fy, quarter, filters
            )
            row = data["rows"][0] if data["rows"] else None
            return {
                "title": (row["name"] if row else "CCEO") + " — Performance",
                "subtitle": "Supervised CCEO detail",
                "cceo": row,
                "risk_list": PLAnalyticsService.risk_list(
                    resolve_pl_scope(user, filters), fy, quarter, filters, limit=20
                )["rows"],
                "kind": "cceo",
            }

        if drill == "risk":
            # Filtered before the page is cut, so the count and the rows are
            # one set. Matching the display string used to miss any school
            # whose third or fourth issue was the one asked about.
            issue = (params.get("issue") or "").strip()
            data = PLAnalyticsService.risk_list(
                pls, fy, quarter, filters, limit=100, issue=issue
            )
            rows = data["rows"]
            return {
                "title": "At-Risk Schools",
                "subtitle": f"{data['total']} schools need attention",
                "rows": rows,
                "kind": "risk",
            }

        # KPI drill-down (default): a scoped school/CCEO list behind a KPI.
        metric = (params.get("metric") or "").strip()
        schools = School.objects.filter(id__in=pls.school_ref)
        # Every column the school rows partial reads, so no row fetches a
        # deferred field on its own.
        row_fields = (
            "id",
            "school_id",
            "name",
            "district_id",
            "district__name",
            "current_fy_ssa_status",
            "school_type",
        )
        if metric == "no_ssa":
            matching = schools.exclude(current_fy_ssa_status="done")
            title = "Schools Without Verified SSA"
        elif metric == "not_visited":
            # The tile's own set: no completed visit in the selected period.
            visited = (
                _team_activity_qs(pls, fy, quarter, filters)
                .filter(status__in=COMPLETED_STATUSES, activity_type__in=VISIT_TYPES)
                .exclude(school_id__isnull=True)
                .values("school_id")
            )
            matching = schools.exclude(id__in=visited)
            title = "Schools Not Visited"
        elif metric == "not_trained":
            # The tile's own set: no training this FY by either route.
            matching = schools.filter(school_type__in=TRAINED_TYPES).exclude(
                id__in=trained_school_ids(pls.school_ref, fy=fy)
            )
            title = "Schools Not Trained"
        elif metric in ("cceos_on_track", "target"):
            # Team progress is the sum of each officer's, so both tiles open
            # the per-officer list rather than a list of schools.
            return {
                "title": "CCEOs On Track",
                "subtitle": "Target achievement by CCEO",
                "cceo_rows": PLAnalyticsService.cceo_performance(
                    pls, fy, quarter, filters
                )["rows"],
                "kind": "cceo_list",
            }
        else:
            matching = schools
            title = "Portfolio Schools"
        total = matching.count()
        rows = list(
            matching.select_related("district").only(*row_fields).order_by("name")[:200]
        )
        return {
            "title": title,
            "subtitle": (
                f"{total} schools"
                if total <= len(rows)
                else f"{total} schools · first {len(rows)} shown"
            ),
            "schools": rows,
            "kind": "kpi",
        }
