"""The governed 28-item Edify source catalogue, plus standard field support.

Source wording is intentionally repeated verbatim here.  Stable codes are the
only keys used for upsert; display names are never identities.

Two lists, deliberately kept apart:

``SOURCE_CATALOGUE_ITEMS`` is the programme's 28 named interventions — EdTech
Foundations, TAM I, CC-SEL. Choosing one is a curriculum decision, and the SSA
engine ranks them against a school's weakest scores.

``STANDARD_SUPPORT_ITEMS`` is ordinary field support: a school visit, an
in-school training, a cluster meeting. These are not curriculum choices and no
SSA ranking selects them — an officer decides a school needs a visit. They
were missing entirely, and their absence is what made ordinary support
unschedulable: the drawer derives an activity's costing from its purpose, and
with no catalogue row costing ``school_visit`` there was nothing to derive.
Five of the eight interventions are answered ONLY by cluster-delivered named
trainings, so a school whose weakest area was Financial Health had no
school-level response at all and was told to go find a Project or a Cluster.

They carry ``standard_support=True``: schedulable in their planning context on
a target intervention and a stated rationale alone, never requiring a Special
Project and never having to be the engine's top-ranked pick.
"""

from apps.core.enums import ActivityType, ParticipantMode, SsaIntervention

from .models import (
    CatalogueActivityType as Type,
    DeliveryMethod as Delivery,
    MappingMode,
)


INTERVENTION = SsaIntervention


#: Workflow kinds whose participant total is the cluster's active school count
#: multiplied by a per-school figure the planner enters.
_PER_SCHOOL_KINDS = {
    ActivityType.CLUSTER_MEETING,
    ActivityType.CLUSTER_TRAINING,
    ActivityType.CLUSTER_MEETING_SSA_REVIEW,
    ActivityType.CLUSTER_TRAINING_SSA_COLLECTION,
}

#: Workflow kinds delivered to a room of people at one school or venue, where
#: the planner states the total directly.
_DIRECT_TOTAL_KINDS = {
    ActivityType.IN_SCHOOL_TRAINING,
    ActivityType.SCHOOL_IMPROVEMENT_TRAINING,
    ActivityType.TRAINING,
    ActivityType.CORE_TRAINING,
    ActivityType.PROGRAMME_EVENT,
}


def default_participant_mode(workflow_kind: str, participant_counts: bool) -> str:
    """Everything else is a visit, and a visit has no participant quantity."""
    if workflow_kind in _PER_SCHOOL_KINDS:
        return ParticipantMode.PER_SCHOOL
    if workflow_kind in _DIRECT_TOTAL_KINDS or participant_counts:
        return ParticipantMode.DIRECT_TOTAL
    return ParticipantMode.NONE


def _item(
    stable_code,
    source_name,
    activity_type,
    delivery_method,
    workflow_kind,
    *,
    intervention=None,
    mapping_mode=MappingMode.FIXED,
    target_audience="School staff",
    evidence_profile="TRAINING_ATTENDANCE",
    salesforce_record_type="TRAINING",
    salesforce_expected_prefix="TS-",
    costing_profile="CLUSTER_TRAINING",
    staff=True,
    partner=True,
    school=True,
    cluster=False,
    project=True,
    requires_ssa=True,
    requires_source=False,
    new_school_only=False,
    client_visit=False,
    client_training=False,
    core_slot_type="",
    support_objective="SSA_INTERVENTION_SUPPORT",
    non_school=True,
    multi_day=False,
    participant_counts=False,
    programme_category="",
    is_training_course=False,
    training_category="",
    ssa_indicator_label="",
    standard_support=False,
    participant_mode=None,
    certified_agency=False,
    requires_project=False,
):
    return {
        "stable_code": stable_code,
        "source_name": source_name,
        "display_name": source_name,
        "description": "",
        "activity_type": activity_type,
        "delivery_method": delivery_method,
        "workflow_kind": workflow_kind,
        "target_audience": target_audience,
        "staff_delivery_allowed": staff,
        "partner_delivery_allowed": partner,
        "individual_school_allowed": school,
        "cluster_delivery_allowed": cluster,
        "project_delivery_allowed": project,
        "requires_school": school and not cluster,
        "requires_cluster": cluster and not school,
        "requires_project": requires_project,
        "standard_support": standard_support,
        "certified_agency_delivery_allowed": certified_agency,
        # Derived from the workflow kind unless stated. The derivation is the
        # operational truth: cluster work multiplies participants per member
        # school, in-school training takes a total, and a visit takes none.
        "participant_mode": participant_mode
        or default_participant_mode(workflow_kind, participant_counts),
        "requires_current_ssa": requires_ssa,
        "requires_source_activity": requires_source,
        "new_school_only": new_school_only,
        "counts_toward_client_visit": client_visit,
        "counts_toward_client_training": client_training,
        "core_slot_type": core_slot_type or None,
        "salesforce_record_type": salesforce_record_type,
        "salesforce_expected_prefix": salesforce_expected_prefix,
        "evidence_profile": evidence_profile,
        "costing_profile": costing_profile,
        "support_objective": support_objective,
        "follow_up_required": requires_source,
        "mapping_mode": mapping_mode,
        "intervention": intervention,
        # Every governed activity can also be entered as a dated central
        # programme-budget line. This is additive: the school/cluster flags
        # above still govern operational delivery, while this flag makes the
        # same approved title available in the non-school Work Plan drawer so
        # its date and catalogue cost enter the budget.
        "non_school_allowed": non_school,
        "multi_day_allowed": multi_day,
        "requires_participant_counts": participant_counts,
        "programme_category": programme_category,
        "is_training_course": is_training_course,
        "universal_training": False,
        "training_category": training_category,
        "ssa_indicator_label": ssa_indicator_label,
    }


SOURCE_CATALOGUE_ITEMS = [
    _item(
        "EDTECH_FOUNDATIONS",
        "EdTech Foundations",
        Type.TRAINING,
        Delivery.IN_SCHOOL_TRAINING,
        ActivityType.IN_SCHOOL_TRAINING,
        intervention=INTERVENTION.LEARNING_ENVIRONMENT,
        costing_profile="IN_SCHOOL_TRAINING",
        client_training=True,
    ),
    _item(
        "EDTECH_INTEGRATION",
        "EdTech Integration",
        Type.TRAINING,
        Delivery.IN_SCHOOL_TRAINING,
        ActivityType.IN_SCHOOL_TRAINING,
        intervention=INTERVENTION.LEARNING_ENVIRONMENT,
        costing_profile="IN_SCHOOL_TRAINING",
        client_training=True,
    ),
    _item(
        "LEARNER_CENTERED_APPROACHES",
        "Learner-Centered Approaches",
        Type.TRAINING,
        Delivery.IN_SCHOOL_TRAINING,
        ActivityType.IN_SCHOOL_TRAINING,
        intervention=INTERVENTION.LEARNING_ENVIRONMENT,
        costing_profile="IN_SCHOOL_TRAINING",
        client_training=True,
    ),
    _item(
        "TECH_SKILLS_EMPLOYABLE_FUTURE",
        "Technology Skills for an Employable Future",
        Type.TRAINING,
        Delivery.IN_SCHOOL_TRAINING,
        ActivityType.IN_SCHOOL_TRAINING,
        intervention=INTERVENTION.LEARNING_ENVIRONMENT,
        costing_profile="IN_SCHOOL_TRAINING",
        client_training=True,
    ),
    _item(
        "POST_TRAINING_FOLLOWUP_MEETINGS",
        "Post Training Followup Meetings",
        Type.TRAINING,
        Delivery.CLUSTER_MEETING,
        ActivityType.CLUSTER_MEETING,
        mapping_mode=MappingMode.INHERIT_FROM_SOURCE_ACTIVITY,
        intervention=None,
        requires_source=True,
        cluster=True,
        school=False,
        costing_profile="CLUSTER_MEETING",
        evidence_profile="FOLLOW_UP_MEETING",
        support_objective="GENERAL_FOLLOW_UP",
    ),
    _item(
        "SCHOOL_LEADERSHIP",
        "School Leadership",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.LEADERSHIP,
        cluster=True,
        school=False,
    ),
    _item(
        "ACCOUNTING_FINANCIAL_MANAGEMENT",
        "Accounting and Financial Management",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.FINANCIAL_HEALTH,
        target_audience="School leaders and accountants",
        cluster=True,
        school=False,
    ),
    _item(
        "FEES_ENROLMENT_MARKETING",
        "Fees, Enrollment, and Marketing Management",
        Type.TRAINING,
        Delivery.CLUSTER_MEETING,
        ActivityType.CLUSTER_MEETING,
        intervention=INTERVENTION.ENROLMENT,
        target_audience="School leaders",
        cluster=True,
        school=False,
        costing_profile="CLUSTER_MEETING",
    ),
    _item(
        "GOVERNMENT_STATUTORY_REQUIREMENTS",
        "Government and Statutory Requirements",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.GOVERNMENT_REQUIREMENT,
        cluster=True,
        school=False,
        support_objective="STATUTORY_REQUIREMENT",
    ),
    _item(
        "LEARNING_ENVIRONMENT_TRAINING",
        "Learning Environment",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.LEARNING_ENVIRONMENT,
        cluster=True,
        school=False,
    ),
    _item(
        "BIBLICAL_INTEGRATION",
        "Biblical Integration",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.EXPOSURE_TO_WORD_OF_GOD,
        cluster=True,
        school=False,
    ),
    _item(
        "TAM_I",
        "Teaching as a Mission (TAM) I",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.TEACHING_ENVIRONMENT,
        target_audience="Teachers",
        cluster=True,
        school=False,
    ),
    _item(
        "DISCIPLESHIP_DYNAMICS",
        "Discipleship Dynamics",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.EXPOSURE_TO_WORD_OF_GOD,
        cluster=True,
        school=False,
    ),
    _item(
        "TAM_II",
        "Teaching as a Mission (TAM) II",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.TEACHING_ENVIRONMENT,
        target_audience="Teachers",
        cluster=True,
        school=False,
    ),
    _item(
        "CLA_CHARACTER_DEVELOPMENT",
        "CLA Character Development",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.CHRISTLIKE_BEHAVIOUR,
        cluster=True,
        school=False,
    ),
    _item(
        "LITERACY_NUMERACY_PROJECT",
        "Literacy/Numeracy Project",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.LEARNING_ENVIRONMENT,
        project=True,
        cluster=True,
        school=False,
        support_objective="PROJECT_REQUIREMENT",
    ),
    _item(
        "EARLY_CHILDHOOD_EDUCATION_PROJECT",
        "Early Childhood Education Project",
        Type.TRAINING,
        Delivery.ONLINE,
        ActivityType.TRAINING,
        intervention=INTERVENTION.TEACHING_ENVIRONMENT,
        target_audience="Early childhood teachers",
        costing_profile="ONLINE_TRAINING",
        support_objective="PROJECT_REQUIREMENT",
    ),
    _item(
        "CORE_SCHOOL_FOLLOWUP_VISIT",
        "Core School Visits/Meetings School visits",
        Type.SCHOOL_VISIT,
        Delivery.SCHOOL_VISIT,
        ActivityType.CORE_VISIT,
        mapping_mode=MappingMode.INHERIT_FROM_SOURCE_ACTIVITY,
        intervention=None,
        requires_source=True,
        evidence_profile="SCHOOL_VISIT_FORM",
        salesforce_record_type="VISIT",
        salesforce_expected_prefix="SVE-",
        costing_profile="CORE_SCHOOL_VISIT",
        core_slot_type="VISIT",
        client_visit=False,
        support_objective="GENERAL_FOLLOW_UP",
    ),
    _item(
        "CLIENT_SCHOOL_FOLLOWUP_VISIT",
        "Client School Visits/Meetings School visits",
        Type.SCHOOL_VISIT,
        Delivery.SCHOOL_VISIT,
        ActivityType.FOLLOW_UP_VISIT,
        mapping_mode=MappingMode.INHERIT_FROM_SOURCE_ACTIVITY,
        intervention=None,
        requires_source=True,
        evidence_profile="SCHOOL_VISIT_FORM",
        salesforce_record_type="VISIT",
        salesforce_expected_prefix="SVE-",
        costing_profile="STAFF_SCHOOL_VISIT",
        client_visit=True,
        support_objective="GENERAL_FOLLOW_UP",
    ),
    _item(
        "NEW_SCHOOL_ORIENTATION",
        "New School Orientation",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.LEADERSHIP,
        new_school_only=True,
        cluster=True,
        school=False,
        support_objective="NEW_SCHOOL_ORIENTATION",
    ),
    _item(
        "PARTNER_MEETINGS_ADMIN",
        "Partner Meetings Admin budget",
        Type.ADMIN,
        Delivery.ADMIN,
        ActivityType.PARTNER_ACTIVITY,
        mapping_mode=MappingMode.ADMINISTRATIVE,
        intervention=None,
        target_audience="Partners and authorized staff",
        evidence_profile="ADMIN_NONE",
        salesforce_record_type="NONE",
        salesforce_expected_prefix="",
        costing_profile="ADMIN_PARTNER_MEETING",
        school=False,
        cluster=False,
        project=False,
        requires_ssa=False,
        support_objective="ADMIN_OPERATION",
    ),
    _item(
        "ASA_SSA_DATA_GATHERING",
        "Data Gathering - ASA/SSA Project",
        Type.TRAINING,
        Delivery.SCHOOL_VISIT,
        ActivityType.BASELINE_SSA_VISIT,
        mapping_mode=MappingMode.SSA_COMPLETION_PREREQUISITE,
        intervention=None,
        evidence_profile="SSA_DATA_GATHERING",
        salesforce_record_type="SSA_DATA_GATHERING",
        salesforce_expected_prefix="",
        costing_profile="SSA_DATA_GATHERING",
        requires_ssa=False,
        support_objective="SSA_COMPLETION",
    ),
    _item(
        "STUDENT_TRAINING_YOUTH_CAMPS",
        "Student Training - Youth camps",
        Type.YOUTH_CAMP,
        Delivery.GROUP,
        ActivityType.TRAINING,
        intervention=INTERVENTION.CHRISTLIKE_BEHAVIOUR,
        target_audience="Students",
        evidence_profile="YOUTH_CAMP_SAFEGUARDING",
        costing_profile="STUDENT_CONFERENCE",
        non_school=True,
        multi_day=True,
        participant_counts=True,
        programme_category="Student Programmes",
    ),
    _item(
        "STUDENT_LEADERSHIP_CAMPS",
        "Student Leadership Training - Students Camps",
        Type.YOUTH_CAMP,
        Delivery.GROUP,
        ActivityType.TRAINING,
        intervention=INTERVENTION.CHRISTLIKE_BEHAVIOUR,
        target_audience="Student leaders",
        evidence_profile="YOUTH_CAMP_SAFEGUARDING",
        costing_profile="STUDENT_CONFERENCE",
        non_school=True,
        multi_day=True,
        participant_counts=True,
        programme_category="Student Programmes",
    ),
    _item(
        "STUDENT_CONFERENCE_CAMPS",
        "Student Conference/Camps - Student camps",
        Type.YOUTH_CAMP,
        Delivery.GROUP,
        ActivityType.TRAINING,
        intervention=INTERVENTION.CHRISTLIKE_BEHAVIOUR,
        target_audience="Students",
        evidence_profile="YOUTH_CAMP_SAFEGUARDING",
        costing_profile="STUDENT_CONFERENCE",
        non_school=True,
        multi_day=True,
        participant_counts=True,
        programme_category="Student Programmes",
    ),
    _item(
        "TEACHER_PEDAGOGY_PROFESSIONALISM",
        "Teacher Pedagogy/Professionalism",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=INTERVENTION.LEARNING_ENVIRONMENT,
        target_audience="Teachers",
        cluster=True,
        school=False,
    ),
    _item(
        "TEACHER_LEADERSHIP_CONFERENCE",
        "Teacher Leadership Conference/Camp/Retreat",
        Type.TRAINING,
        Delivery.GROUP,
        ActivityType.TRAINING,
        intervention=INTERVENTION.TEACHING_ENVIRONMENT,
        target_audience="Teachers and school leaders",
        costing_profile="PROGRAMME_EVENT",
        non_school=True,
        multi_day=True,
        participant_counts=True,
        programme_category="People Development",
    ),
    _item(
        "CC_SEL",
        "CC-SEL",
        Type.TRAINING,
        Delivery.IN_SCHOOL_TRAINING,
        ActivityType.IN_SCHOOL_TRAINING,
        intervention=INTERVENTION.CHRISTLIKE_BEHAVIOUR,
        costing_profile="IN_SCHOOL_TRAINING",
        support_objective="PROJECT_REQUIREMENT",
        client_training=True,
    ),
]


#: The authoritative Training Catalogue supplied by programme operations on
#: 2026-08-26.  These 21 rows — and only these rows — may appear in a new
#: Training picker.  ``ssa_indicator`` preserves the source system's wording;
#: ``intervention`` is the canonical eight-code SSA dimension used by Edify
#: analytics.  "Other" is intentionally not forced into a score dimension.
TRAINING_COURSE_REFERENCE = [
    (
        "ACCOUNTING_FINANCIAL_MANAGEMENT",
        "Accounting and Financial Policies",
        "Business Transformation",
        "Fee/Budget/Accounts",
        INTERVENTION.FINANCIAL_HEALTH,
    ),
    (
        "BIBLICAL_INTEGRATION",
        "Biblical Integration",
        "Christian Transformation",
        "Exposure to God's Word",
        INTERVENTION.EXPOSURE_TO_WORD_OF_GOD,
    ),
    (
        "BUDGETING",
        "Budgeting",
        "Business Transformation",
        "Fee/Budget/Accounts",
        INTERVENTION.FINANCIAL_HEALTH,
    ),
    (
        "CLA_CHARACTER_DEVELOPMENT",
        "Christ-like Character Training",
        "Christian Transformation",
        "Christ-Like Behavior",
        INTERVENTION.CHRISTLIKE_BEHAVIOUR,
    ),
    ("CORE_SCHOOL_ORIENTATION", "Core School Orientation", "Other", "Other", None),
    (
        "DISCIPLESHIP_DYNAMICS",
        "Discipleship Dynamics",
        "Christian Transformation",
        "Exposure to God's Word",
        INTERVENTION.EXPOSURE_TO_WORD_OF_GOD,
    ),
    (
        "EARLY_CHILDHOOD_EDUCATION_PROJECT",
        "Early Childhood Education",
        "Education",
        "Teaching Environment",
        INTERVENTION.TEACHING_ENVIRONMENT,
    ),
    (
        "EDTECH_FOUNDATIONS",
        "EdTech Foundations Training",
        "EdTech",
        "Learning Environment",
        INTERVENTION.LEARNING_ENVIRONMENT,
    ),
    (
        "EDTECH_INTEGRATION",
        "EdTech Integration",
        "EdTech",
        "Learning Environment",
        INTERVENTION.LEARNING_ENVIRONMENT,
    ),
    (
        "FEES_ENROLMENT_MARKETING",
        "Fees, Enrolment, and Marketing Management",
        "Business Transformation",
        "Enrollment",
        INTERVENTION.ENROLMENT,
    ),
    (
        "FINANCIAL_MANAGEMENT",
        "Financial Management",
        "Business Transformation",
        "Access to Credit",
        INTERVENTION.FINANCIAL_HEALTH,
    ),
    (
        "GOVERNMENT_STATUTORY_REQUIREMENTS",
        "Government and Statutory requirements",
        "Business Transformation",
        "Fulfill Government Requirements",
        INTERVENTION.GOVERNMENT_REQUIREMENT,
    ),
    (
        "SCHOOL_LEADERSHIP",
        "Leadership",
        "Education",
        "Leadership Practices",
        INTERVENTION.LEADERSHIP,
    ),
    (
        "LEARNING_ENVIRONMENT_TRAINING",
        "Learning environment",
        "Education",
        "Learning Environment",
        INTERVENTION.LEARNING_ENVIRONMENT,
    ),
    (
        "LITERACY_NUMERACY_PROJECT",
        "Literacy/ Numeracy",
        "Education",
        "Learning Environment",
        INTERVENTION.LEARNING_ENVIRONMENT,
    ),
    ("NEW_SCHOOL_ORIENTATION", "New School Orientation", "Other", "Other", None),
    # Owner, 2026-10-06: "School improvement Planning is actually SSA
    # training. can you just link SSA training to Leadership ssa
    # intervention". It was linked to no intervention until then. Its
    # category is the programme's own and stays.
    (
        "SSA_TRAINING",
        "SSA Training",
        "Other",
        "Leadership Practices",
        INTERVENTION.LEADERSHIP,
    ),
    (
        "TECH_SKILLS_EMPLOYABLE_FUTURE",
        "Students Digital Skills Training",
        "EdTech",
        "Learning Environment",
        INTERVENTION.LEARNING_ENVIRONMENT,
    ),
    (
        "TEACHER_PEDAGOGY_PROFESSIONALISM",
        "Teacher Pedagogy/Professionalism",
        "Education",
        "Teaching Environment",
        INTERVENTION.TEACHING_ENVIRONMENT,
    ),
    (
        "TAM_I",
        "Teaching as Mission (TAM)",
        "Christian Transformation",
        "Exposure to God's Word",
        INTERVENTION.EXPOSURE_TO_WORD_OF_GOD,
    ),
    (
        "TEACHING_ENVIRONMENT",
        "Teaching Environment",
        "Education",
        "Teaching Environment",
        INTERVENTION.TEACHING_ENVIRONMENT,
    ),
]


def _new_cluster_training(code, name, category, indicator, intervention):
    return _item(
        code,
        name,
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        intervention=intervention,
        mapping_mode=(
            MappingMode.FIXED if intervention else MappingMode.ADMINISTRATIVE
        ),
        cluster=True,
        school=False,
        requires_ssa=bool(intervention),
        is_training_course=True,
        training_category=category,
        ssa_indicator_label=indicator,
        programme_category=category,
    )


_existing_training_codes = {row["stable_code"] for row in SOURCE_CATALOGUE_ITEMS}
TRAINING_CATALOGUE_ADDITIONS = [
    _new_cluster_training(code, name, category, indicator, intervention)
    for code, name, category, indicator, intervention in TRAINING_COURSE_REFERENCE
    if code not in _existing_training_codes
]

# Repair the overlapping source rows in place.  Stable codes remain unchanged
# so existing Activities and priority rules keep their identity; the governed
# display name, category and SSA association now match the supplied source.
_training_reference_by_code = {
    code: (name, category, indicator, intervention)
    for code, name, category, indicator, intervention in TRAINING_COURSE_REFERENCE
}
#: The trainings every school may attend on top of what its type is entitled
#: to (owner, 2026-10-06: "School Improvement Planning training is universal
#: every schools can attend", and, later the same day, "School improvement
#: Planning is actually SSA training"). See apps.planning.training_entitlement.
UNIVERSAL_TRAINING_CODES = frozenset({"SSA_TRAINING"})
for _training_row in [*SOURCE_CATALOGUE_ITEMS, *TRAINING_CATALOGUE_ADDITIONS]:
    _training_reference = _training_reference_by_code.get(_training_row["stable_code"])
    if _training_reference is None:
        continue
    _name, _category, _indicator, _intervention = _training_reference
    _training_row.update(
        display_name=_name,
        is_training_course=True,
        universal_training=_training_row["stable_code"] in UNIVERSAL_TRAINING_CODES,
        training_category=_category,
        ssa_indicator_label=_indicator,
        programme_category=_category,
        intervention=_intervention,
        mapping_mode=(
            MappingMode.FIXED if _intervention else MappingMode.ADMINISTRATIVE
        ),
        requires_current_ssa=bool(_intervention),
    )

assert len(TRAINING_COURSE_REFERENCE) == 21
assert len({row[0] for row in TRAINING_COURSE_REFERENCE}) == 21
assert UNIVERSAL_TRAINING_CODES <= {row[0] for row in TRAINING_COURSE_REFERENCE}


def _standard(
    stable_code,
    display_name,
    activity_type,
    delivery_method,
    workflow_kind,
    *,
    costing_profile,
    evidence_profile,
    salesforce_record_type,
    salesforce_expected_prefix="",
    participant_mode=None,
    cluster=False,
    school=True,
    certified_agency=False,
    target_audience="School staff",
    support_objective="STANDARD_FIELD_SUPPORT",
    description="",
    requires_ssa=False,
):
    """Ordinary field support — always available, never Project-gated.

    Standard support is not Project-gated, but it is not uniformly exempt from
    SSA either, and the line between the two is what the activity is FOR:

      Exempt — the visit that goes to find out, or that has nothing to do with
      an intervention at all: collecting the SSA itself, data gathering, a
      donor visit, content gathering, a school invitation, a social visit.
      Cluster meetings and cluster training are exempt too, because schools
      frequently complete their SSA during exactly those gatherings.

      Gated — anything delivering or following up an intervention: in-school
      training, coaching, in-school support, a training follow-up visit, and
      the ordinary school visit itself, which this catalogue defines as
      "scheduled against the intervention it is meant to move". Choosing an
      intervention for a school nobody has assessed is choosing it blind.

    Blocking a field officer from VISITING a school over a missing assessment
    is the failure this exemption was written to prevent; that is why the
    finding-out visits stay open. Deciding what a school needs before anyone
    has looked is the opposite failure, and that is what the gate now catches.
    """
    return _item(
        stable_code,
        display_name,
        activity_type,
        delivery_method,
        workflow_kind,
        intervention=None,
        mapping_mode=MappingMode.ANY_SSA_INTERVENTION,
        target_audience=target_audience,
        evidence_profile=evidence_profile,
        salesforce_record_type=salesforce_record_type,
        salesforce_expected_prefix=salesforce_expected_prefix,
        costing_profile=costing_profile,
        school=school,
        cluster=cluster,
        requires_ssa=requires_ssa,
        support_objective=support_objective,
        # Standard support is planned against a school or cluster, not as a
        # standalone dated programme line at a venue.
        non_school=False,
        standard_support=True,
        participant_mode=participant_mode,
        certified_agency=certified_agency,
    ) | {"description": description}


#: §3/§6 — the standard responses every planning context must be able to
#: schedule. One per workflow kind: the drawer derives an activity's costing
#: from the purpose the planner chose, and two standard items costing the same
#: kind would leave the resolver unable to choose (which is precisely the
#: ambiguity that blocked in-school training, with five candidates and no way
#: to pick between them).
STANDARD_SUPPORT_ITEMS = [
    _standard(
        "STANDARD_SCHOOL_VISIT",
        "School Visit",
        Type.SCHOOL_VISIT,
        Delivery.SCHOOL_VISIT,
        ActivityType.SCHOOL_VISIT,
        costing_profile="STAFF_SCHOOL_VISIT",
        evidence_profile="SCHOOL_VISIT_FORM",
        salesforce_record_type="VISIT",
        salesforce_expected_prefix="VS-",
        description=(
            "Ordinary support visit to one school. Scheduled against the "
            "intervention it is meant to move; no participant quantity."
        ),
        # Scheduled against an intervention, by its own definition above.
        requires_ssa=True,
    ),
    _standard(
        "STANDARD_IN_SCHOOL_TRAINING",
        "In-School Training",
        Type.TRAINING,
        Delivery.IN_SCHOOL_TRAINING,
        ActivityType.IN_SCHOOL_TRAINING,
        costing_profile="IN_SCHOOL_TRAINING",
        evidence_profile="TRAINING_ATTENDANCE",
        salesforce_record_type="TRAINING",
        salesforce_expected_prefix="TS-",
        # Standard in-school training is planned for one school, by purpose,
        # not by audience: the drawer asks no participant question at all.
        # It is costed as a school visit, so it has no participant-meal line.
        participant_mode=ParticipantMode.NONE,
        certified_agency=True,
        description=(
            "Training delivered at one school against a target intervention, "
            "outside the programme's named curriculum titles."
        ),
        # In-school training delivers an intervention to a named school.
        requires_ssa=True,
    ),
    _standard(
        "STANDARD_CLUSTER_MEETING",
        "Cluster Meeting",
        Type.TRAINING,
        Delivery.CLUSTER_MEETING,
        ActivityType.CLUSTER_MEETING,
        costing_profile="CLUSTER_MEETING",
        evidence_profile="FOLLOW_UP_MEETING",
        salesforce_record_type="TRAINING",
        salesforce_expected_prefix="TS-",
        participant_mode=ParticipantMode.PER_SCHOOL,
        cluster=True,
        school=False,
        certified_agency=True,
        target_audience="School leaders",
        description=(
            "Cluster-wide meeting. Participants are planned per member school "
            "and the total is derived from live cluster membership."
        ),
    ),
    _standard(
        "STANDARD_CLUSTER_TRAINING",
        "Cluster Training",
        Type.TRAINING,
        Delivery.CLUSTER_TRAINING,
        ActivityType.CLUSTER_TRAINING,
        costing_profile="CLUSTER_TRAINING",
        evidence_profile="TRAINING_ATTENDANCE",
        salesforce_record_type="TRAINING",
        salesforce_expected_prefix="TS-",
        participant_mode=ParticipantMode.PER_SCHOOL,
        cluster=True,
        school=False,
        certified_agency=True,
        description=(
            "Cluster-wide training outside the programme's named curriculum "
            "titles. Participants are planned per member school."
        ),
    ),
    _standard(
        "STANDARD_IN_SCHOOL_COACHING_VISIT",
        "In-School Coaching Visit",
        Type.SCHOOL_VISIT,
        Delivery.SCHOOL_VISIT,
        ActivityType.IN_SCHOOL_COACHING_VISIT,
        costing_profile="STAFF_SCHOOL_VISIT",
        evidence_profile="SCHOOL_VISIT_FORM",
        salesforce_record_type="VISIT",
        salesforce_expected_prefix="VS-",
        description="One-to-one coaching at the school. No participant quantity.",
        # Coaching is intervention delivery, one teacher at a time.
        requires_ssa=True,
    ),
    _standard(
        "STANDARD_TRAINING_FOLLOW_UP_VISIT",
        "Training Follow-up Visit",
        Type.SCHOOL_VISIT,
        Delivery.SCHOOL_VISIT,
        ActivityType.TRAINING_FOLLOW_UP_VISIT,
        costing_profile="STAFF_SCHOOL_VISIT",
        evidence_profile="SCHOOL_VISIT_FORM",
        salesforce_record_type="VISIT",
        salesforce_expected_prefix="VS-",
        description="Follow-up on training already delivered at the school.",
        # Following up an intervention presumes one was chosen for a reason.
        requires_ssa=True,
    ),
    _standard(
        "STANDARD_SCHOOL_VISIT_SSA_COLLECTION",
        "School Visit + SSA Collection",
        Type.SCHOOL_VISIT,
        Delivery.SCHOOL_VISIT,
        ActivityType.SCHOOL_VISIT_SSA_COLLECTION,
        costing_profile="SSA_DATA_GATHERING",
        evidence_profile="SSA_DATA_GATHERING",
        salesforce_record_type="SSA_DATA_GATHERING",
        support_objective="SSA_COLLECTION",
        description="Support visit that also collects the school's SSA.",
    ),
    _standard(
        "STANDARD_IN_SCHOOL_SUPPORT",
        "In-School Support",
        Type.SCHOOL_VISIT,
        Delivery.SCHOOL_VISIT,
        ActivityType.IN_SCHOOL_SUPPORT,
        costing_profile="STAFF_SCHOOL_VISIT",
        evidence_profile="SCHOOL_VISIT_FORM",
        salesforce_record_type="VISIT",
        salesforce_expected_prefix="VS-",
        description="General in-school support against a target intervention.",
        # "Against a target intervention" — the same test as the school visit.
        requires_ssa=True,
    ),
    _standard(
        "STANDARD_DONOR_VISIT",
        "Donor Visit",
        Type.SCHOOL_VISIT,
        Delivery.SCHOOL_VISIT,
        ActivityType.DONOR_VISIT,
        costing_profile="STAFF_SCHOOL_VISIT",
        evidence_profile="SCHOOL_VISIT_FORM",
        salesforce_record_type="VISIT",
        salesforce_expected_prefix="VS-",
        target_audience="Donors and school staff",
        support_objective="RELATIONSHIP",
        description="Hosting a donor or supporter at a school.",
    ),
    _standard(
        "STANDARD_STORY_GATHERING_VISIT",
        "Content Gathering Visit",
        Type.SCHOOL_VISIT,
        Delivery.SCHOOL_VISIT,
        ActivityType.STORY_GATHERING_VISIT,
        costing_profile="STAFF_SCHOOL_VISIT",
        evidence_profile="SCHOOL_VISIT_FORM",
        salesforce_record_type="VISIT",
        salesforce_expected_prefix="VS-",
        support_objective="CONTENT_GATHERING",
        description="Gathering stories, photography or content at a school.",
    ),
    _standard(
        "STANDARD_SCHOOL_INVITATION",
        "School Invitation",
        Type.SCHOOL_VISIT,
        Delivery.SCHOOL_VISIT,
        ActivityType.SCHOOL_INVITATION,
        costing_profile="STAFF_SCHOOL_VISIT",
        evidence_profile="SCHOOL_VISIT_FORM",
        salesforce_record_type="VISIT",
        salesforce_expected_prefix="VS-",
        support_objective="RELATIONSHIP",
        description="Attending a school event Edify was invited to.",
    ),
    _standard(
        "STANDARD_SOCIAL_VISIT",
        "Social Visit",
        Type.SCHOOL_VISIT,
        Delivery.SCHOOL_VISIT,
        ActivityType.SOCIAL_VISIT,
        costing_profile="STAFF_SCHOOL_VISIT",
        evidence_profile="SCHOOL_VISIT_FORM",
        salesforce_record_type="VISIT",
        salesforce_expected_prefix="VS-",
        support_objective="RELATIONSHIP",
        description="Relationship visit with no assessment or training component.",
    ),
]


# ── Field events — attendee-side field operations ───────────────────────────
# District meetings, boot camps, workshops, conferences: the planner attends
# and the MOU travel per-diems price the trip (FIELD_TRAVEL profile derives
# day-trip vs overnight from home district vs destination + the date range).
# Governed vocabulary: the CD manages these like any other catalogue item.
FIELD_EVENT_ITEMS = [
    _item(
        "FIELD_DISTRICT_MEETING",
        "District Meeting",
        Type.FIELD_EVENT,
        Delivery.GROUP,
        ActivityType.FIELD_EVENT,
        mapping_mode=MappingMode.ADMINISTRATIVE,
        intervention=None,
        target_audience="Staff",
        evidence_profile="ADMIN_NONE",
        salesforce_record_type="NONE",
        salesforce_expected_prefix="",
        costing_profile="FIELD_TRAVEL",
        partner=False,
        school=False,
        cluster=False,
        project=False,
        requires_ssa=False,
        support_objective="ADMIN_OPERATION",
        non_school=True,
        multi_day=True,
        programme_category="Field Operations",
    ),
    _item(
        "FIELD_BOOT_CAMP",
        "Boot Camp",
        Type.FIELD_EVENT,
        Delivery.GROUP,
        ActivityType.FIELD_EVENT,
        mapping_mode=MappingMode.ADMINISTRATIVE,
        intervention=None,
        target_audience="Staff",
        evidence_profile="ADMIN_NONE",
        salesforce_record_type="NONE",
        salesforce_expected_prefix="",
        costing_profile="FIELD_TRAVEL",
        partner=False,
        school=False,
        cluster=False,
        project=False,
        requires_ssa=False,
        support_objective="ADMIN_OPERATION",
        non_school=True,
        multi_day=True,
        programme_category="Field Operations",
    ),
    _item(
        "FIELD_WORKSHOP",
        "Workshop",
        Type.FIELD_EVENT,
        Delivery.GROUP,
        ActivityType.FIELD_EVENT,
        mapping_mode=MappingMode.ADMINISTRATIVE,
        intervention=None,
        target_audience="Staff",
        evidence_profile="ADMIN_NONE",
        salesforce_record_type="NONE",
        salesforce_expected_prefix="",
        costing_profile="FIELD_TRAVEL",
        partner=False,
        school=False,
        cluster=False,
        project=False,
        requires_ssa=False,
        support_objective="ADMIN_OPERATION",
        non_school=True,
        multi_day=True,
        programme_category="Field Operations",
    ),
    _item(
        "FIELD_CONFERENCE",
        "Conference",
        Type.FIELD_EVENT,
        Delivery.GROUP,
        ActivityType.FIELD_EVENT,
        mapping_mode=MappingMode.ADMINISTRATIVE,
        intervention=None,
        target_audience="Staff",
        evidence_profile="ADMIN_NONE",
        salesforce_record_type="NONE",
        salesforce_expected_prefix="",
        costing_profile="FIELD_TRAVEL",
        partner=False,
        school=False,
        cluster=False,
        project=False,
        requires_ssa=False,
        support_objective="ADMIN_OPERATION",
        non_school=True,
        multi_day=True,
        programme_category="Field Operations",
    ),
]


# Work the regional roles plan for themselves (2026-12-28): meetings,
# orientations, workshops and reviews, online or in person, in one country or
# several (docs/migration/210-teacher-online-learning-manager.md). Priced as a
# field event is; one held online costs only what the catalogue links to it.
# REGIONAL_ACTIVITY keeps them out of country staff's non-school picker.
REGIONAL_ACTIVITY = "REGIONAL_ACTIVITY"


def _regional(stable_code, name, category, audience="Teachers"):
    return _item(
        stable_code,
        name,
        Type.FIELD_EVENT,
        Delivery.GROUP,
        ActivityType.FIELD_EVENT,
        mapping_mode=MappingMode.ADMINISTRATIVE,
        intervention=None,
        target_audience=audience,
        evidence_profile="ADMIN_NONE",
        salesforce_record_type="NONE",
        salesforce_expected_prefix="",
        costing_profile="FIELD_TRAVEL",
        partner=False,
        school=False,
        cluster=False,
        project=False,
        requires_ssa=False,
        support_objective=REGIONAL_ACTIVITY,
        non_school=True,
        multi_day=True,
        programme_category=category,
    )


REGIONAL_ACTIVITY_ITEMS = [
    _regional("REGIONAL_TEACHER_MEETING", "Teacher Meeting", "Teacher Engagement"),
    _regional(
        "REGIONAL_TEACHER_CONSULTATION", "Teacher Consultation", "Teacher Engagement"
    ),
    _regional(
        "REGIONAL_TEACHER_FOLLOW_UP", "Teacher Follow-up Meeting", "Teacher Engagement"
    ),
    _regional("REGIONAL_ONLINE_ORIENTATION", "Online Orientation", "Orientation"),
    _regional("REGIONAL_COURSE_INDUCTION", "Course Induction", "Orientation"),
    _regional("REGIONAL_LMS_ONBOARDING", "TalentLMS Onboarding Session", "Orientation"),
    _regional("REGIONAL_VIRTUAL_WORKSHOP", "Virtual Workshop", "Online Training"),
    _regional("REGIONAL_WEBINAR", "Webinar", "Online Training"),
    _regional("REGIONAL_REFRESHER_TRAINING", "Refresher Training", "Online Training"),
    _regional("REGIONAL_TEACHER_COACHING", "Teacher Coaching", "Teacher Support"),
    _regional("REGIONAL_TEACHER_MENTORING", "Teacher Mentoring", "Teacher Support"),
    _regional(
        "REGIONAL_TECHNICAL_SUPPORT", "Technical Support Session", "Teacher Support"
    ),
    _regional(
        "REGIONAL_CURRICULUM_REVIEW", "Curriculum Review", "Course Management", "Staff"
    ),
    _regional(
        "REGIONAL_COURSE_DEVELOPMENT",
        "Course Development",
        "Course Management",
        "Staff",
    ),
    _regional(
        "REGIONAL_RESOURCE_PREPARATION",
        "Resource Preparation",
        "Course Management",
        "Staff",
    ),
    _regional(
        "REGIONAL_PROPRIETOR_MEETING",
        "Proprietor Meeting",
        "School Engagement",
        "School leaders",
    ),
    _regional(
        "REGIONAL_SCHOOL_LEADER_MEETING",
        "School Leader Meeting",
        "School Engagement",
        "School leaders",
    ),
    _regional(
        "REGIONAL_CD_MEETING",
        "Country Director Meeting",
        "Country Coordination",
        "Staff",
    ),
    _regional(
        "REGIONAL_PL_MEETING", "Program Lead Meeting", "Country Coordination", "Staff"
    ),
    _regional("REGIONAL_CCEO_MEETING", "CCEO Meeting", "Country Coordination", "Staff"),
    _regional(
        "REGIONAL_MULTI_COUNTRY_WORKSHOP",
        "Multi-country Workshop",
        "Regional Coordination",
        "Staff",
    ),
    _regional("REGIONAL_REVIEW", "Regional Review", "Regional Coordination", "Staff"),
    _regional(
        "REGIONAL_FACILITATOR_MEETING",
        "Facilitator Meeting",
        "Partner Coordination",
        "Partners",
    ),
    _regional(
        "REGIONAL_TECHNICAL_PARTNER_MEETING",
        "Technical Partner Meeting",
        "Partner Coordination",
        "Partners",
    ),
    _regional("REGIONAL_CLUB_MENTOR_TRAINING", "Club Mentor Training", "EdTech Clubs"),
    _regional("REGIONAL_CLUB_SUPPORT", "Club Support Session", "EdTech Clubs"),
    _regional("REGIONAL_INNOVATION_SESSION", "Innovation Session", "EdTech Clubs"),
    _regional("REGIONAL_SCHOOL_VISIT", "Regional School Visit", "Field Implementation"),
    _regional(
        "REGIONAL_CLASSROOM_OBSERVATION",
        "Classroom Observation",
        "Field Implementation",
    ),
    _regional(
        "REGIONAL_TRAINING_VERIFICATION",
        "Training Verification",
        "Field Implementation",
    ),
    _regional(
        "REGIONAL_PROGRESS_REVIEW", "Learning Progress Review", "Monitoring", "Staff"
    ),
    _regional(
        "REGIONAL_IMPLEMENTATION_ASSESSMENT",
        "Implementation Assessment",
        "Monitoring",
        "Staff",
    ),
    _regional("REGIONAL_TEACHER_FEEDBACK", "Teacher Feedback Session", "Evaluation"),
    _regional("REGIONAL_IMPACT_ASSESSMENT", "Impact Assessment", "Evaluation", "Staff"),
    _regional(
        "REGIONAL_LEARNING_EVALUATION", "Learning Evaluation", "Evaluation", "Staff"
    ),
    _regional("REGIONAL_WEEKLY_UPDATE", "Weekly Update", "Reporting", "Staff"),
    _regional("REGIONAL_QUARTERLY_REVIEW", "Quarterly Review", "Reporting", "Staff"),
    _regional("REGIONAL_ANNUAL_REPORT", "Annual Reporting", "Reporting", "Staff"),
    # The Regional Program Lead's own work (2026-12-28,
    # docs/migration/220-regional-program-lead.md).
    _regional(
        "REGIONAL_STRATEGY_MEETING",
        "Regional Strategy Meeting",
        "Regional Coordination",
        "Staff",
    ),
    _regional(
        "REGIONAL_PLANNING_MEETING",
        "Regional Planning Meeting",
        "Regional Coordination",
        "Staff",
    ),
    _regional(
        "REGIONAL_LEARNING_EXCHANGE",
        "Cross-country Learning Exchange",
        "Regional Coordination",
        "Staff",
    ),
    _regional(
        "REGIONAL_COUNTRY_REVIEW",
        "Country Program Review",
        "Country Coordination",
        "Staff",
    ),
    _regional(
        "REGIONAL_COUNTRY_SUPPORT",
        "Country Program Support Visit",
        "Field Implementation",
        "Staff",
    ),
    _regional(
        "REGIONAL_DEPARTMENT_REVIEW",
        "Department Program Review",
        "Regional Coordination",
        "Staff",
    ),
    _regional(
        "REGIONAL_PARTNER_REVIEW",
        "Partner Review Meeting",
        "Partner Coordination",
        "Partners",
    ),
    _regional(
        "REGIONAL_STAKEHOLDER_MEETING",
        "Stakeholder Meeting",
        "Partner Coordination",
        "Partners",
    ),
    _regional(
        "REGIONAL_PL_TRAINING", "Program Lead Training", "Staff Training", "Staff"
    ),
    _regional("REGIONAL_CCEO_TRAINING", "CCEO Training", "Staff Training", "Staff"),
    _regional(
        "REGIONAL_TRAINING_OF_TRAINERS", "Training of Trainers", "Staff Training"
    ),
    _regional(
        "REGIONAL_STAFF_ORIENTATION", "Staff Orientation", "Orientation", "Staff"
    ),
    _regional("REGIONAL_STAFF_COACHING", "Staff Coaching", "Staff Coaching", "Staff"),
    _regional(
        "REGIONAL_LEADERSHIP_COACHING", "Leadership Coaching", "Staff Coaching", "Staff"
    ),
    _regional(
        "REGIONAL_CORE_SCHOOL_VISIT",
        "Core School Visit",
        "Field Implementation",
        "School leaders",
    ),
    _regional(
        "REGIONAL_CHAMPION_SCHOOL_VISIT",
        "Champion School Visit",
        "Field Implementation",
        "School leaders",
    ),
    _regional(
        "REGIONAL_JOINT_FIELD_VISIT",
        "Joint Field Visit",
        "Field Implementation",
        "School leaders",
    ),
    _regional(
        "REGIONAL_CLUSTER_SUPPORT",
        "Cluster Meeting Support",
        "Field Implementation",
        "School leaders",
    ),
    _regional(
        "REGIONAL_SSA_VERIFICATION",
        "SSA Verification Support",
        "Field Implementation",
        "School leaders",
    ),
    _regional(
        "REGIONAL_PARTNER_OBSERVATION",
        "Partner Implementation Observation",
        "Field Implementation",
        "Partners",
    ),
    _regional(
        "REGIONAL_QUALITY_ASSESSMENT",
        "Program Quality Assessment",
        "Monitoring",
        "Staff",
    ),
    _regional("REGIONAL_RESEARCH", "Program Research", "Program Development", "Staff"),
    _regional(
        "REGIONAL_PROGRAM_DOCUMENTATION",
        "Program Documentation",
        "Program Development",
        "Staff",
    ),
    _regional("REGIONAL_DONOR_VISIT", "Donor Visit", "Field Implementation", "Donors"),
    _regional("REGIONAL_CONFERENCE", "Conference", "Program Development", "Staff"),
]


CATALOGUE_ITEMS = [
    *SOURCE_CATALOGUE_ITEMS,
    *TRAINING_CATALOGUE_ADDITIONS,
    *STANDARD_SUPPORT_ITEMS,
    *FIELD_EVENT_ITEMS,
    *REGIONAL_ACTIVITY_ITEMS,
]


ALTERNATE_STABLE_CODES = {
    "TECHNOLOGY_SKILLS_EMPLOYABLE_FUTURE": "TECH_SKILLS_EMPLOYABLE_FUTURE",
    "FEES_ENROLMENT_MARKETING_MANAGEMENT": "FEES_ENROLMENT_MARKETING",
    "CORE_SCHOOL_VISIT_FOLLOWUP": "CORE_SCHOOL_FOLLOWUP_VISIT",
    "CLIENT_SCHOOL_VISIT_FOLLOWUP": "CLIENT_SCHOOL_FOLLOWUP_VISIT",
    "PARTNER_MEETING_ADMIN": "PARTNER_MEETINGS_ADMIN",
    "DATA_GATHERING_ASA_SSA": "ASA_SSA_DATA_GATHERING",
}


# The programme's 28 named interventions are governed source data and their
# count is pinned deliberately — an item appearing or vanishing there is a
# curriculum change, not a code change. Standard field support is counted
# separately so the two can never be confused for one another.
assert len(SOURCE_CATALOGUE_ITEMS) == 28
assert len(TRAINING_CATALOGUE_ADDITIONS) == 5
assert len(STANDARD_SUPPORT_ITEMS) == 12
assert len(FIELD_EVENT_ITEMS) == 4
assert len(REGIONAL_ACTIVITY_ITEMS) == 63
assert len(CATALOGUE_ITEMS) == 112
assert len({row["stable_code"] for row in CATALOGUE_ITEMS}) == 112
assert sum(bool(row["is_training_course"]) for row in CATALOGUE_ITEMS) == 21

# One standard-support item per workflow kind (mirrored by a database
# constraint). Without this the purpose → costing derivation has no single
# answer and ordinary support silently becomes unschedulable again.
_standard_kinds = [row["workflow_kind"] for row in STANDARD_SUPPORT_ITEMS]
assert len(_standard_kinds) == len(set(_standard_kinds)), sorted(_standard_kinds)
