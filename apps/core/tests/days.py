"""Days a test may plan work on, whatever day the suite runs on."""

from __future__ import annotations

from datetime import date, datetime

from apps.core.public_holidays import public_holiday_name


def takes_no_work(day: date) -> bool:
    """A Sunday, which the calendar warns of, or a public holiday, which it
    refuses (owner, 2026-12-26)."""
    if isinstance(day, datetime):
        day = day.date()
    return day.weekday() == 6 or public_holiday_name(day) is not None
