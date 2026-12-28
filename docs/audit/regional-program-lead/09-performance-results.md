# Speed

Measured on 28 December 2026 on one development machine, on a made-up country
of 15,488 schools, 59,402 activities and 177,408 SSA scores, with Redis.
Repeat with `EDIFY_PROGRAM_LOAD=1` and
`TestTheProgramPagesOverFifteenThousandSchools`; it includes the whole
request to the gateway and not the browser's drawing.

| What | Median | p95 | Target | |
|---|---|---|---|---|
| Dashboard, first time | 1,082 ms (once) | | 2 s | Met |
| Dashboard, again | 2.0 ms | 2.8 ms | 500 ms | Met |
| Dashboard, analysis | 2.5 ms | 3.2 ms | 500 ms | Met |
| A country by Program Lead | 30 ms | 33 ms | 300 ms | Met |
| A country by school | 32 ms | 43 ms | 300 ms | Met |
| Oversight, execution | 47 ms | 52 ms | 250 ms | Met |
| Oversight, SSA | 46 ms | 49 ms | 250 ms | Met |
| One school's record | 3.1 ms | 5.2 ms | 250 ms | Met |
| Sending a follow-up | 7.1 ms | 15.3 ms | 500 ms | Met |
| Dashboard just after a save | 42 ms | 44 ms | 2 s | Met |
| 20 readers at once, mixed pages | 152 ms | 218 ms | 250 ms | Met |
| Redis, fetching a value | 0.06 ms | | 1 ms | Met, by Redis's own benchmark |

- **Not met: "cached backend at most 20 ms" for the oversight and country
  pages.** They are counted again from the reading in memory on each request
  and take 30 to 50 ms. The dashboard, which is kept as a page, meets it.
- A dashboard that holds other countries' copies is made anew each time, at
  about 40 ms, so that their next figures are not missed.
- An earlier run the same day, before the machine was quiet, gave p95 358 ms
  for 20 readers at once.
- A browser's drawing time and a real network were not measured.
