"""The regional pages count the same activities as this application."""

from __future__ import annotations

from pathlib import Path

from django.conf import settings
from django.test import SimpleTestCase

from apps.hr.management.commands.export_regional_rules import EXPORT_PATH, rendered


class RegionalRulesExportTest(SimpleTestCase):
    def test_the_gateways_copy_of_the_regional_rules_is_current(self):
        exported = (Path(settings.BASE_DIR) / EXPORT_PATH).read_text(encoding="utf-8")

        self.assertEqual(
            exported,
            rendered(),
            "The regional pages' rules changed; run "
            "`python manage.py export_regional_rules`.",
        )
