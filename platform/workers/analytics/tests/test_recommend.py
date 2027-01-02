"""The fifteen conditions, each seen, each silent when a figure is unknown."""

import grpc
import pytest
from edify.analytics.v1 import portfolio_pb2, portfolio_pb2_grpc

from edify_analytics import server as worker
from edify_analytics.recommend import CONDITIONS, Facts, recommend

SEEN = {
    "planning_behind": Facts("country", "c", visits_due=100, visits_planned=40),
    "low_execution": Facts(
        "country", "c", visits_due=100, visits_planned=90, fell_due=50, done_of_due=20
    ),
    "core_package": Facts("school", "s", package=8, package_due=4, package_done=1),
    "ssa_declining": Facts("country", "c", compared=20, declined=10, ssa_change=-0.4),
    "lead_support": Facts("staff", "p", fell_due=20, done_of_due=8),
    "no_training": Facts("country", "c", schools=50, schools_without_training=30),
    "low_attendance": Facts("cluster", "k", meetings=2, invited=20, came=8),
    "partner_completion": Facts("partner", "p", fell_due=10, done_of_due=2),
    "not_applied": Facts("school", "s", days_unseen=60),
    "edtech_use": Facts("country", "c", devices_checked=40, devices_working=10),
    "online_completion": Facts("country", "c", online_teachers=60, online_completed=12),
    "financial_health": Facts("country", "c", finance_schools=30, finance_average=3.2),
    "strong_cluster": Facts(
        "cluster", "k", meetings=3, invited=30, came=29, compared=5, ssa_change=0.9
    ),
    "champion_review": Facts(
        "school", "s", package=8, package_due=8, package_done=8, ssa=8.4, ssa_change=0.6
    ),
    "missing_data": Facts("country", "c", records_expected=90, records_missing=30),
}


def test_every_condition_is_covered():
    assert set(SEEN) == {c.key for c in CONDITIONS}
    assert len(CONDITIONS) == 15


@pytest.mark.parametrize("key", SEEN)
def test_a_condition_is_seen_with_its_evidence(key):
    (one,) = [r for r in recommend([SEEN[key]], 5) if r.condition == key]
    assert one.id == SEEN[key].id
    assert one.problem and one.action and one.outcome and one.responsible_role
    assert one.evidence and all(label and value for label, value in one.evidence)
    assert one.priority in {"high", "medium", "low"}


@pytest.mark.parametrize("kind", ["country", "staff", "cluster", "partner", "school"])
def test_nothing_is_concluded_from_what_is_unknown(kind):
    assert recommend([Facts(kind, "x")], 5) == ()


def test_a_country_without_a_rule_is_not_said_to_be_behind():
    assert recommend([Facts("country", "c", visits_planned=0)], 5) == ()


def test_too_few_records_say_nothing():
    assert recommend([Facts("staff", "p", fell_due=2, done_of_due=0)], 5) == ()


def test_the_worst_come_first_and_the_list_is_short():
    rows = [Facts("partner", f"p{n}", fell_due=100, done_of_due=n) for n in range(10)]
    assert [r.id for r in recommend(rows, 3)] == ["p0", "p1", "p2"]


def test_over_grpc_a_zero_is_known_and_a_missing_figure_is_not():
    server, port = worker.build_server("127.0.0.1:0")
    server.start()
    try:
        with grpc.insecure_channel(f"127.0.0.1:{port}") as channel:
            stub = portfolio_pb2_grpc.PortfolioAnalyticsServiceStub(channel)
            answer = stub.RecommendActions(
                portfolio_pb2.RecommendActionsRequest(
                    facts=[
                        portfolio_pb2.ImplementationFacts(
                            kind="partner", id="none-done", fell_due=9, done_of_due=0
                        ),
                        portfolio_pb2.ImplementationFacts(kind="partner", id="unknown", fell_due=9),
                    ]
                ),
                timeout=5,
            )
    finally:
        server.stop(0)
    assert answer.engine
    assert [(a.condition, a.id, a.priority) for a in answer.actions] == [
        ("partner_completion", "none-done", "high")
    ]
