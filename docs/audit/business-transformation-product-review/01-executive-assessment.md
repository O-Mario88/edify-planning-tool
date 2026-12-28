# 1. Executive assessment

Evaluated on 28 December 2026 by Claude, for Edwin. No product code was changed.

| | Score | Grade |
|---|---|---|
| Business Transformation Officer (BTO) | 39 / 100 | F |
| Loan Partner | 26 / 100 | F |

**Verdict.** Neither experience is ready. A Loan Partner cannot record a new loan or a payment on the web. The phone workflow stops with an error before any money can be recorded. The BTO sees correct totals on the main pages, amounts 100 times too large on the regional page, and no overdue amount anywhere.

## What was tested, and what was not

- Version: commit `09f7e10a`, the branch of draft PR 342, which contains `feature/edify-go-rn-migration`. The later commits on that branch are about the Regional Program Lead and were not re-tested.
- A private copy with its own database. Nothing touched production or live data.
- 74 made-up loans from two lenders. They were inserted directly into the database, because no screen can create a loan. One further loan was taken through the lender workflow until it stopped.
- The browser was used at 1440 and 390 pixels wide. The phone app's server steps were called directly. Its screens were read in code and were not opened on a phone.
- The copy has one country, one district (Mukono) and no confirmed School Self-Assessment (SSA) for this year. Multi-country totals, district coverage and SSA movement were therefore judged from code and page design.
- These are engineering walkthroughs. No real BTO or loan officer took part.
- The faults in the lender workflow appear when the Go service keeps the loan ledger itself, which is what happens once Django is switched off. With Django still connected the workflow uses Django's ledger, and that path was not tested.

## Critical faults (P0)

| # | Fault | Proof |
|---|---|---|
| 1 | The regional Business Transformation page and its Excel file show money 100 times too large. | The page shows UGX 54,800,000,000 disbursed; the loans add up to UGX 548,000,000. Outstanding shows 80,875,000,000 instead of 808,750,000. `regional/oversight.go:471` prints hundredths as whole shillings. |
| 2 | The lender workflow stops before disbursement. | A loan went through nine steps by three roles. "Record the purpose plan and enrolment baseline" then answered "Something went wrong". Three functions in `loans_ledger_roles.sql` leave out or misname required columns (`set_purpose_plan`, `record_enrolment_baseline`, `post_schedule`). |
| 3 | A Loan Partner cannot add a loan on the web. | The form needs a "Governed referral". The list was empty and no web screen creates one. The form also offers a disbursed amount, a date and statuses that the server refuses. |
| 4 | A Loan Partner cannot record a payment on the web. The form offered instead accepts impossible figures. | For a loan of UGX 16,000,000 it saved "principal repaid 99,000,000, outstanding 1". Another loan was marked Repaid while its ledger still showed the full balance. The totals did not move. |
| 5 | A reversed payment still counts as paid. | After `reverse_repayment`, the paid amount stayed UGX 1,590,000. The reversal is saved with no split to principal and interest. |
| 6 | No limit protects lending money. | The BTO's action reserved UGX 500,000,000 from a facility of UGX 100,000,000 for a loan of UGX 12,000,000. The database function also accepted a second disbursement of UGX 999,000,000; the app's own form does check the approved amount. |
| 7 | One lender can read another partner's contact details. | Signed in as the second lender, `/partners` listed all 8 partners and the first lender's profile showed its contact person, phone and email. Loans were correctly hidden. |
| 8 | The web and the phone app disagree about the same lender. | Web: UGX 718.75M outstanding. Phone home: UGX 0 and 0 active loans, because it only counts loans that began as applications. |
| 9 | A loan registered through the lender workflow cannot be confirmed in Salesforce, and stays "Processing, Not disbursed" on the register. | The confirmation answered "The loan must be submitted by an active authorized MFI." The register's status and amount are never updated by the disbursement function. |

## What works and should be kept

- The main totals. Disbursed, outstanding and 30-day risk matched an independent calculation for the BTO, both lenders and one loan officer.
- Loan isolation. A lender could not open, search or act on the other lender's loans, on the web or through the app's service. A loan officer could not open a colleague's loan.
- The Salesforce drawer: two clicks and one field, with the number's format and uniqueness checked.
- The EdTech loan report: one form, linked to the loan, waiting for Impact Assessment.
- The rules of the lender workflow: the same payment is not taken twice, and nobody verifies a payment they recorded.
- "Unknown is not non-compliant" on Government Requirements.

## Recommendation

Fix the nine critical faults first, then rebuild both experiences around one loan record, one register, one Add loan drawer and one Record repayment drawer. See [13-improvement-roadmap.md](13-improvement-roadmap.md).
