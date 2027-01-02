"""Teacher online learning: where a course's registrations are going, and how
many of its teachers will complete it at this pace.

Counts in, words and shares out. Nothing here knows a teacher, and nothing
here changes a record: the gateway shows the outlook beside its own figures.
"""

from __future__ import annotations

from collections.abc import Iterable, Sequence
from dataclasses import dataclass

# Fewer onboarded teachers than this, or less of the course's time, say too
# little to look ahead from.
MIN_TEACHERS = 10
MIN_ELAPSED = 0.25
# A course expected to end below this share completed needs attention.
ENOUGH_COMPLETED = 60.0
# Months compared with the ones before them, and the change that counts.
SPAN = 2
CHANGE = 0.2


@dataclass(frozen=True)
class CourseFact:
    course: str
    onboarded: int
    completed: int
    quiet: int
    elapsed: float
    monthly_registrations: Sequence[int]


@dataclass(frozen=True)
class Outlook:
    course: str
    trend: str
    expected_completion_pct: float | None
    at_risk: bool
    reason: str


def trend_of(months: Sequence[int]) -> str:
    """Compare the last whole months with the ones before them.

    The month still going on is left out: it would always look like a fall.
    """
    whole = list(months[:-1])
    if len(whole) < 2 * SPAN:
        return "unknown"
    before = sum(whole[-2 * SPAN : -SPAN])
    lately = sum(whole[-SPAN:])
    if before == 0:
        return "rising" if lately else "steady"
    change = (lately - before) / before
    if change >= CHANGE:
        return "rising"
    if change <= -CHANGE:
        return "falling"
    return "steady"


def expected_of(fact: CourseFact) -> float | None:
    """The share that completes if completions keep their pace.

    Those who stopped are not counted on: the pace cannot take the share above
    everybody who has completed or is still learning.
    """
    if fact.onboarded < MIN_TEACHERS or fact.elapsed < MIN_ELAPSED:
        return None
    done = fact.completed / fact.onboarded
    reachable = max(done, 1 - fact.quiet / fact.onboarded)
    return round(100 * min(done / min(fact.elapsed, 1.0), reachable), 1)


def analyze_teacher_learning(facts: Iterable[CourseFact]) -> list[Outlook]:
    out = []
    for fact in facts:
        expected = expected_of(fact)
        at_risk = expected is not None and expected < ENOUGH_COMPLETED
        if fact.onboarded < MIN_TEACHERS:
            reason = f"Fewer than {MIN_TEACHERS} teachers are onboarded."
        elif expected is None:
            reason = "The course has only just begun."
        else:
            reason = (
                f"{fact.completed} of {fact.onboarded} completed with "
                f"{round(100 * min(fact.elapsed, 1.0))}% of the time over"
            )
            reason += f"; {fact.quiet} stopped learning." if fact.quiet else "."
        out.append(
            Outlook(
                course=fact.course,
                trend=trend_of(fact.monthly_registrations),
                expected_completion_pct=expected,
                at_risk=at_risk,
                reason=reason,
            )
        )
    return out
