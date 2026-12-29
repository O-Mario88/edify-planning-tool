# Business Transformation and lenders

What was built after the owner chose "Fix faults, then simplify" on 28
December 2026. Nothing here is in production, and everything was tested on
made-up data. The evaluation, the ten walkthroughs and the scores are in
`docs/audit/business-transformation-product-review/` (start at 15).

## Where it is

| Part | Where |
|---|---|
| Lender Home, loan register, loan page, partners, BTO Home, menus | `platform/backend/internal/lending` |
| One set of totals for web and phone | `internal/lending/book.go` |
| Balances, payments, reversals | `internal/loans/ledger`, functions in `platform/deploy/db/loans_ledger_roles.sql` |
| School finances and government requirements | `internal/lending/support.go`; asking an officer: `follow.go` |
| Training beside a technology loan | `internal/lending/training.go` |
| Quarterly report | `internal/lending/quarter.go` |
| Totals each country sends | `internal/lending/figures.go`, kept by `internal/frontdoor/store.go` |
| Who signs in for a lender | `internal/lending/people.go` |
| Meeting with a lender | `internal/meetings/schedule.go` (`lenderForm`), filled in by `lending.Service.Meeting` |
| The automatic test of one whole loan | `internal/integration/lending_pages_test.go`; the later parts are in `lending_support_test.go` |
| The test in every country | `internal/countryhost/lending_integration_test.go` (`-short` runs three) |

## Rules

- A balance is never typed. It is what was paid out less what was paid back.
- A payment goes to the oldest amount due first, and to interest before principal.
- The same receipt number cannot be recorded twice for a loan. A mistake is reversed, not deleted.
- A lender sees its own loans only. A CCEO sees schools and what loans paid for, without amounts.
- "Collected of what was due" leaves out money paid ahead. The regional page counts what fell due in the fiscal year; the other pages count everything due to date.
- Money that Edify sends to a lender is recorded by the BTO and confirmed by the lender before it counts.
- A form's address carries the lender, never the text of the form: a value over 128 characters is refused.
- Each country lists its own legal requirements. A school nobody checked is "Not checked", never "Not met".
- A gap counts once Impact Assessment has confirmed it. A follow-up closes itself when the last school's paper is confirmed.
- Money of different currencies is never added up. A country that has sent nothing is named, never shown as zero.
- A lender's account sees nothing until the BTO joins it to its lender.
- Business Transformation may plan the catalogue's Partner Review Meeting, as the Regional Program Lead does.

## Needs the owner's approval before production

1. `platform/deploy/db/lending_pages_roles.sql` (new): the gateway and the activity service may read 19 lending tables. The activity service may also add a requirement, record and confirm a school's check, and join people to a lender or take them off.
2. `platform/deploy/db/loans_ledger_roles.sql` (changed): the functions that add, correct, send back, pay, reverse, change status, record a use check and record money sent.
3. Migration `business_transformation 0021`: a loan may be paid out of a lender's own money.
4. Migration `org_structure 0007`: remembers which school a follow-up was about, and the words added to a quarterly report.

`platform/deploy/country/make-blank.sh` also changed: a blank country database now has the Regional Program Lead's tables.

## Left for later

Bulk upload, receipt and agreement files, a preview before a payment is saved,
and the Country Director's and Vice President's old overview page. The monthly return
left the menu; its address still opens.

Not tested: Django connected, real phones, real users, countries on separate servers.
