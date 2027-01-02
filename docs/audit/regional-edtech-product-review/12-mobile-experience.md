# 12. Mobile

Tested in a browser at 390 by 844. Not tested: a real phone, the phone app, camera, slow network, offline use. The phone app has EdTech forms for the Project Coordinator that work offline (read in the code). None is for the RETL.

| Task | Works? | Note |
|---|---|---|
| Review country performance | Yes | 13 columns, 1,374 px wide in a 350 px window |
| Open a school | Yes | 3.5 screens long |
| Review devices | Yes | Table scrolls sideways |
| Verify equipment | No | By design, the coordinator records and Impact Assessment confirms |
| Take a photograph | Only on "Report a fault" | |
| Record observations | No | The coordinator's form |
| Review training | Yes | |
| Approve an exhibition | Yes | Buttons at the top |
| Schedule a vendor meeting | No | No planning at all |
| Send a follow-up | One task, by typing | See fault 2 |
| Complete a visit | No | No visits |
| Review commitments | Yes | To-Do |

## Measured

| Page | Length in screens | Controls | Lower than 40 px |
|---|---|---|---|
| EdTech Workspace | 3.5 | 35 | 27 |
| My Workspace | 2.3 | 12 | 6 |
| Oversight, Countries | 1.1 | 16 | 10 |
| Oversight, Schools | 2.0 | 44 | 41 |
| Core Schools | not measured | 38 | 33 |
| A school | 3.5 | 2 | 2 |
| Partners | 0.9 | 13 | 13 |
| To-Do | not measured | 19 | 19 |

Buttons and tabs are 32 px high and links in tables 18 px. A thumb needs about 44.

## Faults seen

1. The label "Swipe to view more columns" covers the column headings.
2. Figures are left aligned. Your rule is centered on mobile.
3. The first column does not stay in place, so a row loses its school name when it is scrolled.
4. The notification badge "99+" overlaps the user's picture.
5. The bottom bar has Home and Dashboard, which are two starting pages, and nothing about schools or countries.

## Good

No page is wider than the screen. Tables stay tables and scroll inside their own box. Pages answered in 150 to 350 ms.

## Proposal

Fix the five faults, raise buttons and row links to 44 px, and use Home, My Work, Countries, Schools, More. For field visits the RETL needs two things only: the school's EdTech tab, and one short visit record with a photo and "ask for support". It should join the visit planned in the calendar. It should not become a second equipment check. See `wireframes/13-mobile.png`.

The rule about a country switch showing the previous country's information could not be tested with live separate copies. It must be tested once EdTech totals travel.
