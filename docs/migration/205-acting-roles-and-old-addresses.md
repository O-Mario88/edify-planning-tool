# 205. Acting roles and old addresses in Go

2026-12-26. Asked for by Edwin: the two gaps left in [191](191-page-saves-in-go.md), "Still not Go's". Both are closed with Django off. No table and no database permission file changed.

## Acting in another person's role

A Programme Lead can appoint an officer, and a Country Director a Programme Lead, to act for them for one month ([11](11-acting-leadership.md)). Go used to refuse that person on many pages and saves. Now:

- **One place decides.** `internal/acting/gate.go` runs before every page and save. It presents the person in the acting role and in the seat they were given. Each module then reads the leader's team or country, and the person's own records stay their own.
- **The rules are Django's own.** `manage.py export_acting_policy`, `export_page_access_rules` and `export_rbac_matrix` write them to files the gateway reads. Tests on both sides fail when a file is out of date.
- **What stays with the leader is refused in words** ("This is not part of your Acting PL appointment…"), is not drawn on the page, and is written to the audit log as `acting_capacity.write_refused`. Every other save made while acting carries the appointment in its audit row.
- **Access keeps to its month and its country.** It ends on the next request after the appointment's last day, when it is cancelled, or when either person no longer fits it.

Code that asks who a person is:

| Question | Ask |
|---|---|
| What may this role do? | `p.RoleKey()` with `rbac` or `pageaccess` |
| Whose team is read? | `p.SupervisorIDs()`, `p.TeamStaffID()`, `p.TeamUserID()`, `auth.TeamSeats` |
| Whose own record is it? | `p.StaffProfileID`, `p.UserID`: always the person's own |
| Is this decision the leader's alone? | `p.ActsForLeader()` |

## Old addresses

`internal/oldaddress` sends about 60 addresses to the page that holds their reading now, by role and with their filters. `manage.py export_old_addresses` asks Django where each role lands and writes `testdata/redirects.json`; a Go test holds the table to it. A role that may not open an address is refused, as in Django.

**A To-Do's or notification's link to one record** (`?open=`, `?engagement=`, `?resolve=`, `?record=1`) opens the page with that record on top, on the web and in the phone app. A reader who may not open the record gets the page alone.

**The staff profile** (`/staff/<id>`), where `/analytics` and `/ssa` lead a Programme Lead, was rebuilt: a Profile tab, the team's or the officer's schools, activities and results, and the line manager's supervision panel. **Any Programme Lead could open any staff profile in Go; now only people within the reader's reach open, as in Django.**

**Core school To-Dos** were corrected on the way: a Programme Lead gets their own core schools and one follow-up for each officer with gaps, as in Django.

## How it was checked

- Every page was opened as an acting Programme Lead and an acting Country Director in Go and in Django, and the differences fixed.
- 949 save addresses were asked of both rules, for both appointments: all agree.
- `internal/integration/acting_capacity_test.go` makes real saves while acting, then checks the audit rows, the refusals, and that access ends with the month, the country or a cancellation.
- Every old address was opened as 11 test accounts in both versions; `old_addresses_test.go` keeps the main ones, the record links and the staff profile's reach. The exported file covers all 19 roles.
- The full Go, web, phone and end-to-end suites pass, and the Django tests for the exported rules. Acting pages, old addresses, a record link and staff profiles were opened in a browser at desktop and phone width.
- Not checked: production data, or a real phone.

## Differences kept on purpose

Acting:
- **Country.** An appointment also stops when the person's own profile is moved to another country. Django keeps it.
- **Saves only Go has**, with no Django rule to follow, are refused while acting. Reading them is allowed.
- **Leave tracker.** An acting Programme Lead reads the lead's team there.

Old addresses:
- `/evidence` still opens for a partner, whom Django refuses.
- `/dashboard` sends a partner and an accountant straight to their page, where Django takes two steps.
- An address of a form or a button, which Django answers with an error when opened, goes to its list.
- `/projects/filter` always goes to `/projects`, with its filters.
- A link to a coaching record that is gone says it is not available; Django shows the page and says nothing.
- `/loans?open=` opens the loans page without the record. `/notifications/<id>/open` belongs to the phone notifications work (PR 336).

Staff profile:
- Completed and overdue count the whole year's work. Django counts the latest 50.
