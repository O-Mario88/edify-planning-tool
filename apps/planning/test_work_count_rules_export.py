"""Go counts planned, done and approved work as this application does."""

from __future__ import annotations

from pathlib import Path

from django.conf import settings
from django.test import SimpleTestCase

from apps.planning.management.commands.export_work_count_rules import (
    EXPORT_PATH,
    rendered,
)


class WorkCountRulesExportTest(SimpleTestCase):
    def test_the_gateways_copy_of_the_counting_rules_is_current(self):
        exported = (Path(settings.BASE_DIR) / EXPORT_PATH).read_text(encoding="utf-8")

        self.assertEqual(
            exported,
            rendered(),
            "The counting rules changed; run "
            "`python manage.py export_work_count_rules`.",
        )
