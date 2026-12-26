"""The drawer, the availability service, and the guards that keep them honest.

The scheduling drawer used to be one universal form holding every field any
activity might need, with the irrelevant ones hidden by ``x-show``. That is
not a rule, it is a suggestion: a hidden input still submits. A planner who
typed 30 participants for a Training and then switched the purpose to a Visit
posted 30 participants on a visit, and participant counts multiply into cost.

So the drawer is generated from the selected activity's Workflow Profile, the
values it no longer has a field for are cleared, and the backend clears them
again on arrival. These tests hold all three layers.
"""

from __future__ import annotations

import datetime
import json
from io import StringIO
from unittest.mock import ANY, patch

from django.core.management import call_command
from django.test import Client, SimpleTestCase, TestCase
from django.utils import timezone

from apps.accounts.models import StaffProfile, StaffSchoolAssignment, User
from apps.activities.models import Activity
from apps.activity_catalogue.availability import (
    CLUSTER,
    SCHOOL,
    available_activity_types,
    training_activity_options,
    validate_priority_training_selection,
)
from apps.activity_catalogue.models import ActivityCatalogueItem
from apps.activity_catalogue.scheduling_health import scheduling_health
from apps.activity_catalogue.services import resolve_activity_intervention
from apps.clusters.models import Cluster
from apps.core.enums import ExecutorType, ParticipantMode, SsaIntervention
from apps.core.exceptions import BadRequest
from apps.core.fy import get_operational_fy
from apps.core.tests.days import takes_no_work
from apps.geography.models import District, Region
from apps.partners.models import Partner
from apps.projects.models import Project
from apps.schools.models import School


def _check(report: dict, key: str) -> dict:
    return next(c for c in report["checks"] if c["key"] == key)


#: What the cost preview receives when the planner has typed no materials.
NO_MATERIALS = {"printingPages": "", "photocopyPages": "", "photocopyCopies": ""}


class AvailableActivityTypeServiceTest(TestCase):
    @classmethod
    def setUpTestData(cls):
        cls.region = Region.objects.create(name="Avail Region")
        cls.district = District.objects.create(
            name="Avail District", region=cls.region, district_type="primary"
        )
        cls.school = School.objects.create(
            school_id="AVAIL-1",
            name="Avail School",
            region=cls.region,
            district=cls.district,
            school_type="client",
        )
        cls.cluster = Cluster.objects.create(
            name="Avail Cluster",
            region=cls.region,
            district=cls.district,
            status="active",
        )

    def test_school_context_offers_standard_support_first(self):
        rows = available_activity_types(planning_context=SCHOOL, school=self.school)
        self.assertTrue(rows)
        kinds = [row["workflowKind"] for row in rows]
        self.assertIn("school_visit", kinds)
        self.assertIn("in_school_training", kinds)
        # Standard support is the ordinary answer and sorts ahead of the
        # programme's named curriculum titles. Burying "School Visit" under
        # twelve of those is how planners concluded a Project was required.
        self.assertTrue(rows[0]["standardSupport"])

    def test_cluster_context_offers_cluster_work(self):
        rows = available_activity_types(planning_context=CLUSTER, cluster=self.cluster)
        kinds = {row["workflowKind"] for row in rows}
        self.assertIn("cluster_meeting", kinds)
        self.assertIn("cluster_training", kinds)
        self.assertNotIn("school_visit", kinds)

    def test_training_options_carry_governed_metadata_and_delivery_context(self):
        school_rows = {
            row["stableCode"]: row
            for row in training_activity_options(planning_context=SCHOOL)
        }
        cluster_rows = {
            row["stableCode"]: row
            for row in training_activity_options(planning_context=CLUSTER)
        }

        self.assertTrue(school_rows)
        self.assertTrue(cluster_rows)
        self.assertTrue(all(row["category"] for row in school_rows.values()))
        self.assertTrue(all(row["ssaIndicator"] for row in school_rows.values()))

        self.assertIn("EDTECH_FOUNDATIONS", school_rows)
        self.assertEqual(
            school_rows["EDTECH_FOUNDATIONS"]["interventions"],
            [SsaIntervention.LEARNING_ENVIRONMENT],
        )
        self.assertNotIn("TAM_I", school_rows)

        self.assertIn("TAM_I", cluster_rows)
        self.assertEqual(
            cluster_rows["TAM_I"]["interventions"],
            [SsaIntervention.EXPOSURE_TO_WORD_OF_GOD],
        )
        self.assertEqual(cluster_rows["TAM_I"]["category"], "Christian Transformation")
        self.assertEqual(
            cluster_rows["TAM_I"]["ssaIndicator"], "Exposure to God's Word"
        )
        self.assertEqual(
            cluster_rows["LITERACY_NUMERACY_PROJECT"]["interventions"],
            [SsaIntervention.LEARNING_ENVIRONMENT],
        )
        self.assertNotIn("EDTECH_FOUNDATIONS", cluster_rows)

    def test_the_catalogue_mapping_recommends_an_intervention_it_does_not_impose(self):
        """A course suggests a target; the planner names the real one.

        TAM I is mapped to Exposure to God's Word. A planner delivering it at
        a school whose confirmed weakness is Leadership used to be refused
        outright — "not approved for that SSA intervention" — which made the
        recommendation a requirement. The mapping is now the default, not a
        gate.
        """
        tam = ActivityCatalogueItem.objects.get(stable_code="TAM_I")

        self.assertEqual(
            validate_priority_training_selection(
                tam.id,
                planning_context=CLUSTER,
                intervention=SsaIntervention.LEADERSHIP,
            )["ssaIntervention"],
            SsaIntervention.EXPOSURE_TO_WORD_OF_GOD,
        )
        self.assertEqual(
            resolve_activity_intervention(
                tam,
                requested_intervention=SsaIntervention.LEADERSHIP,
            ),
            SsaIntervention.LEADERSHIP,
        )
        # Naming none still falls back to what the catalogue recommends.
        self.assertEqual(
            resolve_activity_intervention(tam, requested_intervention=None),
            SsaIntervention.EXPOSURE_TO_WORD_OF_GOD,
        )
        # A value outside the canonical eight is not a planning choice; every
        # intervention analytic downstream is keyed on them.
        with self.assertRaisesMessage(
            BadRequest, "Choose a valid canonical SSA intervention."
        ):
            resolve_activity_intervention(tam, requested_intervention="not_an_ssa")

    def test_an_intervention_never_removes_standard_support(self):
        """The heart of the correction.

        Financial Health has no school-level named curriculum response. Under
        the old rule that meant "nothing to schedule here"; now it means the
        standard responses answer it, as they answer any intervention.
        """
        rows = available_activity_types(
            planning_context=SCHOOL,
            school=self.school,
            intervention=SsaIntervention.FINANCIAL_HEALTH,
        )
        kinds = {row["workflowKind"] for row in rows}
        self.assertIn("school_visit", kinds)
        self.assertIn("in_school_training", kinds)

    def test_no_standard_support_item_requires_a_project(self):
        for row in available_activity_types(
            planning_context=SCHOOL, school=self.school
        ):
            if row["standardSupport"]:
                self.assertFalse(
                    row["requiresProject"],
                    f"{row['label']} would block ordinary support on a Project",
                )

    def test_the_profile_states_the_participant_rule_for_each_type(self):
        rows = {
            row["workflowKind"]: row
            for row in available_activity_types(
                planning_context=SCHOOL, school=self.school
            )
        }
        self.assertEqual(rows["school_visit"]["participantMode"], ParticipantMode.NONE)
        self.assertFalse(rows["school_visit"]["requiresParticipants"])
        # School-level training is costed as a school visit, with no
        # participant-meal quantity in the planning drawer.
        self.assertEqual(
            rows["in_school_training"]["participantMode"], ParticipantMode.NONE
        )
        self.assertFalse(rows["in_school_training"]["participantCategories"])
        self.assertFalse(rows["in_school_training"]["requiresParticipants"])


class ScheduleDrawerFieldsTest(TestCase):
    """§8/§10 — what the drawer renders, per Workflow Profile."""

    @classmethod
    def setUpTestData(cls):
        cls.region = Region.objects.create(name="Drawer Region")
        cls.district = District.objects.create(
            name="Drawer District", region=cls.region, district_type="primary"
        )
        cls.school = School.objects.create(
            school_id="DRAWER-STD-1",
            name="Drawer Standard School",
            region=cls.region,
            district=cls.district,
            school_type="client",
        )
        cls.cluster = Cluster.objects.create(
            name="Drawer Cluster",
            region=cls.region,
            district=cls.district,
            status="active",
        )
        cls.owner_user = User.objects.create(
            id="drawer-portfolio-owner",
            email="drawer-owner@edify.org",
            name="Portfolio Owner",
            roles=["CCEO"],
            active_role="CCEO",
            is_active=True,
            status="active",
        )
        cls.owner = StaffProfile.objects.create(
            user=cls.owner_user,
            staff_number="DRAWER-OWNER",
        )
        StaffSchoolAssignment.objects.create(staff=cls.owner, school_id=cls.school.id)
        # The drawer opens for the person who will do the work. It used to be
        # driven by an Admin here purely because that role opened every school
        # regardless of assignment; Admin no longer plans field work, and the
        # school's own portfolio owner is the honest actor for these tests
        # anyway — it is whose My Plan the result lands on.
        cls.user = cls.owner_user
        cls.follow_up_source = Activity.objects.create(
            activity_type="cluster_training",
            activity_name_snapshot="Literacy Training",
            cluster=cls.cluster,
            fy=get_operational_fy(),
            quarter="Q4",
            planned_date=timezone.localdate() - datetime.timedelta(days=14),
            status="completed",
            attended_school_ids=[cls.school.id],
            focus_intervention=SsaIntervention.TEACHING_ENVIRONMENT,
        )
        Activity.objects.create(
            activity_type="cluster_training",
            activity_name_snapshot="Unattended Training",
            cluster=cls.cluster,
            fy=get_operational_fy(),
            quarter="Q4",
            planned_date=timezone.localdate() - datetime.timedelta(days=7),
            status="completed",
            attended_school_ids=[],
            focus_intervention=SsaIntervention.LEADERSHIP,
        )

    def _drawer(self) -> str:
        client = Client()
        client.force_login(self.user)
        response = client.get(
            f"/planning/schedule-modal?school_id={self.school.school_id}",
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 200)
        return response.content.decode("utf-8")

    def test_participant_inputs_are_conditional_not_always_present(self):
        """A field inside <template x-if> does not exist in the DOM until its
        condition holds, so it cannot submit a stale value. A field merely
        hidden with x-show does exist, and does submit."""
        html = self._drawer()
        self.assertIn('name="expected_participants"', html)
        self.assertIn(
            'x-if="showParticipants"',
            html,
            "the participant field is not profile-gated",
        )
        self.assertNotIn(
            "x-show=\"['training', 'in_school_training',",
            html,
            "the old always-rendered participant field is still in the drawer",
        )

    def test_school_support_is_never_planned_by_participant_category(self):
        """Who is in the room is a CLUSTER question.

        The three category boxes wrote a plan into the same columns that
        completion records attendance in, so a planned figure and a verified
        headcount could not be told apart on a single-school training.
        """
        html = self._drawer()
        for needle in (
            'name="teachers_attended"',
            'name="leaders_attended"',
            'name="other_participants"',
        ):
            self.assertNotIn(needle, html, "a participant category survived")
        self.assertNotIn("School leaders", html)

    def test_the_drawer_carries_a_workflow_profile_for_every_purpose(self):
        html = self._drawer()
        self.assertIn("profiles:", html)
        self.assertIn("onPurposeChange()", html)
        self.assertIn("showFollowUpPicker", html)

    def test_switching_purpose_clears_participant_state(self):
        html = self._drawer()
        self.assertIn("this.plannedParticipants = ''", html)

    def test_responsible_person_is_the_portfolio_owner_not_a_delivery_picker(self):
        html = self._drawer()
        self.assertIn("Responsible person", html)
        self.assertIn("Portfolio Owner", html)
        self.assertNotIn('id="executor_type"', html)
        self.assertNotIn('id="assigned_partner_id"', html)

    def test_purpose_specific_workflows_are_rendered_without_stale_inputs(self):
        html = self._drawer()
        self.assertIn('x-if="showFollowUpPicker"', html)
        self.assertIn('name="source_activity_id"', html)
        self.assertIn('x-if="showSsaDataGathering"', html)
        self.assertIn("Data Gathering", html)
        self.assertIn("TS-", html)
        self.assertIn("Literacy Training", html)
        self.assertNotIn("Unattended Training", html)

    def test_post_assigns_the_portfolio_owner_server_side(self):
        client = Client()
        client.force_login(self.user)
        donor = ActivityCatalogueItem.objects.get(stable_code="STANDARD_DONOR_VISIT")
        with patch(
            "apps.frontend.views.planning_views.schedule_school_visit"
        ) as schedule:
            response = client.post(
                "/planning/schedule-action",
                {
                    "school_id": self.school.school_id,
                    "purpose_of_visit": "donor_visit",
                    "scheduled_date": str(timezone.localdate()),
                    "catalogue_item_id": donor.id,
                    "require_catalogue": "yes",
                    "delivery_type": "staff",
                    "executor_type": "staff",
                },
                HTTP_HX_REQUEST="true",
            )
        self.assertEqual(response.status_code, 200)
        payload = schedule.call_args.args[0]
        self.assertEqual(payload["responsibleStaffId"], self.owner.id)

    def test_schedule_button_keeps_a_dedicated_contrast_contract(self):
        html = self._drawer()
        self.assertIn("schedule-drawer-submit", html)

    def test_the_drawer_never_demands_a_project(self):
        html = self._drawer()
        self.assertNotIn("Create a Project", html)
        self.assertNotIn("requires a Project to continue", html)
        self.assertNotIn('id="training_project_id"', html)
        self.assertIn('id="training_activity_id"', html)
        self.assertIn("EdTech Foundations", html)
        self.assertIn("availableTrainingActivities", html)


class ClusterDrawerDeliveryTest(TestCase):
    """§15 — the cluster drawer's "Certified Partner Agency" must mean it.

    It offered that label and submitted ``delivery_type=partner``, which is
    the ASSIGNED-partner workflow: the activity was left waiting for the
    agency to pick a date staff had already picked. One label, two different
    commitments.
    """

    @classmethod
    def setUpTestData(cls):
        cls.region = Region.objects.create(name="ClusterDrawer Region")
        cls.district = District.objects.create(
            name="ClusterDrawer District", region=cls.region
        )
        cls.cluster = Cluster.objects.create(
            name="ClusterDrawer Cluster",
            region=cls.region,
            district=cls.district,
            status="active",
        )
        for index in range(3):
            School.objects.create(
                school_id=f"CLUSTER-DRAWER-{index}",
                name=f"Cluster Drawer School {index}",
                region=cls.region,
                district=cls.district,
                school_type="client",
                cluster_id=cls.cluster.id,
                cluster_status="clustered",
            )
        cls.literacy = Project.objects.create(
            name="Literacy",
            code="SP-LIT-DRAWER",
            category="intervention_specific",
            status="active",
            intervention=SsaIntervention.LEARNING_ENVIRONMENT,
        )
        cls.edtech_foundations = Project.objects.create(
            name="EdTech Foundations",
            code="SP-ETF-DRAWER",
            category="intervention_specific",
            status="active",
            intervention=SsaIntervention.LEARNING_ENVIRONMENT,
        )
        cls.edtech_integration = Project.objects.create(
            name="EdTech Integration",
            code="SP-ETI-DRAWER",
            category="intervention_specific",
            status="active",
            intervention=SsaIntervention.LEARNING_ENVIRONMENT,
        )
        cls.paused = Project.objects.create(
            name="Paused Teacher Pedagogy",
            code="SP-TP-DRAWER",
            category="intervention_specific",
            status="paused",
            intervention=SsaIntervention.TEACHING_ENVIRONMENT,
        )
        cls.certified = Partner.objects.create(
            name="Certified Cluster Agency",
            active_status=True,
            is_certified=True,
            coverage_districts=[cls.district.name],
        )
        cls.uncertified = Partner.objects.create(
            name="Uncertified Cluster Partner",
            active_status=True,
            is_certified=False,
        )
        # A CCEO who owns this cluster, for the same reason as above: cluster
        # scope is derived from the schools in the caller's own portfolio, so
        # assigning them the member schools is what makes the cluster theirs.
        cls.user = User.objects.create(
            id="cluster-drawer-cceo",
            email="cluster-drawer@edify.org",
            name="Cluster Drawer CCEO",
            roles=["CCEO"],
            active_role="CCEO",
            is_active=True,
            status="active",
        )
        cls.user_profile = StaffProfile.objects.create(
            user=cls.user,
            staff_number="CLUSTER-DRAWER-OWNER",
        )
        for member in School.objects.filter(cluster_id=cls.cluster.id):
            StaffSchoolAssignment.objects.create(
                staff=cls.user_profile, school_id=member.id
            )
        Cluster.objects.filter(id=cls.cluster.id).update(
            responsible_staff_id=cls.user_profile.id
        )
        cls.literacy_cluster_training = ActivityCatalogueItem.objects.get(
            stable_code="LITERACY_NUMERACY_PROJECT"
        )
        cls.tam_cluster_training = ActivityCatalogueItem.objects.get(
            stable_code="TAM_I"
        )
        ActivityCatalogueItem.objects.filter(
            id__in=[
                cls.literacy_cluster_training.id,
                cls.tam_cluster_training.id,
            ]
        ).update(requires_current_ssa=False)

    def _drawer(self) -> str:
        client = Client()
        client.force_login(self.user)
        response = client.get(
            f"/planning/schedule-modal?cluster_id={self.cluster.id}&action=training",
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 200)
        return response.content.decode("utf-8")

    def _drawer_for(self, action: str) -> str:
        client = Client()
        client.force_login(self.user)
        response = client.get(
            f"/planning/schedule-modal?cluster_id={self.cluster.id}&action={action}",
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 200)
        return response.content.decode("utf-8")

    def test_the_drawer_switches_between_training_and_meeting(self):
        """Owner, 2026-09-16: "when you switch from training to meeting, it
        has to close the cluster training drawer and reopen".

        The two modes were only reachable from two separate buttons behind the
        drawer, so changing your mind meant closing this one and hunting for
        the other — which is what made it look like two unrelated drawers. The
        switch reopens this one in the other mode.
        """
        training = self._drawer_for("training")
        meeting = self._drawer_for("meeting")

        online = self._drawer_for("online")

        for html in (training, meeting, online):
            # One Delivery mode dropdown offers every mode, from any of them
            # (owner, 2026-10-09: "remove Group training and Cluster meeting
            # radio button and then add them as dropdown on delivery mode").
            self.assertIn('id="cluster-delivery-mode"', html)
            self.assertNotIn('name="cluster_activity_type"', html)
            for value, label in (
                ("training", "Group Training"),
                ("meeting", "Cluster Meeting"),
                ("online", "Online Training"),
            ):
                self.assertRegex(html, rf'<option value="{value}"[^>]*>{label}<')
            # It reopens the whole drawer rather than hiding half a form.
            self.assertEqual(html.count('hx-target="#drawer-container"'), 1)
            self.assertIn(f'"cluster_id": "{self.cluster.id}"', html)
            # The switch is outside the form, so it is never posted with it.
            self.assertLess(
                html.index('id="cluster-delivery-mode"'),
                html.index('hx-post="/planning/schedule-action"'),
            )
        self.assertIn('<option value="training" selected>', training)
        self.assertIn('<option value="meeting" selected>', meeting)
        self.assertIn('<option value="online" selected>', online)
        # Online is a Group Training that posts its mode and asks for no
        # printing or photocopying: it is completely free.
        self.assertIn('value="cluster_training"', online)
        self.assertIn('name="delivery_mode" value="online"', online)
        self.assertNotIn('name="printing_pages"', online)
        self.assertNotIn('name="photocopy_pages"', online)
        self.assertIn('name="printing_pages"', training)
        self.assertNotIn('name="delivery_mode"', training)

        # The mode that is open is the one ticked, and the one the form posts.
        self.assertIn('value="cluster_training"', training)
        self.assertNotIn('value="cluster_meeting"', training)
        self.assertIn('value="cluster_meeting"', meeting)
        self.assertNotIn('value="cluster_training"', meeting)

    def test_a_meeting_asks_who_facilitates_it(self):
        """Owner, 2026-10-02: a cluster meeting takes a facilitator "just
        like when a partner is selected to facilitate when the staff schedules
        a training". The choice that booked a certified agency to run the
        meeting itself is gone: staff run it, and a partner facilitates."""
        html = self._drawer_for("meeting")
        self.assertIn('name="facilitating_partner_id"', html)
        self.assertIn('<option value="">Staff</option>', html)
        for partner in (self.certified, self.uncertified):
            self.assertIn(f'<option value="{partner.id}">{partner.name}</option>', html)
        self.assertIn('name="executor_type" value="staff"', html)
        self.assertIn('name="delivery_type" value="staff"', html)
        self.assertNotIn('value="certified_partner_agency"', html)
        self.assertNotIn('name="assigned_partner_id"', html)

    def test_a_training_asks_who_facilitates_it(self):
        """Owner, 2026-09-29: "scheduling training should have a Facilitated
        by field ... the list of partners in the database including the
        staff. If it is going to be done by Edify staff then it should just
        be Staff." It replaced the certified-agency delivery choice."""
        html = self._drawer()
        self.assertIn("Facilitated by", html)
        self.assertIn('name="facilitating_partner_id"', html)
        self.assertIn('<option value="">Staff</option>', html)
        # Every active partner, certified or not.
        self.assertIn(self.certified.name, html)
        self.assertIn(self.uncertified.name, html)
        self.assertNotIn('value="certified_partner_agency"', html)
        self.assertIn('name="executor_type" value="staff"', html)

    def test_training_asks_for_intervention_linked_activity_and_invited_schools(self):
        html = self._drawer()
        self.assertIn('name="teachers_per_school"', html)
        self.assertIn('name="leaders_per_school"', html)
        self.assertIn('name="other_per_school"', html)
        # Schools are ticked by name now, not counted into a box: the number
        # that multiplies into the budget is derived from the ticks, and the
        # completion register opens already filled in.
        self.assertNotIn('name="schools_invited"', html)
        self.assertEqual(html.count('name="invited_school_ids"'), 3)
        self.assertIn("toggleAll()", html)
        self.assertIn('name="focus_intervention"', html)
        self.assertIn('name="catalogue_item_id"', html)
        self.assertNotIn('name="project_id"', html)
        self.assertIn("Teaching as Mission (TAM)", html)
        self.assertIn("Literacy/ Numeracy", html)
        self.assertIn("SSA intervention association", html)
        self.assertIn("selectedActivity.ssaIntervention", html)
        self.assertNotIn("Select an intervention first", html)
        self.assertNotIn("Meeting goal", html)

    def test_cluster_card_drawer_uses_the_same_activity_training_contract(self):
        client = Client()
        client.force_login(self.user)
        response = client.get(
            f"/clusters/planner-drawer?cluster_id={self.cluster.id}"
            "&activity_type=training&fixed_cluster=true",
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 200)
        html = response.content.decode("utf-8")
        self.assertNotIn('name="project_id"', html)
        self.assertIn('name="focus_intervention"', html)
        self.assertIn('name="catalogue_item_id"', html)
        self.assertIn("Teaching as Mission (TAM)", html)
        self.assertIn("Literacy/ Numeracy", html)
        self.assertIn("Category", html)
        self.assertIn("SSA association", html)
        self.assertNotIn("Select an intervention first", html)
        self.assertNotIn('name="schools_invited"', html)
        self.assertIn('name="invited_school_ids"', html)
        self.assertIn('name="teachers_per_school"', html)
        self.assertIn(
            "Untick the ones that do not qualify or did not confirm",
            html,
        )
        attendance_row = html.split("data-cluster-training-attendance-row", 1)[1].split(
            'aria-live="polite"', 1
        )[0]
        self.assertIn('name="invited_school_ids"', attendance_row)
        # The planned date sits under the per-school numbers and above the
        # invited list, which takes the whole row (owner, 2026-09-12); it is
        # no longer beside the list.
        self.assertNotIn('name="scheduled_date"', attendance_row)
        per_school_end = html.index('name="other_per_school"')
        date_at = html.index('name="scheduled_date"')
        list_at = html.index("data-cluster-training-attendance-row")
        self.assertTrue(per_school_end < date_at < list_at)
        self.assertNotIn("Meeting purpose", html)
        self.assertNotIn("Session Goal", html)

    def test_cluster_planner_radios_align_and_only_schedule(self):
        html = self._cluster_card_drawer()

        self.assertIn("cluster-activity-type-options", html)
        self.assertEqual(
            html.count('class="cluster-activity-type-option '),
            2,
        )
        self.assertIn('id="cluster-activity-training"', html)
        self.assertIn('id="cluster-activity-meeting"', html)
        self.assertNotIn('id="assigned-partner-select"', html)
        self.assertNotIn("Choose a partner before assigning", html)
        self.assertNotIn("bg-emerald-600 hover:bg-emerald-700", html)

    def test_cluster_card_cost_preview_refreshes_for_numeric_input(self):
        html = self._cluster_card_drawer()
        # Every input that moves the total re-prices it. The six typed
        # figures (three per school, three materials by the page) debounce,
        # because they are typed; the school ticks fire on change, because a
        # tick is already a finished decision.
        self.assertEqual(
            html.count('hx-trigger="input changed delay:250ms, change"'), 6
        )
        self.assertEqual(
            html.count('hx-trigger="change" hx-include="#action-planner-form"'), 3
        )

    def test_cost_preview_derives_training_total_from_source_fields(self):
        client = Client()
        client.force_login(self.user)
        with patch(
            "apps.frontend.views.cluster_views._get_cost_preview_data",
            return_value={
                "catalogue_version": "test",
                "lines": [],
                "amount": 0,
                "can_schedule": True,
                "blockers": [],
            },
        ) as preview:
            response = client.get(
                "/clusters/cost-preview",
                {
                    "activity_type": "training",
                    "cluster_id": self.cluster.id,
                    # Deliberately stale: Alpine may not have updated this
                    # hidden field when HTMX starts serializing the form.
                    "expected_participants": "60",
                    "participants_per_school": "3",
                    "schools_invited": "12",
                },
                HTTP_HX_REQUEST="true",
            )

        self.assertEqual(response.status_code, 200)
        preview.assert_called_once_with(
            "training",
            36,
            self.cluster.id,
            planned_date=None,
            responsible_user_id=self.user.id,
            materials=NO_MATERIALS,
            principal=ANY,
            facilitator_answer=None,
        )

    def test_cost_preview_adds_the_per_school_categories_up_itself(self):
        """The drawer asks who comes from each school and never asks for the
        per-school total, so the preview adds the three numbers rather than
        pricing a rendered figure that can be one keystroke behind."""
        client = Client()
        client.force_login(self.user)
        with patch(
            "apps.frontend.views.cluster_views._get_cost_preview_data",
            return_value={
                "catalogue_version": "test",
                "lines": [],
                "amount": 0,
                "can_schedule": True,
                "blockers": [],
            },
        ) as preview:
            response = client.get(
                "/clusters/cost-preview",
                {
                    "activity_type": "training",
                    "cluster_id": self.cluster.id,
                    "expected_participants": "999",
                    "teachers_per_school": "2",
                    "leaders_per_school": "1",
                    "other_per_school": "0",
                    "schools_invited": "3",
                },
                HTTP_HX_REQUEST="true",
            )

        self.assertEqual(response.status_code, 200)
        preview.assert_called_once_with(
            "training",
            9,
            self.cluster.id,
            planned_date=None,
            responsible_user_id=self.user.id,
            materials=NO_MATERIALS,
            principal=ANY,
            facilitator_answer=None,
        )

    def test_cost_preview_prices_the_materials_the_planner_typed(self):
        """Printing by the page, photocopying by the page and the copy
        (owner, 2026-09-15). The preview receives the three inputs as typed;
        a blank one is no materials, never a default."""
        client = Client()
        client.force_login(self.user)
        with patch(
            "apps.frontend.views.cluster_views._get_cost_preview_data",
            return_value={
                "catalogue_version": "test",
                "lines": [],
                "amount": 0,
                "can_schedule": True,
                "blockers": [],
            },
        ) as preview:
            response = client.get(
                "/clusters/cost-preview",
                {
                    "activity_type": "meeting",
                    "cluster_id": self.cluster.id,
                    "teachers_per_school": "1",
                    "leaders_per_school": "1",
                    "other_per_school": "",
                    "printing_pages": "12",
                    "photocopy_pages": "4",
                    "photocopy_copies": "",
                },
                HTTP_HX_REQUEST="true",
            )
        self.assertEqual(response.status_code, 200)
        preview.assert_called_once_with(
            "meeting",
            6,
            self.cluster.id,
            planned_date=None,
            responsible_user_id=self.user.id,
            materials={
                "printingPages": "12",
                "photocopyPages": "4",
                "photocopyCopies": "",
            },
            principal=ANY,
            facilitator_answer=None,
        )

    def test_the_planner_drawer_asks_for_materials_and_reads_blank_as_zero(self):
        """Owner, 2026-09-15: the per-school fields are not required, and a
        field the planner cleared comes back as 0 on a re-render rather than
        the first-open default quietly restored."""
        first_open = self._cluster_card_drawer()
        for needle in (
            'name="printing_pages"',
            'name="photocopy_pages"',
            'name="photocopy_copies"',
        ):
            self.assertIn(needle, first_open)
        self.assertNotIn('step="1" required', first_open)
        # First open: the training default of two teachers per school.
        self.assertIn("teachers: 2,", first_open)

        client = Client()
        client.force_login(self.user)
        response = client.get(
            f"/clusters/planner-drawer?cluster_id={self.cluster.id}"
            "&activity_type=training&fixed_cluster=true"
            "&teachers_per_school=&leaders_per_school=1&other_per_school="
            "&printing_pages=9&photocopy_pages=&photocopy_copies=30",
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 200)
        html = response.content.decode("utf-8")
        self.assertIn("teachers: 0,", html)
        self.assertIn("leaders: 1,", html)
        self.assertIn("other: 0,", html)
        # Materials round-trip exactly as typed.
        self.assertIn("printingPages: '9',", html)
        self.assertIn("photocopyPages: '',", html)
        self.assertIn("photocopyCopies: '30',", html)
        self.assertIn("copiesTouched: true,", html)

    def test_the_posted_materials_are_stored_and_priced_by_the_page(self):
        """The whole seam for materials: the Cluster Action Planner posts
        pages and copies, the service stores them, and the cost lines carry
        printing = pages x rate and photocopying = pages x copies x rate."""
        from apps.budget.costing_service import active_catalogue
        from apps.budget.models import CostSetting

        catalogue = active_catalogue("2026")
        CostSetting.objects.filter(
            catalogue=catalogue, key="printing_training_materials"
        ).update(unit_cost=500, approved_minimum=500)
        CostSetting.objects.filter(
            catalogue=catalogue, key="photocopying_training_materials"
        ).update(unit_cost=100, approved_minimum=100)

        client = Client()
        client.force_login(self.user)
        scheduled = timezone.localdate() + datetime.timedelta(days=2)
        while takes_no_work(scheduled):
            scheduled += datetime.timedelta(days=1)
        response = client.post(
            "/clusters/schedule-activity",
            {
                "cluster_id": self.cluster.id,
                "activity_type": "meeting",
                "scheduled_date": scheduled.isoformat(),
                "teachers_per_school": "",
                "leaders_per_school": "2",
                "other_per_school": "",
                "printing_pages": "10",
                "photocopy_pages": "4",
                "photocopy_copies": "6",
                "responsible_staff_id": self.user_profile.id,
            },
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 200, response.content)
        activity = Activity.objects.get(cluster_id=self.cluster.id)
        self.assertEqual(activity.activity_type, "cluster_meeting")
        # Blank per-school fields are zero, not a refusal.
        self.assertEqual(
            (
                activity.teachers_per_school,
                activity.leaders_per_school,
                activity.other_per_school,
            ),
            (0, 2, 0),
        )
        self.assertEqual(activity.expected_participants, 6)
        self.assertEqual(
            (
                activity.printing_pages,
                activity.photocopy_pages,
                activity.photocopy_copies,
            ),
            (10, 4, 6),
        )
        by_key = {
            line.cost_setting_key: line for line in activity.schedule_cost_lines.all()
        }
        self.assertEqual(by_key["printing_training_materials"].amount, 10 * 500)
        self.assertEqual(by_key["photocopying_training_materials"].amount, 4 * 6 * 100)

    def test_a_meeting_with_no_pages_carries_no_materials_line(self):
        """Left blank or at zero, printing fetches no cost (owner,
        2026-09-15)."""
        client = Client()
        client.force_login(self.user)
        scheduled = timezone.localdate() + datetime.timedelta(days=2)
        while takes_no_work(scheduled):
            scheduled += datetime.timedelta(days=1)
        response = client.post(
            "/clusters/schedule-activity",
            {
                "cluster_id": self.cluster.id,
                "activity_type": "meeting",
                "scheduled_date": scheduled.isoformat(),
                "leaders_per_school": "2",
                "printing_pages": "0",
                "photocopy_pages": "",
                "photocopy_copies": "6",
                "responsible_staff_id": self.user_profile.id,
            },
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 200, response.content)
        activity = Activity.objects.get(cluster_id=self.cluster.id)
        self.assertIsNone(activity.printing_pages)
        self.assertIsNone(activity.photocopy_pages)
        self.assertEqual(activity.photocopy_copies, 6)
        keys = set(
            activity.schedule_cost_lines.values_list("cost_setting_key", flat=True)
        )
        self.assertNotIn("printing_training_materials", keys)
        self.assertNotIn("photocopying_training_materials", keys)

    def _cluster_card_drawer(self) -> str:
        client = Client()
        client.force_login(self.user)
        response = client.get(
            f"/clusters/planner-drawer?cluster_id={self.cluster.id}"
            "&activity_type=training&fixed_cluster=true",
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 200)
        return response.content.decode("utf-8")

    def test_training_post_requires_a_governed_training_and_derives_intervention(self):
        client = Client()
        client.force_login(self.user)
        response = client.post(
            "/planning/schedule-action",
            {
                "cluster_id": self.cluster.id,
                "activity_type": "cluster_training",
                "scheduled_date": timezone.localdate() + datetime.timedelta(days=2),
                "participants_per_school": "2",
                "schools_invited": "2",
            },
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 400)
        self.assertIn("Select the Training", response.content.decode("utf-8"))

        response = client.post(
            "/planning/schedule-action",
            {
                "cluster_id": self.cluster.id,
                "activity_type": "cluster_training",
                "focus_intervention": SsaIntervention.LEARNING_ENVIRONMENT,
                "scheduled_date": timezone.localdate() + datetime.timedelta(days=2),
                "participants_per_school": "2",
                "schools_invited": "2",
            },
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 400)
        self.assertIn("Select the Training", response.content.decode("utf-8"))

    def test_the_posted_categories_become_the_per_school_figure(self):
        """The whole seam, drawer to database: the form posts who comes from
        each school and nothing else, and the view/service pair derive the
        per-school figure and the total from it."""
        client = Client()
        client.force_login(self.user)
        scheduled = timezone.localdate() + datetime.timedelta(days=2)
        while takes_no_work(scheduled):
            scheduled += datetime.timedelta(days=1)
        response = client.post(
            "/planning/schedule-action",
            {
                "cluster_id": self.cluster.id,
                "activity_type": "cluster_training",
                "catalogue_item_id": self.literacy_cluster_training.id,
                "focus_intervention": SsaIntervention.LEARNING_ENVIRONMENT,
                "scheduled_date": scheduled.isoformat(),
                "teachers_per_school": "3",
                "leaders_per_school": "1",
                "other_per_school": "0",
                "schools_invited": "2",
                "delivery_type": "staff",
                "override_reason": "Drawer seam test fixture has no SSA records.",
            },
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 200, response.content)
        activity = Activity.objects.get(catalogue_item=self.literacy_cluster_training)
        self.assertIsNone(activity.project_id)
        self.assertEqual(activity.teachers_per_school, 3)
        self.assertEqual(activity.leaders_per_school, 1)
        self.assertEqual(activity.participants_per_school, 4)
        self.assertEqual(activity.expected_participants, 8)

    def _post_group_training(self, **extra):
        client = Client()
        client.force_login(self.user)
        scheduled = timezone.localdate() + datetime.timedelta(days=2)
        while takes_no_work(scheduled):
            scheduled += datetime.timedelta(days=1)
        return client.post(
            "/planning/schedule-action",
            {
                "cluster_id": self.cluster.id,
                "activity_type": "cluster_training",
                "catalogue_item_id": self.literacy_cluster_training.id,
                "focus_intervention": SsaIntervention.LEARNING_ENVIRONMENT,
                "scheduled_date": scheduled.isoformat(),
                "teachers_per_school": "3",
                "leaders_per_school": "1",
                "other_per_school": "0",
                "schools_invited": "2",
                "delivery_type": "staff",
                "override_reason": "Drawer seam test fixture has no SSA records.",
                **extra,
            },
            HTTP_HX_REQUEST="true",
        )

    def test_an_online_group_training_is_saved_free(self):
        """Owner, 2026-10-09: "add schedule for online training on the cluster
        training schedule ... online training fetches no cost it is free"."""
        from apps.activities.online_training import ONLINE_TRAINING
        from apps.activities.pair_costing import pair_cost_notes
        from apps.activities.services import reprice_activity

        response = self._post_group_training(delivery_mode="online")

        self.assertEqual(response.status_code, 200, response.content)
        activity = Activity.objects.get(catalogue_item=self.literacy_cluster_training)
        self.assertEqual(activity.activity_type, "cluster_training")
        self.assertEqual(activity.programme_delivery_mode, "online")
        # The same training for the same people; only the price differs.
        self.assertEqual(activity.expected_participants, 8)
        self.assertEqual(activity.schedule_cost_lines.count(), 0)
        self.assertFalse(activity.est_cost_cents)
        self.assertFalse(activity.cost_missing)
        self.assertTrue(Activity.objects.filter(ONLINE_TRAINING, id=activity.id))
        # Free by rule, and said so, rather than read as unpriced.
        self.assertEqual(
            pair_cost_notes([activity]), {activity.id: "(online training: no cost)"}
        )
        # Its rows say how it is delivered, and count it as a group training.
        from apps.activities import training_names
        from apps.frontend.work_plan_tables import delivery_mode

        self.assertEqual(training_names.mode_of_delivery(activity), "Online Training")
        self.assertEqual(training_names.delivery_of(activity), "group")
        self.assertEqual(delivery_mode(activity, None), "Online Training")
        # A later re-pricing leaves it free.
        reprice_activity(activity)
        activity.refresh_from_db()
        self.assertEqual(activity.schedule_cost_lines.count(), 0)
        self.assertFalse(activity.cost_missing)

    def test_an_in_person_group_training_is_still_costed(self):
        response = self._post_group_training(delivery_mode="in_person")

        self.assertEqual(response.status_code, 200, response.content)
        activity = Activity.objects.get(catalogue_item=self.literacy_cluster_training)
        self.assertIsNone(activity.programme_delivery_mode)
        self.assertGreater(activity.schedule_cost_lines.count(), 0)

    def test_the_online_cost_preview_is_zero(self):
        client = Client()
        client.force_login(self.user)
        preview = client.get(
            "/clusters/cost-preview",
            {
                "cluster_id": self.cluster.id,
                "activity_type": "cluster_training",
                "delivery_mode": "online",
            },
        )
        self.assertContains(preview, "data-online-training-free")
        self.assertContains(preview, "UGX 0")

    def test_the_ticked_schools_are_recorded_as_invitations(self):
        """The Planning cluster drawer ticks schools by name; the view used to
        drop the list and keep only the count, so no invitation was recorded
        and nothing could tell a checked school from a walk-in."""
        from apps.activities.models import ClusterActivityAttendance

        client = Client()
        client.force_login(self.user)
        scheduled = timezone.localdate() + datetime.timedelta(days=2)
        while takes_no_work(scheduled):
            scheduled += datetime.timedelta(days=1)
        members = list(
            School.objects.filter(cluster_id=self.cluster.id).order_by("school_id")
        )
        response = client.post(
            "/planning/schedule-action",
            {
                "cluster_id": self.cluster.id,
                "activity_type": "cluster_training",
                "catalogue_item_id": self.tam_cluster_training.id,
                "scheduled_date": scheduled.isoformat(),
                "participants_per_school": "2",
                "invited_school_ids": [members[0].id, members[1].id],
                "delivery_type": "staff",
                "override_reason": "Drawer seam test fixture has no SSA records.",
            },
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 200, response.content)
        activity = Activity.objects.get(catalogue_item=self.tam_cluster_training)
        self.assertEqual(activity.schools_invited, 2)
        self.assertEqual(
            set(
                ClusterActivityAttendance.objects.filter(
                    activity=activity, invited=True
                ).values_list("school_id", flat=True)
            ),
            {members[0].id, members[1].id},
        )

    def _post_cluster_training(self, **extra):
        client = Client()
        client.force_login(self.user)
        scheduled = timezone.localdate() + datetime.timedelta(days=2)
        while takes_no_work(scheduled):
            scheduled += datetime.timedelta(days=1)
        response = client.post(
            "/planning/schedule-action",
            {
                "cluster_id": self.cluster.id,
                "activity_type": "cluster_training",
                "catalogue_item_id": self.tam_cluster_training.id,
                "scheduled_date": scheduled.isoformat(),
                "participants_per_school": "2",
                "schools_invited": "2",
                "delivery_type": "staff",
                "override_reason": "Drawer seam test fixture has no SSA records.",
                **extra,
            },
            HTTP_HX_REQUEST="true",
        )
        self.assertEqual(response.status_code, 200, response.content)
        return Activity.objects.get(catalogue_item=self.tam_cluster_training)

    def test_selected_training_post_takes_the_trainings_intervention_and_total(self):
        """The training's own SSA intervention is the one scheduled.

        Owner, 2026-10-06: "The SSA intervention relationship must be
        authoritative … Do not allow Training = School Improvement Trainings,
        SSA Intervention = Financial Health." TAM I is linked to Exposure to
        God's Word, so a post naming Teaching Environment is saved under
        Exposure to God's Word. This reverses the rule of 2026-09-30, under
        which the posted intervention was kept and which this test pinned
        until then.
        """
        activity = self._post_cluster_training(
            focus_intervention=SsaIntervention.TEACHING_ENVIRONMENT,
        )
        self.assertEqual(
            activity.focus_intervention, SsaIntervention.EXPOSURE_TO_WORD_OF_GOD
        )
        self.assertIsNone(activity.project_id)
        self.assertEqual(activity.schools_invited, 2)
        self.assertEqual(activity.expected_participants, 4)

    def test_the_course_still_supplies_the_intervention_when_none_is_named(self):
        """Removing the block does not remove the recommendation."""
        activity = self._post_cluster_training()
        self.assertEqual(
            activity.focus_intervention, SsaIntervention.EXPOSURE_TO_WORD_OF_GOD
        )


class SchedulingHealthTest(TestCase):
    @classmethod
    def setUpTestData(cls):
        cls.region = Region.objects.create(name="Health Region")
        cls.district = District.objects.create(
            name="Health District", region=cls.region, district_type="primary"
        )
        cls.school = School.objects.create(
            school_id="HEALTH-1",
            name="Health School",
            region=cls.region,
            district=cls.district,
            school_type="client",
        )

    #: CORE-01. A freshly seeded platform is NOT green, and pretending
    #: otherwise is what this audit found. The Core package declares a
    #: mandatory core assessment and the seeded catalogue carries no item that
    #: can schedule one, so `scheduling_core_package_slot_unschedulable` fails
    #: out of the box. That is a real, reported configuration gap — what a
    #: Core Assessment costs is a Country Director decision — and the check
    #: exists precisely to say so rather than let it stay silent.
    #:
    #: Pinned as an exact set, both directions: a NEW failing check has to be
    #: looked at, and configuring the catalogue item empties this list and
    #: fails the test until somebody removes the entry. Neither can drift.
    # Was ["scheduling_core_package_slot_unschedulable"], because a seeded
    # platform genuinely shipped unable to schedule a mandatory Core slot.
    # D5 answered it -- a Core Assessment is costed as the school visit the
    # staff are already making -- so the seed is clean again. Pinned as an
    # exact list in both directions: a new failing check has to be looked at,
    # and re-adding one has to be deliberate.
    KNOWN_SEED_GAPS = []

    def test_a_clean_platform_is_green_apart_from_its_known_seed_gap(self):
        report = scheduling_health()
        failing = sorted(c["key"] for c in report["checks"] if c["status"] == "fail")
        self.assertEqual(
            failing,
            self.KNOWN_SEED_GAPS,
            "the seeded platform's failing checks changed — either something "
            "regressed, or the core assessment became schedulable and this "
            "list should shrink",
        )

    def test_every_check_except_the_seed_gap_passes_on_a_clean_platform(self):
        """The original assertion, kept as what it was actually testing."""
        report = scheduling_health()
        failing = [
            c["key"]
            for c in report["checks"]
            if c["status"] == "fail" and c["key"] not in self.KNOWN_SEED_GAPS
        ]
        self.assertEqual(failing, [])

    def test_it_notices_when_standard_support_loses_its_catalogue_item(self):
        """The early-warning check for the original defect.

        Retiring the standard school-visit item puts the platform straight
        back into "no approved Catalogue Activity costs a school visit".
        """
        ActivityCatalogueItem.objects.filter(
            stable_code="STANDARD_SCHOOL_VISIT"
        ).update(status="retired")
        report = scheduling_health()
        check = _check(report, "scheduling_standard_support_available")
        self.assertEqual(check["status"], "fail")
        self.assertIn("school_visit", check["detail"])

    def test_it_notices_a_visit_carrying_participants(self):
        Activity.objects.create(
            activity_type="school_visit",
            school=self.school,
            status="scheduled",
            fy="2026",
            quarter="Q1",
            planned_date=timezone.localdate(),
            catalogue_item=ActivityCatalogueItem.objects.get(
                stable_code="STANDARD_SCHOOL_VISIT"
            ),
            expected_participants=25,
        )
        check = _check(scheduling_health(), "scheduling_visit_participant_values")
        self.assertEqual(check["status"], "fail")
        self.assertEqual(check["actual"], 1)

    def test_it_notices_a_booked_agency_still_asked_to_schedule(self):
        agency = Partner.objects.create(
            name="Health Agency", active_status=True, is_certified=True
        )
        Activity.objects.create(
            activity_type="in_school_training",
            school=self.school,
            status="assigned_to_partner",
            fy="2026",
            quarter="Q1",
            planned_date=timezone.localdate(),
            delivery_type="partner",
            executor_type=ExecutorType.CERTIFIED_PARTNER_AGENCY,
            assigned_partner_id=agency.id,
        )
        check = _check(scheduling_health(), "scheduling_agency_awaiting_schedule")
        self.assertEqual(check["status"], "fail")

    def test_a_cancelled_booking_is_history_not_a_fault(self):
        agency = Partner.objects.create(
            name="Cancelled Agency", active_status=True, is_certified=True
        )
        Activity.objects.create(
            activity_type="in_school_training",
            school=self.school,
            status="cancelled",
            fy="2026",
            quarter="Q1",
            planned_date=timezone.localdate(),
            delivery_type="partner",
            executor_type=ExecutorType.CERTIFIED_PARTNER_AGENCY,
            assigned_partner_id=agency.id,
        )
        # Asserted against the agency checks rather than the report's overall
        # `healthy`, which is False on a seeded platform for a reason that has
        # nothing to do with cancelled bookings (CORE-01, see
        # KNOWN_SEED_GAPS above). Naming the checks this test is actually
        # about is stronger than the flag it used to read.
        agency_checks = [
            c
            for c in scheduling_health()["checks"]
            if c["key"].startswith("scheduling_agency_")
        ]
        self.assertTrue(agency_checks)
        self.assertEqual(
            [c["key"] for c in agency_checks if c["status"] == "fail"],
            [],
            "a cancelled booking is history, not a live agency fault",
        )


class RepairCommandTest(TestCase):
    @classmethod
    def setUpTestData(cls):
        cls.region = Region.objects.create(name="Repair Region")
        cls.district = District.objects.create(
            name="Repair District", region=cls.region, district_type="primary"
        )
        cls.school = School.objects.create(
            school_id="REPAIR-1",
            name="Repair School",
            region=cls.region,
            district=cls.district,
            school_type="client",
        )
        cls.visit_item = ActivityCatalogueItem.objects.get(
            stable_code="STANDARD_SCHOOL_VISIT"
        )

    def _stale_visit(self):
        return Activity.objects.create(
            activity_type="school_visit",
            school=self.school,
            status="scheduled",
            fy="2026",
            quarter="Q1",
            planned_date=timezone.localdate(),
            catalogue_item=self.visit_item,
            expected_participants=30,
            teachers_attended=25,
        )

    def _run(self, *args) -> dict:
        out = StringIO()
        call_command("repair_scheduling_rules", *args, stdout=out)
        return json.loads(out.getvalue())

    def test_dry_run_reports_without_changing_anything(self):
        activity = self._stale_visit()
        report = self._run("--dry-run")
        self.assertEqual(report["repaired"]["visitParticipantsCleared"], 1)
        activity.refresh_from_db()
        self.assertEqual(activity.expected_participants, 30)

    def test_it_clears_stale_visit_participants_and_is_idempotent(self):
        from apps.audit.models import AuditLog

        activity = self._stale_visit()
        first = self._run()
        self.assertEqual(first["repaired"]["visitParticipantsCleared"], 1)
        activity.refresh_from_db()
        self.assertIsNone(activity.expected_participants)
        self.assertIsNone(activity.teachers_attended)
        audit = AuditLog.objects.get(
            action="data_repair.scheduling_rules.visit_participants_cleared",
            subject_id=activity.id,
        )
        self.assertEqual(audit.payload["before"]["expected_participants"], 30)
        self.assertIsNone(audit.payload["after"]["expected_participants"])

        second = self._run()
        self.assertEqual(second["repaired"]["visitParticipantsCleared"], 0)
        self.assertEqual(
            AuditLog.objects.filter(
                action="data_repair.scheduling_rules.visit_participants_cleared",
                subject_id=activity.id,
            ).count(),
            1,
        )

    def test_an_artificial_looking_project_is_reported_never_unlinked(self):
        """§31 — the correct value here depends on what a person intended.

        Standard support attached to a Project may be the old workaround, or
        may be genuine Project delivery. Unlinking on suspicion would move
        money between programmes on a guess.
        """
        from apps.projects.models import Project

        project = Project.objects.create(
            name="Repair Project", code="REPAIR-P", status="active", category="pilot"
        )
        activity = Activity.objects.create(
            activity_type="school_visit",
            school=self.school,
            status="scheduled",
            fy="2026",
            quarter="Q1",
            planned_date=timezone.localdate(),
            catalogue_item=self.visit_item,
            project_id=project.id,
        )
        report = self._run()
        flagged = [
            row["activityId"]
            for row in report["manualReview"]["possibleArtificialProject"]
        ]
        self.assertIn(activity.id, flagged)
        activity.refresh_from_db()
        self.assertEqual(activity.project_id, project.id)

    def test_a_booked_agency_is_not_left_asked_to_schedule(self):
        agency = Partner.objects.create(
            name="Repair Agency", active_status=True, is_certified=True
        )
        activity = Activity.objects.create(
            activity_type="in_school_training",
            school=self.school,
            status="assigned_to_partner",
            fy="2026",
            quarter="Q1",
            planned_date=timezone.localdate(),
            scheduled_date=timezone.now(),
            delivery_type="partner",
            executor_type=ExecutorType.CERTIFIED_PARTNER_AGENCY,
            assigned_partner_id=agency.id,
            responsible_staff_id="some-staff-id",
        )
        report = self._run()
        self.assertEqual(report["repaired"]["agencyBookingStatusCorrected"], 1)
        self.assertEqual(report["repaired"]["agencyStaffExecutorCleared"], 1)
        activity.refresh_from_db()
        self.assertEqual(activity.status, "partner_scheduled")
        self.assertIsNone(activity.responsible_staff_id)
        self.assertEqual(activity.monitored_by_staff_id, "some-staff-id")


class PartnerMyPlanActionTest(TestCase):
    """§20 — a booked agency prepares, then starts. It never re-schedules."""

    @classmethod
    def setUpTestData(cls):
        cls.region = Region.objects.create(name="Action Region")
        cls.district = District.objects.create(
            name="Action District", region=cls.region
        )
        cls.school = School.objects.create(
            school_id="ACTION-1",
            name="Action School",
            region=cls.region,
            district=cls.district,
            school_type="client",
        )

    def _activity(self, planned_date):
        return Activity.objects.create(
            activity_type="in_school_training",
            school=self.school,
            status="partner_scheduled",
            fy="2026",
            quarter="Q1",
            planned_date=planned_date,
            delivery_type="partner",
            executor_type=ExecutorType.CERTIFIED_PARTNER_AGENCY,
        )

    def test_on_the_day_the_action_is_start(self):
        from apps.my_plan.services import compute_next_action

        today = timezone.localdate()
        action = compute_next_action(self._activity(today), today)
        self.assertEqual(action["action"], "start")

    def test_before_the_day_the_action_is_prepare_never_schedule(self):
        from apps.my_plan.services import compute_next_action

        today = timezone.localdate()
        action = compute_next_action(
            self._activity(today + datetime.timedelta(days=5)), today
        )
        self.assertNotEqual(action["action"], "schedule")
        self.assertEqual(action["action"], "prepare")

    def test_the_agency_gets_a_todo_not_just_a_notification(self):
        """§21 — an obligation nothing carries forward is not an obligation.

        A booked agency used to fall through to the generic "View Details"
        next action, which the To-Do service filters out entirely: the
        booking notification was the only thing telling them, and it scrolled
        away. The To-Do query also had no partner branch at all — it scoped
        by staff identifiers, which a partner organisation never has.
        """
        from apps.command_center.todo_service import get_todos

        agency = Partner.objects.create(
            name="Todo Agency", active_status=True, is_certified=True
        )
        agency_user = User.objects.create_user(
            email="todo-agency@partner.test",
            name="Todo Agency Admin",
            roles=["PartnerFieldOfficer"],
            active_role="PartnerFieldOfficer",
            password="x",
            is_active=True,
        )
        Partner.objects.filter(id=agency.id).update(user=agency_user)
        activity = self._activity(timezone.localdate() + datetime.timedelta(days=6))
        Activity.objects.filter(id=activity.id).update(
            assigned_partner_id=agency.id, fy=get_operational_fy()
        )

        payload = get_todos(agency_user)
        titles = [row["title"] for row in payload["todos"]]
        self.assertIn("Prepare", titles)


class DrawerLabelRowTest(SimpleTestCase):
    """A checkbox label that lays itself out as a row keeps that layout inside a
    drawer (owner, 2026-09-12: "make sure the school is in the same row as the
    checkbox, not on the second floor"). drawers.css sets every drawer label to
    block, which outranks the `flex` utility on the planner's invited-school
    rows; the sheet now keeps flex labels flex."""

    def test_the_drawer_stylesheet_keeps_flex_labels_on_one_row(self):
        from pathlib import Path

        css = Path("static/css/drawers.css").read_text()
        self.assertIn(
            ".drawer-body label.flex,\n.drawer-body label.inline-flex {\n  display: flex;\n}",
            css,
        )
        html = Path(
            "templates/partials/clusters/cluster_action_planner_drawer.html"
        ).read_text()
        self.assertIn(
            '<label class="flex items-center gap-2.5 px-3 py-2 cursor-pointer hover:bg-slate-50">',
            html,
        )
        # checkbox, then the school id, then the name — all on that one row
        box = html.index('name="invited_school_ids"')
        ident = html.index("{{ s.school_id }}", box)
        name = html.index("{{ s.name }}", box)
        self.assertLess(box, ident)
        self.assertLess(ident, name)
        self.assertNotIn('<span class="block', html[box:name])
        # the per-school counts are digits, so they stay three across
        self.assertEqual(
            html.count('<div class="grid grid-cols-3 gap-2" data-keep-columns>'), 2
        )
        self.assertIn(
            ".drawer-body .grid:not(.grid-cols-7):not([data-keep-columns]) {\n  grid-template-columns: minmax(0, 1fr);\n}",
            css,
        )
        self.assertNotIn("repeat(2, minmax(0, 1fr));\n    align-items: start;", css)
        self.assertIn('> [class*="col-span-"] {\n  grid-column: auto;\n}', css)
        self.assertNotIn(
            "@container drawer (min-width: 40rem)",
            Path("static/css/consistency.css").read_text(),
        )
