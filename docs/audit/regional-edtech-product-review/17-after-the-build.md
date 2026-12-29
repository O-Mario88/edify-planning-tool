# 17. After the build

Edwin chose "Fix faults, then simplify" on 29 December 2026. Steps P0 and P1 of the roadmap were built in the test version the same day. Nothing is in production. The build record is `docs/migration/222-regional-edtech-lead-improvements.md`.

## The six faults

| Fault | Now | How it was checked |
|---|---|---|
| Other countries showed 0 | Each country's copy sends its own totals. Until it does, it is named with a dash and left out of the sums | Automatic test: Rwanda and Kenya with their own copies and databases. Open schools, equipped, units, working and using equal each country's own records |
| Project Coordinators could not open a task | They open it, answer and close it | Automatic test from sending to the answer |
| Home and To-Do disagreed | Home lists every EdTech To-Do | Automatic test |
| Technology bought with loans was missing | Loans stand beside Edify's own purchases, in each country's money | Automatic test and on screen |
| "In use" ignored confirmed checks | It reads the last confirmed check or visit of six months | Automatic test |
| Two meanings of using technology | One: a working device, a teacher using it, 2 hours a week or more | Automatic test |

## The 11 scenarios again

Walked by Claude, who also built the pages, in the running app and in automatic tests with made-up records. These are not usability tests. Real RETLs must repeat them.

| # | Scenario | Before | Now | What there is |
|---|---|---|---|---|
| 1 | Monday review | Partly | Yes | One Home: what needs you, countries and their programs, next dates |
| 2 | Computers bought, not used | No | Yes | Home or Countries names 10 schools. Follow up is 2 clicks and nothing typed. The coordinator can answer |
| 3 | EFT to EIT | Partly | Yes | "Ready for Integration training", 53 schools, with devices beside each |
| 4 | Core schools with nothing | Partly | Yes | Core tab, those with no support first; tick, then Follow up |
| 5 | Exhibition approval | Yes | Yes | Also on Home now. Purpose and safeguarding are still not on the approval form |
| 6 | Vendor maintenance | Partly | Partly | One message covers all of a vendor's faults. The vendor's page now opens with its repairs and the agreements that end soon. Past service is still thin |
| 7 | Workshop, six countries | No | Partly | The Schedule form takes countries, posts or names, and sends invitations. The money goes to the RVP. Tried with one country |
| 8 | Teacher online learning | Partly | Partly | Totals are on Home and in reports. Date of the last upload is still missing |
| 9 | Educational impact | Partly | Partly | The baseline is now the last assessment before support began. No school has enough data yet, and the page says so. It does not say what to look into |
| 10 | Monthly report | Partly | Yes | One page with loans, programs and online learning, beside the words to write, with Print |
| 11 | Mobile field visit | No | Partly | A visit can be planned on the phone-sized web page. Completing one uses the form other regional roles use and was not walked as this role. No offline use; the phone app was not changed |

Yes 6 (was 1), partly 5 (was 7), no 0 (was 3).

## Scores again

| Area | Weight | Before | Now | Why not more |
|---|---|---|---|---|
| Simplicity | 15 | 6 | 12 | 6 menu entries (was 21) and one Home. Partners and Financing has 4 tabs (was 8), and one of them has 4 parts |
| Job description | 15 | 8 | 12 | Own planning and follow-up work. Vendor service history is thin |
| Regional visibility | 10 | 3 | 8 | Countries show their own figures. Two countries tested, not on separate servers |
| Adoption and impact | 15 | 9 | 11 | Right baseline, stages apart. No real results to show yet |
| Automation | 15 | 8 | 12 | Grouped gaps, follow-ups filled in and compared, reports filled in |
| Departmental integration | 10 | 5 | 8 | Coordinators, loans, visits and meetings connect. Another country's staff cannot be asked for each school from here |
| Accuracy and trust | 10 | 4 | 8 | One meaning of use, silent countries named. Not compared with real records |
| Mobile | 5 | 2 | 3 | First column stays, larger tap areas. No offline use for this role |
| Speed | 5 | 4 | 4 | 5 to 135 ms a page on a small copy |
| **Total** | **100** | **49** | **78** | The plan expected 85 |

The three conditions that barred an A are gone in the test version. The score stays below the plan because of the gaps above, and because no real person has used the pages.

## The designs improved again

Edwin asked on 29 December whether the designs could be better. Each built screen was compared with its drawing, on desktop and at 390 px.

| Screen | Was | Is |
|---|---|---|
| Home | One table of 6 columns; the buttons were cut off on desktop and out of view on a phone | "Yours to do", soonest first, and "For the countries to do". 3 columns each, the button always in view |
| Schools | By name, mostly rows of "No devices" | Schools that need something first, with what is missing beside the name |
| Core schools | Five columns of "Missing" | "0 of 4" and one column that names what is missing |
| Partners | 8 tabs | 4: Vendors, Solutions and Agreements, Financing, Events. Old addresses still open |
| A vendor | Contact details first | "Open now" first: repairs, days late, agreements that end within 90 days |
| Reports | Furthest away first; "Actions" menu; nothing on a draft | Soonest first; "Write" or "Continue" |
| A school | Facts first | "What this school needs", who was asked, and "Follow up" |
| Phone | Short tables ran past the edge | Tables of up to 4 columns with buttons wrap and fit, for every role |

Edwin then asked, about the new Home, "is that page professionally done?" It was not: two long grey lists with a wide empty middle, eight equal rows, the same button on every line, and the figures below the fold. It was drawn again, and this replaces the Home row above:

- Four figures first, one height, in one row (two and two on a smaller laptop, for every role).
- "Your to-dos" and "Your next dates" side by side. The line itself opens the to-do. A date shown on the left is not repeated on the right.
- "What holds schools back": each issue as a share of the schools it could touch, with a bar, the most schools first, and "Follow up" or what was asked. At most six, with a link to all.
- The countries below. Checked at 1440, 1280, 1024, 768 and 390 px.

On a phone, Home was still the desktop page squeezed: to-dos in a table that wrapped early beside empty space, below the first screen. It is now drawn in the phone Home the owner chose on 26 December: a greeting band, four figures in one card, to-dos as rows to tap with their own icon, date and next step, then what holds schools back, Quick access and the next dates. It reads the same answer as the desktop page (`components/phone/PhoneHome.tsx`). One country alone gets no Countries table there. Checked at 360, 390 and 430 px, not on a real phone.

The owner then asked for the same check of the other roles ("RPL, RVP, BTO...etc"). All 19 were opened on a phone. Thirteen use `/home` and lacked the greeting band and the equal figures; the web part of PR 337, which restores them, is now on this branch. Four had a Home of their own that was still a squeezed desktop page: the Regional Program Lead, the Business Transformation Officer and the two Loan Partner roles. They are redrawn from the same answers (`components/phone/PhoneRoleHome.tsx`, `HomeParts.tsx`). A Cluster Leader works in the app and has no web Home. Also, for every role on a phone: a long button in a priority row reads "Open", short facts in a card line up at the right, and the swipe hint no longer covers a title. Every link on 18 Homes was opened, at 360, 390 and 430 px. Not seen: a real phone, and the Regional Program Lead's Home with several countries.

## Only the schools assigned for EdTech

Edwin asked that Schools list the schools assigned by CCEOs and Program Leads for EdTech, not every school.

- A school is assigned when a CCEO or Program Lead put it forward for an EdTech program and it was not returned or withdrawn, or when it is in an EdTech project. Schools a Project Coordinator added count too, and "Assigned by" shows it.
- Schools, what holds schools back, the follow-ups, Home and Countries count only these. In the test data that is 104 schools of 704, and 10 core schools of 103.
- Core Schools says how many of the open core schools are assigned, so a gap in coverage still shows.
- Equipment and Loans, and Results, keep every school, because lenders and partners record equipment at schools nobody assigned. A Project Coordinator is still told what such a school needs next. Yearly targets are unchanged.

Found on the way: Download on Schools and on Countries led nowhere. Both work now. The scores were not changed.

## Found while building

- A country's own copy still sent nothing after the first fix, because it looked for a region that only Uganda's copy holds. The two-country test found it.
- The RETL's Planning page listed schools to schedule, which is a CCEO's page. It now shows the RETL's own work.
- The weekly report listed many empty rows. Only what happened is listed.

## Not tested

Real users, real phones, countries on separate servers, Django connected, many users at once, a workshop in several countries, and completing a visit as this role.
