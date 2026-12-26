# 10. Web and phone apps

## Every screen

| | Web | Phone app |
|---|--:|--:|
| Roles | 19 | 19 |
| Widths | 10, from 320 to 1920 | 4, from 320 to 430 |
| Screens opened | 4,904 | 541 |
| Server errors | 0 | 0 |
| Links that lead nowhere | 0 | 0 |
| Layout faults | 3, all fixed | 0 that a phone would show |

Results: [results/sweeps.json](results/sweeps.json). Tools: `platform/tools/ui-sweep/sweep.py` and `platform/tools/audit/phone_sweep.py`. Each screen was checked for text cut off, things overlapping or running off the side, targets too small to tap and errors in the console. The remaining lines in the phone results are single-line texts that a phone shrinks to fit and the browser preview does not.

A second pass read the words on every menu page for "Loading", "could not load" and joined words. It found and fixed five parts that never loaded, counts beside the wrong label on leave requests, and values that ran together.

Pictures are in [screenshots](screenshots).

## Working offline on the phone

34 tests cover work saved without a connection: it stays on the phone, is sent once when the connection returns, and a refusal is shown with its reason. The sign-in is kept in the phone's secure store.

## What was not done

- **No real phone was used.** The phone app ran in a browser at phone sizes, and then on an iPhone and an Android simulator with made-up data. The simulators showed eight faults; all are fixed and pass there. A visit, a message reply and a location report were saved on each and found in the test database. The camera, GPS outdoors, notifications arriving, and the shop builds are untested. This keeps the phone journeys at AMBER.
- Map pictures come from a host that this machine may not reach. The outlines and figures were checked.

## For the owner

- Settings opens the website from the phone app (P3, open). Say if it should be in the app.
- On 2026-10-10 the instruction was to centre all figures on phones. On 2026-11-20 small left-aligned tiles were chosen. The later choice is what the app shows.
