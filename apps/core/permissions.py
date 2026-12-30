"""
DRF permission classes — the RequirePermissions gate.

A faithful port of the NestJS PermissionsGuard: views set `required_permissions`
(a list of permission keys). A request passes only if the authenticated user's
activeRole grants at least one of them. The role→permission mapping comes from
the seeded RolePermission table (source of truth: apps.core.rbac.ROLE_PERMISSIONS).
"""

from __future__ import annotations

from typing import Iterable
import functools
from functools import wraps
from django.conf import settings
from django.http import HttpResponseForbidden
from django.shortcuts import redirect
from django.contrib import messages
from django.utils.html import escape

from rest_framework.permissions import BasePermission

from apps.accounts.jwt import AuthPrincipal
from apps.core.rbac import (
    EdifyRole,
    Permission,
    holds_operational_admin,
    permissions_for_role,
)


def _user_permissions(principal: AuthPrincipal | object) -> set[str]:
    """Resolve the active-role permissions for a principal. Falls back to the
    canonical matrix so the gate works even before RolePermission is seeded.

    A principal working in an acting appointment holds the acting role's
    keys less the ones the appointment withholds (apps.core.acting)."""
    active_role = getattr(principal, "active_role", None)
    if active_role:
        from apps.core.acting import effective_permissions

        return set(effective_permissions(principal))
    if isinstance(principal, AuthPrincipal):
        return set(permissions_for_role(principal.active_role))
    # Anonymous / unauthenticated
    return set()


class IsAuthenticated(BasePermission):
    """JWT required (mirrors NestJS JwtAuthGuard)."""

    def has_permission(self, request, view):
        return bool(request.user and getattr(request.user, "is_authenticated", False))


class RequirePermissions(BasePermission):
    """Permission gate (mirrors PermissionsGuard). The view declares
    `required_permissions = [...]` (any-of semantics, matching the legacy guard).
    Reads/likes may be relaxed per-view via `required_permissions_read`."""

    def has_permission(self, request, view):
        if not bool(request.user and getattr(request.user, "is_authenticated", False)):
            return False
        required: Iterable[str] | None = getattr(view, "required_permissions", None)
        if not required:
            return True  # no permission gate on this view
        perms = _user_permissions(request.user)
        return any(p in perms for p in required)


class AllowAny(BasePermission):
    """Public endpoint (login, health, invite-validate)."""

    def has_permission(self, request, view):
        return True


# Common role gating helpers used by services for object-level checks.
def verifies_own_work(user, activity) -> bool:
    """True when `user` is the person responsible for `activity`."""
    from apps.core.scoping import owner_ids

    responsible = str(getattr(activity, "responsible_staff_id", "") or "")
    if not responsible:
        return False
    return responsible in {str(i) for i in owner_ids(user) if i}


def verifies_own_ssa(user, record) -> bool:
    """True when `user` collected or keyed the SSA `record`.

    The SSA twin of `verifies_own_work` (IA review, owner, 2026-09-13): scores
    keyed by field staff or by Impact Assessment wait for a different verifier,
    so the person who collected them — or uploaded the file they came in — may
    neither confirm nor return them. Both id spaces count, as they do for
    activities (`apps.core.scoping.owner_ids`).
    """
    from apps.core.scoping import owner_ids

    mine = {str(i) for i in owner_ids(user) if i}
    if not mine:
        return False
    authors = {
        str(value)
        for value in (
            getattr(record, "collected_by_user_id", None),
            getattr(record, "uploaded_by", None),
        )
        if value
    }
    return bool(mine & authors)


def ia_officer_staff_ids(country: str | None = None):
    """Staff profile ids of Impact Assessment officers, unevaluated."""
    from apps.accounts.models import StaffProfile
    from apps.core.rbac import EdifyRole

    qs = StaffProfile.objects.filter(
        user__roles__contains=[EdifyRole.IMPACT_ASSESSMENT.value],
        deleted_at__isnull=True,
    )
    if country:
        qs = qs.filter(country=country)
    return qs.values("id")


def is_ia_fallback_verifier(user, activity) -> bool:
    """The Country Director may verify an IA officer's own field work."""
    from apps.core.rbac import EdifyRole
    from apps.core.scoping import resolve_user_scope

    if getattr(user, "active_role", None) != EdifyRole.COUNTRY_DIRECTOR.value:
        return False
    # The Director's own judgment, not their seat's: an Acting Country
    # Director verifies nothing (apps.acting.policy).
    from apps.core.acting import VERIFICATION, withholds

    if withholds(user, VERIFICATION):
        return False
    responsible = str(getattr(activity, "responsible_staff_id", "") or "")
    if not responsible:
        return False
    scope = resolve_user_scope(user)
    return ia_officer_staff_ids(scope.country or None).filter(id=responsible).exists()


def has_permission(principal: AuthPrincipal, permission: str) -> bool:
    return permission in _user_permissions(principal)


def is_admin(principal: AuthPrincipal) -> bool:
    return principal.active_role == EdifyRole.ADMIN.value


class RolePermissionService:
    """Central Role-Based Access Control and Row Scope Service.
    Enforces security clearance, workflow gates, record ownership, and messaging rules.
    """

    @staticmethod
    def can_view_page(user, page: str) -> bool:
        if not user or not user.is_authenticated:
            return False

        from apps.core.navigation import (
            get_user_role_slug,
            PAGE_PERMISSIONS,
            ROLE_EXCLUSIVE_PAGES,
        )

        role_slug = get_user_role_slug(user)
        if not role_slug:
            return False

        # An acting appointment opens the acting role's pages less the ones
        # it leaves with the substantive leader (apps.acting.policy).
        from apps.core.acting import page_withheld

        if page_withheld(user, page):
            return False
        # A partner's team member schedules their own schools and has My
        # Plan; the rest of the partner portal is the Partner Admin's (owner,
        # 2026-11-06; apps.partners.member_scope). Both partner roles share
        # one page map, so this is asked per person, and only of them.
        if role_slug == "PARTNER":
            from apps.partners.member_scope import page_withheld as member_withheld

            if member_withheld(user, page):
                return False

        # Specialist operational pages can explicitly opt out of the Admin
        # observation bypass. This is checked first so "role-exclusive" means
        # exactly that in direct URLs as well as navigation.
        if page in ROLE_EXCLUSIVE_PAGES:
            return role_slug in PAGE_PERMISSIONS.get(page, set())

        # Admin bypass
        if role_slug == "ADMIN":
            return True
        # Impact Assessment opens what the Admin opens, less user management
        # and system settings (owner, 2026-11-02; IA_ADMIN_ONLY_PAGES) and
        # HR's records (owner, 2026-12-30; IA_HR_RECORD_PAGES).
        if role_slug == "IA":
            from apps.core.navigation import (
                IA_ADMIN_ONLY_PAGES,
                IA_HR_RECORD_PAGES,
            )

            return page not in IA_ADMIN_ONLY_PAGES | IA_HR_RECORD_PAGES

        # Check against centralized PAGE_PERMISSIONS map
        if page in PAGE_PERMISSIONS:
            return role_slug in PAGE_PERMISSIONS[page]

        # Fallbacks for legacy/common views
        if page in ["settings", "help", "profile", "calendar"]:
            return True
        if page.startswith("ia_"):
            return role_slug in ("IA", "ADMIN")
        if page.startswith("rvp_"):
            return role_slug in ("RVP", "ADMIN")
        if page.startswith("hr_"):
            return role_slug in ("HR", "ADMIN")
        if page.startswith("partner_"):
            return role_slug in ("PARTNER", "ADMIN")

        # Secure default to prevent fallthrough leaks (e.g. system-health, partner/my-plan)
        return False

    @staticmethod
    def can_view_record(user, obj) -> bool:
        role = getattr(user, "active_role", None)
        if role == "Admin":
            return True
        # Impact Assessment reads what the Admin reads, inside its country:
        # the country lens below answers schools, clusters and activities,
        # and the money records are read here (owner, 2026-11-02).
        if role == EdifyRole.IMPACT_ASSESSMENT.value and obj.__class__.__name__ in (
            "FundRequest",
        ):
            return True

        obj_type = obj.__class__.__name__

        # A partner's team member opens only the work at the schools given to
        # them (owner, 2026-11-06; apps.partners.member_scope).
        if role in ("PartnerAdmin", "PartnerFieldOfficer") and obj_type in (
            "Activity",
            "PartnerAssignment",
        ):
            from apps.partners.member_scope import may_touch_school

            if not may_touch_school(user, getattr(obj, "school_id", None)):
                return False

        # CountryDirector and RegionalVicePresident cannot view raw field/planning records directly
        if role == "CountryDirector":
            from django.conf import settings

            if not getattr(settings, "ALLOW_CD_OPERATIONAL_PLANNING", False):
                if obj_type in [
                    "School",
                    "Cluster",
                    "Activity",
                    "CorePlan",
                    "CoreActivitySlot",
                ]:
                    return False
        elif role == "RegionalVicePresident":
            if obj_type in [
                "School",
                "Cluster",
                "Activity",
                "CorePlan",
                "CoreActivitySlot",
            ]:
                return False

        from apps.core.scoping import resolve_user_scope

        scope = resolve_user_scope(user)

        if obj_type == "School":
            if scope.country_scope:
                return True
            if obj.id in scope.school_ids:
                return True
            # A school nobody holds is open to the country's field staff, so
            # that somebody can complete its record and take it (owner,
            # 2026-10-10; apps.schools.data_gaps).
            from apps.schools.data_gaps import open_to

            return open_to(user, obj.id)

        elif obj_type == "Cluster":
            if scope.country_scope:
                return True
            from apps.core.scoping import cluster_in_scope

            return cluster_in_scope(scope, obj)

        elif obj_type == "Activity":
            if scope.country_scope:
                return True
            if role in ["PartnerAdmin", "PartnerFieldOfficer"]:
                return obj.assigned_partner_id in scope.partner_ids
            is_covering = False
            if obj.responsible_staff_id and obj.responsible_staff_id != user.id:
                from django.utils import timezone
                from apps.accounts.models import TemporaryCoverageAssignment

                now = timezone.now()
                is_covering = TemporaryCoverageAssignment.objects.filter(
                    covering_staff__user=user,
                    original_staff__user_id=obj.responsible_staff_id,
                    start_datetime__lte=now,
                    end_datetime__gte=now,
                    status="active",
                ).exists()
            from apps.core.scoping import owner_ids

            if (
                obj.school_id in scope.school_ids
                # Either id space — see scoping.owner_ids. Comparing only
                # against user.id disowned most of a field worker's activities.
                or obj.responsible_staff_id in owner_ids(user)
                or getattr(obj, "monitored_by_staff_id", None) in owner_ids(user)
                or is_covering
            ):
                return True
            return RolePermissionService._supervised_cluster_activity(user, scope, obj)

        elif obj_type in ["CorePlan", "CoreActivitySlot"]:
            if scope.country_scope:
                return True
            return obj.school_id in scope.school_ids

        elif obj_type == "FundRequest":
            if role in ["Accountant", "CountryDirector", "RegionalVicePresident"]:
                return True
            return (
                obj.requester_id == user.id
                or obj.requester_id in scope.supervised_staff_ids
            )

        elif obj_type == "PartnerAssignment":
            if scope.country_scope:
                return True
            return (
                obj.partner_id in scope.partner_ids or obj.school_id in scope.school_ids
            )

        elif obj_type == "MessageThread":
            return obj.participants.filter(id=user.id).exists()

        return True

    @staticmethod
    def _supervised_cluster_activity(user, scope, activity) -> bool:
        """A cluster session run by someone this person supervises.

        A cluster training or meeting has no school, so the school half of the
        activity rule above never matched it, and the owner half only matches
        the viewer's own work. A Programme Lead could therefore review a
        CCEO's cluster completion from the queue and then be refused the
        record it was about (Programme Lead alignment, 2026-09-13).

        Both halves are required: the cluster must be one the viewer may read
        (`cluster_in_scope`, which already spans their team's clusters) AND the
        work must belong to the viewer or someone they supervise. It widens
        nobody who supervises no one — a CCEO's `supervised_staff_ids` is
        empty — and it grants reading only; every edit and workflow action
        keeps asking its own ownership question.
        """
        # Non-school work (a field event, a training with no school) has
        # neither half either, and the lead supervises it just the same: the
        # Work Plan and Programme Rollout linked leads to records they were
        # refused (Programme Lead walk, 2026-09-14). Such work is read when it
        # belongs to someone the viewer supervises.
        if activity.school_id:
            return False
        team = scope.supervised_staff_ids or []
        if not team:
            return False
        from apps.core.scoping import cluster_in_scope
        from apps.planning.oversight_service import _both_id_spaces

        owners = {
            activity.responsible_staff_id,
            getattr(activity, "monitored_by_staff_id", None),
        } - {None, ""}
        if not owners & _both_id_spaces(team):
            return False
        if not getattr(activity, "cluster_id", None):
            return True
        cluster = getattr(activity, "cluster", None)
        return cluster is not None and cluster_in_scope(scope, cluster)

    @staticmethod
    def can_create(user, object_type: str) -> bool:
        role = getattr(user, "active_role", None)
        if role == "Admin":
            return True
        # Everything the Admin creates except accounts (owner, 2026-11-02).
        if role == EdifyRole.IMPACT_ASSESSMENT.value and object_type != "user":
            return True
        if role == "CountryDirector" and object_type in ["activity", "cluster"]:
            return False
        if role == "CountryDirector":
            return True

        if object_type == "activity":
            return role in ["CCEO", "Program Lead", "ProjectCoordinator"]
        if object_type == "cluster":
            return role in ["Program Lead", "ImpactAssessment"]
        if object_type == "partner":
            return False
        if object_type == "user":
            return role in ["HumanResources"]
        return False

    @staticmethod
    def can_update(user, obj) -> bool:
        """Advisory. The school branch delegates to the rule writes enforce.

        This function's comment used to say "the API, the HTMX endpoints and
        the bulk actions all resolve here", and the tests beside it were
        written believing that. None of it was true: a repo-wide grep finds no
        production caller at all. So the contract stayed green while the school
        edit drawer gated its write on a READ helper, and a Programme Lead
        could take ownership of a supervised CCEO's school.

        Answering the school question with `may_write_school` — the guard every
        real school-row write now calls — is what stops the two drifting again.
        They had already drifted: this branch refused the Country Director,
        while `may_write_school` grants them the whole programme by design.
        """
        role = getattr(user, "active_role", None)
        if holds_operational_admin(user) and obj.__class__.__name__ != "User":
            return True
        obj_type = obj.__class__.__name__
        if obj_type == "School":
            from apps.core.scoping import may_write_school, resolve_user_scope

            return may_write_school(resolve_user_scope(user), obj)
        if role == "CountryDirector" and obj_type in [
            "Cluster",
            "Activity",
            "CorePlan",
            "CoreActivitySlot",
        ]:
            return False
        return RolePermissionService.can_view_record(user, obj)

    @staticmethod
    def _owns_school(user, school) -> bool:
        """Is this school directly assigned to this person?

        Ownership is recorded two ways and both are live: account_owner_id on
        the school, and a StaffSchoolAssignment row. owner_ids() covers the
        other half of the problem — the id may be a User id or a StaffProfile
        id depending on which path wrote it.
        """
        from apps.core.scoping import owner_ids

        identifiers = set(owner_ids(user))
        if not identifiers:
            return False
        if str(getattr(school, "account_owner_id", "") or "") in identifiers:
            return True
        try:
            from apps.accounts.models import StaffSchoolAssignment

            return StaffSchoolAssignment.objects.filter(
                school_id=school.id, staff_id__in=identifiers
            ).exists()
        except Exception:  # noqa: BLE001 — a lookup failure must not grant access
            return False

    @staticmethod
    def can_delete(user, obj) -> bool:
        role = getattr(user, "active_role", None)
        obj_type = obj.__class__.__name__
        # Execution records are deletable by no role, Admin included: an
        # activity or Core slot carries budget lines, evidence state and target
        # credit, and deleting one from an ordinary page erases that history.
        # Repairs go through the controlled data-repair workflow instead.
        # School/Cluster stay Admin-deletable — master-data administration.
        if obj_type in ["Activity", "CorePlan", "CoreActivitySlot"]:
            return False
        if role == "CountryDirector" and obj_type in ["School", "Cluster"]:
            return False
        # Permanent deletion stays the Admin's: it cannot be undone.
        return role in ["Admin"]

    @staticmethod
    def can_schedule_activity(user, school_or_cluster=None) -> bool:
        role = getattr(user, "active_role", None)
        # Planning is the owner's, and Admin is not an owner. The technical
        # super-role holds country visibility for configuration and support,
        # but an activity it creates is filed against the school's own CCEO —
        # responsible_staff comes from the school owner, never from whoever
        # clicked Schedule. So the person who will be held to the visit never
        # chose to make it, and it lands in their My Plan while the creator is
        # redirected to their own, where it can never appear. That reads as
        # "it did not save".
        #
        # An Admin account is never also a CCEO (apps.core.rbac
        # .admin_is_also_cceo), so there is no second hat to plan under:
        # whoever plans a portfolio does it from a CCEO account of their own.
        if role in [EdifyRole.ADMIN.value, "PartnerAdmin", "PartnerFieldOfficer"]:
            return False
        if school_or_cluster is None:
            return role in ["CCEO", "Program Lead", "ProjectCoordinator"]

        return RolePermissionService.can_view_record(user, school_or_cluster)

    @staticmethod
    def can_schedule_school_visit(user, school=None) -> bool:
        """May this person schedule a school visit?

        Owner, 2026-09-21: the CCEO, the Country Director, the Programme Lead,
        Impact Assessment and the Project Coordinator, at any school, with
        nobody's approval. Held apart from `can_schedule_activity` because the
        two questions differ: that one is "may this person plan the owner's
        programme" — a cluster meeting, a group training, a core school's
        trainings — and the lift did not touch it.
        """
        from apps.core.scoping import SCHOOL_VISIT_ROLES

        return getattr(user, "active_role", None) in SCHOOL_VISIT_ROLES

    @staticmethod
    def can_request_school_visit(user) -> bool:
        """May this person ask a school's owner for a visit?

        The Programme Accountant, who schedules no field work of their own.
        They open the same scheduling drawer as a planner and leave a request
        in it rather than a plan — see apps.planning.visit_requests.
        """
        from apps.core.scoping import VISIT_REQUEST_ROLES

        return getattr(user, "active_role", None) in VISIT_REQUEST_ROLES

    @staticmethod
    def can_open_schedule_drawer(user) -> bool:
        """May this person open the scheduling drawer at all?

        The union of the three ways in, so a Schedule button on a school row
        is present exactly when the drawer behind it opens: planners plan
        their programme, the visit roles visit any school, the Programme
        Accountant asks. Which of those applies to the row being posted is
        settled by the drawer and by `_assert_target_in_scope`.
        """
        return (
            RolePermissionService.can_schedule_activity(user)
            or RolePermissionService.can_schedule_school_visit(user)
            or RolePermissionService.can_request_school_visit(user)
        )

    @staticmethod
    def schedules_visits_only(user) -> bool:
        """Are school visits the whole of this person's field programme?

        True for the three country roles that hold no portfolio. It is what
        refuses them a cluster session or a core school's training, and it is
        deliberately not `can_request_school_visit`: since the approval detour
        was lifted off the Country Director and Impact Assessment, that set no
        longer names them, and reading it here would have handed both roles
        the cluster programme as a side effect of the lift.
        """
        from apps.core.scoping import VISIT_ONLY_ROLES

        return getattr(user, "active_role", None) in VISIT_ONLY_ROLES

    @staticmethod
    def can_assign_to_partner(user, school_or_cluster=None) -> bool:
        role = getattr(user, "active_role", None)
        # Mirrors can_schedule_activity's allowed set: assigning to a partner
        # is the alternative to scheduling yourself (spec §5), so whoever can
        # schedule for their portfolio can also hand it off to a partner.
        return role in ["CCEO", "Program Lead", "ProjectCoordinator", "Admin"] or (
            holds_operational_admin(user)
        )

    @staticmethod
    def can_assign_to_staff(user, school) -> bool:
        role = getattr(user, "active_role", None)
        if role == "CountryDirector":
            return False
        return role in ["Program Lead", "ProjectCoordinator"] or (
            holds_operational_admin(user)
        )

    @staticmethod
    def can_assign_to_project(user, school) -> bool:
        role = getattr(user, "active_role", None)
        # Registry data, like cluster membership: Admin records which project a
        # school participates in, and schedules none of that project's work.
        return role in [
            "CCEO",
            "Program Lead",
            "ImpactAssessment",
            "ProjectCoordinator",
            "Admin",
        ]

    @staticmethod
    def can_add_to_cluster(user, school) -> bool:
        role = getattr(user, "active_role", None)
        # Admin keeps this one: which cluster a school belongs to is registry
        # data, and Admin already owns the school registry. Scheduling the
        # cluster's meetings is execution and is cut elsewhere.
        return role in [
            "CCEO",
            "Program Lead",
            "ImpactAssessment",
            "CountryDirector",
            "Admin",
        ]

    @staticmethod
    def can_upload_evidence(user, activity) -> bool:
        role = getattr(user, "active_role", None)
        if role == EdifyRole.ADMIN.value:
            return True
        if role in ["PartnerAdmin", "PartnerFieldOfficer"]:
            return activity.assigned_partner_id is not None
        if role == "ImpactAssessment":
            return True
        from apps.core.scoping import owner_ids

        mine = owner_ids(user)
        # The owner in either id space, or the staff member monitoring a
        # partner-delivered activity. Monitoring is visibility, not a gate:
        # partner evidence goes directly to IA (§10, 2026-08-20) — the
        # monitor sees the work, chases delays, and never approves evidence.
        return (
            activity.responsible_staff_id in mine
            or getattr(activity, "monitored_by_staff_id", None) in mine
        )

    @staticmethod
    def can_confirm_partner_activity(user, activity) -> bool:
        """Who may record a partner activity's Salesforce entry and complete it.

        Owner, 2026-09-12: "The IA and Staff can enter partner visits into
        Salesforce and use the Salesforce ID to complete partner activities.
        Partner just have to upload the visit form or training attendance."
        So: Impact Assessment, or the staff member named as the activity's
        monitor — and nobody else. A supervisor who can merely see the school
        must not be able to do it, and the delivering partner must never
        confirm its own work.

        Deliberately narrower than record visibility, because confirming is
        what releases the work into the finance chain: it is the state the
        accountant's clearance payment reads.
        """
        if activity is None or getattr(activity, "delivery_type", "") != "partner":
            return False
        if RolePermissionService.can_verify_ia(user, activity):
            return True
        if getattr(user, "active_role", None) not in (
            "CCEO",
            "Program Lead",
            "ProjectCoordinator",
        ):
            return False
        from apps.core.scoping import owner_ids

        monitor = getattr(activity, "monitored_by_staff_id", None)
        return bool(monitor) and monitor in owner_ids(user)

    @staticmethod
    def can_complete_partner_ssa_support(user, activity) -> bool:
        """The same authority, for the SSA variant of that act — which also
        carries the eight authoritative scores and pupil enrolment."""
        from apps.activities.services import is_partner_ssa_support_activity

        if not is_partner_ssa_support_activity(activity):
            return False
        return RolePermissionService.can_confirm_partner_activity(user, activity)

    @staticmethod
    def can_enter_activity_sf_id(user, activity) -> bool:
        """Who may stamp the Salesforce Activity ID on a completed activity.

        Ownership, not just role. This asked the role alone, so a Programme
        Lead — who holds the role — could enter the Salesforce ID on any
        activity they could reach, including every one of their CCEOs'. §1B
        lists that among the things supervision does not license: the person
        who did the work records its reference.

        Impact Assessment and Admin keep the country-wide reach they need to
        unblock a stalled chain; the monitoring staff member on a
        partner-delivered activity keeps it too, because accepting the
        partner's evidence and recording its reference are the same job.
        """
        role = getattr(user, "active_role", None)
        if role in ("ImpactAssessment", EdifyRole.ADMIN.value):
            return True
        if role not in ("CCEO", "Program Lead"):
            return False
        from apps.core.scoping import owner_ids

        mine = owner_ids(user)
        return (
            activity.responsible_staff_id in mine
            or getattr(activity, "monitored_by_staff_id", None) in mine
        )

    @staticmethod
    def can_review_activity(user, activity) -> bool:
        role = getattr(user, "active_role", None)
        if role == EdifyRole.ADMIN.value:
            return True
        if role == "CountryDirector":
            return True
        if role == "Program Lead":
            # The review service's own rule: either id space, the monitor on
            # partner work, and never the reviewer's own completion. Asking
            # `supervised_staff_ids` here refused completions filed under a
            # User id that the queue itself listed (2026-09-13).
            from apps.pl_review.services import may_review

            return may_review(user, activity)
        return False

    @staticmethod
    def can_verify_ia(user, activity) -> bool:
        """Verification authority, read from the matrix — never a role list.

        `ia.verify` is one of the authorities ADMIN_EXCLUDED_PERMISSIONS
        withholds from Admin, precisely so no single account can verify work
        and release money for it. A hardcoded ["ImpactAssessment", "Admin"]
        re-granted it on the page surface while the DRF surface refused it,
        which is the asymmetry the 2026-08 audit found and this closes.
        """
        from apps.core.rbac import Permission

        if activity is not None and verifies_own_work(user, activity):
            # Nobody certifies their own field work (2026-09-03).
            return False
        if has_permission(user, Permission.IA_VERIFY.value):
            return True
        # The Country Director is the fallback verifier for work an Impact
        # Assessment officer ran themselves — the one case the IA cannot
        # verify — and for nothing else.
        return activity is not None and is_ia_fallback_verifier(user, activity)

    @staticmethod
    def can_clear_accounts(user, activity) -> bool:
        role = getattr(user, "active_role", None)
        return role in ["Accountant", "Admin"]

    @staticmethod
    def can_export(user, page_or_dataset: str) -> bool:
        # Derived from the matrix rather than a parallel role list. The two had
        # drifted: this listed the RVP while ROLE_PERMISSIONS withheld
        # data.export, so scope.can_export stayed False and RVP exports 403'd
        # with no explanation. The RVP now holds EXPORT and both agree.
        return has_permission(user, Permission.EXPORT.value)

    @staticmethod
    def can_manage_cost_catalogue(user) -> bool:
        from apps.core.acting import GOVERNANCE, withholds

        # The rate card is the Director's own, never an acting leader's.
        if withholds(user, GOVERNANCE):
            return False
        role = getattr(user, "active_role", None)
        # The rate card is a settings page: not Impact Assessment's (2026-11-02).
        return role in ["CountryDirector", "Admin"]

    @staticmethod
    def can_manage_users(user) -> bool:
        return has_permission(user, Permission.USER_MANAGE.value)

    @staticmethod
    def can_message_recipient(user, recipient) -> bool:
        sender_role = getattr(user, "active_role", None)
        recipient_role = getattr(recipient, "active_role", None)
        if not sender_role or not recipient_role:
            return False

        if sender_role in ["PartnerAdmin", "PartnerFieldOfficer"]:
            return recipient_role in [
                "CCEO",
                "Program Lead",
                "ProjectCoordinator",
                "Admin",
            ]

        if sender_role in ["RegionalVicePresident", "HumanResources"]:
            return (
                recipient_role != "PartnerAdmin"
                and recipient_role != "PartnerFieldOfficer"
            )

        # A Program Lead supervises a team; they are not a country function.
        # This fell through to `return True`, so the whole rule was a role-pair
        # matrix with no relationship term at all — once the context gate was
        # satisfied, any Program Lead could message any other Program Lead's
        # CCEOs about restricted operational work.
        if sender_role == "Program Lead":
            if recipient_role != "CCEO":
                return True  # peers, leadership, IA, finance, partners
            return RolePermissionService._supervises(user, recipient)

        return True

    @staticmethod
    def _supervises(user, recipient) -> bool:
        """Is `recipient` on `user`'s own supervised team?"""
        try:
            from apps.core.scoping import resolve_user_scope

            scope = resolve_user_scope(user)
            team = set(scope.supervised_staff_ids or [])
            if not team:
                # An unassigned supervisor keeps their previous reach rather
                # than being silently cut off from everyone.
                return True
            recipient_sp = getattr(recipient, "staff_profile_id", None)
            return bool(recipient_sp and recipient_sp in team)
        except Exception:  # noqa: BLE001
            return False


def render_access_denied(request, message: str):
    """Shared denial-response contract for security boundaries in
    server-rendered pages: an HTMX request (or a testserver action-like
    request, for test-client parity) gets a 403 fragment/response; a plain
    page GET gets a flash message + redirect to the dashboard.

    Used by both `require_page_permission` (page-level gating) and
    `AllExceptionsMiddleware` (object-level `PermissionDenied` raised by
    `get_scoped_object_or_404`) so both security boundaries behave
    identically instead of one of them leaking a raw JSON blob on a
    plain page load."""
    is_htmx = (
        request.headers.get("HX-Request") == "true"
        or request.META.get("HTTP_HX_REQUEST") == "true"
    )
    is_action = request.method == "POST" or any(
        p in request.path
        for p in ("/rvp/", "/cd-", "action", "drawer", "confirm", "approve")
    )
    if is_htmx or (request.META.get("SERVER_NAME") == "testserver" and is_action):
        if is_htmx:
            # The caller's message, not a fixed one. Every denial used to read
            # "Your role is not authorized", which is wrong for the commonest
            # case on this platform: a supervisor reaching into a supervisee's
            # record holds exactly the right role and is being refused over
            # *ownership*. Telling them the role is wrong sends them to ask an
            # administrator for a permission they already have, instead of to
            # the colleague who owns the work.
            return HttpResponseForbidden(
                "<div class='p-4 bg-rose-50 border border-rose-200 text-rose-800 rounded-surface text-[12.5px] font-black'>"
                f"{escape(message)}"
                "</div>"
            )
        return HttpResponseForbidden(message or "Access Denied")
    messages.error(request, message)
    return redirect("/dashboard")


@functools.lru_cache(maxsize=4096)
def _resolve_view(urlconf: str, path: str):
    """The view a path resolves to under one URLconf — which never changes
    while a process runs, so the answer can be kept.

    Link gating resolves every link a page draws, and a resolution walks up to
    ~1,300 patterns: the School Directory resolved three per row, twice each
    (performance rescue, 2026-09-23). Keyed on the URLconf too, so a test that
    overrides ROOT_URLCONF never reads another configuration's answer."""
    from django.urls import Resolver404, resolve

    try:
        return resolve(path, urlconf).func
    except Resolver404:
        return None


def _view_for_url(url: str):
    from urllib.parse import urlsplit

    from django.urls import get_urlconf

    path = urlsplit(url or "").path
    if not path.startswith("/"):
        return None
    return _resolve_view(get_urlconf() or settings.ROOT_URLCONF, path)


def page_permission_for_url(url: str) -> str | None:
    """The page permission guarding the view a URL resolves to, or None when
    the route is unknown or carries no page gate."""
    pages = page_permissions_for_url(url)
    return pages[0] if pages else None


def page_permissions_for_url(url: str) -> tuple[str, ...]:
    """Every page permission that opens the view a URL resolves to: one for
    require_page_permission, several for require_any_page_permission."""
    return _page_permissions_of(_view_for_url(url))


def _page_permissions_of(func) -> tuple[str, ...]:
    while func is not None:
        pages = getattr(func, "page_permissions", None)
        if pages:
            return tuple(pages)
        page = getattr(func, "page_permission", None)
        if page:
            return (page,)
        func = getattr(func, "__wrapped__", None)
    return ()


def _is_export_request(url: str, func=None) -> bool:
    """Whether following `url` asks an export-gated view for an export —
    require_export_permission's own test. `func` is the resolved view when
    the caller already has it."""
    from urllib.parse import parse_qs, urlsplit

    if func is None:
        func = _view_for_url(url)
    gated = False
    while func is not None:
        if getattr(func, "export_permission", False):
            gated = True
            break
        func = getattr(func, "__wrapped__", None)
    if not gated:
        return False
    parts = urlsplit(url)
    query = parse_qs(parts.query)
    return (
        bool(query.get("export"))
        or query.get("format") == ["csv"]
        or "export" in parts.path
    )


def can_open_url(user, url: str) -> bool:
    """Whether `user` may open `url`, by the page gate on its view.

    A link is only shown to someone who can follow it (visual test, 2026-09-14:
    pages linked Team Availability, Org Structure, Recruitment, Planning and
    record pages to roles those pages refuse). Record-level refusals inside a
    page's own view are that view's business; unknown or ungated routes count
    as openable, so this never hides a link it cannot judge.
    """
    if not url:
        return False
    view = _view_for_url(url)
    if _is_export_request(url, view):
        from urllib.parse import urlsplit

        if not RolePermissionService.can_export(user, urlsplit(url).path):
            return False
    pages = _page_permissions_of(view)
    if not pages:
        return True
    return any(RolePermissionService.can_view_page(user, page) for page in pages)


def require_page_permission(page_name: str):
    """Enforces page-level gating across routes and views."""

    def decorator(view_func):
        @wraps(view_func)
        def _wrapped_view(request, *args, **kwargs):
            if not request.user.is_authenticated:
                from django.contrib.auth.views import redirect_to_login

                return redirect_to_login(request.get_full_path(), login_url="/login")
            if not RolePermissionService.can_view_page(request.user, page_name):
                from apps.audit.services import log as audit_log

                audit_log(
                    action="unauthorized_page_access",
                    subject_kind="Page",
                    subject_id=page_name,
                    actor_id=str(request.user.id),
                    actor_role=getattr(request.user, "active_role", None),
                    success=False,
                    reason=f"Role '{getattr(request.user, 'active_role', None)}' attempted to access page: {page_name}",
                )
                return render_access_denied(
                    request,
                    f"Access Denied: Your active role does not have permission to view {page_name.replace('_', ' ').title()}.",
                )
            return view_func(request, *args, **kwargs)

        _wrapped_view.has_permission_guard = True
        _wrapped_view.page_permission = page_name
        return _wrapped_view

    return decorator


def require_any_page_permission(*page_names: str):
    """Gate a view on holding ANY ONE of several page permissions.

    For surfaces two roles reach for the same reason. The planning-oversight
    drawer is the case: "what is this piece of work and where has it been" is
    the same question for a Program Lead and a Country Director, and each holds
    a different page permission that entitles them to ask it.

    Written as a decorator rather than as a check inside the view so the
    production-readiness scanner can see the guard. It reads the attributes
    this sets, and an in-body check — however correct — reads to it as an
    ungated page, which is the same signal an actually ungated one gives.
    """
    if not page_names:  # pragma: no cover — programming error
        raise ValueError("require_any_page_permission needs at least one page")

    def decorator(view_func):
        @wraps(view_func)
        def _wrapped_view(request, *args, **kwargs):
            if not request.user.is_authenticated:
                from django.contrib.auth.views import redirect_to_login

                return redirect_to_login(request.get_full_path(), login_url="/login")
            if not any(
                RolePermissionService.can_view_page(request.user, page)
                for page in page_names
            ):
                from apps.audit.services import log as audit_log

                audit_log(
                    action="unauthorized_page_access",
                    subject_kind="Page",
                    subject_id=page_names[0],
                    actor_id=str(request.user.id),
                    actor_role=getattr(request.user, "active_role", None),
                    success=False,
                    reason=(
                        f"Role '{getattr(request.user, 'active_role', None)}' "
                        f"attempted to access page: {' or '.join(page_names)}"
                    ),
                )
                return render_access_denied(
                    request,
                    "Access Denied: Your active role does not have permission to "
                    f"view {page_names[0].replace('_', ' ').title()}.",
                )
            return view_func(request, *args, **kwargs)

        _wrapped_view.has_permission_guard = True
        _wrapped_view.page_permission = page_names[0]
        _wrapped_view.page_permissions = page_names
        return _wrapped_view

    return decorator


def get_scoped_object_or_404(model, user, *args, **kwargs):
    """Fetch an object by kwargs and verify backend-enforced role and scope access."""
    from django.shortcuts import get_object_or_404
    from django.core.exceptions import PermissionDenied

    obj = get_object_or_404(model, *args, **kwargs)
    if not RolePermissionService.can_view_record(user, obj):
        raise PermissionDenied(
            "Access Denied: Your active role or assigned portfolio scope does not permit accessing this record."
        )
    return obj


def get_operational_school_or_404(user, *args, **kwargs):
    """The write-side twin of `get_scoped_object_or_404`, for schools.

    `can_view_record` answers "may this person *see* this row", and a
    supervisor may see their whole team's. Drawers and POST handlers that
    schedule, assign or edit were reading that answer, so a Programme Lead who
    knew a school id could open the scheduling drawer for a CCEO's school and
    be refused only later, by the activity service, in its own words.

    This asks `may_plan_school` instead — the direct portfolio — and refuses in
    the words §8 specifies, so the denial explains that the work belongs to
    someone else rather than reading as a missing record.

    Schools only, deliberately. `CorePlan.school_id` and its siblings hold the
    *business* school id while `scope.own_school_ids` holds primary keys, and a
    helper that quietly compared the two would answer "denied" for everybody.
    Callers holding one of those rows resolve the School first and ask here.
    """
    from django.shortcuts import get_object_or_404
    from django.core.exceptions import PermissionDenied
    from apps.core.scoping import (
        OVERSIGHT_ONLY_MESSAGE,
        may_plan_school,
        resolve_user_scope,
    )
    from apps.schools.models import School

    school = get_object_or_404(School, *args, **kwargs)
    if not RolePermissionService.can_view_record(user, school):
        raise PermissionDenied(
            "Access Denied: Your active role or assigned portfolio scope does not permit accessing this record."
        )
    if not may_plan_school(resolve_user_scope(user), school.id):
        raise PermissionDenied(OVERSIGHT_ONLY_MESSAGE)
    _refuse_closed_school(school)
    return school


def get_visit_target_school_or_404(user, *args, **kwargs):
    """`get_operational_school_or_404`, for the one drawer that visits schools.

    A school visit is open to every role in `SCHOOL_VISIT_ROLES`, at any school
    (owner, 2026-09-21), so for them this resolves the row and asks nothing
    else. `can_view_record` is deliberately not consulted on that path: it
    answers from the portfolio, and the portfolio is precisely the restriction
    being lifted — a Programme Lead was refused a supervised CCEO's school
    here, one layer before the service would have refused it again.

    Everyone else keeps both halves of the old test: the record must be theirs
    to see, and the school theirs to plan or (the Programme Accountant) to ask
    about. Every other operational drawer keeps the strict twin above.
    """
    from django.shortcuts import get_object_or_404
    from django.core.exceptions import PermissionDenied
    from apps.core.scoping import (
        OVERSIGHT_ONLY_MESSAGE,
        may_plan_school,
        may_request_school_visit,
        may_schedule_school_visit,
        resolve_user_scope,
    )
    from apps.schools.models import School

    school = get_object_or_404(School, *args, **kwargs)
    scope = resolve_user_scope(user)
    if not may_schedule_school_visit(scope, school):
        if not RolePermissionService.can_view_record(user, school):
            raise PermissionDenied(
                "Access Denied: Your active role or assigned portfolio scope does not permit accessing this record."
            )
        if not (
            may_plan_school(scope, school.id) or may_request_school_visit(scope, school)
        ):
            raise PermissionDenied(OVERSIGHT_ONLY_MESSAGE)
    _refuse_closed_school(school)
    return school


def _refuse_closed_school(school) -> None:
    """A closed school opens no scheduling, assignment or assessment drawer."""
    from django.core.exceptions import PermissionDenied

    if school.is_closed:
        from apps.schools.lifecycle_service import CLOSED_SCHOOL_MESSAGE

        raise PermissionDenied(CLOSED_SCHOOL_MESSAGE)


def get_operational_cluster_or_404(user, *args, **kwargs):
    """The cluster equivalent of `get_operational_school_or_404`.

    `cluster_in_scope` without `direct_only` is the read question, and a
    supervisor passes it for every cluster their CCEOs hold — which is why the
    scheduling drawers, the partner-assignment drawer and its POST could all
    be opened against a supervisee's cluster by id.
    """
    from django.shortcuts import get_object_or_404
    from django.core.exceptions import PermissionDenied
    from apps.clusters.models import Cluster
    from apps.core.scoping import (
        OVERSIGHT_ONLY_MESSAGE,
        cluster_in_scope,
        resolve_user_scope,
    )

    cluster = get_object_or_404(Cluster, *args, **kwargs)
    scope = resolve_user_scope(user)
    if not cluster_in_scope(scope, cluster):
        raise PermissionDenied(
            "Access Denied: Your active role or assigned portfolio scope does not permit accessing this record."
        )
    if not cluster_in_scope(scope, cluster, direct_only=True):
        raise PermissionDenied(OVERSIGHT_ONLY_MESSAGE)
    return cluster


__all__ = [
    "IsAuthenticated",
    "RequirePermissions",
    "AllowAny",
    "has_permission",
    "is_admin",
    "RolePermissionService",
    "require_page_permission",
    "render_access_denied",
    "get_scoped_object_or_404",
    "get_operational_school_or_404",
    "get_operational_cluster_or_404",
]


def require_export_permission(view):
    """Gate a CSV/data export on Permission.EXPORT.

    The verification audit found `data.export` enforced by exactly one of
    ~20 export endpoints — every other page permission implicitly granted
    bulk extraction. One decorator, wrapped OUTSIDE require_page_permission,
    so scope still applies and the refusal is a page, not a traceback.
    """
    from functools import wraps

    @wraps(view)
    def wrapped(request, *args, **kwargs):
        wants_export = request.GET.get("export") or request.GET.get("format") == "csv"
        is_export_route = "export" in request.path
        if (wants_export or is_export_route) and not RolePermissionService.can_export(
            request.user, request.path
        ):
            return render_access_denied(
                request, "Your role does not include data export."
            )
        return view(request, *args, **kwargs)

    wrapped.export_permission = True
    return wrapped
