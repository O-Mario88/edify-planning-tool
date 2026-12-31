import logging
from datetime import date

from django.core.exceptions import EmptyResultSet
from django.db.models import Avg, Count, Q, Sum
from django.db.models.functions import TruncMonth
from apps.core.logging_filters import escape_control_characters
from apps.core.exceptions import BadRequest
from apps.core.enums import SsaIntervention
from apps.core.fy import get_operational_fy
from apps.schools.models import School
from apps.geography.models import Region
from apps.accounts.models import StaffProfile
from apps.partners.models import Partner, PartnerAssignment
from apps.activities.models import Activity
from apps.ssa.models import SsaRecord, SsaScore
from apps.ssa.presentation import build_ssa_score_summary
from apps.core_schools.models import (
    CorePlan,
    CoreActivitySlot,
    CoreSchoolProfile,
    cplan_id,
    cprof_id,
)
from apps.core_schools.services import PACKAGE_WORK_SLOTS
from apps.schools.lifecycle_service import active_schools

logger = logging.getLogger(__name__)


# A support slot counts toward the annual 4 + 4 package as soon as it has
# reached the calendar. Review and completion states remain counted as well:
# the same slot is still reserved and must not be planned a second time.
CORE_ALLOCATED_SLOT_STATUSES = frozenset(
    {
        "scheduled",
        # A partner-dated slot is a dated slot. The mirror writes the
        # activity's own status onto the slot, and a partner scheduling their
        # assignment writes "partner_scheduled" — which was missing here, so
        # the slot read as FREE: the package offered that sequence again, and
        # a staff member could book T1 on top of the partner's T1. Found while
        # fixing the partner path on 2026-09-17; "rescheduled" is the same
        # class of dated status and was missing for the same reason.
        "partner_scheduled",
        "partner scheduled",
        "rescheduled",
        "in_progress",
        "in progress",
        "evidence uploaded",
        "evidence_uploaded",
        "evidence accepted",
        "evidence_accepted",
        "awaiting_ia_verification",
        "submitted_to_pl",
        "ia pending",
        "iapending",
        "completed",
        "closed",
        "ia_verified",
        "iaverified",
        "accountant_confirmed",
        "accountantconfirmed",
        "returned",
        "returned_by_pl",
        "evidence returned",
        "evidence_returned",
        # Owner, 2026-09-27: core work planned from any page must stay counted
        # as V1..V4 / T1..T4. The Activity -> slot mirror copies the activity's
        # own status onto its slot, and these five are statuses a live
        # activity passes through — starting completion, waiting for its
        # Salesforce ID, returned by IA, handed to a partner, or waiting on the
        # school owner's approval. None was in this set, so the moment the
        # mirror wrote one the slot read FREE: the Core Schools row dropped the
        # visit, the chooser offered its number again, and the next booking
        # overwrote its activity_id, taking the V2 off My Plan.
        "completion_started",
        "completion started",
        "salesforce_id_required",
        "returned_by_ia",
        "assigned_to_partner",
        "awaiting_owner_approval",
    }
)


def core_slot_status(activity_status: str | None) -> str:
    """The status a package slot takes from the activity that fills it.

    The slot's own "Planned" means an OPEN slot, so an activity whose status
    is "planned" (booked, not yet dated) cannot be copied across as it is — it
    would hand the slot back to the package while the work still holds it.
    Every other status is the activity's own.
    """
    status = activity_status or ""
    if status.strip().lower() == "planned":
        return "Scheduled"
    return status


#: A slot whose work is done — completed, verified, confirmed or closed.
CORE_SLOT_DONE_LOWER = frozenset(
    {
        "completed",
        "closed",
        "ia_verified",
        "iaverified",
        "accountant_confirmed",
        "accountantconfirmed",
    }
)


def slot_state(status) -> str:
    """ "done", "planned" (dated, or held by a partner) or "open"."""
    if (status or "").strip().lower() in CORE_SLOT_DONE_LOWER:
        return "done"
    if CorePackageSchedulingService.status_is_taken(status):
        return "planned"
    return "open"


def package_marks(slots) -> list[dict]:
    """V1..V4 / T1..T4 as every Core surface shows them (owner, 2026-09-27):
    "All completed core visit and trainings have green scheduled/planned is
    blue." One mark per slot, past the fourth too, in its state."""
    words = {"done": "completed", "planned": "planned", "open": "not planned"}
    marks = []
    for slot in slots:
        letter = {"visit": "V", "training": "T"}.get(slot.activity_type, "A")
        state = slot_state(slot.status)
        label = f"{letter}{slot.sequence_number}"
        marks.append(
            {
                "label": label,
                "state": state,
                "word": words[state].capitalize(),
                "title": f"{label} {words[state]}",
            }
        )
    return marks


# How many missing CorePlan rows one page load will repair. See the call site.
SELF_HEAL_BATCH = 50

#: The slot states the right panel's Attention Needed counts as done.
RECOMMENDATION_DONE_STATUSES = frozenset(
    {
        "Completed",
        "Accountant Confirmed",
        "iaVerify",
        "ia_verified",
        "accountant_confirmed",
    }
)
#: Intervention Impact: the activity states that count a school as
#: supported, and the slot states that count its package work as done.
IMPACT_ACTIVE_STATUSES = (
    "planned",
    "scheduled",
    "rescheduled",
    "partner_scheduled",
    "in_progress",
    "completed",
    "accountant_confirmed",
)
IMPACT_COMPLETED_STATUSES = (
    "Completed",
    "Accountant Confirmed",
    "accountant_confirmed",
    "ia_verified",
    "IA Verified",
    "iaVerify",
)

CORE_SLOT_ORDINALS = {
    1: "First",
    2: "Second",
    3: "Third",
    4: "Fourth",
}


def core_training_q(prefix: str = ""):
    """Activities that are a Core School's package trainings.

    Core trainings are delivered through the standard in-school workflow with
    the course recorded (owner, 2026-09-15), so their activity type is not
    ``core_training``. What makes one a Core training is the package slot it
    fills; legacy ``core_training`` rows count too. A cluster session that
    fills a slot is not a staff school training and is excluded.
    """
    from django.db.models import Q

    slot_activity_ids = CoreActivitySlot.objects.filter(
        activity_type="training", activity_id__isnull=False
    ).values("activity_id")
    return (
        Q(**{f"{prefix}activity_type": "core_training"})
        | Q(**{f"{prefix}id__in": slot_activity_ids})
    ) & Q(**{f"{prefix}cluster__isnull": True})


def core_visit_q(prefix: str = ""):
    """Activities that are a Core School's package visits.

    A ``core_visit`` — what the Core Schools and Planning drawers book — or
    any visit that fills one of the package's visit slots, however it was
    booked (owner, 2026-09-27: counted "irrespective of where the visits
    scheduling ... is done from"; apps.core_schools.package_credit). The
    staff/partner split on a Core Schools row and the two-per-side caps count
    this, so they agree with the package's own "Visits n/4".
    """
    from django.db.models import Q

    from apps.core_schools.package_credit import (
        NON_PACKAGE_VISIT_PURPOSES,
        staff_data_collection_q,
    )

    slot_activity_ids = CoreActivitySlot.objects.filter(
        activity_type="visit", activity_id__isnull=False
    ).values("activity_id")
    # A donor, story, invitation or social visit is not package work (owner,
    # 2026-09-30), including one the Core Schools drawer booked as a
    # ``core_visit`` before that rule.
    return (
        (
            Q(**{f"{prefix}activity_type": "core_visit"})
            | Q(**{f"{prefix}id__in": slot_activity_ids})
        )
        & Q(**{f"{prefix}cluster__isnull": True})
        # Staff's own SSA Support is a package visit (owner, 2026-10-03).
        & (
            ~Q(**{f"{prefix}purpose_type__in": sorted(NON_PACKAGE_VISIT_PURPOSES)})
            | staff_data_collection_q(prefix)
        )
    )


class CorePackageSchedulingService:
    """One source of truth for the Core Schools 4 visits + 4 trainings rule.

    The activity lifecycle remains the authority for verification and Champion
    graduation. This service only answers whether support has been allocated
    on the calendar, which is the right signal for the operational scheduling
    cap and the live counts shown on the Core Schools list.
    """

    @staticmethod
    def _normalise_status(value: str | None) -> str:
        return (value or "").strip().lower()

    @classmethod
    def status_is_allocated(cls, status: str | None) -> bool:
        """Is a slot in this status taken?

        Split out of is_allocated so a caller reading many slots can ask by
        status alone — a values_list of 800 rows rather than 800 model
        instances — without re-deriving the rule or the normalisation.
        """
        return cls._normalise_status(status) in CORE_ALLOCATED_SLOT_STATUSES

    @classmethod
    def is_allocated(cls, slot: CoreActivitySlot) -> bool:
        return cls.status_is_allocated(slot.status)

    @classmethod
    def status_is_taken(cls, status: str | None) -> bool:
        """Is this slot spoken for — dated, OR handed to a partner?

        The same predicate `available_sequences` uses to decide a slot is no
        longer offerable. A slot a partner holds but has not yet dated is not
        "Scheduled", but it is committed: counting it keeps the package
        counters agreeing with the chooser, so a planner who hands two
        trainings to a partner sees two fewer open slots AND two more
        committed, rather than a chooser and a tile that contradict.
        """
        return (
            cls.status_is_allocated(status)
            or cls._normalise_status(status) == "assigned"
        )

    @classmethod
    def summary(cls, plan: CorePlan, slots=None) -> dict:
        # Taken, not merely dated: a visit handed to a partner who has not
        # dated it yet is still one of the package's four (owner, 2026-09-27:
        # counted "irrespective of where the visits scheduling or training
        # scheduling is done from"). The row used to count dated slots only
        # while the page's tiles and the row's own staff/partner split counted
        # the partner's held visits too, so "Visits 1/4 (staff 1/2 · partner
        # 1/2)" added up to two.
        slot_list = list(slots if slots is not None else plan.slots.all())
        visits = sum(
            cls.status_is_taken(slot.status)
            for slot in slot_list
            if slot.activity_type == "visit"
        )
        trainings = sum(
            cls.status_is_taken(slot.status)
            for slot in slot_list
            if slot.activity_type == "training"
        )
        visits_target = plan.visits_target or 4
        trainings_target = plan.trainings_target or 4
        package_complete = visits >= visits_target and trainings >= trainings_target
        return {
            "visits": visits,
            "trainings": trainings,
            "visits_target": visits_target,
            "trainings_target": trainings_target,
            "package_complete": package_complete,
            "package_status": "Package complete" if package_complete else "In progress",
        }

    @classmethod
    def first_visit_pending(cls, plan: CorePlan) -> bool:
        """Always False since 2026-09-17. Kept so its call sites stay readable.

        It used to answer "no visit of this package is on the calendar or
        handed to a partner yet", and five call sites turned that into a rule:
        the first Core visit of the fiscal year had to be SSA Support (owner,
        2026-09-15), so until one visit slot was taken the assignment drawer
        offered a single purpose, and a Core TRAINING could not be scheduled
        at all — the training path refused on a visit-slot question.

        Lifted on the owner's instruction (2026-09-17): "Lift all FY
        restriction and package restrictions. Only block staff visit schedule
        after 2 scheduling and block partner assignment and schedule after 2
        assignment and scheduling", and again, "can you make sure all
        restrictions are lifted throughout the platform". The caps that
        remain are the package's 2 + 2 split (owner, 2026-09-30), enforced in
        assert_can_schedule and assert_can_assign through `package_split`.

        A no-op rather than five deletions: a rule that has been lifted is
        worth being able to find, and the call sites read the same either way.
        """
        return False

    @classmethod
    def available_sequences(cls, plan: CorePlan, activity_type: str) -> list[int]:
        slots = plan.slots.filter(activity_type=activity_type).order_by(
            "sequence_number"
        )
        return [
            slot.sequence_number
            for slot in slots
            if not cls.is_allocated(slot)
            and cls._normalise_status(slot.status) != "assigned"
        ]

    @classmethod
    def available_options(cls, plan: CorePlan, activity_type: str) -> list[dict]:
        """Return only open slots with plain-language labels for the UI."""
        support_name = "Visit" if activity_type == "visit" else "Training"
        return [
            {
                "sequence": sequence,
                "label": f"{CORE_SLOT_ORDINALS.get(sequence, sequence)} {support_name}",
            }
            for sequence in cls.available_sequences(plan, activity_type)
        ]

    @classmethod
    def assert_can_schedule(
        cls,
        *,
        plan: CorePlan,
        school: School,
        activity_type: str,
        sequence_number: int,
        scheduled_for: date,
        is_partner_delivery: bool,
    ) -> CoreActivitySlot:
        """Lock a slot for this core support. One condition, and nothing else.

        Owner, 2026-09-17: "Lift all FY restriction and package restrictions.
        Only block staff visit schedule after 2 scheduling and block partner
        assignment and schedule after 2 assignment and scheduling."

        So the calendar no longer refuses anything. What used to be here and
        is gone: the package had to be scheduled inside its own fiscal year;
        staff support was released in the current operational quarter only and
        one at a time within it; and the 4 + 4 package was a hard ceiling, so a
        ninth piece of core support could not be planned at all even when the
        school needed it.

        Owner, 2026-09-30, replacing the 2026-09-28 caps: the package is "4
        visits and 4 trainings (2 each for staff and the other 2 for
        partners)". Staff take two of each and partners two of each, counted
        on the PACKAGE (`package_split`), not on a fiscal year: a package's
        work can land in more than one, and a cap that counted
        `fy=current_fy` would reset itself across the boundary. The dates are
        the planner's.
        """
        if activity_type not in {"visit", "training"}:
            raise BadRequest("Core support must be a visit or a training.")
        if school.school_type != "core":
            # The package is a Core school's alone (owner, 2026-09-25): a
            # Core Trained school is planned like a client school, from the
            # Planning page, whatever plan record an earlier stage left.
            raise BadRequest(
                f"{school.name} is not a Core school, so it takes no Core "
                "package support. Plan its work from the Planning page."
            )

        from apps.core_schools.package_split import (
            PARTNER,
            STAFF,
            assert_side_open,
        )

        assert_side_open(
            school,
            activity_type,
            PARTNER if is_partner_delivery else STAFF,
            fy=plan.fy,
        )

        return cls._free_slot(plan, activity_type, sequence_number)

    @classmethod
    def _free_slot(
        cls, plan: CorePlan, activity_type: str, sequence_number: int
    ) -> CoreActivitySlot:
        """The requested slot, or the next one free, creating it if need be.

        A slot is bookkeeping — which visit of the package this is — not a
        permission. With the package ceiling lifted it must not become one
        again by the back door: if the asked-for sequence is taken, the next
        free one answers, and if the package has run out of slots a new one is
        made. The id is deterministic (`cslot_id`), so this stays idempotent.
        """
        from apps.core_schools.models import cslot_id
        from apps.core_schools.services import CORE_SLOT_KIND_TO_TYPE

        existing = {
            slot.sequence_number: slot
            for slot in CoreActivitySlot.objects.select_for_update().filter(
                core_plan=plan, activity_type=activity_type
            )
        }
        # Taken, not merely allocated: a slot handed to a partner who has not
        # dated it yet ("Assigned") is the partner's, and giving it to this
        # booking would count one visit where there are two.
        slot = existing.get(sequence_number)
        if slot is not None and not cls.status_is_taken(slot.status):
            return slot

        for sequence in sorted(existing):
            candidate = existing[sequence]
            if not cls.status_is_taken(candidate.status):
                return candidate

        kind = next(
            (
                k
                for k, value in CORE_SLOT_KIND_TO_TYPE.items()
                if value == activity_type
            ),
            activity_type[:1],
        )
        next_sequence = (max(existing) if existing else 0) + 1
        slot, _created = CoreActivitySlot.objects.get_or_create(
            id=cslot_id(plan.school_id, kind, next_sequence, fy=plan.fy),
            defaults={
                "core_plan": plan,
                "school_id": plan.school_id,
                "intervention": plan.interventions[0]
                if getattr(plan, "interventions", None)
                else SsaIntervention.CHRISTLIKE_BEHAVIOUR.value,
                "activity_type": activity_type,
                "sequence_number": next_sequence,
            },
        )
        return slot

    @classmethod
    def reserve_existing_slot(
        cls, plan: CorePlan, activity_type: str, sequence_number: int | None = None
    ) -> CoreActivitySlot:
        """A slot for work that ALREADY EXISTS, without applying the caps.

        `assert_can_schedule` is the door for NEW work and enforces the
        two-per-side split. A backfill is recording work that was already
        planned -- refusing it would not prevent anything, it would only leave
        the package under-counting what is really on the calendar. The caller
        reports a package that ends up over its cap instead.
        """
        return cls._free_slot(plan, activity_type, sequence_number or 1)

    @classmethod
    def assert_can_assign(
        cls,
        *,
        plan: CorePlan,
        school: School,
        activity_type: str,
        sequence_number: int,
    ) -> CoreActivitySlot:
        """Reserve a slot for a partner hand-over while the partner's side of
        the package has room (owner, 2026-09-30: two of the visits and two of
        the trainings are the partner's).

        The requested slot, or the next free one — made past the fourth when
        cluster sessions or older work have taken the four — exactly as a
        staff booking gets (`_free_slot`). It used to refuse once the whole
        4 + 4 package was taken and to accept only an untouched requested
        slot, so a partner hand-over could be refused while the partner's own
        half was empty.
        """
        from apps.core_schools.package_split import PARTNER, assert_side_open

        if activity_type not in {"visit", "training"}:
            raise BadRequest("Core support must be a visit or a training.")
        assert_side_open(school, activity_type, PARTNER, fy=plan.fy)
        return cls._free_slot(plan, activity_type, sequence_number or 1)

    @classmethod
    def commit_schedule(
        cls,
        slot: CoreActivitySlot,
        *,
        activity_id: str,
        scheduled_for,
        scheduled_month: str,
        scheduled_week,
        assigned_staff_id: str,
        partner_id: str | None = None,
    ) -> CoreActivitySlot:
        """Mark a locked slot Scheduled against its created activity.

        The commit half of `assert_can_schedule`. It used to live in the two
        views that call the pair, as identical copy-pasted blocks -- so the
        4 + 4 policy's guard was in this class while the state it protects was
        written elsewhere, and a third caller could lock a slot and then write
        any status it liked. Guard and commit belong to the same owner.
        """
        slot.status = "Scheduled"
        slot.activity_id = activity_id
        slot.scheduled_for = scheduled_for
        slot.scheduled_month = scheduled_month
        slot.scheduled_week = scheduled_week
        slot.assigned_staff_id = assigned_staff_id
        if partner_id:
            slot.assigned_partner_id = partner_id
            slot.owner = "partner"
        else:
            slot.owner = "staff"
        slot.save()
        return slot

    @classmethod
    def commit_assign(
        cls, slot: CoreActivitySlot, *, partner_id: str, partner_name: str
    ) -> CoreActivitySlot:
        """Reserve a locked slot for a partner (the commit half of
        `assert_can_assign`)."""
        slot.status = "Assigned"
        slot.assigned_partner_id = partner_id
        slot.assigned_partner_name = partner_name
        slot.owner = "partner"
        slot.save()
        return slot


def build_sparkline_path(
    values: list, width: int = 60, height: int = 20, padding: int = 2
) -> str:
    """Builds a simple SVG path `d` attribute from a list of real values."""
    if not values:
        return ""
    if len(values) == 1:
        mid = height / 2
        return f"M {padding} {mid:.1f} L {width - padding} {mid:.1f}"

    vmin, vmax = min(values), max(values)
    rng = (vmax - vmin) or 1
    step = (width - 2 * padding) / (len(values) - 1)
    points = []
    for i, v in enumerate(values):
        x = padding + i * step
        y = height - padding - ((v - vmin) / rng) * (height - 2 * padding)
        points.append((x, y))
    d = f"M {points[0][0]:.1f} {points[0][1]:.1f}"
    for x, y in points[1:]:
        d += f" L {x:.1f} {y:.1f}"
    return d


class CoreSchoolsService:
    @staticmethod
    def base_queryset(user, *, lens: str = "direct"):
        """The core schools a lens may show.

        Two lenses, two disjoint sets, and the caller must say which it means:

        * ``direct`` — the core schools assigned to this person. This is the
          operational list: it carries Schedule Visit, Schedule Training,
          Assign Partner and Upload Assessment, so it may only contain schools
          those buttons will actually work on.
        * ``oversight`` — a supervisor's supervisees' core schools, read-only.

        The page used to build its list from `analytics._scoped_schools`, which
        is the aggregate scope — own **plus** team. A Programme Lead therefore
        opened Core Schools onto their CCEOs' packages with every operational
        control live beside them; on this deployment that was 103 core schools
        for a lead who is directly assigned none.
        """
        from apps.core.scoping import (
            direct_portfolio_schools,
            resolve_user_scope,
            team_oversight_schools,
        )
        from apps.schools.models import School

        scope = resolve_user_scope(user)
        base = active_schools()
        if lens == "oversight":
            qs = team_oversight_schools(scope, base=base)
        else:
            qs = direct_portfolio_schools(scope)
        return (qs if qs is not None else School.objects.none()).filter(
            school_type="core"
        ), scope

    @staticmethod
    def get_core_schools(user, filters: dict, *, lens: str = "direct"):
        """Scopes and filters core schools for the page."""
        core_schools_qs, scope = CoreSchoolsService.base_queryset(user, lens=lens)

        # 1. Self-healing check: ensure all core schools have a CorePlan for the current FY
        #
        # Bounded. This runs on every page load over the whole scoped set, and
        # a country role's set is every core school in the deployment — 1,407
        # here — so an unbounded `list()` pulled the entire table into memory
        # to find the handful with no plan. The cap is per request and the work
        # is idempotent, so a large backlog drains over successive loads
        # instead of making one load pay for all of it.
        fy = filters.get("fy") or get_operational_fy()
        CoreSchoolsService.self_heal_plans(core_schools_qs, fy, user)
        CoreSchoolsService.carry_packages_forward(core_schools_qs, fy)

        # 2. Apply filters
        #
        # Search runs last, over the already-scoped and already-filtered set, so
        # a query can only ever narrow what the user could reach anyway. Core
        # Schools shipped with no search at all: the only way to reach one
        # school in a paginated matrix was to page through it.
        search_q = str(filters.get("q") or "").strip()
        if search_q:
            core_schools_qs = core_schools_qs.filter(
                Q(name__icontains=search_q)
                | Q(school_id__icontains=search_q)
                | Q(district__name__icontains=search_q)
                | Q(sub_county__name__icontains=search_q)
                | Q(account_owner_name_raw__icontains=search_q)
            )

        region_id = filters.get("region")
        if region_id and region_id != "All":
            core_schools_qs = core_schools_qs.filter(region_id=region_id)

        district_id = filters.get("district")
        if district_id and district_id != "All":
            core_schools_qs = core_schools_qs.filter(district_id=district_id)

        staff_id = filters.get("staff")
        if staff_id and staff_id != "All":
            core_schools_qs = core_schools_qs.filter(account_owner_id=staff_id)

        partner_id = filters.get("partner")
        if partner_id and partner_id != "All":
            # Filter core schools with partner assignments
            assigned_school_ids = PartnerAssignment.objects.filter(
                partner_id=partner_id, school__school_type="core"
            ).values_list("school_id", flat=True)
            core_schools_qs = core_schools_qs.filter(id__in=assigned_school_ids)

        # More filters drawer filters
        school_type_filter = filters.get("school_type_filter")
        if school_type_filter and school_type_filter != "All":
            core_schools_qs = core_schools_qs.filter(school_type=school_type_filter)

        ssa_status = filters.get("ssa_status")
        if ssa_status and ssa_status != "All":
            core_schools_qs = core_schools_qs.filter(current_fy_ssa_status=ssa_status)

        partner_assigned = filters.get("partner_assigned")
        if partner_assigned and partner_assigned != "All":
            # With a partner now: a school withdrawn from its partner is
            # unassigned again.
            assigned_ids = (
                PartnerAssignment.objects.filter(school__school_type="core")
                .exclude(status__in=PartnerAssignment.RELEASED_STATUSES)
                .values_list("school_id", flat=True)
            )
            if partner_assigned == "assigned":
                core_schools_qs = core_schools_qs.filter(id__in=assigned_ids)
            elif partner_assigned == "unassigned":
                core_schools_qs = core_schools_qs.exclude(id__in=assigned_ids)

        # Newest first, as School's default ordering, with `id` settling
        # schools created in the same instant (imports and seeds share a
        # timestamp): without it the rows on a page changed between loads
        # (owner-approved, 2026-09-24 A+ audit F-G).
        return core_schools_qs.order_by("-created_at", "id")

    @staticmethod
    def carry_packages_forward(core_schools_qs, fy: str) -> int:
        """Give a Core school that already has a package its package for
        ``fy``, when that is the running year or a later one.

        ``self_heal_plans`` makes a school's FIRST package and needs its
        confirmed baseline assessment for that. A school that had a package
        last year is already onboarded: without this its new year's row read
        "Package unavailable" and every door answered "no active core
        package" until an assessment was confirmed again (owner, 2026-10-02).
        The same bound a load as the self-heal, and nothing to do once every
        school has its year.
        """
        from apps.core_schools.services import (
            CORE_PLAN_CLOSED_STATUSES,
            ensure_core_plan,
        )

        if str(fy) < str(get_operational_fy()):
            return 0
        have = CorePlan.objects.filter(fy=fy).values_list("school_id", flat=True)
        onboarded = CorePlan.objects.exclude(
            status__in=CORE_PLAN_CLOSED_STATUSES
        ).values_list("school_id", flat=True)
        waiting = list(
            core_schools_qs.filter(school_id__in=onboarded)
            .exclude(school_id__in=have)
            .order_by("-created_at", "pk")[:SELF_HEAL_BATCH]
        )
        made = 0
        for school in waiting:
            if ensure_core_plan(school, fy) is not None:
                made += 1
        return made

    @staticmethod
    def self_heal_plans(core_schools_qs, fy: str, user) -> int:
        """Give every core school in the reader's scope its package for ``fy``.

        This still runs on the page load (the page needs the plans to exist),
        so it has to be cheap when there is nothing to do and bounded when
        there is. Two production defects shaped it (performance rescue,
        2026-09-23):

        * The SSA gate used to be applied in Python, after the batch was cut.
          A school with no confirmed SSA can never be healed, so once 50 such
          schools existed they were re-selected on every load, logged 50
          warnings, and no school after them was ever reached.
        * Each healed school cost ~11 statements (plan, profile and nine
          ``get_or_create`` slots), so a country-scope load wrote ~550 rows
          one at a time — 3 of the 6 seconds of a Country Director request on
          a 16,000-school estate.

        The gate is now part of the query, and a batch is written with three
        conflict-tolerant bulk statements. The ids are deterministic, so two
        readers healing the same school at once converge on the same rows
        instead of racing. If a batch conflicts in a way ids cannot resolve
        (a hand-made profile under another id), it falls back to the original
        audited per-school path so one odd row cannot block the rest.
        """
        from django.db import IntegrityError, transaction
        from django.db.models import Exists, OuterRef

        has_confirmed_ssa = SsaRecord.objects.filter(
            school_id=OuterRef("pk"),
            deleted_at__isnull=True,
            verification_status="confirmed",
        )
        uninitialized_schools = list(
            core_schools_qs.exclude(
                school_id__in=CorePlan.objects.filter(fy=fy).values_list(
                    "school_id", flat=True
                )
            )
            .filter(Exists(has_confirmed_ssa))
            # School's own ordering (newest first) decides which schools a
            # batch reaches first, exactly as before the bulk rewrite; the
            # pk only breaks ties so the batch is deterministic.
            .order_by("-created_at", "pk")[:SELF_HEAL_BATCH]
        )
        if not uninitialized_schools:
            return 0
        interventions = [i.value for i in SsaIntervention]
        # One bounded query for the cohort, rather than one reverse-FK
        # lookup per school.  Keep this portable across PostgreSQL and the
        # SQLite test database by selecting the first row per school in
        # Python from an explicitly ordered result set.
        latest_ssa_by_school = {}
        confirmed_records = SsaRecord.objects.filter(
            school_id__in=[school.id for school in uninitialized_schools],
            deleted_at__isnull=True,
            verification_status="confirmed",
        ).order_by("school_id", "-date_of_ssa", "-created_at")
        for record in confirmed_records:
            latest_ssa_by_school.setdefault(record.school_id, record)

        # Provenance for auto-created plans/slots — same shape as the
        # audited onboard() path (created_by_id/created_by_name), so a
        # self-healed record is never indistinguishable from a hand-made
        # one with no author on file.
        actor_id = getattr(user, "user_id", None) or getattr(user, "id", None)
        actor_name = getattr(user, "name", None) or "System (auto-heal)"
        healable = [s for s in uninitialized_schools if s.id in latest_ssa_by_school]
        try:
            with transaction.atomic():
                CoreSchoolsService._bulk_heal(
                    healable,
                    latest_ssa_by_school,
                    fy,
                    interventions,
                    actor_id,
                    actor_name,
                )
            return len(healable)
        except IntegrityError:
            logger.warning(
                "Bulk core-plan self-heal conflicted for FY %s; healing the "
                "batch one school at a time.",
                escape_control_characters(str(fy)),
            )
        CoreSchoolsService._heal_one_by_one(
            healable, latest_ssa_by_school, fy, interventions, actor_id, actor_name
        )
        return len(healable)

    @staticmethod
    def _bulk_heal(
        schools, latest_ssa_by_school, fy, interventions, actor_id, actor_name
    ):
        from apps.core_schools.models import CoreActivitySlot, cslot_id
        from apps.core_schools.services import (
            CORE_PACKAGE_SPEC,
            CORE_SLOT_KIND_TO_TYPE,
        )

        interventions = interventions or ["christlike_behaviour"]
        plans = [
            CorePlan(
                id=cplan_id(s.school_id, fy=fy),
                school_id=s.school_id,
                fy=fy,
                status="Active",
                baseline_average=latest_ssa_by_school[s.id].average_score,
                baseline_ssa_record_id=latest_ssa_by_school[s.id].id,
                created_by_id=actor_id,
                created_by_name=actor_name,
            )
            for s in schools
        ]
        # A concurrent reader healing the same school writes the same
        # deterministic id, so a conflict here means the row already exists.
        CorePlan.objects.bulk_create(plans, ignore_conflicts=True)
        # update_or_create semantics: an existing profile (a prior FY's) is
        # re-pointed at this FY's plan, exactly as the per-school path does.
        CoreSchoolProfile.objects.bulk_create(
            [
                CoreSchoolProfile(
                    id=cprof_id(plan.school_id),
                    school_id=plan.school_id,
                    core_plan_id=plan.id,
                    core_start_fy=fy,
                )
                for plan in plans
            ],
            update_conflicts=True,
            unique_fields=["id"],
            update_fields=["school_id", "core_plan", "core_start_fy", "updated_at"],
        )
        # get_or_create semantics on the deterministic slot id: never
        # overwrite a slot that already carries scheduling state.
        CoreActivitySlot.objects.bulk_create(
            [
                CoreActivitySlot(
                    id=cslot_id(plan.school_id, kind, seq, fy=plan.fy),
                    core_plan_id=plan.id,
                    school_id=plan.school_id,
                    intervention=interventions[(seq - 1) % len(interventions)],
                    activity_type=CORE_SLOT_KIND_TO_TYPE[kind],
                    sequence_number=seq,
                )
                for plan in plans
                for kind, count in CORE_PACKAGE_SPEC
                for seq in range(1, count + 1)
            ],
            ignore_conflicts=True,
        )

    @staticmethod
    def _heal_one_by_one(
        uninitialized_schools,
        latest_ssa_by_school,
        fy,
        interventions,
        actor_id,
        actor_name,
    ):
        from django.db import transaction

        for s in uninitialized_schools:
            latest = latest_ssa_by_school.get(s.id)
            if not latest:
                # SSA gate: mirrors the official onboard() path, which
                # only ever runs after IA has verified an SSA-backed
                # candidate (services.verify_candidate). Without a real
                # SSA record there is no legitimate baseline to onboard
                # against, so skip rather than silently fabricating a
                # 0.0 baseline for this FY.
                logger.warning(
                    "Skipping self-heal for core school %s: no SSA record "
                    "on file to gate onboarding against.",
                    escape_control_characters(str(s.school_id)),
                )
                continue
            baseline_avg = latest.average_score
            plan_id = cplan_id(s.school_id, fy=fy)
            try:
                with transaction.atomic():
                    plan, _ = CorePlan.objects.update_or_create(
                        id=plan_id,
                        defaults={
                            "school_id": s.school_id,
                            "fy": fy,
                            "status": "Active",
                            "baseline_average": baseline_avg,
                            "baseline_ssa_record_id": latest.id,
                            "created_by_id": actor_id,
                            "created_by_name": actor_name,
                        },
                    )
                    CoreSchoolProfile.objects.update_or_create(
                        id=cprof_id(s.school_id),
                        defaults={
                            "school_id": s.school_id,
                            "core_plan": plan,
                            "core_start_fy": fy,
                        },
                    )
                    # Canonical 9-slot package (assessment + 4v + 4t) via
                    # the shared helper so this self-heal path can never
                    # drift from the onboard path.
                    from apps.core_schools.services import create_package_slots

                    create_package_slots(
                        plan, s.school_id, interventions, actor_id, actor_name
                    )
            except Exception as e:
                # Lazy %-args rather than an f-string: the filter that
                # escapes line breaks works on the record's arguments, and
                # a message already formatted has nothing left to clean.
                logger.error(
                    "Error auto-onboarding core school %s: %s",
                    escape_control_characters(str(s.school_id)),
                    escape_control_characters(str(e)),
                )


class CorePackageProgressService:
    @staticmethod
    def get_matrix_data(core_schools_qs, fy: str) -> list[dict]:
        """Prepares matrix progress rows for the dashboard."""
        iterator = list(
            core_schools_qs.select_related("district", "region", "sub_county")
            if hasattr(core_schools_qs, "select_related")
            else core_schools_qs
        )
        school_ids = [school.school_id for school in iterator]
        db_ids = [school.id for school in iterator]

        plans = CorePlan.objects.filter(
            school_id__in=school_ids, fy=fy
        ).prefetch_related("slots")
        plans_map = {p.school_id: p for p in plans}

        # The matrix is paginated, so load each visible school's latest
        # confirmed assessment and all eight scores in two bounded queries.
        # This lets the expandable recommendation show saved intervention
        # scores without issuing a query for every core school card.
        latest_ssa_by_school = {}
        confirmed_ssa_records = (
            SsaRecord.objects.filter(
                school_id__in=db_ids,
                fy=fy,
                deleted_at__isnull=True,
                verification_status="confirmed",
            )
            .prefetch_related("scores")
            .order_by("school_id", "-date_of_ssa", "-created_at")
        )
        for record in confirmed_ssa_records:
            latest_ssa_by_school.setdefault(record.school_id, record)
        # The Assessment cell is the year's SSA record, whatever entered it
        # (owner, 2026-10-16: "Core package only track visits and trainings").
        from apps.ssa.pl_confirmation import core_assessment_cells

        assessment_cells = core_assessment_cells(db_ids, fy)

        # Load cluster names
        from apps.clusters.models import Cluster

        cluster_ids = [school.cluster_id for school in iterator if school.cluster_id]
        clusters = Cluster.objects.filter(id__in=cluster_ids, deleted_at__isnull=True)
        clusters_map = {c.id: c.name for c in clusters}

        owner_ids = {
            school.account_owner_id for school in iterator if school.account_owner_id
        }
        staff_names_by_owner_id = {}
        if owner_ids:
            for staff in (
                StaffProfile.objects.filter(deleted_at__isnull=True)
                .filter(Q(id__in=owner_ids) | Q(user_id__in=owner_ids))
                .select_related("user")
            ):
                if staff.user_id and staff.user.name:
                    staff_names_by_owner_id[staff.id] = staff.user.name
                    staff_names_by_owner_id[staff.user_id] = staff.user.name

        # Load project assignment counts
        from apps.projects.models import ProjectSchoolAssignment

        project_counts = (
            ProjectSchoolAssignment.objects.filter(school_id__in=db_ids)
            .values("school_id")
            .annotate(count=Count("id"))
        )
        project_counts_map = {
            item["school_id"]: item["count"] for item in project_counts
        }

        # Partner support, as one grouped read. The compact row shows it beside
        # the visit and training counts because "is anyone else carrying part
        # of this package" is one of the nine facts §15 asks a core row for.
        # Handovers a partner still holds: one withdrawn or handed back is
        # no longer "assigned" (2026-09-27 — the row kept counting it).
        partner_counts_map = {
            item["school_id"]: item["count"]
            for item in PartnerAssignment.objects.filter(school_id__in=db_ids)
            .exclude(status=PartnerAssignment.STATUS_RETURNED_TO_STAFF)
            .values("school_id")
            .annotate(count=Count("id"))
        }

        # The staff and partner halves of each package's visits (owner,
        # 2026-09-15: staff schedule two, a partner is assigned two), from
        # the same rule the Schedule and Assign buttons grey out on.
        from apps.planning.visit_gate import (
            CORE_PARTNER_TRAINING_CAP,
            CORE_STAFF_TRAINING_CAP,
            visit_gates,
        )

        gate_map = visit_gates(iterator, fy)

        # Group trainings a school is on the list of this year that fill no
        # slot of its package: its half already had its two (owner,
        # 2026-10-02 — a group training counts in the package, on the half of
        # whoever delivers it). Said on the row, so a training the school
        # takes is never simply missing from it.
        from apps.activities.models import ClusterActivityAttendance
        from apps.core_schools import package_year

        in_a_slot = {
            (plan.school_id, slot.activity_id)
            for plan in plans
            for slot in plan.slots.all()
            if slot.activity_id
        }
        code_of_school = {school.id: school.school_id for school in iterator}
        extra_group_trainings: dict[str, int] = {}
        for school_pk, activity_id in (
            ClusterActivityAttendance.objects.filter(
                school_id__in=db_ids,
                invited=True,
                activity__fy=fy,
                activity__deleted_at__isnull=True,
                activity__activity_type__in=package_year.CLUSTER_TRAINING_TYPES,
                activity__status__in=package_year.SESSION_LIVE_STATUSES,
            )
            .values_list("school_id", "activity_id")
            .distinct()
        ):
            if (code_of_school[school_pk], activity_id) not in in_a_slot:
                extra_group_trainings[school_pk] = (
                    extra_group_trainings.get(school_pk, 0) + 1
                )

        # Prefetch school geo details and latest SSA
        schools_data = []
        for s in iterator:
            plan = plans_map.get(s.school_id)
            gate = gate_map[s.id]

            # Calculate the average and recommendation bands from the actual
            # saved intervention scores, not the denormalized record average.
            latest_ssa = latest_ssa_by_school.get(s.id)
            ssa_summary = build_ssa_score_summary(
                [
                    {"intervention": score.intervention, "score": score.score}
                    for score in latest_ssa.scores.all()
                ]
                if latest_ssa
                else []
            )
            score_val = ssa_summary["average_score"]

            # Map score to percentage and label
            score_pct = None
            score_label = "No SSA"
            badge_class = "bg-slate-50 text-slate-400 border-slate-200"
            if score_val is not None:
                score_pct = round(score_val * 10)
                if score_pct < 50:
                    score_label = "Needs Support"
                    badge_class = "bg-rose-50 text-rose-700 border-rose-200"
                elif score_pct < 70:
                    score_label = "Average"
                    badge_class = "bg-amber-50 text-amber-600 border-amber-200"
                elif score_pct < 80:
                    score_label = "Improving"
                    badge_class = "bg-emerald-50 text-emerald-600 border-emerald-200"
                else:
                    score_label = "Strong"
                    badge_class = "bg-emerald-100 text-emerald-800 border-emerald-400"

            # Map slots status
            visits = []
            trainings = []
            v_slots = []
            t_slots = []
            assessment_cell = assessment_cells[s.id]

            if plan:
                # Sorted in Python: `.order_by` on a prefetched relation issues a
                # fresh query per plan (2026-09-06).
                slots = sorted(plan.slots.all(), key=lambda sl: sl.sequence_number or 0)
                v_slots = [sl for sl in slots if sl.activity_type == "visit"]
                t_slots = [sl for sl in slots if sl.activity_type == "training"]

                for seq in range(1, 5):
                    slot = next(
                        (sl for sl in v_slots if sl.sequence_number == seq), None
                    )
                    visits.append(CorePackageProgressService._serialize_slot_ui(slot))

                for seq in range(1, 5):
                    slot = next(
                        (sl for sl in t_slots if sl.sequence_number == seq), None
                    )
                    trainings.append(
                        CorePackageProgressService._serialize_slot_ui(slot)
                    )
            else:
                # Default empty slots
                for _ in range(4):
                    visits.append(
                        {
                            "status": "Missing",
                            "pill_class": "bg-rose-50 text-rose-700 border-rose-200",
                            "label": "Miss",
                        }
                    )
                    trainings.append(
                        {
                            "status": "Missing",
                            "pill_class": "bg-rose-50 text-rose-700 border-rose-200",
                            "label": "Miss",
                        }
                    )

            # The next piece of the package nobody has planned yet. "Missing"
            # meant "not completed", so a school whose V1 was booked from the
            # Planning page read "Missing First Visit" beside "Visits 1/4"
            # (owner, 2026-09-27: planned work is counted, wherever it was
            # booked). A booked slot is not missing; the Visits and Trainings
            # counts say how much is planned, and the slot pills what is done.
            next_missing_milestone = "All Packages are Complete"
            seq_names = {1: "First", 2: "Second", 3: "Third", 4: "Fourth"}

            def _planned(slot) -> bool:
                return bool(
                    slot and CorePackageSchedulingService.status_is_taken(slot.status)
                )

            for seq in range(1, 5):
                slot_v = (
                    next((sl for sl in v_slots if sl.sequence_number == seq), None)
                    if plan
                    else None
                )
                if not _planned(slot_v):
                    next_missing_milestone = f"Missing {seq_names[seq]} Visit"
                    break
                slot_t = (
                    next((sl for sl in t_slots if sl.sequence_number == seq), None)
                    if plan
                    else None
                )
                if not _planned(slot_t):
                    next_missing_milestone = f"Missing {seq_names[seq]} Training"
                    break

            visit_marks = package_marks(v_slots)
            training_marks = package_marks(t_slots)

            cluster_name = clusters_map.get(s.cluster_id, "—") if s.cluster_id else "—"
            project_count = project_counts_map.get(s.id, 0)
            if plan:
                package_summary = CorePackageSchedulingService.summary(plan, slots)
                blocked_reason = (
                    "Package complete" if package_summary["package_complete"] else None
                )
            else:
                package_summary = {
                    "visits": 0,
                    "trainings": 0,
                    "visits_target": 4,
                    "trainings_target": 4,
                    "package_complete": False,
                    "package_status": "Package unavailable",
                }
                blocked_reason = "Core package unavailable"

            schools_data.append(
                {
                    "id": s.id,
                    "school_id": s.school_id,
                    "name": s.name,
                    # A school uploaded with an unmatched district has
                    # neither a district nor a region on record.
                    "geo_label": " / ".join(
                        part.name for part in (s.district, s.region) if part
                    )
                    or "—",
                    "district_name": s.district.name if s.district else "—",
                    "district_id": s.district_id,
                    "sub_county_name": s.sub_county.name if s.sub_county else "—",
                    "sub_county_id": s.sub_county_id,
                    "shipping_address": s.shipping_address or "—",
                    "school_type": s.get_school_type_display(),
                    "phone": s.primary_contact_phone or s.school_phone or "—",
                    "school_contact": s.primary_contact_name or "—",
                    "account_owner_id": s.account_owner_id,
                    "staff_name": staff_names_by_owner_id.get(s.account_owner_id)
                    or s.account_owner_name_raw
                    or "Unassigned",
                    "enrolment": s.enrollment or 0,
                    "data_quality_score": s.data_quality_score,
                    "data_quality_status": s.data_quality_status,
                    "is_clustered": s.cluster_status == "clustered"
                    or s.cluster_id is not None,
                    # The id travels with the name so the row can link to the
                    # cluster's profile (owner, 2026-09-07: cluster names are
                    # links, like school names).
                    "cluster_id": s.cluster_id,
                    "cluster_name": cluster_name,
                    "project_assignment_count": project_count,
                    "partner_support_count": partner_counts_map.get(s.id, 0),
                    "extra_group_training_count": extra_group_trainings.get(s.id, 0),
                    "score_pct": score_pct,
                    "score_label": score_label,
                    "score_badge_class": badge_class,
                    "has_ssa": latest_ssa is not None,
                    "has_ssa_scores": ssa_summary["has_scores"],
                    "ssa_average": ssa_summary["average_score"],
                    "ssa_average_tone": ssa_summary["average_tone"],
                    "ssa_groups": ssa_summary["groups"],
                    "assessment": assessment_cell,
                    # The same record as the cell, so a row that says
                    # Complete never asks for an assessment on file.
                    "assessment_completed": assessment_cell["status"] == "Complete",
                    "visits": visits,
                    "trainings": trainings,
                    "visit_marks": visit_marks,
                    "training_marks": training_marks,
                    "visits_done": sum(m["state"] == "done" for m in visit_marks),
                    "trainings_done": sum(m["state"] == "done" for m in training_marks),
                    "scheduled_visit_count": package_summary["visits"],
                    "scheduled_training_count": package_summary["trainings"],
                    "visits_target": package_summary["visits_target"],
                    "trainings_target": package_summary["trainings_target"],
                    "package_complete": package_summary["package_complete"],
                    "package_status": package_summary["package_status"],
                    # The row's Training and Assign entries follow the
                    # package's 2 + 2 split below, not the whole package: a
                    # cluster session can fill a slot without being anyone's
                    # half (owner, 2026-09-30).
                    "core_package_available": bool(plan),
                    "blocked_reason": blocked_reason,
                    # The package's 2 + 2 split (owner, 2026-09-30), from the
                    # count every core door asks (`package_split`). Staff's
                    # two visits and two trainings grey their own entries;
                    # the Assign entry greys once the partner's two visits
                    # and two trainings are all held.
                    "staff_visit_count": gate.staff_visits,
                    "staff_visits_cap": gate.staff_cap,
                    "staff_can_schedule_visit": gate.staff_can_schedule,
                    "staff_visit_reason": gate.staff_reason,
                    "staff_training_count": gate.staff_trainings,
                    "staff_trainings_cap": CORE_STAFF_TRAINING_CAP,
                    "staff_trainings_open": gate.staff_trainings_open,
                    "partner_visit_count": gate.partner_held_visits,
                    "partner_visits_cap": gate.partner_cap,
                    "partner_training_count": gate.partner_held_trainings,
                    "partner_trainings_cap": CORE_PARTNER_TRAINING_CAP,
                    "can_assign_partner_visit": gate.can_assign_partner,
                    "assign_visit_reason": gate.assign_reason,
                    "next_missing_milestone": next_missing_milestone,
                }
            )

        return schools_data

    @staticmethod
    def _serialize_slot_ui(slot) -> dict:
        if not slot:
            return {
                "status": "Missing",
                "pill_class": "bg-rose-50 text-rose-700 border-rose-200",
                "label": "Miss",
            }

        status = slot.status.lower()
        if status in [
            "completed",
            "completed_at",
            "accountantconfirmed",
            "accountant_confirmed",
            "ia_verified",
            "iaverified",
        ]:
            if slot.ia_verification_status == "confirmed" or status in [
                "ia_verified",
                "iaverified",
            ]:
                return {
                    "status": "Verified",
                    "pill_class": "bg-emerald-100 text-emerald-900 border-emerald-300",
                    "label": "✔",
                }
            return {
                "status": "Completed",
                "pill_class": "bg-emerald-50 text-emerald-700 border-emerald-200",
                "label": "✔",
            }
        elif status in [
            "scheduled",
            "assigned",
            "in_progress",
            "in progress",
            # Dated by a partner, moved, handed over or being completed: the
            # slot is booked (owner, 2026-09-27 — every planned visit counts).
            "partner_scheduled",
            "partner scheduled",
            "rescheduled",
            "assigned_to_partner",
            "awaiting_owner_approval",
            "completion_started",
            "completion started",
        ]:
            return {
                "status": "Scheduled",
                "pill_class": "edify-primary-soft edify-primary-text edify-primary-border",
                "label": "Sch",
            }
        elif status in [
            "evidence uploaded",
            "evidence_uploaded",
            "evidence accepted",
            "evidence_accepted",
            "awaiting_ia_verification",
            "submitted_to_pl",
            "salesforce_id_required",
            "iapending",
            "ia pending",
        ]:
            return {
                "status": "Verification Pending",
                "pill_class": "bg-purple-50 text-purple-700 border-purple-200",
                "label": "Pending",
            }
        elif status in [
            "returned",
            "returned_by_pl",
            "returned_by_ia",
            "evidence returned",
            "evidence_returned",
        ]:
            return {
                "status": "Returned",
                "pill_class": "bg-rose-100 text-rose-800 border-rose-300",
                "label": "Ret",
            }
        elif status in ["planned", "not_planned", "pending"]:
            return {
                "status": "Pending",
                "pill_class": "bg-amber-50 text-amber-700 border-amber-200",
                "label": "Pend",
            }
        else:
            return {
                "status": "Missing",
                "pill_class": "bg-rose-50 text-rose-700 border-rose-200",
                "label": "Miss",
            }


class CorePlanningService:
    @staticmethod
    def get_planning_queue(core_schools_qs, fy: str) -> list[dict]:
        """Prepares items for the Core Schools Planning Queue."""
        if hasattr(core_schools_qs, "values_list"):
            school_ids = list(core_schools_qs.values_list("school_id", flat=True))
            school_pks = list(core_schools_qs.values_list("id", flat=True))
        else:
            school_ids = [s.school_id for s in core_schools_qs]
            school_pks = [s.id for s in core_schools_qs]

        plans = CorePlan.objects.filter(
            school_id__in=school_ids, fy=fy
        ).prefetch_related("slots")
        plans_map = {p.school_id: p for p in plans}

        # Load staff and partner details to map names
        staff_map = {
            sp.user_id: sp.user.name
            for sp in StaffProfile.objects.all().select_related("user")
        }
        partner_map = {p.id: p.name for p in Partner.objects.all()}
        # One query each for partner assignments and latest confirmed SSA,
        # instead of two per school (2026-09-06).
        assigned_partner_by_school = {}
        for school_id, partner_id in (
            # Keyed by the School pk, not the business code: matched against
            # the codes, this and the SSA read below found nothing, so every
            # queue row read "Assessment Required" and "Unassigned".
            PartnerAssignment.objects.filter(
                school_id__in=school_pks,
                status__in=PartnerAssignment.UNSCHEDULED_STATUSES,
            )
            .order_by("school_id", "-created_at")
            .values_list("school_id", "partner_id")
        ):
            assigned_partner_by_school.setdefault(school_id, partner_id)
        latest_confirmed_ssa_by_school = {}
        for rec in SsaRecord.objects.filter(
            school_id__in=school_pks,
            fy=fy,
            deleted_at__isnull=True,
            verification_status="confirmed",
        ).order_by("school_id", "-date_of_ssa", "-created_at"):
            latest_confirmed_ssa_by_school.setdefault(rec.school_id, rec)
        # Each latest record's lowest intervention score, read for the whole
        # page at once (it was one query per school row).
        lowest_score_by_record = {}
        latest_ids = [rec.id for rec in latest_confirmed_ssa_by_school.values()]
        if latest_ids:
            for score in SsaScore.objects.filter(ssa_record_id__in=latest_ids).order_by(
                "ssa_record_id", "score"
            ):
                lowest_score_by_record.setdefault(score.ssa_record_id, score)

        queue_data = []
        iterator = (
            core_schools_qs.select_related("region")
            if hasattr(core_schools_qs, "select_related")
            else core_schools_qs
        )
        for s in iterator:
            plan = plans_map.get(s.school_id)

            visits_done = 0
            trainings_done = 0
            assessment_done = 0
            total_done = 0
            visit_marks = []
            training_marks = []
            assigned_staff_name = "Unassigned"
            assigned_partner_name = "Unassigned"

            if s.account_owner_id:
                assigned_staff_name = staff_map.get(s.account_owner_id, "Staff Owner")

            # Check Partner Assignment
            assigned_partner_id = assigned_partner_by_school.get(s.id)
            if assigned_partner_id:
                assigned_partner_name = partner_map.get(
                    assigned_partner_id, "Partner Owner"
                )

            is_clustered = s.cluster_id is not None and s.cluster_id != ""

            # Resolve weakest intervention from latest SSA
            weakest_intervention = "—"
            latest_ssa = latest_confirmed_ssa_by_school.get(s.id)

            if plan:
                # Iterate the prefetched slot list in Python — calling .filter()
                # here would discard the prefetch and re-query per school.
                from apps.core_schools.services import CORE_SLOT_DONE_WITH_LEGACY

                done_statuses = CORE_SLOT_DONE_WITH_LEGACY
                slot_list = list(plan.slots.all())
                visits_done = sum(
                    1
                    for sl in slot_list
                    if sl.activity_type == "visit" and sl.status in done_statuses
                )
                trainings_done = sum(
                    1
                    for sl in slot_list
                    if sl.activity_type == "training" and sl.status in done_statuses
                )
                # The year's confirmed SSA, not a slot (owner, 2026-10-16).
                assessment_done = 1 if latest_ssa else 0
                # The package's work, its visits and trainings (owner,
                # 2026-10-16); the assessment is read from the SSA above.
                total_done = visits_done + trainings_done
                # Each slot in its colour — done green, planned blue, open
                # grey (owner, 2026-09-27) — and the package counted however
                # its work was booked.
                ordered = sorted(slot_list, key=lambda sl: sl.sequence_number or 0)
                visit_marks = package_marks(
                    [sl for sl in ordered if sl.activity_type == "visit"]
                )
                training_marks = package_marks(
                    [sl for sl in ordered if sl.activity_type == "training"]
                )

                # Check slot assignments
                first_partner_slot = next(
                    (sl for sl in slot_list if sl.owner == "partner"), None
                )
                if first_partner_slot and first_partner_slot.assigned_partner_name:
                    assigned_partner_name = first_partner_slot.assigned_partner_name

            if not is_clustered:
                weakest_intervention = "Requires Cluster"
                next_recommended = "Requires Cluster"
            elif not latest_ssa:
                weakest_intervention = "Assessment Required"
                next_recommended = "Assessment Required"
            else:
                lowest_score = lowest_score_by_record.get(latest_ssa.id)
                if lowest_score:
                    weakest_intervention = dict(SsaIntervention.choices).get(
                        lowest_score.intervention, lowest_score.intervention
                    )

                # Recommendation logic: next missing item in slot. The Core
                # Assessment is the package's first milestone.
                # The next slot nobody has planned — a visit booked from any
                # page is planned, and recommending it again sent planners to
                # schedule a second V2 (owner, 2026-09-27).
                open_visit = next(
                    (m for m in visit_marks if m["state"] == "open"), None
                )
                open_training = next(
                    (m for m in training_marks if m["state"] == "open"), None
                )
                if assessment_done < 1:
                    next_recommended = "Core Assessment"
                elif open_visit:
                    next_recommended = f"{open_visit['label']} Visit"
                elif open_training:
                    next_recommended = f"{open_training['label']} Training"
                elif visits_done >= 4 and trainings_done >= 4:
                    next_recommended = "Graduation Review"
                else:
                    next_recommended = "Package planned"

            queue_data.append(
                {
                    "school_id": s.school_id,
                    "name": s.name,
                    "region": s.region.name if s.region else "—",
                    "assigned_staff": assigned_staff_name,
                    "assigned_partner": assigned_partner_name,
                    "weakest_interventions": weakest_intervention,
                    "next_recommended": next_recommended,
                    "assessment_progress": f"{assessment_done} / 1",
                    "visits_progress": f"{visits_done} / 4",
                    "trainings_progress": f"{trainings_done} / 4",
                    # Raw counts drive the segmented progress display; the
                    # formatted strings above stay for any legacy consumer.
                    "visits_done": visits_done,
                    "trainings_done": trainings_done,
                    "assessment_done": assessment_done,
                    "visit_marks": visit_marks,
                    "training_marks": training_marks,
                    "progress_pct": int((total_done / PACKAGE_WORK_SLOTS) * 100),
                }
            )

        return queue_data


def _scope_key(queryset) -> str:
    """A per-request memo key for a scoped queryset: its SQL and parameters.

    Two helpers given the same scope share one read; any other scope, however
    it was built, is a different key. A scope that can match nothing has no
    SQL, and all such scopes share one key.
    """
    try:
        sql, params = queryset.query.sql_with_params()
    except EmptyResultSet:
        return f"{queryset.model._meta.label}:empty"
    return f"{sql} {params!r}"


class CoreAssessmentService:
    @staticmethod
    def _latest_records(core_schools_qs):
        """Each scoped school's latest confirmed SSA record, as a DISTINCT ON query."""
        return (
            SsaRecord.objects.filter(
                school__in=core_schools_qs,
                deleted_at__isnull=True,
                verification_status="confirmed",
            )
            .order_by("school_id", "-date_of_ssa")
            .distinct("school_id")
        )

    @staticmethod
    def get_average_score(core_schools_qs) -> float:
        """Gets average Core Assessment score for the core schools in scope.

        The Core Schools page asks this twice for the same scope (the KPI strip
        and the staff/partner benchmark), so a request answers it once. The
        latest records are a subquery rather than a literal list of every
        scoped record id (2026-09-24 A+ audit).
        """
        from apps.core.request_cache import memoize

        def compute():
            avg = SsaRecord.objects.filter(
                id__in=CoreAssessmentService._latest_records(core_schools_qs).values(
                    "id"
                )
            ).aggregate(avg=Avg("average_score"))["avg"]
            return round(avg, 2) if avg is not None else 0.0

        return memoize(
            ("core_schools.average_score", _scope_key(core_schools_qs)), compute
        )

    @staticmethod
    def get_monthly_trend(core_schools_qs) -> list:
        """Real month-over-month average Core Assessment score, built from SsaRecord
        history. Returns [] when there is less than two distinct months of data —
        i.e. not enough real history yet to plot a trend.
        """
        monthly = (
            SsaRecord.objects.filter(
                school__in=core_schools_qs,
                deleted_at__isnull=True,
                # Only verified assessments may drive the trend (methodology
                # guardrail) — pending/returned records are not outcomes.
                verification_status="confirmed",
            )
            .annotate(month=TruncMonth("date_of_ssa"))
            .values("month")
            .annotate(avg=Avg("average_score"), n=Count("id"))
            .order_by("month")
        )
        trend = [
            {
                "label": m["month"].strftime("%b %Y"),
                "avg": round(m["avg"], 1),
                "n": m["n"],
            }
            for m in monthly
            if m["avg"] is not None and m["month"] is not None
        ]
        return trend if len(trend) >= 2 else []


class CoreInterventionImpactService:
    @staticmethod
    def _score_totals(core_schools_qs) -> list[tuple]:
        """(school code, intervention, SUM(score), COUNT) over every live SSA
        score of the scoped schools, read once per request.

        Intervention Impact and the staff/partner comparison both total the
        same scores per (school, intervention); the page read them twice
        (320 ms of an IA load at 50,000 schools, 2026-09-24 A+ audit).
        """
        from apps.core.request_cache import memoize

        return memoize(
            ("core_schools.score_totals", _scope_key(core_schools_qs)),
            lambda: list(
                SsaScore.objects.filter(
                    ssa_record__deleted_at__isnull=True,
                    ssa_record__verification_status="confirmed",
                    ssa_record__school__school_id__in=core_schools_qs.values(
                        "school_id"
                    ),
                )
                .values_list("ssa_record__school__school_id", "intervention")
                .annotate(total=Sum("score"), count=Count("id"))
                .values_list(
                    "ssa_record__school__school_id", "intervention", "total", "count"
                )
            ),
        )

    @staticmethod
    def staff_partner_splits(core_schools_qs, fy: str) -> dict[str, tuple]:
        """Staff-vs-partner average scores for every intervention at once.

        The same comparison as ``_staff_partner_split_for_intervention``, which
        stays as the readable single-intervention definition: a school counts
        as partner-led for an intervention when one of its ``fy`` slots for it
        is partner-owned, staff-led when one is not (a school can be both),
        and each side averages every live SSA score for that intervention
        across its schools. An intervention maps to ``(None, None)`` unless
        both sides have a score.

        That helper ran four queries per intervention, each carrying the whole
        scoped school list as a literal ``IN`` — for a country reader, every
        core school, sixteen times over (584 ms of a Country Director load on
        a 16,000-school estate). This is two grouped queries with the scope
        as a subquery, joined per (school, intervention) in memory. A single
        correlated ``EXISTS`` aggregate was measured first and was slower
        (1.3 s): it probes the slot table twice per score row.
        """
        school_codes = core_schools_qs.values("school_id")
        # Which side(s) lead each (school, intervention) this FY — at most
        # nine slot rows per school, grouped to one row per pair.
        sides: dict[tuple[str, str], set[str]] = {}
        for school_id, intervention, owner in (
            CoreActivitySlot.objects.filter(
                core_plan__fy=fy, school_id__in=school_codes
            )
            .values_list("school_id", "intervention", "owner")
            .distinct()
        ):
            sides.setdefault((school_id, intervention), set()).add(
                "partner" if owner == "partner" else "staff"
            )
        # Every live score, summed per (school, intervention): the averages
        # below are over score rows, exactly as a SQL AVG over the union.
        totals = {"staff": {}, "partner": {}}
        for (
            school_id,
            intervention,
            total,
            count,
        ) in CoreInterventionImpactService._score_totals(core_schools_qs):
            for side in sides.get((school_id, intervention), ()):
                running = totals[side].setdefault(intervention, [0.0, 0])
                running[0] += total
                running[1] += count
        splits = {}
        for code in {*totals["staff"], *totals["partner"]}:
            staff = totals["staff"].get(code)
            partner = totals["partner"].get(code)
            if not staff or not partner or not staff[1] or not partner[1]:
                splits[code] = (None, None)
            else:
                splits[code] = (
                    round(staff[0] / staff[1], 1),
                    round(partner[0] / partner[1], 1),
                )
        return splits

    @staticmethod
    def _staff_partner_split_for_intervention(
        core_schools_qs, fy: str, code: str, school_ids: list
    ) -> tuple:
        """Real staff-vs-partner score comparison for a single intervention.

        Splits schools by whether their CoreActivitySlot for this intervention is
        partner-owned (`owner="partner"`) vs staff-led (everything else — the same
        "not partner" convention already used by
        CoreStaffPartnerPerformanceService.get_staff_vs_partner_performance), then
        averages each group's SsaScore for that intervention. Returns (None, None)
        when there isn't genuinely a split to compare (e.g. no partner-owned slots
        recorded yet for this intervention).
        """
        slots = CoreActivitySlot.objects.filter(
            school_id__in=school_ids, core_plan__fy=fy, intervention=code
        )
        partner_school_ids = list(
            slots.filter(owner="partner").values_list("school_id", flat=True).distinct()
        )
        staff_school_ids = list(
            slots.exclude(owner="partner")
            .values_list("school_id", flat=True)
            .distinct()
        )

        if not partner_school_ids or not staff_school_ids:
            return None, None

        staff_avg = SsaScore.objects.filter(
            ssa_record__school__school_id__in=staff_school_ids,
            ssa_record__deleted_at__isnull=True,
            ssa_record__verification_status="confirmed",
            intervention=code,
        ).aggregate(avg=Avg("score"))["avg"]
        partner_avg = SsaScore.objects.filter(
            ssa_record__school__school_id__in=partner_school_ids,
            ssa_record__deleted_at__isnull=True,
            ssa_record__verification_status="confirmed",
            intervention=code,
        ).aggregate(avg=Avg("score"))["avg"]

        if staff_avg is None or partner_avg is None:
            return None, None

        return round(staff_avg, 1), round(partner_avg, 1)

    @staticmethod
    def _monthly_trend_for_intervention(core_schools_qs, code: str) -> list:
        """Real month-over-month average score trend for an intervention, built from
        SsaScore/SsaRecord history. Returns [] when there is less than two distinct
        months of data — i.e. no genuine trend to plot yet (rather than fabricating one).
        """
        monthly = (
            SsaScore.objects.filter(
                ssa_record__school__in=core_schools_qs,
                ssa_record__deleted_at__isnull=True,
                ssa_record__verification_status="confirmed",
                intervention=code,
            )
            .annotate(month=TruncMonth("ssa_record__date_of_ssa"))
            .values("month")
            .annotate(avg=Avg("score"))
            .order_by("month")
        )
        trend = [round(m["avg"], 2) for m in monthly if m["avg"] is not None]
        return trend if len(trend) >= 2 else []

    @staticmethod
    def get_intervention_impact(core_schools_qs, fy: str) -> list[dict]:
        """Prepares rows for bottom table Intervention Support & Impact."""
        school_ids = list(core_schools_qs.values_list("school_id", flat=True))

        active_statuses = list(IMPACT_ACTIVE_STATUSES)
        completed_statuses = list(IMPACT_COMPLETED_STATUSES)

        # Every metric below is batched across all intervention codes. The old
        # implementation repeated the same 8–10 queries once per row.
        activity_base = Activity.objects.filter(
            school__in=core_schools_qs,
            fy=fy,
            deleted_at__isnull=True,
        )
        supported_by_code = {
            row["focus_intervention"]: row["count"]
            for row in activity_base.filter(status__in=active_statuses)
            .values("focus_intervention")
            .annotate(count=Count("school", distinct=True))
        }
        owner_counts = list(
            activity_base.values("focus_intervention", "responsible_staff_id").annotate(
                count=Count("id")
            )
        )
        top_owner_id: dict[str, str | None] = {}
        top_owner_count: dict[str, int] = {}
        for row in owner_counts:
            code = row["focus_intervention"]
            if row["count"] > top_owner_count.get(code, -1):
                top_owner_count[code] = row["count"]
                top_owner_id[code] = row["responsible_staff_id"]
        owner_names = {
            str(row["user_id"]): row["user__name"]
            for row in StaffProfile.objects.filter(
                user_id__in=[value for value in top_owner_id.values() if value]
            ).values("user_id", "user__name")
        }

        slot_rows = list(
            CoreActivitySlot.objects.filter(
                school_id__in=school_ids,
                core_plan__fy=fy,
            ).values("intervention", "school_id", "owner", "status")
        )
        completed_by_code: dict[str, set[str]] = {}
        staff_by_code: dict[str, set[str]] = {}
        partner_by_code: dict[str, set[str]] = {}
        for row in slot_rows:
            code = row["intervention"]
            school_id = row["school_id"]
            if row["status"] in completed_statuses:
                completed_by_code.setdefault(code, set()).add(school_id)
            owner_bucket = (
                partner_by_code if row["owner"] == "partner" else staff_by_code
            )
            owner_bucket.setdefault(code, set()).add(school_id)

        plan_deltas = {
            row["school_id"]: row["follow_up_average"] - row["baseline_average"]
            for row in CorePlan.objects.filter(
                school_id__in=school_ids,
                fy=fy,
                baseline_average__isnull=False,
                follow_up_average__isnull=False,
            ).values("school_id", "baseline_average", "follow_up_average")
        }

        score_totals = {
            (intervention, school_code): (total, count)
            for school_code, intervention, total, count in (
                CoreInterventionImpactService._score_totals(core_schools_qs)
            )
        }

        trends_by_code: dict[str, list[float]] = {}
        monthly_rows = (
            SsaScore.objects.filter(
                ssa_record__school__school_id__in=school_ids,
                ssa_record__deleted_at__isnull=True,
                ssa_record__verification_status="confirmed",
            )
            .annotate(month=TruncMonth("ssa_record__date_of_ssa"))
            .values("intervention", "month")
            .annotate(avg=Avg("score"))
            .order_by("intervention", "month")
        )
        for row in monthly_rows:
            if row["avg"] is not None:
                trends_by_code.setdefault(row["intervention"], []).append(
                    round(row["avg"], 2)
                )

        interventions_data = []
        for code, label in SsaIntervention.choices:
            deltas = [
                plan_deltas[school_id]
                for school_id in completed_by_code.get(code, set())
                if school_id in plan_deltas
            ]
            has_improvement_data = bool(deltas)
            avg_improvement = round(sum(deltas) / len(deltas), 1) if deltas else 0

            def group_average(group: set[str]) -> float | None:
                totals = [
                    score_totals[(code, school_id)]
                    for school_id in group
                    if (code, school_id) in score_totals
                ]
                count = sum(item[1] for item in totals)
                return (
                    round(sum(item[0] for item in totals) / count, 1) if count else None
                )

            staff_schools = staff_by_code.get(code, set())
            partner_schools = partner_by_code.get(code, set())
            if staff_schools and partner_schools:
                staff_pct = group_average(staff_schools)
                partner_pct = group_average(partner_schools)
            else:
                staff_pct = partner_pct = None
            if staff_pct is not None and partner_pct is not None:
                diff = staff_pct - partner_pct
                comparison = (
                    f"Staff +{diff}pp" if diff >= 0 else f"Partner +{abs(diff)}pp"
                )
            else:
                comparison = "Insufficient data"

            trend_values = trends_by_code.get(code, [])
            trend = trend_values if len(trend_values) >= 2 else []
            owner_id = top_owner_id.get(code)
            top_owner = owner_names.get(str(owner_id), "Unassigned")

            interventions_data.append(
                {
                    "code": code,
                    "label": label,
                    "supported_count": supported_by_code.get(code, 0),
                    "avg_improvement": f"+{avg_improvement} pp"
                    if has_improvement_data
                    else "No data yet",
                    "avg_improvement_raw": avg_improvement,
                    "top_owner": top_owner,
                    "comparison": comparison,
                    "trend": trend,
                    "trend_path": build_sparkline_path(trend),
                }
            )

        return sorted(
            interventions_data, key=lambda x: x["supported_count"], reverse=True
        )


class CoreStaffPartnerPerformanceService:
    @staticmethod
    def get_staff_vs_partner_performance(core_schools_qs, fy: str) -> dict:
        """Compares Staff-supported school improvements vs Partner-supported ones."""
        plans = CorePlan.objects.filter(
            school_id__in=core_schools_qs.values_list("school_id", flat=True),
            fy=fy,
            baseline_average__isnull=False,
            follow_up_average__isnull=False,
        ).prefetch_related("slots")

        staff_deltas = []
        partner_deltas = []

        for p in plans:
            delta = p.follow_up_average - p.baseline_average
            # If the school has partner slots scheduled/completed
            is_partner = any(slot.owner == "partner" for slot in p.slots.all())
            if is_partner:
                partner_deltas.append(delta)
            else:
                staff_deltas.append(delta)

        # With no paired SSA cycles anywhere in scope there is no comparison to
        # report. A zero here would read as "staff and partners performed
        # identically" — a finding — when the truth is that nothing has been
        # measured yet, so the delta stays None and the KPI says so.
        avg_staff = sum(staff_deltas) / len(staff_deltas) if staff_deltas else 0
        avg_partner = sum(partner_deltas) / len(partner_deltas) if partner_deltas else 0
        # With only one side measured there is nothing to compare either: the
        # side that is missing is not a change of 0.
        delta = (avg_staff - avg_partner) if (staff_deltas and partner_deltas) else None

        # Organization benchmark: the average verified core score across the
        # whole scoped cohort — every row compares against this one number.
        org_average = CoreAssessmentService.get_average_score(core_schools_qs)
        org_average = round(org_average, 1) if org_average else None

        def _vs_avg(score):
            if score is None or org_average is None:
                return None
            return round(score - org_average, 1)

        def _initials(name):
            parts = [w for w in (name or "").split() if w]
            return (
                (parts[0][0] + (parts[-1][0] if len(parts) > 1 else "")).upper()
                if parts
                else "–"
            )

        # ── One read of the cohort, then group in memory ──────────────────
        #
        # These three blocks used to walk every StaffProfile, every Partner
        # and every Region, running a .count() and a two-query average for
        # each — 101 queries of the page's 258, on a page that then keeps the
        # top FIVE rows of each and discards the rest. The work was real and
        # almost all of it was thrown away.
        #
        # The cohort is core schools only, so it is small enough to group in
        # Python. What must not change is WHICH average each row reports:
        # staff and partner rows use the latest verified-or-not record per
        # school (CoreAssessmentService.get_average_score), while regions
        # deliberately average every confirmed record. Those are different
        # numbers and both are intentional, so they are computed separately
        # below rather than unified into one convenient figure.
        cohort = list(
            core_schools_qs.values_list("id", "account_owner_id", "region_id")
        )
        cohort_ids = [row[0] for row in cohort]

        latest_by_school = dict(
            CoreAssessmentService._latest_records(core_schools_qs).values_list(
                "school_id", "average_score"
            )
        )

        def _grouped_score(school_ids):
            """The latest-record average for a group, or None if unscored."""
            scores = [
                latest_by_school[sid]
                for sid in school_ids
                if latest_by_school.get(sid) is not None
            ]
            if not scores:
                return None
            return round(round(sum(scores) / len(scores), 2), 1) or None

        # account_owner_id holds either a StaffProfile id or a User id
        # depending on how the school was assigned, so both spaces map to the
        # same person — the original `__in=[staff.id, staff.user_id]`.
        owner_schools: dict[str, list[str]] = {}
        for school_id, owner_id, _region_id in cohort:
            if owner_id:
                owner_schools.setdefault(owner_id, []).append(school_id)

        staff_insights = []
        for staff in StaffProfile.objects.all().select_related("user"):
            school_ids = owner_schools.get(staff.id, []) + owner_schools.get(
                staff.user_id, []
            )
            if not school_ids:
                continue
            score = _grouped_score(school_ids)
            staff_insights.append(
                {
                    "name": staff.user.name,
                    "initials": _initials(staff.user.name),
                    "score": score,
                    "school_count": len(school_ids),
                    "vs_avg": _vs_avg(score),
                    "insufficient": score is None,
                }
            )
        staff_insights.sort(key=lambda r: (r["score"] is None, -(r["score"] or 0)))
        staff_insights = staff_insights[:5]

        cohort_id_set = set(cohort_ids)
        partner_schools: dict[str, set[str]] = {}
        for partner_id, school_id in (
            PartnerAssignment.objects.filter(school__school_type="core")
            .exclude(status__in=PartnerAssignment.RELEASED_STATUSES)
            .values_list("partner_id", "school_id")
        ):
            if school_id in cohort_id_set:
                partner_schools.setdefault(partner_id, set()).add(school_id)

        partner_insights = []
        for part in Partner.objects.all():
            school_ids = partner_schools.get(part.id)
            if not school_ids:
                continue
            score = _grouped_score(school_ids)
            partner_insights.append(
                {
                    "name": part.name,
                    "initials": _initials(part.name),
                    "score": score,
                    "school_count": len(school_ids),
                    "vs_avg": _vs_avg(score),
                    "insufficient": score is None,
                }
            )
        partner_insights.sort(key=lambda r: (r["score"] is None, -(r["score"] or 0)))
        partner_insights = partner_insights[:5]

        # Regions: scoped to THIS cohort's schools and verified records only
        # (the previous version averaged every SSA in the region, scoped or
        # not). Regions with no scored core schools read as insufficient.
        # The latest confirmed record per school, as the organisation average
        # each region is compared with: a school assessed every year counts
        # once. One grouped query replaces a count plus an average per region.
        region_schools: dict[str, list[str]] = {}
        for school_id, _owner_id, region_id in cohort:
            if region_id:
                region_schools.setdefault(region_id, []).append(school_id)

        region_averages = {
            row["school__region_id"]: row["avg"]
            for row in SsaRecord.objects.filter(
                id__in=CoreAssessmentService._latest_records(core_schools_qs).values(
                    "id"
                )
            )
            .values("school__region_id")
            .annotate(avg=Avg("average_score"))
        }

        region_insights = []
        for reg in Region.objects.all():
            school_ids = region_schools.get(reg.id)
            if not school_ids:
                continue
            avg_reg = region_averages.get(reg.id)
            score = round(avg_reg, 1) if avg_reg else None
            region_insights.append(
                {
                    "name": reg.name,
                    "score": score,
                    "school_count": len(school_ids),
                    "vs_avg": _vs_avg(score),
                    "insufficient": score is None,
                }
            )
        region_insights.sort(key=lambda r: (r["score"] is None, -(r["score"] or 0)))
        scored_regions = [r for r in region_insights if r["score"] is not None]
        top_region = scored_regions[0] if scored_regions else None

        return {
            # Score points, not percentage points: this is the gap between two
            # averages of SSA score movement, both measured on the 0–10 scale.
            "delta_points": round(delta, 1) if delta is not None else None,
            "org_average": org_average,
            "staff_insights": staff_insights,
            "partner_insights": partner_insights,
            "region_insights": region_insights,
            "top_region": top_region,
        }

    @staticmethod
    def get_intervention_comparison_rows(core_schools_qs, fy: str) -> list[dict]:
        """Real per-intervention Staff vs Partner score comparison for Card D.

        Reuses CoreInterventionImpactService's staff/partner split (based on
        CoreActivitySlot.owner). Only returns a row for an intervention when there
        is genuinely a comparable split (partner-owned slots exist alongside
        staff-led ones with real SsaScore data) — otherwise the intervention is
        omitted rather than showing a fabricated comparison.
        """
        splits = CoreInterventionImpactService.staff_partner_splits(core_schools_qs, fy)
        rows = []
        for code, label in SsaIntervention.choices:
            staff_pct, partner_pct = splits.get(code, (None, None))
            if staff_pct is None or partner_pct is None:
                continue
            rows.append(
                {
                    "code": code,
                    "label": label,
                    "staff_pct": staff_pct,
                    "partner_pct": partner_pct,
                    # Both values are average core scores on the 0-10 scale —
                    # the gap is score points, never percentage points.
                    "gap": round(staff_pct - partner_pct, 1),
                }
            )
        return rows


class CoreRecommendationService:
    @staticmethod
    def get_recommendation_card(core_schools_qs) -> dict:
        """Prepares strategy, attention needed, and playbook data for right panel."""
        fy = get_operational_fy()
        # Ordered by school code so the Attention Needed list is the same on
        # every load (it followed the table's physical order; F-G).
        plans = (
            CorePlan.objects.filter(
                school_id__in=core_schools_qs.values_list("school_id", flat=True),
                fy=fy,
            )
            .order_by("school_id", "id")
            .prefetch_related("slots")
        )

        # Count over the prefetched slot lists in Python (a .filter() here would
        # re-query per plan) and bulk-load the schools once.
        done_statuses = RECOMMENDATION_DONE_STATUSES
        plans = list(plans)
        schools_by_id = {
            s.school_id: s
            for s in School.objects.filter(school_id__in=[p.school_id for p in plans])
        }

        attention_needed = []
        for p in plans:
            slot_list = list(p.slots.all())
            visits_missing = 4 - sum(
                1
                for sl in slot_list
                if sl.activity_type == "visit" and sl.status in done_statuses
            )
            trainings_missing = 4 - sum(
                1
                for sl in slot_list
                if sl.activity_type == "training" and sl.status in done_statuses
            )

            if visits_missing > 0 or trainings_missing > 0:
                school = schools_by_id.get(p.school_id)
                if school:
                    attention_needed.append(
                        {
                            "name": school.name,
                            "school_id": school.school_id,
                            "visits_missing": visits_missing,
                            "trainings_missing": trainings_missing,
                        }
                    )

        # Derive the strategy from the actual gap profile — never a canned line.
        total_v_missing = sum(a["visits_missing"] for a in attention_needed)
        total_t_missing = sum(a["trainings_missing"] for a in attention_needed)
        unassessed = sum(1 for p in plans if p.baseline_average is None)
        parts = []
        if unassessed:
            parts.append(
                f"complete {unassessed} pending Core Assessment"
                f"{'s' if unassessed != 1 else ''} first"
            )
        if total_v_missing >= total_t_missing and total_v_missing:
            parts.append(
                f"close the {total_v_missing} missing visit slot"
                f"{'s' if total_v_missing != 1 else ''}"
            )
            if total_t_missing:
                parts.append(
                    f"then the {total_t_missing} training slot"
                    f"{'s' if total_t_missing != 1 else ''}"
                )
        elif total_t_missing:
            parts.append(
                f"close the {total_t_missing} missing training slot"
                f"{'s' if total_t_missing != 1 else ''}"
            )
        strategy = (
            "Focus on " + ", ".join(parts) + "."
            if parts
            else "All core packages are on track — prepare Champion reviews and follow-up assessments."
        )
        # Next actions — real queue-derived counts, each with a working route.
        pending_visit_schools = sum(1 for a in attention_needed if a["visits_missing"])
        pending_training_schools = sum(
            1 for a in attention_needed if a["trainings_missing"]
        )
        next_actions = []
        if unassessed:
            next_actions.append(
                {
                    "label": f"Review assessment results for {unassessed} core school"
                    f"{'s' if unassessed != 1 else ''}",
                    "url": "/core-schools?ssa_status=required",
                }
            )
        if pending_visit_schools:
            next_actions.append(
                {
                    "label": f"Schedule pending visits for {pending_visit_schools} core school"
                    f"{'s' if pending_visit_schools != 1 else ''}",
                    "url": "/core-schools",
                }
            )
        if pending_training_schools:
            next_actions.append(
                {
                    "label": f"Schedule pending trainings for {pending_training_schools} core school"
                    f"{'s' if pending_training_schools != 1 else ''}",
                    "url": "/core-schools",
                }
            )
        return {
            "attention_needed": attention_needed[:5],
            "attention_count": len(attention_needed),
            "recommended_strategy": strategy,
            "next_actions": next_actions[:3],
        }


class CoreInterventionRecommendationService:
    """Mandate §17 — the four weakest verified interventions become the core
    support priorities: the two most critical go to Partner (in-school,
    one-on-one coaching), the next two to Staff (visit/training). Strong
    schools get maintenance/Champion preparation instead of forced support."""

    @staticmethod
    def recommend(school, fy: str | None = None) -> dict:
        from apps.partners.models import Partner
        from apps.ssa.recommendation_engine import prioritized_interventions

        # Delegate the ranking to the canonical analytics engine
        # (verified-SSA-only, deterministic, analytics-backed). This replaces
        # a `sorted(..., key=score)` with no tie-break, which selected the
        # weakest FOUR — and therefore which two go to Partner vs Staff, and
        # what gets persisted as the school's core package — non-
        # deterministically whenever scores tied at the 4th/5th boundary
        # (re-running could reshuffle the persisted package). The engine ranks
        # by priority (severity anchored, refined by trend/peer/persistence);
        # with a single confirmed baseline that reduces exactly to ascending
        # score, so an unambiguous baseline yields the same four as before.
        ranked = prioritized_interventions(school)
        if not ranked:
            return {
                "available": False,
                "reason": "SSA Required",
                "rows": [],
                "maintenance": False,
            }
        if all((r["score"] or 0) >= 8.0 for r in ranked):
            return {
                "available": True,
                "maintenance": True,
                "rows": [],
                "reason": (
                    "All interventions strong — recommend maintenance, "
                    "mentorship, peer learning and Champion preparation."
                ),
            }
        partner_exists = (
            Partner.objects.filter(deleted_at__isnull=True).exists()
            if hasattr(Partner, "deleted_at")
            else Partner.objects.exists()
        )
        rows = []
        for i, r in enumerate(ranked[:4]):
            owner = "Partner" if i < 2 else "Staff"
            rows.append(
                {
                    "priority": i + 1,
                    "code": r["intervention"],
                    "label": r["label"],
                    "score": r["score"],
                    "owner": owner,
                    "owner_available": partner_exists if owner == "Partner" else True,
                    "support": (
                        "In-school one-on-one coaching"
                        if owner == "Partner"
                        else "Staff visit and/or training"
                    ),
                }
            )
        return {"available": True, "maintenance": False, "rows": rows, "reason": ""}


class CoreTeamOversightService:
    """The read-only lens a supervisor gets over their team's core schools.

    Deliberately a different shape from the operational rows. It answers the
    supervisor's question — *who is answerable, what is stuck, and what can I
    ask for* — rather than offering the CCEO's controls at one remove. Nothing
    in here schedules, assigns or edits: the only action it produces is a
    TeamAction addressed to the person who owns the work.

    Every figure is folded from the same matrix rows the operational list
    builds, plus three bounded lookups (partner support, activity state,
    actions already sent), so the two lenses can never disagree about a
    school's progress.
    """

    # Ordered most- to least-blocking. The first condition that holds is the
    # blocker; the ask attached to it is the one worth sending.
    #
    # The fourth value is the design-system badge variant, resolved here rather
    # than mapped in the template: `edify-status-badge` takes success/warning/
    # danger/info/pending, and a template that translated "critical" into a
    # class name would be a second vocabulary to keep in step with this one.
    _BLOCKERS = (
        (
            "core_assessment_missing",
            "Assessment due",
            "critical",
            "danger",
        ),
        (
            "core_package_behind",
            "Package behind",
            "warning",
            "warning",
        ),
    )

    @staticmethod
    def build_rows(matrix_rows: list[dict], fy: str) -> list[dict]:
        from apps.core.activity_types import COMPLETED_WORK_STATUSES
        from apps.planning.action_models import ACTIVE_STATES, TeamAction

        if not matrix_rows:
            return []

        db_ids = [r["id"] for r in matrix_rows]

        partner_counts = {
            row["school_id"]: row["n"]
            for row in PartnerAssignment.objects.filter(school_id__in=db_ids)
            .exclude(status__in=PartnerAssignment.RELEASED_STATUSES)
            .values("school_id")
            .annotate(n=Count("id"))
        }

        # One pass for the delivery chain: evidence, Salesforce, IA and
        # finance are four questions about the same activities, so they are
        # four conditional counts over one scan rather than four queries.
        activity_state = {
            row["school_id"]: row
            for row in Activity.objects.filter(
                school_id__in=db_ids,
                fy=fy,
                activity_type__in=("core_visit", "core_training"),
                deleted_at__isnull=True,
            )
            .exclude(status="cancelled")
            .values("school_id")
            .annotate(
                total=Count("id"),
                evidence_outstanding=Count(
                    "id", filter=Q(evidence_status__in=("", "pending", "not_uploaded"))
                ),
                salesforce_missing=Count(
                    "id",
                    filter=Q(status__in=tuple(COMPLETED_WORK_STATUSES))
                    & (
                        Q(salesforce_activity_id__isnull=True)
                        | Q(salesforce_activity_id="")
                    ),
                ),
                ia_pending=Count("id", filter=Q(status="awaiting_ia_verification")),
                finance_pending=Count("id", filter=Q(payment_status="pending")),
            )
        }

        sent = {
            (a.school_id, a.issue_type): a
            for a in TeamAction.objects.filter(
                school_id__in=db_ids, fy=fy, state__in=ACTIVE_STATES
            )
        }

        rows = []
        for r in matrix_rows:
            state = activity_state.get(r["id"], {})
            assessment_done = r["assessment_completed"]
            blocker_key = blocker_label = blocker_severity = blocker_tone = ""
            for key, label, severity, tone in CoreTeamOversightService._BLOCKERS:
                if key == "core_assessment_missing" and assessment_done:
                    continue
                if key == "core_package_behind" and r["package_complete"]:
                    continue
                blocker_key, blocker_label = key, label
                blocker_severity, blocker_tone = severity, tone
                break

            existing = sent.get((r["id"], blocker_key)) if blocker_key else None
            rows.append(
                {
                    **r,
                    "responsible_cceo": r["staff_name"],
                    # "Send to James", not "Send to James Okello" — §7 asks for
                    # the first name, and the button reads as a message to a
                    # colleague rather than a system operation on a record.
                    "responsible_first_name": (r["staff_name"] or "").split(" ")[0]
                    or "the owner",
                    "partner_support": partner_counts.get(r["id"], 0),
                    "evidence_outstanding": state.get("evidence_outstanding", 0),
                    "salesforce_missing": state.get("salesforce_missing", 0),
                    "ia_pending": state.get("ia_pending", 0),
                    "finance_pending": state.get("finance_pending", 0),
                    "assessment_done": assessment_done,
                    "blocker_key": blocker_key,
                    "blocker_label": blocker_label or "No blocker",
                    "blocker_severity": blocker_severity or "ok",
                    "blocker_tone": blocker_tone or "success",
                    "action_id": existing.id if existing else "",
                    "action_state": existing.get_state_display() if existing else "",
                }
            )
        return rows
