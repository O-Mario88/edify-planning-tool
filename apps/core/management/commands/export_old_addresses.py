"""Where this application sends an address it no longer draws a page at,
for every role, for the Go gateway's own table (internal/oldaddress).

    python manage.py export_old_addresses

writes platform/backend/internal/oldaddress/testdata/redirects.json: per
address and role, the address it opens; "page" when it is still a page for
them; "refused" when its page is not theirs; "forbidden" when the view itself
refuses them (the gateway sends those on to the page the form belongs to);
"missing" when it asks for a record that is not there.
The gateway's test follows its table over the same answers.
"""

from __future__ import annotations

import json
from pathlib import Path
from urllib.parse import urlsplit

from django.conf import settings
from django.core.management.base import BaseCommand
from django.db import transaction

EXPORT_PATH = "platform/backend/internal/oldaddress/testdata/redirects.json"

#: The reader every answer is for; a Programme Lead's profile is named by it.
READER = "reader"
#: The running financial year, which one address carries on.
YEAR = "{fy}"

ADDRESSES = (
    # Analytics, retired (analytics_retired.py).
    "/analytics",
    "/analytics/",
    "/analytics/program-lead",
    "/analytics/country-director",
    "/analytics/visit-effectiveness",
    "/analytics/school-closures",
    "/analytics/people",
    "/analytics/verification-quality",
    "/ssa",
    "/impact",
    "/decisions",
    "/declining-schools",
    "/core-school-health",
    # Pages that moved.
    "/accounts/reimbursements",
    "/accounts/reimbursements/",
    "/budgets/monthly",
    "/budgets/monthly?fy=2026",
    "/budgets/monthly?fy=2026&period=quarter",
    "/cluster-management/",
    "/cluster-management/?fy=2026&pl=x1",
    "/cluster-management/ssa",
    "/cluster-management/impact?fy=2026",
    "/cluster-oversight/export",
    "/cluster-oversight/export-drawer",
    "/dashboard/whos-online",
    "/lander",
    "/evidence/returned",
    "/fund-requests",
    "/ia/attribution/",
    "/ia/attribution/?fy=2026&other=1",
    "/leave-requests",
    "/notifications/settings",
    "/partner/my-plan",
    "/partner/today",
    "/priority-dashboard",
    "/priority-dashboard?fy=2026",
    "/projects/filter",
    "/today",
    "/trainings",
    # A form's own address, opened by itself.
    "/clusters/create",
    "/clusters/schedule-activity",
    "/cost-settings/add",
    "/cost-settings/carry-forward",
    "/cost-settings/initialize-default",
    "/fund-requests/generate-request",
    "/fund-requests/receipt-confirm",
    "/ia/samples/draw",
    "/my-targets/mscs",
    "/partners/create",
    "/priorities/guidance/new",
    "/schools/add-school",
    "/schools/bulk-assign-cluster",
    "/schools/bulk-assign-project",
    "/schools/bulk-match-staff",
    "/schools/bulk-transfer-owner",
    "/team/coaching/new",
    "/team/coaching/new?cceo=c1&kind=one_to_one&other=1",
    # A record's.
    "/team/coaching/r1",
    "/team/coaching/r1/share",
    "/team/coaching/r1/follow-up",
    "/my-coaching/r1",
    "/ia/verification/r1/verify",
    "/ia/verification/r1/return",
    "/ia/duplicates/r1/action",
    "/my-plan/r1/request-amendment",
    "/accounts/transport-payments/r1/pay",
    "/accounts/partner-invoices/r1/pay",
    "/accounts/partner-payments/r1/pay",
    "/accounts/budget-amendments/r1/action",
    "/accounts/reimbursements/r1/pay",
    "/accounts/activities/r1/disburse",
    "/accounts/activities/r1/netsuite-id",
)


def _request(address: str, role: str):
    from django.contrib.messages.storage.fallback import FallbackStorage
    from django.test import RequestFactory

    from apps.accounts.models import User

    request = RequestFactory().get(address)
    request.user = User(
        id=READER, email=READER, name="Reader", active_role=role, roles=[role]
    )
    request.session = {}
    request._messages = FallbackStorage(request)
    return request


def answer(address: str, role: str) -> str:
    """What a GET of ``address`` gives ``role``."""
    from django.http import Http404
    from django.urls import resolve

    from apps.core.fy import get_operational_fy
    from apps.core.permissions import RolePermissionService, _page_permissions_of

    match = resolve(urlsplit(address).path)
    request = _request(address, role)
    pages = _page_permissions_of(match.func)
    if pages and not any(
        RolePermissionService.can_view_page(request.user, page) for page in pages
    ):
        return "refused"
    # Some of these write on a GET (a rate card's first version): nothing the
    # question does is kept.
    with transaction.atomic():
        try:
            response = match.func(request, *match.args, **match.kwargs)
        except Http404:
            return "missing"
        finally:
            transaction.set_rollback(True)
    if response.status_code in (301, 302):
        target = response["Location"]
        if address == "/cost-settings/initialize-default":
            target = target.replace(get_operational_fy(), YEAR)
        return target
    return "forbidden" if response.status_code == 403 else "page"


def answers() -> dict[str, dict[str, str]]:
    from apps.core.rbac import EdifyRole

    return {
        address: {role.value: answer(address, role.value) for role in EdifyRole}
        for address in ADDRESSES
    }


def rendered() -> str:
    return json.dumps(answers(), indent=1, sort_keys=True) + "\n"


class Command(BaseCommand):
    help = "Write where each old address leads, for the Go gateway's tests."

    def handle(self, *args, **options):
        path = Path(settings.BASE_DIR) / EXPORT_PATH
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(rendered(), encoding="utf-8")
        self.stdout.write(f"wrote {EXPORT_PATH}")
