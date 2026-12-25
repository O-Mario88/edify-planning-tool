"""Write which pages each role opens for the Go gateway.

platform/backend/internal/pageaccess/pages.json is what
``RolePermissionService.can_view_page`` answers for every role (and every
alias the navigation knows it by) and every page key, so Go decides whether a
role may open a link exactly as this application does. A change to
PAGE_PERMISSIONS must be exported again;
apps/core/test_page_access_rules_export.py fails until it is.

    python manage.py export_page_access_rules
"""

from __future__ import annotations

import json
from pathlib import Path
from types import SimpleNamespace

from django.conf import settings
from django.core.management.base import BaseCommand

from apps.core.navigation import PAGE_PERMISSIONS
from apps.core.permissions import RolePermissionService
from apps.core.rbac import EdifyRole, Permission, permissions_for_role
from apps.partners.member_scope import MEMBER_WITHHELD_PAGES

EXPORT_PATH = Path("platform/backend/internal/pageaccess/pages.json")

#: The gates on this application's URL patterns (exported beside it): a page a
#: view names is a page even when PAGE_PERMISSIONS has no entry for it.
ROUTES_PATH = EXPORT_PATH.with_name("routes.json")

#: Older spellings of a role that a stored account may still carry.
ALIASES = {
    "ProgramLead": EdifyRole.COUNTRY_PROGRAM_LEAD,
    "Country Director": EdifyRole.COUNTRY_DIRECTOR,
    "Impact Assessment": EdifyRole.IMPACT_ASSESSMENT,
    "Regional Vice President": EdifyRole.REGIONAL_VICE_PRESIDENT,
    "Regional Program Lead": EdifyRole.REGIONAL_PROGRAM_LEAD,
    "Human Resources": EdifyRole.HUMAN_RESOURCES,
    "Project Coordinator": EdifyRole.PROJECT_COORDINATOR,
}


def _pages() -> set[str]:
    routes = json.loads((Path(settings.BASE_DIR) / ROUTES_PATH).read_text("utf-8"))
    return set(PAGE_PERMISSIONS) | {page for r in routes for page in r["pages"] or ()}


def _answer(role: str, pages: set[str]) -> dict:
    permissions = permissions_for_role(role)
    user = SimpleNamespace(
        id="export",
        user_id="export",
        is_authenticated=True,
        is_superuser=False,
        active_role=role,
        roles=[role],
        permissions=permissions,
    )
    return {
        "pages": sorted(
            page for page in pages if RolePermissionService.can_view_page(user, page)
        ),
        "export": Permission.EXPORT.value in permissions,
    }


def rules() -> dict:
    pages = _pages()
    return {
        "roles": {
            role: _answer(role, pages) for role in (*EdifyRole.values(), *ALIASES)
        },
        "member_withheld": sorted(MEMBER_WITHHELD_PAGES),
    }


def rendered() -> str:
    return json.dumps(rules()) + "\n"


class Command(BaseCommand):
    help = "Write the pages each role opens for the Go gateway."

    def handle(self, *args, **options):
        path = Path(settings.BASE_DIR) / EXPORT_PATH
        path.write_text(rendered(), encoding="utf-8")
        self.stdout.write(f"Wrote {path}")
