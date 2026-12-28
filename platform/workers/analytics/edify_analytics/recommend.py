"""Recommended actions over a region's program work.

Each condition reads the figures it is given and says what stands out, what
could be done and who answers for it. It changes nothing: a person acts on a
recommendation or sets it aside. A figure that is None is unknown, and no
condition concludes anything from it.
"""

from __future__ import annotations

from collections.abc import Callable, Iterable
from dataclasses import dataclass

# Changes whenever a condition or a threshold below does, so that a stored
# recommendation says which version found it.
ENGINE = "conditions-1"

COUNTRY_DIRECTOR = "Country Director"
PROGRAM_LEAD = "Program Lead"
IMPACT_ASSESSMENT = "Impact Assessment"
EDTECH_LEAD = "Regional EdTech Lead"
ONLINE_LEARNING_MANAGER = "Teacher Online Learning Manager"
BUSINESS_TRANSFORMATION = "Business Transformation Officer"

# Shares are percentages. A share of too few records says little, so each
# condition asks for a minimum before it speaks.
PLANNED_ENOUGH = 80.0
PLANNED_LITTLE = 50.0
DONE_ENOUGH = 70.0
DONE_LITTLE = 50.0
FEW_CAME = 60.0
MANY_CAME = 80.0
TRAINED_ENOUGH = 80.0
DEVICES_ENOUGH = 70.0
COMPLETED_ENOUGH = 60.0
MISSING_MUCH = 10.0
DECLINED_MUCH = 25.0
LOW_SCORE = 5.0
CHAMPION_SCORE = 8.0
STRONG_CHANGE = 0.5
DAYS_UNSEEN = 30
MINIMUM_WORK = 5
MINIMUM_SCHOOLS = 3


@dataclass(frozen=True)
class Facts:
    kind: str = ""
    id: str = ""
    visits_due: int | None = None
    visits_planned: int | None = None
    fell_due: int | None = None
    done_of_due: int | None = None
    schools: int | None = None
    schools_without_training: int | None = None
    package: int | None = None
    package_due: int | None = None
    package_done: int | None = None
    compared: int | None = None
    declined: int | None = None
    ssa: float | None = None
    ssa_change: float | None = None
    meetings: int | None = None
    invited: int | None = None
    came: int | None = None
    days_unseen: int | None = None
    devices_checked: int | None = None
    devices_working: int | None = None
    online_teachers: int | None = None
    online_completed: int | None = None
    finance_schools: int | None = None
    finance_average: float | None = None
    records_expected: int | None = None
    records_missing: int | None = None


@dataclass(frozen=True)
class Recommendation:
    condition: str
    kind: str
    id: str
    priority: str
    problem: str
    action: str
    outcome: str
    responsible_role: str
    evidence: tuple[tuple[str, str], ...]
    # How serious it is, 0 to 100, to put the worst first.
    weight: float


@dataclass(frozen=True)
class Finding:
    """What a condition saw in one record."""

    problem: str
    weight: float
    evidence: tuple[tuple[str, str], ...]


@dataclass(frozen=True)
class Condition:
    key: str
    kinds: tuple[str, ...]
    action: str
    outcome: str
    role: str
    find: Callable[[Facts], Finding | None]
    # Good news is never urgent.
    good: bool = False


def share(part: int | None, whole: int | None, minimum: int = 1) -> float | None:
    """The percentage, or None when either is unknown or there is too little."""
    if part is None or whole is None or whole < max(minimum, 1):
        return None
    return 100.0 * part / whole


def of(part: int | None, whole: int | None) -> str:
    return f"{part or 0:,} of {whole or 0:,}"


def percent(value: float) -> str:
    return f"{value:.0f}%"


def signed(value: float) -> str:
    return f"{value:+.1f}"


def _planning(f: Facts) -> Finding | None:
    planned = share(f.visits_planned, f.visits_due, MINIMUM_WORK)
    if planned is None or planned >= PLANNED_ENOUGH:
        return None
    return Finding(
        f"Only {percent(planned)} of the visits its schools are due this year are planned.",
        100 - planned,
        (("Visits planned of those due", of(f.visits_planned, f.visits_due)),),
    )


def _execution(f: Facts) -> Finding | None:
    planned = share(f.visits_planned, f.visits_due, MINIMUM_WORK)
    done = share(f.done_of_due, f.fell_due, MINIMUM_WORK)
    if planned is None or done is None or planned < PLANNED_ENOUGH or done >= DONE_ENOUGH:
        return None
    return Finding(
        f"The year is well planned, but only {percent(done)} of the work whose day has come "
        "is done.",
        100 - done,
        (
            ("Visits planned of those due", of(f.visits_planned, f.visits_due)),
            ("Done of what fell due", of(f.done_of_due, f.fell_due)),
        ),
    )


def _core_package(f: Facts) -> Finding | None:
    given = share(f.package_done, f.package_due, 2)
    if given is None or given >= DONE_ENOUGH:
        return None
    return Finding(
        "The core school has had less of its visits and trainings than the year so far asks.",
        100 - given,
        (
            ("Given of what is due by now", of(f.package_done, f.package_due)),
            ("Given of the whole package", of(f.package_done, f.package)),
        ),
    )


def _declining(f: Facts) -> Finding | None:
    fell = share(f.declined, f.compared, MINIMUM_WORK)
    if fell is None or fell < DECLINED_MUCH:
        return None
    evidence = [("Schools whose SSA fell", of(f.declined, f.compared))]
    if f.ssa_change is not None:
        evidence.append(("Average change", signed(f.ssa_change)))
    return Finding(
        f"The SSA fell at {percent(fell)} of the schools whose two years compare.",
        min(100.0, fell * 1.5),
        tuple(evidence),
    )


def _lead_support(f: Facts) -> Finding | None:
    done = share(f.done_of_due, f.fell_due, MINIMUM_WORK)
    if done is None or done >= DONE_ENOUGH:
        return None
    return Finding(
        f"The team has done {percent(done)} of the work whose day has come.",
        100 - done,
        (("Done of what fell due", of(f.done_of_due, f.fell_due)),),
    )


def _untrained(f: Facts) -> Finding | None:
    without = share(f.schools_without_training, f.schools, MINIMUM_SCHOOLS)
    if without is None or 100 - without >= TRAINED_ENOUGH:
        return None
    return Finding(
        f"{percent(without)} of the schools have no training planned or attended this year.",
        without,
        (("Schools with no training", of(f.schools_without_training, f.schools)),),
    )


def _attendance(f: Facts) -> Finding | None:
    came = share(f.came, f.invited, MINIMUM_SCHOOLS)
    if came is None or came >= FEW_CAME:
        return None
    return Finding(
        f"Only {percent(came)} of the schools invited come to the cluster's meetings.",
        100 - came,
        (("Came of those invited", of(f.came, f.invited)), ("Meetings held", str(f.meetings or 0))),
    )


def _strong_cluster(f: Facts) -> Finding | None:
    came = share(f.came, f.invited, MINIMUM_SCHOOLS)
    if (
        came is None
        or came < MANY_CAME
        or (f.meetings or 0) < 2
        or (f.compared or 0) < MINIMUM_SCHOOLS
        or f.ssa_change is None
        or f.ssa_change < STRONG_CHANGE
    ):
        return None
    return Finding(
        "The cluster's schools meet regularly and their SSA is rising.",
        min(100.0, 40 * f.ssa_change),
        (
            ("Came of those invited", of(f.came, f.invited)),
            ("Average SSA change", signed(f.ssa_change)),
            ("Schools compared", str(f.compared)),
        ),
    )


def _partner(f: Facts) -> Finding | None:
    done = share(f.done_of_due, f.fell_due, MINIMUM_WORK)
    if done is None or done >= DONE_ENOUGH:
        return None
    return Finding(
        f"The partner has done {percent(done)} of its work whose day has come.",
        100 - done,
        (("Done of what fell due", of(f.done_of_due, f.fell_due)),),
    )


def _not_applied(f: Facts) -> Finding | None:
    if f.days_unseen is None or f.days_unseen < DAYS_UNSEEN:
        return None
    return Finding(
        "The school was trained and nobody has visited since to see it used.",
        min(100.0, f.days_unseen / 2),
        (("Days since the training", str(f.days_unseen)),),
    )


def _technology(f: Facts) -> Finding | None:
    working = share(f.devices_working, f.devices_checked, MINIMUM_WORK)
    if working is None or working >= DEVICES_ENOUGH:
        return None
    return Finding(
        f"Only {percent(working)} of the devices checked are working.",
        100 - working,
        (("Working of those checked", of(f.devices_working, f.devices_checked)),),
    )


def _online(f: Facts) -> Finding | None:
    completed = share(f.online_completed, f.online_teachers, MINIMUM_WORK)
    if completed is None or completed >= COMPLETED_ENOUGH:
        return None
    return Finding(
        f"Only {percent(completed)} of the teachers in online learning completed it.",
        100 - completed,
        (("Completed of those who took part", of(f.online_completed, f.online_teachers)),),
    )


def _finance(f: Facts) -> Finding | None:
    average = f.finance_average
    if average is None or (f.finance_schools or 0) < MINIMUM_WORK or average >= LOW_SCORE:
        return None
    return Finding(
        f"Financial health averages {average:.1f} out of 10 in the confirmed SSA.",
        100 - 10 * average,
        (("Average score", f"{average:.1f}"), ("Schools scored", f"{f.finance_schools:,}")),
    )


def _champion(f: Facts) -> Finding | None:
    if (
        f.ssa is None
        or f.ssa_change is None
        or f.package is None
        or f.package_done is None
        or f.package < 1
        or f.ssa < CHAMPION_SCORE
        or f.ssa_change < 0
        or f.package_done < f.package
    ):
        return None
    return Finding(
        "The core school completed its package, scores high and did not fall.",
        10 * f.ssa,
        (
            ("SSA", f"{f.ssa:.1f}"),
            ("Change", signed(f.ssa_change)),
            ("Package", of(f.package_done, f.package)),
        ),
    )


def _data(f: Facts) -> Finding | None:
    missing = share(f.records_missing, f.records_expected, MINIMUM_WORK)
    if missing is None or missing < MISSING_MUCH:
        return None
    return Finding(
        f"{percent(missing)} of the basic records of its schools are missing.",
        min(100.0, 2 * missing),
        (("Records missing", of(f.records_missing, f.records_expected)),),
    )


CONDITIONS: tuple[Condition, ...] = (
    Condition(
        "planning_behind",
        ("country",),
        "Hold a country planning review and agree when the missing visits will be planned.",
        "Every school's visits for the year are planned.",
        COUNTRY_DIRECTOR,
        _planning,
    ),
    Condition(
        "low_execution",
        ("country",),
        "Give execution support: find what stops the planned work and agree a recovery plan.",
        "Work is done on its day, and what is overdue is done or replanned.",
        COUNTRY_DIRECTOR,
        _execution,
    ),
    Condition(
        "core_package",
        ("school",),
        "Plan a targeted core school intervention for the visits and trainings still owed.",
        "The core package is back on pace.",
        PROGRAM_LEAD,
        _core_package,
    ),
    Condition(
        "ssa_declining",
        ("country",),
        "Review whether the interventions given answer the areas that fell.",
        "Support matches the weakest areas, and the next SSA rises.",
        COUNTRY_DIRECTOR,
        _declining,
    ),
    Condition(
        "lead_support",
        ("staff",),
        "Offer the Program Lead coaching and mentorship, agreed with their supervisor.",
        "The team's planned work is delivered.",
        COUNTRY_DIRECTOR,
        _lead_support,
    ),
    Condition(
        "no_training",
        ("country",),
        "Coordinate training for the schools that have none.",
        "Every school has a training planned.",
        PROGRAM_LEAD,
        _untrained,
    ),
    Condition(
        "low_attendance",
        ("cluster",),
        "Support the cluster: ask the schools why they stay away and agree the next meeting.",
        "At least 80% of the schools invited come.",
        PROGRAM_LEAD,
        _attendance,
    ),
    Condition(
        "partner_completion",
        ("partner",),
        "Hold a partner performance review.",
        "The partner's overdue work is done or handed back.",
        COUNTRY_DIRECTOR,
        _partner,
    ),
    Condition(
        "not_applied",
        ("school",),
        "Plan a classroom observation.",
        "Someone has seen whether the training is used.",
        PROGRAM_LEAD,
        _not_applied,
    ),
    Condition(
        "edtech_use",
        ("country",),
        "Ask for a technical support review.",
        "Devices are repaired or replaced, and used.",
        EDTECH_LEAD,
        _technology,
    ),
    Condition(
        "online_completion",
        ("country",),
        "Coordinate with the Teacher Online Learning Manager on those who have not finished.",
        "More teachers complete what they began.",
        ONLINE_LEARNING_MANAGER,
        _online,
    ),
    Condition(
        "financial_health",
        ("country",),
        "Coordinate with Business Transformation on support for school finances.",
        "Financial health rises at the next SSA.",
        BUSINESS_TRANSFORMATION,
        _finance,
    ),
    Condition(
        "strong_cluster",
        ("cluster",),
        "Offer the cluster as an example for peer learning in other countries.",
        "Another country tries what works here.",
        COUNTRY_DIRECTOR,
        _strong_cluster,
        good=True,
    ),
    Condition(
        "champion_review",
        ("school",),
        "Put the school forward for the existing Champion School review.",
        "The review confirms or declines it. This list decides nothing.",
        IMPACT_ASSESSMENT,
        _champion,
        good=True,
    ),
    Condition(
        "missing_data",
        ("country",),
        "Ask Impact Assessment to have the missing records completed or corrected.",
        "Every open school has its SSA, location and enrollment recorded.",
        IMPACT_ASSESSMENT,
        _data,
    ),
)


def _priority(weight: float, good: bool) -> str:
    if good:
        return "low"
    if weight >= 50:
        return "high"
    return "medium" if weight >= 25 else "low"


def recommend(facts: Iterable[Facts], limit: int) -> tuple[Recommendation, ...]:
    """What to do, the most serious first; at most `limit` of one condition."""
    rows = tuple(facts)
    out: list[Recommendation] = []
    for c in CONDITIONS:
        found = [
            Recommendation(
                condition=c.key,
                kind=f.kind,
                id=f.id,
                priority=_priority(seen.weight, c.good),
                problem=seen.problem,
                action=c.action,
                outcome=c.outcome,
                responsible_role=c.role,
                evidence=seen.evidence,
                weight=0.0 if c.good else seen.weight,
            )
            for f in rows
            if f.kind in c.kinds and (seen := c.find(f)) is not None
        ]
        ranked = sorted(found, key=lambda r: (-r.weight, r.id))
        out.extend(ranked[: max(limit, 1)])
    return tuple(sorted(out, key=lambda r: (-r.weight, r.condition, r.id)))
