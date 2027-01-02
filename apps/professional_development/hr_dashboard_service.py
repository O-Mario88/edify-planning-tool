"""HRPDDashboardService — the HR-facing Professional Development command
center (§16 of the PD mandate).

Read-mostly aggregation over ProfessionalDevelopmentRequest +
ProfessionalDevelopmentAllocation — everything here is derived live, exactly
like the employee-facing StaffPDService it sits beside. The one write path
("Adjust Allocation") edits a PDRoleAllocation template and, on request,
bulk-applies it to individual staff `ProfessionalDevelopmentAllocation` rows;
it never touches balances directly.

Scope is resolved from the principal's role — HR/Admin see every country
(the Country filter narrows further); CountryDirector is locked to their own
country; Program Lead is locked to their supervised staff (their team). This
matches the page's existing PAGE_PERMISSIONS grant (HR, PL, CD, Admin) — no
role sees PD data outside these bounds.
"""

from __future__ import annotations

from apps.core.metrics import render_precomputed_metric_item

from datetime import date

from django.utils import timezone

from apps.core.fy import fy_options, get_operational_fy

from apps.professional_development.models import (
    COMMITTED_STATUSES,
    FUNDED_TYPES,
    PDStatus,
    PDRoleAllocation,
    ProfessionalDevelopmentAllocation,
    ProfessionalDevelopmentCertificate,
    ProfessionalDevelopmentRequest,
)
from apps.schools.lifecycle_service import active_schools

PD_ELIGIBLE_ROLES = [
    ("CCEO", "CCEO"),
    ("Program Lead", "Program Lead"),
    ("CountryDirector", "Country Director"),
    ("RegionalVicePresident", "Regional VP"),
    ("RegionalProgramLead", "Regional Program Lead"),
    ("AssociateCountryDirector", "Associate Country Director"),
    ("BusinessTransformationOfficer", "Business Transformation Officer"),
    ("RegionalEducationTechnologyLead", "Regional EdTech Lead"),
    ("OnlineTrainingCoordinator", "Teacher Online Learning Manager"),
    ("ImpactAssessment", "IA Advisor"),
    ("Accountant", "Accountant"),
    ("HumanResources", "HR Officer"),
    ("ProjectCoordinator", "Project Coordinator"),
    ("Admin", "Admin"),
]
ROLE_LABELS = dict(PD_ELIGIBLE_ROLES)

NOT_STARTED_STATUSES = (
    PDStatus.SUBMITTED_TO_SUPERVISOR,
    PDStatus.SUBMITTED_TO_HR,
    PDStatus.PENDING_EXCEPTION,
    PDStatus.SUBMITTED_TO_CD,
    PDStatus.APPROVED_PENDING_FUNDING,
    PDStatus.APPROVED_UNFUNDED,
    PDStatus.DISBURSED,
    PDStatus.ENROLLMENT_PENDING,
)
IN_PROGRESS_STATUSES = (PDStatus.ENROLLMENT_CONFIRMED, PDStatus.IN_PROGRESS)
PENDING_CERT_STATUSES = (PDStatus.ENDED, PDStatus.MARKED_COMPLETE)
EMPLOYEE_DONE_STATUSES = (
    PDStatus.CERTIFICATE_UPLOADED,
    PDStatus.BAMBOOHR_CONFIRMED,
    PDStatus.ACCOUNTABILITY_SUBMITTED,
    PDStatus.ACCOUNTABILITY_CLEARED,
    PDStatus.AWAITING_HR_SIGNOFF,
)
SIGNED_OFF_STATUSES = (PDStatus.COMPLETED_CLOSED,)
INACTIVE_STATUSES = (
    PDStatus.RETURNED_BY_SUPERVISOR,
    PDStatus.RETURNED_BY_HR,
    PDStatus.REJECTED,
    PDStatus.CANCELLED,
    PDStatus.DEFERRED,
    PDStatus.WITHDRAWN,
)
PENDING_ACCOUNTABILITY_STATUSES = (
    PDStatus.BAMBOOHR_CONFIRMED,
    PDStatus.ACCOUNTABILITY_SUBMITTED,
)

STATUS_BUCKET_OPTIONS = [
    ("not_started", "Not Started"),
    ("in_progress", "In Progress"),
    ("pending_certificate", "Pending Certificate"),
    ("completed", "Completed"),
    ("signed_off", "Signed Off"),
    ("inactive", "Inactive / Returned"),
]
REMINDER_OPTIONS = [("due", "Due Soon"), ("overdue", "Overdue")]


# ── Table 2b: the Staff Development Fund, person by person ──────────────────
FUND_NOT_APPLIED = "not_applied"
FUND_APPLIED = "applied"
FUND_PROCESSING = "processing"
FUND_IN_PROGRESS = "in_progress"
FUND_COMPLETED = "completed"
FUND_STATUS_LABELS = {
    FUND_NOT_APPLIED: "Not Applied",
    FUND_APPLIED: "Applied",
    FUND_PROCESSING: "Being Processed",
    FUND_IN_PROGRESS: "In Progress",
    FUND_COMPLETED: "Completed",
}
#: Not Applied first: they are who the table is for.
FUND_STATUS_ORDER = {key: index for index, key in enumerate(FUND_STATUS_LABELS)}
#: A request in one of these leaves its owner free to apply again.
NOT_APPLIED_REQUEST_STATUSES = (
    PDStatus.DRAFT,
    PDStatus.REJECTED,
    PDStatus.CANCELLED,
    PDStatus.WITHDRAWN,
)
#: With the manager, HR or the Country Director, or back with the employee.
FUND_APPLIED_STATUSES = (
    PDStatus.SUBMITTED_TO_SUPERVISOR,
    PDStatus.RETURNED_BY_SUPERVISOR,
    PDStatus.SUBMITTED_TO_HR,
    PDStatus.RETURNED_BY_HR,
    PDStatus.PENDING_EXCEPTION,
    PDStatus.SUBMITTED_TO_CD,
)
#: Authorized: with Accounting, or waiting for the employee to enroll.
FUND_PROCESSING_STATUSES = (
    PDStatus.APPROVED_PENDING_FUNDING,
    PDStatus.APPROVED_UNFUNDED,
    PDStatus.DISBURSED,
    PDStatus.ENROLLMENT_PENDING,
)
FUND_IN_PROGRESS_STATUSES = (
    PDStatus.ENROLLMENT_CONFIRMED,
    PDStatus.IN_PROGRESS,
    PDStatus.ENDED,
    PDStatus.DEFERRED,
)
#: The course is done; what is left is its paperwork.
FUND_COMPLETED_STATUSES = (
    PDStatus.MARKED_COMPLETE,
    PDStatus.CERTIFICATE_UPLOADED,
    PDStatus.BAMBOOHR_CONFIRMED,
    PDStatus.ACCOUNTABILITY_SUBMITTED,
    PDStatus.ACCOUNTABILITY_CLEARED,
    PDStatus.AWAITING_HR_SIGNOFF,
    PDStatus.COMPLETED_CLOSED,
)

CERT_ON_BAMBOOHR = "bamboohr"
CERT_UPLOADED = "uploaded"
CERT_AWAITING = "awaiting"
CERT_NONE = "none"
CERTIFICATE_STATUS_LABELS = {
    CERT_ON_BAMBOOHR: "Uploaded on BambooHR",
    CERT_UPLOADED: "Uploaded, not on BambooHR",
    CERT_AWAITING: "Awaiting Certificate",
    CERT_NONE: "No Certificate",
}
#: HR has confirmed the certificate is on BambooHR from this status on.
_ON_BAMBOOHR_STATUSES = (
    PDStatus.BAMBOOHR_CONFIRMED,
    PDStatus.ACCOUNTABILITY_SUBMITTED,
    PDStatus.ACCOUNTABILITY_CLEARED,
    PDStatus.AWAITING_HR_SIGNOFF,
    PDStatus.COMPLETED_CLOSED,
)


def fund_status(req) -> str:
    """Where a person's Staff Development Fund request is (table 2b)."""
    if req is None:
        return FUND_NOT_APPLIED
    if req.status in FUND_COMPLETED_STATUSES:
        return FUND_COMPLETED
    if req.status in FUND_IN_PROGRESS_STATUSES:
        return FUND_IN_PROGRESS
    if req.status in FUND_PROCESSING_STATUSES:
        return FUND_PROCESSING
    if req.status in FUND_APPLIED_STATUSES:
        return FUND_APPLIED
    return FUND_NOT_APPLIED


def certificate_status(req, certificate) -> str:
    """Where the course's certificate is: on BambooHR, uploaded to the
    platform and not yet confirmed on BambooHR, awaited (the course is under
    way or done and none is in), or none (no course yet, or none expected)."""
    if req is None:
        return CERT_NONE
    if req.bamboohr_uploaded or req.status in _ON_BAMBOOHR_STATUSES:
        return CERT_ON_BAMBOOHR
    if certificate is not None:
        return CERT_UPLOADED
    if req.certification_expected and req.status in (
        *FUND_IN_PROGRESS_STATUSES,
        *FUND_COMPLETED_STATUSES,
    ):
        return CERT_AWAITING
    return CERT_NONE


def _fund_reminder(status: str, certificate: str) -> dict | None:
    """The reminder the row's Action offers, or None: to apply, to upload
    the certificate, or to confirm it on BambooHR."""
    if status == FUND_NOT_APPLIED:
        return {"action": "send_apply_reminder", "label": "Remind to Apply"}
    if certificate == CERT_AWAITING:
        return {"action": "send_reminder", "label": "Remind: Certificate"}
    if certificate == CERT_UPLOADED:
        return {"action": "send_reminder", "label": "Remind: BambooHR"}
    if status in (FUND_PROCESSING, FUND_IN_PROGRESS):
        return {"action": "send_reminder", "label": "Send Reminder"}
    return None


def _bucket(status: str) -> str:
    if status in NOT_STARTED_STATUSES:
        return "not_started"
    if status in IN_PROGRESS_STATUSES:
        return "in_progress"
    if status in PENDING_CERT_STATUSES:
        return "pending_certificate"
    if status in EMPLOYEE_DONE_STATUSES:
        return "completed"
    if status in SIGNED_OFF_STATUSES:
        return "signed_off"
    return "inactive"


def _certificate_word(status: str) -> str:
    """Whether a course's certificate is in: only for a course finished. One
    refused, withdrawn or never sent has none to wait for."""
    if status in EMPLOYEE_DONE_STATUSES + SIGNED_OFF_STATUSES:
        return "Uploaded"
    return "—" if status in NOT_APPLIED_REQUEST_STATUSES else "Pending"


def _scoped_staff_ids(principal):
    """Resolve which StaffProfile ids this principal may see PD data for.
    Returns (queryset_of_ids_or_None, locked_country_or_None). None means
    "no staff-id restriction" (HR/Admin); locked_country pins the Country
    filter for CountryDirector."""
    from apps.accounts.models import StaffProfile

    role = getattr(principal, "active_role", "")
    if role == "Admin":
        return None, None
    if role == "HumanResources":
        # The Regional HR Director oversees the countries of their region.
        from apps.hr.reach import people_reach, scope_profiles

        reach = people_reach(principal)
        if reach.is_everything:
            return None, None
        return (
            list(
                scope_profiles(StaffProfile.objects.all(), reach).values_list(
                    "id", flat=True
                )
            ),
            None,
        )
    if role == "CountryDirector":
        sp = StaffProfile.objects.filter(user=principal).first()
        country = sp.country if sp else None
        ids = (
            list(
                StaffProfile.objects.filter(country=country).values_list(
                    "id", flat=True
                )
            )
            if country
            else []
        )
        return ids, country
    if role == "Program Lead":
        from apps.core.scoping import resolve_user_scope

        scope = resolve_user_scope(principal)
        return list(scope.supervised_staff_ids), None
    if role == "RegionalVicePresident":
        # The RVP had no PD oversight of any kind — excluded from the page and
        # scoped to nothing inside it — despite approving the CD's own PD and
        # owning the region's people investment. Scoped to its assigned
        # region(s) where geography is configured, deployment-wide otherwise,
        # matching how every other RVP surface now resolves.
        from apps.core.scoping import resolve_user_scope

        scope = resolve_user_scope(principal)
        if not scope.rvp_region_scoped:
            return None, None
        # StaffSchoolAssignment.school_id is a plain CharField, not an FK, so
        # the school's region cannot be reached by traversal — resolve the
        # region's schools first, then the staff assigned to them.
        from apps.accounts.models import StaffSchoolAssignment

        region_school_ids = list(
            active_schools()
            .filter(region_id__in=scope.region_ids)
            .values_list("id", flat=True)
        )
        if not region_school_ids:
            return [], None
        staff_ids = list(
            StaffSchoolAssignment.objects.filter(school_id__in=region_school_ids)
            .values_list("staff_id", flat=True)
            .distinct()
        )
        return staff_ids, None
    # Any other role reaching this view (shouldn't happen — permission-gated) sees nothing.
    return [], None


class HRPDDashboardService:
    @staticmethod
    def get_dashboard(principal, params: dict) -> dict:
        fy = (params.get("fy") or "").strip() or get_operational_fy()
        country_filter = (params.get("country") or "").strip()
        role_filter = (params.get("role") or "").strip()
        status_filter = (params.get("status") or "").strip()
        reminder_filter = (params.get("reminder") or "").strip()
        search = (params.get("q") or "").strip()
        page = max(1, int(params.get("page") or 1))

        from apps.accounts.models import StaffProfile

        scoped_ids, locked_country = _scoped_staff_ids(principal)
        country = locked_country or country_filter
        country_scope_qs = StaffProfile.objects.all()
        if scoped_ids is not None:
            country_scope_qs = country_scope_qs.filter(id__in=scoped_ids)
        country_options = sorted(
            c
            for c in country_scope_qs.values_list("country", flat=True).distinct()
            if c
        )

        alloc_qs = ProfessionalDevelopmentAllocation.objects.filter(fy=fy)
        req_qs = ProfessionalDevelopmentRequest.objects.filter(fy=fy).exclude(
            status=PDStatus.DRAFT
        )
        if scoped_ids is not None:
            alloc_qs = alloc_qs.filter(staff_id__in=scoped_ids)
            req_qs = req_qs.filter(staff_id__in=scoped_ids)
        if country:
            alloc_qs = alloc_qs.filter(country=country)
            req_qs = req_qs.filter(country=country)
        if role_filter:
            from apps.accounts.models import StaffProfile

            role_staff_ids = list(
                StaffProfile.objects.filter(user__active_role=role_filter).values_list(
                    "id", flat=True
                )
            )
            alloc_qs = alloc_qs.filter(staff_id__in=role_staff_ids)
            req_qs = req_qs.filter(staff_id__in=role_staff_ids)
        # A person's remaining allocation is a fact about them, not about the
        # current filter — so balances (and the who-hasn't-applied list) are
        # taken from the scope BEFORE the search box narrows the rows.
        balance_rows = list(req_qs.order_by("-updated_at"))
        if search:
            needle = search.casefold()
            all_rows = [
                r
                for r in balance_rows
                if needle in (r.staff_name or "").casefold()
                or needle in (r.course_name or "").casefold()
            ]
        else:
            all_rows = balance_rows
        today = date.today()

        # ── KPI strip (8) ────────────────────────────────────────────────────
        total_allocation = sum(a.annual_allocation for a in alloc_qs)
        committed = sum(
            r.requested_amount_cents for r in all_rows if r.status in COMMITTED_STATUSES
        )
        accounted = sum(r.accounted_amount or 0 for r in all_rows)
        staff_enrolled = len({r.staff_id for r in all_rows})
        courses_in_progress = sum(
            1 for r in all_rows if r.status in IN_PROGRESS_STATUSES
        )
        pending_certificate = sum(
            1 for r in all_rows if r.status in PENDING_CERT_STATUSES
        )
        pending_accountability = sum(
            1
            for r in all_rows
            if r.status in PENDING_ACCOUNTABILITY_STATUSES
            and r.funding_type in FUNDED_TYPES
        )
        signoff_pending = sum(
            1 for r in all_rows if r.status == PDStatus.AWAITING_HR_SIGNOFF
        )
        currency = alloc_qs.first().currency if alloc_qs.exists() else "USD"

        kpis = [
            render_precomputed_metric_item(
                "professional_development_hr_dashboard_service_total_annual_pd_allocation",
                f"{currency} {total_allocation / 100:,.0f}",
                key="allocation",
                icon="currency",
                variant="primary",
                helper=f"FY {fy}",
            ),
            render_precomputed_metric_item(
                "professional_development_hr_dashboard_service_funds_committed",
                f"{currency} {committed / 100:,.0f}",
                key="committed",
                icon="chart",
                variant="default",
                helper=f"{round(committed / total_allocation * 100) if total_allocation else 0}% of allocation",
            ),
            render_precomputed_metric_item(
                "professional_development_hr_dashboard_service_funds_accounted_for",
                f"{currency} {accounted / 100:,.0f}",
                key="accounted",
                icon="accountability",
                variant="default",
                helper=f"{round(accounted / total_allocation * 100) if total_allocation else 0}% of allocation",
            ),
            render_precomputed_metric_item(
                "professional_development_hr_dashboard_service_staff_enrolled",
                str(staff_enrolled),
                key="enrolled",
                icon="users",
                variant="primary",
                helper=f"FY {fy}",
            ),
            render_precomputed_metric_item(
                "professional_development_hr_dashboard_service_courses_in_progress",
                str(courses_in_progress),
                key="in_progress",
                icon="graduation",
                variant="primary",
                helper="Active now",
            ),
            render_precomputed_metric_item(
                "professional_development_hr_dashboard_service_pending_certificate_uploads",
                str(pending_certificate),
                key="pending_cert",
                icon="certificate",
                variant="warning" if pending_certificate else "success",
                helper="Course ended, no certificate yet",
            ),
            render_precomputed_metric_item(
                "professional_development_hr_dashboard_service_pending_accountability",
                str(pending_accountability),
                key="pending_acct",
                icon="expense",
                variant="warning" if pending_accountability else "success",
                helper="Funded, not yet cleared",
            ),
            render_precomputed_metric_item(
                "professional_development_hr_dashboard_service_hr_sign_off_pending",
                str(signoff_pending),
                key="signoff",
                icon="signoff",
                variant="warning" if signoff_pending else "success",
                helper="Ready for review",
            ),
        ]

        # ── Reminder-status derived tag per row (for filter + display) ──────
        def _reminder_tag(r):
            if r.status in PENDING_CERT_STATUSES:
                overdue = (today - r.end_date).days
                if overdue >= 7:
                    return "overdue"
                return "due"
            if (
                r.status == PDStatus.ENROLLMENT_CONFIRMED
                and 0 <= (r.start_date - today).days <= 7
            ):
                return "due"
            if (
                r.status in PENDING_ACCOUNTABILITY_STATUSES
                and r.funding_type in FUNDED_TYPES
            ):
                overdue = (today - r.updated_at.date()).days
                return "overdue" if overdue >= 14 else "due"
            return "none"

        tracker_rows = []
        for r in all_rows:
            bucket = _bucket(r.status)
            tag = _reminder_tag(r)
            if status_filter and bucket != status_filter:
                continue
            if reminder_filter and tag != reminder_filter:
                continue
            tracker_rows.append(
                {
                    "id": r.id,
                    "staff_id": r.staff_id,
                    "staff_name": r.staff_name,
                    "role": r.position or "—",
                    "supervisor": r.supervisor_name or "—",
                    "course_name": r.course_name,
                    "course_type": r.get_course_type_display(),
                    "start_date": r.start_date,
                    "end_date": r.end_date,
                    "allocation": f"{r.currency} {r.requested_amount_cents / 100:,.0f}",
                    "fund_used": f"{r.currency} {(r.accounted_amount or 0) / 100:,.0f}",
                    "remaining": f"{r.currency} {max(0, r.requested_amount_cents - (r.accounted_amount or 0)) / 100:,.0f}",
                    "status": r.get_status_display(),
                    "bucket": bucket,
                    "certificate_status": _certificate_word(r.status),
                    "accountability_status": (
                        "N/A"
                        if r.funding_type not in FUNDED_TYPES
                        else "Cleared"
                        if r.accountability_reviewed_at
                        else "Submitted"
                        if r.accountability_submitted_at
                        else "Pending"
                    ),
                    "signoff_status": "Signed Off"
                    if r.status == PDStatus.COMPLETED_CLOSED
                    else "Pending"
                    if r.status == PDStatus.AWAITING_HR_SIGNOFF
                    else "—",
                    "reminder_tag": tag,
                    "next_action": _next_action_label(r),
                }
            )

        total_entries = len(tracker_rows)
        per_page = 50
        pages = max(1, (total_entries + per_page - 1) // per_page)
        page = min(page, pages)
        page_rows = tracker_rows[(page - 1) * per_page : page * per_page]

        # The old "remaining" was request-scoped (requested − accounted), which
        # answered a question nobody asks. What HR needs is the envelope: the
        # person's annual allocation with every commitment and every accounted
        # spend subtracted directly from it — the same arithmetic the employee
        # sees on My PD (StaffPDService.balances). Computed only for the ten
        # visible rows, and shown negative rather than clamped when someone is
        # over their envelope: max(0, …) is how the last overdraw stayed
        # invisible.
        from apps.professional_development.services import StaffPDService

        alloc_by_staff = {a.staff_id: a for a in alloc_qs}
        spent_cache: dict[str, int] = {}
        for row in page_rows:
            alloc = alloc_by_staff.get(row["staff_id"])
            allocation_cents = alloc.annual_allocation if alloc else 0
            row_currency = alloc.currency if alloc else currency
            if row["staff_id"] not in spent_cache:
                spent_cache[row["staff_id"]] = (
                    StaffPDService.committed_and_accounted_cents(row["staff_id"], fy)
                )
            balance = allocation_cents - spent_cache[row["staff_id"]]
            row["staff_allocation"] = f"{row_currency} {allocation_cents / 100:,.0f}"
            row["staff_balance"] = f"{row_currency} {balance / 100:,.0f}"

        # ── HR Action Center (5 groups) ──────────────────────────────────────
        action_center = []
        for key, label, bucket_name in (
            ("not_started", "Not Yet Started", "not_started"),
            ("in_progress", "In Progress", "in_progress"),
            (
                "pending_certificate",
                "Pending Certificate Upload",
                "pending_certificate",
            ),
            ("pending_accountability", "Pending Funds Accountability", None),
            ("ready_signoff", "Ready for HR Sign-Off", "signed_off_pending"),
        ):
            if key == "pending_accountability":
                items = [
                    r
                    for r in all_rows
                    if r.status in PENDING_ACCOUNTABILITY_STATUSES
                    and r.funding_type in FUNDED_TYPES
                ]
            elif key == "ready_signoff":
                items = [
                    r for r in all_rows if r.status == PDStatus.AWAITING_HR_SIGNOFF
                ]
            else:
                items = [r for r in all_rows if _bucket(r.status) == bucket_name]
            sample = items[:3]
            action_center.append(
                {
                    "key": key,
                    "label": label,
                    "count": len(items),
                    "items": [
                        {
                            "id": r.id,
                            "staff_name": r.staff_name,
                            "course_name": r.course_name,
                            "due_label": _due_label(r, key, today),
                            "action": "sign_off"
                            if key == "ready_signoff"
                            else "send_reminder",
                            "action_label": "Sign Off"
                            if key == "ready_signoff"
                            else "Send Reminder",
                        }
                        for r in sample
                    ],
                }
            )

        # A Programme Lead reads this page as their team's development (Program
        # Lead alignment, 2026-09-13): the requests waiting on them, and the
        # courses to follow up. HR's allocation settings are not computed for
        # that view — nine counts nobody on it can act on.
        role = getattr(principal, "active_role", "")
        team_view = role == "Program Lead"

        # ── Role-based allocation settings ───────────────────────────────────
        role_settings = (
            {"rows": [], "total_staff": 0, "total_allocated": "0"}
            if team_view
            else HRPDDashboardService._role_allocation_settings(fy, country, scoped_ids)
        )

        # ── Everyone HR is meant to track, not only those who applied ───────
        # The tracker is built from requests, so a staff member who never
        # applied was simply invisible — the exact person HR needs to chase.
        fund_rows = HRPDDashboardService.staff_fund_rows(
            principal, fy, country=country, role_filter=role_filter
        )
        not_applied = [r for r in fund_rows if r["status"] == FUND_NOT_APPLIED]
        fund_filter = (params.get("fund_status") or "").strip()
        if fund_filter not in FUND_STATUS_LABELS:
            fund_filter = ""
        can_adjust_allocation = getattr(principal, "active_role", "") in (
            "HumanResources",
            "Admin",
        )

        # ── Compliance donuts ────────────────────────────────────────────────
        bucket_counts = {
            "not_started": 0,
            "in_progress": 0,
            "pending_certificate": 0,
            "completed": 0,
            "signed_off": 0,
            "inactive": 0,
        }
        for r in all_rows:
            bucket_counts[_bucket(r.status)] += 1
        status_distribution = [
            {"label": lbl, "count": bucket_counts[key]}
            for key, lbl in (
                ("not_started", "Not Started"),
                ("in_progress", "In Progress"),
                ("pending_certificate", "Pending Certificate"),
                ("completed", "Completed"),
                ("signed_off", "Signed Off"),
            )
            if bucket_counts[key] or True
        ]
        uncommitted = max(0, total_allocation - committed - accounted)
        fund_utilization = {
            "accounted": accounted,
            "committed_not_accounted": max(0, committed - accounted),
            "uncommitted": uncommitted,
            "total": total_allocation,
            "accounted_pct": round(accounted / total_allocation * 100)
            if total_allocation
            else 0,
        }

        # ── Completed / sign-off snapshot ────────────────────────────────────
        completed_this_fy = sum(
            1 for r in all_rows if r.status == PDStatus.COMPLETED_CLOSED
        )
        # One query for every closed course, not one per course.
        closed_ids = [r.id for r in all_rows if r.status == PDStatus.COMPLETED_CLOSED]
        certs_verified = (
            ProfessionalDevelopmentCertificate.objects.filter(
                request_id__in=closed_ids, status="uploaded"
            )
            .values("request_id")
            .distinct()
            .count()
            if closed_ids
            else 0
        )
        bamboo_confirmed = sum(
            1
            for r in all_rows
            if r.status == PDStatus.COMPLETED_CLOSED and r.bamboohr_uploaded
        )
        eligible_for_signoff = sum(
            1
            for r in all_rows
            if r.status in EMPLOYEE_DONE_STATUSES + SIGNED_OFF_STATUSES
        )
        signoff_rate = (
            round(completed_this_fy / eligible_for_signoff * 100)
            if eligible_for_signoff
            else 0
        )

        # ── Upcoming / overdue ───────────────────────────────────────────────
        upcoming_30d = [
            r
            for r in all_rows
            if r.status in NOT_STARTED_STATUSES + IN_PROGRESS_STATUSES
            and r.start_date
            and 0 <= (r.start_date - today).days <= 30
        ]
        overdue_no_cert = [
            r
            for r in all_rows
            if r.status in PENDING_CERT_STATUSES and (today - r.end_date).days > 0
        ]
        overdue_accountability = [
            r
            for r in all_rows
            if r.status in PENDING_ACCOUNTABILITY_STATUSES
            and r.funding_type in FUNDED_TYPES
            and (today - r.updated_at.date()).days > 7
        ]

        return {
            "fy": fy,
            "fy_options": fy_options(),
            "country": country,
            "locked_country": locked_country,
            "country_options": country_options,
            "role_filter": role_filter,
            "status_filter": status_filter,
            "reminder_filter": reminder_filter,
            "search": search,
            "eligible_roles": PD_ELIGIBLE_ROLES,
            "status_options": STATUS_BUCKET_OPTIONS,
            "reminder_options": REMINDER_OPTIONS,
            "kpis": kpis,
            "currency": currency,
            "tracker_rows": page_rows,
            "tracker_total": total_entries,
            "tracker_page": page,
            "tracker_pages": pages,
            "action_center": action_center,
            "role_settings": role_settings,
            "not_applied": not_applied[:15],
            "not_applied_count": len(not_applied),
            # Table 2b, every eligible person (owner, 2026-10-18).
            "fund_rows": [
                r for r in fund_rows if not fund_filter or r["status"] == fund_filter
            ],
            "fund_total": len(fund_rows),
            "fund_filter": fund_filter,
            "fund_status_options": [
                {
                    "key": key,
                    "label": label,
                    "count": sum(1 for r in fund_rows if r["status"] == key),
                }
                for key, label in FUND_STATUS_LABELS.items()
            ],
            "can_adjust_allocation": can_adjust_allocation,
            # Closing a course releases money: HR's decision alone.
            "can_sign_off": role in ("HumanResources", "Admin"),
            "team_view": team_view,
            "supervisor_queue": HRPDDashboardService.supervisor_queue(principal),
            "status_distribution": status_distribution,
            "status_distribution_total": len(all_rows),
            "fund_utilization": fund_utilization,
            "completed_this_fy": completed_this_fy,
            "certs_verified": certs_verified,
            "bamboo_confirmed": bamboo_confirmed,
            "signoff_rate": signoff_rate,
            "upcoming_30d": upcoming_30d[:8],
            "upcoming_30d_count": len(upcoming_30d),
            "overdue_no_cert": overdue_no_cert[:8],
            "overdue_no_cert_count": len(overdue_no_cert),
            "overdue_accountability": overdue_accountability[:8],
            "overdue_accountability_count": len(overdue_accountability),
            "last_refreshed": timezone.now(),
        }

    @staticmethod
    def supervisor_queue(principal) -> list[dict]:
        """Requests waiting at the supervisor stage that this principal may
        decide now, oldest first.

        The approval services already let a supervisor approve or return a
        request and no page listed the requests to decide: a Programme Lead
        learned of one from a notification or not at all (Program Lead
        alignment, 2026-09-13).

        The rule is the approval service's, and it is now literally the
        approval service's. This used to restate it here as "the requester's
        first supervisor link" — a copy, which can disagree with the authority
        it describes, and did: it would list a request for whoever held the
        earliest row, oversight row or not, while the guard admitted only the
        reporting line. `supervisors_for` answers both, in bulk, so the list
        you are shown is the list you may decide. Every financial year is
        listed; waiting is waiting.
        """
        from apps.accounts.models import StaffProfile, TemporaryCoverageAssignment

        from apps.professional_development.approval_service import (
            PDApprovalRoutingService,
        )

        profile_id = getattr(principal, "staff_profile_id", None)
        if not profile_id:
            return []
        now = timezone.now()
        covered = set(
            TemporaryCoverageAssignment.objects.filter(
                covering_staff_id=profile_id,
                start_datetime__lte=now,
                end_datetime__gte=now,
                status="active",
            ).values_list("original_staff_id", flat=True)
        )
        acting_for = {profile_id} | covered
        waiting = list(
            ProfessionalDevelopmentRequest.objects.filter(
                status=PDStatus.SUBMITTED_TO_SUPERVISOR,
            )
            .exclude(staff_id=profile_id)
            .order_by("submitted_at", "created_at")
        )
        if not waiting:
            return []
        requesters = list(
            StaffProfile.objects.filter(
                id__in={r.staff_id for r in waiting}
            ).select_related("user")
        )
        supervisor_of = {
            staff_id: supervisor.id
            for staff_id, supervisor in PDApprovalRoutingService.supervisors_for(
                requesters
            ).items()
        }
        today = date.today()
        rows = []
        for req in waiting:
            if supervisor_of.get(req.staff_id) not in acting_for:
                continue
            submitted = req.submitted_at.date() if req.submitted_at else None
            rows.append(
                {
                    "request_id": req.id,
                    "staff_name": req.staff_name,
                    "course_name": req.course_name,
                    "course_type": req.get_course_type_display(),
                    "fy": req.fy,
                    "dates": (
                        f"{req.start_date:%-d %b %Y} – {req.end_date:%-d %b %Y}"
                        if req.start_date and req.end_date
                        else "—"
                    ),
                    "amount": f"{req.currency} {req.requested_amount_cents / 100:,.0f}",
                    "exception": bool(req.is_exception),
                    "conflict": req.conflict_status,
                    "waited": (today - submitted).days if submitted else None,
                    "covering": supervisor_of.get(req.staff_id) != profile_id,
                }
            )
        return rows

    @staticmethod
    def staff_without_requests(
        principal, fy: str, *, country: str = "", role_filter: str = ""
    ) -> list[dict]:
        """Every scoped, PD-eligible staff member who has not applied this FY
        — the Not Applied rows of ``staff_fund_rows``.

        One definition serves the table, its count and the "remind everyone to
        apply" action, so the list HR reads is exactly the list the reminder
        reaches — a posted set of ids is never trusted.
        """
        return [
            row
            for row in HRPDDashboardService.staff_fund_rows(
                principal, fy, country=country, role_filter=role_filter
            )
            if row["status"] == FUND_NOT_APPLIED
        ]

    @staticmethod
    def staff_fund_rows(
        principal, fy: str, *, country: str = "", role_filter: str = ""
    ) -> list[dict]:
        """Every scoped, PD-eligible staff member's Staff Development Fund
        position this FY (owner, 2026-10-18: table 2b): country, name, role,
        allocation in USD, where their request is, where its certificate is,
        and what can be done about it.

        A person's request is their latest live one. A draft nobody submitted
        is invisible to every approval queue, and a rejected, cancelled or
        withdrawn request leaves them free to apply again, so either way that
        person has not applied.
        """
        from apps.accounts.models import StaffProfile

        scoped_ids, locked_country = _scoped_staff_ids(principal)
        country = locked_country or country

        eligible_qs = StaffProfile.objects.filter(
            user__active_role__in=[role for role, _ in PD_ELIGIBLE_ROLES]
        ).select_related("user")
        if scoped_ids is not None:
            eligible_qs = eligible_qs.filter(id__in=scoped_ids)
        if country:
            eligible_qs = eligible_qs.filter(country=country)
        if role_filter:
            eligible_qs = eligible_qs.filter(user__active_role=role_filter)
        people = list(eligible_qs.order_by("user__name"))
        staff_ids = [sp.id for sp in people]

        latest: dict[str, ProfessionalDevelopmentRequest] = {}
        for req in (
            ProfessionalDevelopmentRequest.objects.filter(fy=fy, staff_id__in=staff_ids)
            .exclude(status__in=NOT_APPLIED_REQUEST_STATUSES)
            .order_by("created_at")
        ):
            latest[req.staff_id] = req
        certificates: dict[str, ProfessionalDevelopmentCertificate] = {}
        for cert in (
            ProfessionalDevelopmentCertificate.objects.filter(
                request_id__in=[r.id for r in latest.values()]
            )
            .exclude(status="returned")
            .order_by("created_at")
        ):
            certificates[cert.request_id] = cert

        alloc_by_staff = {
            a.staff_id: a
            for a in ProfessionalDevelopmentAllocation.objects.filter(
                fy=fy, staff_id__in=staff_ids
            )
        }
        role_defaults = {
            (p.role, p.country): p for p in PDRoleAllocation.objects.filter(fy=fy)
        }
        rows = []
        for sp in people:
            role = sp.user.active_role if sp.user else ""
            alloc = alloc_by_staff.get(sp.id) or role_defaults.get((role, sp.country))
            if alloc is None:
                cents, cur = 0, "USD"
            elif hasattr(alloc, "annual_allocation_cents"):
                cents, cur = alloc.annual_allocation_cents, alloc.currency
            else:
                cents, cur = alloc.annual_allocation, alloc.currency
            req = latest.get(sp.id)
            cert = certificates.get(req.id) if req else None
            status = fund_status(req)
            certificate = certificate_status(req, cert)
            rows.append(
                {
                    "staff_id": sp.id,
                    "user_id": sp.user_id,
                    "name": sp.user.name if sp.user else sp.id,
                    "role": ROLE_LABELS.get(role, role or "—"),
                    "country": sp.country or "—",
                    "allocation": f"{cur} {cents / 100:,.0f}",
                    "allocation_cents": cents,
                    "currency": cur,
                    "status": status,
                    "status_label": FUND_STATUS_LABELS[status],
                    "certificate": certificate,
                    "certificate_label": CERTIFICATE_STATUS_LABELS[certificate],
                    "request_id": req.id if req else "",
                    "course": req.course_name if req else "",
                    "certificate_id": cert.id if cert else "",
                    "reminder": _fund_reminder(status, certificate),
                }
            )
        rows.sort(key=lambda row: (FUND_STATUS_ORDER[row["status"]], row["name"]))
        return rows

    @staticmethod
    def _role_allocation_settings(fy: str, country: str, scoped_ids) -> dict:
        from apps.accounts.models import StaffProfile

        country = country or "Uganda"
        defaults = {
            pra.role: pra
            for pra in PDRoleAllocation.objects.filter(fy=fy, country=country)
        }
        rows = []
        total_staff = 0
        total_allocated = 0
        for role, label in PD_ELIGIBLE_ROLES:
            staff_qs = StaffProfile.objects.filter(
                user__active_role=role, country=country
            )
            if scoped_ids is not None:
                staff_qs = staff_qs.filter(id__in=scoped_ids)
            staff_count = staff_qs.count()
            if staff_count == 0 and role not in defaults:
                continue
            default = defaults.get(role)
            per_staff = default.annual_allocation_cents if default else 0
            row_total = per_staff * staff_count
            currency = default.currency if default else "USD"
            rows.append(
                {
                    "role": role,
                    "label": label,
                    "per_staff": f"{currency} {per_staff / 100:,.0f}",
                    "staff_count": staff_count,
                    "total_allocated": f"{currency} {row_total / 100:,.0f}",
                    "currency": currency,
                }
            )
            total_staff += staff_count
            total_allocated += row_total
        return {
            "rows": rows,
            "total_staff": total_staff,
            "total_allocated": f"{total_allocated / 100:,.0f}",
        }

    @staticmethod
    def adjust_role_allocation(
        principal,
        *,
        role: str,
        fy: str,
        country: str,
        amount_major: float,
        currency: str = "USD",
        apply_to_existing: bool = False,
    ) -> PDRoleAllocation:
        """HR sets (or updates) the default annual PD allocation for a role.
        Optionally bulk-applies it to every current staff member in that
        role/country's own ProfessionalDevelopmentAllocation row for this FY —
        an explicit, opt-in action, never automatic."""
        from apps.core.exceptions import BadRequest, Forbidden

        if getattr(principal, "active_role", "") not in ("HumanResources", "Admin"):
            raise Forbidden(
                "Only HR may adjust Professional Development role allocations."
            )
        if role not in dict(PD_ELIGIBLE_ROLES):
            raise BadRequest("Unknown role.")

        # `country` arrived straight from the request, so an HR officer could
        # post another country's name and rewrite that country's PD budget for
        # a whole role. Pin it to the actor's own country unless they are Admin.
        if getattr(principal, "active_role", "") != "Admin":
            from apps.hr.reach import people_reach

            reach = people_reach(principal)
            if not reach.is_everything:
                if not reach.countries:
                    raise Forbidden(
                        "Your staff profile has no country, so an allocation "
                        "cannot be scoped to you."
                    )
                if not country and len(reach.countries) == 1:
                    country = reach.countries[0]
                if country not in reach.countries:
                    raise Forbidden(
                        "You may only set Professional Development allocations "
                        "for " + ", ".join(reach.countries) + "."
                    )
            elif not country:
                raise BadRequest("Choose the country this allocation applies to.")

        amount_cents = int(round(amount_major * 100))
        if amount_cents < 0:
            raise BadRequest("An allocation cannot be negative.")

        before = (
            PDRoleAllocation.objects.filter(role=role, fy=fy, country=country)
            .values_list("annual_allocation_cents", flat=True)
            .first()
        )
        pra, _ = PDRoleAllocation.objects.update_or_create(
            role=role,
            fy=fy,
            country=country,
            defaults={
                "annual_allocation_cents": amount_cents,
                "currency": currency,
                "set_by": principal.user_id,
            },
        )
        skipped: list[str] = []
        applied = 0
        if apply_to_existing:
            from apps.accounts.models import StaffProfile
            from apps.professional_development.services import StaffPDService

            for sp in StaffProfile.objects.filter(
                user__active_role=role, country=country
            ):
                # Never cut an allocation below what the person has already
                # committed or spent. This overwrote unconditionally, so an
                # employee with 2,000,000 approved and 1,500,000 disbursed
                # could be silently reset to 500,000 — leaving a negative
                # balance masked by `max(0, remaining)`.
                existing = ProfessionalDevelopmentAllocation.objects.filter(
                    staff_id=sp.id, fy=fy
                ).first()
                if existing:
                    spent = StaffPDService.committed_and_accounted_cents(sp.id, fy)
                    if spent > amount_cents:
                        skipped.append(sp.id)
                        continue
                ProfessionalDevelopmentAllocation.objects.update_or_create(
                    staff_id=sp.id,
                    fy=fy,
                    defaults={
                        "country": country,
                        "currency": currency,
                        "annual_allocation": amount_cents,
                    },
                )
                applied += 1

        # PD allocation is the envelope every disbursement draws on; changing
        # it without a record of who, when and from what was the one HR write
        # that moves money and left no trail.
        try:
            from apps.audit.services import log as audit_log

            audit_log(
                action="pd.role_allocation_adjusted",
                subject_kind="pd_role_allocation",
                subject_id=pra.id,
                actor_id=principal.user_id,
                actor_role=getattr(principal, "active_role", None),
                payload={
                    "role": role,
                    "fy": fy,
                    "country": country,
                    "beforeCents": before,
                    "afterCents": amount_cents,
                    "appliedToExisting": applied,
                    "skippedOverspentStaff": skipped,
                },
            )
        except Exception:  # noqa: BLE001
            pass
        return pra


def _next_action_label(r: ProfessionalDevelopmentRequest) -> str:
    from apps.professional_development.services import NEXT_ACTION_BY_STATUS

    label, _ = NEXT_ACTION_BY_STATUS.get(r.status, ("—", None))
    return label


def _due_label(r: ProfessionalDevelopmentRequest, key: str, today: date) -> str:
    if key == "not_started" and r.start_date:
        days = (r.start_date - today).days
        return (
            f"Start by {r.start_date:%d %b %Y}"
            if days >= 0
            else f"Was due {r.start_date:%d %b %Y}"
        )
    if key == "in_progress" and r.end_date:
        return f"Due {r.end_date:%d %b %Y}"
    if key in ("pending_certificate",) and r.end_date:
        return f"Ended {r.end_date:%d %b %Y}"
    if key == "ready_signoff" and r.marked_complete_at:
        return f"Completed on {r.marked_complete_at:%d %b %Y}"
    return "—"
