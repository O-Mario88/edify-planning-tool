"""The three regional roles land on a page of theirs, not on another role's
dashboard."""

from django.contrib.auth import get_user_model
from django.test import TestCase

from apps.core.rbac import EdifyRole


class RegionalRoleLandingTests(TestCase):
    def test_each_lands_on_my_performance(self):
        for role in (
            EdifyRole.ASSOCIATE_COUNTRY_DIRECTOR,
            EdifyRole.REGIONAL_EDTECH_LEAD,
            EdifyRole.ONLINE_TRAINING_COORDINATOR,
        ):
            with self.subTest(role=role.value):
                user = get_user_model().objects.create_user(
                    email=f"{role.value.lower()}@landing.test",
                    password="x",
                    name=role.value,
                    roles=[role.value],
                    active_role=role.value,
                )
                self.client.force_login(user)
                response = self.client.get("/dashboard")
                self.assertRedirects(
                    response, "/my-performance", fetch_redirect_response=False
                )
