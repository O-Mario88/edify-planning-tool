# 17. Production readiness

## Overall: AMBER

| Area | Standard | Measured | |
|---|---|---|---|
| Go does the daily work | 100% verified | 919 of 919 required addresses | GREEN |
| Need of the old backend | Zero | Zero for daily work | GREEN |
| Permissions | 100% of tests | All expected refusals and openings | GREEN |
| Countries apart | 100% of tests | 30 of 30 pairs | GREEN |
| Database integrity | No unexplained difference | None, in test data | GREEN |
| Uganda's records | 100% on an approved copy | No copy available | AMBER |
| Money | 100% agrees | Agrees in test data | GREEN |
| Required workflows | 100% | All chains pass | GREEN |
| Critical functions | 100% | Pass | GREEN |
| Python correctness | 100% of reference cases | 30 of 30, but five functions are not used and no cases were approved by the owner | AMBER |
| Phone journeys | 100% | Server tests and previews. No real phone | AMBER |
| Web journeys | 100% | Server tests and every page. Not each journey by hand | AMBER |
| Double payments | Zero | Zero | GREEN |
| Seen across countries | Zero | Zero | GREEN |
| Open P0 | Zero | 0 | GREEN |
| Open P1 | Zero | 0 | GREEN |
| Open P2 in required workflows | Zero | 0 | GREEN |
| Speed | Targets met | Met for one person. Reads miss 0.25 s at 50 people; requests fail at 250 | AMBER |
| Recovery | Rehearsed and written | 7 of 7 on one machine. No backup restored | AMBER |
| Changes to production | Zero | Zero | GREEN |

GREEN here means shown on made-up data. It does not say that production has been tried.

## Database files that need the owner's approval before any launch

The owner approved all ten on 2026-12-26, as they stood at commit 4cc5b6fb. `money_desk_roles.sql` has changed since, for the two money rules: that addition still needs approval. None is applied to production.

Each gives the app's own database account a right it did not have, or adds a table.

| File | What is new |
|---|---|
| `0008_installation.sql` | One table and one index for the copy's own country |
| `money_desk_roles.sql` | The month an accountant pays for. **Added since the approval:** seeing who agreed to an explanation, and voiding an unpaid invoice whose work was cancelled |
| `roles.sql` | Reading budget reasons, To-Do columns and annual budget totals |
| `loan_roles.sql` | Reading the amount asked for and the date of a referral to a lender |
| `year_rollover_roles.sql` | Starting a financial year |
| `programme_learning_roles.sql` | Programme learning pages |
| `system_health_roles.sql` | Counts for System Health, and the check of the audit chain |
| `action_desk_roles.sql` | Changing HR milestones, reopening a review, deleting a school |
| `mscs_roles.sql` | Reviewing Most Significant Change stories |
| `lending_evidence_roles.sql` | Confirming how a loan was used |

## Before launch

1. The four steps named in [01](01-executive-audit.md).
2. A decision on hosting, and where each country's data may be kept.
3. A restore from backup, timed.
4. A two-week watch on staging with real users and no real money.
