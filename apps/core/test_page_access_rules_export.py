"""Go reads the pages each role opens from an export; it must not go stale."""

from pathlib import Path

from django.conf import settings
from django.test import SimpleTestCase

from apps.core.management.commands.export_page_access_rules import (
    EXPORT_PATH,
    rendered,
)


class PageAccessRulesExportTest(SimpleTestCase):
    def test_the_exported_pages_are_this_applications(self):
        self.assertEqual(
            (Path(settings.BASE_DIR) / EXPORT_PATH).read_text(encoding="utf-8"),
            rendered(),
            "Run: python manage.py export_page_access_rules",
        )
