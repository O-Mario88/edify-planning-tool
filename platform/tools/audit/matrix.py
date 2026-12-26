"""Builds the feature matrix: every address of the old application, where Go
answers it, what proves it, and what is left.

    python matrix.py ../../../docs/audit/go-migration

inventory.tsv is what the role walks saw with Django stopped; go_actions.tsv is
the actions the gateway registered when it started; suite.tsv is what the server
tests saved; the tests' names are read from the source. An address with no proof is never called verified.
"""

import csv
import re
import sys
from collections import Counter, defaultdict
from pathlib import Path

from test_paths import evidence

HERE = Path(__file__).parent
DONE, UNPROVED, PARTLY = (
    "Fully migrated and verified",
    "Implemented but unverified",
    "Partially migrated",
)
REPLACED = "Intentionally superseded"

# What became of the addresses that no walk opened. The first that fits counts.
JUDGED = [
    (
        r"/accounts/(activities/.*/(disburse|netsuite-id)|(partner-payments|reimbursements|transport-payments)/.*/pay)|/fund-requests/generate-request",
        REPLACED,
        "Old one-step money buttons no page draws. The desk that does the step opens instead: Disbursements, Accountability, Partner Payments or Fund Requests.",
    ),
    (
        r"/my-plan/.*/request-amendment",
        REPLACED,
        "Asked on the request itself, where the old and new amounts are shown.",
    ),
    (
        r"/admin/",
        REPLACED,
        "Django's own admin site. System Settings, Users and the desks do its work; developers use the database tools.",
    ),
    (
        r"/(manifest\.webmanifest|offline/evidence-drawer|sw\.js|offline|lander/\?\$)",
        REPLACED,
        "The Next.js app has its own manifest, service worker and offline page.",
    ),
    (
        r"/(login/(verify|state|resend-code)|logout|reset-password)",
        DONE,
        "The identity service: SignIn, VerifySignInCode, RefreshSession, SignOut, ResetPassword.",
        "TestSignIn",
    ),
    (
        r"/settings/two-step/app/remove",
        DONE,
        "POST /api/v1/settings/two-step/totp/remove.",
        "settings tests",
    ),
    (
        r"/messages/(drawer|new/.*|thread/<str:thread_id>|<str:message_id>)|/notifications/drawer",
        DONE,
        "MessagingService and the message page; the writing form asks for records and people itself.",
        "TestAMessageReachesThePhoneAndIsReadInItsConversation",
    ),
    (
        r"/messages/thread/.*/(archive|star)",
        UNPROVED,
        "The messaging service's own address.",
    ),
    (
        r"/notifications/(mark-all-read|<str:notif_id>/(open|read))",
        DONE,
        "UpdateNotificationStatus.",
        "TestAMessageReachesThePhoneAndIsReadInItsConversation",
    ),
    (r"/staff-activity/beat", REPLACED, "Presence is stamped by every request to Go."),
    (
        r"/support/client-defect",
        REPLACED,
        "The web app reports its own faults through OpenTelemetry and System Health.",
    ),
    (
        r"/analytics/(schedule-report|customize-dashboard)",
        REPLACED,
        "The old forms answered with a message and kept nothing that any job read.",
    ),
    (
        r"/finance/actions/.*",
        REPLACED,
        "Old names. Each payment is made on Disbursements, Accountability or Partner Payments, once.",
    ),
    (
        r"/dashboard/(pl-approve|cd-approve|cd-return)",
        REPLACED,
        "The dashboards lead to the exact request, where the decision is made and recorded.",
    ),
    (
        r"/planning/(bulk-action|bulk-schedule|assign-partner-action)",
        DONE,
        "The planning drawers send to /planning/schedule and the partner assignment.",
        "TestAPartnersWorkGoesFromAssignmentToPayment",
    ),
    (
        r"/today/(panel|act)",
        DONE,
        "The To-Do row's own actions: /today/decide, /today/snooze.",
        "To-Do comparison",
    ),
    (
        r"/.*/(rows|table|slots|schools|queue|todo-figures|follow-ups-panel|activity-options|cluster-options|area-drawer|form|portfolio)",
        REPLACED,
        "A piece of a page the old site fetched on its own; Go sends it with the page.",
    ),
    (
        r"/.*(preview|suggestions|search|drilldown|heatmap|eligible-cover|training-capacity|popup|progress|intelligence.*|impact|impact-drawer.*|partial.*)/?",
        REPLACED,
        "A piece of a page or form fetched on its own; Go works it out with the page, the drawer or the save.",
    ),
    (
        r"/clusters/(planner-drawer|detail-drawer.*|impact.*)",
        REPLACED,
        "The cluster's own page and its scheduling drawer hold this.",
    ),
    (
        r"/(ssa|analytics/.*|analytics|exports|loans|loan-applications|team-planning-oversight/projects)/(export|export\.csv|prepare|export-drawer|<str:job_id>/download)",
        DONE,
        "The one export service, POST /api/v1/exports and ExportService.",
        "TestAFileHoldsOnlyWhatItsReaderMayOpen",
    ),
    (
        r"/loans/<str:loan_id>/(salesforce-.*|ia-validation|repayment-snapshots)",
        UNPROVED,
        "LoanRecords drawers on the loan's page.",
    ),
    (r"/ia/lending-evidence/.*", UNPROVED, "The Lending Evidence page's own drawers."),
    (
        r"/ia/impact-reports/.*|/impact-briefs/.*",
        UNPROVED,
        "The impact report page's own drawers (internal/iareports).",
    ),
    (
        r"/ia/learning/findings/.*",
        DONE,
        "One drawer on the finding holds update, review and revise: /ia/learning/findings/{id}.",
        "TestAFindingGoesFromWordsToAnAnswer",
    ),
    (
        r"/ia/(stories|school-evidence)/.*",
        UNPROVED,
        "The school evidence page's own drawers (internal/schoolevidence, internal/qualitydesk).",
    ),
    (
        r"/(recovery-plans|recruitment|candidate-pipeline|offboarding|health-safety|pulse-surveys|compliance-register|employee-relations|recognition)/.*",
        UNPROVED,
        "One drawer on the record holds every step: /{register}/{id}.",
    ),
    (
        r"/my-coaching/.*/acknowledge|/performance-conversation/.*/save",
        UNPROVED,
        "The same step under the conversation's own address.",
    ),
    (
        r"/(country-planning-oversight/follow-up|planning-follow-ups)/.*",
        DONE,
        "/planning-follow-ups/{id}/{acknowledge|ask|waiting|return}.",
        "TestADirectorsFollowUpReachesTheOfficerAndCloses",
    ),
    (
        r"/core-schools/recommendations/.*",
        DONE,
        "/core-schools/recommendations/{id}/{accept|defer|reject}.",
        "TestARecommendationFollowsItsSchoolsWork",
    ),
    (r"/data-quality/issue/.*", UNPROVED, "/data-quality/issue/{id}/{assign|resolve}."),
    (
        r"/work-plan/rvp-decision|/rvp/.*|/country-budget/history/.*",
        UNPROVED,
        "/work-plan/rvp-decision/{approve|return} and the budget page.",
    ),
    (
        r"/partner-oversight/(allowance.*|withdraw/review)",
        DONE,
        "The planned number is changed on EdTech Programs, and withdrawal is confirmed in its drawer.",
        "TestAFullPartnerStopsTheAssignmentUntilItsLimitIsRaised",
    ),
    (
        r"/partner/(invoices|payments)",
        REPLACED,
        "Shown on the partner's Completed & Payments page.",
    ),
    (
        r"/documents/.*|/my-professional-development/.*|/uploads/bulk-completion/.*|/completed-activities/.*",
        UNPROVED,
        "Files and record pages of the same address, checked when they were built (docs 199 to 201).",
    ),
    (
        r"/clusters/<str:cluster_id>/bulk-schedule-drawer",
        UNPROVED,
        "Plan Schools on the cluster's page (screens/bulk_schedule.go).",
    ),
    (
        r"/core-schools/assessment|/leave/calendar/activities|/projects/filters-drawer",
        REPLACED,
        "Shown without a drawer: the school's SSA tab, the leave calendar's own rows, the page's filters.",
    ),
    (
        r"/projects/<str:project_id>/(schools|staff)/assign",
        UNPROVED,
        "Forms on the project's page (projectprofile/saves.go).",
    ),
    (
        r"/dashboard/pl|/dashboard/pl-urgent-schools|/country-planning-oversight/team/.*",
        DONE,
        "The dashboard and oversight pages answer it with their own view.",
        "page comparison",
    ),
    (
        r"/(disbursements|fund-approvals)/detail",
        DONE,
        "The page opens the request asked for.",
        "TestANewSchoolGoesFromTheRegisterToClearedAccounts",
    ),
    (
        r"/fund-requests/weekly/<str:request_id>/disburse",
        DONE,
        "Disbursements pays it.",
        "TestANewSchoolGoesFromTheRegisterToClearedAccounts",
    ),
    (
        r"/activities/<str:activity_id>/(attendance|ssa-upload)",
        DONE,
        "The activity's Complete drawer.",
        "TestAClusterMeetsTrainsAndCountsWhoCame",
    ),
    (r"/extra-work/.*", UNPROVED, "internal/extrawork, the same address."),
    (
        r"/schools/<str:school_id>/delete",
        UNPROVED,
        "The school's own drawer (internal/schooldesk).",
    ),
    (
        r"/priorities/ssa-mapping/.*/save",
        UNPROVED,
        "internal/targetdesk, on the mapping page.",
    ),
]

OLD = "TestEveryRoleIsSentWhereTheExistingApplicationSendsIt"
# Addresses whose step has another address in Go, and the test of that step.
ELSEWHERE = [
    (
        r"/(core-school-health|impact|priority-dashboard|fund-requests|decisions|projects/filter|notifications/settings|ia/attribution/|lander/.*|cluster-oversight/export(-drawer)?|dashboard/whos-online|analytics/(country-director|program-lead|verification-quality|visit-effectiveness))",
        "An old address that leads to today's page, compared for every role.",
        OLD,
    ),
    (
        r"/(clusters/(create|schedule-activity)|schools/add-school)",
        "/clusters/create-drawer, /clusters/schedule-training-drawer, /schools/create-drawer.",
        "TestAClusterMeetsTrainsAndCountsWhoCame, TestASchoolChangesHandsClustersAndState",
    ),
    (
        r"/schools/bulk-assign-(cluster|project)",
        "SchoolActionService.",
        "TestASchoolChangesHandsClustersAndState",
    ),
    (
        r"/clusters/<str:cluster_id>/(edit|delete)",
        "/clusters/{id}/edit-drawer and /delete.",
        "TestASchoolChangesHandsClustersAndState",
    ),
    (
        r"/schools/<str:school_id>/close",
        "/schools/{id}/close-drawer.",
        "TestASchoolChangesHandsClustersAndState",
    ),
    (
        r"/projects/capacity/.*/edit",
        "The same address.",
        "TestProjectCapacityIsSetAndChanged",
    ),
    (
        r"/partner/activities/.*/(start|submit)-action",
        "/partner/activities/{id}/start and /submit.",
        "TestAPartnersWorkGoesFromAssignmentToPayment",
    ),
    (
        r"/(recovery-plans|candidate-pipeline|recruitment|offboarding|onboarding)/?.*",
        "One drawer on the record holds every step.",
        "TestAPostGoesFromTheRequestToTheLastDay, TestAnImprovementPlanGoesToItsOutcome",
    ),
    (
        r"/(employee-relations|health-safety|compensation-benefits|compliance-register|pulse-surveys|recognition)/.*",
        "One drawer on the record holds every step.",
        "TestTheHRRegistersKeepEveryStep",
    ),
    (
        r"/(cce-leadership|my-coaching|team/coaching)/.*",
        "The record's own drawer.",
        "TestCoachingGoesFromTheRegionToTheOfficer",
    ),
    (
        r"/ia/framework/.*|/ia/impact-reports/.*|/impact-briefs/.*|/ia/school-evidence/.*",
        "The page's own drawers and forms.",
        "TestAnImpactReportGoesFromTheMeasureToTheDonor",
    ),
    (
        r"/strategic-priorities/.*/(approve|define|edit|remove|allocate)",
        "The same address.",
        "TestAPrioritysMeasureIsDefinedAgreedAndRemoved",
    ),
    (
        r"/priorities/guidance/.*",
        "The same address; an officer reads it on My Performance.",
        "TestALeadsAsksAreAnsweredAndClosed",
    ),
    (
        r"/training-ceilings/.*|/team-targets/catchup/.*|/staff-activity/.*follow-up.*|/partner-engagements/record",
        "The same address.",
        "TestALeadsAsksAreAnsweredAndClosed",
    ),
    (
        r"/acting-leadership/.*/(cancel|reschedule)",
        "The same address.",
        "TestAProgramLeadAppointsAnActingLeadForAMonth",
    ),
    (
        r"/(visits|map|fy|search|culture-engagement|leave/calendar/?|payroll-readiness|succession-planning|wellness|activities/closure/blocked/?|completed-activities|admin-panel/(page-access-matrix|workflow-rules)|help/(getting-started|features/.*|roles/.*|workflows/.*))",
        "The same address, a page of its own.",
        "TestThePagesOffTheJourneysOpen",
    ),
    (
        r"/(auth/switch-role|change-password)",
        "ActiveRoleService and /change-password on the web.",
        "acting_test.go, accounts_test.go",
    ),
    (
        r"/mfi-portal",
        "Opens /mfi-portal/dashboard.",
        "TestAnOldAddressLeadsToAPageThatOpens",
    ),
    (
        r"/clusters/.*/bulk-schedule-drawer|/planning/bulk-assign-partner-drawer|/planning/assign-partner-modal",
        "/planning/bulk-schedule-drawer and /planning/bulk-assign-partner-drawer.",
        "TestSeveralSchoolsArePlannedInOneSave",
    ),
    (
        r"/programme-rollout/schools|/country-budget/plan-sources|/team-targets/export|/partner-oversight/export",
        "The same address.",
        "TestListsBehindAFigureOpen",
    ),
    (
        r"/projects/.*/(schools|staff)/assign",
        "Forms on the project's page.",
        "TestAProjectIsRunFromItsPage",
    ),
    (
        r"/country-profile/decisions",
        "The same address.",
        "TestACountrysFlagsAreDecided",
    ),
    (r"/partner-oversight/send", "The same address.", "TestPartnerOversightSendIsGos"),
    (
        r"/team-planning-oversight/send",
        "The same address.",
        "TestPastDueWorkIsAskedAbout",
    ),
    (
        r"/rvp/annual/.*/action|/work-plan/rvp-decision",
        "Approve and Return on the budget itself.",
        "acceptance_budget_test.go",
    ),
    (
        r"/messages/(attachments/.*|thread/.*/(archive|star))",
        "Files, star and archive of a conversation.",
        "TestAMessagesFileIsReadByItsPeople",
    ),
    (
        r"/documents/.*/(download|print|versions/new)",
        "The same address; a new version is a form on Manage.",
        "document_library_test.go",
    ),
    (
        r"/my-professional-development/.*",
        "The same address.",
        "acceptance_study_test.go",
    ),
    (
        r"/loans/.*/(ia-validation|repayment-snapshots|salesforce-confirmation|salesforce-return)",
        "Forms on the loan's page.",
        "loan_records_test.go",
    ),
    (
        r"/accounts/budget-amendments/.*/action",
        "Approve, Return and Reject.",
        "budget_amendment_test.go, finance_desks_test.go",
    ),
    (
        r"/fund-requests/weekly/.*/return",
        "The same address.",
        "acceptance_school_test.go",
    ),
    (
        r"/leave/.*/attachment",
        "The same address.",
        "TestALeavesPaperIsForThoseWhoDecideIt",
    ),
    (
        r"/performance-conversation/(priority|value)/.*/save",
        "The staff and manager columns, each its own save.",
        "acceptance_hr_test.go",
    ),
    (
        r"/activities/.*/evidence/action",
        "/activities/{id}/evidence.",
        "TestAPartnersWorkIsUndoneReturnedAndVerified",
    ),
    (r"/extra-work/assign", "The same address.", "extra_work_test.go"),
    (
        r"/my-plan/.*/learning-results/save",
        "The same address.",
        "TestAVisitsLearningResultsAreRecorded",
    ),
    (
        r"/ia/duplicates/.*/action|/data-quality/issue/.*/action",
        "One drawer for each decision.",
        "acceptance_places_test.go",
    ),
    (
        r"/ia/lending-evidence/.*",
        "The same address.",
        "TestALoansEvidenceIsCheckedThenItsConclusionPublished",
    ),
    (r"/ia/samples/.*/resolve", "The same address.", "TestADisputedSampleIsResolved"),
    (r"/ia/stories/.*/decide", "The same address.", "acceptance_desk_test.go"),
    (
        r"/(ssa/upload|schools/uploads)/.*/result/?|/uploads/bulk-completion/.*",
        "The upload's own page.",
        "uploads_test.go, acceptance_bulk_test.go",
    ),
    (
        r"/priorities/ssa-mapping/.*/save",
        "/ia/framework/?tab=rules.",
        "TestAnAdminSettlesOldRecordsAndMappings",
    ),
    (
        r"/priorities/ssa-mapping",
        "Leads to /ia/framework/?tab=rules.",
        "oldaddress_test.go",
    ),
    (
        r"/schools/parishes",
        "The parishes of a sub-county, inside the school form.",
        "TestAPlaceListsThePlacesInsideIt",
    ),
    (
        r"/projects/planning/bulk-schedule",
        "The same address.",
        "TestSeveralProjectSchoolsArePlannedInOneSave",
    ),
    (r"/loan-applications/apply", "/loans/apply, open to the public.", "loans_test.go"),
]

MODULES = {
    "Accounts, sign-in and settings": "login logout auth lander change-password reset-password settings profile admin-panel admin-ops acting-leadership mfi-portal org-structure policy-agreement policy-compliance cost-settings training-ceilings data-repair system-health support search manifest.webmanifest sw.js offline",
    "Home, To-Do and notices": "home todos today actions notifications messages calendar public-holidays home-queue partials",
    "Dashboards and oversight": "dashboard priority-dashboard country-planning-oversight team-planning-oversight cluster-oversight partner-oversight core-schools-oversight planning-monitor planning-follow-ups country-profile country-map map rvp fy districts sub-regions staff-activity escalations decision-log decisions coverage impact reports training-summary quality-checks",
    "Schools and ownership": "schools programme-schools ownership-transfers staff school-closures declining-schools data-quality uploads visits trainings",
    "Clusters": "clusters cluster-management",
    "SSA and Impact Assessment": "ssa ia impact-briefs analytics evidence",
    "Targets and priorities": "strategic-priorities target-distribution priorities my-targets team-targets team-performance",
    "Planning and execution": "planning my-plan activities activity-selection work-plan extra-work completed-activities debriefs pl",
    "Core schools and projects": "core-schools core-school-health projects programme-rollout",
    "Partners": "partner partners partner-engagements partner-invoices",
    "Money": "accounts disbursements fund-approvals fund-requests budget budgets country-budget finance cost-intelligence exports",
    "Loans": "loans loan-applications business-transformation",
    "Learning and documents": "help documents my-professional-development cpd-learning policies",
}


def module(route):
    first = route.strip("/").split("/")[0]
    return next(
        (name for name, parts in MODULES.items() if first in parts.split()),
        "People and HR",
    )


def judge(row, tests, suite):
    """Status, what proves it, and a note."""
    if tests:
        return DONE, ", ".join(tests[:3]), ""
    if int(suite.get(row["route"], {}).get("saves kept", 0)):
        return DONE, "saved in the server test suite", ""
    if row["saved by"]:
        return DONE, "saved in the role walks", ""
    if row["opened by"]:
        return DONE, "opened in the role walks and compared with the old page", ""
    for rule, note, proof in ELSEWHERE:
        if re.fullmatch(rule, row["route"]):
            return DONE, proof, note
    if not row["answer in Go"] or row["answer in Go"].startswith("found"):
        for rule, status, note, *proof in JUDGED:
            if re.fullmatch(rule, row["route"]):
                return status, proof[0] if proof else "", note
    if row["answer in Go"].startswith("same as"):
        return DONE, "", row["answer in Go"] + " (another spelling)"
    if row["drawer opened by"]:
        return (
            UNPROVED,
            "",
            "Its form opens for the roles named; the save has no test of its own.",
        )
    for rule, status, note, *_ in JUDGED:
        if status == REPLACED and re.fullmatch(rule, row["route"]):
            return status, "", note
    if row["answer in Go"]:
        return UNPROVED, "", "Go answers it; no test of its own."
    return PARTLY, "", "Not judged yet."


def main():
    out = Path(sys.argv[1])
    rows = list(csv.DictReader(open(HERE / "inventory.tsv"), delimiter="\t"))
    actions = [
        (re.compile(a["path"].rstrip("/") + "/?"), a)
        for a in csv.DictReader(open(HERE / "go_actions.tsv"), delimiter="\t")
    ]
    tests = evidence(
        [r["route"] for r in rows], HERE.parents[1] / "backend" / "internal"
    )
    suite = {
        r["route"]: r for r in csv.DictReader(open(HERE / "suite.tsv"), delimiter="\t")
    }
    table, by_module = [], defaultdict(Counter)
    for row in rows:
        status, proof, note = judge(row, tests[row["route"]], suite)
        example = re.sub(r"<[^>]+>", "x1", row["route"])
        action = next(
            (a["path"] for match, a in actions if match.fullmatch(example)), ""
        )
        go = (
            "SaveDrawer " + action
            if action
            else "GetPage " + row["route"]
            if row["opened by"]
            else note
        )
        people = sorted(
            {
                p
                for k in ("opened by", "drawer opened by", "saved by")
                for p in row[k].split(", ")
                if p
            }
        )
        name = module(row["route"])
        by_module[name][status] += 1
        table.append(
            [
                name,
                (row["name"] or row["view"].split(".")[-1]).replace("_", " "),
                row["route"],
                go,
                ", ".join(people),
                status,
                proof,
                note,
            ]
        )
    table.sort(key=lambda r: (r[0], r[2]))
    with open(out / "results" / "feature-matrix.csv", "w", newline="") as file:
        writer = csv.writer(file)
        writer.writerow(
            [
                "module",
                "feature",
                "old address",
                "in Go",
                "roles seen using it",
                "status",
                "proof",
                "note",
            ]
        )
        writer.writerows(table)
    order = [DONE, UNPROVED, PARTLY, REPLACED]
    total = sum(by_module.values(), Counter())
    print(
        "| Module | "
        + " | ".join(order)
        + " | All |\n|---|"
        + "--:|" * (len(order) + 1)
    )
    for name, count in sorted(by_module.items()):
        print(
            f"| {name} | "
            + " | ".join(str(count[s]) for s in order)
            + f" | {sum(count.values())} |"
        )
    print(
        "| **All** | "
        + " | ".join(f"**{total[s]}**" for s in order)
        + f" | **{sum(total.values())}** |"
    )
    for r in table:
        if r[5] == PARTLY:
            print("not judged:", r[2], file=sys.stderr)


if __name__ == "__main__":
    main()
