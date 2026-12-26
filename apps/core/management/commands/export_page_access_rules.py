"""Write which pages each role opens for the Go gateway.

platform/backend/internal/pageaccess/pages.json is what
``RolePermissionService.can_view_page`` answers for every role (and every
alias the navigation knows it by) and every page key, so Go decides whether a
role may open a link exactly as this application does. An acting appointment
(apps.acting) opens its acting role's pages less the ones it withholds, and is
answered here under its policy key. routes.json beside it is this
application's URL patterns, in resolution order, with each view's gates and
name. A change to PAGE_PERMISSIONS, the URLs or the acting policy must be
exported again;
apps/core/test_page_access_rules_export.py fails until it is.

    python manage.py export_page_access_rules
"""

from __future__ import annotations

import json
from pathlib import Path
from types import SimpleNamespace

from django.conf import settings
from django.core.management.base import BaseCommand

from django.urls import get_resolver
from django.urls.resolvers import URLResolver

from apps.acting.policy import ACTING_ROLES
from apps.core.navigation import PAGE_PERMISSIONS
from apps.core.permissions import RolePermissionService, _page_permissions_of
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


def _export_gated(view) -> bool:
    while view is not None:
        if getattr(view, "export_permission", False):
            return True
        view = getattr(view, "__wrapped__", None)
    return False


def _view_name(view) -> str:
    while getattr(view, "__wrapped__", None) is not None:
        view = view.__wrapped__
    return getattr(view, "__name__", "")


def _walk(resolver, prefix: str = "^"):
    for entry in resolver.url_patterns:
        regex = prefix + entry.pattern.regex.pattern.lstrip("^")
        if isinstance(entry, URLResolver):
            yield from _walk(entry, regex)
        else:
            yield regex, entry.callback


def routes() -> list[dict]:
    """Every URL pattern, in the order the resolver tries them."""
    return [
        {
            "regex": regex,
            "pages": list(_page_permissions_of(view)),
            "export": _export_gated(view),
            "view": _view_name(view),
        }
        for regex, view in _walk(get_resolver())
    ]


def _pages() -> set[str]:
    return set(PAGE_PERMISSIONS) | {page for r in routes() for page in r["pages"]}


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


def _acting_answer(entry, pages: set[str]) -> dict:
    role = _answer(entry.acting_role_value, pages)
    return {
        "pages": [page for page in role["pages"] if page not in entry.withheld_pages],
        "export": role["export"]
        and Permission.EXPORT.value not in entry.withheld_permission_values(),
    }


def rules() -> dict:
    pages = _pages()
    return {
        "roles": {
            **{role: _answer(role, pages) for role in (*EdifyRole.values(), *ALIASES)},
            **{
                entry.key: _acting_answer(entry, pages)
                for entry in ACTING_ROLES.values()
            },
        },
        "member_withheld": sorted(MEMBER_WITHHELD_PAGES),
    }


def rendered() -> str:
    return json.dumps(rules()) + "\n"


def rendered_routes() -> str:
    return json.dumps(routes()) + "\n"


class Command(BaseCommand):
    help = "Write the pages each role opens for the Go gateway."

    def handle(self, *args, **options):
        for relative, text in (
            (EXPORT_PATH, rendered()),
            (ROUTES_PATH, rendered_routes()),
        ):
            path = Path(settings.BASE_DIR) / relative
            path.write_text(text, encoding="utf-8")
            self.stdout.write(f"Wrote {path}")
