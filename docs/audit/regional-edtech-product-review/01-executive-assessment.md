# 1. Executive assessment

Regional Education Technology Lead (RETL). Evaluated on 29 December 2026 by Claude, for Edwin. No product code was changed.

**Score: 49 / 100, grade F.** See [16-product-scorecard.md](16-product-scorecard.md). After the build it is 78: see [17-after-the-build.md](17-after-the-build.md).

**Verdict.** The measuring underneath is better than the experience on top. Reach counts each school once, access is kept apart from use, and an exhibition can be returned, corrected and approved without trouble. But the role cannot do four things it exists for: see every country, plan its own work, turn a group of problem schools into one follow-up, and trust that a task it gives can be finished. The same six figures appear on several pages while the most useful list, "computers bought and not used", does not exist.

## What was tested, and what was not

- Version: commit `84b67ccd`, the branch of draft PR 344, which contains `feature/edify-go-rn-migration`.
- A private copy with its own database. Nothing touched production or live data.
- Made-up data: 704 open schools in Uganda (103 core), 30 EdTech loans, 640 devices, 71 trainings, 6 faults, 2 vendors. Most of it was put straight into the database, so the entry forms behind it were only partly tested.
- For several countries, Kenya, Rwanda and Ethiopia were added to the region and a stand-in sent their totals the way separate country copies do. Real separate copies were not run.
- Browser at 1440 and 390 pixels wide. No real phone was used and the phone app was not opened.
- These are engineering walkthroughs. No real RETL took part.
- The approved job description and Edify's EdTech framework were not supplied. The duties are taken from section 2 of the brief.

## Critical faults (P0)

| # | Fault | Proof |
|---|---|---|
| 1 | Other countries show as zero, with no warning. | With separate country databases, Kenya sent 1,200 schools to the front door. EdTech Oversight showed Kenya "Open schools 0, Trained 0, Core 0 of 0". Country copies send program and lending totals only (`frontdoor/store.go`), no EdTech totals. |
| 2 | A task given to a Project Coordinator cannot be opened or finished. | The RETL assigned one. The coordinator got a notification, but the page for such tasks (`/extra-work`) answered "This page is not here". The task was not in their To-Do list, and their Tasks tab has no action. The role is missing from the page's list in `apps/core/navigation.py:857`. |
| 3 | Home says "Nothing needs you right now" when 10 or 11 things do. | At the same moment To-Do showed 10 open items, then 11 with the exhibition waiting. Home never receives the EdTech items (`todos/service.go`, `HomeQueue`). My Workspace also says "Pending tasks 0". |
| 4 | Loan money is missing from "Technology paid for". | 30 EdTech loans worth UGX 600,000,000 exist. The figure reads only purchase records and shows none. No page adds up the loans. |
| 5 | "In use" is not reported for equipment that was checked and found unused. | Ten schools have a confirmed check with 0 hours of use. The Loans, Equipment and school pages say "Not reported". Only partner counts feed that column. |
| 6 | The regional page counts working as using. | "Learners in schools using it: 15,539" counts 28 schools with a working device. Only 18 schools use them two hours a week, with 8,806 learners. |

## Serious weaknesses (P1)

- The RETL cannot plan a visit, meeting or workshop, for one country or for six. Calendar offers leave only.
- No action on a group of schools. Forty-four suggestions are listed one school at a time, and the RETL cannot act on the ones that belong to a coordinator.
- The Learning Environment comparison uses the first and last assessment on file. It does not check that support began between them.
- The journey is a strict chain. Thirty trained schools without a readiness assessment show "Not started".
- The menu has 21 entries and about 30 tabs. Three pages open with the same four figures.
- The main school profile never mentions EdTech.

## What works and should be kept

- Unique reach: 79 schools and 42,370 learners matched an independent count. A school in several programs counts once.
- Access, training, use and results are separate figures, each with its definition.
- Exhibition approval: automatic request, two approvals side by side, return with a comment, and a new request that says what changed.
- The monthly report fills in and freezes its own numbers. The RETL types four short texts and no figure.
- The country review page prepares its own agenda: figures, behind-target lines and actions since the last review.
- Permissions: the pages for planning money, loans administration and teacher registration did not open for this role.
- Pages answer in 14 to 39 ms on this copy.

## Recommendation

Fix the six faults first. Then replace the 21-entry menu with six entries, one list of exceptions with one follow-up form, and one Schedule form. That removes pages rather than adding them. See [15-improvement-roadmap.md](15-improvement-roadmap.md).
