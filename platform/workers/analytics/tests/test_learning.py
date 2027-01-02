from edify_analytics.learning import CourseFact, analyze_teacher_learning, trend_of


def course(**changes):
    facts = {
        "course": "Reading",
        "onboarded": 100,
        "completed": 40,
        "quiet": 10,
        "elapsed": 0.5,
        "monthly_registrations": [10, 10, 20, 20, 1],
    }
    return CourseFact(**(facts | changes))


def outlook(**changes):
    return analyze_teacher_learning([course(**changes)])[0]


def test_the_pace_is_carried_to_the_end():
    got = outlook()
    assert got.expected_completion_pct == 80.0
    assert not got.at_risk
    assert got.reason == "40 of 100 completed with 50% of the time over; 10 stopped learning."


def test_those_who_stopped_are_not_counted_on():
    assert outlook(quiet=45).expected_completion_pct == 55.0
    assert outlook(quiet=45).at_risk
    # What is completed already is never taken away.
    assert outlook(completed=70, quiet=60, elapsed=1.0).expected_completion_pct == 70.0


def test_a_finished_course_reads_what_happened():
    assert outlook(completed=30, quiet=0, elapsed=1.0).expected_completion_pct == 30.0
    assert outlook(completed=30, quiet=0, elapsed=1.7).expected_completion_pct == 30.0


def test_too_little_says_nothing():
    for early in (outlook(onboarded=9, completed=9, quiet=0), outlook(elapsed=0.1)):
        assert early.expected_completion_pct is None
        assert not early.at_risk
    assert outlook(onboarded=0, completed=0, quiet=0).expected_completion_pct is None


def test_the_month_still_going_on_is_no_fall():
    assert trend_of([10, 10, 20, 20, 1]) == "rising"
    assert trend_of([20, 20, 10, 10, 90]) == "falling"
    assert trend_of([10, 10, 10, 11, 0]) == "steady"
    assert trend_of([0, 0, 0, 4, 0]) == "rising"
    assert trend_of([0, 0, 0, 0, 0]) == "steady"
    assert trend_of([5, 5, 5]) == "unknown"
    assert trend_of([]) == "unknown"
