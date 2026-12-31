"""The repair of faulty records: what it changes, that a preview changes
nothing, and that every change can be taken back."""

import csv
import io
import re
import tempfile
from pathlib import Path

from django.core.management import call_command
from django.core.management.base import CommandError
from django.db import connection
from django.test import TestCase

from apps.activities.models import (
    Activity,
    ActivityScheduleCostLine,
    ClusterActivityAttendance,
)
from apps.clusters.models import Cluster
from apps.partners.models import Partner, PartnerAssignment, PartnerMember
from apps.routes import tests as route_tests
from apps.routes.health import route_intelligence_checks
from apps.routes.models import DailyVisitRouteBatch
from apps.system_health.management.commands.repair_checked_records import (
    LISTS,
    TABLES,
)
from apps.system_health.services import _workflow_issues, missing_cost_lines_count


def _route_week(test):
    """The schools, staff and rates of the route tests, on their frozen day.
    Their set-up stops the clock and their tear-down starts it again."""
    test.addCleanup(route_tests.RouteIntelligenceTestCase.tearDown, test)
    route_tests.RouteIntelligenceTestCase.setUp(test)


class RepairCheckedRecordsTest(TestCase):
    _schedule = route_tests.RouteIntelligenceTestCase._schedule

    def setUp(self):
        _route_week(self)
        self._schedule(["RT-G1", "RT-G2", "RT-G3"])
        first, second, _ = Activity.objects.order_by("id")
        # One visit lost its lines, one its day, and the route kept its count.
        self.costless, self.alone = first, second
        ActivityScheduleCostLine.objects.filter(activity=first).delete()
        Activity.objects.filter(id=first.id).update(est_cost_cents=1)
        Activity.objects.filter(id=second.id).update(daily_visit_batch=None)
        self.partner = Partner.objects.create(name="Repair Partner")
        base = {
            "fy": "2026",
            "quarter": "Q4",
            "planned_date": route_tests.VISIT_DAY,
            "delivery_type": "partner",
            "status": "assigned_to_partner",
        }
        self.handed = Activity.objects.create(
            activity_type="school_visit",
            school=self.k1,
            assigned_partner_id=self.partner.id,
            **base,
        )
        self.cluster = Cluster.objects.create(
            name="Goma", region=self.region, district=self.primary
        )
        type(self.g1).objects.filter(id__in=[self.g1.id, self.g2.id]).update(
            cluster_id=self.cluster.id
        )
        meeting = {**base, "delivery_type": "staff", "status": "cancelled"}
        self.one = Activity.objects.create(activity_type="cluster_meeting", **meeting)
        self.two = Activity.objects.create(activity_type="cluster_meeting", **meeting)
        for activity, schools in (
            (self.one, (self.g1, self.g2)),
            (self.two, (self.g1, self.k1)),  # k1 is in no cluster: not guessed
        ):
            for school in schools:
                ClusterActivityAttendance.objects.create(
                    activity=activity, school=school, invited=True
                )

    def rows(self):
        out = {}
        with connection.cursor() as c:
            for table in TABLES:
                c.execute(f'SELECT to_jsonb(t)::text FROM "{table}" t ORDER BY 1')
                out[table] = [r[0] for r in c.fetchall()]
        return out

    def run_it(self, *args):
        out = io.StringIO()
        call_command("repair_checked_records", *args, stdout=out)
        return out.getvalue()

    def approved(self):
        return re.search(r"--approved (\S+)", self.run_it()).group(1)

    def test_a_preview_changes_nothing(self):
        before = self.rows()
        text = self.run_it()
        self.assertIn("PREVIEW", text)
        self.assertIn("costs: 1 repaired, 0 left", text)
        self.assertIn("handovers: 1 repaired, 0 left", text)
        self.assertIn("clusters: 1 repaired, 1 left", text)
        self.assertEqual(self.rows(), before)

    def test_the_approved_repair_is_made_and_taken_back(self):
        before = self.rows()
        self.assertEqual(missing_cost_lines_count(), 1)
        text = self.run_it("--apply", "--approved", self.approved())
        self.assertEqual(missing_cost_lines_count(), 0)
        self.assertEqual(route_intelligence_checks()["costRouteCountMismatch"], 0)
        self.alone.refresh_from_db()
        self.assertIsNotNone(self.alone.daily_visit_batch_id)
        self.assertEqual(
            PartnerAssignment.objects.get(scheduled_activity=self.handed).partner,
            self.partner,
        )
        self.one.refresh_from_db()
        self.two.refresh_from_db()
        self.assertEqual(self.one.cluster_id, self.cluster.id)
        self.assertIsNone(self.two.cluster_id)
        # The three visits share one day's money again.
        self.assertEqual(
            sum(
                ActivityScheduleCostLine.objects.filter(
                    cost_setting_key="primary_transport_per_day"
                ).values_list("amount", flat=True)
            ),
            280000,
        )
        self.assertNotEqual(self.rows(), before)

        repair = re.search(r"--undo (\S+)", text).group(1)
        self.run_it("--undo", repair)
        self.assertEqual(self.rows(), before)
        with self.assertRaisesMessage(CommandError, "already taken back"):
            self.run_it("--undo", repair)

    def test_a_request_sent_back_follows_its_plan_and_one_sent_on_does_not(self):
        from apps.fund_requests.models import WeeklyFundRequest

        week = WeeklyFundRequest.objects.filter(responsible_user=self.staff.id)
        self.assertEqual(week.update(status="returned_by_pl"), 1)
        before = self.rows()
        text = self.run_it("--apply", "--approved", self.approved())
        self.assertEqual(week.get().status, "returned_by_pl")
        self.run_it("--undo", re.search(r"--undo (\S+)", text).group(1))
        self.assertEqual(self.rows(), before)

        week.update(status="submitted_to_pl")
        before = self.rows()
        try:
            text = self.run_it()
            self.assertIn("days: 0 repaired", text)
        except CommandError as why:
            self.assertIn("already confirmed, approved or paid", str(why))
        self.assertEqual(self.rows(), before)

    def test_other_numbers_than_those_approved_change_nothing(self):
        before = self.rows()
        with self.assertRaisesMessage(CommandError, "not the ones approved"):
            self.run_it(
                "--apply",
                "--approved",
                "costs=9,days=9,handovers=9,clusters=9,routes=9",
            )
        self.assertEqual(self.rows(), before)
        with self.assertRaisesMessage(CommandError, "Give the approved number"):
            self.run_it("--apply")

    def test_later_work_is_never_overwritten_by_an_undo(self):
        text = self.run_it("--apply", "--approved", self.approved())
        Activity.objects.filter(id=self.one.id).update(focus_intervention="literacy")
        now = self.rows()
        with self.assertRaisesMessage(CommandError, "1 of these records changed"):
            self.run_it("--undo", re.search(r"--undo (\S+)", text).group(1))
        self.assertEqual(self.rows(), now)

    def test_the_staff_lists_are_written(self):
        School = type(self.g1)
        School.objects.filter(id=self.g4.id).update(name="=HYPERLINK(1)")
        with tempfile.TemporaryDirectory() as folder:
            self.run_it("--lists", folder)
            files = {p.stem: p for p in Path(folder).glob("*.csv")}
            self.assertEqual(set(files), set(LISTS))
            with open(files["schools-without-a-cluster"], encoding="utf-8-sig") as f:
                names = {row["school"] for row in csv.DictReader(f)}
        self.assertIn("'=HYPERLINK(1)", names)


class ChecksThatReportedGoodRecordsTest(TestCase):
    _schedule = route_tests.RouteIntelligenceTestCase._schedule

    def setUp(self):
        _route_week(self)

    def test_a_training_on_a_visit_day_is_no_route_fault(self):
        self._schedule(["RT-G1", "RT-G2", "RT-G3"])
        day = DailyVisitRouteBatch.objects.get().cost_batch
        type(day).objects.filter(id=day.id).update(school_count=4)
        self.assertEqual(route_intelligence_checks()["costRouteCountMismatch"], 0)

    def test_a_day_of_trainings_alone_falls_short_of_no_target(self):
        self._schedule(["RT-G1", "RT-G2"], reason="short week")
        day = DailyVisitRouteBatch.objects.get().cost_batch
        type(day).objects.filter(id=day.id).update(reason="")
        key = "underTargetBatchesMissingReason"
        self.assertEqual(_workflow_issues()[key], 1)
        Activity.objects.filter(daily_visit_batch=day).update(
            activity_type="cluster_training"
        )
        self.assertEqual(_workflow_issues()[key], 0)

    def test_partner_work_and_districts(self):
        partner = Partner.objects.create(name="P")
        type(self.g1).objects.update(planning_readiness="ready_for_support_planning")
        PartnerAssignment.objects.create(
            partner=partner,
            school=self.g1,
            assigning_staff_id=self.staff.id,
            expected_activity_type="school_visit",
            status="pending_scheduling",
        )
        self.primary.district_type = None
        self.primary.save()
        found = _workflow_issues()
        self.assertEqual(found["partnerAssignedStillInStaffPlanning"], 0)
        self.assertEqual(found["partnerAssignmentsInvisibleToPartner"], 1)
        # This CCEO has no primary district, so the district's own mark counts.
        self.assertGreater(found["districtsMissingClassification"], 0)

        PartnerMember.objects.create(partner=partner, name="M", user=self.staff)
        self.staff_profile.primary_district_id = self.primary.id
        self.staff_profile.save()
        found = _workflow_issues()
        self.assertEqual(found["partnerAssignmentsInvisibleToPartner"], 0)
        self.assertEqual(found["districtsMissingClassification"], 0)
        self.assertEqual(_workflow_issues()["partnerAssignedStillInStaffPlanning"], 0)
        with self.settings(PARTNER_SUPPORTED_SCHOOL_PLANNING_VISIBILITY_ENABLED=False):
            self.assertEqual(
                _workflow_issues()["partnerAssignedStillInStaffPlanning"], 1
            )
