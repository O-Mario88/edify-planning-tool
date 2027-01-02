# 14. Speed

Measured on a test copy: one machine, 704 schools, one user, PostgreSQL 16, Go gateway, Next.js. No Redis, no phone, no real network. Real use will be slower.

| Page | First request | Median of five | Main content seen in the browser |
|---|---|---|---|
| Home | 64 ms | 30 ms | 176 ms |
| To-Do | 71 ms | 39 ms | 144 ms |
| EdTech Workspace | 49 ms | 37 ms | 224 ms |
| Oversight | 21 ms | 18 ms | 172 ms |
| Core Schools | 24 ms | 20 ms | 212 ms |
| Schools | 23 ms | 20 ms | 260 ms |
| Results | 90 ms | 19 ms | 168 ms |
| Strategy | 19 ms | 15 ms | 136 ms |
| Partners | 18 ms | 14 ms | 128 ms |
| Reports | 17 ms | 17 ms | 116 ms |
| A school | 44 ms | 34 ms | 152 ms |

First two columns: server time, page included. Go gateway alone, 83 page requests: median 3.7 ms, 95 in 100 under 34 ms, slowest 78 ms. Saves: 179 to 224 ms from click to closed form.

With 53,200 schools the earlier record (`docs/migration/193`) gives 654 ms first and 104 ms after for the workspace, 624 and 11 for Oversight, 724 and 39 for a school. I did not repeat those.

## Against the brief's targets

| Target | Result |
|---|---|
| Redis retrieval 1 ms or less | Not measured. Redis was not running |
| Cached backend 20 ms or less | Met here, median 3.7 ms |
| Button feedback 100 ms or less | Not measured |
| Preloaded tab 100 ms or less | Not measured. A full page takes 116 to 260 ms |
| Warm regional page 500 ms or less | Met here |
| Country drill-down 500 ms or less | Met for one country. Not tested across countries |
| School page 1 second or less | Met here |
| Full regional page 2 seconds or less | Met here, one country only |
| No freezing | None seen |

## Architecture

| Question | Finding |
|---|---|
| Do regional pages ask every country's database? | No. Each country sends totals once, and pages read those. For EdTech nothing is sent, so the speed is that of an empty answer |
| Do heavy sums run at every opening? | They are kept for a short time. The first opening after a change is slower |
| Is unneeded data loaded? | Yes. Pages weigh 92 to 214 KB of HTML and a school opens with all eight tables |
| Does the old interface appear? | Not when pages were opened here. Links on some pages carry the old site's address in this setup; a notification's "Open task" opened with a direct click went to that address. Check it once Django is switched off |
| Do many users at once slow it? | Not tested |

Speed is not this role's problem. Do not spend effort on it before the P0 list.
