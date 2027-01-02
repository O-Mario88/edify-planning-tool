# 5. Dashboard proposal

## Today

| Page | What it shows first | Problem |
|---|---|---|
| Home | "0 Critical, 0 To-Do, 0 Due today. Nothing needs you right now" | Wrong. To-Do had 10 to 11 items |
| My Workspace | 76.3%, 1%, 85.7%, 56%, then four empty figures | Percentages with no action |
| EdTech Workspace | The same four figures | Repeated |
| EdTech Oversight | The same four figures again | Repeated |

Could the RETL understand the region in 30 seconds? No. The first page is empty, and the second gives percentages without saying what is wrong.

"76.3% progress on priorities" is the clearest example. It is an average of four. Two are ahead (access 32 of 24.7 due, safe use 63 of 37) and two are behind (Foundations 57 of 98.6, Integration 14 of 29.6). The number hides the news.

## Proposed: one Home, in this order

See `wireframes/01-home.png`.

**A. What needs me.** At most seven rows. Each row is a group: what, where, how many, who, by when, one button. Source: the rules the tool already has for suggestions, faults, agreements, approvals and reports. New: grouping, and two missing rules (unused equipment, core schools with nothing).

**B. Six figures.** Each opens its list, carries its date, and says "not sent" instead of 0.

| Figure | Definition | Compared with |
|---|---|---|
| Schools reached | Open schools with a confirmed device, training, project or online month this year. Each counts once | Open schools |
| Core schools with the full minimum | Assessment, Foundations, observation, maintenance plan | Core schools |
| Teachers trained | Different teachers with a verified training | Attendances, shown small |
| Schools using technology | Two hours a week or more at a check in the last six months | Schools with devices |
| Devices working | Working at the last check | Devices checked, and how many never checked |
| Learners who could benefit | Enrollment of schools reached | None |

"Teachers trained" cannot be shown correctly today. Until teachers can be told apart, the figure reads "Attendances".

**C. Countries.** One row each: reached, EFT, EIT, innovation, online, using, what is behind. A row opens coordinator, Program Lead, CCEO, school. An SSA change column joins only when the baseline is corrected, so the drawing leaves it out.

**D. The journey.** One bar per stage, counting every school that has reached that stage by any route. A school may enter anywhere: trained without devices, or devices without training. The page must not force a chain. See [06-edtech-workflow.md](06-edtech-workflow.md).

**E. Coming up.** The next five dates: visits, meetings, exhibitions, reports.

## Removed from the first page

Performance weights, target achievement, work plan execution, the list of 44 suggestions, and every figure without a denominator.
