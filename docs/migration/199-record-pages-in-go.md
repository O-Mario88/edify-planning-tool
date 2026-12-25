# 199. The record, finance, sign-in and offline pages in Go

2026-12-25. Asked for by Edwin from the list in [191](191-page-saves-in-go.md), "Still not Go's". These 13 pages, and what each page does itself, are now answered by Go with Django off.

| Page | Address | What it does |
|---|---|---|
| Password reset | `/reset-password` | "Forgot password?" on the sign-in page mails a link; the link sets a new password once |
| Forced password change | `/change-password` | Everything else sends a person who owes a change here |
| Authenticator set-up | `/settings/two-step/app` | Adds, replaces or removes the app |
| You are offline | `/offline` | Shown by the service worker; lists field actions waiting to send |
| Finance Command Center | `/accounts` | Filters, sorting, Create Disbursement |
| Activity finance detail | `/accounts/activities/<id>` | Budget lines, payments, accounts, finance log |
| Accountant's evidence review | `/accounts/activity-evidence/<id>` | Files to view and download |
| Partner invoice | `/partner-invoices/<id>` | Confirm, return, pay, download, print |
| Submitted budget | `/country-budget/history/<id>` | The copy frozen when it was submitted |
| Closure workspace | `/activities/<id>/closure` | Close and lock, reopen |
| Evidence packet | `/activities/<id>/evidence/detail` | Files and the completeness checklist |
| Activity timeline | `/activities/<id>/timeline` | The IA lifecycle, or the plain history for others |
| Completed activity record | `/completed-activities/<id>` | The locked record, with Reopen for those who may |

The history list of submitted budgets also answers any year and its search in Go.

## Approved for production

Edwin approved both files on 2026-12-25. They are not applied there yet. Neither file changes a table or a row.

- `platform/deploy/db/record_pages_roles.sql` (new): reading only. Named columns of the timeline, payments, accounts, submitted-budget and invoice tables, the uploader's note on an evidence file, and one view, `gateway_read.activity_history`, of the audit rows about activities. The view passes on only four payload entries. The payload itself, an evidence file's storage address and its review note stay unreadable.
- `platform/deploy/db/settings_roles.sql` (changed): one new function, `gateway_settings.remove_totp`, which takes away one person's own authenticator app.

## How it was checked

- `internal/integration/record_pages_test.go` opens each page as roles that may and may not, and saves each action, with no Django behind the gateway. The reset link's check is in `sign_in_test.go`.
- Every page was opened in a browser at desktop and phone width with Django off. Reset, forced change, authenticator set-up, sign-in and removal, closing, confirming and paying an invoice, and an action kept offline and sent later were all done by hand there.
- Eight of the nine finance and activity pages (all but the completed record) were opened in Django on the same records; the two timelines open there as a drawer and were compared by reading the code.
- Not checked: production data, a real phone, or push notifications.

## Differences kept on purpose

- **Sign-in.** Forgot password is its own step. A code from the app is asked for as such, not as "sent to you". The change-password page has Sign out. As in Django, there is no QR code.
- **Offline.** Only a drawer that was already open when the signal dropped is kept, and its files must already be uploaded. Pages and static files are not cached. Entries an old Django page kept are listed as needing to be entered again. The app is not made installable.
- **Finance.** Pages are held to the reader's country, except submitted budgets, as their list already was. The Command Center has one name throughout. The finance detail also lists partner payments and reimbursements. Its NetSuite form is gone: staff enter that number with their accounts. The evidence review links to the finance detail.
- **Invoice.** The Program Lead confirms or returns, and the Accountant pays, from the invoice itself.
- **Submitted budget.** Planned dates show; Django printed a dash. Categories are in words.
- **Closure.** Opening the workspace writes nothing; the close and the nightly refresh store the checklist. An activity type with no Salesforce record says "Not required".
- **Completed record.** It shows whether the figures were really published, the owner's name, and only files that are not quarantined.
- **Evidence packet.** Closed work counts as completed, and accepted evidence as uploaded.
- **Timeline.** One address serves both timelines, by reader. The IA one names who acted, includes starting work and entering a Salesforce ID, and says Closed only for closed work.
- **Lists on phones.** A row's buttons sit under its words on every page; a style clash had squeezed them beside it.
