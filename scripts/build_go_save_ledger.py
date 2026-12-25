"""Build the Go migration's save ledger (docs/migration/190-save-ledger.*).

One row for every save the web application offers: each distinct destination
of a state-changing control in docs/platform-interaction-inventory.json, with
the Django view behind it, its size, the roles that can reach it
(docs/platform-permission-matrix.json) and where Go stands on it.

Go's status is kept by hand in GO_STATUS below and changes only with
evidence: "proved" means the save was compared with Django and replayed with
Django stopped (the doc named beside it); "unproved" means Go has code for
the path that has not been compared; everything else still saves through
Django.

Run from the repository root:  python3 scripts/build_go_save_ledger.py
"""

from __future__ import annotations

import ast
import collections
import json
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
OUT_JSON = ROOT / "docs/migration/190-save-ledger.json"
OUT_MD = ROOT / "docs/migration/190-save-ledger.md"

#: Field staff: the roles that do the daily school work.
FIELD_ROLES = {"CCEO", "PartnerFieldOfficer", "ProjectCoordinator"}
LEADER_ROLES = {
    "Program Lead",
    "CountryDirector",
    "RegionalVicePresident",
    "RegionalProgramLead",
}
MONEY_AREAS = (
    "/fund-requests",
    "/finance",
    "/accounts",
    "/disbursements",
    "/cost-settings",
    "/country-budget",
    "/budget",
    "/fund-approvals",
)
HR_AREAS = (
    "/hr",
    "/performance-conversation",
    "/recruitment",
    "/compliance-register",
    "/health-safety",
    "/offboarding",
    "/pulse-surveys",
    "/recognition",
    "/recovery-plans",
    "/employee-relations",
    "/candidate-pipeline",
    "/team",
    "/compensation-benefits",
)
PARTNER_AREAS = (
    "/partner",
    "/partners",
    "/partner-oversight",
    "/loans",
    "/loan-applications",
)

PROVED = "proved"
UNPROVED = "unproved"
DJANGO = "django"
#: A save the web no longer offers, decided on purpose: its effect happens
#: elsewhere in Go or it never had one, and the reason is in doc 189 or 191.
RETIRED = "retired"
#: A save Go's own service makes by design, ported earlier under the existing
#: rules (sign-in, accounts, acting, the notification centre): the web calls
#: Go for it, never Django. The doc beside it is where it was ported.
GO_OWNED = "go-owned"

#: Go's status for a destination, with its evidence. Only what is proved
#: against Django and with Django stopped is "proved".
GO_STATUS: dict[str, tuple[str, str]] = {
    "/planning/schedule-action": (
        PROVED,
        "Schedule Visit, the training pair, Group Training (docs 27, 33, 38, 189)",
    ),
    "/my-plan/<str:activity_id>/cancel": (PROVED, "cancel (doc 30)"),
    "/my-plan/<str:activity_id>/edit": (PROVED, "edit (doc 31)"),
    "/my-plan/<str:activity_id>/complete": (PROVED, "complete a staff visit (doc 182)"),
    "/activity-selection/reschedule": (PROVED, "group reschedule (doc 36)"),
    "/activity-selection/cancel": (PROVED, "group cancel (doc 36)"),
    "/core-schools/schedule-visit/action": (PROVED, "Core visit form (doc 189)"),
    "/core-schools/schedule-training/action": (PROVED, "Core training form (doc 189)"),
    "/core-schools/assign-partner/action": (PROVED, "Core partner hand-over (doc 189)"),
    "/today/snooze": (PROVED, "To-Do snooze (doc 50)"),
    "/today/unsnooze": (PROVED, "To-Do unsnooze (doc 63)"),
    "/planning/visit-requests/<str:activity_id>/<str:decision>": (
        PROVED,
        "owner's visit decision (doc 189)",
    ),
    "/activities/<str:activity_id>/start/action": (PROVED, "Start activity (doc 189)"),
    "/activities/<str:activity_id>/submit/action": (
        PROVED,
        "Submit for review, an officer's own staff visit (doc 189)",
    ),
    "/activities/<str:activity_id>/attendance/action": (
        PROVED,
        "Attendance on an officer's own staff work at one school (doc 189)",
    ),
    "/activities/<str:activity_id>/ssa-upload/action": (
        PROVED,
        "SSA scores keyed on an officer's own staff visit (doc 189)",
    ),
    "/schools/<str:school_id>/take": (PROVED, "Take a school nobody holds (doc 189)"),
    "/fund-requests/weekly/<str:request_id>/confirm": (
        PROVED,
        "owner sends their week (doc 189)",
    ),
    "/fund-requests/weekly/<str:request_id>/self-funded": (
        PROVED,
        "owner self-funds their week (doc 189)",
    ),
    "/fund-requests/weekly/<str:request_id>/not-requested": (
        PROVED,
        "owner's No Advance (doc 189)",
    ),
    "/fund-requests/weekly/<str:request_id>/confirm-receipt": (
        PROVED,
        "owner's Fund Received (doc 189)",
    ),
    "/fund-requests/receipt-confirm": (PROVED, "requester's monthly receipt (doc 189)"),
    "/extra-work/<str:assignment_id>/<str:action>": (
        PROVED,
        "Extra Assigned Work's start, submit, return, verify, cancel (doc 189)",
    ),
    "/extra-work/assign": (
        UNPROVED,
        "Go saves it; Django's own save always fails, so there is nothing to compare (doc 189)",
    ),
    "/schools/<str:school_id>/assign-to-project": (PROVED, "Add to Project (doc 189)"),
    "/clusters/<str:cluster_id>/facilitator": (
        PROVED,
        "a cluster's Partner to Facilitate (doc 189)",
    ),
    "/clusters/<str:cluster_id>/bulk-assign-drawer": (
        PROVED,
        "a cluster's Add Schools, through the one membership service (doc 189)",
    ),
    "/schools/<str:school_id>/add-to-cluster": (
        PROVED,
        "a school's Add to Cluster, a new cluster from the school included (doc 189)",
    ),
    "/my-targets/mscs": (
        PROVED,
        "My Targets' Submit MSCS (doc 189)",
    ),
    "/activities/<str:activity_id>/facilitator": (
        PROVED,
        "an activity's Facilitated by: the drawer, refusals and a change re-priced on its day (doc 189)",
    ),
    "/schools/bulk-assign-cluster": (
        PROVED,
        "the School Directory's bulk Assign cluster, through the membership service (doc 189)",
    ),
    "/schools/bulk-assign-project": (
        PROVED,
        "bulk Add to Project: the School Directory dialog and the Core Schools and roster drawer (doc 189)",
    ),
    "/clusters/create": (
        PROVED,
        "Create cluster, its staff refill and a school from its profile (doc 189)",
    ),
    "/planning/bulk-action": (
        UNPROVED,
        "its partner hand-over is proved from the tick bar (doc 189); export and the old schedule refusal are Django's",
    ),
    "/planning/bulk-schedule": (
        PROVED,
        "a list's tick-bar Schedule, visits (doc 189)",
    ),
    "/planning/assign-partner-action": (
        PROVED,
        "Planning drawer's Assign to Partner, outside a Core package (doc 189)",
    ),
    "/logout": (GO_OWNED, "SignOut (doc 08)"),
    "/change-password": (GO_OWNED, "SetNewPassword (docs 08, 09)"),
    "/auth/switch-role": (GO_OWNED, "SwitchRole (doc 09)"),
    "/acting-leadership/appoint": (GO_OWNED, "Appoint (doc 11)"),
    "/acting-leadership/<str:assignment_id>/cancel": (
        GO_OWNED,
        "CancelAppointment (doc 11)",
    ),
    "/acting-leadership/<str:assignment_id>/reschedule": (
        GO_OWNED,
        "ChangeMonth (doc 11)",
    ),
    "/notifications/<str:notif_id>/read": (GO_OWNED, "notification centre (doc 189)"),
    "/notifications/mark-all-read": (GO_OWNED, "notification centre (doc 189)"),
    "/notifications/settings": (GO_OWNED, "notification preferences (doc 189)"),
    "/fund-requests/generate-request": (
        RETIRED,
        "the week is refiled with every priced day (doc 189)",
    ),
    "/my-plan/<str:activity_id>/confirm-reimbursement-receipt": (
        PROVED,
        "officer's reimbursement receipt (doc 189)",
    ),
    "/my-plan/<str:activity_id>/accountability": (
        PROVED,
        "officer's accountability with a receipt (doc 189)",
    ),
    "/activities/<str:activity_id>/salesforce-id/action": (
        PROVED,
        "Salesforce ID hand-in (doc 189)",
    ),
    # Go has code naming these paths, never compared with Django.
    "/admin-panel/staff-setup-queue": (UNPROVED, "Go names the path"),
    "/support": (
        PROVED,
        "Report a Problem, through Go's support API (doc 189)",
    ),
    "/cluster-oversight/scoring": (UNPROVED, "Go names the path"),
    "/debriefs/submit": (PROVED, "Daily Debrief submit, inline page form (doc 189)"),
    "/messages/new/": (UNPROVED, "Go names the path"),
    "/notifications": (
        PROVED,
        "the centre's Mark All Read, Archive and Archive All Read (doc 189)",
    ),
    "/planning/fiscal-years": (UNPROVED, "Go names the path"),
    "/quality-checks": (UNPROVED, "Go names the path"),
    "/schools/upload": (UNPROVED, "Go names the path"),
    "/ssa/manual/": (UNPROVED, "Go names the path"),
    "/ssa/verification/": (UNPROVED, "Go names the path"),
    "/partner-oversight/withdraw/bulk": (UNPROVED, "Go names the path"),
    "/my-professional-development/request": (
        UNPROVED,
        "form opens in Go; save not compared",
    ),
    "/projects/capacity/set": (UNPROVED, "form opens in Go; save not compared"),
    "/projects/capacity/withdraw": (UNPROVED, "form opens in Go; save not compared"),
    "/projects/planning/bulk-partner": (UNPROVED, "Go names the path"),
    "/training-ceilings/set": (UNPROVED, "Go names the path"),
    "/training-ceilings/country/set": (UNPROVED, "Go names the path"),
    "/settings/activity-catalogue/new": (UNPROVED, "Go names the path"),
    "/cost-settings/add": (UNPROVED, "form opens in Go; save not compared"),
}

#: Saves Go makes with Django absent since doc 191: pressed end to end on a
#: Go-only gateway, some compared with Django table by table (doc 191 says
#: which), not replayed one by one, so not "proved".
GO_MADE = (
    "/accounts/partner-invoices/<str:invoice_id>/pay",
    "/actions/<str:action_id>/<str:transition>",
    "/activities/<str:activity_id>/closure/close",
    "/activities/<str:activity_id>/evidence/action",
    "/activities/<str:activity_id>/partner-ssa-complete/action",
    "/activities/<str:activity_id>/reopen",
    "/admin-ops/incidents/<str:incident_id>/acknowledge",
    "/admin-ops/incidents/<str:incident_id>/resolve",
    "/admin-ops/tickets/<str:ticket_id>/resolve",
    "/admin-ops/tickets/<str:ticket_id>/triage",
    "/admin-ops/work-items/<str:item_id>/complete",
    "/admin-ops/work-items/<str:item_id>/schedule",
    "/admin-ops/work-items/<str:item_id>/start",
    "/api/documents/acknowledge/<str:acknowledgement_id>",
    "/api/documents/attest/<str:acknowledgement_id>",
    "/clusters/<str:cluster_id>/bulk-schedule-drawer",
    "/clusters/<str:cluster_id>/catchment-drawer",
    "/clusters/<str:cluster_id>/catchment/<str:catchment_id>/end",
    "/clusters/<str:cluster_id>/delete",
    "/clusters/<str:cluster_id>/schools/<str:school_id>/remove",
    "/clusters/schedule-activity",
    "/core-schools/oversight/send",
    "/core-schools/recommendations/<str:rec_id>/<str:action>",
    "/cost-settings/carry-forward",
    "/cost-settings/initialize-default",
    "/cost-settings/row/<str:key>",
    "/country-budget/action",
    "/country-planning-oversight/execution/follow-up",
    "/country-planning-oversight/execution/snapshots/<str:snapshot_id>",
    "/country-planning-oversight/follow-up",
    "/country-planning-oversight/follow-up/<str:followup_id>/<str:action>",
    "/country-planning-oversight/send",
    "/cpd-learning/action",
    "/cpd-learning/adjust-allocation",
    "/dashboard/notify-past-due/<str:activity_id>/",
    "/dashboard/pl-send-urgent-action",
    "/dashboard/pl-week-send/<str:activity_id>/",
    "/data-quality/issue/<str:issue_id>/action",
    "/data-repair/<str:key>/apply",
    "/debriefs/action",
    "/disbursements/action",
    "/documents/<slug:slug>/<str:action>",
    "/documents/<slug:slug>/versions/new",
    "/exports/prepare",
    "/finance/actions/disburse_advance",
    "/fund-approvals/action",
    "/fund-approvals/invoices/<str:invoice_id>/action",
    "/fund-requests/advances/<str:advance_id>/pl-approve",
    "/fund-requests/advances/<str:advance_id>/pl-return",
    "/fund-requests/weekly/<str:request_id>/approve",
    "/fund-requests/weekly/<str:request_id>/return",
    "/help/articles/<slug:slug>/feedback",
    "/hr/performance-cycle/action",
    "/ia/duplicates/<str:duplicate_id>/action",
    "/ia/impact-report/download",
    "/ia/impact-reports/<str:report_id>/correct",
    "/ia/impact-reports/<str:report_id>/release/leadership",
    "/ia/impact-reports/<str:report_id>/submit",
    "/ia/impact-reports/<str:report_id>/withdraw",
    "/ia/partner-evidence/<str:activity_id>/complete-action",
    "/ia/partner-evidence/<str:activity_id>/return-action",
    "/ia/samples/<str:sample_id>/field-check",
    "/ia/samples/<str:sample_id>/outcome",
    "/ia/samples/<str:sample_id>/resolve",
    "/ia/samples/draw",
    "/ia/school-evidence/learning/upload",
    "/ia/verification/<str:activity_id>/return",
    "/ia/verification/<str:activity_id>/verify",
    "/impact-briefs/<str:release_id>/shared",
    "/loan-applications/<str:application_id>/follow-up",
    "/loans/<str:loan_id>/ia-validation",
    "/loans/<str:loan_id>/salesforce-confirmation",
    "/messages/thread/<str:thread_id>/archive",
    "/messages/thread/<str:thread_id>/reply",
    "/messages/thread/<str:thread_id>/star",
    "/my-plan/<str:activity_id>/invite-school",
    "/my-professional-development/fund/<str:fund_request_id>/action",
    "/my-professional-development/request/<str:request_id>/action",
    "/my-professional-development/request/<str:request_id>/certificate",
    "/partner-oversight/return/submit",
    "/partner-oversight/send",
    "/partner-oversight/verify/submit",
    "/partner-oversight/withdraw/review",
    "/partner/activities/<str:activity_id>/delivered-by",
    "/partner/activities/<str:activity_id>/start-action",
    "/partner/activities/<str:activity_id>/submit-action",
    "/partner/assignments/<str:assignment_id>/return-action",
    "/partner/assignments/<str:assignment_id>/schedule-action",
    "/partner/invoices",
    "/partners/<str:partner_id>/edit-drawer",
    "/partners/<str:partner_id>/members",
    "/partners/<str:partner_id>/members/<str:member_id>/login",
    "/partners/<str:partner_id>/members/<str:member_id>/schools",
    "/partners/<str:partner_id>/status",
    "/partners/<str:partner_id>/user-setup",
    "/performance-conversation/<str:review_id>/agree-priorities",
    "/performance-conversation/<str:review_id>/sign-off",
    "/performance-conversation/priority/<str:priority_id>/save",
    "/performance-conversation/value/<str:commitment_id>/save",
    "/planning-follow-ups/<str:followup_id>/<str:action>",
    "/planning-monitor/send",
    "/planning/undo",
    "/policy-compliance/comments/<str:comment_id>",
    "/priorities/ssa-mapping/<str:item_id>/save",
    "/projects/<str:project_id>/delete",
    "/projects/<str:project_id>/edit",
    "/projects/<str:project_id>/schools/assign",
    "/projects/<str:project_id>/schools/bulk-assign-drawer",
    "/projects/<str:project_id>/schools/bulk-withdraw",
    "/projects/<str:project_id>/staff/assign",
    "/projects/create/action",
    "/projects/planning/bulk-schedule",
    "/rvp/annual/<str:budget_id>/action",
    "/rvp/strategy-note",
    "/schools/<str:school_id>/change-type",
    "/schools/<str:school_id>/close",
    "/schools/<str:school_id>/edit-drawer",
    "/schools/<str:school_id>/reopen",
    "/schools/<str:school_id>/ssa-entry",
    "/schools/<str:school_id>/transfer-owner",
    "/schools/bulk-match-staff",
    "/schools/bulk-transfer-owner",
    "/schools/create-drawer",
    "/settings/activity-catalogue/<str:item_id>/edit",
    "/settings/activity-catalogue/<str:item_id>/lifecycle",
    "/settings/activity-catalogue/reviews/<str:review_id>/resolve",
    "/staff-activity/follow-ups/<str:follow_up_id>/<slug:action>",
    "/staff-activity/people/<str:person_id>/follow-up/send",
    "/strategic-priorities/cycles/<str:cycle_id>/approve",
    "/strategic-priorities/milestones/<str:milestone_id>/allocate",
    "/strategic-priorities/milestones/<str:milestone_id>/approve",
    "/strategic-priorities/milestones/<str:milestone_id>/define",
    "/strategic-priorities/milestones/<str:milestone_id>/edit",
    "/target-distribution/action",
    "/target-distribution/team/action",
    "/team-planning-oversight/send",
    "/team-targets/catchup",
    "/team-targets/catchup/<str:plan_id>/action",
    "/today/act",
    "/today/action",
    "/work-plan/add/action",
    "/work-plan/add/preview",
    "/work-plan/rvp-decision",
    "/work-plan/submit-to-rvp",
)
for _route in GO_MADE:
    GO_STATUS.setdefault(
        _route, (UNPROVED, "saved in Go, pressed with Django off (doc 191)")
    )

#: Saves whose button or view does nothing in Django either (doc 191).
DEAD = (
    "/accounts/activities/<str:activity_id>/netsuite-id",
    "/accounts/monthly-request/action",
    "/analytics/customize-dashboard",
    "/analytics/schedule-report",
    "/dashboard/cd-approve",
    "/dashboard/cd-return",
    "/partner-oversight/allowance-grant",
)
for _route in DEAD:
    GO_STATUS.setdefault(
        _route, (RETIRED, "no control reaches it, or it never saves (doc 191)")
    )


def view_lines(callback: str) -> int | None:
    """The number of lines in the Django view a route calls, or None."""
    module, _, name = callback.rpartition(".")
    path = ROOT / (module.replace(".", "/") + ".py")
    if not path.exists():
        return None
    try:
        tree = ast.parse(path.read_text())
    except SyntaxError:
        return None
    for node in ast.walk(tree):
        if (
            isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef))
            and node.name == name
        ):
            return node.end_lineno - node.lineno + 1
    return None


def size_of(lines: int | None) -> str:
    if lines is None:
        return "unknown"
    if lines <= 40:
        return "small"
    if lines <= 120:
        return "medium"
    return "large"


def area_of(route: str) -> str:
    return "/" + route.strip("/").split("/")[0]


def phase_of(route: str, roles: set[str]) -> str:
    """The plan's step (go-migration-forecast-2026-11-24) the save belongs to."""
    area = area_of(route)
    if area in MONEY_AREAS:
        return "8 finance and money"
    if area in HR_AREAS:
        return "7 HR, compliance and coaching"
    if area in PARTNER_AREAS:
        return "6 partners and loans"
    if roles & FIELD_ROLES:
        return "3 field staff"
    if roles & LEADER_ROLES or "ImpactAssessment" in roles:
        return "5 supervisors and leadership"
    return "9 admin and the rest"


def main() -> None:
    controls = json.loads(
        (ROOT / "docs/platform-interaction-inventory.json").read_text()
    )["controls"]
    routes = {
        r["route"]: r
        for r in json.loads((ROOT / "docs/platform-page-inventory.json").read_text())[
            "routes"
        ]
    }
    matrix = json.loads((ROOT / "docs/platform-permission-matrix.json").read_text())
    roles_of = {g["route"]: set(g.get("roles") or []) for g in matrix["guarded"]}
    everyone = set(matrix["roles"])
    unguarded = {u["route"] for u in matrix["unguarded"]}

    saves = [c for c in controls if c.get("state_changing")]
    by_route: dict[str, list[dict]] = collections.defaultdict(list)
    for control in saves:
        by_route[control.get("destination_route") or ""].append(control)

    rows = []
    for route, found in sorted(by_route.items()):
        if not route:
            continue
        known = routes.get(route) or routes.get(route.rstrip("/")) or {}
        callback = known.get("callback", "")
        lines = view_lines(callback) if callback else None
        roles = (
            roles_of.get(route)
            or roles_of.get(route.rstrip("/"))
            or (everyone if route in unguarded else set())
        )
        status, evidence = GO_STATUS.get(route, (DJANGO, ""))
        names = sorted(
            {c.get("accessible_name", "") for c in found if c.get("accessible_name")}
        )[:3]
        rows.append(
            {
                "route": route,
                "controls": len(found),
                "labels": names,
                "view": callback,
                "view_lines": lines,
                "size": size_of(lines),
                "roles": sorted(roles),
                "field_staff": bool(roles & FIELD_ROLES),
                "phase": phase_of(route, roles),
                "go": status,
                "evidence": evidence,
                "templates": sorted({c.get("template", "") for c in found})[:3],
            }
        )

    blank = collections.Counter(c.get("template", "") for c in by_route.get("", []))
    summary = {
        "saves": len(rows),
        "controls": len(saves),
        "controls_without_a_destination": sum(blank.values()),
        "go": dict(collections.Counter(r["go"] for r in rows)),
        "size": dict(collections.Counter(r["size"] for r in rows)),
        "phase": dict(sorted(collections.Counter(r["phase"] for r in rows).items())),
        "field_staff_left": sum(
            1
            for r in rows
            if r["field_staff"] and r["go"] not in (PROVED, RETIRED, GO_OWNED)
        ),
    }
    OUT_JSON.write_text(
        json.dumps(
            {
                "summary": summary,
                "saves": rows,
                "templates_with_unresolved_destinations": dict(blank.most_common()),
            },
            indent=1,
        )
        + "\n"
    )
    write_markdown(summary, rows, blank)
    print(json.dumps(summary, indent=1))


def write_markdown(summary: dict, rows: list[dict], blank: collections.Counter) -> None:
    lines = [
        "# 190 · Save ledger",
        "",
        "Every save the web application offers, by the Django route it posts to, and where Go stands on it.",
        "Built by `scripts/build_go_save_ledger.py` from the checked-in inventories; Go's status is kept by",
        "hand in that script and changes only with evidence. *Proved* means compared with Django and replayed",
        "with Django stopped.",
        "",
        f"- Saves: {summary['saves']} destinations from {summary['controls']} save controls.",
        f"- Go: {summary['go'].get(PROVED, 0)} proved, {summary['go'].get(UNPROVED, 0)} with unproved Go code, "
        f"{summary['go'].get(DJANGO, 0)} still Django's, {summary['go'].get(RETIRED, 0)} retired on purpose, "
        f"{summary['go'].get(GO_OWNED, 0)} made by Go's own services.",
        f"- Field staff can reach {summary['field_staff_left']} saves that are not yet proved in Go.",
        f"- {summary['controls_without_a_destination']} controls post to a destination the inventory cannot read "
        "(set by a variable or script); they are listed by template at the end and must be classified by hand.",
        "",
        "| Step | Saves |",
        "|---|---|",
        *[f"| {phase} | {count} |" for phase, count in summary["phase"].items()],
        "",
    ]
    for phase in sorted({r["phase"] for r in rows}):
        lines += [
            f"## Step {phase}",
            "",
            "| Route | Go | Size | Roles | Labels |",
            "|---|---|---|---|---|",
        ]
        for r in sorted(
            (r for r in rows if r["phase"] == phase),
            key=lambda r: (r["go"] != PROVED, r["route"]),
        ):
            roles = (
                ", ".join(r["roles"])
                if len(r["roles"]) < 6
                else f"{len(r['roles'])} roles"
            )
            lines.append(
                f"| `{r['route']}` | {r['go']} | {r['size']} | {roles} | {'; '.join(r['labels'])} |"
            )
        lines.append("")
    lines += [
        "## Controls whose destination the inventory cannot read",
        "",
        "| Template | Controls |",
        "|---|---|",
    ]
    lines += [f"| `{template}` | {count} |" for template, count in blank.most_common()]
    OUT_MD.write_text("\n".join(lines) + "\n")


if __name__ == "__main__":
    main()
