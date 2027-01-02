"""System-generated To-Do operating queue — derived live from workflow state.

A To-Do is NOT stored. It is computed at read time from the current state of
activities, fund requests, SSA, schools, leave, etc. This means:

  • System-generated — no user creates them; they appear from workflow events.
  • Auto-closing — when the underlying action completes, the state changes and
    the derived To-Do simply disappears. No sync, no manual "tick complete".
  • Role-scoped — each principal only sees the actions that are theirs.

Final rule (per spec): Notifications say something happened; Messages discuss it;
My Plan shows scheduled execution; To-Do shows the exact action required now.

The activity-based derivations reuse `my_plan.services.compute_next_action` — the
single source of truth for "what's the next action on this activity".
"""

from __future__ import annotations

import hashlib
import logging
from datetime import date

from django.conf import settings
from django.db import models
from django.db.models import Q
from django.utils import timezone

from apps.core.cache_utils import stampede_safe_get_or_compute
from apps.core.fy import get_operational_fy
from apps.core.rbac import EdifyRole
from apps.core.scoping import resolve_user_scope
from apps.schools.lifecycle_service import active_schools

logger = logging.getLogger(__name__)

# Actions from compute_next_action that require the owner to act now.
ACTIONABLE = {
    "fix",
    "start",
    "complete",
    "evidence",
    "sf_id",
    "submit",
    "ssa",
    # Disbursed → the responsible user submits accountability (spend, receipts,
    # NetSuite Code). The Accountant then reviews it (_accountant_todos).
    "accountability",
    # Money owed back to the employee.
    "reimbursement_receipt",
    # §10 direct IA handoff: staff no longer accept partner evidence — the
    # partner's own next step is submitting it to IA.
    "submit_evidence",
    # A booked partner activity ahead of its date. Real, dated, budgeted work
    # the agency has to get ready for — not a status to watch.
    "prepare",
}
WAITING = {"view_status"}  # done my part — blocked on IA/accounts/finance

# action -> (category, short button label)
ACTION_META = {
    "fix": ("Execution", "Fix"),
    "start": ("Execution", "Start"),
    "complete": ("Execution", "Complete"),
    "evidence": ("Evidence", "Upload"),
    "sf_id": ("Evidence", "Enter ID"),
    "submit": ("Execution", "Submit"),
    "ssa": ("SSA", "Upload SSA"),
    "accountability": ("Finance", "Submit Accountability"),
    "reimbursement_receipt": ("Finance", "Confirm Receipt"),
    "submit_evidence": ("Evidence", "Submit to IA"),
    "prepare": ("Execution", "Prepare"),
    "view_status": ("Execution", "View"),
}
PRIORITY_ORDER = {"critical": 0, "high": 1, "medium": 2, "low": 3}
PRIORITY_LABEL = {
    "critical": "Critical",
    "high": "High",
    "medium": "Medium",
    "low": "Low",
}

#: Activities that leave the queue whatever their next action (_activity_todos).
ACTIVITY_TODO_SETTLED_STATUSES = ("closed", "cancelled", "rejected", "not_planned")
#: A weekly fund request waiting on its owner's confirmation, and the returns
#: the owner must fix (_fund_request_todos).
WEEKLY_CONFIRM_STATUS = "pending_responsible_confirmation"
WEEKLY_RETURNED_STATUSES = (
    "returned_by_pl",
    "returned_by_cd",
    "returned_by_rvp",
    "returned_by_accountant",
)
#: The rows of the Accountant's desk, by the status that puts each there
#: (_accountant_todos, _accountant_settlement_todos).
ACCOUNTANT_QUEUE_STATUSES = {
    "monthly_request": "sent_to_accountant",
    "partner_clearance": "ia_verified",
    "weekly_request": "confirmed_for_advance",
    "accountability": "accountability_pending",
    "reimbursement": "reimbursement_submitted",
    "partner_payable": "ia_confirmed",
    "disbursed": "disbursed",
}
#: The General Budget's desks (_country_budget_todos): the country whose
#: budget they hold, who sits at each desk, and the statuses each acts on.
COUNTRY_BUDGET_COUNTRY = "Uganda"
COUNTRY_BUDGET_CD_ROLES = ("CountryDirector", "Admin")
COUNTRY_BUDGET_RVP_ROLES = ("RegionalVicePresident", "Admin")
COUNTRY_BUDGET_ACCOUNTANT_ROLES = ("Accountant", "Admin")
COUNTRY_BUDGET_REVIEW_STATUSES = ("draft_generated", "cd_review", "admin_plan_added")
COUNTRY_BUDGET_RETURNED_STATUS = "returned_by_rvp"
COUNTRY_BUDGET_SUBMITTED_STATUS = "submitted_to_rvp"
COUNTRY_BUDGET_APPROVED_STATUS = "approved_by_rvp"
COUNTRY_BUDGET_TEAM_REQUEST_STATUS = "submitted_to_cd"
#: Scheduled work that no longer needs a rate (_cost_catalogue_todos).
COST_CATALOGUE_SETTLED_STATUSES = ("cancelled", "rejected", "deferred", "closed")
#: Who plans a loan's post-disbursement verification visit
#: (_business_transformation_todos).
BT_VERIFICATION_SCHEDULING_ROLES = frozenset(
    {
        EdifyRole.BUSINESS_TRANSFORMATION_OFFICER.value,
        EdifyRole.COUNTRY_DIRECTOR.value,
        EdifyRole.ADMIN.value,
    }
)
#: The weekly status each approving role decides (_fund_request_todos).
WEEKLY_APPROVER_STATUS = {
    "Program Lead": "submitted_to_pl",
    "CountryDirector": "submitted_to_cd",
}
#: Fund accountability and self-funded claims waiting on the approver
#: (_fund_request_todos).
ADVANCE_APPROVER_PENDING_STATUSES = (
    "accountability_pl_pending",
    "reimbursement_pl_pending",
)
#: Monthly fund plans returned to the requester (_fund_request_todos).
MONTHLY_RETURNED_STATUSES = ("returned_by_pl", "returned_by_accountant")
#: Partner work past its date that no longer needs chasing
#: (_partner_delay_todos).
PARTNER_DELAY_SETTLED_STATUSES = (
    "closed",
    "cancelled",
    "rejected",
    "ia_verified",
    "awaiting_ia_verification",
    "submitted_to_pl",
)
#: Repayment states a Business Transformation reader reviews as a risk
#: (_business_transformation_todos).
BT_REPAYMENT_RISK_STATUSES = ("overdue_31_90", "overdue_90_plus")
#: Operating schools, the ones a district's financing gap counts
#: (_business_transformation_todos); a closed school is not eligible.
BT_ELIGIBLE_SCHOOL_STATUSES = ("active", "reopened")


def _owner_ids(principal, scope):
    """Both identifier spaces — activities stamp responsible_staff_id as either
    the StaffProfile CUID or the User CUID depending on how they were created."""
    ids = {
        *(scope.staff_ids or []),
        getattr(principal, "staff_profile_id", None),
        getattr(principal, "user_id", None),
    }
    return [i for i in ids if i]


def _due(planned_date, today):
    """Return (due_label, due_tone, sort_key)."""
    if not planned_date:
        return ("—", "neutral", date.max)
    if planned_date < today:
        return ("Overdue", "danger", planned_date)
    if planned_date == today:
        return ("Today", "warning", planned_date)
    return (planned_date.strftime("%b %-d"), "info", planned_date)


def _act_priority(a, action, today):
    # High: due today, overdue, returned work, evidence/SF-ID/complete/fix.
    if action in ("accountability", "reimbursement_receipt"):
        return "critical"  # money is out — accountability is the top loop to close
    if action == "submit_evidence":
        return "high"  # captured but unsubmitted — IA cannot see it yet
    if action in ("fix", "evidence", "sf_id", "complete"):
        return "high"
    if action == "start":
        return "high" if a.planned_date == today else "medium"
    if action in ("ssa", "submit"):
        return "medium"
    return "low"


def _act_status(a, action, today):
    if a.status in (
        "returned",
        "returned_by_pl",
        "returned_by_ia",
    ):
        return ("returned", "Returned", "danger")
    if action in WAITING:
        return ("blocked", "Waiting on Review", "danger")
    if a.planned_date and a.planned_date < today:
        return ("overdue", "Overdue", "danger")
    if a.planned_date == today:
        return ("due_today", "Due Today", "warning")
    return ("waiting_me", "Waiting on Me", "info")


def _activity_todos(principal, scope, today, fy):
    from apps.activities.models import Activity
    from apps.my_plan.services import compute_next_action

    owner_ids = _owner_ids(principal, scope)
    # A partner organisation owns work through `assigned_partner_id`, never
    # through a staff identifier — so scoping on staff ids alone gave a
    # delivery partner an empty To-Do list. That was survivable while every
    # partner activity began as an assignment the partner had to accept, but
    # a certified agency BOOKED onto a date has no assignment step: the
    # notification was the only thing telling them, and nothing carried the
    # obligation forward. My Plan already scopes this way (my_plan.services).
    partner_ids = list(getattr(scope, "partner_ids", None) or [])
    if not owner_ids and not partner_ids:
        return []
    ownership = Q(pk__in=[])
    if owner_ids:
        ownership |= Q(responsible_staff_id__in=owner_ids) | Q(
            monitored_by_staff_id__in=owner_ids, delivery_type="partner"
        )
    if partner_ids:
        ownership |= Q(assigned_partner_id__in=partner_ids)
    qs = (
        Activity.objects.filter(deleted_at__isnull=True, fy=fy)
        .filter(ownership)
        .exclude(status__in=list(ACTIVITY_TODO_SETTLED_STATUSES))
        .select_related("school", "cluster")
        .prefetch_related("schedule_cost_lines__advance_requests")[:120]
    )
    todos = []
    for a in qs:
        na = compute_next_action(a, today)
        action = na["action"]
        if action not in ACTIONABLE and action not in WAITING:
            continue
        category, btn = ACTION_META.get(action, ("Execution", "View"))
        status_key, status_label, status_tone = _act_status(a, action, today)
        due_label, due_tone, due_sort = _due(a.planned_date, today)
        where = (
            a.school.name if a.school_id else (a.cluster.name if a.cluster_id else "—")
        )
        atype = a.get_activity_type_display()
        todos.append(
            {
                "id": f"act-{a.id}",
                "title": na["text"],
                "description": f"{na['description']} — {where}",
                "category": category,
                "priority": _act_priority(a, action, today),
                "status_key": status_key,
                "status_label": status_label,
                "status_tone": status_tone,
                "due_label": due_label,
                "due_tone": due_tone,
                "linked": f"{where} · {atype}",
                "action_label": btn,
                "action_url": na["url"],
                "actionable": action in ACTIONABLE,
                "source": "Activity workflow",
                "_due_sort": due_sort,
            }
        )
    return todos


def _fund_request_todos(principal, role):
    from apps.fund_requests.models import WeeklyFundRequest

    todos = []
    uid = getattr(principal, "user_id", None)
    returned_statuses = list(WEEKLY_RETURNED_STATUSES)
    own = WeeklyFundRequest.objects.filter(
        responsible_user=uid,
        status__in=[WEEKLY_CONFIRM_STATUS, *returned_statuses],
    ).order_by("-week_start_date")[:10]
    for w in own:
        returned = w.status in returned_statuses
        todos.append(
            {
                "id": f"wfr-{w.id}",
                "title": "Fix Fund Request" if returned else "Confirm Fund Request",
                "description": f"Weekly fund request {w.week_start_date:%b %-d}–{w.week_end_date:%b %-d}"
                + (" was returned" if returned else " needs your confirmation"),
                "category": "Finance",
                "priority": "critical" if returned else "high",
                "status_key": "returned" if returned else "waiting_me",
                "status_label": "Returned" if returned else "Waiting on Me",
                "status_tone": "danger" if returned else "info",
                "due_label": "Today",
                "due_tone": "warning",
                "linked": f"Weekly Fund Request · {w.week_start_date:%b %-d}",
                "action_label": "Open",
                "action_url": f"/fund-requests/weekly/{w.id}",
                "actionable": True,
                "source": "Finance workflow",
                "_due_sort": date.today(),
            }
        )

    approver_status = WEEKLY_APPROVER_STATUS.get(role)
    supervised: list[str] = []
    if approver_status:
        approver_qs = WeeklyFundRequest.objects.filter(status=approver_status)
        if role == "Program Lead":
            # A PL approves only their own supervised CCEOs' requests —
            # never another PL's portfolio.
            from apps.accounts.models import StaffSupervisorAssignment

            supervised = list(
                StaffSupervisorAssignment.objects.filter(
                    supervisor__user_id=uid
                ).values_list("supervisee__user_id", flat=True)
            )
            approver_qs = approver_qs.filter(responsible_user__in=supervised)
        approvals = list(approver_qs.order_by("-week_start_date")[:15])
        owner_names = {}
        if role == "Program Lead" and approvals:
            from apps.accounts.models import User

            owner_names = dict(
                User.objects.filter(
                    id__in={w.responsible_user for w in approvals}
                ).values_list("id", "name")
            )
        for w in approvals:
            # One To-Do per request (Program Lead alignment, 2026-09-13). A
            # lead decides a team week in Fund Approvals, beside the week's
            # lines and the return-with-reason control; the second, per-officer
            # "Review Fund Plan" row that pointed at the same page is gone.
            # The Country Director keeps the request's own page.
            owner = owner_names.get(w.responsible_user)
            todos.append(
                {
                    "id": f"wfr-appr-{w.id}",
                    "title": "Approve Fund Request",
                    # Money a team is waiting on is not medium, and it is not
                    # undated: the week it funds is the deadline.
                    "description": (f"{owner}'s week of " if owner else "Fund request ")
                    + f"{w.week_start_date:%b %-d}–{w.week_end_date:%b %-d} awaits your approval",
                    "category": "Approval",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": f"Week of {w.week_start_date:%-d %b}"
                    if w.week_start_date
                    else "—",
                    "due_tone": "neutral",
                    "linked": f"Weekly Fund Request · {w.week_start_date:%b %-d}",
                    "action_label": "Review",
                    "action_url": (
                        "/fund-approvals"
                        if role == "Program Lead"
                        else f"/fund-requests/weekly/{w.id}"
                    ),
                    "actionable": True,
                    "source": "Finance approval",
                    "_due_sort": w.week_start_date or date.max,
                }
            )

    # Fund accountability awaiting the approver's confirmation that the money
    # is accounted for (advance accountability AND self-funded reimbursement
    # claims both route through the PL before the Accountant).
    if approver_status:
        from apps.fund_requests.models import AdvanceRequest

        acct_qs = AdvanceRequest.objects.filter(
            status__in=ADVANCE_APPROVER_PENDING_STATUSES
        )
        if role == "Program Lead":
            acct_qs = acct_qs.filter(responsible_user_id__in=supervised)
        advances = list(acct_qs.order_by("-accountability_submitted_at")[:15])
        # The weekly request each advance was drawn on, in one read. The row
        # used to link to `w.id` — whichever weekly request the approval loop
        # above happened to finish on, or a NameError when it had none — so
        # the approver landed on another week, or the whole finance source
        # vanished from the queue.
        from apps.fund_requests.models import WeeklyFundRequestLine

        request_of_line = dict(
            WeeklyFundRequestLine.objects.filter(
                activity_budget_line_id__in={
                    a.budget_line_id for a in advances if a.budget_line_id
                }
            ).values_list("activity_budget_line_id", "weekly_fund_request_id")
        )
        for adv in advances:
            claim = adv.status == "reimbursement_pl_pending"
            weekly_id = request_of_line.get(adv.budget_line_id)
            todos.append(
                {
                    "id": f"adv-plakt-{adv.id}",
                    "title": (
                        "Approve Reimbursement Claim"
                        if claim
                        else "Approve Fund Accountability"
                    ),
                    "description": (
                        f"UGX {adv.accounted_amount or 0:,} "
                        + ("self-funded claim" if claim else "accountability")
                        + " awaits your confirmation that the money is "
                        "accounted for."
                    ),
                    "category": "Approval",
                    "priority": "medium",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": "Fund Accountability",
                    "action_label": "Review",
                    "action_url": (
                        f"/fund-requests/weekly/{weekly_id}"
                        if weekly_id
                        else (
                            "/fund-approvals"
                            if role == "Program Lead"
                            else "/fund-requests/weekly"
                        )
                    ),
                    "actionable": True,
                    "source": "Finance approval",
                    "_due_sort": date.max,
                }
            )

    # Monthly fund plans returned by the PL or the Accountant — the requester
    # must correct and re-submit. Auto-closes when the plan is re-approved
    # (status moves off returned_*).
    from apps.fund_requests.models import FundRequest

    for fr in FundRequest.objects.filter(
        submitted_by_user_id=uid,
        period="monthly",
        status__in=list(MONTHLY_RETURNED_STATUSES),
    ).order_by("-reviewed_at")[:8]:
        by = "Accountant" if fr.status == "returned_by_accountant" else "Program Lead"
        todos.append(
            {
                "id": f"frmonth-{fr.id}",
                "title": "Fix Returned Fund Request",
                "description": (
                    fr.review_note or f"Your fund plan was returned by your {by}."
                ),
                "category": "Finance",
                "priority": "critical",
                "status_key": "returned",
                "status_label": "Returned",
                "status_tone": "danger",
                "due_label": "Today",
                "due_tone": "warning",
                "linked": f"Monthly Fund Plan · {fr.period_key}",
                "action_label": "Fix",
                "action_url": "/fund-requests/weekly",
                "actionable": True,
                "source": "Finance workflow",
                "_due_sort": date.today(),
            }
        )

    # Disbursed WEEKLY requests awaiting the owner's receipt confirmation —
    # the step that opens the week's accountability workflow. Auto-closes
    # when weekly_service.confirm_receipt stamps receipt_confirmed_at.
    from apps.fund_requests.models import WeeklyFundRequest

    for wfr in WeeklyFundRequest.objects.filter(
        responsible_user=uid,
        status="disbursed",
        receipt_confirmed_at__isnull=True,
    ).order_by("-disbursed_at")[:5]:
        todos.append(
            {
                "id": f"wfrreceipt-{wfr.id}",
                "title": "Confirm Receipt of Funds",
                "description": (
                    f"Funds for your week of {wfr.week_start_date:%d %b} were "
                    "disbursed"
                    + (f" via {wfr.disburse_method}" if wfr.disburse_method else "")
                    + ". Confirm they arrived to open accountability."
                ),
                "category": "Finance",
                "priority": "high",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": "Today",
                "due_tone": "warning",
                "linked": f"Weekly Fund Request · {wfr.week_start_date:%d %b}",
                "action_label": "Confirm",
                "action_url": f"/fund-requests/weekly/{wfr.id}",
                "actionable": True,
                "source": "Finance workflow",
                "_due_sort": date.today(),
            }
        )

    # Disbursed monthly plans awaiting the requester's receipt confirmation.
    # Auto-closes when receipt_confirmed_at is stamped (confirm on the weekly
    # fund page banner).
    for fr in FundRequest.objects.filter(
        submitted_by_user_id=uid,
        period="monthly",
        status="disbursed",
        receipt_confirmed_at__isnull=True,
    ).order_by("-disbursed_at")[:5]:
        todos.append(
            {
                "id": f"frreceipt-{fr.id}",
                "title": "Confirm Receipt of Funds",
                "description": f"Funds for your {fr.period_key} fund plan were disbursed"
                + (f" via {fr.disburse_method}" if fr.disburse_method else "")
                + ". Check your account and confirm receipt.",
                "category": "Finance",
                "priority": "high",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": "Today",
                "due_tone": "warning",
                "linked": f"Monthly Fund Plan · {fr.period_key}",
                "action_label": "Confirm",
                "action_url": "/fund-requests/weekly",
                "actionable": True,
                "source": "Finance workflow",
                "_due_sort": date.today(),
            }
        )
    return todos


def _school_quality_todos(scope):
    # A Programme Lead's data-quality chores are their own schools'. Falling
    # back to the team's put every officer's missing contact and unclustered
    # school on the lead's desk, as work the officer owns and the lead cannot
    # plan into (owner rule: nobody plans into another's portfolio;
    # 2026-09-13). An empty own portfolio is an empty list, not the team's.
    if getattr(scope, "active_role", None) == "Program Lead":
        ids = scope.own_school_ids
    else:
        ids = scope.own_school_ids or scope.school_ids
    if not ids:
        return []
    qs = active_schools().filter(id__in=ids)
    todos = []

    def _q(title, desc, category, priority, label, url, sid, key):
        return {
            "id": f"sch-{sid}-{key}",
            "title": title,
            "description": desc,
            "category": category,
            "priority": priority,
            "status_key": "waiting_me",
            "status_label": "Waiting on Me",
            "status_tone": "info",
            "due_label": "—",
            "due_tone": "neutral",
            "linked": desc,
            "action_label": label,
            "action_url": url,
            "actionable": True,
            "source": "Data quality",
            "_due_sort": date.max,
        }

    for s in qs.filter(
        Q(primary_contact_name__isnull=True) | Q(primary_contact_name="")
    )[:8]:
        todos.append(
            _q(
                "Fix School Contact",
                s.name,
                "Data Quality",
                "low",
                "Fix",
                "/schools",
                s.id,
                "contact",
            )
        )
    for s in qs.filter(cluster_status="unclustered")[:8]:
        todos.append(
            _q(
                "Add School to Cluster",
                s.name,
                "Planning",
                "medium",
                "Cluster",
                "/clusters",
                s.id,
                "cluster",
            )
        )
    for s in qs.filter(cluster_status="clustered", current_fy_ssa_status="not_done")[
        :8
    ]:
        todos.append(
            _q(
                "Schedule SSA Visit",
                s.name,
                "SSA",
                "medium",
                "Schedule",
                "/planning",
                s.id,
                "ssa",
            )
        )
    return todos


def _school_action_todos(principal):
    """A school issue delegated to me by my PL or IA.

    Derived rather than stored, like every other To-Do here. A TeamAction is
    already a persistent, auto-closing record of the responsibility — writing a
    second row alongside it would need its own sync to disappear when the
    action resolves, which is precisely the drift this module avoids. The
    TeamAction IS the durable record; this is its view in the operating queue.

    Escalated actions still appear: escalation adds an observer, it does not
    move the work off the recipient's desk.
    """
    from apps.planning.action_models import ACTIVE_STATES, TeamAction

    user_id = getattr(principal, "id", None)
    if not user_id:
        return []

    actions = list(
        TeamAction.objects.filter(
            recipient_id=user_id, state__in=ACTIVE_STATES
        ).order_by("due_date", "created_at")[:25]
    )
    if not actions:
        return []

    # Two small lookups scoped to this page's rows. Loading every school name
    # would be 15k rows to label at most 25.
    from apps.accounts.models import User
    from apps.schools.models import School

    school_names = dict(
        School.objects.filter(id__in={a.school_id for a in actions}).values_list(
            "id", "name"
        )
    )
    sender_names = dict(
        User.objects.filter(id__in={a.sender_id for a in actions}).values_list(
            "id", "name"
        )
    )

    today = date.today()
    todos = []
    for a in actions:
        school_name = school_names.get(a.school_id, "School")
        # _due returns (label, tone, sort_key) — the same triple every other
        # derivation here unpacks, so the due column reads and sorts
        # identically whether a row came from an activity or an action.
        due_label, due_tone, due_sort = _due(a.due_date, today)

        if a.due_date and a.due_date < today:
            status_key, status_label, status_tone = "overdue", "Overdue", "danger"
        elif a.due_date == today:
            status_key, status_label, status_tone = "due_today", "Due Today", "warning"
        elif a.state == "blocked":
            status_key, status_label, status_tone = "blocked", "Blocked", "danger"
        else:
            status_key, status_label, status_tone = (
                "waiting_me",
                "Waiting on Me",
                "info",
            )

        todos.append(
            {
                # Keyed by action id so the row is stable across refreshes and
                # cannot collide with the activity-derived To-Dos above.
                "id": f"tact-{a.id}",
                "title": a.requested_action,
                "description": school_name,
                "category": "Urgent Attention",
                "priority": "critical" if a.severity == "critical" else "high",
                "status_key": status_key,
                "status_label": status_label,
                "status_tone": status_tone,
                "due_label": due_label,
                "due_tone": due_tone,
                "linked": school_name,
                "action_label": "Open",
                # The route recorded when the action was sent — straight to the
                # work rather than to a dashboard to search from.
                "action_url": a.workflow_route,
                "actionable": True,
                "source": f"Sent by {sender_names.get(a.sender_id, 'your lead')}",
                "_due_sort": due_sort,
            }
        )
    return todos


def _ia_todos(principal, role):
    """Work waiting on a verifier: one row per submission they may verify.

    IA review (owner, 2026-09-13). Bounded to the verifier's country — the
    rows used to list the twenty newest submissions in the deployment — and
    never the verifier's own field work, which a colleague or the Country
    Director verifies. Each row opens its record: staff work its review
    workspace, partner work its Partner Evidence review, where the Salesforce
    entry is confirmed. Staff work without a Salesforce ID cannot be verified
    (it never reaches the queue), so it is not offered here either. Derived:
    a decision moves the activity out of the status and the row is gone.
    """
    if role not in ("ImpactAssessment", "Admin"):
        return []
    from apps.activities.models import Activity
    from apps.core.scoping import activity_country_q, owner_ids

    try:
        scope = resolve_user_scope(principal)
        waiting = (
            Activity.objects.filter(
                deleted_at__isnull=True,
                status=IA_TODO_WAITING_STATUS,
            )
            .filter(activity_country_q(scope))
            .filter(
                Q(delivery_type="partner")
                | ~(
                    Q(salesforce_activity_id__isnull=True)
                    | Q(salesforce_activity_id="")
                )
            )
        )
        own = [str(i) for i in owner_ids(principal) if i]
        if role == "ImpactAssessment" and own:
            waiting = waiting.exclude(responsible_staff_id__in=own)
        rows = list(
            waiting.select_related("school", "cluster").order_by(
                models.F("submitted_to_ia_at").asc(nulls_last=True), "updated_at"
            )[:20]
        )
    except Exception:  # noqa: BLE001 - one source never breaks the queue
        logger.exception("IA verification To-Dos failed")
        return []

    now = timezone.now()
    todos = []
    for a in rows:
        where = (
            a.school.name if a.school_id else (a.cluster.name if a.cluster_id else "—")
        )
        # §16 partner submissions get their own queue and wording — the IA
        # confirms the Salesforce entry there, not just the evidence.
        is_partner = a.delivery_type == "partner"
        submitted = a.submitted_to_ia_at
        # The 24-hour verification SLA is the due date.
        due = (
            timezone.localtime(submitted + timezone.timedelta(hours=24)).date()
            if submitted
            else None
        )
        late = bool(submitted) and now - submitted > timezone.timedelta(hours=24)
        due_label, due_tone, due_sort = _due(due, timezone.localdate())
        todos.append(
            {
                "id": f"ia-{a.id}",
                "title": (
                    "Review Partner Evidence and Confirm Salesforce"
                    if is_partner
                    else "Verify Activity"
                ),
                "description": f"{a.get_activity_type_display()} at {where} is awaiting verification",
                "category": IA_TODO_CATEGORY,
                "priority": "critical" if late else "high",
                "status_key": "overdue" if late else "waiting_me",
                "status_label": "Past 24h" if late else "Waiting on Me",
                "status_tone": "danger" if late else "info",
                "due_label": due_label,
                "due_tone": due_tone,
                "linked": f"{where} · {a.get_activity_type_display()}",
                "action_label": "Review" if is_partner else "Verify",
                "action_url": (
                    f"/ia/partner-evidence/{a.id}/"
                    if is_partner
                    else f"/ia/verification/{a.id}/"
                ),
                "actionable": True,
                "source": "IA workflow",
                "_due_sort": due_sort,
            }
        )
    return todos


#: The category every Impact Assessment verification and data-quality row
#: carries: the sidebar group those pages sit in (IA review, 2026-09-13).
IA_TODO_CATEGORY = "Data Quality & Verification"
#: The status of work waiting on an Impact Assessment verifier (_ia_todos).
IA_TODO_WAITING_STATUS = "awaiting_ia_verification"


#: The assignments awaiting the partner's Schedule-or-Return decision
#: (_partner_assignment_todos).
PARTNER_INTAKE_STATUSES = ("assigned", "pending_scheduling")


def _partner_assignment_todos(principal, scope, today):
    """§16 the partner's intake obligations: every assignment awaiting the
    Schedule-or-Return decision is a task, closed by making the decision."""
    partner_ids = list(getattr(scope, "partner_ids", None) or [])
    if not partner_ids:
        return []
    from apps.partners.models import PartnerAssignment

    todos = []
    for pa in (
        PartnerAssignment.objects.filter(
            partner_id__in=partner_ids,
            status__in=list(PARTNER_INTAKE_STATUSES),
            scheduled_activity__isnull=True,
        )
        .select_related("school", "cluster")
        .order_by("created_at")[:40]
    ):
        school_scoped = bool(pa.school_id) and not pa.cluster_id
        where = (
            pa.school.name
            if pa.school_id
            else (pa.cluster.name if pa.cluster_id else "Field work")
        )
        age = (today - pa.created_at.date()).days if pa.created_at else 0
        todos.append(
            {
                "id": f"pa-{pa.id}",
                "title": (
                    "Schedule or Return Assigned School"
                    if school_scoped
                    else "Schedule or Return Assigned Activity"
                ),
                "description": f"{where} — assigned {age} day(s) ago and awaiting your decision",
                "category": "Assignments",
                "priority": "high" if age > 5 else "medium",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": "—",
                "due_tone": "neutral",
                "linked": where,
                "action_label": "Decide",
                "action_url": f"/partner/assignments/{pa.id}",
                "actionable": True,
                "source": "Partner intake",
                "_due_sort": date.max,
            }
        )
    return todos


def _partner_invoice_todos(principal, role):
    """§16 the invoice chain's two desks: the PL confirms a submitted period
    invoice against the plan; the Accountant pays a confirmed one. Both tasks
    derive from invoice status and close when it moves."""
    if role not in ("Program Lead", "Accountant", "Admin"):
        return []
    from apps.fund_requests.finance_models import PartnerInvoice

    if role in ("Program Lead",):
        wanted_status, title, action_label, url = (
            "submitted_to_pl",
            "Confirm Partner Invoice Against the Plan",
            "Confirm",
            "/fund-approvals",
        )
    else:
        wanted_status, title, action_label, url = (
            "confirmed_by_pl",
            "Process Partner Payment",
            "Pay",
            "/accounts/partner-payments",
        )
    invoices = PartnerInvoice.objects.filter(status=wanted_status)
    # A Program Lead's desk holds only THEIR team's invoices — the confirm
    # action itself is scoped the same way (_pl_may_act), so an unscoped
    # To-Do here was both leadership spam and an unactionable row
    # (2026-08-19 audit F5).
    if role == "Program Lead":
        # The rule of partner_invoices._supervising_pl_user_ids — an invoice
        # is the lead's when an item's activity belongs (responsible, else
        # monitoring staff on partner delivery) to someone the lead
        # supervises — asked in the query instead of three reads per invoice,
        # and before the cut to twenty, so another team's older invoices can
        # no longer push this lead's off the queue (2026-09-13).
        from apps.accounts.models import StaffSupervisorAssignment

        supervisee_ids: set[str] = set()
        for staff_id, user_id in StaffSupervisorAssignment.objects.filter(
            supervisor__user_id=principal.user_id
        ).values_list("supervisee_id", "supervisee__user_id"):
            supervisee_ids.add(staff_id)
            if user_id:
                supervisee_ids.add(user_id)
        if not supervisee_ids:
            return []
        invoices = invoices.filter(
            Q(items__activity__responsible_staff_id__in=supervisee_ids)
            | Q(
                items__activity__responsible_staff_id__isnull=True,
                items__activity__monitored_by_staff_id__in=supervisee_ids,
            )
        ).distinct()
    invoices = list(invoices.order_by("created_at")[:20])
    from apps.partners.models import Partner

    names = dict(
        Partner.objects.filter(id__in={inv.partner_id for inv in invoices}).values_list(
            "id", "name"
        )
    )
    todos = []
    for inv in invoices:
        partner_name = names.get(inv.partner_id, "Partner")
        period = f"{inv.period_start:%d %b} – {inv.period_end:%d %b %Y}"
        todos.append(
            {
                "id": f"pinv-{inv.id}",
                "title": title,
                "description": (
                    f"{partner_name} · {inv.get_invoice_type_display()} · {period}"
                ),
                "category": "Finance",
                "priority": "high",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": "—",
                "due_tone": "neutral",
                "linked": partner_name,
                "action_label": action_label,
                "action_url": url,
                "actionable": True,
                "source": "Partner invoices",
                "_due_sort": date.max,
            }
        )
    return todos


def _pl_review_todos(principal, role):
    """Completions waiting on THIS reviewer.

    No rule existed for the review queue at all, so a Program Lead was never
    told that a CCEO had submitted work — they had to remember to open
    /pl/review-queue. This is the single most-used handoff in the platform.
    """
    if role not in ("Program Lead", "Admin"):
        return []
    from apps.pl_review.services import queue as review_queue

    todos = []
    for row in review_queue(principal)[:10]:
        where = row.get("schoolName") or row.get("clusterName") or "the field"
        todos.append(
            {
                "id": f"plrev-{row['id']}",
                "title": "Review Completion",
                "description": f"{row.get('activityTypeLabel') or 'Activity'} at {where} "
                "is waiting on your confirmation",
                "category": "Execution",
                "priority": "high",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": "—",
                "due_tone": "neutral",
                "linked": f"{where} · completion",
                "action_label": "Review",
                "action_url": "/pl/review-queue",
                "actionable": True,
                "source": "Activity workflow",
                "_due_sort": date.max,
            }
        )
    return todos


def _visit_request_todos(principal):
    """Visits into this owner's portfolio waiting for their yes.

    The request is addressed to the school's owner by name, so the queue is
    the owner's own — no role gate, the service returns nothing for anyone
    who was not asked.
    """
    from apps.planning.visit_requests import QUEUE_URL, pending_for_owner
    from apps.planning.visit_requests import requester_name

    todos = []
    for a in pending_for_owner(principal)[:10]:
        where = a.school.name if a.school_id and a.school else "your school"
        when = f"{a.planned_date:%-d %b}" if a.planned_date else "a date to confirm"
        todos.append(
            {
                "id": f"visitreq-{a.id}",
                "title": "Decide on Visit Request",
                "description": f"{requester_name(a)} asks to visit {where} on {when}",
                "category": "Execution",
                "priority": "high",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": when,
                "due_tone": "neutral",
                "linked": f"{where} · visit request",
                "action_label": "Decide",
                "action_url": QUEUE_URL,
                "actionable": True,
                "source": "Visit requests",
                "_due_sort": a.planned_date or date.max,
            }
        )
    return todos


def _cost_catalogue_todos(principal, role):
    """Rates the CD owns and nobody else can set.

    Scheduling and fund requests refuse with "ask the Country Director to set
    the missing rate", but the count of blocked work was shown only on the
    Admin-only System Health page. This is the CD's own queue item for it.
    """
    if role not in ("CountryDirector", "Admin"):
        return []
    from apps.activities.models import Activity

    blocked = Activity.objects.filter(
        deleted_at__isnull=True,
        cost_missing=True,
        scheduled_date__isnull=False,
    ).exclude(status__in=COST_CATALOGUE_SETTLED_STATUSES)
    n = blocked.count()
    if not n:
        return []
    return [
        {
            "id": "cost-catalogue-missing-rates",
            "title": "Set Missing Cost Catalogue Rates",
            "description": (
                f"{n} scheduled activit{'y' if n == 1 else 'ies'} cannot be "
                "priced or funded until the missing rate is set."
            ),
            "category": "Finance",
            "priority": "high",
            "status_key": "blocked",
            "status_label": "Blocking Funding",
            "status_tone": "danger",
            "due_label": "Today",
            "due_tone": "warning",
            "linked": "Cost Catalogue",
            "action_label": "Set Rates",
            "action_url": "/cost-settings",
            "actionable": True,
            "source": "Cost catalogue",
            "_due_sort": date.today(),
        }
    ]


def _escalation_todos(principal, role):
    """What the CD's own escalations need from the CD.

    An escalation past its SLA re-notified only the RVP, and a decision
    delegated back to the CD produced a normal notice and nothing to act on.
    """
    if role not in ("CountryDirector", "Admin"):
        return []
    from datetime import timedelta

    from django.utils import timezone

    from apps.flags.escalation_service import _is_overdue
    from apps.flags.models import LeadershipEscalation

    todos = []
    qs = LeadershipEscalation.objects.all()
    if role == "CountryDirector":
        qs = qs.filter(country_id=getattr(principal, "country", None) or "Uganda")
    for esc in qs.exclude(status="resolved").order_by("created_at")[:50]:
        if not _is_overdue(esc):
            continue
        todos.append(
            {
                "id": f"esc-overdue-{esc.id}",
                "title": "Chase Overdue Escalation",
                "description": (
                    f"{esc.subject} has waited {esc.age_days} days for the RVP."
                ),
                "category": "Leadership",
                "priority": "high",
                "status_key": "overdue",
                "status_label": "Overdue",
                "status_tone": "danger",
                "due_label": f"{esc.age_days}d open",
                "due_tone": "warning",
                "linked": f"Escalation · {esc.category}",
                "action_label": "Open",
                "action_url": "/escalations",
                "actionable": True,
                "source": "Escalations",
                "_due_sort": date.today(),
            }
        )
    since = timezone.now() - timedelta(days=14)
    for esc in qs.filter(
        status="resolved", decision="delegated_back", resolved_at__gte=since
    ).order_by("-resolved_at")[:10]:
        todos.append(
            {
                "id": f"esc-delegated-{esc.id}",
                "title": "Act on Delegated Escalation",
                "description": (
                    f"The RVP delegated “{esc.subject}” back to you"
                    + (
                        f": {esc.decision_note}"
                        if getattr(esc, "decision_note", "")
                        else "."
                    )
                ),
                "category": "Leadership",
                "priority": "high",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": "This week",
                "due_tone": "neutral",
                "linked": f"Escalation · {esc.category}",
                "action_label": "Open",
                "action_url": "/escalations",
                "actionable": True,
                "source": "Escalations",
                "_due_sort": date.today(),
            }
        )
    return todos


def _cd_flag_todos(principal, role):
    """Quality flags: the PL answers them, the CD follows up the overdue ones."""
    from apps.flags.models import CdFlag

    uid = str(getattr(principal, "user_id", None) or getattr(principal, "id", ""))
    todos = []
    if role in ("Program Lead", "ImpactAssessment"):
        for flag in CdFlag.objects.filter(
            assigned_to_user_id=uid, status="open"
        ).order_by("created_at")[:10]:
            todos.append(
                {
                    "id": f"cdflag-{flag.id}",
                    "title": "Respond to CD Flag",
                    "description": flag.note[:160]
                    if flag.note
                    else "A flag from the Country Director.",
                    "category": "Leadership",
                    "priority": "critical" if flag.priority == "high" else "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning",
                    "due_label": flag.due_date or "—",
                    "due_tone": "warning" if flag.due_date else "neutral",
                    "linked": flag.scope_name or "Quality flag",
                    "action_label": "Respond",
                    "action_url": "/quality-checks",
                    "actionable": True,
                    "source": "Quality flags",
                    "_due_sort": _parse_iso_date(flag.due_date) or date.max,
                }
            )
    if role in ("CountryDirector", "Admin"):
        for flag in CdFlag.objects.filter(status="open").order_by("created_at")[:50]:
            due = _parse_iso_date(flag.due_date)
            if not due or due >= date.today():
                continue
            todos.append(
                {
                    "id": f"cdflag-overdue-{flag.id}",
                    "title": "Follow Up Overdue Flag",
                    "description": f"{flag.scope_name or 'A flag'} was due {due:%-d %b} and is still open.",
                    "category": "Leadership",
                    "priority": "high",
                    "status_key": "overdue",
                    "status_label": "Overdue",
                    "status_tone": "danger",
                    "due_label": f"{due:%-d %b}",
                    "due_tone": "warning",
                    "linked": flag.scope_name or "Quality flag",
                    "action_label": "Follow up",
                    "action_url": "/quality-checks",
                    "actionable": True,
                    "source": "Quality flags",
                    "_due_sort": due,
                }
            )
    return todos


def _parse_iso_date(value):
    try:
        return date.fromisoformat(str(value)[:10]) if value else None
    except ValueError:
        return None


def _hr_exception_todos(principal, role, today):
    """HR's own inbound queue (§6.1), derived from workflow state.

    Only the "waiting on HR" group becomes a To-Do. The other three HR Today
    groups are things OTHER people must do, or conditions with no single
    owner — putting them in HR's personal queue would turn a governance
    surface into a task list HR can never empty, which is exactly what the
    exception model is meant to replace.
    """
    if role not in ("HumanResources", "Human Resources", "Admin"):
        return []
    from apps.hr.hr_exceptions import WAITING_ON_HR, build_hr_exceptions

    todos = []
    for item in build_hr_exceptions(principal, today):
        if item.group != WAITING_ON_HR:
            continue
        todos.append(
            {
                "id": f"hrx-{item.kind}-{abs(hash(item.url)) % 10**8}",
                "title": item.title,
                "description": item.detail,
                "category": "People",
                "priority": "high"
                if item.severity in ("critical", "high")
                else "medium",
                "status_key": "waiting_me",
                "status_label": "Waiting on HR",
                "status_tone": "warning",
                "due_label": item.due_label or "—",
                "due_tone": "danger" if item.severity == "critical" else "neutral",
                "linked": item.person or item.detail,
                "action_label": "Open",
                "action_url": item.url,
                "actionable": True,
                "source": "HR Today",
                "_due_sort": date.max,
            }
        )
        if len(todos) >= 20:
            break
    return todos


def _returned_assignment_todos(principal, scope, today):
    """Partner work handed back to me, still undecided.

    A returned assignment is work that will not happen until the staff member
    who assigned it does something — revise it, give it to another partner,
    schedule it themselves or cancel it. The notification announces the return
    once; this is what keeps it in a queue afterwards, and it closes itself as
    soon as a staff member records the decision
    (`apps.partners.services.resolve_returned_assignment` stamps
    `resolved_at`). `returned_to_staff` itself is terminal, so reading the
    status alone kept every return in the queue for ever.
    """
    from apps.partners.models import PartnerAssignment

    owner_ids = _owner_ids(principal, scope)
    if not owner_ids:
        return []
    returned = (
        PartnerAssignment.objects.filter(
            status=PartnerAssignment.STATUS_RETURNED_TO_STAFF,
            assigning_staff_id__in=owner_ids,
            resolved_at__isnull=True,
        )
        .select_related("school", "cluster", "partner")
        .order_by("-returned_at")[:10]
    )
    todos = []
    for a in returned:
        where = (
            a.school.name
            if a.school_id
            else (a.cluster.name if a.cluster_id else "an assignment")
        )
        label = a.get_return_reason_category_display() or "no category"
        days = (today - a.returned_at.date()).days if a.returned_at else 0
        todos.append(
            {
                "id": f"pret-{a.id}",
                "title": "Resolve Returned Partner Assignment",
                "description": (
                    f"{a.partner.name} returned {where} — {label}. "
                    f"{(a.return_reason or '')[:120]}"
                ),
                "category": "Partner",
                "priority": "high",
                "status_key": "returned",
                "status_label": "Returned to you",
                "status_tone": "warning",
                "due_label": (
                    f"Waiting {days} day{'s' if days != 1 else ''}"
                    if days
                    else "Returned today"
                ),
                "due_tone": "warning" if days < 3 else "danger",
                "linked": f"{where} · {a.partner.name}",
                "action_label": "Review",
                "action_url": (
                    f"/partner-oversight/?partner={a.partner_id}&status=returned"
                ),
                "actionable": True,
                "source": "Partner workflow",
                "_due_sort": a.returned_at.date() if a.returned_at else date.max,
            }
        )
    return todos


def _project_ssa_todos(principal, role, today):
    """Special Project measurement work, derived live.

    Three conditions, each of which stops matching the moment it is resolved:
    a school enrolled with no baseline assessment to measure it against, a
    follow-up whose window has opened and which nobody has collected, and —
    for Impact Assessment — a catalogue item delivering school work that
    nobody has said which intervention it is meant to move.

    None of these is a stored task. A confirmed SSA lands and the row simply
    stops appearing.
    """
    from apps.projects.models import ProjectSchoolAssignment
    from apps.projects.ssa_impact import Impact

    uid = getattr(principal, "id", None) or getattr(principal, "user_id", None)
    if not uid:
        return []
    uid = str(uid)
    todos = []

    def row(*, key, title, description, priority, status_label, tone, url, action):
        due_label, due_tone, due_sort = _due(today, today)
        todos.append(
            {
                "id": key,
                "title": title,
                "description": description,
                "category": "Special Project",
                "priority": priority,
                "status_key": "open",
                "status_label": status_label,
                "status_tone": tone,
                "due_label": due_label,
                "due_tone": due_tone,
                "linked": description,
                "action_label": action,
                "action_url": url,
                "actionable": True,
                "source": "Special Project measurement",
                "_due_sort": due_sort,
            }
        )

    mine = ProjectSchoolAssignment.objects.filter(assigned_by=uid).select_related(
        "project", "school"
    )

    # A school enrolled with nothing to measure it against. The project cannot
    # claim movement for it until a confirmed assessment exists, so this is
    # the work that unblocks the measurement rather than a reminder.
    for row_obj in mine.filter(baseline_score__isnull=True)[:20]:
        row(
            key=f"psa-baseline-{row_obj.id}",
            title="Collect Current FY SSA",
            description=f"{row_obj.school.name} · {row_obj.project.name}",
            priority="high",
            status_label="Current FY SSA missing",
            tone="danger",
            url=f"/schools/{row_obj.school_id}",
            action="Open school",
        )

    # The window has opened and the assessment that would judge the work has
    # not arrived. Left uncollected this reads forever as "not yet
    # measurable", which is honest but never becomes an answer.
    for row_obj in mine.filter(
        impact_classification=Impact.NOT_YET_MEASURABLE,
        follow_up_due_on__lte=today,
        follow_up_ssa__isnull=True,
    ).select_related("project", "school")[:20]:
        row(
            key=f"psa-followup-{row_obj.id}",
            title="Complete Follow-Up SSA",
            description=f"{row_obj.school.name} · {row_obj.project.name}",
            priority="high",
            status_label="Follow-up due",
            tone="warning",
            url=f"/schools/{row_obj.school_id}",
            action="Open school",
        )

    # Unmapped school activities reach Impact Assessment as one summary row
    # linked to the measurement rules (apps.impact.framework_todos); the
    # per-item rows here linked to a catalogue page that 404s (IA review,
    # 2026-09-13).

    return todos


def _extra_work_todos(principal, role, today):
    """§18 To-Dos, derived live: the assignee's open/overdue/returned tasks,
    the reviewer's submissions, the assigner's overdue chase. Auto-close by
    construction — resolved states simply stop matching."""
    from apps.hr.models import ExtraAssignment

    # Runtime requests pass a User (`id`); analytics and service callers pass
    # a lightweight principal (`user_id`). To-Dos are shared by both entry
    # points, so resolve the canonical account identifier without assuming the
    # concrete request-user shape.
    uid = getattr(principal, "id", None) or getattr(principal, "user_id", None)
    if not uid:
        return []
    uid = str(uid)
    todos = []

    def row(a, *, title, action_label, priority, status_label, tone):
        due_label, due_tone, due_sort = _due(a.due_date, today)
        todos.append(
            {
                "id": f"xw-{a.id}",
                "title": title,
                "description": a.title,
                "category": "Extra Work",
                "priority": priority,
                "status_key": a.status,
                "status_label": status_label,
                "status_tone": tone,
                "due_label": due_label,
                "due_tone": due_tone,
                "linked": a.title,
                "action_label": action_label,
                "action_url": "/extra-work",
                "actionable": True,
                "source": "Extra assigned work",
                "_due_sort": due_sort,
            }
        )

    for a in ExtraAssignment.objects.filter(
        assignee_id=uid, status__in=ExtraAssignment.OPEN_STATUSES
    ).order_by("due_date")[:20]:
        overdue = a.due_date < today
        if a.status == "returned":
            row(
                a,
                title="Correct Returned Extra Work",
                action_label="Correct",
                priority="high",
                status_label="Returned",
                tone="danger",
            )
        elif overdue:
            row(
                a,
                title="Resolve Overdue Extra Work",
                action_label="Complete",
                priority="high",
                status_label="Overdue",
                tone="danger",
            )
        else:
            row(
                a,
                title="Complete Extra Assignment",
                action_label="Open",
                priority="medium" if a.urgency == "normal" else "high",
                status_label=a.get_status_display(),
                tone="neutral",
            )
    for a in ExtraAssignment.objects.filter(
        reviewer_id=uid, status="submitted"
    ).order_by("submitted_at")[:20]:
        row(
            a,
            title="Review Extra Work",
            action_label="Review",
            priority="high",
            status_label="Submitted",
            tone="info",
        )
    for a in ExtraAssignment.objects.filter(
        assigner_id=uid,
        status__in=ExtraAssignment.OPEN_STATUSES,
        due_date__lt=today,
    ).order_by("due_date")[:10]:
        row(
            a,
            title="Chase Overdue Extra Work",
            action_label="Follow up",
            priority="medium",
            status_label="Overdue",
            tone="warning",
        )
    return todos


def _partner_delay_todos(principal, scope, today):
    """Partner work I own that is past its date.

    A partner-scheduled activity that slips produced no next action for the
    staff member who assigned it — `compute_next_action` has no partner-delay
    branch, so the row fell through to a non-actionable default and vanished
    from every queue.
    """
    from apps.activities.models import Activity

    owner_ids = _owner_ids(principal, scope)
    if not owner_ids:
        return []
    late = (
        Activity.objects.filter(
            deleted_at__isnull=True,
            delivery_type="partner",
            monitored_by_staff_id__in=owner_ids,
            planned_date__lt=today,
        )
        .exclude(status__in=list(PARTNER_DELAY_SETTLED_STATUSES))
        .select_related("school")[:10]
    )
    todos = []
    for a in late:
        where = a.school.name if a.school_id else "the field"
        days = (today - a.planned_date).days if a.planned_date else 0
        todos.append(
            {
                "id": f"pdelay-{a.id}",
                "title": "Chase Partner Delivery",
                "description": f"{a.get_activity_type_display()} at {where} is "
                f"{days} day{'s' if days != 1 else ''} past its planned date",
                "category": "Partner",
                "priority": "high",
                "status_key": "overdue",
                "status_label": "Overdue",
                "status_tone": "danger",
                "due_label": "Overdue",
                "due_tone": "danger",
                "linked": f"{where} · partner",
                "action_label": "Open",
                "action_url": f"/my-plan/{a.id}",
                "actionable": True,
                "source": "Partner workflow",
                "_due_sort": a.planned_date or date.max,
            }
        )
    return todos


def _leave_todos(principal, role):
    if role not in ("Program Lead", "CountryDirector", "HumanResources", "Admin"):
        return []
    from apps.accounts.models import Leave

    from apps.hr.leave_services import LeaveApprovalService, approval_lookups

    todos = []
    # Scoped with the SAME predicate the approvals page uses. Without it every
    # PL, CD and HR user received a To-Do for every pending leave in the
    # platform — including staff they do not supervise — and the linked page
    # then filtered the item out, so the task could never be completed.
    # "hr_review" is an escalated request awaiting HR. It was excluded, so
    # escalating a contested request removed it from every queue on the
    # platform — the one status where visibility matters most.
    pending = (
        Leave.objects.filter(status__in=("pending", "hr_review"))
        .select_related("staff__user")
        .order_by("start_date")[:100]
    )
    # The approver rule is asked of up to 100 leaves; the reviewer's own
    # lookups are read once for all of them.
    with approval_lookups():
        authorized = []
        for lv in pending:
            if len(authorized) >= 10:
                break
            if LeaveApprovalService.is_authorized_approver(principal, lv):
                authorized.append(lv)
    for lv in authorized:
        who = getattr(getattr(lv.staff, "user", None), "name", None) or "a staff member"
        todos.append(
            {
                "id": f"leave-{lv.id}",
                "title": (
                    "Escalated Leave Request"
                    if lv.status == "hr_review"
                    else "Review Leave Request"
                ),
                "description": f"{who} requested {lv.type or 'leave'} ({lv.days or '—'} days)",
                "category": "Leave",
                "priority": "medium",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": "—",
                "due_tone": "neutral",
                "linked": f"Leave · {who}",
                "action_label": "Review",
                "action_url": f"/leave/approvals?id={lv.id}",
                "actionable": True,
                "source": "Leave workflow",
                "_due_sort": date.max,
            }
        )
    return todos


def _accountant_todos(principal, role):
    """Accountant disbursement-queue To-Dos — one per approved fund item ready
    to disburse, plus NetSuite closure items. All derive from live workflow
    state and auto-close when the accountant acts (status moves on)."""
    if role not in ("Accountant", "Admin"):
        return []
    from apps.accounts.models import User
    from apps.fund_requests.models import FundRequest, WeeklyFundRequest

    todos = []
    monthly = list(
        FundRequest.objects.filter(
            period="monthly", status=ACCOUNTANT_QUEUE_STATUSES["monthly_request"]
        ).order_by("-reviewed_at")[:10]
    )
    names = dict(
        User.objects.filter(
            id__in=[f.submitted_by_user_id for f in monthly]
        ).values_list("id", "name")
    )
    for fr in monthly:
        who = names.get(fr.submitted_by_user_id, "CCEO")
        todos.append(
            {
                "id": f"disb-fr-{fr.id}",
                "title": f"Disburse {who} Fund Plan",
                "description": f"{fr.period_key} plan approved by the PL — ready for disbursement",
                "category": "Finance",
                "priority": "high",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": "—",
                "due_tone": "neutral",
                "linked": f"Fund Plan · {fr.period_key}",
                "action_label": "Disburse",
                "action_url": "/disbursements",
                "actionable": True,
                "source": "Disbursement queue",
                "_due_sort": date.today(),
            }
        )
    # Partner MOU balances: IA verified the work and the 50% advance is out —
    # the remaining balance awaits clearance on the Partner Payments queue.
    # Derived: paying the clearance removes the row, which closes the To-Do.
    from apps.activities.models import Activity as _Activity

    partner_clearances = list(
        _Activity.objects.filter(
            deleted_at__isnull=True,
            delivery_type="partner",
            status=ACCOUNTANT_QUEUE_STATUSES["partner_clearance"],
            partner_payments__payment_type="advance",
        )
        .exclude(partner_payments__payment_type="clearance")
        .distinct()[:10]
    )
    for act in partner_clearances:
        todos.append(
            {
                "id": f"partner-clear-{act.id}",
                "title": "Clear Partner Balance",
                "description": (
                    "IA verified the partner's work — the 50% MOU advance is "
                    "out and the remaining balance is ready to clear"
                ),
                "category": "Finance",
                "priority": "high",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": "—",
                "due_tone": "neutral",
                "linked": f"Partner Activity · #{act.id[:8]}",
                "action_label": "Clear Balance",
                "action_url": "/accounts/partner-payments/",
                "actionable": True,
                "source": "Partner MOU",
                "_due_sort": date.today(),
            }
        )

    for w in WeeklyFundRequest.objects.filter(
        status=ACCOUNTANT_QUEUE_STATUSES["weekly_request"]
    ).order_by("-week_start_date")[:10]:
        todos.append(
            {
                "id": f"disb-wfr-{w.id}",
                "title": "Disburse Weekly Advance",
                "description": f"Confirmed advance for week {w.week_start_date:%b %-d} awaits disbursement",
                "category": "Finance",
                "priority": "high",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": "—",
                "due_tone": "neutral",
                "linked": f"Weekly Advance · {w.week_start_date:%b %-d}",
                "action_label": "Disburse",
                "action_url": "/disbursements",
                "actionable": True,
                "source": "Disbursement queue",
                "_due_sort": date.today(),
            }
        )
    # Accountability SUBMITTED (spend + NetSuite Code from the responsible
    # user) — the Accountant reviews and clears or returns it. The code is
    # entered by the submitter, not the Accountant; this To-Do is the review.
    from apps.fund_requests.models import AdvanceRequest

    for adv in (
        AdvanceRequest.objects.filter(
            status=ACCOUNTANT_QUEUE_STATUSES["accountability"]
        )
        .select_related("activity")
        .order_by("accountability_submitted_at")[:8]
    ):
        todos.append(
            {
                "id": f"acct-review-{adv.id}",
                "title": "Review Accountability",
                "description": (
                    f"Accountability submitted (NetSuite {adv.accountability_netsuite_id or '—'}, "
                    f"UGX {adv.accounted_amount or 0:,} spent) awaits your clearance"
                ),
                "category": "Finance",
                "priority": "high",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "info",
                "due_label": "—",
                "due_tone": "neutral",
                "linked": f"Advance · {adv.activity_id}",
                "action_label": "Review",
                "action_url": "/disbursements",
                "actionable": True,
                "source": "Reconciliation",
                "_due_sort": date.today(),
            }
        )

    todos += _accountant_settlement_todos()
    return todos[:20]


def _accountant_settlement_todos():
    """The settlement queues that had no To-Do at all.

    Reimbursements owed, returns awaiting verification, partner payments due,
    and advances where money went out and accountability never came back. Each
    of these queues exists in the finance views; none of them produced a task,
    so the work was only ever found by browsing to the right page.
    """
    from datetime import timedelta

    from apps.activities.models import Activity
    from apps.fund_requests.models import AdvanceRequest

    todos = []
    today = date.today()

    def row(
        key,
        title,
        desc,
        url,
        priority="high",
        due=None,
        tone="info",
        status="waiting_me",
        label="Waiting on Me",
    ):
        return {
            "id": key,
            "title": title,
            "description": desc,
            "category": "Finance",
            "priority": priority,
            "status_key": status,
            "status_label": label,
            "status_tone": tone,
            "due_label": "Overdue" if status == "overdue" else "—",
            "due_tone": "danger" if status == "overdue" else "neutral",
            "linked": desc[:60],
            "action_label": "Open",
            "action_url": url,
            "actionable": True,
            "source": "Finance workflow",
            "_due_sort": due or date.max,
        }

    # Money the organisation owes an employee.
    for adv in AdvanceRequest.objects.filter(
        status=ACCOUNTANT_QUEUE_STATUSES["reimbursement"]
    )[:5]:
        todos.append(
            row(
                f"reimb-{adv.id}",
                "Process Reimbursement",
                f"UGX {adv.reimbursed_amount or adv.accounted_amount or 0:,} owed on an "
                "advance-funded over-spend",
                "/disbursements",
                priority="critical",
            )
        )

    # Cash handed back that nobody has verified.
    for adv in AdvanceRequest.objects.filter(
        returned_amount__gt=0, return_verified_at__isnull=True
    )[:5]:
        todos.append(
            row(
                f"return-{adv.id}",
                "Verify Returned Cash",
                f"UGX {adv.returned_amount or 0:,} returned and awaiting your verification",
                "/disbursements",
            )
        )

    # Partner work cleared by IA and awaiting payment. `assigned_partner_id` is
    # a plain CharField, not an FK, so the names are resolved in one query.
    payable = list(
        Activity.objects.filter(
            deleted_at__isnull=True,
            delivery_type="partner",
            payment_status=ACCOUNTANT_QUEUE_STATUSES["partner_payable"],
        )[:5]
    )
    partner_names = {}
    if payable:
        from apps.partners.models import Partner

        partner_names = dict(
            Partner.objects.filter(
                id__in=[a.assigned_partner_id for a in payable if a.assigned_partner_id]
            ).values_list("id", "name")
        )
    for a in payable:
        who = partner_names.get(a.assigned_partner_id) or "A partner"
        todos.append(
            row(
                f"ppay-{a.id}",
                "Pay Partner",
                f"{who} has IA-verified work awaiting payment",
                "/accounts/partner-payments/",
            )
        )

    # Money out, accountability never returned — the loop that silently stays open.
    stale_before = today - timedelta(days=14)
    stale = AdvanceRequest.objects.filter(
        status=ACCOUNTANT_QUEUE_STATUSES["disbursed"],
        disbursed_at__date__lt=stale_before,
    )[:5]
    for adv in stale:
        todos.append(
            row(
                f"stale-{adv.id}",
                "Chase Overdue Accountability",
                f"UGX {adv.disbursed_amount or 0:,} disbursed over 14 days ago with no "
                "accountability submitted",
                "/disbursements",
                priority="critical",
                due=stale_before,
                tone="danger",
                status="overdue",
                label="Overdue",
            )
        )
    return todos


def _country_budget_todos(principal, role):
    """General Budget lifecycle To-Dos — CD review/fix, RVP review,
    Accountant prep — derived live from MonthlyWorkPlanBudget status. The CD
    "Review" nudge is scoped to the current operational month only (so old,
    untouched draft months don't pile up forever); a returned budget stays
    actionable regardless of month until the CD fixes and resubmits it."""
    from apps.monthly_work_plan.models import MonthlyWorkPlanBudget

    todos = []
    if role in COUNTRY_BUDGET_CD_ROLES:
        month_key = f"{date.today().year}-{date.today().month:02d}"
        current = MonthlyWorkPlanBudget.objects.filter(
            country_id=COUNTRY_BUDGET_COUNTRY,
            month_key=month_key,
            status__in=COUNTRY_BUDGET_REVIEW_STATUSES,
        ).first()
        if current:
            todos.append(_country_budget_todo(current, returned=False))
        for b in MonthlyWorkPlanBudget.objects.filter(
            country_id=COUNTRY_BUDGET_COUNTRY, status=COUNTRY_BUDGET_RETURNED_STATUS
        ).order_by("-month_key")[:5]:
            todos.append(_country_budget_todo(b, returned=True))
        # The FY Work Plan envelope, returned by the RVP. It produced no
        # To-Do at all, and its notification pointed at the budget page
        # rather than the plan that needs fixing.
        from apps.monthly_work_plan.models import CountryAnnualBudget

        for cab in CountryAnnualBudget.objects.filter(
            country_id=COUNTRY_BUDGET_COUNTRY, status=COUNTRY_BUDGET_RETURNED_STATUS
        ).order_by("-fy")[:3]:
            todos.append(
                {
                    "id": f"cab-cd-{cab.id}",
                    "title": f"Fix Returned FY{cab.fy} Work Plan",
                    "description": (
                        getattr(cab, "rvp_review_note", None)
                        or "The RVP returned the FY work plan and budget envelope."
                    ),
                    "category": "Budget Approval",
                    "priority": "critical",
                    "status_key": "returned",
                    "status_label": "Returned",
                    "status_tone": "danger",
                    "due_label": "Today",
                    "due_tone": "warning",
                    "linked": f"FY Work Plan · {cab.fy}",
                    "action_label": "Fix",
                    "action_url": "/work-plan?view=fy",
                    "actionable": True,
                    "source": "Country budget workflow",
                    "_due_sort": date.today(),
                }
            )
        # PL monthly team requests at the CD stage: real approvals with money
        # behind them that reached the CD only as a mis-routed notification.
        from apps.fund_requests.models import FundRequest

        for fr in FundRequest.objects.filter(
            status=COUNTRY_BUDGET_TEAM_REQUEST_STATUS
        ).order_by("-created_at")[:10]:
            todos.append(
                {
                    "id": f"fr-cd-{fr.id}",
                    "title": "Approve Team Monthly Request",
                    "description": (
                        f"{_country_budget_ugx(fr.total_amount)} across "
                        f"{fr.activity_count} activities · {fr.period_key}"
                    ),
                    "category": "Budget Approval",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": fr.period_key,
                    "due_tone": "neutral",
                    "linked": f"Team request · {fr.period_key}",
                    "action_label": "Review",
                    "action_url": "/budget",
                    "actionable": True,
                    "source": "Country budget workflow",
                    "_due_sort": date.today(),
                }
            )

    if role in COUNTRY_BUDGET_RVP_ROLES:
        for b in MonthlyWorkPlanBudget.objects.filter(
            country_id=COUNTRY_BUDGET_COUNTRY, status=COUNTRY_BUDGET_SUBMITTED_STATUS
        ).order_by("-month_key")[:5]:
            todos.append(
                {
                    "id": f"cmb-rvp-{b.id}",
                    "title": "Review General Budget",
                    "description": f"Uganda {b.month_key} General Budget ({_country_budget_ugx(b.total_amount)}) awaits your approval.",
                    "category": "Budget Approval",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": f"General Budget · {b.month_key}",
                    "action_label": "Review",
                    "action_url": "/country-budget",
                    "actionable": True,
                    "source": "Country budget workflow",
                    "_due_sort": date.max,
                }
            )

    if role in COUNTRY_BUDGET_ACCOUNTANT_ROLES:
        for b in MonthlyWorkPlanBudget.objects.filter(
            country_id=COUNTRY_BUDGET_COUNTRY, status=COUNTRY_BUDGET_APPROVED_STATUS
        ).order_by("-month_key")[:5]:
            todos.append(
                {
                    "id": f"cmb-acct-{b.id}",
                    "title": "Prepare Monthly Disbursement Queue",
                    "description": f"{b.month_key} General Budget ({_country_budget_ugx(b.total_amount)}) was approved and is ready to prepare for disbursement.",
                    "category": "Finance",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": f"General Budget · {b.month_key}",
                    "action_label": "Prepare",
                    "action_url": "/disbursements",
                    "actionable": True,
                    "source": "Country budget workflow",
                    "_due_sort": date.max,
                }
            )
    return todos


def _country_budget_ugx(n):
    n = int(n or 0)
    if n >= 1_000_000:
        return f"UGX {n / 1_000_000:.1f}M"
    if n >= 1_000:
        return f"UGX {n / 1_000:.0f}K"
    return f"UGX {n:,}"


def _country_budget_todo(b, returned):
    return {
        "id": f"cmb-cd-{b.id}",
        "title": "Fix Returned General Budget"
        if returned
        else f"Review {b.month_key} General Budget",
        "description": (
            (b.rvp_review_note or "Your General Budget was returned by the RVP.")
            if returned
            else f"{_country_budget_ugx(b.total_amount)} across {b.activity_count} activities — ready for your review."
        ),
        "category": "Budget Approval",
        "priority": "critical" if returned else "medium",
        "status_key": "returned" if returned else "waiting_me",
        "status_label": "Returned" if returned else "Waiting on Me",
        "status_tone": "danger" if returned else "info",
        "due_label": "Today" if returned else "—",
        "due_tone": "warning" if returned else "neutral",
        "linked": f"General Budget · {b.month_key}",
        "action_label": "Fix" if returned else "Review",
        "action_url": "/country-budget",
        "actionable": True,
        "source": "Country budget workflow",
        "_due_sort": date.today() if returned else date.max,
    }


def _pl_analytics_todos(principal, role):
    """Serious analytics signals (schools without SSA, weak clusters, CCEOs
    behind target) surfaced as actionable PL To-Dos — derived live from the
    supervised-team portfolio, never stored. Program Leads only."""
    if role != "Program Lead":
        return []
    from datetime import date as _date

    from apps.analytics.pl_analytics_service import PLAnalyticsService

    # The team's signals are read on the lead's own profile, their team's.
    profile = {"href": f"/staff/{principal.user_id}", "label": "My Profile"}
    out = []
    try:
        for t in PLAnalyticsService.pl_todos(principal):
            out.append(
                {
                    "id": t["id"],
                    "title": t["title"],
                    "description": t["description"],
                    "category": t.get("category", "Analytics"),
                    "priority": t.get("priority", "medium"),
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": profile["label"],
                    "action_label": t.get("action_label", "Review"),
                    "action_url": t.get("action_url", profile["href"]),
                    "actionable": True,
                    "source": "PL Analytics",
                    "_due_sort": _date.today(),
                }
            )
    except Exception:  # noqa: BLE001 — analytics To-Dos must never break the queue
        return []
    return out[:8]


def _my_target_todos(principal, role):
    """Personal target To-Dos — derived live from the My Targets focus engine.
    One actionable item per behind target area; auto-closes as soon as the
    area returns to pace (the focus list stops emitting it)."""
    if role not in ("CCEO", "Program Lead", "ProjectCoordinator"):
        return []
    from datetime import date as _date

    try:
        from apps.targets.my_targets import MyTargetQueryService

        page = MyTargetQueryService.get_page(principal)
        out = []
        for f in page["focus"][:3]:
            out.append(
                {
                    "id": f"target-{f['area'].lower().replace(' ', '-')}",
                    "title": f"Recover {f['area']} target",
                    "description": f"{f['achieved']} of {f['target']} this month — {f['reason']}.",
                    "category": "My Targets",
                    "priority": "high" if f["status"] == "Off Track" else "medium",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning" if f["status"] == "Off Track" else "info",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": "My Targets",
                    "action_label": f["action_label"],
                    "action_url": f["action_url"]
                    if f["action_url"] != "?mscs=new"
                    else "/my-targets",
                    "actionable": True,
                    "source": "My Targets",
                    "_due_sort": _date.today(),
                }
            )
        return out
    except Exception:  # noqa: BLE001 — target To-Dos must never break the queue
        return []


def _rvp_todos(principal, role):
    """RVP executive To-Dos — pending monthly/annual budget decisions and open
    strategy follow-ups. Auto-close: deciding the budget or closing the note
    stops the derivation."""
    if role != "RegionalVicePresident":
        return []
    from datetime import date as _date

    try:
        from apps.core.fy import get_operational_fy
        from apps.monthly_work_plan.models import (
            CountryAnnualBudget,
            MonthlyWorkPlanBudget,
        )

        fy = get_operational_fy()
        out = []
        for b in MonthlyWorkPlanBudget.objects.filter(
            fy=fy, status="submitted_to_rvp"
        ).order_by("month_key"):
            out.append(
                {
                    "id": f"rvp-mwpb-{b.id}",
                    "title": f"Review General Budget {b.month_key}",
                    "description": f"UGX {b.total_amount:,} across {b.activity_count} "
                    "plan-backed activities awaits your approval.",
                    "category": "Approvals",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": f"General Budget · {b.month_key}",
                    "action_label": "Review",
                    "action_url": "/country-budget/",
                    "actionable": True,
                    "source": "RVP approvals",
                    "_due_sort": _date.today(),
                }
            )
        for b in CountryAnnualBudget.objects.filter(fy=fy, status="submitted_to_rvp"):
            out.append(
                {
                    "id": f"rvp-annual-{b.id}",
                    "title": f"Review Country Annual Budget FY {b.fy}",
                    "description": f"UGX {b.total_amount:,} annual baseline awaiting "
                    "approval — approval locks the baseline.",
                    "category": "Approvals",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": f"Annual Budget · FY {b.fy}",
                    "action_label": "Review",
                    "action_url": "/dashboard",
                    "actionable": True,
                    "source": "RVP approvals",
                    "_due_sort": _date.today(),
                }
            )
        from apps.hr.models import StrategicPriority
        from apps.hr.priority_services import country_agreement

        waiting_years = (
            StrategicPriority.objects.filter(
                level="country",
                country_id="Uganda",
                cycle__isnull=False,
                fy__gte=fy,
            )
            .exclude(status="published")
            .order_by("fy")
            .values_list("fy", flat=True)
            .distinct()
        )
        for year in waiting_years:
            state = country_agreement(year)
            if (
                not state
                or state["published"]
                or state["open"]
                or state["agreed"]
                or state["returned"]
            ):
                continue
            out.append(
                {
                    "id": f"rvp-priorities-{year}",
                    "title": f"Agree Uganda's Priorities FY {year}",
                    "description": "The Country Director has confirmed every "
                    "figure and publishes them once you agree.",
                    "category": "Approvals",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": f"Country Priorities · FY {year}",
                    "action_label": "Review",
                    "action_url": f"/strategic-priorities?fy={year}",
                    "actionable": True,
                    "source": "RVP approvals",
                    "_due_sort": _date.today(),
                }
            )
        return out
    except Exception:  # noqa: BLE001
        return []


def _strategy_note_todos(principal, role):
    """CD To-Dos from open RVP strategy notes — accountable guidance (§23)."""
    if role != "CountryDirector":
        return []
    from datetime import date as _date

    try:
        from apps.monthly_work_plan.models import StrategyNote

        out = []
        notes = StrategyNote.objects.filter(status="open").filter(
            models.Q(responsible_cd_id=principal.id)
            | models.Q(responsible_cd_id__isnull=True)
        )[:8]
        for n in notes:
            out.append(
                {
                    "id": f"strategy-note-{n.id}",
                    "title": f"Act on RVP guidance — {n.priority_label}",
                    "description": n.instruction[:180],
                    "category": "Strategy",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": n.deadline.strftime("%b %d") if n.deadline else "—",
                    "due_tone": "warning" if n.deadline else "neutral",
                    "linked": n.scope,
                    "action_label": "Open",
                    "action_url": "/dashboard",
                    "actionable": True,
                    "source": "RVP strategy note",
                    "_due_sort": n.deadline or _date.today(),
                }
            )
        return out
    except Exception:  # noqa: BLE001
        return []


def _cce_leadership_todos(principal, role, today):
    """The CCE Regional Lead's handoffs (owner, 2026-09-13).

    The lead's overdue monthly report and slipped meeting rhythm, and feedback
    they wrote but have not shared; the Programme Lead's training feedback to
    acknowledge; the RVP's submitted reports to review.
    """
    if role not in ("RegionalProgramLead", "Program Lead", "RegionalVicePresident"):
        return []
    try:
        from apps.cce_leadership import services as cce
        from apps.cce_leadership.models import ReportStatus

        def row(
            key,
            *,
            title,
            description,
            priority,
            url,
            action,
            due=None,
            linked,
            status_key="waiting_me",
        ):
            return {
                "id": key,
                "title": title,
                "description": description[:180],
                "category": "CCE leadership",
                "priority": priority,
                "status_key": status_key,
                "status_label": "Overdue"
                if status_key == "overdue"
                else "Waiting on Me",
                "status_tone": "danger" if status_key == "overdue" else "warning",
                "due_label": f"{due:%-d %b}" if due else "—",
                "due_tone": "danger"
                if status_key == "overdue"
                else ("warning" if due else "neutral"),
                "linked": linked,
                "action_label": action,
                "action_url": url,
                "actionable": True,
                "source": "CCE leadership",
                "_due_sort": due or today,
            }

        out = []
        if role == "RegionalProgramLead":
            state = cce.report_state(principal, today=today)
            previous = state["previous"]
            if state["previous_overdue"]:
                out.append(
                    row(
                        f"cce-report-due-{state['previous_period']:%Y-%m}",
                        title=f"Submit the {state['previous_period']:%B} CCE report",
                        description="The monthly report to the RVP and the VP of CCE is past its due date.",
                        priority="critical",
                        url="/cce-leadership/reports",
                        action="Open reports",
                        due=state["previous_due_by"],
                        linked="Monthly report",
                        status_key="overdue",
                    )
                )
            for report in cce.reports_visible_to(principal).filter(
                status=ReportStatus.RETURNED
            )[:4]:
                if previous and report.id == previous.id and state["previous_overdue"]:
                    continue
                out.append(
                    row(
                        f"cce-report-returned-{report.id}",
                        title=f"Revise the {report.period:%B} CCE report",
                        description=report.review_note
                        or "The RVP returned the report for revision.",
                        priority="high",
                        url="/cce-leadership/reports",
                        action="Revise",
                        linked="Monthly report",
                    )
                )
            rhythm = cce.rhythm(principal, today=today)
            for entry in [
                r for r in rhythm["rows"] if r["state"] in ("overdue", "missed")
            ][:5]:
                out.append(
                    row(
                        f"cce-rhythm-{entry['kind']}-{entry['subject']}",
                        title=f"{entry['label']} · {entry['subject']}",
                        description=entry["note"] or entry["expectation"],
                        priority="high",
                        url="/cce-leadership/engagements",
                        action="Log it",
                        due=entry["due_by"],
                        linked="Engagement rhythm",
                        status_key="overdue",
                    )
                )
            for observation in cce.feedback_visible_to(principal).filter(
                feedback_shared_at__isnull=True
            )[:5]:
                out.append(
                    row(
                        f"cce-feedback-draft-{observation.id}",
                        title="Share training feedback",
                        description=observation.subject,
                        priority="medium",
                        url="/cce-leadership/engagements",
                        action="Open log",
                        linked=observation.country or "Training observation",
                    )
                )
        elif role == "Program Lead":
            for observation in cce.feedback_visible_to(principal).filter(
                acknowledged_at__isnull=True
            )[:8]:
                out.append(
                    row(
                        f"cce-feedback-{observation.id}",
                        title="Acknowledge training feedback",
                        description=observation.subject,
                        priority="high",
                        url="/cce-leadership/feedback",
                        action="Acknowledge",
                        linked=observation.country or "Training feedback",
                    )
                )
        else:
            for report in cce.reports_visible_to(principal).filter(
                status=ReportStatus.SUBMITTED
            )[:8]:
                out.append(
                    row(
                        f"cce-report-review-{report.id}",
                        title=f"Review the {report.period:%B} CCE report",
                        description=report.executive_summary
                        or "A Regional Lead submitted a monthly report.",
                        priority="high",
                        url="/cce-leadership/reports",
                        action="Review",
                        linked=", ".join(report.countries) or "Region",
                    )
                )
        return out
    except Exception:  # noqa: BLE001 - one source never breaks the queue
        logger.exception("CCE leadership To-Dos failed")
        return []


_CORE_DONE_STATUSES = frozenset(
    {
        "Completed",
        "Accountant Confirmed",
        "ia_verified",
        "iaVerify",
        "accountant_confirmed",
    }
)
_CORE_IN_FLIGHT_STATUSES = frozenset(
    {
        "Scheduled",
        "scheduled",
        "Submitted",
        "submitted",
        "IA Pending",
        "PL Pending",
        "ia_pending",
    }
)
_CORE_RETURNED_STATUSES = frozenset({"Returned", "returned"})
_CORE_KINDS = (
    ("assessment", "Assessment"),
    ("visit", "Visit"),
    ("training", "Training"),
)


def _core_plan_gaps(plan) -> tuple[list, list]:
    """(returned slots, [(kind label, next unscheduled slot)]) for one plan,
    read from its prefetched slots."""
    slots = list(plan.slots.all())
    returned = [sl for sl in slots if sl.status in _CORE_RETURNED_STATUSES]
    missing = []
    for kind, label in _CORE_KINDS:
        nxt = next(
            (
                sl
                for sl in sorted(
                    (sl for sl in slots if sl.activity_type == kind),
                    key=lambda sl: sl.sequence_number,
                )
                if sl.status not in _CORE_DONE_STATUSES
                and sl.status not in _CORE_IN_FLIGHT_STATUSES
                and sl.status not in _CORE_RETURNED_STATUSES
            ),
            None,
        )
        if nxt is not None:
            missing.append((kind, label, nxt))
    return returned, missing


def _core_school_todos(principal, role):
    """Core package To-Dos — the next missing slot per assigned core school,
    plus returned core work. Derived live: scheduling or fixing the slot makes
    the item disappear.

    A Programme Lead gets these rows for their OWN core schools only, and one
    follow-up per officer whose core schools have gaps (Program Lead
    alignment, 2026-09-13). The lead used to inherit a slot-by-slot row for
    every core school in the team — work the officer owns and the lead cannot
    plan into — which buried the lead's own queue under the team's."""
    if role not in ("CCEO", "Program Lead"):
        return []
    from datetime import date as _date

    try:
        from apps.core.fy import get_operational_fy
        from apps.core_schools.models import CorePlan

        scope = resolve_user_scope(principal)
        own_pks = list(
            scope.own_school_ids if role == "Program Lead" else scope.school_ids or []
        )
        out = []
        fy = get_operational_fy()
        own_codes = (
            dict(
                active_schools()
                .filter(id__in=own_pks, school_type="core")
                .values_list("school_id", "name")
            )
            if own_pks
            else {}
        )
        if own_codes:
            plans = (
                CorePlan.objects.filter(school_id__in=list(own_codes), fy=fy)
                .exclude(status__in=["Cancelled", "cancelled"])
                .prefetch_related("slots")
            )
            for plan in plans[:40]:
                name = own_codes.get(plan.school_id, plan.school_id)
                returned, missing = _core_plan_gaps(plan)
                for sl in returned[:2]:
                    out.append(
                        {
                            "id": f"core-returned-{sl.id}",
                            "title": f"Fix returned core {sl.activity_type} — {name}",
                            "description": sl.returned_reason
                            or "Returned by verification — correct and resubmit.",
                            "category": "Core Schools",
                            "priority": "high",
                            "status_key": "returned",
                            "status_label": "Returned",
                            "status_tone": "danger",
                            "due_label": "—",
                            "due_tone": "neutral",
                            "linked": name,
                            "action_label": "Open Core Schools",
                            "action_url": "/core-schools",
                            "actionable": True,
                            "source": "Core Schools",
                            "_due_sort": _date.today(),
                        }
                    )
                for kind, label, nxt in missing:
                    slot_tag = (
                        "Core Assessment"
                        if kind == "assessment"
                        else f"{label[0]}{nxt.sequence_number} Core {label}"
                    )
                    out.append(
                        {
                            "id": f"core-slot-{nxt.id}",
                            "title": f"Schedule {slot_tag} — {name}",
                            "description": "Core package slot not yet scheduled this financial year.",
                            "category": "Core Schools",
                            "priority": "medium",
                            "status_key": "waiting_me",
                            "status_label": "Waiting on Me",
                            "status_tone": "info",
                            "due_label": "—",
                            "due_tone": "neutral",
                            "linked": name,
                            "action_label": "Plan Now",
                            "action_url": "/core-schools",
                            "actionable": True,
                            "source": "Core Schools",
                            "_due_sort": _date.today(),
                        }
                    )
        out = out[:12]
    except Exception:  # noqa: BLE001 — core To-Dos must never break the queue
        logger.exception("Core school To-Dos failed")
        out = []
    if role == "Program Lead":
        # Separately guarded: a failure in the team's follow-ups must not
        # take the lead's own core slots off the queue, or the reverse.
        try:
            out += _team_core_school_todos(principal, get_operational_fy())
        except Exception:  # noqa: BLE001 — core To-Dos must never break the queue
            logger.exception("Team core school To-Dos failed")
    return out


def _team_core_school_todos(principal, fy) -> list[dict]:
    """One follow-up per officer whose core schools have unscheduled or
    returned slots — supervision, not the officer's planning. Five reads for
    the whole team: the team, its school assignments, which of those schools
    are core, the plans and their slots."""
    from apps.accounts.models import StaffSchoolAssignment
    from apps.core_schools.models import CorePlan
    from apps.hr.team_roster import team_members

    members = team_members(principal)
    if not members:
        return []
    name_of = {m.id: (m.user.name if m.user_id else "") or "CCEO" for m in members}
    # StaffSchoolAssignment.school_id holds the School pk as a plain column
    # (no relation to join through), and CorePlan keys on the school code.
    staff_by_school: dict[str, set[str]] = {}
    for staff_id, school_pk in StaffSchoolAssignment.objects.filter(
        staff_id__in=list(name_of)
    ).values_list("staff_id", "school_id"):
        staff_by_school.setdefault(school_pk, set()).add(staff_id)
    if not staff_by_school:
        return []
    officers_of: dict[str, set[str]] = {}
    for school_pk, code in (
        active_schools()
        .filter(id__in=list(staff_by_school), school_type="core")
        .values_list("id", "school_id")
    ):
        officers_of.setdefault(code, set()).update(staff_by_school[school_pk])
    if not officers_of:
        return []
    gaps: dict[str, dict] = {}
    for plan in (
        CorePlan.objects.filter(school_id__in=list(officers_of), fy=fy)
        .exclude(status__in=["Cancelled", "cancelled"])
        .prefetch_related("slots")
    ):
        returned, missing = _core_plan_gaps(plan)
        if not returned and not missing:
            continue
        for staff_id in officers_of.get(plan.school_id, ()):
            entry = gaps.setdefault(
                staff_id, {"schools": 0, "missing": 0, "returned": 0}
            )
            entry["schools"] += 1
            entry["missing"] += len(missing)
            entry["returned"] += len(returned)
    today = date.today()
    out = []
    for staff_id, entry in sorted(gaps.items(), key=lambda kv: name_of[kv[0]]):
        name = name_of[staff_id]
        parts = []
        if entry["missing"]:
            parts.append(
                f"{entry['missing']} slot{'s' if entry['missing'] != 1 else ''} "
                "not yet scheduled"
            )
        if entry["returned"]:
            parts.append(f"{entry['returned']} returned")
        out.append(
            {
                "id": f"core-team-{staff_id}",
                "title": f"Follow up {name}'s core school plan",
                "description": (
                    " and ".join(parts)
                    + f" across {entry['schools']} core school"
                    + ("s" if entry["schools"] != 1 else "")
                    + " this financial year."
                ),
                "category": "Programme Implementation",
                "priority": "high" if entry["returned"] else "medium",
                "status_key": "waiting_me",
                "status_label": "Waiting on Me",
                "status_tone": "warning" if entry["returned"] else "info",
                "due_label": "—",
                "due_tone": "neutral",
                "linked": f"{name} · core schools",
                "action_label": "Open Core Schools",
                "action_url": "/core-schools",
                "actionable": True,
                "source": "Core Schools",
                "_due_sort": today,
            }
        )
    return out


def _team_target_todos(principal, role):
    """PL supervision To-Dos — derived live from the team targets engine.
    Auto-close by construction: when the CCEO recovers, the plan is decided,
    or the backlog clears, the derivation stops emitting the item."""
    if role != "Program Lead":
        return []
    from datetime import date as _date

    try:
        from apps.targets.models import CatchUpPlan
        from apps.targets.team_targets import PLTeamTargetsService

        page = PLTeamTargetsService.get_page(principal)
        out = []
        for m in page["members"]:
            if m["status"] not in ("High Risk", "Critical"):
                continue
            out.append(
                {
                    "id": f"team-risk-{m['user_id']}",
                    "title": f"Review high-risk CCEO — {m['name']}",
                    "description": (
                        f"{m['month_pct'] or 0}% vs expected pace {m['pace']}% "
                        f"({m['status']}). Open the recovery queue."
                    ),
                    "category": "Team Targets",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": "Team Targets",
                    "action_label": "Review",
                    "action_url": "/team-targets",
                    "actionable": True,
                    "source": "Team Targets",
                    "_due_sort": _date.today(),
                }
            )
        pending = CatchUpPlan.objects.filter(
            pl_user_id=principal.id, status="submitted"
        ).count()
        if pending:
            out.append(
                {
                    "id": "team-catchup-queue",
                    "title": f"Approve {pending} catch-up plan{'s' if pending > 1 else ''}",
                    "description": "Submitted recovery plans are waiting for your decision.",
                    "category": "Team Targets",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": "Recovery queue",
                    "action_label": "Open Queue",
                    "action_url": "/team-targets",
                    "actionable": True,
                    "source": "Team Targets",
                    "_due_sort": _date.today(),
                }
            )
        sf_kpi = next((k for k in page["kpis"] if k["key"] == "sfid"), None)
        missing = int(sf_kpi["delta_unit"].split()[0]) if sf_kpi else 0
        if missing >= 5:
            out.append(
                {
                    "id": "team-sfid-backlog",
                    "title": f"Follow up {missing} missing Activity SF IDs",
                    "description": "Completed team activities are not credited until the Activity SF ID is entered.",
                    "category": "Team Targets",
                    "priority": "medium",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": "SF ID backlog",
                    "action_label": "Open Backlog",
                    "action_url": "/team-targets",
                    "actionable": True,
                    "source": "Team Targets",
                    "_due_sort": _date.today(),
                }
            )
        return out
    except Exception:  # noqa: BLE001 — team To-Dos must never break the queue
        return []


def _route_todos(principal, role):
    """Route Intelligence To-Dos for field staff — derived live from the
    staff member's own upcoming DailyVisitRouteBatches: fix weak school
    location data, and rework days whose route is not feasible/blocked.
    Poor location data never rejects a school — it creates this To-Do."""
    if role not in ("CCEO", "Program Lead"):
        return []
    from datetime import date as _date

    try:
        from apps.routes.models import DailyVisitRouteBatch

        out = []
        today = _date.today()
        batches = DailyVisitRouteBatch.objects.filter(
            responsible_user=principal.user_id, visit_date__gte=today
        ).order_by("visit_date")[:10]
        low_conf = [b for b in batches if b.confidence in ("low", "needs_cleanup")]
        if low_conf:
            days = ", ".join(b.visit_date.strftime("%d %b") for b in low_conf[:3])
            out.append(
                {
                    "id": "route-fix-location",
                    "title": "Fix school location / coordinates",
                    "description": f"Route estimate may be inaccurate — visit day(s) {days} include schools with incomplete location data.",
                    "category": "Data Quality",
                    "priority": "medium",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": "Route Intelligence",
                    "action_label": "Review Schools",
                    "action_url": "/my-plan",
                    "actionable": True,
                    "source": "Route Intelligence",
                    "_due_sort": today,
                }
            )
        bad = [
            b
            for b in batches
            if not b.feasible or b.status in ("not_feasible", "blocked")
        ]
        if bad:
            b = bad[0]
            out.append(
                {
                    "id": f"route-infeasible-{b.visit_date.isoformat()}",
                    "title": "Rework route plan — day overloaded",
                    "description": f"Your {b.visit_date.strftime('%d %b')} visit day is {b.get_status_display()} (load exceeds the working day or route rules). Reduce schools or split into another day.",
                    "category": "Planning",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning",
                    "due_label": b.visit_date.strftime("%d %b"),
                    "due_tone": "warning",
                    "linked": "Route Intelligence",
                    "action_label": "Open My Plan",
                    "action_url": "/my-plan",
                    "actionable": True,
                    "source": "Route Intelligence",
                    "_due_sort": b.visit_date,
                }
            )
        return out
    except Exception:  # noqa: BLE001 — route To-Dos must never break the queue
        return []


def _cd_analytics_todos(principal, role):
    """Country oversight signals (high-risk PL teams, recommended actions,
    escalated weekly fund requests, budget underutilization) surfaced as CD
    leadership To-Dos — derived live from country state. Country Director only."""
    if role != "CountryDirector":
        return []
    from datetime import date as _date

    from apps.analytics.cd_analytics_service import CDAnalyticsService

    # The country's signals are read on the Country Profile.
    profile = {"href": "/country-profile", "label": "Country Profile"}
    out = []
    try:
        for t in CDAnalyticsService.cd_todos(principal):
            out.append(
                {
                    "id": t["id"],
                    "title": t["title"],
                    "description": t["description"],
                    "category": t.get("category", "Oversight"),
                    "priority": t.get("priority", "medium"),
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": profile["label"],
                    "action_label": t.get("action_label", "Review"),
                    "action_url": t.get("action_url", profile["href"]),
                    "actionable": True,
                    "source": "CD Analytics",
                    "_due_sort": _date.today(),
                }
            )
    except Exception:  # noqa: BLE001 — analytics To-Dos must never break the queue
        return []
    return out[:8]


# Employee-facing: what the requester must do next on their own record.
_PD_OWN_TITLES = {
    "returned_by_supervisor": (
        "Fix Returned PD Request",
        "Your supervisor returned",
        "Fix & Resubmit",
        "high",
    ),
    "returned_by_hr": (
        "Fix Returned PD Request",
        "HR returned",
        "Fix & Resubmit",
        "high",
    ),
    "disbursed": (
        "Confirm PD Enrollment",
        "Funds were disbursed for",
        "Confirm Enrollment",
        "medium",
    ),
    "approved_unfunded": (
        "Confirm PD Enrollment",
        "Your request was approved for",
        "Confirm Enrollment",
        "medium",
    ),
    "enrollment_pending": (
        "Confirm PD Enrollment",
        "Enrollment is pending for",
        "Confirm Enrollment",
        "medium",
    ),
    "ended": (
        "Mark PD Course Complete",
        "The course period has ended for",
        "Mark Complete",
        "high",
    ),
    "marked_complete": (
        "Upload PD Certificate",
        "Upload your completion certificate for",
        "Upload",
        "high",
    ),
    "certificate_uploaded": (
        "Confirm BambooHR Upload",
        "Confirm the BambooHR upload for",
        "Confirm",
        "medium",
    ),
    "bamboohr_confirmed": (
        "Submit PD Accountability",
        "Submit receipts and NetSuite Expense ID for",
        "Submit",
        "high",
    ),
}
# Reviewer-facing: what stage this principal is being asked to act on.
_PD_REVIEW_TITLES = {
    "submitted_to_supervisor": (
        "Review PD Request",
        "Approve or return",
        "Review",
        "high",
    ),
    "submitted_to_hr": (
        "Review PD Request (HR)",
        "HR approval needed for",
        "Review",
        "high",
    ),
    "pending_exception": (
        "Review PD Funding Exception",
        "Exception approval needed for",
        "Review",
        "critical",
    ),
    "submitted_to_cd": (
        "Authorize PD Request (Country Director)",
        "Country Director authorization needed for",
        "Review",
        "high",
    ),
    "approved_pending_funding": (
        "Disburse PD Funds",
        "Disbursement is due for",
        "Disburse",
        "high",
    ),
    "accountability_submitted": (
        "Clear PD Accountability",
        "Accountability awaits clearance for",
        "Clear",
        "medium",
    ),
    "awaiting_hr_signoff": (
        "Sign Off PD Completion",
        "Ready for HR sign-off:",
        "Sign Off",
        "medium",
    ),
}


def _pd_todos(principal, role):
    """Professional Development To-Dos — one shared derivation for every
    role, both the employee's own outstanding steps and anything they are
    the authorized reviewer for right now. Auto-closes: acting on the
    record advances its status and the derived item disappears."""
    try:
        from apps.professional_development.services import StaffPDService

        req = StaffPDService.action_required(principal)
        out = []
        for r in req["own"]:
            title, desc_prefix, action_label, priority = _PD_OWN_TITLES.get(
                r.status, ("Act on PD Request", "Action needed on", "Open", "medium")
            )
            out.append(
                {
                    "id": f"pd-own-{r.id}",
                    "title": title,
                    "description": f"{desc_prefix} “{r.course_name}”.",
                    "category": "Professional Development",
                    "priority": priority,
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": r.course_name,
                    "action_label": action_label,
                    "action_url": f"/my-professional-development/request?id={r.id}",
                    "actionable": True,
                    "source": "My Professional Development",
                    "_due_sort": r.updated_at.date(),
                }
            )
        for r in req["reviewing"]:
            title, desc_prefix, action_label, priority = _PD_REVIEW_TITLES.get(
                r.status, ("Review PD Request", "Action needed on", "Review", "medium")
            )
            out.append(
                {
                    "id": f"pd-review-{r.id}",
                    "title": title,
                    "description": f"{desc_prefix} {r.staff_name} — “{r.course_name}”.",
                    "category": "Professional Development",
                    "priority": priority,
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": f"{r.staff_name} · {r.course_name}",
                    "action_label": action_label,
                    "action_url": f"/my-professional-development/request?id={r.id}",
                    "actionable": True,
                    "source": "PD Review Queue",
                    "_due_sort": r.updated_at.date(),
                }
            )
        return out
    except Exception:  # noqa: BLE001 — PD To-Dos must never break the queue
        return []


def _field_debrief_todos(principal, role):
    """Field Debrief To-Dos (§21) — clarification responses owed by the
    submitter, escalated debriefs owed a leadership decision, open
    leadership actions owed by their owner, pending recommendations owed a
    supervisor decision, open support requests owed by the routed role, and
    restricted incidents owed a first-touch review. Auto-closes: resolving
    the action/request, responding to clarification, deciding the
    recommendation, or a leadership action being created on the incident
    removes the derived item."""
    try:
        from apps.debriefs.field_debrief_service import (
            RESTRICTED_ROUTING,
            FieldDebriefService,
        )
        from apps.debriefs.models import (
            DailyDebriefSupportRequest,
            DebriefActionStatus,
            DebriefStatus,
            RecommendationStatus,
        )

        out = []
        own_pending = FieldDebriefService.scoped_queryset(
            principal, {"mine": True}
        ).filter(status=DebriefStatus.CLARIFICATION_REQUESTED)
        for d in own_pending:
            out.append(
                {
                    "id": f"debrief-clarify-{d.id}",
                    "title": "Respond to Debrief Clarification",
                    "description": f"Your supervisor requested clarification on “{d.title}”.",
                    "category": "Field Debrief",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": d.title,
                    "action_label": "Respond",
                    "action_url": f"/debriefs/{d.id}",
                    "actionable": True,
                    "source": "Field Debrief",
                    "_due_sort": d.updated_at.date(),
                }
            )

        if role in (
            "Program Lead",
            "CountryDirector",
            "HumanResources",
            "ImpactAssessment",
            "RegionalVicePresident",
            "Admin",
        ):
            escalated = (
                FieldDebriefService.scoped_queryset(principal, {})
                .filter(status=DebriefStatus.ESCALATED)
                .exclude(
                    actions__status__in=(
                        DebriefActionStatus.OPEN,
                        DebriefActionStatus.ASSIGNED,
                        DebriefActionStatus.IN_PROGRESS,
                    )
                )
            )
            for d in escalated:
                out.append(
                    {
                        "id": f"debrief-escalated-{d.id}",
                        "title": "Review Escalated Field Debrief",
                        "description": f"“{d.title}” by {d.submitted_by_role} is escalated and needs a leadership decision.",
                        "category": "Field Debrief",
                        "priority": "high",
                        "status_key": "waiting_me",
                        "status_label": "Waiting on Me",
                        "status_tone": "danger",
                        "due_label": "—",
                        "due_tone": "neutral",
                        "linked": d.title,
                        "action_label": "Review",
                        "action_url": f"/debriefs/{d.id}",
                        "actionable": True,
                        "source": "Field Debrief",
                        "_due_sort": d.updated_at.date(),
                    }
                )

        from apps.debriefs.models import DailyDebriefAction

        my_actions = (
            DailyDebriefAction.objects.filter(owner_user_id=principal.user_id)
            .exclude(
                status__in=(DebriefActionStatus.RESOLVED, DebriefActionStatus.CLOSED)
            )
            .select_related("debrief")
        )
        for a in my_actions:
            out.append(
                {
                    "id": f"debrief-action-{a.id}",
                    "title": "Resolve Field Debrief Action",
                    "description": a.action,
                    "category": "Field Debrief",
                    "priority": a.priority
                    if a.priority in ("low", "medium", "high", "critical")
                    else "medium",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "warning"
                    if a.priority in ("high", "critical")
                    else "neutral",
                    "due_label": a.due_date.strftime("%d %b") if a.due_date else "—",
                    "due_tone": "danger"
                    if a.due_date and a.due_date < timezone.localdate()
                    else "neutral",
                    "linked": a.debrief.title,
                    "action_label": "Resolve",
                    "action_url": f"/debriefs/{a.debrief_id}",
                    "actionable": True,
                    "source": "Field Debrief",
                    "_due_sort": a.due_date or a.updated_at.date(),
                }
            )

        if role in ("Program Lead", "CountryDirector", "Admin"):
            pending_recommendations = FieldDebriefService.scoped_queryset(
                principal, {}
            ).filter(recommendation_status=RecommendationStatus.PROPOSED)
            for d in pending_recommendations:
                out.append(
                    {
                        "id": f"debrief-recommendation-{d.id}",
                        "title": "Decide Debrief Recommendation",
                        "description": f"“{d.title}” recommends {d.get_recommended_next_activity_type_display() or 'a follow-up'} — accept or reject.",
                        "category": "Field Debrief",
                        "priority": "medium",
                        "status_key": "waiting_me",
                        "status_label": "Waiting on Me",
                        "status_tone": "neutral",
                        "due_label": "—",
                        "due_tone": "neutral",
                        "linked": d.title,
                        "action_label": "Decide",
                        "action_url": f"/debriefs/{d.id}",
                        "actionable": True,
                        "source": "Field Debrief",
                        "_due_sort": d.updated_at.date(),
                    }
                )

        open_support_requests = DailyDebriefSupportRequest.objects.filter(
            status="open",
            requested_from_role=role,
            debrief__in=FieldDebriefService.scoped_queryset(principal, {}),
        ).select_related("debrief")
        for s in open_support_requests:
            out.append(
                {
                    "id": f"debrief-support-{s.id}",
                    "title": "Respond to Support Request",
                    "description": f"{s.get_support_type_display()} requested on “{s.debrief.title}”.",
                    "category": "Field Debrief",
                    "priority": "medium",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "neutral",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": s.debrief.title,
                    "action_label": "Respond",
                    "action_url": f"/debriefs/{s.debrief_id}",
                    "actionable": True,
                    "source": "Field Debrief",
                    "_due_sort": s.updated_at.date(),
                }
            )

        restricted_incidents = (
            FieldDebriefService.scoped_queryset(principal, {})
            .filter(
                is_restricted_incident=True,
                status=DebriefStatus.RESTRICTED_INCIDENT,
            )
            .exclude(
                actions__status__in=(
                    DebriefActionStatus.OPEN,
                    DebriefActionStatus.ASSIGNED,
                    DebriefActionStatus.IN_PROGRESS,
                )
            )
        )
        for d in restricted_incidents:
            routed_roles = RESTRICTED_ROUTING.get(d.restricted_incident_category, ())
            if role != "Admin" and role not in routed_roles:
                continue
            out.append(
                {
                    "id": f"debrief-restricted-{d.id}",
                    "title": "Review Restricted Incident",
                    "description": f"“{d.title}” is a restricted incident ({d.get_restricted_incident_category_display()}) awaiting first-touch review.",
                    "category": "Field Debrief",
                    "priority": "critical",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "danger",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": d.title,
                    "action_label": "Review",
                    "action_url": f"/debriefs/{d.id}",
                    "actionable": True,
                    "source": "Field Debrief",
                    "_due_sort": d.updated_at.date(),
                }
            )
        return out
    except Exception:  # noqa: BLE001 — Field Debrief To-Dos must never break the queue
        return []


def _business_transformation_todos(principal, role, today):
    """Derived Uganda portfolio actions; the underlying state closes each task."""

    from datetime import timedelta

    from apps.business_transformation import services as bt_services
    from apps.business_transformation import lending_impact
    from apps.business_transformation.models import (
        DISBURSED_LOAN_STATUSES,
        EnrolmentSnapshot,
        ImpactEvidenceStatus,
        IAValidationStatus,
        LoanPurposeProposal,
        LoanPurposeProposalStatus,
        LoanUseFinding,
        LoanUseResult,
        LoanVerificationRequirement,
        PortfolioDataException,
        PortfolioSubmission,
        PortfolioSubmissionStatus,
        RepaymentSnapshot,
        SalesforceStatus,
        VerificationRequirementStatus,
    )
    from apps.core.rbac import EdifyRole

    out = []
    if role == EdifyRole.BUSINESS_TRANSFORMATION_OFFICER.value:
        pending = (
            bt_services.scoped_loans(principal)
            .filter(salesforce_status=SalesforceStatus.PENDING)
            .select_related("school", "mfi", "purpose")
            .order_by("submitted_at", "created_at")[:40]
        )
        for loan in pending:
            submitted = (
                loan.submitted_at.date()
                if loan.submitted_at
                else loan.created_at.date()
            )
            due = submitted + timedelta(days=3)
            age = max((today - submitted).days, 0)
            if today > due + timedelta(days=7):
                priority = "critical"
            elif today > due:
                priority = "high"
            elif today >= due - timedelta(days=1):
                priority = "high"
            else:
                priority = "medium"
            overdue = today > due
            out.append(
                {
                    "id": f"bt-salesforce-{loan.id}",
                    "title": "Confirm loan in Salesforce",
                    "description": (
                        f"{loan.school.name} · {loan.mfi.name} · "
                        f"UGX {loan.disbursed_amount or loan.approved_amount or 0:,.0f}"
                    ),
                    "category": "Business Transformation",
                    "priority": priority,
                    "status_key": "overdue" if overdue else "waiting_me",
                    "status_label": "Overdue" if overdue else "Waiting on Me",
                    "status_tone": "danger" if overdue else "info",
                    "due_label": "Overdue" if overdue else due.strftime("%b %-d"),
                    "due_tone": "danger" if overdue else "info",
                    "linked": f"{loan.mfi.name} · {loan.purpose.label} · {age} days old",
                    "action_label": "Complete",
                    "action_url": f"/loans?open={loan.id}#loan-register-title",
                    "actionable": True,
                    "source": "MFI loan submission",
                    "_due_sort": due,
                }
            )

    if role == EdifyRole.IMPACT_ASSESSMENT.value:
        visible_loan_ids = bt_services.scoped_loans(principal).values("id")
        for loan in (
            bt_services.scoped_loans(principal)
            .filter(
                salesforce_status=SalesforceStatus.CONFIRMED,
                ia_validation_status=IAValidationStatus.PENDING,
            )
            .select_related("school", "mfi")
            .order_by("salesforce_confirmed_at")[:40]
        ):
            out.append(
                {
                    "id": f"bt-ia-{loan.id}",
                    "title": "Validate loan programme record",
                    "description": f"{loan.school.name} · {loan.mfi.name} · {loan.salesforce_loan_id}",
                    "category": "Business Transformation",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "—",
                    "due_tone": "neutral",
                    "linked": f"{loan.school.name} · {loan.external_loan_reference}",
                    "action_label": "Validate",
                    "action_url": f"/loans?open={loan.id}#loan-register-title",
                    "actionable": True,
                    "source": "Salesforce confirmation",
                    "_due_sort": (
                        loan.salesforce_confirmed_at.date()
                        if loan.salesforce_confirmed_at
                        else today
                    ),
                }
            )

        # Submitted evidence remains an IA action until IA records the result.
        for requirement in (
            LoanVerificationRequirement.objects.filter(
                loan_id__in=visible_loan_ids,
                status=VerificationRequirementStatus.AWAITING_VERIFICATION,
            )
            .select_related("loan__school", "loan__mfi")
            .order_by("due_date")[:30]
        ):
            out.append(
                {
                    "id": f"bt-use-evidence-{requirement.id}",
                    "title": "Review Loan-Use Evidence",
                    "description": f"{requirement.loan.school.name} · evidence is ready for IA review.",
                    "category": "Business Transformation",
                    "priority": "critical" if requirement.due_date < today else "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "Overdue"
                    if requirement.due_date < today
                    else requirement.due_date.strftime("%b %-d"),
                    "due_tone": "danger" if requirement.due_date < today else "warning",
                    "linked": f"{requirement.loan.school.name} · {requirement.loan.mfi.name}",
                    "action_label": "Review",
                    "action_url": f"/loans?open={requirement.loan_id}#loan-register-title",
                    "actionable": True,
                    "source": "Loan-use evidence",
                    "_due_sort": requirement.due_date,
                }
            )

        # Loan impact conclusions are prepared by Business Transformation and
        # verified by Impact Assessment; their Prepare / Verify / Returned rows
        # come from apps.impact.learning_todos (IA review, 2026-09-13).

        for snapshot in (
            EnrolmentSnapshot.objects.filter(
                loan_id__in=visible_loan_ids,
                status=ImpactEvidenceStatus.REPORTED,
            )
            .select_related("loan__school", "loan__mfi")
            .order_by("as_of_date")[:30]
        ):
            governed = snapshot.loan.school.enrollment or 0
            variance = abs(snapshot.learner_count - governed)
            if governed and variance <= max(10, int(governed * 0.1)):
                continue
            out.append(
                {
                    "id": f"bt-enrolment-{snapshot.id}",
                    "title": "Resolve Enrolment Data Issue",
                    "description": f"{snapshot.loan.school.name} · reported enrolment needs IA reconciliation.",
                    "category": "Business Transformation",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "Today",
                    "due_tone": "warning",
                    "linked": f"{snapshot.loan.school.name} · {snapshot.as_of_date:%b %-d}",
                    "action_label": "Reconcile",
                    "action_url": f"/loans?open={snapshot.loan_id}#loan-register-title",
                    "actionable": True,
                    "source": "Enrolment evidence",
                    "_due_sort": snapshot.as_of_date,
                }
            )

    if role in BT_VERIFICATION_SCHEDULING_ROLES:
        loan_ids = bt_services.scoped_loans(principal).values("id")
        requirements = (
            LoanVerificationRequirement.objects.filter(
                loan_id__in=loan_ids,
                activity__isnull=True,
                status__in=[
                    VerificationRequirementStatus.NEEDS_SCHEDULING,
                    VerificationRequirementStatus.OVERDUE,
                ],
            )
            .select_related("loan__school", "loan__mfi")
            .order_by("due_date")[:30]
        )
        for requirement in requirements:
            overdue = requirement.due_date < today
            out.append(
                {
                    "id": f"bt-verification-{requirement.id}",
                    "title": "Schedule Loan-Use Verification",
                    "description": (
                        f"{requirement.loan.school.name} needs a governed "
                        f"post-disbursement verification visit."
                    ),
                    "category": "Business Transformation",
                    "priority": "critical" if overdue else "high",
                    "status_key": "overdue" if overdue else "waiting_me",
                    "status_label": "Overdue" if overdue else "Waiting on Me",
                    "status_tone": "danger" if overdue else "info",
                    "due_label": (
                        "Overdue"
                        if overdue
                        else requirement.due_date.strftime("%b %-d")
                    ),
                    "due_tone": "danger" if overdue else "info",
                    "linked": f"{requirement.loan.school.name} · {requirement.loan.mfi.name}",
                    "action_label": "Plan Visit",
                    "action_url": (
                        f"/schools/{requirement.loan.school.school_id}#school-bt-title"
                    ),
                    "actionable": True,
                    "source": "Business Transformation",
                    "_due_sort": requirement.due_date,
                }
            )

    if role in {
        EdifyRole.CCEO.value,
        EdifyRole.COUNTRY_PROGRAM_LEAD.value,
    }:
        loans = lending_impact.scoped_impact_loans(principal)
        if role == EdifyRole.COUNTRY_PROGRAM_LEAD.value:
            # The verification visit is the school owner's to plan. A lead's
            # impact reach spans the team's schools, but only their own are
            # theirs to visit (2026-09-13); an officer's school stays on the
            # officer's queue, and the row opens the school profile the lead
            # can reach rather than a workspace they no longer hold.
            loans = loans.filter(
                school_id__in=resolve_user_scope(principal).own_school_ids
            )
        for requirement in (
            LoanVerificationRequirement.objects.filter(
                loan_id__in=loans.values("id"),
                activity__isnull=True,
                status__in=[
                    VerificationRequirementStatus.NEEDS_SCHEDULING,
                    VerificationRequirementStatus.OVERDUE,
                ],
            )
            .select_related("loan__school")
            .order_by("due_date")[:30]
        ):
            overdue = requirement.due_date < today
            out.append(
                {
                    "id": f"bt-field-verification-{requirement.id}",
                    "title": "Complete Loan-Use Verification",
                    "description": f"{requirement.loan.school.name} needs a verification visit.",
                    "category": "Business Transformation",
                    "priority": "critical" if overdue else "high",
                    "status_key": "overdue" if overdue else "waiting_me",
                    "status_label": "Overdue" if overdue else "Waiting on Me",
                    "status_tone": "danger" if overdue else "info",
                    "due_label": "Overdue"
                    if overdue
                    else requirement.due_date.strftime("%b %-d"),
                    "due_tone": "danger" if overdue else "warning",
                    "linked": requirement.loan.school.name,
                    "action_label": "Plan Visit",
                    "action_url": f"/schools/{requirement.loan.school.school_id}#school-bt-title",
                    "actionable": True,
                    "source": "Loan-use schedule",
                    "_due_sort": requirement.due_date,
                }
            )
    if role in {
        EdifyRole.BUSINESS_TRANSFORMATION_OFFICER.value,
        EdifyRole.COUNTRY_DIRECTOR.value,
    }:
        visible_ids = bt_services.scoped_loans(principal).values("id")
        risky_snapshots = (
            RepaymentSnapshot.objects.filter(
                loan_id__in=visible_ids,
                status__in=BT_REPAYMENT_RISK_STATUSES,
            )
            .select_related("loan__school", "loan__mfi")
            .order_by("loan_id", "-as_of_date")
        )
        seen_loans = set()
        for snapshot in risky_snapshots:
            if snapshot.loan_id in seen_loans or len(seen_loans) >= 30:
                continue
            seen_loans.add(snapshot.loan_id)
            out.append(
                {
                    "id": f"bt-arrears-{snapshot.loan_id}",
                    "title": "Review Repayment Risk",
                    "description": f"{snapshot.loan.school.name} · {snapshot.days_in_arrears} days in arrears.",
                    "category": "Business Transformation",
                    "priority": "critical" if snapshot.days_in_arrears > 90 else "high",
                    "status_key": "overdue",
                    "status_label": "Overdue",
                    "status_tone": "danger",
                    "due_label": "Now",
                    "due_tone": "danger",
                    "linked": f"{snapshot.loan.mfi.name} · repayment risk",
                    "action_label": "Review",
                    "action_url": f"/loans?open={snapshot.loan_id}#loan-register-title",
                    "actionable": True,
                    "source": "Repayment monitoring",
                    "_due_sort": snapshot.as_of_date,
                }
            )

        concern_findings = [
            value
            for value in LoanUseFinding.values
            if value != LoanUseFinding.FULLY_APPROVED
        ]
        for result in (
            LoanUseResult.objects.filter(
                requirement__loan_id__in=visible_ids,
                finding__in=concern_findings,
                concern_reviewed_at__isnull=True,
            )
            .select_related("requirement__loan__school", "requirement__loan__mfi")
            .order_by("-created_at")[:30]
        ):
            loan = result.requirement.loan
            out.append(
                {
                    "id": f"bt-use-concern-{result.id}",
                    "title": "Review Loan-Use Concern",
                    "description": f"{loan.school.name} · {result.get_finding_display()}.",
                    "category": "Business Transformation",
                    "priority": "critical"
                    if result.finding == LoanUseFinding.POSSIBLE_DIVERSION
                    else "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "danger",
                    "due_label": "Now",
                    "due_tone": "danger",
                    "linked": f"{loan.mfi.name} · loan-use assurance",
                    "action_label": "Review",
                    "action_url": f"/loans?open={loan.id}#loan-register-title",
                    "actionable": True,
                    "source": "Loan-use verification",
                    "_due_sort": result.created_at.date(),
                }
            )

        from apps.geography.models import District

        uncovered = list(
            District.objects.annotate(
                # Operating schools: a closed school is not eligible for
                # financing and is on the Closed Schools page.
                eligible_count=models.Count(
                    "schools",
                    filter=Q(
                        schools__deleted_at__isnull=True,
                        schools__operational_status__in=BT_ELIGIBLE_SCHOOL_STATUSES,
                    ),
                    distinct=True,
                ),
                financed_count=models.Count(
                    "schools__mfi_loans",
                    filter=Q(
                        schools__deleted_at__isnull=True,
                        schools__mfi_loans__status__in=DISBURSED_LOAN_STATUSES,
                    ),
                    distinct=True,
                ),
            )
            .filter(eligible_count__gt=0, financed_count=0)
            .select_related("region")
            .order_by("region__name", "name")[:20]
        )
        # ONE item, not one per district. This produced a row per unfinanced
        # district — twenty of them, every one carrying the same title, the
        # same action label and the same destination. That is a single
        # decision ("the loan programme has not reached these districts")
        # rendered twenty times, and at that volume it was 74% of everything
        # the Country Director was asked to do: his oversight of Program
        # Leads, finance and budget sat underneath it, one item each.
        #
        # A country-level queue is a list of DECISIONS, not of rows matching
        # a condition. The districts are still named, in the description, so
        # nothing is lost by saying it once.
        if uncovered:
            names = ", ".join(d.name for d in uncovered[:6])
            if len(uncovered) > 6:
                names += f", and {len(uncovered) - 6} more"
            schools = sum(d.eligible_count for d in uncovered)
            out.append(
                {
                    "id": "bt-geography-gap",
                    "title": "Review Geographic Financing Gap",
                    "description": (
                        f"{len(uncovered)} district"
                        f"{'' if len(uncovered) == 1 else 's'} have eligible "
                        f"schools but no confirmed financing: {names}."
                    ),
                    "category": "Business Transformation",
                    "priority": "medium",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "This month",
                    "due_tone": "neutral",
                    "linked": f"{schools:,} eligible schools",
                    "action_label": "Review coverage",
                    "action_url": "/business-transformation",
                    "actionable": True,
                    "source": "Geographic equity",
                    "_due_sort": today,
                }
            )

    if role == EdifyRole.BUSINESS_TRANSFORMATION_OFFICER.value:
        for proposal in LoanPurposeProposal.objects.filter(
            status=LoanPurposeProposalStatus.REQUESTED
        ).order_by("created_at")[:30]:
            out.append(
                {
                    "id": f"bt-purpose-{proposal.id}",
                    "title": "Review New Loan Purpose",
                    "description": proposal.proposed_label,
                    "category": "Business Transformation",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "Today",
                    "due_tone": "warning",
                    "linked": proposal.proposed_code,
                    "action_label": "Review",
                    "action_url": "/business-transformation",
                    "actionable": True,
                    "source": "MFI purpose request",
                    "_due_sort": proposal.created_at.date(),
                }
            )
    if role in {
        EdifyRole.MFI_PARTNER_ADMIN.value,
        EdifyRole.MFI_LOAN_OFFICER.value,
    }:
        returned = (
            bt_services.scoped_loans(principal)
            .filter(salesforce_status=SalesforceStatus.RETURNED)
            .select_related("school", "mfi")
            .order_by("salesforce_returned_at")[:30]
        )
        for loan in returned:
            out.append(
                {
                    "id": f"bt-returned-{loan.id}",
                    "title": "Correct returned loan record",
                    "description": f"{loan.school.name} · {loan.get_salesforce_return_reason_display() if hasattr(loan, 'get_salesforce_return_reason_display') else loan.salesforce_return_reason.replace('_', ' ').title()}",
                    "category": "Business Transformation",
                    "priority": "high",
                    "status_key": "returned",
                    "status_label": "Returned",
                    "status_tone": "danger",
                    "due_label": "Today",
                    "due_tone": "warning",
                    "linked": f"{loan.school.name} · {loan.external_loan_reference}",
                    "action_label": "Correct",
                    "action_url": "/loans#loan-record-title",
                    "actionable": True,
                    "source": "Salesforce confirmation",
                    "_due_sort": today,
                }
            )
        stale_before = today - timedelta(days=31)
        stale = (
            bt_services.scoped_loans(principal)
            .filter(status__in=DISBURSED_LOAN_STATUSES)
            .filter(
                Q(last_repayment_data_date__isnull=True)
                | Q(last_repayment_data_date__lt=stale_before)
            )
            .order_by("last_repayment_data_date", "disbursement_date")[:30]
        )
        for loan in stale:
            out.append(
                {
                    "id": f"bt-repayment-{loan.id}",
                    "title": "Update Repayment Data",
                    "description": f"{loan.school.name} has no current monthly repayment snapshot.",
                    "category": "Business Transformation",
                    "priority": "high",
                    "status_key": "waiting_me",
                    "status_label": "Waiting on Me",
                    "status_tone": "info",
                    "due_label": "Overdue",
                    "due_tone": "danger",
                    "linked": f"{loan.school.name} · {loan.external_loan_reference}",
                    "action_label": "Update",
                    "action_url": "/business-transformation",
                    "actionable": True,
                    "source": "Business Transformation",
                    "_due_sort": loan.last_repayment_data_date
                    or loan.disbursement_date
                    or date.min,
                }
            )
        mfi_ids = bt_services._mfi_ids_for(principal)
        errored_submissions = PortfolioSubmission.objects.filter(
            mfi_id__in=mfi_ids,
            status=PortfolioSubmissionStatus.NEEDS_CORRECTION,
        ).order_by("reporting_month")[:30]
        for submission in errored_submissions:
            error_count = PortfolioDataException.objects.filter(
                submission=submission, status="open"
            ).count()
            out.append(
                {
                    "id": f"bt-portfolio-errors-{submission.id}",
                    "title": "Resolve Portfolio Errors",
                    "description": f"{error_count} row-level issue(s) block certification.",
                    "category": "Business Transformation",
                    "priority": "high",
                    "status_key": "returned",
                    "status_label": "Needs Correction",
                    "status_tone": "danger",
                    "due_label": "Today",
                    "due_tone": "warning",
                    "linked": submission.reporting_month.strftime("%B %Y"),
                    "action_label": "Correct",
                    "action_url": "/business-transformation",
                    "actionable": True,
                    "source": "Portfolio import validation",
                    "_due_sort": submission.reporting_month,
                }
            )
        if role == EdifyRole.MFI_PARTNER_ADMIN.value:
            month_start = today.replace(day=1)
            reporting_month = (month_start - timedelta(days=1)).replace(day=1)
            due = month_start + timedelta(days=9)
            for mfi_id in mfi_ids:
                if PortfolioSubmission.objects.filter(
                    mfi_id=mfi_id,
                    reporting_month=reporting_month,
                    status=PortfolioSubmissionStatus.CERTIFIED,
                ).exists():
                    continue
                overdue = today > due
                out.append(
                    {
                        "id": f"bt-monthly-return-{mfi_id}-{reporting_month:%Y%m}",
                        "title": (
                            "Complete Overdue Return"
                            if overdue
                            else "Submit Monthly Portfolio Return"
                        ),
                        "description": f"The {reporting_month:%B %Y} lending return is not certified.",
                        "category": "Business Transformation",
                        "priority": "critical" if overdue else "high",
                        "status_key": "overdue" if overdue else "waiting_me",
                        "status_label": "Overdue" if overdue else "Waiting on Me",
                        "status_tone": "danger" if overdue else "info",
                        "due_label": "Overdue" if overdue else due.strftime("%b %-d"),
                        "due_tone": "danger" if overdue else "warning",
                        "linked": reporting_month.strftime("%B %Y"),
                        "action_label": "Submit",
                        "action_url": "/business-transformation",
                        "actionable": True,
                        "source": "Monthly lending return",
                        "_due_sort": due,
                    }
                )
    return out


# ── The Programme Lead's queue, grouped by responsibility (2026-09-13) ──────
# The role description names five responsibilities, and the sidebar groups
# the lead's pages under them. A lead's rows from this module carry the group
# of the page they open, so the To-Do category filter reads as the role does;
# the lead's own field work keeps its execution categories. Builders in
# MODULE_TODO_BUILDERS set their own category from the same vocabulary.
PL_RESPONSIBILITY_CATEGORIES = (
    "Strategic Direction",
    "Team Leadership",
    "Performance & Coaching",
    "Programme Implementation",
    "Collaboration",
    "Finance & Budget",
)
_PL_CATEGORY_BY_PREFIX: tuple[tuple[str, str], ...] = (
    ("wfr-appr-", "Finance & Budget"),
    ("adv-plakt-", "Finance & Budget"),
    ("plrev-", "Programme Implementation"),
    ("pl-analytics-", "Programme Implementation"),
    ("core-team-", "Programme Implementation"),
    ("team-sfid-backlog", "Programme Implementation"),
    ("leave-", "Team Leadership"),
    ("debrief-escalated-", "Team Leadership"),
    ("debrief-recommendation-", "Team Leadership"),
    ("debrief-support-", "Team Leadership"),
    ("debrief-restricted-", "Team Leadership"),
    ("team-risk-", "Performance & Coaching"),
    ("team-catchup-queue", "Performance & Coaching"),
    ("pd-review-", "Performance & Coaching"),
    ("cdflag-", "Collaboration"),
    # The Country Director's planning follow-ups: the lead following up
    # with their officer on a planning gap.
    ("cpofu-", "Team Leadership"),
    ("cce-feedback-", "Collaboration"),
    ("visitreq-", "Collaboration"),
    # A partner invoice is confirmed in Fund Approvals, a Finance & Budget page.
    ("pinv-", "Finance & Budget"),
)
# The lead's own field chores: work they carry as a planner and staff member,
# not a handoff from the team or a collaborator. Everything else a lead sees
# is a leadership handoff (see is_leadership_handoff).
_FIELD_CHORE_PREFIXES = (
    "act-",
    "tact-",
    "sch-",
    "core-slot-",
    "core-returned-",
    "route-",
    "target-",
    "wfr-",
    "wfrreceipt-",
    "frmonth-",
    "frreceipt-",
    "pd-own-",
    "debrief-clarify-",
    "debrief-action-",
    "xw-",
    "pdelay-",
    "pret-",
    "psa-",
    "bt-",
)


def pl_responsibility_for(todo: dict) -> str | None:
    """The responsibility group a Programme Lead's row belongs to, or None
    for the lead's own field work and for rows this module did not build."""
    row_id = str(todo.get("id") or "")
    for prefix, category in _PL_CATEGORY_BY_PREFIX:
        if row_id.startswith(prefix):
            return category
    return None


def is_leadership_handoff(todo: dict) -> bool:
    """Whether a row is a handoff the lead decides rather than their own field
    chore: a responsibility row, or any row outside the field-chore families
    (the module builders' coaching, reviews, guidance and escalations)."""
    if todo.get("category") in PL_RESPONSIBILITY_CATEGORIES:
        return True
    if pl_responsibility_for(todo):
        return True
    row_id = str(todo.get("id") or "")
    return not row_id.startswith(_FIELD_CHORE_PREFIXES)


def get_todos(principal) -> dict:
    """The full derived To-Do queue for a principal, sorted by priority then due."""
    from apps.core.request_cache import scoped

    with scoped():
        return _get_todos(principal)


# To-Do builders that live beside the records they read (Program Lead
# alignment, 2026-09-13). Each entry is "module.path:function" with the
# signature fn(principal, role, today) -> list[dict] in this queue's row
# shape; like every source here, one failing builder never breaks the queue.
MODULE_TODO_BUILDERS: tuple[str, ...] = (
    # ── PL alignment · T ──
    "apps.flags.escalation_todos:pl_escalation_todos",
    # ── end T ──
    # ── Staff Activity Log (owner, 2026-09-29) ──
    "apps.staff_activity.todos:follow_up_todos",
    # ── PL alignment · C1 ──
    "apps.cce_leadership.todos:coaching_todos",
    # ── end C1 ──
    # ── PL alignment · C2 ──
    "apps.hr.review_todos:reviewer_todos",
    # ── end C2 ──
    # ── PL alignment · P1 ──
    # ── end P1 ──
    # ── PL alignment · P2 ──
    # ── end P2 ──
    # ── PL alignment · S1 ──
    "apps.hr.distribution_todos:distribution_todos",
    "apps.cce_leadership.guidance_todos:guidance_todos",
    # ── end S1 ──
    # ── PL alignment · S2 ──
    "apps.partners.engagement_todos:partner_engagement_todos",
    # ── end S2 ──
    # ── IA review · IA-N ──
    "apps.activities.ia_todos:ia_queue_todos",
    # ── end IA-N ──
    # ── IA review · IA-F ──
    "apps.impact.framework_todos:framework_todos",
    # ── end IA-F ──
    # ── IA review · IA-C ──
    "apps.ssa.collection_todos:collection_todos",
    # ── end IA-C ──
    # ── IA review · IA-P ──
    "apps.impact.evidence_todos:evidence_todos",
    # ── end IA-P ──
    # ── IA review · IA-L ──
    "apps.impact.learning_todos:learning_todos",
    # ── end IA-L ──
    # ── IA review · IA-R ──
    "apps.impact.report_todos:report_todos",
    # ── end IA-R ──
    # ── Owner brief 2026-09-15 ──
    "apps.partners.user_setup_todos:partner_user_setup_todos",
    "apps.planning.fy_todos:fy_planning_todos",
    "apps.planning.coverage_todos:missing_training_todos",
    "apps.projects.portfolio_todos:project_school_planning_todos",
    # ── end brief 2026-09-15 ──
    # Country Planning Oversight: the Country Director's "Follow Up with PL".
    "apps.planning.country_oversight.todos:followup_todos",
    # Cluster Management (owner brief, 2026-10-08): a cluster's schools that
    # have missed three or more sessions in a row, for the officer who holds it.
    "apps.clusters.followups:attendance_todos",
)


def _module_todos(principal, role, today) -> list[dict]:
    from importlib import import_module

    out: list[dict] = []
    for path in MODULE_TODO_BUILDERS:
        module_name, _, attr = path.partition(":")
        try:
            builder = getattr(import_module(module_name), attr)
            out += builder(principal, role, today) or []
        except Exception:  # noqa: BLE001 - one source never breaks the queue
            logger.exception("To-Do builder %s failed", path)
    return out


def _get_todos(principal) -> dict:
    role = getattr(principal, "active_role", None)
    scope = resolve_user_scope(principal)
    today = timezone.localdate()
    fy = get_operational_fy()

    todos = []
    todos += _activity_todos(principal, scope, today, fy)
    # Delegated urgent-school issues. Ahead of the rest because a school
    # someone escalated to you by name outranks routine queue work.
    todos += _school_action_todos(principal)
    todos += _pl_review_todos(principal, role)
    todos += _visit_request_todos(principal)
    todos += _partner_delay_todos(principal, scope, today)
    todos += _partner_assignment_todos(principal, scope, today)
    todos += _partner_invoice_todos(principal, role)
    todos += _project_ssa_todos(principal, role, today)
    todos += _extra_work_todos(principal, role, today)
    todos += _hr_exception_todos(principal, role, today)
    todos += _returned_assignment_todos(principal, scope, today)
    todos += _fund_request_todos(principal, role)
    todos += _school_quality_todos(scope)
    todos += _ia_todos(principal, role)
    todos += _leave_todos(principal, role)
    todos += _accountant_todos(principal, role)
    todos += _country_budget_todos(principal, role)
    todos += _cost_catalogue_todos(principal, role)
    todos += _escalation_todos(principal, role)
    todos += _cd_flag_todos(principal, role)
    todos += _pl_analytics_todos(principal, role)
    todos += _cd_analytics_todos(principal, role)
    todos += _route_todos(principal, role)
    todos += _my_target_todos(principal, role)
    todos += _team_target_todos(principal, role)
    todos += _core_school_todos(principal, role)
    todos += _rvp_todos(principal, role)
    todos += _strategy_note_todos(principal, role)
    todos += _cce_leadership_todos(principal, role, today)
    todos += _pd_todos(principal, role)
    todos += _field_debrief_todos(principal, role)
    todos += _business_transformation_todos(principal, role, today)
    todos += _module_todos(principal, role, today)

    if role == "Program Lead":
        for t in todos:
            t["category"] = pl_responsibility_for(t) or t["category"]

    # A task is only listed for someone its link lets in (visual test,
    # 2026-09-14): a partner's queue offered Schedule SSA Visit, Clusters and
    # the school directory, each a page that refuses the role. Work whose
    # page the person cannot open is someone else's to do.
    from types import SimpleNamespace

    from apps.core.permissions import can_open_url

    # Page gates read only the active role. The queue is always built for a
    # signed-in principal, and callers pass the minimal principal shape
    # (user_id, active_role), which need not carry is_authenticated.
    viewer = SimpleNamespace(is_authenticated=True, active_role=role)
    todos = [
        t
        for t in todos
        if not t.get("action_url") or can_open_url(viewer, t["action_url"])
    ]

    todos.sort(key=lambda t: (PRIORITY_ORDER.get(t["priority"], 9), t["_due_sort"]))
    for t in todos:
        t["priority_label"] = PRIORITY_LABEL.get(t["priority"], "—")

    counts = {
        "critical": sum(1 for t in todos if t["priority"] == "critical"),
        "due_today": sum(1 for t in todos if t["status_key"] == "due_today"),
        "waiting_me": sum(
            1 for t in todos if t["actionable"] and t["status_key"] != "blocked"
        ),
        "blocked": sum(1 for t in todos if t["status_key"] == "blocked"),
        "overdue": sum(1 for t in todos if t["status_key"] == "overdue"),
        "total": len(todos),
    }
    category_counts: dict[str, int] = {}
    for t in todos:
        category_counts[t["category"]] = category_counts.get(t["category"], 0) + 1

    return {
        "todos": todos,
        "counts": counts,
        "categories": sorted(category_counts.items()),
        "total": len(todos),
    }


def todo_snapshot_key(principal) -> str:
    """The cache key of `principal`'s queue snapshot for today, so a decision
    taken elsewhere (apps.command_center.today_actions) can drop it."""
    role_key = hashlib.sha256(
        str(getattr(principal, "active_role", "")).encode()
    ).hexdigest()[:12]
    return (
        f"todo-snapshot:v1:{principal.id}:{role_key}:{timezone.localdate().isoformat()}"
    )


def get_cached_todos(principal) -> dict:
    """Short-lived shared snapshot for the three read-only queue surfaces.

    Domain services keep calling ``get_todos`` directly when they require
    immediate post-mutation truth. Page navigation uses this wrapper so
    Dashboard → Today → To-Do does not derive the same queue three times in a
    few seconds.
    """

    return stampede_safe_get_or_compute(
        todo_snapshot_key(principal),
        lambda: get_todos(principal),
        timeout=settings.TODO_SNAPSHOT_CACHE_SECONDS,
    )
