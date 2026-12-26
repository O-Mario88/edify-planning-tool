# 201. The review, partner, help and dashboard pages in Go

2026-12-26. Asked for by Edwin from the list in [191](191-page-saves-in-go.md), "Still not Go's". These 10 pages, and what each page does itself, are now answered by Go with Django off.

| Page | Address | What it does |
|---|---|---|
| Impact Assessment review workspace | `/ia/verification/<activity>` | One activity's evidence, checks and history, then Verify or Return |
| Partner evidence review | `/ia/partner-evidence/<activity>` | What the partner planned and did, then Complete or Return |
| A partner's assignment | `/partner/assignments/<assignment>` | The brief, then Schedule or Return |
| Partner Monitoring for the Regional Vice President | `/partner-oversight` | One partner at a time, to read |
| Help manager | `/help/manage` | Every article, where it stands, and which pages have a guide |
| Article editor | `/help/manage/new`, `/help/manage/<article>` | Write, review, publish, revise, archive |
| Manual for each role | `/help/export/role/<role>`, `/help/export/complete` | The guides a role may read, as one file |
| Regional Lead's dashboard | `/dashboard` | Overview, Coaching, Programmes, Reporting |
| Coordinator's dashboard | `/dashboard` | Today, Operations, Map |
| HR dashboard | `/dashboard` | Seven views, and the report in Excel or CSV |

## Approved for production, not applied yet

`platform/deploy/db/review_help_roles.sql` (new) is applied to test databases only. Edwin approved it for production on 2026-12-26, as it stands at commit db84b8bc; a later change needs asking again. It grants named columns and changes no table or row. The only rows it lets the gateway delete are a help draft's own readers and pages, which its form replaces whole.

## How it was checked

- `internal/integration/reviews_test.go`, `help_manager_test.go` and `dashboards_test.go` open each page as roles that may and may not, and press each action, with no Django behind the gateway.
- The dashboards' counting rules have unit tests in `internal/rolehome` and `internal/projectspage`.
- The HR dashboard's figures were compared with Django's own on the same test records. All agreed except the age of the oldest case, which can differ by a day (below).
- Every page and view was opened in a browser at desktop and phone width with Django off. An article was taken from draft to published there, partner evidence and an assignment were returned, and the manuals and the HR report were downloaded.
- Not checked: production data, or a real phone. The Coordinator's and Regional Lead's figures were compared with Django by reading its code, not side by side.

## Differences kept on purpose

- **The Map view for HR and the Coordinator** is a table by sub-region. Django draws them a country map, but a Go rule (`TestCanReadMapData`) keeps the map's data, which pins single schools, from both roles. Edwin decided on 2026-12-26 to keep it that way.
- **Article editor.** The text is written plainly: `# ` starts a heading and `- ` a list item. Each step of a review has its own button, and the article shows its history. Django has no button for some of the steps.
- **Manuals.** The file carries its own styles, so it opens anywhere. Django could not match some roles to their address; every role's manual opens in Go.
- **Coverage in the Help manager** counts a page as covered only when a guide names it.
- **Help for this page** opens the page's own guide; it used to open one that was not about the page.
- **Partner Monitoring** offers the Regional Vice President no control that saves.
- **HR's figures.** Counts only: no person, case or pay is named, on the page or in the report. A survey answered by fewer than five people shows no score. Every registered country in reach is counted, and a filter outside it is ignored.
- **Days** are counted in Kampala time. Django counts some in UTC, so an age can differ by one.
- **Delivered** on the Regional Lead's dashboard is a share of the work already due, not of the whole year.
- **"My workspace"** shows on the Regional Lead's dashboard only to someone an Admin has appointed to a region.
- **The view last opened** is not remembered. A dashboard opens on its first view.
- **An activity with no saved name** reads "School Visit" on Today, where Django shows `school_visit`.
- **On the phone app**, an Export link opens on the web, which downloads the file. Before, a page's own Export only reloaded the page.
