# 200. The school, upload, people and admin pages in Go

2026-12-26. Asked for by Edwin from the list in [191](191-page-saves-in-go.md), "Still not Go's". These 12 pages, and what each page does itself, are now answered by Go with Django off.

| Page | Address | What it does |
|---|---|---|
| Core School plan | `/core-schools/<plan>` | The school's visit and training slots, and the day each is planned for |
| School upload | `/schools/upload` | Takes a CSV or XLSX of new schools or updates |
| School upload preview | `/schools/upload/<batch>/preview` | What each row will do, then Confirm or Cancel |
| School upload result | `/schools/uploads/<batch>/result` | What each row came to |
| SSA upload preview | `/ssa/upload/<batch>/preview` | Each score row checked, then Confirm or Cancel |
| SSA upload result | `/ssa/upload/<batch>/result` | Saved, waiting for a school, or left out |
| Bulk completion batch | `/uploads/bulk-completion/batch/<batch>` | Checks each line, then completes the ready ones |
| Its error report | `/uploads/bulk-completion/batch/<batch>/report` | The lines that need attention, as a spreadsheet |
| One user's page | `/admin-panel/users/<id>` | Edit, invite, unlock, managed people, open or close the account |
| Notification delivery health | `/system-health/notifications` | How email and push sending stand, and a test to yourself |
| Performance conversation document | `/performance-conversation/<review>/document/<stage>` | The frozen conversation, to read, print or download in Word |
| Pulse survey answer page | `/pulse/<id>` | One answer per person, kept without a name |

## Approved for production, not applied yet

`platform/deploy/db/upload_people_roles.sql` (new) is applied to test databases only. Edwin approved it for production on 2026-12-26, as it stands at commit db84b8bc; a later change needs asking again. It grants named columns and changes no table or row. The one thing it lets the gateway delete is a user's own district assignments.

## A setting to give at cutover

`EDIFY_PULSE_KEY` must be the existing application's `SECRET_KEY` while both applications serve the pulse survey. Otherwise a person who answered in one can answer again in the other. Left empty, the gateway uses `EDIFY_JWT_SECRET`.

## How it was checked

- `internal/integration/uploads_test.go` and `people_pages_test.go` open each page as roles that may and may not, and press each action, with no Django behind the gateway: a file is sent, previewed, confirmed, and the rows it saved are read back.
- The rules for each row have unit tests in `internal/importbatch` and `internal/bulkcompletion`.
- Every page was opened in a browser at desktop and phone width with Django off, and each upload was taken from file to result there. So were editing, inviting, unlocking and deleting a user, a delivery test, a survey answer and the Word download.
- Rules were compared with Django by reading its code. The pages were not run side by side with Django on the same file.
- Not checked: production data, a real phone, or a real email or push reaching anyone.

## Differences kept on purpose

- **Preview first.** A school or SSA file saves nothing until its preview is confirmed. A file may be at most 5 MB.
- **School upload.** An update may only touch schools in the uploader's country. The ID of a removed school is blocked. A staff name that matches nobody leaves the school with the person it has, and the name waits in staff set-up.
- **SSA upload.** A date in the future is blocked, and every wrong score on a row is named, not only the first. The planned activities sheet that Django keeps on this page stays at `/ssa/upload?tab=planned-activities`.
- **Bulk completion.** Lines for one training that give different completed dates go to review. Lines are completed one at a time, so a stop part way keeps what was done, and Continue does the rest. Approval of a line follows just after its completion is kept.
- **Core School plan.** It opens only for someone whose schools include it.
- **One user's page.** Saving a profile keeps the regions the person covers. Only an account not yet set up can be invited.
- **Performance conversation.** Django lets any staff member of the same country read it. In Go it opens for the person, the reviewer or their cover, the functional manager, HR and Admin, and leaders within their reach.
- **Long reasons in tables.** The platform keeps every table on one line, so a long reason is read by scrolling the table sideways.
