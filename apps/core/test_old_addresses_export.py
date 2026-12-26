"""The Go gateway sends old addresses to the same places as this application.

platform/backend/internal/oldaddress keeps its own table; this file's answers
are what its test follows. A view that starts to redirect, or one that sends
its reader somewhere new, fails here until the answers are exported again
(python manage.py export_old_addresses) and the gateway's table agrees.
"""

from __future__ import annotations

from pathlib import Path
from urllib.parse import urlsplit

from django.conf import settings
from django.test import TestCase
from django.urls import get_resolver, resolve
from django.views.generic import RedirectView

from apps.core.management.commands.export_old_addresses import (
    ADDRESSES,
    EXPORT_PATH,
    rendered,
)
from apps.core.management.commands.export_page_access_rules import _walk


class OldAddressesExportTest(TestCase):
    maxDiff = None

    def test_the_gateways_answers_are_current(self):
        exported = (Path(settings.BASE_DIR) / EXPORT_PATH).read_text(encoding="utf-8")

        self.assertEqual(
            exported,
            rendered(),
            "An old address leads somewhere new; run `python manage.py "
            "export_old_addresses` and bring internal/oldaddress in step.",
        )

    def test_every_retired_section_and_moved_page_is_asked_about(self):
        asked = {resolve(urlsplit(address).path).func for address in ADDRESSES}

        missed = [
            route
            for route, view in _walk(get_resolver())
            if (
                getattr(view, "__name__", "").startswith("retired_")
                or getattr(view, "view_class", None) is RedirectView
            )
            and view not in asked
            # The framework's own admin site, which is not this application's pages.
            and not route.startswith("^admin/")
        ]

        self.assertEqual(missed, [])
