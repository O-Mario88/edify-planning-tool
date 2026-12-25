"""Write the Upload Center's rules for the Go gateway.

Go builds the Upload Center (/uploads: apps.documents.views
.upload_center_view, apps.documents.upload_center.UploadCenterService and
pages/documents/upload_center.html) from what this command writes to
platform/backend/internal/uploadcenter/rules.json: for each role, whether it
may open the page, the upload actions it is offered, whether it has the
Admin's upload drawer, the permissions that decide which uploads and
figures it sees, and the role's slug (an audience rule may name either);
the figures' labels; the names of each record type and status; the
training document types; the page size; and the names of an
acknowledgement's states (the Policy Agreement Center); and the words of the
two agreements the application renders itself. A change to any of them must be
exported again; apps/documents/test_upload_center_rules_export.py fails
until it is.

    python manage.py export_upload_center_rules
"""

from __future__ import annotations

import json
from html.parser import HTMLParser
from pathlib import Path

from django.core.management.base import BaseCommand

from apps.schools.management.commands.export_school_directory_rules import (
    _role_user,
)

EXPORT_PATH = Path("platform/backend/internal/uploadcenter/rules.json")

PAGE_PERMISSION = "uploads"
PATH = "/uploads"
NEW_PATH = "/uploads/new"

#: The strip's figures, in order.
METRIC_KEYS = (
    "uploads_awaiting_review",
    "uploads_documents_published",
    "policy_acknowledgements_overdue",
)


def _landing(user, role: str) -> str:
    """landing_url for the role; a partner's team member is Go's to tell."""
    from apps.core.landing import (
        COUNTRY_OVERSIGHT_PAGE,
        COUNTRY_OVERSIGHT_ROLES,
        COUNTRY_OVERSIGHT_URL,
        HOME_URL,
    )
    from apps.core.permissions import RolePermissionService

    if role in COUNTRY_OVERSIGHT_ROLES and RolePermissionService.can_view_page(
        user, COUNTRY_OVERSIGHT_PAGE
    ):
        return COUNTRY_OVERSIGHT_URL
    return HOME_URL


class _Words(HTMLParser):
    """The safeguarding policy's words in order: each heading, paragraph and
    list item with its tag."""

    def __init__(self):
        super().__init__()
        self.lines: list[list[str]] = []
        self._tag = ""
        self._words: list[str] = []

    def handle_starttag(self, tag, attrs):
        if tag in ("h2", "h3", "p", "li"):
            self._tag, self._words = tag, []

    def handle_data(self, data):
        if self._tag:
            self._words.append(data)

    def handle_endtag(self, tag):
        if tag == self._tag:
            text = " ".join("".join(self._words).split())
            if text:
                self.lines.append([tag, text])
            self._tag = ""


def canonical() -> dict:
    """The two agreements the application renders itself."""
    from django.template.loader import render_to_string

    from apps.documents.canonical_documents import (
        APOSTLES_CREED,
        CREED_SLUG,
        SAFEGUARDING_SLUG,
    )

    words = _Words()
    words.feed(render_to_string("pages/documents/_safeguarding_policy_source.html"))
    return {
        "safeguarding_slug": SAFEGUARDING_SLUG,
        "creed_slug": CREED_SLUG,
        "safeguarding": words.lines,
        "scripture": [[v["text"], v["reference"]] for v in APOSTLES_CREED["scripture"]],
        "creed": APOSTLES_CREED["creed"],
    }


def roles() -> dict:
    from apps.core.navigation import get_user_role_slug
    from apps.core.permissions import RolePermissionService, can_open_url
    from apps.core.rbac import EdifyRole, Permission, permissions_for_role
    from apps.documents.services import has_permission
    from apps.documents.upload_center import UploadCenterService

    out = {}
    for role in EdifyRole:
        user = _role_user(role.value)
        held = set(permissions_for_role(role.value))
        out[role.value] = {
            # require_page_permission("uploads"), the feed's can_open_url and
            # the service's uploads.view (without it the page redirects).
            "page": RolePermissionService.can_view_page(user, PAGE_PERMISSION)
            and bool(can_open_url(user, PATH))
            and has_permission(user, "uploads.view"),
            "actions": UploadCenterService.launch_actions(user),
            "admin_menu": role.value == "Admin",
            "school_upload": Permission.SCHOOL_UPLOAD.value in held,
            "ssa_upload": Permission.SSA_UPLOAD.value in held,
            "documents_create": has_permission(user, "documents.create"),
            "training_create": has_permission(user, "training_resources.create"),
            "manage_acknowledgements": has_permission(
                user, "policies.manage_acknowledgements"
            ),
            # The Document Library's lifecycle (DocumentService).
            "documents_review": has_permission(user, "documents.review"),
            "documents_publish": has_permission(user, "documents.publish"),
            "documents_archive": has_permission(user, "documents.archive"),
            "training_publish": has_permission(user, "training_resources.publish"),
            # The page and permission manage_document_view asks for.
            "manage_page": RolePermissionService.can_view_page(user, PAGE_PERMISSION),
            # Where the last required response leads (apps.core.landing).
            "landing": _landing(user, role.value),
            "slug": get_user_role_slug(user),
            # New Policy or Manual (new_document_view): the page's door and
            # the feed's for /uploads/new.
            "new_page": RolePermissionService.can_view_page(user, PAGE_PERMISSION)
            and bool(can_open_url(user, NEW_PATH)),
        }
    return out


def rules() -> dict:
    from apps.core.metrics import MetricValue, render_metric
    from apps.documents.help_sync import HELP_CATEGORY_NAME, OPEN_LABELS
    from apps.documents.models import (
        AcknowledgementState,
        DocumentStatus,
        DocumentType,
        PreviewStatus,
        TRAINING_TYPES,
    )
    from apps.core.rbac import EdifyRole
    from apps.documents.upload_center import UploadCenterService
    from apps.frontend.templatetags.frontend_filters import status_label
    from apps.schools.models import SchoolImportBatch, SSAImportBatch

    record_types = [str(v) for v, _ in DocumentType.choices] + [
        "school_import",
        "ssa_import",
    ]
    return {
        "roles": roles(),
        "metric_labels": [
            render_metric(key, MetricValue.measured(0)).label for key in METRIC_KEYS
        ],
        "type_labels": {t: status_label(t) for t in record_types},
        "document_statuses": dict(DocumentStatus.choices),
        "preview_statuses": dict(PreviewStatus.choices),
        "school_import_statuses": dict(SchoolImportBatch.STATUSES),
        "ssa_import_statuses": dict(SSAImportBatch.STATUSES),
        "training_types": sorted(str(t) for t in TRAINING_TYPES),
        # New Policy or Manual and New Training Resource: the document types
        # each offers in order, and the roles either may be addressed to.
        "new_document_types": [
            [value, str(label)]
            for value, label in DocumentType.choices
            if not value.startswith("training_")
        ],
        "new_training_types": [
            [value, str(label)]
            for value, label in DocumentType.choices
            if value.startswith("training_")
        ],
        "role_choices": [r.value for r in EdifyRole],
        "page_size": UploadCenterService.PAGE_SIZE,
        "canonical": canonical(),
        "help_open_labels": OPEN_LABELS,
        "help_category": HELP_CATEGORY_NAME,
        "acknowledgement_states": {k: str(v) for k, v in AcknowledgementState.choices},
    }


def rendered() -> str:
    return json.dumps(rules(), indent=2, sort_keys=True, ensure_ascii=False) + "\n"


class Command(BaseCommand):
    help = "Write the Upload Center's rules for the Go gateway."

    def handle(self, *args, **options):
        EXPORT_PATH.parent.mkdir(parents=True, exist_ok=True)
        EXPORT_PATH.write_text(rendered(), encoding="utf-8")
        self.stdout.write(f"Wrote {EXPORT_PATH}")
