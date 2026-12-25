"""The Go gateway builds the project page from the same rules as this application.

Go embeds platform/backend/internal/projectprofile/rules.json. This test fails
the moment one of the doors, names or statuses it carries changes without
the file being exported again (python manage.py export_project_profile_rules).
"""

from __future__ import annotations

from pathlib import Path

from django.conf import settings
from django.test import SimpleTestCase

from apps.projects.management.commands.export_project_profile_rules import (
    EXPORT_PATH,
    rendered,
)


class ProjectProfileRulesExportTest(SimpleTestCase):
    def test_the_gateways_copy_of_the_project_profile_rules_is_current(self):
        exported = (Path(settings.BASE_DIR) / EXPORT_PATH).read_text(encoding="utf-8")

        self.assertEqual(
            exported,
            rendered(),
            "The project page's rules changed; run "
            "`python manage.py export_project_profile_rules` so the Go gateway "
            "builds the page the same way.",
        )
