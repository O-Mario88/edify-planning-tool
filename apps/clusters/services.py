"""
Clusters service — ports the legacy clusters.service business logic.

Scope-constrained list, create, school assignment, eligibility, recommendations,
and per-cluster intelligence. The one-active-cluster-per-sub-county rule (§10)
was lifted on 2026-09-11 (81bd28f9): several clusters may work the same
sub-county. What remains is the district boundary — a school joins a cluster in
its own district — and the portfolio boundary, enforced in
``set_school_cluster_membership``.
"""

from __future__ import annotations

from apps.core.metrics import render_precomputed_metric_item
from apps.schools.lifecycle_models import OPERATING_STATUSES

from apps.core.activity_types import (
    COMPLETED_WORK_STATUSES,
    TRAINING_TYPES,
    VISIT_TYPES,
)
import re
from collections import defaultdict

from django.db import transaction
from django.db.models import Avg, Count, Max, Min, Prefetch, Q, Sum

from apps.core.enums import ClusterRecordStatus, SsaIntervention
from apps.core.exceptions import BadRequest, Forbidden, NotFoundError
from apps.core.fy import fy_options, get_operational_fy
from apps.core.rbac import Permission
from apps.core.scoping import cluster_queryset, id_list, resolve_user_scope
from apps.geography.models import District, SubCounty
from apps.planning.visit_gate import OWN_TABLE_SCHOOL_TYPES
from apps.schools.models import School
from apps.ssa.presentation import build_ssa_score_summary
from apps.ssa.models import SsaRecord, SsaScore

from .models import Cluster, ClusterSubCounty, SchoolClusterAssignment
from apps.schools.lifecycle_service import active_schools as operating_schools


def _latest_confirmed_ssa(school):
    """The canonical latest-SSA lookup for cluster intelligence.

    Delegates to apps.ssa.services.latest_applicable_record so cluster
    surfaces obey the same rule as every other decision surface: only a
    CONFIRMED record may rank, justify or gate work, and the newest record
    is chosen with a deterministic (-date_of_ssa, -created_at) tiebreak.

    These call sites previously filtered on deleted_at alone and ordered by
    date only, so an unverified upload could drive a cluster's average and
    weakest-intervention ranking — while the per-school table on the same
    page already excluded unverified records, letting one page disagree
    with itself about the same schools.
    """
    from apps.ssa.services import latest_applicable_record

    return latest_applicable_record(school)


def _latest_confirmed_ssa_map(schools):
    """Batched `_latest_confirmed_ssa` for a set of schools, scores included.

    Same canonical rule, one query instead of two per school. Schools with no
    confirmed record are absent from the mapping rather than present with a
    zero -- a missing measurement must never read as a bad one.
    """
    from apps.ssa.services import latest_applicable_records

    return latest_applicable_records(schools, with_scores=True)


def cluster_creation_district_ids(principal) -> set[str]:
    """Districts where ``principal`` may create a cluster.

    ``scope.district_ids`` is a read scope: for a Program Lead it contains the
    districts of every supervised CCEO as well as the lead's own portfolio.
    Creating a cluster is a write, so any user who actually has a school
    portfolio is limited to districts represented by their directly assigned,
    operational schools. A user without a school portfolio receives no
    creation districts; broad oversight visibility is not cluster-creation
    authority.
    """
    from apps.accounts.models import StaffSchoolAssignment

    staff_id = getattr(principal, "staff_profile_id", None)
    if not staff_id:
        return set()

    assignments = StaffSchoolAssignment.objects.filter(staff_id=staff_id)
    if not assignments.exists():
        return set()

    assigned_school_ids = assignments.values("school_id")
    return set(
        School.objects.filter(
            id__in=assigned_school_ids,
            deleted_at__isnull=True,
            operational_status__in=("active", "reopened"),
        )
        .exclude(district_id__isnull=True)
        .values_list("district_id", flat=True)
        .distinct()
    )


def list_clusters(principal) -> list[dict]:
    """List active/needs_review clusters within scope, with school counts + SSA.

    The operational list — `GET /api/clusters`, the same set the Clusters page
    shows — so it answers the write question. An API that returned a wider set
    than the page would be the bypass §8 is about: knowing a cluster id is not
    supposed to be worth more than seeing it in the UI.
    """
    scope = resolve_user_scope(principal)
    base = Cluster.objects.filter(
        deleted_at__isnull=True, status__in=["active", "needs_review"]
    )
    scoped = cluster_queryset(scope, base=base, direct_only=True)
    clusters = list(
        (scoped if scoped is not None else base.none())
        .select_related("district", "sub_county")
        .prefetch_related("covered_sub_counties__sub_county")
        .order_by("name")[:1000]  # safety bound
    )
    cluster_ids = [cluster.id for cluster in clusters]
    school_counts = {
        row["cluster_id"]: row["count"]
        for row in operating_schools()
        .filter(cluster_id__in=cluster_ids)
        .values("cluster_id")
        .annotate(count=Count("id"))
    }
    completed_ssa_counts = {
        row["cluster_id"]: row["count"]
        for row in operating_schools()
        .filter(cluster_id__in=cluster_ids, current_fy_ssa_status="done")
        .values("cluster_id")
        .annotate(count=Count("id"))
    }
    out = []
    for c in clusters:
        out.append(
            {
                "id": c.id,
                "name": c.name,
                "clusterType": c.cluster_type,
                "status": c.status,
                "district": {"name": c.district.name} if c.district_id else None,
                "subCounty": {"name": c.sub_county.name} if c.sub_county_id else None,
                "subCountyName": c.sub_county_name,
                "responsibleStaffId": c.responsible_staff_id,
                "clusterLeaderName": c.cluster_leader_name,
                "clusterLeaderPhone": c.cluster_leader_phone,
                "subCounties": [
                    x.sub_county.name for x in c.covered_sub_counties.all()
                ],
                "subCountyIds": [x.sub_county_id for x in c.covered_sub_counties.all()],
                "schoolCount": school_counts.get(c.id, 0),
                "schoolsWithSsa": completed_ssa_counts.get(c.id, 0),
            }
        )
    return out


def _cluster_card(c: Cluster) -> dict:
    sub_counties_list = [x.sub_county.name for x in c.covered_sub_counties.all()]
    return {
        "id": c.id,
        "name": c.name,
        "district": c.district.name if c.district_id else None,
        "status": c.status,
        "clusterType": c.cluster_type,
        "subCounty": ", ".join(sub_counties_list)
        if sub_counties_list
        else (
            (c.sub_county.name if c.sub_county_id else None)
            or c.sub_county_name
            or "District-level cluster"
        ),
        "subCounties": sub_counties_list,
        "clusterLeaderName": c.cluster_leader_name,
        "clusterLeaderPhone": c.cluster_leader_phone,
        "schoolCount": getattr(c, "school_count", 0),
    }


def recommendations(school_id: str, principal) -> dict:
    """Cluster recommendations for a school (same sub-county + district).

    The direct portfolio: every recommendation here ends in an assignment, and
    `assign_school` refuses a school this person does not own. Recommending
    what the save will reject is the drawer-promises-what-the-service-refuses
    shape the cluster rules exist to prevent.
    """
    from apps.core.scoping import direct_portfolio_schools

    scope = resolve_user_scope(principal)
    base = direct_portfolio_schools(scope)
    qs = base if base is not None else School.objects.none()
    school = qs.filter(school_id=school_id).select_related("sub_county").first()
    if not school:
        raise NotFoundError("School not found or outside scope")

    active = Q(deleted_at__isnull=True, status="active")
    same_sub: list[Cluster] = []
    if school.sub_county_id:
        same_sub = list(
            Cluster.objects.filter(active)
            .filter(
                Q(sub_county_id=school.sub_county_id)
                | Q(covered_sub_counties__sub_county_id=school.sub_county_id)
            )
            .distinct()
            .select_related("district", "sub_county")
            .prefetch_related("covered_sub_counties__sub_county")
            .annotate(school_count=Count("assignments"))
        )
    same_sub_ids = {c.id for c in same_sub}
    same_district = [
        c
        for c in Cluster.objects.filter(active, district_id=school.district_id)
        .exclude(id__in=same_sub_ids)
        .select_related("district", "sub_county")
        .prefetch_related("covered_sub_counties__sub_county")
        .annotate(school_count=Count("assignments"))
    ]

    return {
        "schoolId": school_id,
        "district": school.district_id,
        "subCounty": school.sub_county.name if school.sub_county_id else None,
        "sameSubCounty": [_cluster_card(c) for c in same_sub],
        "sameDistrict": [_cluster_card(c) for c in same_district],
        "canCreate": Permission.CLUSTER_ASSIGN.value in scope.permissions,
        "hint": (
            f"No eligible cluster exists for this school's sub-county ({school.sub_county.name}). Create one."
            if not same_sub and school.sub_county_id
            else None
        ),
    }


def eligible_for_school(school_id: str, principal) -> dict:
    r = recommendations(school_id, principal)
    return {
        "schoolId": school_id,
        "subCounty": r["subCounty"],
        "eligible": r["sameSubCounty"],
        "districtAlternatives": r["sameDistrict"],
        "canCreate": r["canCreate"],
        "hint": r["hint"],
    }


#: A cluster in either of these statuses holds its sub-counties. `needs_review`
#: is included deliberately: an overridden overlap is still an occupancy, and
#: treating it as free would let a second override stack silently on the first.
CLUSTER_HOLDING_STATUSES = ("active", "needs_review")


def covered_sub_counties(district_id: str | None = None) -> dict[str, str]:
    """Sub-counties an existing cluster already covers → that cluster's name.

    One source for the rule, read by both the validator below and the create
    drawer. The rule was previously expressed only inside create_cluster, so
    the UI happily offered a sub-county that was already taken and the person
    found out by submitting the form and receiving a 400 — the answer existed,
    it was just withheld until after the work.

    Covers both shapes of occupancy: the cluster's primary `sub_county` and
    every row in its multi-sub-county `covered_sub_counties`.
    """
    clusters = Cluster.objects.filter(
        deleted_at__isnull=True, status__in=CLUSTER_HOLDING_STATUSES
    )
    if district_id:
        clusters = clusters.filter(district_id=district_id)

    covered: dict[str, str] = {}
    for cluster_id, name, primary_id in clusters.values_list(
        "id", "name", "sub_county_id"
    ):
        if primary_id:
            covered.setdefault(str(primary_id), name)
    for sub_county_id, name in ClusterSubCounty.objects.filter(
        cluster__in=clusters
    ).values_list("sub_county_id", "cluster__name"):
        covered.setdefault(str(sub_county_id), name)
    return covered


def create_cluster(data: dict, principal) -> dict:
    """Create a cluster. Validates district↔region and sub-county↔district;
    the sub-county uniqueness rule was lifted on 2026-09-11, so no override
    path exists any more."""
    region_id = data.get("regionId")
    district_id = data.get("districtId")
    district = District.objects.filter(id=district_id).first()
    if not district or district.region_id != region_id:
        raise BadRequest("district does not belong to region")

    allowed_district_ids = cluster_creation_district_ids(principal)
    if district_id not in allowed_district_ids:
        raise Forbidden("District outside your scope")

    sub_ids = []
    if data.get("subCountyIds"):
        sub_ids = list(dict.fromkeys(data["subCountyIds"]))
    elif data.get("subCountyId"):
        sub_ids = [data["subCountyId"]]

    # Sub-county is OPTIONAL. District + Name are the only hard requirements.
    subs = []
    primary = None
    if sub_ids:
        subs = list(SubCounty.objects.filter(id__in=sub_ids))
        if len(subs) != len(set(sub_ids)):
            raise BadRequest("Unknown sub-county")
        for sc in subs:
            if sc.district_id != district_id:
                raise BadRequest("sub-county does not belong to district")
        primary = next(s for s in subs if s.id == sub_ids[0])

    default_name = f"{primary.name} Cluster" if primary else f"{district.name} Cluster"
    cluster_name = (data.get("name") or default_name).strip()
    if Cluster.objects.filter(
        district_id=district_id,
        name__iexact=cluster_name,
        deleted_at__isnull=True,
    ).exists():
        raise BadRequest("A cluster with this name already exists in this district.")

    with transaction.atomic():
        cluster = Cluster.objects.create(
            name=cluster_name,
            region_id=region_id,
            district_id=district_id,
            sub_county=primary,
            sub_county_name=primary.name if primary else None,
            cluster_type=data.get("clusterType", "mixed"),
            status=ClusterRecordStatus.ACTIVE,
            responsible_staff_id=data.get("responsibleStaffId"),
            cluster_leader_name=data.get("clusterLeaderName"),
            cluster_leader_phone=data.get("clusterLeaderPhone"),
        )
        if sub_ids:
            ClusterSubCounty.objects.bulk_create(
                [
                    ClusterSubCounty(cluster=cluster, sub_county_id=sid)
                    for sid in sub_ids
                ]
            )
    return _cluster_card(cluster)


def may_edit_cluster_profile(cluster, principal) -> bool:
    """Use the same ownership rule for the edit control, drawer and save.

    An owned cluster is editable by its owner (and country roles). An unowned
    cluster can be picked up, but only from inside the editor's own portfolio
    — the same carve-out `cluster_in_scope(..., direct_only=True)` makes.
    Without that bound, anyone with planning access could post an edit for an
    unowned cluster in any district and name themselves responsible for it,
    because `update_cluster` skips its district check when the district is
    unchanged.
    """
    from apps.core.scoping import cluster_in_scope, cluster_owner_ids

    scope = resolve_user_scope(principal)
    if scope.country_scope:
        return True
    owner = (cluster.responsible_staff_id or "").strip()
    if owner:
        return owner in cluster_owner_ids(scope, direct_only=True)
    # A regional role reads its region's clusters and holds none of them.
    if scope.region_scope:
        return False
    return not scope.can_view_summary_only and cluster_in_scope(
        scope, cluster, direct_only=True
    )


def update_cluster(cluster_id: str, data: dict, principal) -> dict:
    """Update an existing cluster details and covered sub-counties."""
    from apps.core.exceptions import NotFoundError, BadRequest, Forbidden

    cluster = Cluster.objects.filter(id=cluster_id, deleted_at__isnull=True).first()
    if not cluster:
        raise NotFoundError("Cluster not found")

    if not may_edit_cluster_profile(cluster, principal):
        raise Forbidden(
            "That cluster belongs to another staff member. Ask them, or "
            "transfer it through the cluster-transfer workflow."
        )

    previous_district_id = cluster.district_id
    region_id = data.get("regionId")
    district_id = data.get("districtId")
    if district_id:
        district = District.objects.filter(id=district_id).first()
        if not district:
            raise BadRequest("Unknown district")
        if region_id and district.region_id != region_id:
            raise BadRequest("district does not belong to region")
        cluster.district = district
        if not region_id:
            region_id = district.region_id
        cluster.region_id = region_id

    scope = resolve_user_scope(principal)
    if (
        district_id
        and district_id != previous_district_id
        and not scope.country_scope
        and district_id not in scope.district_ids
    ):
        raise Forbidden("District outside your scope")

    if "name" in data:
        cluster.name = data["name"]
    if "clusterType" in data:
        cluster.cluster_type = data["clusterType"]
    if "clusterLeaderName" in data:
        cluster.cluster_leader_name = data["clusterLeaderName"]
    if "clusterLeaderPhone" in data:
        cluster.cluster_leader_phone = data["clusterLeaderPhone"]
    if "responsibleStaffId" in data:
        cluster.responsible_staff_id = data["responsibleStaffId"]

    # Sub-counties
    if "subCountyIds" in data:
        sub_ids = list(dict.fromkeys(data["subCountyIds"]))
        subs = list(SubCounty.objects.filter(id__in=sub_ids))
        for sc in subs:
            if sc.district_id != cluster.district_id:
                raise BadRequest("sub-county does not belong to district")

        with transaction.atomic():
            # Delete old joins
            ClusterSubCounty.objects.filter(cluster=cluster).delete()
            # Set primary
            if subs:
                cluster.sub_county = subs[0]
                cluster.sub_county_name = subs[0].name
                # Create new joins
                ClusterSubCounty.objects.bulk_create(
                    [
                        ClusterSubCounty(cluster=cluster, sub_county_id=sid)
                        for sid in sub_ids
                    ]
                )
            else:
                cluster.sub_county = None
                cluster.sub_county_name = None
            cluster.save()
    else:
        cluster.save()

    return _cluster_card(cluster)


def create_from_school(data: dict, principal) -> dict:
    """Create a cluster seeded from a school (uses the school's geography)."""
    school = School.objects.filter(school_id=data.get("schoolId")).first()
    if not school:
        raise BadRequest("Unknown school.")
    payload = {
        "name": data.get("name") or f"{school.name} Cluster",
        "regionId": school.region_id,
        "districtId": school.district_id,
        "clusterType": data.get("clusterType", "mixed"),
        "responsibleStaffId": data.get("responsibleStaffId"),
        "clusterLeaderName": data.get("clusterLeaderName"),
        "clusterLeaderPhone": data.get("clusterLeaderPhone"),
    }
    # Only pass sub-county if the school actually has one.
    if school.sub_county_id:
        payload["subCountyId"] = school.sub_county_id
    return create_cluster(payload, principal)


def set_school_cluster_membership(
    school,
    cluster,
    assigned_by: str,
    *,
    reason: str = "",
    actor_role: str = "",
    notify: bool = True,
):
    """Apply the only supported operational cluster-membership transition.

    ``School.cluster_id`` is the canonical membership source used by scope,
    planning, activities and analytics. ``SchoolClusterAssignment`` is kept as
    a deterministic compatibility/audit projection for older records; readers
    must never use it to decide membership. The school row is locked so two
    concurrent assignments cannot leave competing cluster records behind.

    Where a school may join is decided by WHO IS RESPONSIBLE FOR IT, not by
    where it sits (owner, 2026-09-21). A school joins any active cluster
    belonging to the staff member responsible for the school, in any district.
    District lines used to gate this — a cluster served its own district plus
    whatever neighbouring ones the Country Director had approved — which meant
    a CCEO could not group their own schools when the sensible cluster centre
    lay across a border nobody had approved yet.

    The catchment is still recorded, because "this membership crosses a
    district, and by what relationship" remains worth knowing: it rides the
    audit entry, the membership history and the drawer's labels. It no longer
    refuses anything.

    Country is still a boundary, and so is the portfolio: a cluster owned by
    another staff member needs a transfer, not an assignment. The school's own
    geography is never touched here. Every change opens or closes a row in the
    membership history with the actor, role and reason.
    """
    from apps.clusters.catchment import country_of_district, serving_match

    if cluster and (cluster.deleted_at or cluster.status != ClusterRecordStatus.ACTIVE):
        raise BadRequest("A school can only be assigned to an active cluster.")
    match = None
    if cluster:
        cluster_district = getattr(cluster, "district", None)
        school_district = getattr(school, "district", None)
        if (
            cluster_district is not None
            and school_district is not None
            and country_of_district(cluster_district)
            != country_of_district(school_district)
        ):
            raise BadRequest("A school can only join a cluster in its own country.")
        # Descriptive, not a gate: None simply means this membership crosses
        # a district line nobody has formally approved, which is now an
        # ordinary thing for a portfolio to do. The audit entry and the
        # membership history record it either way.
        match = serving_match(cluster, school.district_id)

    with transaction.atomic():
        school = School.objects.select_for_update().get(pk=school.pk)
        if cluster:
            from apps.clusters.eligibility import (
                owner_id_variants,
                portfolio_owner_profile_id,
            )

            cluster = Cluster.objects.select_for_update().get(pk=cluster.pk)
            portfolio_owner_id = portfolio_owner_profile_id(school)
            owner_variants = owner_id_variants(portfolio_owner_id or "")
            cluster_owner = (cluster.responsible_staff_id or "").strip()

            # An unowned cluster is claimed by its first portfolio. An empty
            # cluster with an explicit owner is *not* unowned: silently
            # replacing that owner would let the first assignment bypass the
            # same portfolio boundary enforced for every later member.
            if portfolio_owner_id and not cluster_owner:
                if cluster_owner != portfolio_owner_id:
                    cluster.responsible_staff_id = portfolio_owner_id
                    cluster.save(update_fields=["responsible_staff_id", "updated_at"])
                cluster_owner = portfolio_owner_id

            if cluster_owner and cluster_owner not in owner_variants:
                raise BadRequest(
                    "That cluster belongs to another staff member. A school joins "
                    "a cluster owned by the person responsible for the school; "
                    "moving it across portfolios needs a transfer."
                )

        old_cluster_id = school.cluster_id
        target_cluster_id = cluster.id if cluster else None
        school.cluster_id = target_cluster_id
        school.cluster_status = "clustered" if target_cluster_id else "unclustered"
        # ``School.save`` derives quality/readiness using the canonical pointer;
        # include those derived fields so the UI cannot retain a stale badge.
        school.save(
            update_fields=[
                "cluster_id",
                "cluster_status",
                "planning_readiness",
                "data_quality_score",
                "data_quality_status",
                "updated_at",
            ]
        )
        assignments = SchoolClusterAssignment.objects.select_for_update().filter(
            school=school
        )
        assignments.delete()
        if cluster:
            SchoolClusterAssignment.objects.create(
                school=school, cluster=cluster, assigned_by=assigned_by
            )
            # The cluster now demonstrably works in this school's sub-county,
            # so it says so. Without this the first assignment teaches the
            # cluster nothing: the next school in the same sub-county is
            # offered the same manual list, and a later edit to *this* school's
            # sub-county finds its own cluster not covering it and unclusters
            # it. Declining is normal (another cluster already claims the
            # ground, the coverage is already there, or the school joined
            # across a district border) and is not an error.
            from apps.clusters.eligibility import declare_sub_county_coverage

            declare_sub_county_coverage(cluster, school.sub_county_id)

        from apps.clusters.membership_history import sync_membership_history

        if old_cluster_id != target_cluster_id:
            if target_cluster_id and old_cluster_id:
                verb = "changed"
            elif target_cluster_id:
                verb = "added"
            else:
                verb = "removed"
            sync_membership_history(
                school,
                actor_id=assigned_by or "",
                actor_role=actor_role or "",
                reason=reason or f"Cluster membership {verb}.",
            )

    if old_cluster_id != target_cluster_id:
        # Audit here (the canonical service), not per-caller — audit found
        # only 3 of 6+ call sites (REST APIs, bulk-assign, and critically
        # the school-edit-drawer's cluster dropdown) bolted this on ad hoc
        # in view code, leaving most paths silently unaudited.
        from apps.audit.services import log as audit_log

        audit_log(
            action="cluster.membership_changed",
            subject_kind="school",
            subject_id=school.id,
            actor_id=assigned_by,
            actor_role=actor_role or None,
            reason=reason or None,
            payload={
                "oldClusterId": old_cluster_id,
                "newClusterId": target_cluster_id,
                "previous": {"clusterId": old_cluster_id},
                "new": {
                    "clusterId": target_cluster_id,
                    "relationship": match.relationship_type if match else None,
                    "crossDistrict": bool(match and match.is_cross_district),
                    "schoolDistrictId": school.district_id,
                    "clusterDistrictId": cluster.district_id if cluster else None,
                },
            },
        )
        if notify:
            _notify_membership_change(
                school, cluster, old_cluster_id, match, assigned_by
            )
    return school


def _notify_membership_change(school, cluster, old_cluster_id, match, actor_id):
    """Tell the school's owner (when someone else changed it) and, for a
    cross-district membership, their supervisor. Information only."""
    import logging

    try:
        from apps.accounts.models import StaffProfile, StaffSupervisorAssignment
        from apps.notifications.services import WorkflowNotificationService

        owner = (
            StaffProfile.objects.filter(
                Q(id=school.account_owner_id) | Q(user_id=school.account_owner_id)
            )
            .select_related("user")
            .first()
            if school.account_owner_id
            else None
        )
        recipients = []
        if owner and owner.user_id and owner.user_id != actor_id:
            recipients.append(owner.user_id)
        where = cluster.name if cluster else "no cluster"
        if recipients:
            WorkflowNotificationService.trigger(
                event_type="school_cluster_membership_changed",
                category="cluster",
                priority="normal",
                title="School cluster changed",
                body=f"{school.name} is now in {where}.",
                context_type="School",
                context_id=school.id,
                recipients=recipients,
            )
        if cluster and match and match.is_cross_district and owner:
            supervisors = list(
                StaffSupervisorAssignment.objects.filter(
                    supervisee_id=owner.id
                ).values_list("supervisor__user_id", flat=True)
            )
            supervisors = [s for s in supervisors if s and s != actor_id]
            if supervisors:
                WorkflowNotificationService.trigger(
                    event_type="school_cross_district_cluster",
                    category="cluster",
                    priority="normal",
                    title="Cross-district cluster membership",
                    body=(
                        f"{school.name} joined {cluster.name}, which serves its "
                        "district under an approved neighbouring-district catchment."
                    ),
                    context_type="School",
                    context_id=school.id,
                    recipients=supervisors,
                )
    except Exception:  # noqa: BLE001 - information never undoes a membership
        logging.getLogger(__name__).warning(
            "cluster membership notification failed for %s", school.id, exc_info=True
        )


def sync_school_cluster_assignment(school, cluster, assigned_by: str):
    """Compatibility wrapper for legacy callers.

    New callers should use :func:`set_school_cluster_membership`; keeping this
    wrapper prevents a stale assignment row from becoming an alternate source
    of truth while existing integrations migrate.
    """
    return set_school_cluster_membership(school, cluster, assigned_by)


def assign_school(school_id: str, data: dict, principal) -> dict:
    """Assign a school to a cluster (POST /schools/:id/cluster + /clusters/assign)."""
    cluster_id = data.get("clusterId")
    if not cluster_id:
        raise BadRequest("clusterId is required.")
    # Both halves of this write follow direct ownership. Changing a school's
    # cluster edits the school record and consumes a slot in the cluster, so a
    # supervisor holding oversight of either side may not perform it — they
    # ask the CCEO who owns it. `direct_portfolio_schools` and the direct
    # cluster set are the same two sets the pickers offer.
    from apps.core.scoping import (
        OVERSIGHT_ONLY_MESSAGE,
        cluster_queryset,
        direct_portfolio_schools,
        or_empty,
    )

    scope = resolve_user_scope(principal)
    schools = direct_portfolio_schools(scope)
    school = or_empty(schools, School).filter(school_id=school_id).first()
    if not school:
        raise NotFoundError("School not found or outside your scope.")
    cluster = _scoped_cluster(cluster_id, principal)
    writable = cluster_queryset(scope, direct_only=True)
    if writable is None or not writable.filter(id=cluster.id).exists():
        raise Forbidden(OVERSIGHT_ONLY_MESSAGE)
    school = set_school_cluster_membership(
        school,
        cluster,
        principal.user_id,
        reason=(data.get("reason") or "").strip(),
        actor_role=getattr(principal, "active_role", "") or "",
    )
    return {"ok": True, "schoolId": school.school_id, "clusterId": cluster.id}


def assign(data: dict, principal) -> dict:
    """POST /clusters/assign — body {schoolId, clusterId}."""
    return assign_school(data.get("schoolId", ""), data, principal)


def remove_school_from_cluster(school_id: str, cluster_id: str, principal) -> dict:
    """Take a school out of its cluster (owner, 2026-09-15).

    The reverse of :func:`assign_school`, under the same rule: changing a
    school's cluster edits the school record and frees a slot in the
    cluster, so both halves must be in the caller's DIRECT portfolio; a
    supervisor with oversight of either side asks the CCEO who owns it. The
    school goes back to ``unclustered`` through the one membership service,
    so the audit trail and the derived readiness fields are written exactly
    as they are for any other move. ``school_id`` may be the row id or the
    human School ID -- the roster shows the one and the directory the other.
    """
    from apps.core.scoping import (
        OVERSIGHT_ONLY_MESSAGE,
        cluster_queryset,
        direct_portfolio_schools,
        or_empty,
    )

    scope = resolve_user_scope(principal)
    schools = direct_portfolio_schools(scope)
    school = (
        or_empty(schools, School)
        .filter(Q(id=school_id) | Q(school_id=school_id), deleted_at__isnull=True)
        .first()
    )
    if not school:
        raise NotFoundError("School not found or outside your scope.")
    cluster = _scoped_cluster(cluster_id, principal)
    writable = cluster_queryset(scope, direct_only=True)
    if writable is None or not writable.filter(id=cluster.id).exists():
        raise Forbidden(OVERSIGHT_ONLY_MESSAGE)
    if school.cluster_id != cluster.id:
        raise BadRequest(f"{school.name} is not in {cluster.name}.")
    school = set_school_cluster_membership(school, None, principal.user_id)
    return {"ok": True, "schoolId": school.school_id, "clusterId": cluster.id}


def _scoped_cluster(cluster_id: str, principal):
    """Resolve a cluster the caller is actually entitled to read.

    Five cluster read services accepted a `principal` and never used it, so
    holding the page permission was enough to open ANY cluster by id — school
    names, districts, enrolment, SSA averages and attendance for a portfolio
    you do not hold. The `cluster_detail` page is open to Partner users, which
    made it reachable from outside the organisation entirely.

    One resolver, so the guard cannot drift back out of four of the five.
    """
    from apps.core.scoping import cluster_in_scope, resolve_user_scope

    cluster = (
        Cluster.objects.filter(id=cluster_id, deleted_at__isnull=True)
        .select_related("district", "sub_county")
        .first()
    )
    if not cluster:
        raise NotFoundError("Cluster not found.")
    if principal is not None and not cluster_in_scope(
        resolve_user_scope(principal), cluster
    ):
        raise NotFoundError("Cluster not found.")
    return cluster


def cluster_schools(cluster_id: str, principal) -> list[dict]:
    """Schools in a cluster, enriched with 14 requested properties."""
    from apps.activities.models import Activity

    cluster = _scoped_cluster(cluster_id, principal)
    schools = (
        operating_schools()
        .filter(cluster_id=cluster.id)
        # Champion schools have their own table on Core Schools and take no
        # cluster training (owner, 2026-09-25).
        .exclude(school_type__in=OWN_TABLE_SCHOOL_TYPES)
        .select_related("district", "sub_county", "parish")
        .prefetch_related(
            Prefetch(
                "ssa_records",
                queryset=SsaRecord.objects.filter(
                    deleted_at__isnull=True,
                    verification_status="confirmed",
                )
                .prefetch_related("scores")
                .order_by("-date_of_ssa", "-created_at"),
                to_attr="confirmed_ssa_records",
            ),
            Prefetch(
                "activities",
                queryset=Activity.objects.filter(
                    activity_type__in=[*VISIT_TYPES, *TRAINING_TYPES],
                    status__in=COMPLETED_WORK_STATUSES,
                    deleted_at__isnull=True,
                ).only("id", "school_id", "activity_type", "planned_date"),
                to_attr="completed_school_activities",
            ),
        )
        .order_by("name")
    )

    # Query completed cluster activities to compute attendance rate
    cluster_activities = list(
        Activity.objects.filter(
            cluster=cluster,
            status__in=COMPLETED_WORK_STATUSES,
            activity_type__in=[
                "cluster_meeting",
                "training",
                "cluster_training",
                "core_training",
            ],
            deleted_at__isnull=True,
        )
    )
    total_meetings = sum(
        1 for a in cluster_activities if a.activity_type == "cluster_meeting"
    )
    total_trainings = sum(
        1
        for a in cluster_activities
        if a.activity_type in ["training", "cluster_training", "core_training"]
    )

    from apps.planning.visit_gate import visit_gates

    gate_map = visit_gates(schools)

    out = []
    for s in schools:
        # Canonical decision rule: confirmed SSA only (see
        # apps.ssa.services.latest_applicable_record) — cluster intelligence
        # previously ranked weakest areas from unverified uploads.
        latest_ssa = next(iter(s.confirmed_ssa_records), None)
        avg_score = None
        weakest_label = "None"
        struggling = []
        rec_action = "No recommended action (no SSA)"
        ssa_summary = build_ssa_score_summary([])

        if latest_ssa:
            scores = sorted(
                list(latest_ssa.scores.all()),
                key=lambda x: (x.score, x.intervention),
            )
            ssa_summary = build_ssa_score_summary(
                [
                    {"intervention": score.intervention, "score": score.score}
                    for score in scores
                ]
            )
            avg_score = ssa_summary["average_score"]
            if scores:
                weakest_label = scores[0].get_intervention_display()
                weakest_key = scores[0].intervention
                for idx, x in enumerate(scores):
                    if idx < 3 or x.score < 5.5:
                        struggling.append(
                            f"{x.get_intervention_display()}: {x.score:.1f}"
                        )
                if weakest_key == "leadership":
                    rec_action = "Schedule leadership-focused cluster training."
                else:
                    rec_action = f"Schedule {weakest_label}-focused school visit."

        # The relevant activities are prefetched once for the entire roster.
        # Filtering the related manager here used to issue two queries per
        # school (60 extra round trips for a 30-school cluster), even though
        # the unfiltered relation had already been prefetched.
        visit_dates = [
            activity.planned_date
            for activity in s.completed_school_activities
            if activity.activity_type in VISIT_TYPES and activity.planned_date
        ]
        training_dates = [
            activity.planned_date
            for activity in s.completed_school_activities
            if activity.activity_type in TRAINING_TYPES and activity.planned_date
        ]
        last_visit_date = (
            max(visit_dates).strftime("%Y-%m-%d") if visit_dates else "Never"
        )
        last_training_date = (
            max(training_dates).strftime("%Y-%m-%d") if training_dates else "Never"
        )

        # Assigned staff
        assigned_staff = "Unassigned"
        if s.account_owner_id:
            assigned_staff = s.account_owner_name_raw or s.account_owner_id
        gate = gate_map[s.id]

        # Calculate school-specific attendance counts
        attended_meetings = sum(
            1
            for a in cluster_activities
            if a.activity_type == "cluster_meeting"
            and s.id in (a.attended_school_ids or [])
        )
        attended_trainings = sum(
            1
            for a in cluster_activities
            if a.activity_type in ["training", "cluster_training", "core_training"]
            and s.id in (a.attended_school_ids or [])
        )

        out.append(
            {
                "id": s.id,
                "schoolId": s.school_id,
                "name": s.name,
                "district": s.district.name if s.district_id else None,
                "subCounty": s.sub_county.name if s.sub_county_id else None,
                "parish": s.parish.name if s.parish_id else None,
                "schoolType": s.school_type,
                "schoolTypeLabel": s.get_school_type_display(),
                "shippingAddress": s.shipping_address or "—",
                "enrolment": s.enrollment or 0,
                "phone": s.primary_contact_phone or s.school_phone or "—",
                "schoolContact": s.primary_contact_name or "—",
                "clusterName": cluster.name,
                "assignedStaff": assigned_staff,
                "currentSsaAverage": avg_score,
                "hasSsaScores": ssa_summary["has_scores"],
                "ssaAverageTone": ssa_summary["average_tone"],
                "ssaGroups": ssa_summary["groups"],
                "weakestSsaIntervention": weakest_label,
                "topStrugglingInterventions": struggling,
                "lastVisitDate": last_visit_date,
                "lastTrainingDate": last_training_date,
                "hasCompletedVisit": bool(visit_dates),
                "hasCompletedTraining": bool(training_dates),
                # The school's own visit rule (apps.planning.visit_gate), so
                # the roster's Schedule and Assign grey out like Planning's.
                "staffCanSchedule": not gate.staff_locked,
                "staffScheduleReason": gate.staff_locked_reason,
                "followUpVisitOpen": gate.staff_can_schedule,
                "followUpVisitReason": gate.staff_reason,
                "visitLock": gate.lock_label,
                "visitLockCode": gate.staff_code,
                "visitLockState": gate.lock_state,
                "visitLockLabel": gate.lock_state_label,
                "visitLockReason": gate.staff_reason if gate.is_locked else "",
                "canAssignPartner": gate.can_assign_partner,
                "assignPartnerReason": gate.assign_reason,
                "planningStatus": s.planning_readiness,
                "planningStatusLabel": s.get_planning_readiness_display(),
                "ssaStatus": s.current_fy_ssa_status,
                "recommendedAction": rec_action,
                "meetings_attended": attended_meetings,
                "total_meetings": total_meetings,
                "trainings_attended": attended_trainings,
                "total_trainings": total_trainings,
            }
        )
    _attach_planning_support(out, schools, principal)
    return out


#: The Cluster Profile's schools export (owner, 2026-10-17): "the school ID,
#: school name, Phone, Primary Contact, and Shipping Address".
SCHOOL_CONTACT_HEADERS = (
    "School ID",
    "School Name",
    "Phone",
    "Primary Contact",
    "Shipping Address",
)


#: A number as staff type a phone: "+256 772 000 111", "(0414) 123-456".
_PHONE_LIKE = re.compile(r"[+-]?[\d\s()\-]+")


def _spreadsheet_text(value):
    """A typed value a spreadsheet will not run as a formula. A leading
    ``=``, ``@``, ``+`` or ``-`` is quoted, except on a phone number, which
    often begins with ``+``. A blank stays blank."""
    if not isinstance(value, str):
        return value
    head = value.lstrip()[:1]
    if head in ("=", "@", "\t", "\r") or (
        head in ("+", "-") and not _PHONE_LIKE.fullmatch(value.strip())
    ):
        return f"'{value}"
    return value


def cluster_school_contacts(cluster_id: str, principal) -> tuple[Cluster, list]:
    """The cluster and one row per school the Cluster Page lists, in
    ``SCHOOL_CONTACT_HEADERS`` order. Raises what `_scoped_cluster` raises
    for a cluster the reader may not see."""
    cluster = _scoped_cluster(cluster_id, principal)
    rows = [
        [_spreadsheet_text(value) for value in row]
        for row in operating_schools()
        .filter(cluster_id=cluster.id)
        .exclude(school_type__in=OWN_TABLE_SCHOOL_TYPES)
        .order_by("name")
        .values_list(
            "school_id",
            "name",
            "school_phone",
            "primary_contact_name",
            "shipping_address",
        )
    ]
    return cluster, rows


def _attach_planning_support(rows: list[dict], schools, principal) -> None:
    """Who supports each school on the roster: the Responsible column.

    The same responsibility service the Planning page reads, for the same
    financial year, so one school gives one answer on both pages (owner,
    2026-09-23). The Visit and Training Status badges and Next Activity come
    from the badge service when the view attaches them. A constant number of
    queries for the whole roster; none at all while the Partner-supported
    school rule is off for this reader.
    """
    from apps.partners.support_responsibility import (
        SchoolSupportResponsibilityService,
        visibility_enabled,
    )

    enabled = visibility_enabled(principal)
    for row in rows:
        row["supportRule"] = enabled
    if not enabled or not rows:
        return
    from apps.core.fy import get_operational_fy

    fy = get_operational_fy()
    responsibility = SchoolSupportResponsibilityService.resolve(list(schools), fy=fy)
    for row in rows:
        row["responsible"] = responsibility[row["id"]].as_dict()


def active_school_count(cluster_id: str) -> int:
    """How many live schools a cluster currently holds.

    One definition, because this number multiplies a per-school participant
    figure into a budget: if the drawer, the cost preview and the persisted
    activity each counted schools their own way, the three would disagree by
    whole participants and the difference would land in money.

    Champion schools are not counted: they receive no cluster training or
    meeting (owner, 2026-09-25), so none is invited or priced.

    "Active" here means not soft-deleted AND still carrying the cluster link.
    Both conditions are needed, not one: School.cluster_id is a CharField
    rather than a foreign key, so a school can point at a cluster that no
    longer exists, and cluster_status can disagree with cluster_id. Requiring
    both keeps a stale pointer from inflating a participant count.
    """
    from apps.schools.models import School

    if not cluster_id:
        return 0
    return (
        School.objects.filter(
            cluster_id=cluster_id,
            cluster_status="clustered",
            deleted_at__isnull=True,
            # A closed school is no longer a member anyone can invite or price.
            operational_status__in=OPERATING_STATUSES,
        )
        .exclude(school_type__in=OWN_TABLE_SCHOOL_TYPES)
        .count()
    )


def active_schools(cluster_id: str):
    """The schools behind ``active_school_count``, in the drawer's order.

    The count and the list must not drift: a planner ticking six names has to
    see the same six the budget was priced against. Same filter, one place.
    """
    from apps.schools.models import School

    if not cluster_id:
        return School.objects.none()
    return (
        School.objects.filter(
            cluster_id=cluster_id,
            cluster_status="clustered",
            deleted_at__isnull=True,
            # A closed school is no longer a member anyone can invite or price.
            operational_status__in=OPERATING_STATUSES,
        )
        .exclude(school_type__in=OWN_TABLE_SCHOOL_TYPES)
        .order_by("name")
    )


def cluster_detail(cluster_id: str, principal) -> dict:
    cluster = _scoped_cluster(cluster_id, principal)

    schools = operating_schools().filter(cluster_id=cluster.id)
    school_totals = schools.aggregate(
        school_count=Count("id"), student_impact=Sum("enrollment")
    )
    school_count = school_totals["school_count"]
    student_impact = school_totals["student_impact"] or 0

    # Resolve every school's latest confirmed SSA in one batched read. The
    # previous loop performed one lookup per school before the roster itself
    # was even built.
    latest_ssas = [
        record.average_score
        for record in _latest_confirmed_ssa_map(schools).values()
        if record.average_score is not None
    ]
    avg_ssa = round(sum(latest_ssas) / len(latest_ssas), 1) if latest_ssas else None

    # Last meeting
    last_meeting = (
        cluster.activities.filter(
            activity_type="cluster_meeting",
            status__in=COMPLETED_WORK_STATUSES,
            deleted_at__isnull=True,
        )
        .order_by("-planned_date")
        .first()
    )
    last_meeting_str = (
        last_meeting.planned_date.strftime("%Y-%m-%d")
        if last_meeting and last_meeting.planned_date
        else "Never"
    )

    # Last training
    last_training = (
        cluster.activities.filter(
            activity_type__in=TRAINING_TYPES,
            status__in=COMPLETED_WORK_STATUSES,
            deleted_at__isnull=True,
        )
        .order_by("-planned_date")
        .first()
    )
    last_training_str = (
        last_training.planned_date.strftime("%Y-%m-%d")
        if last_training and last_training.planned_date
        else "Never"
    )

    assigned_staff = "Unassigned"
    if cluster.responsible_staff_id:
        from apps.accounts.models import StaffProfile

        staff = (
            StaffProfile.objects.filter(
                Q(id=cluster.responsible_staff_id)
                | Q(user_id=cluster.responsible_staff_id)
            )
            .select_related("user")
            .first()
        )
        if staff:
            assigned_staff = staff.user.name if staff.user else staff.id

    return {
        "id": cluster.id,
        "name": cluster.name,
        "status": cluster.status,
        "district": (
            {"name": cluster.district.name, "id": cluster.district.id}
            if cluster.district
            else None
        ),
        "subCounty": (
            {"name": cluster.sub_county.name, "id": cluster.sub_county.id}
            if cluster.sub_county
            else None
        ),
        "schoolCount": school_count,
        "studentImpact": student_impact,
        "assignedStaff": assigned_staff,
        "assignedStaffId": cluster.responsible_staff_id,
        "facilitatorName": _facilitator_name(cluster),
        "averageSsa": avg_ssa,
        "lastMeeting": last_meeting_str,
        "lastTraining": last_training_str,
    }


def _bucket_intervention_scores(records) -> dict[str, list[float]]:
    """Group the scores of already-loaded SSA records by intervention.

    Kept separate from the queries that fetch the records so the cluster list
    can bucket every cluster from one batched read instead of re-querying per
    cluster.

    `intervention` is a CharField with choices, so the database does not
    enforce membership: a legacy or mis-mapped row used to raise KeyError and
    return a 500 for the whole page. Callers build their output from the enum,
    so a value outside it was never displayed — skip it rather than crash.
    """
    from apps.core.enums import SsaIntervention

    buckets: dict[str, list[float]] = {key.value: [] for key in SsaIntervention}
    for record in records:
        for score in record.scores.all():
            if score.score is None:
                continue
            bucket = buckets.get(score.intervention)
            if bucket is not None:
                bucket.append(score.score)
    return buckets


def _stats_from_buckets(
    intervention_scores: dict[str, list[float]],
) -> dict[str, dict]:
    """Reduce bucketed scores to the per-intervention stats the cards render.

    The cluster list derives the same stats straight from SQL rather than
    loading every record, so both paths converge on this shape and the
    presentation below has one implementation.
    """
    stats = {}
    for intervention, scores in intervention_scores.items():
        if not scores:
            continue
        stats[intervention] = {
            "avg": sum(scores) / len(scores),
            "below": sum(1 for x in scores if x < 5.5),
        }
    return stats


def _weakest_from_stats(stats: dict[str, dict]) -> list[dict]:
    """Rank a cluster's weakest interventions from per-intervention stats."""
    from apps.core.enums import SsaIntervention

    results = []
    for key in SsaIntervention:
        row = stats.get(key.value)
        avg = round(row["avg"], 1) if row else None
        below_count = row["below"] if row else 0

        # Recommended action based on intervention key
        label = key.label
        if key.value == "leadership":
            rec = "Schedule leadership-focused cluster training."
        else:
            rec = f"Schedule {label}-focused cluster training or school visits."

        results.append(
            {
                "intervention": key.value,
                "label": label,
                "avg": avg,
                "schoolsBelowThreshold": below_count,
                "recommendedAction": rec,
            }
        )

    # Only rank interventions that actually have confirmed scores. When no
    # school in the cluster has a confirmed SSA yet, return an empty list —
    # NOT a fabricated ranking. This previously fell back to the first four
    # interventions in enum order with their averages forced to 0.0, which
    # invented four "weakest interventions" out of missing data and banded
    # them Critical (ssa_score_band(0.0) -> Critical), driving cluster
    # training recommendations off assessments that were never collected.
    scored = [r for r in results if r["avg"] is not None]
    if not scored:
        return []

    # Ascending by average score, with a deterministic alphabetical tiebreak
    # so tied interventions always rank in the same order (matching
    # apps.ssa.services.weakest_interventions_for).
    scored.sort(key=lambda x: (x["avg"], x["intervention"]))
    return scored[:4]


def _cluster_ssa_stats(cluster_id: str) -> dict[str, dict]:
    """Per-intervention stats for one cluster, from its schools' latest SSAs."""
    schools = operating_schools().filter(cluster_id=cluster_id)
    # One read for every school's latest confirmed record plus its scores,
    # rather than two per school inside a loop.
    records = _latest_confirmed_ssa_map(schools).values()
    return _stats_from_buckets(_bucket_intervention_scores(records))


def cluster_weakest_interventions(cluster_id: str, principal) -> list[dict]:
    cluster = _scoped_cluster(cluster_id, principal)
    return _weakest_from_stats(_cluster_ssa_stats(cluster.id))


def _intervention_summary_from_stats(stats: dict[str, dict]) -> list[dict]:
    """Per-intervention averages for a cluster, from per-intervention stats."""
    from apps.core.enums import SsaIntervention

    results = []
    for key in SsaIntervention:
        row = stats.get(key.value)
        # None (not 0.0) when no confirmed SSA covers this intervention —
        # 0.0 is a real, terrible score and reporting it for missing data
        # both misleads the reader and bands the intervention Critical.
        avg = round(row["avg"], 1) if row else None
        below_count = row["below"] if row else 0
        results.append(
            {
                "intervention": key.value,
                "label": key.label,
                "avg": avg,
                "schoolsBelowThreshold": below_count,
            }
        )
    return results


def cluster_intervention_summary(cluster_id: str, principal) -> list[dict]:
    cluster = _scoped_cluster(cluster_id, principal)
    return _intervention_summary_from_stats(_cluster_ssa_stats(cluster.id))


def cluster_intervention_overview(cluster_id: str, principal) -> dict:
    """Build both cluster SSA panels from one scoped aggregate read."""
    cluster = _scoped_cluster(cluster_id, principal)
    stats = _cluster_ssa_stats(cluster.id)
    return {
        "weakest": _weakest_from_stats(stats),
        "summary": _intervention_summary_from_stats(stats),
    }


def cluster_activity_impact(cluster_id: str, principal) -> list[dict]:
    cluster = _scoped_cluster(cluster_id, principal)

    activities = cluster.activities.filter(
        status__in=COMPLETED_WORK_STATUSES, deleted_at__isnull=True
    ).order_by("-planned_date")

    from apps.activities.services import calculate_activity_impact

    out = []
    for a in activities:
        impact = calculate_activity_impact(a)
        out.append(
            {
                "id": a.id,
                "activityType": a.activity_type,
                "plannedDate": a.planned_date.isoformat() if a.planned_date else None,
                "focusIntervention": a.focus_intervention,
                "activityPurposeText": a.activity_purpose_text,
                "expectedOutcome": a.expected_outcome,
                "impact": impact,
            }
        )
    return out


def cluster_intelligence(cluster_id: str, principal) -> dict:
    """Per-cluster intelligence surface."""
    cluster = _scoped_cluster(cluster_id, principal)
    schools = operating_schools().filter(cluster_id=cluster.id)
    total = schools.count()
    ssa_done = schools.filter(current_fy_ssa_status="done").count()
    return {
        "id": cluster.id,
        "name": cluster.name,
        "schoolCount": total,
        "coverage": round((ssa_done / total * 100), 1) if total else 0.0,
        "schoolsWithSsa": ssa_done,
        "subCounties": [x.sub_county.name for x in cluster.covered_sub_counties.all()],
        "clusterType": cluster.cluster_type,
    }


def sub_counties_without_clusters(principal) -> list[dict]:
    """Gap board: sub-counties in scope with no active cluster.

    Every row here is an invitation to create a cluster, and creation is
    already limited to `cluster_creation_district_ids` — the districts of the
    caller's *own* schools. Listing a supervisee's gap would offer a create
    the service then refuses, so the board reads the same districts.
    """
    scope = resolve_user_scope(principal)
    covered = set(
        ClusterSubCounty.objects.filter(
            cluster__deleted_at__isnull=True, cluster__status="active"
        ).values_list("sub_county_id", flat=True)
    )
    qs = SubCounty.objects.all()
    if not scope.country_scope:
        qs = qs.filter(district_id__in=scope.own_district_ids or ["__none__"])
    return [
        {"id": s.id, "name": s.name, "districtId": s.district_id}
        for s in qs.exclude(id__in=covered).order_by("name")[:500]
    ]


#: What cluster_planning counts as a cluster's work done and still open, and
#: which trainings it counts. Module constants so the Go gateway's Clusters
#: page reads the same sets (export_cluster_page_rules).
PLANNING_DONE_STATUSES = ("ia_verified", "closed", "accountant_confirmed")
PLANNING_OPEN_STATUSES = (
    "scheduled",
    "rescheduled",
    "partner_scheduled",
    "assigned_to_partner",
    "evidence_uploaded",
    "in_progress",
    "awaiting_ia_verification",
)
PLANNING_TRAINING_KINDS = ("cluster_training", "school_improvement_training")
PLANNING_SCHOOL_TRAINING_KINDS = (
    "school_training",
    "core_training",
    "project_activity",
)
#: The trainings a cluster card's Last Training reads.
CARD_TRAINING_KINDS = tuple(str(t) for t in TRAINING_TYPES)


def cluster_planning(principal) -> list[dict]:
    """Per-cluster planning intelligence (cadence, SSA, coverage)."""
    from apps.activities.models import Activity

    # Resolve user scope to filter clusters. Planning intelligence drives the
    # planner drawer and the recommendation it acts on, so it is scoped to the
    # clusters this person may actually plan in.
    scope = resolve_user_scope(principal)
    base = Cluster.objects.filter(deleted_at__isnull=True, status="active")
    scoped = cluster_queryset(scope, base=base, direct_only=True)
    clusters = (
        (scoped if scoped is not None else base.none())
        .select_related("district", "sub_county")
        .prefetch_related("covered_sub_counties__sub_county")
    )

    # Every figure below used to be a per-cluster query: five school counts,
    # three activity counts, two ordered `.first()` reads and two school-id
    # sets -- about a dozen round trips per row, so a four-cluster page ran 51
    # queries and a fifty-cluster deployment would run over six hundred. They
    # are now eight grouped reads whose cost does not change with the number of
    # clusters. The status and activity-type sets are unchanged, so every row
    # keeps the value it had.
    DONE_STATUSES = list(PLANNING_DONE_STATUSES)
    OPEN_STATUSES = list(PLANNING_OPEN_STATUSES)
    TRAINING_KINDS = list(PLANNING_TRAINING_KINDS)
    SCHOOL_TRAINING_KINDS = list(PLANNING_SCHOOL_TRAINING_KINDS)

    # One array for the five statements below, not an id a placeholder: a
    # country reader has 2,500 clusters, and writing them into each statement
    # cost more than the statements did.
    cluster_ids = id_list(c.id for c in clusters)

    school_rows = {
        row["cluster_id"]: row
        for row in operating_schools()
        .filter(cluster_id__in=cluster_ids)
        .values("cluster_id")
        .annotate(
            total=Count("id"),
            ssa_done=Count("id", filter=Q(current_fy_ssa_status="done")),
            ready=Count(
                "id", filter=Q(planning_readiness="ready_for_support_planning")
            ),
            baseline=Count("id", filter=Q(planning_readiness="ready_for_baseline_ssa")),
            cleanup=Count("id", filter=~Q(data_quality_status="Clean")),
        )
    }

    activity_rows = {
        row["cluster_id"]: row
        for row in Activity.objects.filter(
            cluster_id__in=cluster_ids, deleted_at__isnull=True
        )
        .values("cluster_id")
        .annotate(
            meetings_done=Count(
                "id",
                filter=Q(activity_type="cluster_meeting", status__in=DONE_STATUSES),
            ),
            meetings_open=Count(
                "id",
                filter=Q(activity_type="cluster_meeting", status__in=OPEN_STATUSES),
            ),
            trainings_done=Count(
                "id",
                filter=Q(activity_type__in=TRAINING_KINDS, status__in=DONE_STATUSES),
            ),
            last_meeting=Max(
                "scheduled_date",
                filter=Q(activity_type="cluster_meeting", status__in=DONE_STATUSES),
            ),
            next_meeting=Min(
                "scheduled_date",
                filter=Q(activity_type="cluster_meeting", status__in=OPEN_STATUSES),
            ),
        )
    }

    # Which schools have been reached, keyed by the cluster they belong to.
    def _reached_by_cluster(activity_types) -> dict[str, set]:
        reached: dict[str, set] = defaultdict(set)
        for cluster_id, school_id in (
            Activity.objects.filter(
                school__cluster_id__in=cluster_ids,
                activity_type__in=activity_types,
                status__in=DONE_STATUSES,
                deleted_at__isnull=True,
            )
            .exclude(school_id__isnull=True)
            .values_list("school__cluster_id", "school_id")
            .distinct()
        ):
            reached[cluster_id].add(school_id)
        return reached

    visited_by_cluster = _reached_by_cluster(["school_visit"])
    trained_by_cluster = _reached_by_cluster(SCHOOL_TRAINING_KINDS)

    out = []
    for c in clusters:
        srow = school_rows.get(c.id) or {}
        total_schools = srow.get("total", 0)
        ssa_done = srow.get("ssa_done", 0)
        ssa_missing = total_schools - ssa_done
        ssa_coverage_pct = (
            round((ssa_done / total_schools) * 100, 1) if total_schools > 0 else 0.0
        )

        ready_for_planning = srow.get("ready", 0)
        needing_baseline = srow.get("baseline", 0)
        needing_cleanup = srow.get("cleanup", 0)

        arow = activity_rows.get(c.id) or {}
        meetings_completed = arow.get("meetings_done", 0)
        meetings_scheduled = arow.get("meetings_open", 0)
        trainings_completed = arow.get("trainings_done", 0)

        last_meeting = arow.get("last_meeting")
        last_meeting_date = last_meeting.isoformat() if last_meeting else None
        next_meeting = arow.get("next_meeting")
        next_scheduled_meeting_date = next_meeting.isoformat() if next_meeting else None

        met_this_quarter = meetings_completed > 0 or meetings_scheduled > 0

        visited_school_ids = visited_by_cluster.get(c.id, set())
        schools_not_visited = max(0, total_schools - len(visited_school_ids))

        trained_school_ids = trained_by_cluster.get(c.id, set())
        schools_not_trained = max(0, total_schools - len(trained_school_ids))

        neither_count = max(
            0, total_schools - len(visited_school_ids.union(trained_school_ids))
        )

        if meetings_completed == 0:
            gap_cat = "no_meetings_this_fy"
        elif not met_this_quarter:
            gap_cat = "not_met_this_quarter"
        elif schools_not_visited > 0:
            gap_cat = "schools_not_visited"
        elif schools_not_trained > 0:
            gap_cat = "schools_not_trained"
        else:
            gap_cat = "on_track"

        recommendation_headline = None
        recommendation_reason = None
        recommendation_activity_label = None
        recommendation_focus_intervention = None

        if gap_cat == "no_meetings_this_fy":
            recommendation_headline = "No cluster meetings held this FY"
            recommendation_reason = "Organize the first cluster meeting to align plans."
            recommendation_activity_label = "Schedule"
        elif gap_cat == "not_met_this_quarter":
            recommendation_headline = "No cluster meeting this quarter"
            recommendation_reason = "Keep up the quarterly cadence."
            recommendation_activity_label = "Schedule"
        elif gap_cat == "schools_not_visited":
            recommendation_headline = "Schools need visits"
            recommendation_reason = (
                f"{schools_not_visited} schools haven't been visited."
            )
            recommendation_activity_label = "Schedule"
        elif gap_cat == "schools_not_trained":
            recommendation_headline = "Schools need training"
            recommendation_reason = f"{schools_not_trained} schools need training."
            recommendation_activity_label = "Schedule"

        out.append(
            {
                "id": c.id,
                "clusterName": c.name,
                "district": c.district.name if c.district else "",
                "subCounty": (c.sub_county.name if c.sub_county else "")
                or c.sub_county_name
                or "",
                "schoolsCount": total_schools,
                "schoolsWithSsa": ssa_done,
                "schoolsWithoutSsa": ssa_missing,
                "ssaCoveragePct": ssa_coverage_pct,
                "readySchoolsCount": ready_for_planning,
                "needingBaselineCount": needing_baseline,
                "needingCleanupCount": needing_cleanup,
                "meetingsThisFy": meetings_completed,
                "meetingsScheduledThisFy": meetings_scheduled,
                "trainingsThisFy": trainings_completed,
                "lastMeetingDate": last_meeting_date,
                "nextScheduledMeetingDate": next_scheduled_meeting_date,
                "metThisQuarter": met_this_quarter,
                "schoolsNotVisited": schools_not_visited,
                "schoolsNotTrained": schools_not_trained,
                "schoolsNeitherVisitNorTraining": neither_count,
                "gapCategory": gap_cat,
                "recommendationHeadline": recommendation_headline,
                "recommendationReason": recommendation_reason,
                "recommendationActivityLabel": recommendation_activity_label,
                "recommendationFocusIntervention": recommendation_focus_intervention,
            }
        )
    return out


def _facilitator_name(cluster) -> str:
    """The partner this cluster is assigned to facilitate, or ""."""
    from apps.clusters.facilitation import facilitator_of

    partner = facilitator_of(cluster)
    return partner.name if partner else ""


class ClusterDashboardService:
    @classmethod
    def build_cluster_cards(cls, clusters, user, fy=None) -> list[dict]:
        from apps.activities.models import Activity
        from apps.core.fy import get_operational_fy

        fy = fy or get_operational_fy()
        planning_list = cluster_planning(user)
        planning_map = {p["id"]: p for p in planning_list}

        cluster_ids = id_list(c.id for c in clusters)
        # The partner each cluster is assigned to facilitate (owner,
        # 2026-10-02), named on its card; one query for the page.
        from apps.partners.models import Partner

        facilitator_names = dict(
            Partner.objects.filter(
                id__in={
                    c.facilitating_partner_id
                    for c in clusters
                    if c.facilitating_partner_id
                },
                deleted_at__isnull=True,
                active_status=True,
            ).values_list("id", "name")
        )
        # The card counts the schools its list shows: Champion and Core
        # Graduate schools are not on it (owner, 2026-09-25).
        cluster_schools_qs = (
            operating_schools()
            .filter(cluster_id__in=cluster_ids)
            .exclude(school_type__in=OWN_TABLE_SCHOOL_TYPES)
        )

        schools_count_by_cluster: dict[str, int] = {}
        staff_by_cluster: dict[str, set] = {}
        cluster_of_school: dict[str, str] = {}
        for row in cluster_schools_qs.values("id", "cluster_id", "account_owner_id"):
            cid = row["cluster_id"]
            cluster_of_school[row["id"]] = cid
            schools_count_by_cluster[cid] = schools_count_by_cluster.get(cid, 0) + 1
            if row["account_owner_id"]:
                staff_by_cluster.setdefault(cid, set()).add(row["account_owner_id"])

        # Each school's latest confirmed assessment, found once. As a
        # subquery it was run inside both statements below, and finding it is
        # the dear part: a sort of every assessment in scope by school and
        # date (80 ms of each statement for a country reader).
        latest_ssa_ids = id_list(
            SsaRecord.objects.filter(
                school__in=cluster_schools_qs,
                deleted_at__isnull=True,
                verification_status="confirmed",
            )
            .order_by("school_id", "-date_of_ssa", "-created_at")
            .distinct("school_id")
            .values_list("id", flat=True)
        )
        ssa_by_cluster = {
            row["school__cluster_id"]: row
            for row in SsaRecord.objects.filter(id__in=latest_ssa_ids)
            .values("school__cluster_id")
            .annotate(avg=Avg("average_score"), n=Count("average_score"))
        }
        stats_by_cluster: dict[str, dict[str, dict]] = {}
        for row in (
            SsaScore.objects.filter(
                ssa_record_id__in=latest_ssa_ids, score__isnull=False
            )
            .values("ssa_record__school__cluster_id", "intervention")
            .annotate(
                avg=Avg("score"),
                below=Count("id", filter=Q(score__lt=5.5)),
                n=Count("id"),
            )
        ):
            stats_by_cluster.setdefault(row["ssa_record__school__cluster_id"], {})[
                row["intervention"]
            ] = {
                "avg": row["avg"],
                "below": row["below"],
                "n": row["n"],
            }

        cluster_acts = Activity.objects.filter(
            cluster_id__in=cluster_ids,
            deleted_at__isnull=True,
            status__in=COMPLETED_WORK_STATUSES,
        )
        meetings_by_cluster = {
            row["cluster_id"]: row
            for row in cluster_acts.filter(activity_type="cluster_meeting")
            .values("cluster_id")
            .annotate(last=Max("planned_date"), fy_count=Count("id", filter=Q(fy=fy)))
        }
        trainings_by_cluster = {
            row["cluster_id"]: row["last"]
            for row in cluster_acts.filter(activity_type__in=list(CARD_TRAINING_KINDS))
            .values("cluster_id")
            .annotate(last=Max("planned_date"))
        }

        cards = []
        for c in clusters:
            schools_count = schools_count_by_cluster.get(c.id, 0)
            staff_count = len(staff_by_cluster.get(c.id, ()))

            ssa_row = ssa_by_cluster.get(c.id) or {}
            cluster_avg = ssa_row.get("avg")
            avg_ssa = round(cluster_avg, 1) if cluster_avg is not None else None

            meeting_row = meetings_by_cluster.get(c.id)
            last_meeting_at = meeting_row["last"] if meeting_row else None
            last_meeting_date = (
                last_meeting_at.strftime("%d %b %Y") if last_meeting_at else "Never"
            )
            last_training_at = trainings_by_cluster.get(c.id)
            last_training_date = (
                last_training_at.strftime("%d %b %Y") if last_training_at else "Never"
            )
            meeting_count_fy = meeting_row["fy_count"] if meeting_row else 0

            stats = stats_by_cluster.get(c.id) or {}
            intervention_scores = _intervention_summary_from_stats(stats)
            ssa_summary = build_ssa_score_summary(
                {
                    "intervention": item["intervention"],
                    "score": item["avg"],
                }
                for item in intervention_scores
            )
            weakest = _weakest_from_stats(stats)
            planning_info = planning_map.get(c.id, {})

            from apps.frontend.views.cluster_views import get_cluster_risk

            risk = get_cluster_risk(c, planning_info, avg_ssa)

            if risk == "critical":
                next_action = "Schedule training"
            elif risk == "needs_attention":
                next_action = "Monitor progress"
            else:
                next_action = "Continue support"

            # Build sub-county display: show all covered sub-counties, or
            # "District-level cluster" if none selected.
            covered = [
                link.sub_county.name
                for link in c.covered_sub_counties.all()
                if link.sub_county
            ]
            if covered:
                sub_county_display = ", ".join(covered)
            elif c.sub_county:
                sub_county_display = c.sub_county.name
            elif c.sub_county_name:
                sub_county_display = c.sub_county_name
            else:
                sub_county_display = "District-level cluster"

            least_str = "—"
            if weakest and isinstance(weakest, list) and len(weakest) > 0:
                first_w = weakest[0]
                if isinstance(first_w, dict) and first_w.get("label"):
                    least_str = f"{first_w.get('label')} ({first_w.get('avg', '')})"

            last_act_dt = None
            if last_meeting_at and last_training_at:
                last_act_dt = max(last_meeting_at, last_training_at)
            elif last_meeting_at:
                last_act_dt = last_meeting_at
            elif last_training_at:
                last_act_dt = last_training_at
            last_act_str = last_act_dt.strftime("%b %d, %Y") if last_act_dt else "—"

            cards.append(
                {
                    "id": c.id,
                    "cluster_id": c.id,
                    "name": c.name,
                    "district": c.district.name if c.district else "Unknown",
                    "sub_county": sub_county_display,
                    "schools_count": schools_count,
                    "staff_count": staff_count,
                    "avg_ssa": avg_ssa,
                    "ssa_score_avg": f"{avg_ssa}" if avg_ssa is not None else "—",
                    "least_performing_intervention": least_str,
                    "last_activity_date": last_act_str,
                    "last_meeting_date": last_meeting_date,
                    "last_training_date": last_training_date,
                    "weakest_interventions": weakest,
                    "ssa_mean": cluster_avg,
                    "ssa_schools": ssa_row.get("n", 0)
                    if cluster_avg is not None
                    else 0,
                    "intervention_stats": stats_by_cluster.get(c.id, {}),
                    "has_ssa_scores": ssa_summary["has_scores"],
                    "ssa_groups": ssa_summary["groups"],
                    "risk": risk,
                    "next_action": next_action,
                    "planning": planning_info,
                    "meeting_count_fy": meeting_count_fy,
                    "cluster_leader_name": c.cluster_leader_name or "Not Assigned",
                    "cluster_leader_phone": c.cluster_leader_phone or "Not Entered",
                    "facilitator_name": facilitator_names.get(
                        c.facilitating_partner_id or "", ""
                    ),
                }
            )
        return cards

    @classmethod
    def get_dashboard_data(cls, request, user) -> dict:
        scope = resolve_user_scope(user)

        base_qs = Cluster.objects.filter(deleted_at__isnull=True, status="active")
        # The working list contains owned clusters; team portfolios live in oversight.
        scoped = cluster_queryset(scope, base=base_qs, direct_only=True)
        base_qs = scoped if scoped is not None else base_qs.none()

        # 2. Filters from request
        q = request.GET.get("q", "").strip()
        requested_fy = request.GET.get("fy", "").strip()
        fy = requested_fy if requested_fy in fy_options() else get_operational_fy()
        district_id = request.GET.get("district", "").strip()
        sub_county_id = request.GET.get("sub_county", "").strip()
        staff_id = request.GET.get("staff", "").strip()
        ssa_status = request.GET.get("ssa_status", "").strip()
        cluster_risk = request.GET.get("cluster_risk", "").strip()
        activity_status = request.GET.get("activity_status", "").strip()

        # Apply filters to queryset
        filtered_qs = base_qs
        if q:
            filtered_qs = filtered_qs.filter(
                Q(name__icontains=q) | Q(district__name__icontains=q)
            )
        if district_id:
            filtered_qs = filtered_qs.filter(district_id=district_id)
        if sub_county_id:
            filtered_qs = filtered_qs.filter(sub_county_id=sub_county_id)
        if staff_id:
            staff_cluster_ids = (
                operating_schools()
                .filter(account_owner_id=staff_id)
                .exclude(cluster_id__isnull=True)
                .exclude(cluster_id="")
                .values("cluster_id")
            )
            filtered_qs = filtered_qs.filter(
                Q(responsible_staff_id=staff_id) | Q(id__in=staff_cluster_ids)
            ).distinct()

        clusters = list(
            filtered_qs.select_related("district", "sub_county").prefetch_related(
                "covered_sub_counties__sub_county"
            )
        )
        cards = cls.build_cluster_cards(clusters, user, fy=fy)

        # Apply calculated filters in Python
        if ssa_status:
            if ssa_status == "done":
                cards = [
                    c
                    for c in cards
                    if c["planning"].get("schoolsWithSsa", 0) == c["schools_count"]
                ]
            elif ssa_status == "not_done":
                cards = [
                    c
                    for c in cards
                    if c["planning"].get("schoolsWithSsa", 0) < c["schools_count"]
                ]

        if cluster_risk:
            cards = [c for c in cards if c["risk"] == cluster_risk]

        if activity_status:
            if activity_status == "pending":
                cards = [
                    c
                    for c in cards
                    if c["planning"].get("meetingsScheduledThisFy", 0) > 0
                ]
            elif activity_status == "completed":
                cards = [c for c in cards if c["planning"].get("meetingsThisFy", 0) > 0]

        # Calculate KPIs
        total_clusters = len(cards)
        schools_in_clusters = sum(c["schools_count"] for c in cards)
        without_ssa = sum(
            1
            for c in cards
            if c["planning"].get("schoolsWithSsa", 0) < c["schools_count"]
        )
        needing_training = sum(
            1
            for c in cards
            if c["risk"] == "critical"
            or (c["avg_ssa"] is not None and c["avg_ssa"] < 5.5)
        )
        not_met_this_quarter = sum(
            1 for c in cards if not c["planning"].get("metThisQuarter", True)
        )

        # Every assessed school weighs the same, whatever cluster it is in.
        assessed = sum(c["ssa_schools"] for c in cards)
        avg_cluster_ssa = (
            round(
                sum(c["ssa_mean"] * c["ssa_schools"] for c in cards if c["ssa_schools"])
                / assessed,
                1,
            )
            if assessed
            else 0.0
        )

        from apps.core.enums import SsaIntervention

        interv_totals = {key.value: [0.0, 0] for key in SsaIntervention}
        for c in cards:
            for code, stat in c["intervention_stats"].items():
                if code in interv_totals:
                    interv_totals[code][0] += stat["avg"] * stat["n"]
                    interv_totals[code][1] += stat["n"]

        weakest_name = "None"
        weakest_avg = 0.0
        lowest_val = 99.0
        for key in SsaIntervention:
            total, scored = interv_totals[key.value]
            if scored:
                avg = total / scored
                if avg < lowest_val:
                    lowest_val = avg
                    weakest_name = key.label
                    weakest_avg = round(avg, 1)

        pending_activities = sum(
            c["planning"].get("meetingsScheduledThisFy", 0) for c in cards
        )

        kpis = {
            "total_clusters": total_clusters,
            "schools_in_clusters": schools_in_clusters,
            "without_ssa": without_ssa,
            "needing_training": needing_training,
            "not_met_this_quarter": not_met_this_quarter,
            "avg_ssa": avg_cluster_ssa,
            "weakest_intervention": weakest_name,
            "weakest_avg": weakest_avg,
            "pending_activities": pending_activities,
        }

        kpi_strip_items = [
            render_precomputed_metric_item(
                "clusters_services_total_clusters",
                str(total_clusters),
                raw_value=total_clusters,
                helper="Active",
                icon="school",
                variant="primary",
            ),
            render_precomputed_metric_item(
                "clusters_services_schools_in_clusters",
                f"{schools_in_clusters:,}",
                raw_value=schools_in_clusters,
                helper=f"Across {total_clusters} clusters",
                icon="school",
                variant="success",
            ),
            render_precomputed_metric_item(
                "clusters_services_without_current_ssa",
                str(without_ssa),
                raw_value=without_ssa,
                helper=f"{round(without_ssa * 100 / total_clusters) if total_clusters > 0 else 0}% of total",
                icon="warning",
                variant="danger",
            ),
            render_precomputed_metric_item(
                "clusters_services_needing_group_training",
                str(needing_training),
                raw_value=needing_training,
                helper=f"{round(needing_training * 100 / total_clusters) if total_clusters > 0 else 0}% of total",
                icon="target",
                variant="warning",
            ),
            render_precomputed_metric_item(
                "clusters_services_not_met_this_quarter",
                str(not_met_this_quarter),
                raw_value=not_met_this_quarter,
                helper=f"{round(not_met_this_quarter * 100 / total_clusters) if total_clusters > 0 else 0}% of total",
                icon="calendar",
                variant="warning",
            ),
            render_precomputed_metric_item(
                "clusters_services_average_cluster_ssa",
                f"{avg_cluster_ssa:.1f}",
                raw_value=avg_cluster_ssa,
                helper="Out of 10.0",
                icon="chart",
                variant="blue",
            ),
            render_precomputed_metric_item(
                "clusters_services_weakest_intervention",
                weakest_name,
                raw_value=0,
                helper=f"Avg {weakest_avg:.1f}",
                icon="warning",
                variant="danger",
            ),
            render_precomputed_metric_item(
                "clusters_services_pending_activities",
                str(pending_activities),
                raw_value=pending_activities,
                helper="This quarter",
                icon="check",
                variant="info",
            ),
        ]

        critical_count = sum(1 for c in cards if c["risk"] == "critical")
        attention_count = sum(1 for c in cards if c["risk"] == "needs_attention")
        healthy_count = sum(1 for c in cards if c["risk"] == "healthy")

        risk_counts = {
            "critical": critical_count,
            "needs_attention": attention_count,
            "healthy": healthy_count,
        }

        return {
            "cards": cards,
            "kpis": kpis,
            "kpi_strip_items": kpi_strip_items,
            "risk_counts": risk_counts,
            # The validated year and the choices, so the page's selector shows
            # the year these figures were read for.
            "fy": fy,
            "fy_options": fy_options(),
            # Filter options built from base_qs — the same scoped, active,
            # non-deleted set this page lists — rather than from the national
            # geography tables.
            #
            # They are produced here, not in the view, because base_qs carries
            # the scope predicate above. Rebuilding that predicate beside the
            # view's dropdowns is how the option list drifts wider than the
            # list itself, and an option wider than the list is an option that
            # selects nothing.
            "district_options": (
                District.objects.filter(id__in=base_qs.values("district_id"))
                .distinct()
                .order_by("name")
            ),
            "sub_county_options": (
                SubCounty.objects.filter(
                    id__in=base_qs.exclude(sub_county__isnull=True).values(
                        "sub_county_id"
                    )
                )
                .distinct()
                .order_by("name")
            ),
        }


class ClusterPlanningService:
    @staticmethod
    def get_cluster_schools(cluster_id: str, user) -> list[dict]:
        return cluster_schools(cluster_id, user)


class ClusterActionPlannerService:
    @staticmethod
    def schedule_activity(data: dict, user) -> dict:
        from django.db import transaction

        # The Activity (with its cost snapshot) and the PartnerAssignment must
        # land together — previously they were two separate transactions, so a
        # crash after create_activity left a partner-delivered activity with
        # no assignment for the partner to ever see or schedule.
        with transaction.atomic():
            return ClusterActionPlannerService._schedule_activity_locked(data, user)

    @staticmethod
    def _schedule_activity_locked(data: dict, user) -> dict:
        from apps.activities.services import create as create_activity

        if data.get("activityType") == "cluster_training":
            if not data.get("catalogueItemId"):
                raise BadRequest("Select the Activity / Training to deliver.")
            if data.get("focusIntervention") not in SsaIntervention.values:
                raise BadRequest(
                    "Select the SSA intervention this Group Training targets."
                )
            from apps.activity_catalogue.availability import (
                CLUSTER,
                validate_priority_training_selection,
            )

            validate_priority_training_selection(
                data["catalogueItemId"],
                planning_context=CLUSTER,
                intervention=data["focusIntervention"],
            )

        # The handover record is opened by `activities.services.create` for
        # every path that schedules with a partner in one step, this one
        # included. It used to be written here instead, which is why the
        # school-level drawers — which never had a copy — produced partner
        # activities that no assignment pointed at, invisible on Partner
        # Oversight. One owner, so the two cannot drift again.
        #
        # The copy that lived here also wrote `status="partner_pending_schedule"`
        # and left `scheduled_activity` empty, so a cluster handover read as
        # still awaiting a date it already had.
        return create_activity(data, user)


class ClusterImpactService:
    @staticmethod
    def get_impact_data(cluster_id: str, focus_intervention: str, user) -> dict | None:
        from apps.frontend.views.cluster_views import get_cluster_impact_data

        return get_cluster_impact_data(cluster_id, focus_intervention, user)


class ClusterRecommendationService:
    @staticmethod
    def get_recommendation(cluster_id: str, user) -> dict | None:
        planning_list = cluster_planning(user)
        planning = next((p for p in planning_list if p["id"] == cluster_id), None)
        if not planning:
            return None
        return {
            "headline": planning.get(
                "recommendationHeadline", "Continue standard support"
            ),
            "reason": planning.get(
                "recommendationReason",
                "Cluster has solid SSA scores and frequent meetings.",
            ),
            "activity_label": planning.get("recommendationActivityLabel", "Schedule"),
            # cluster_planning() sets recommendationFocusIntervention on no
            # branch of its gap ladder, so this key is always present and
            # always None -- meaning dict.get never returned the "leadership"
            # default it appeared to have, and could not have: naming an
            # intervention the cluster's SSA never identified is fabrication.
            # The drawer preselects from the cluster's real weakest ranking
            # (cluster_weakest_interventions) instead.
            "focus_intervention": planning.get("recommendationFocusIntervention"),
        }


class ClusterCostPreviewService:
    @staticmethod
    def preview_cost(
        activity_type: str,
        participants: int,
        cluster_id: str,
        fy: str = "2026",
        *,
        materials: dict | None = None,
        principal=None,
    ) -> dict:
        from apps.frontend.views.cluster_views import _get_cost_preview_data

        return _get_cost_preview_data(
            activity_type,
            participants,
            cluster_id,
            materials=materials,
            principal=principal,
        )


class ClusterMyPlanSyncService:
    """Ensures a cluster activity is attributable to a user's My Plan.

    An Activity row appears on a user's My Plan when its `responsible_staff_id`
    (or, for partner delivery, `assigned_partner_id`) falls within the user's
    resolved scope (see `apps.core.scoping.resolve_user_scope`). Cluster
    activities created via `ClusterActionPlannerService.schedule_activity` are
    already attributed at creation time, so in the normal flow no sync is
    needed. This service exists for flows that build or adopt an Activity
    outside that path and need to (re)attribute it to a specific owner so it
    surfaces on their My Plan.

    The operation is idempotent: calling it on an already-attributed activity
    is a no-op. It never creates a duplicate Activity — only updates ownership
    fields on the supplied instance.
    """

    @staticmethod
    def sync_to_my_plan(activity, user) -> bool:
        """Attribute `activity` to `user`'s My Plan.

        Returns True if any change was applied, False if the activity was
        already attributable to the user. The activity is saved only when a
        change is made.

        For staff delivery, sets `responsible_staff_id` to the user's staff
        profile id (falling back to the user id). For partner delivery, the
        activity is attributed via `assigned_partner_id` and is left untouched
        unless the user has no partner linkage, in which case we still set the
        responsible staff so the activity is traceable.
        """
        if activity is None or user is None:
            return False

        owner_id = None
        if getattr(user, "staff_profile_id", None):
            owner_id = user.staff_profile_id
        elif getattr(user, "staff_profile", None) and user.staff_profile:
            owner_id = user.staff_profile.staff_id or user.id
        else:
            owner_id = user.id

        changed = False
        # Partner-delivered activities are scoped by assigned_partner_id; only
        # touch staff ownership if it is genuinely missing.
        if getattr(activity, "delivery_type", None) == "partner":
            if not activity.assigned_partner_id and not activity.responsible_staff_id:
                activity.responsible_staff_id = owner_id
                changed = True
        else:
            if activity.responsible_staff_id != owner_id:
                activity.responsible_staff_id = owner_id
                changed = True

        if changed:
            activity.save(update_fields=["responsible_staff_id"])
            # Re-owning an activity re-owns its money. The cost lines carry
            # responsible_user and the weekly/monthly draft requests are
            # bucketed per owner — without a resync the previous owner's
            # draft requests keep this activity's amounts forever.
            if activity.scheduled_date and activity.status not in (
                "cancelled",
                "rejected",
                "deferred",
            ):
                from apps.activities.services import _apply_schedule_cost_snapshot

                _apply_schedule_cost_snapshot(activity, {}, principal=user)
        return changed


__all__ = [
    "list_clusters",
    "recommendations",
    "eligible_for_school",
    "cluster_creation_district_ids",
    "create_cluster",
    "create_from_school",
    "assign_school",
    "assign",
    "cluster_schools",
    "cluster_detail",
    "cluster_weakest_interventions",
    "cluster_intervention_summary",
    "cluster_activity_impact",
    "cluster_intelligence",
    "sub_counties_without_clusters",
    "cluster_planning",
    "ClusterDashboardService",
    "ClusterPlanningService",
    "ClusterActionPlannerService",
    "ClusterImpactService",
    "ClusterRecommendationService",
    "ClusterCostPreviewService",
    "ClusterMyPlanSyncService",
]


# ── Deleting a cluster ───────────────────────────────────────────────────────
#
# Owner, 2026-09-11: "The staff should be able to delete cluster and the
# schools added to the deleted clusters can just get unclustered ready to be
# added to a new cluster. If the clusters have had a meeting or training, the
# staff should not be able to delete it."
#
# A cluster is a grouping, not a record of work — until it has hosted some. A
# meeting or training that was held is evidence, cost and credit that all point
# at the cluster, so that cluster stays. One that is merely on the calendar is
# not history yet, but deleting the cluster under it would orphan a planned
# activity, so the planner is asked to cancel or move it first.

# Nothing happened yet: on the calendar, or waiting for someone's yes.
_UNHELD_STATUSES = frozenset(
    {
        "planned",
        "scheduled",
        "rescheduled",
        "assigned_to_partner",
        "partner_scheduled",
        "awaiting_owner_approval",
    }
)
# Not work at all.
_NOT_WORK_STATUSES = frozenset({"cancelled", "not_planned", "deferred"})


def cluster_delete_block(cluster) -> str | None:
    """Why this cluster cannot be deleted, in the planner's words — or None."""
    from apps.activities.models import Activity

    work = Activity.objects.filter(
        cluster_id=cluster.id, deleted_at__isnull=True
    ).exclude(status__in=_NOT_WORK_STATUSES)
    held = work.exclude(status__in=_UNHELD_STATUSES).count()
    if held:
        return (
            f"{cluster.name} has held {held} meeting{'s' if held != 1 else ''} or "
            "training. A cluster with a record of work is kept — move its "
            "schools to another cluster instead."
        )
    pending = work.count()
    if pending:
        return (
            f"{cluster.name} has {pending} scheduled meeting or training. Cancel "
            "or move it before deleting the cluster."
        )
    return None


def delete_cluster(cluster_id: str, principal) -> dict:
    """Delete a cluster that has never hosted work, releasing its schools.

    Every school it held goes back to ``unclustered`` through the one
    membership service, so the audit trail and the derived readiness fields
    are written the same way as any other move; the cluster itself is
    soft-deleted so its id keeps resolving in history.
    """
    from apps.core.exceptions import BadRequest, Forbidden, NotFoundError
    from apps.core.scoping import cluster_owner_ids
    from apps.schools.models import School

    cluster = Cluster.objects.filter(id=cluster_id, deleted_at__isnull=True).first()
    if not cluster:
        raise NotFoundError("Cluster not found")

    # The same ownership rule as editing: the person responsible for the
    # cluster, or a country role. Sharing a district is not sharing a portfolio.
    current_owner = (cluster.responsible_staff_id or "").strip()
    scope = resolve_user_scope(principal)
    if (
        current_owner
        and not scope.country_scope
        and current_owner not in cluster_owner_ids(scope, direct_only=True)
    ):
        raise Forbidden(
            "That cluster belongs to another staff member. Ask them, or "
            "transfer it through the cluster-transfer workflow."
        )

    block = cluster_delete_block(cluster)
    if block:
        raise BadRequest(block)

    actor_id = getattr(principal, "id", None) or "system"
    with transaction.atomic():
        released = 0
        for school in list(active_schools(cluster.id)):
            set_school_cluster_membership(school, None, assigned_by=actor_id)
            released += 1
        # A stale pointer (cluster_id set, status disagreeing) would otherwise
        # keep naming a cluster that no longer exists.
        School.objects.filter(cluster_id=cluster.id, deleted_at__isnull=True).update(
            cluster_id=None, cluster_status="unclustered"
        )
        cluster.status = ClusterRecordStatus.INACTIVE
        cluster.save(update_fields=["status", "updated_at"])
        cluster.soft_delete()

        from apps.audit.services import log as audit_log

        audit_log(
            action="cluster.deleted",
            subject_kind="cluster",
            subject_id=cluster.id,
            actor_id=actor_id,
            payload={"name": cluster.name, "schoolsReleased": released},
        )
    return {"id": cluster.id, "name": cluster.name, "schoolsReleased": released}
