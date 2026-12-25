# 198. EdTech programs: equipment and results

Requested by the owner on 25 December 2026. Fifth and last stage of the EdTech workflow, built on docs 194 to 197. Not in production.

The owner's decisions behind it, of the same day: devices are "tracked through the loan and partners", and learners are the school's enrollment.

## What a loan bought

1. **Planned.** Before an EdTech loan is paid out, the lender says how many of each kind it will buy. The Business Transformation Officer can do it for the lender.
2. **Paid.** The Project Coordinator, the Business Transformation Officer and the lender's administrators are told once. A payment over 30 days old when it is first seen is not announced.
3. **Reported.** The lender, or the officer, says what was bought, with the invoice or delivery note. Nothing delivered before the payment is taken, nor the same kind, number and day twice.
4. **Confirmed.** Impact Assessment sees what was planned and what a partner last counted beside the report, then confirms or returns it. A returned item goes back to the lender to correct.

One loan is one row, whatever it bought. The Project Coordinator and the EdTech Lead see lender, amount, purpose and items. Repayment stays with those who see it today.

## One count of a school's equipment

A partner counts everything at a school, a loan's items among them. So its confirmed count takes the place of the deliveries recorded until that day, and later deliveries are added. The same device is never counted twice.

- A device a partner did not find stays in the total, as damaged or missing.
- Ticking that the school has no devices answers for every kind. What was delivered is then all missing.
- Where nobody has checked or counted, the pages say Not reported, never zero.
- Tablets, laptops, desktops, phones, projectors, televisions, interactive whiteboards and printers are devices (the owner added printers on 25 December 2026). Connectivity, solar power, licences, laboratories, digital libraries and anything else are listed apart.

**This changes figures shown before.** Every count of devices, and the priorities that rest on it, now leaves out what is not a device and includes what partners found.

## Follow-ups suggested

| When | Who is asked |
|---|---|
| Devices for 30 days and no EdTech training | Project Coordinator: Foundations training |
| A loan paid 60 days ago with nothing confirmed | Business Transformation Officer |
| No report on a school's devices for six months | Project Coordinator: an Equipment visit |

An administrator can change the days.

## Results

EdTech Oversight has a Results tab.

| Question | Figure |
|---|---|
| Reach | Schools with confirmed support this year, and their enrollment, each school once |
| Access | Schools with working devices |
| Capacity | Schools with a verified Foundations or Integration training this year |
| Adoption | Schools using devices two hours a week or more |
| Integration | Observed teachers applying what they learned |
| Impact | Change in the Learning Environment score |
| Sustainability | Schools in use six months apart, with someone who maintains the devices |

- A school's enrollment is kept when its first support of the year is seen, by the hourly job. A later count does not move the year's figure.
- Reach, Capacity and attendances are of the year chosen. The others are as of today.
- Schools with and without EdTech support stand side by side. The change is not credited to EdTech.

Left out of the owner's list, by the enrollment decision: students taking part and students showing results.

## Pages and forms

| Address | Who |
|---|---|
| `/edtech/partners`, tab Loans | those who read EdTech Partners, and a country's Business Transformation Officer |
| `/edtech/partners`, tab Equipment | those who read EdTech Partners |
| `/edtech/oversight`, tab Results | those who read EdTech Oversight |
| `/edtech/loans/<id>` | the same, and whoever has the loan on the Loans page |
| plan, report and correct, on the loan's page | the lender and the Business Transformation Officer |

Tables download, and each school row has the School ID.

## Database and deployment

- `internal/edtech/schema/migrations/0009_equipment_and_results.sql`: four tables in the `edtech` schema. It **must run before the gateway starts**.
- `platform/deploy/db/edtech_roles.sql` now also lets the gateway write `loan_id` on `impact_edtech_deployment`. The owner approved the file on 25 December 2026. It is not applied to production yet.
- Django migration `impact/0002_edtech_asset_types`: seven more kinds of equipment. It changes the list of choices and no column.

## Tested

On local synthetic data only.

| Suite | Result |
|---|---|
| Equipment (`internal/integration/edtech_equipment_test.go`) | 2 tests pass: one loan from plan to figures with every count worked out by hand, and the follow-ups for silence |
| All Go integration tests | pass. Those that need a running Django application skip |
| Unit tests of every Go package, `go vet` | pass. Lint reports only style notes in older files of the packages changed |
| Django: the impact app and the exported rules | 122 tests pass |
| Web and phone app | no code changed |
| Browser | a loan planned, reported and confirmed by hand as the lender and Impact Assessment; the new pages at desktop and phone width: no layout or serious accessibility finding |

## Limits

- The workflow asks that the figures match one country's own records. They match the test's hand count. **No real country's records were used**, so that comparison is still to be made.
- A partner counts a school's loans together. Where a school has several, In use is shown for all of them.
- The enrollment of a past year is the last on file for that year where none was kept.
- Speed with many schools was not measured for the new pages.
