"""Write the acting leadership policy for the Go gateway.

Go owns acting appointments (owner brief, 2026-11-11: "acting leadership").
It reads who may appoint whom, the labels, and what each appointment
delegates and withholds from platform/backend/internal/acting/acting_policy.json,
which this command writes from apps.acting.policy.ACTING_ROLES. A change to
the policy here must be exported again; apps/acting/tests/test_policy_export.py
fails until it is, so the two can never drift.

    python manage.py export_acting_policy
"""

from __future__ import annotations

import json
from pathlib import Path

from django.conf import settings
from django.core.management.base import BaseCommand

from apps.acting.middleware import PERSONAL_VIEWS
from apps.acting.policy import ACTING_ROLES, COMMON_WRITE_PAGES, ActingRole

EXPORT_PATH = Path("platform/backend/internal/acting/acting_policy.json")
#: What the middleware answers for every action the application has, for the
#: Go gateway's own reading of the policy to be tested against.
WRITES_PATH = Path("platform/backend/internal/acting/testdata/writes.json")


def granted(entry: ActingRole) -> dict:
    """What an appointment grants, as ``services.grant_snapshot`` records it
    beside the seat."""
    return {
        "delegated_write_pages": sorted(entry.delegated_write_pages),
        "follow_up_actions": sorted(entry.follow_up_views or ()),
        "withheld_actions": sorted(entry.withheld_views),
        "delegated_read_pages": sorted(entry.delegated_read_pages),
        "withheld_pages": sorted(entry.withheld_pages),
        "withheld_permissions": sorted(entry.withheld_permission_values()),
        "withheld_authorities": sorted(entry.withheld_authorities),
    }


def policy() -> dict:
    return {
        "roles": [
            {
                "key": entry.key,
                "acting_role": entry.acting_role_value,
                "appointee_role": entry.appointee_role.value,
                "appointer_role": entry.appointer_role.value,
                "scope_type": entry.scope_type,
                "label": entry.label,
                "short_label": entry.short_label,
                "scope_label": entry.scope_label,
                "granted": granted(entry),
                "follow_up_only": entry.follow_up_views is not None,
                "keeps_own_page_writes": entry.keeps_own_page_writes,
            }
            for entry in ACTING_ROLES.values()
        ],
        "page_roles": page_roles(),
        # What any acting capacity may change: the person's own account pages,
        # and the routes with no page gate that are their own account's.
        "common_write_pages": sorted(COMMON_WRITE_PAGES),
        "personal_views": sorted(PERSONAL_VIEWS),
    }


def page_roles() -> list[str]:
    """The roles the Acting Leadership page opens to."""
    from apps.core.permissions import RolePermissionService, can_open_url
    from apps.core.rbac import EdifyRole
    from apps.schools.management.commands.export_school_directory_rules import (
        _role_user,
    )

    return sorted(
        role.value
        for role in EdifyRole
        if RolePermissionService.can_view_page(
            _role_user(role.value), "acting_leadership"
        )
        and can_open_url(_role_user(role.value), "/acting-leadership")
    )


def writes() -> list[dict]:
    """``may_write_route`` for each action, by its view and page gates."""
    from types import SimpleNamespace

    from django.urls import get_resolver

    from apps.acting.middleware import _view_name, may_write_route
    from apps.core.management.commands.export_page_access_rules import _walk
    from apps.core.permissions import _page_permissions_of

    answers: dict[tuple, dict] = {}
    for _, view in _walk(get_resolver()):
        pages = sorted(_page_permissions_of(view))
        name = _view_name(view)
        answers.setdefault(
            (name, tuple(pages)),
            {
                "view": name,
                "pages": pages,
                "may": sorted(
                    entry.key
                    for entry in ACTING_ROLES.values()
                    if may_write_route(
                        SimpleNamespace(acting_role=entry.acting_role_value), view
                    )
                ),
            },
        )
    return [answers[key] for key in sorted(answers)]


def rendered_writes() -> str:
    rows = ",\n".join(json.dumps(row, sort_keys=True) for row in writes())
    return f"[\n{rows}\n]\n"


def rendered() -> str:
    return json.dumps(policy(), indent=2, sort_keys=True) + "\n"


class Command(BaseCommand):
    help = "Write the acting leadership policy for the Go gateway."

    def handle(self, *args, **options):
        for name, text in ((EXPORT_PATH, rendered()), (WRITES_PATH, rendered_writes())):
            path = Path(settings.BASE_DIR) / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text, encoding="utf-8")
            self.stdout.write(f"wrote {name}")
