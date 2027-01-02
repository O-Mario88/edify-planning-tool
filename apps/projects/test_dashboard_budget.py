"""A project's budget and progress are of work that stands."""

from __future__ import annotations

from datetime import date

from django.test import TestCase
from django.utils import timezone

from apps.activities.models import Activity, ActivityScheduleCostLine
from apps.projects.dashboard_service import get_dashboard
from apps.projects.test_project_capacity import _World


class _Principal:
    def __init__(self, user, profile):
        self.user_id = self.id = user.id
        self.active_role = user.active_role
        self.staff_profile_id = profile.id


class ProjectBudgetTest(_World, TestCase):
    def setUp(self):
        self.build()

    def _work(self, status, deleted=False):
        activity = Activity.objects.create(
            activity_type="school_visit",
            status=status,
            fy="2027",
            planned_month=11,
            planned_date=date(2026, 11, 5),
            responsible_staff_id=self.cceo.id,
            school=self.schools[0],
            project_id=self.project.id,
            deleted_at=timezone.now() if deleted else None,
        )
        ActivityScheduleCostLine.objects.create(
            activity=activity,
            cost_setting_key="transport",
            label="Transport",
            unit_cost=1000,
            quantity=1,
            amount=1000,
            fiscal_year="2027",
            month=11,
        )

    def test_deleted_and_called_off_work_costs_nothing_and_is_not_left_to_do(self):
        self._work("scheduled")
        self._work("closed")
        self._work("cancelled")
        self._work("deferred")
        self._work("scheduled", deleted=True)

        data = get_dashboard(
            _Principal(self.coordinator_user, self.coordinator),
            self.project.id,
            {"fy": "2027"},
        )

        row = next(p for p in data["portfolio"] if p["id"] == self.project.id)
        self.assertEqual(row["budget"], "UGX 2K")
        self.assertEqual(row["completion"], 50)
