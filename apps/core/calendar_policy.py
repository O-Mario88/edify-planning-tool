"""Canonical REG-02 scheduling-calendar policy.

The single source every scheduling surface — Planning, My Plan rescheduling,
Partner scheduling, Core School scheduling, Project scheduling, Daily Visit
Batches, Route feasibility, Budget Amendment reschedule, calendar views,
APIs, HTMX endpoints, background jobs — must call before committing a date.
One surface must never block a date another surface allows.

What it works out (each but the public holiday a warning, not a refusal, while
``CALENDAR_BLOCKS_REFUSE`` is off — see the owner's note below):
- Sunday is always blocked.
- Saturday is never blocked by this policy (existing org policy permits it).
- A public holiday blocks — the national calendar, PublicHoliday rows and
  CalendarBlock(PUBLIC_HOLIDAY) rows, read as one through
  apps.core.public_holidays.
- An organizational blackout date (CalendarBlock BLACKOUT_DATE) blocks.
- Approved leave blocks scheduling for the affected staff member; pending
  leave and high weekly workload only warn.
- STAFF_CONFERENCE / REGIONAL_EVENT / ORG_EVENT / CUSTOM_BLOCK calendar
  events are role/geography-scoped bonus blockers, evaluated only when a
  user is known.

``user`` is optional throughout: callers that only know the *date* (no
resolvable staff identity yet, e.g. a route-feasibility preview before
anyone is assigned) still get the always-on Sunday/holiday/blackout gate;
the leave and role-scoped checks are skipped when no user is given.

Owner, 2026-12-26: "but block public holidays completely". A public holiday
refuses the date on every surface (``PUBLIC_HOLIDAYS_REFUSE``), whatever the
switch below says; everything else here only warns.

Owner, 2026-09-30: "Just lift all the scheduling restrictions" — calendar
blocks included. While ``CALENDAR_BLOCKS_REFUSE`` is off, everything above is
still worked out and said, but as a warning: ``status`` is never "blocked",
so no surface refuses a date for it, a public holiday apart. The facts stay readable as
``calendarConflicts`` for pages that list work falling on a leave day or a
holiday. Turning the constant back on restores the refusals everywhere at
once, because every surface reads this one answer.
"""

from __future__ import annotations

from datetime import date, datetime, timedelta

from django.db.models import Q
from django.utils import timezone

from apps.accounts.models import (
    CalendarBlock,
    Leave,
    StaffGeographyAssignment,
    StaffProfile,
    User,
)
from apps.core.public_holidays import public_holiday_name


#: Whether a Sunday, a blackout date, a blocking calendar event or the staff
#: member's approved leave REFUSES a date. Off since the owner lifted the
#: calendar restrictions (2026-09-30); they are warnings.
CALENDAR_BLOCKS_REFUSE = False

#: Whether a public holiday REFUSES a date. On since the owner's decision of
#: 2026-12-26: nothing can be planned on one.
PUBLIC_HOLIDAYS_REFUSE = True


def resolve_scheduling_user(staff_or_user_id: str | None):
    """Resolve the app's compatible staff/user identity to its User row.

    Operational records now use the StaffProfile id as their canonical staff
    identity, while a small amount of legacy data (and Admin users without a
    profile) still carries a User id. Every scheduling check must understand
    both shapes; otherwise a staff member on leave could be scheduled simply
    because the lookup only attempted the legacy User-id representation.
    """
    if not staff_or_user_id:
        return None
    # The profile rides along: every caller goes on to read the user's
    # staff_profile_id, which was one more query each time.
    return (
        User.objects.filter(
            Q(id=staff_or_user_id) | Q(staff_profile__id=staff_or_user_id)
        )
        .select_related("staff_profile")
        .first()
    )


def _live_profile(user):
    """The user's StaffProfile unless it is soft-deleted — what
    ``StaffProfile.objects.filter(user=user).first()`` returns — read from the
    user when resolve_scheduling_user already loaded it."""
    if user is None:
        return None
    missing = object()
    loaded = user._state.fields_cache.get("staff_profile", missing)
    if loaded is missing:
        return StaffProfile.objects.filter(user=user).first()
    return loaded if loaded is not None and loaded.deleted_at is None else None


def canonical_staff_identity(staff_or_user_id: str | None) -> str | None:
    """Prefer a StaffProfile id, retaining a valid legacy User id as fallback."""
    user = resolve_scheduling_user(staff_or_user_id)
    return user.staff_profile_id if user and user.staff_profile_id else staff_or_user_id


def activity_owner_ids(staff_or_user) -> list[str]:
    """Return every persisted Activity owner identity for a staff member.

    Activities historically stored a User id in responsible_staff_id. New
    activities use the StaffProfile id so a person has one staff identity
    throughout planning, assignments, and reporting. Availability must see
    both representations until historical Activity data is normalized.
    """
    if isinstance(staff_or_user, StaffProfile):
        ids = [staff_or_user.id, staff_or_user.user_id]
    else:
        profile_id = (
            StaffProfile.objects.filter(user_id=staff_or_user.id)
            .values_list("id", flat=True)
            .first()
        )
        ids = [staff_or_user.id, profile_id]
    return list(dict.fromkeys(value for value in ids if value))


def scheduled_datetime_window(
    start_date: date, end_date: date
) -> tuple[datetime, datetime]:
    """Return an aware, half-open scheduled-date range for inclusive dates."""
    tz = timezone.get_current_timezone()
    start = timezone.make_aware(datetime.combine(start_date, datetime.min.time()), tz)
    end = timezone.make_aware(
        datetime.combine(end_date + timedelta(days=1), datetime.min.time()), tz
    )
    return start, end


def _coerce_date(check_date):
    if isinstance(check_date, datetime):
        return check_date.date()
    if isinstance(check_date, date):
        return check_date
    try:
        return date.fromisoformat(str(check_date)[:10])
    except (TypeError, ValueError):
        return None


def _holiday_blockers(d: date) -> list[str]:
    """Why ``d`` is a public holiday: the national calendar and the days
    recorded under Holidays & Blackouts, as every other page reads them."""
    name = public_holiday_name(d)
    said = [f"This date is a public holiday: {name}."] if name else []
    titles = CalendarBlock.objects.filter(
        is_active=True,
        block_type="PUBLIC_HOLIDAY",
        start_date__lte=d,
        end_date__gte=d,
    ).values_list("title", flat=True)
    return said + [
        f"This date is a public holiday: {title}." for title in titles if title != name
    ]


class SchedulingPolicyService:
    """The REG-02 gate. Call check(user, check_date) before committing any
    Activity/slot/route date. ``user`` may be None when no staff identity is
    known yet — the always-on Sunday/holiday/blackout gate still applies."""

    @staticmethod
    def refusal(staff_or_user_id, check_date) -> list[str]:
        """Why this date is refused for this person: empty when it is not.

        For the doors that only ask in order to refuse (create, reschedule,
        a partner's date, a visit joining a day). While the calendar warns
        and never refuses (`CALENDAR_BLOCKS_REFUSE` off, the owner's decision
        of 2026-09-30) the only thing they could be told is that the day is a
        public holiday, and the person, the other blocks, the leave and the
        week's workload are not read to find that out: they were seven
        statements a time, asked two to four times by one save of an
        in-school training (profiled 2026-10-13). With the switch on, this is
        `check`, as before.
        """
        if not CALENDAR_BLOCKS_REFUSE:
            d = _coerce_date(check_date)
            if d is None or not PUBLIC_HOLIDAYS_REFUSE:
                return []
            return _holiday_blockers(d)
        verdict = SchedulingPolicyService.check(
            resolve_scheduling_user(staff_or_user_id) if staff_or_user_id else None,
            check_date,
        )
        return list(verdict["blockers"]) if verdict["status"] == "blocked" else []

    @staticmethod
    def check(user, check_date) -> dict:
        d = _coerce_date(check_date)
        if d is None:
            return {
                "status": "available",
                "reasons": [],
                "blockers": [],
                "warnings": [],
                "calendarConflicts": [],
            }

        blockers: list[str] = []
        warnings: list[str] = []

        if d.weekday() == 6:
            blockers.append("This date is a Sunday.")

        holidays = _holiday_blockers(d)
        blockers += holidays

        sp = _live_profile(user)

        h_blocks = CalendarBlock.objects.filter(
            is_active=True, start_date__lte=d, end_date__gte=d
        ).exclude(block_type="PUBLIC_HOLIDAY")
        for b in h_blocks:
            if b.block_type == "BLACKOUT_DATE":
                blockers.append(
                    f"This date is an organizational blackout date: {b.title}."
                )
            elif b.block_type == "STAFF_CONFERENCE":
                if not user:
                    continue
                role_restricted = False
                if b.applies_to_roles and user.active_role not in b.applies_to_roles:
                    role_restricted = True
                if not b.applies_to_all_roles and not role_restricted:
                    pass
                else:
                    blockers.append(
                        f"This date is in Staff Conference Week: {b.title}."
                    )
            elif b.block_type in ("REGIONAL_EVENT", "ORG_EVENT", "CUSTOM_BLOCK"):
                # Country-wide events created on Calendar must also block
                # previews that run before a responsible staff member is
                # selected. Scoped events still need a user so geography/role
                # can be evaluated without over-blocking another audience.
                if not user:
                    if b.applies_to_all_roles and not b.region_id and not b.district_id:
                        blockers.append(f"Calendar event on this date: {b.title}.")
                    continue
                geo_blocked = True
                if sp and b.country and sp.country and sp.country != b.country:
                    geo_blocked = False
                if b.region:
                    if (
                        sp
                        and not StaffGeographyAssignment.objects.filter(
                            staff=sp, region_id=b.region_id
                        ).exists()
                    ):
                        geo_blocked = False
                if b.district_id:
                    if (
                        sp
                        and not StaffGeographyAssignment.objects.filter(
                            staff=sp, district_id=b.district_id
                        ).exists()
                    ):
                        geo_blocked = False
                if geo_blocked:
                    blockers.append(f"Calendar event on this date: {b.title}.")

        if user and sp:
            d_str = d.isoformat()
            approved_leave = (
                Leave.objects.filter(
                    staff=sp,
                    status="approved",
                    start_date__lte=d_str,
                    end_date__gte=d_str,
                )
                .select_related("covering_staff__user")
                .first()
            )
            if approved_leave:
                # Name the person covering. Work during someone's leave is not
                # forbidden outright — it belongs to whoever is covering for
                # them — so a refusal that does not say who that is leaves the
                # scheduler to go and find out.
                cover = getattr(
                    getattr(approved_leave.covering_staff, "user", None), "name", ""
                )
                message = f"{user.name} is on approved leave on this date."
                if cover:
                    message += f" {cover} is covering — schedule this to them instead."
                blockers.append(message)
            elif Leave.objects.filter(
                staff=sp, status="pending", start_date__lte=d_str, end_date__gte=d_str
            ).exists():
                warnings.append(
                    f"{user.name} has a pending leave request on this date."
                )

        if user:
            from apps.activities.models import Activity

            start_of_week = d - timedelta(days=d.weekday())
            end_of_week = start_of_week + timedelta(days=6)
            scheduled_start, scheduled_end = scheduled_datetime_window(
                start_of_week, end_of_week
            )
            from apps.activities.completion_columns import (
                OFFICER_COMPLETED_STATUSES,
            )

            # Work already done takes nothing from the week (owner,
            # 2026-10-16: completed work frees its day), whichever stage of
            # review it has reached; only the literal "completed" was left
            # out, so handed-in and approved work still filled the week.
            week_count = (
                Activity.objects.filter(
                    responsible_staff_id__in=activity_owner_ids(user),
                    scheduled_date__gte=scheduled_start,
                    scheduled_date__lt=scheduled_end,
                )
                .exclude(
                    status__in=["cancelled", "completed", *OFFICER_COMPLETED_STATUSES]
                )
                .count()
            )
            if week_count >= 5:
                warnings.append(
                    f"High workload warning: {user.name} has {week_count} activities scheduled this week."
                )

        conflicts = list(blockers)
        if not CALENDAR_BLOCKS_REFUSE:
            refusing = holidays if PUBLIC_HOLIDAYS_REFUSE else []
            warnings = [b for b in blockers if b not in refusing] + warnings
            blockers = list(refusing)

        status = "available"
        if blockers:
            status = "blocked"
        elif warnings:
            status = "warning"

        return {
            "status": status,
            "reasons": blockers + warnings,
            "blockers": blockers,
            "warnings": warnings,
            "calendarConflicts": conflicts,
        }

    @staticmethod
    def check_date(check_date, *, user=None) -> dict:
        """Same as check(), with the date-first argument order that reads
        naturally for callers which may not have a resolvable user yet
        (route feasibility, calendar-only previews)."""
        return SchedulingPolicyService.check(user, check_date)
