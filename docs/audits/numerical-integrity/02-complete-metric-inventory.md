# 2. Metric inventory

The register is [metric-register.csv](metric-register.csv): one row for each figure that a page draws, with its page, view, section, the roles that saw it, unit, the Go package that makes it, and where one exists its written definition, source, numerator, denominator, states, date basis, period and reach. It is a file and not a table here because it has 7,631 rows.

It is made by a program, so it can be made again: `platform/tools/audit/numbers/crawl.py` opens the pages as each role, and `inventory.py` writes the file.

| Shown as | Figures | With a written definition |
|---|--:|--:|
| table column | 2,605 | 167 |
| tile | 2,009 | 1,017 |
| fact | 1,634 | 110 |
| chart series | 678 | 26 |
| bar with a number | 477 | 8 |
| list count | 228 | 11 |
| **All** | **7,631** | **1,339** |

The same metric on two tabs is two rows. There are 1,535 different names; many of those are names of schools, people and places beside a bar.

**The status column**

- *Checked against the right answer*: 119 rows. The figure was compared with the independent answer (`check.py`).
- *Listed only*: the rest. The figure was seen and listed. Most of them read the shared counting rules, but the row itself was not compared one by one. It is not claimed as verified.

**Definitions.** They come from the platform's own registry (`apps/core/metrics/registry.py`, 583 entries), joined by the exact name. A figure without an entry has empty columns. None was filled in by guesswork.

**Not in the register**

- Home, Messages and the School Directory, which have services of their own. Home was read by hand: an officer's 11 planned, 4 overdue and 6 in progress agree with the records. The directory's 500 schools, 460 in a cluster and 40 without one agree too.
- A single school's profile, drawers, forms, emails, phone notices and the phone app's own screens. The phone app shows the server's figures and works out no totals.
- Pages past the first two of each kind of record, and rows past the first page of a table.

## By module

| Go package | Pages | Figures | Tiles | Defined | Checked |
|---|--:|--:|--:|--:|--:|
| activitypages | 2 | 12 | 0 | 0 | 0 |
| adminops | 3 | 9 | 6 | 2 | 0 |
| adminpanel | 1 | 5 | 0 | 0 | 0 |
| adminusers | 2 | 4 | 0 | 0 | 0 |
| approvalhistory | 1 | 1 | 0 | 0 | 0 |
| batchpayments | 1 | 4 | 0 | 0 | 0 |
| btpages | 2 | 8 | 8 | 8 | 0 |
| budgetpage | 2 | 49 | 36 | 0 | 16 |
| calendarpage | 1 | 5 | 0 | 0 | 0 |
| ccelead | 6 | 28 | 24 | 25 | 0 |
| closedschools | 1 | 7 | 7 | 0 | 0 |
| closurepages | 2 | 7 | 0 | 0 | 0 |
| clusteroversight | 16 | 126 | 0 | 0 | 0 |
| clusterpage | 2 | 59 | 8 | 13 | 0 |
| coreoversight | 1 | 145 | 96 | 8 | 0 |
| coreschools | 1 | 680 | 32 | 28 | 14 |
| costsettings | 2 | 6 | 0 | 0 | 0 |
| coverage | 1 | 9 | 4 | 1 | 0 |
| cpdlearning | 1 | 43 | 25 | 16 | 0 |
| dashboard | 1 | 1069 | 411 | 320 | 18 |
| dataquality | 2 | 6 | 5 | 5 | 0 |
| debriefs | 2 | 35 | 16 | 22 | 0 |
| detailpages | 3 | 1089 | 419 | 320 | 18 |
| disbursements | 1 | 8 | 4 | 5 | 0 |
| edtech | 1 | 3 | 0 | 0 | 0 |
| financedesks | 3 | 21 | 8 | 1 | 0 |
| formdesk | 1 | 2 | 0 | 0 | 0 |
| fundapprovals | 1 | 5 | 4 | 4 | 0 |
| fyplanning | 1 | 2 | 0 | 0 | 0 |
| helpcenter | 1 | 1 | 0 | 0 | 0 |
| hrregister | 17 | 86 | 73 | 77 | 0 |
| hrtoday | 1 | 5 | 4 | 0 | 0 |
| iaframework | 1 | 28 | 25 | 25 | 0 |
| iapages | 11 | 123 | 83 | 80 | 3 |
| leaveapprovals | 1 | 6 | 6 | 5 | 0 |
| leavetracker | 1 | 11 | 0 | 0 | 0 |
| lending | 9 | 57 | 18 | 6 | 0 |
| mypd | 1 | 8 | 8 | 7 | 0 |
| myperformance | 2 | 30 | 30 | 0 | 0 |
| myplan | 1 | 298 | 60 | 40 | 15 |
| mytargets | 1 | 19 | 0 | 1 | 0 |
| myteam | 1 | 11 | 6 | 6 | 0 |
| oversightportfolio | 1 | 93 | 8 | 10 | 6 |
| partnerassigned | 5 | 308 | 60 | 40 | 15 |
| partneroversight | 1 | 55 | 39 | 39 | 8 |
| partnerpayments | 1 | 5 | 0 | 0 | 0 |
| partnerprofile | 1 | 234 | 36 | 15 | 0 |
| partnerworkspace | 1 | 19 | 6 | 9 | 3 |
| peopledirectory | 1 | 30 | 15 | 10 | 0 |
| perfcycle | 1 | 4 | 0 | 0 | 0 |
| personaltimeoff | 2 | 13 | 11 | 0 | 0 |
| planningmonitor | 1 | 212 | 54 | 67 | 12 |
| planningoversight | 21 | 744 | 75 | 121 | 19 |
| planningpage | 1 | 437 | 110 | 118 | 0 |
| plreview | 1 | 4 | 0 | 0 | 0 |
| policycompliance | 1 | 2 | 2 | 2 | 0 |
| prioritiesmaster | 1 | 13 | 4 | 0 | 0 |
| programmerollout | 1 | 37 | 9 | 0 | 0 |
| programmeschools | 1 | 4 | 4 | 0 | 0 |
| projectanalytics | 1 | 122 | 40 | 9 | 0 |
| projectcapacity | 1 | 122 | 40 | 9 | 0 |
| projectmonitoring | 2 | 132 | 50 | 10 | 0 |
| projectmyplan | 2 | 138 | 56 | 21 | 0 |
| projectplanning | 2 | 180 | 76 | 39 | 0 |
| projectprofile | 1 | 122 | 40 | 9 | 0 |
| projectspage | 1 | 40 | 34 | 20 | 0 |
| qualityflags | 1 | 1 | 0 | 0 | 0 |
| reports | 1 | 12 | 5 | 3 | 5 |
| schoolevidence | 1 | 20 | 20 | 20 | 0 |
| schoolprofile | 6 | 1309 | 317 | 59 | 0 |
| ssaverify | 1 | 3 | 0 | 0 | 0 |
| staffactivity | 1 | 11 | 7 | 7 | 0 |
| staffsetup | 1 | 1 | 0 | 0 | 0 |
| systemhealth | 1 | 34 | 0 | 0 | 0 |
| teacherlearning | 8 | 167 | 33 | 23 | 0 |
| teamperformance | 1 | 728 | 51 | 9 | 0 |
| todos | 1 | 32 | 4 | 3 | 0 |
| uploadcenter | 3 | 28 | 18 | 20 | 0 |
| weeklyrequest | 1 | 10 | 6 | 3 | 0 |
| workplan | 1 | 52 | 24 | 24 | 0 |
