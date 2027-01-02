# 6. Countries kept apart

Each country has its own database and runs its own copy of the app behind one web address and one phone app. The design and set-up steps are in `docs/migration/203-separate-country-copies.md`.

## What keeps them apart

- A database that only its own copy can open, with its own sign-in accounts and its own signing key.
- Every school carries its country, and the database refuses a school of another one.
- Separate file folders.
- The phone app keeps each country's saved work apart by sign-in.
- The region's totals travel as numbers. No school or person crosses.

## Tested

| Test | Result |
|---|---|
| Six countries (Uganda, Rwanda, Kenya, Ethiopia, Tanzania, Malawi), all 30 pairs: one country's sign-in used at another | Refused, 30 of 30 |
| An Admin adds a country from the app, with places, staff and first sign-in | Pass |
| One country's database stops: the others carry on, and it is tried again | Pass |
| A school file for another country is uploaded | Refused, naming the country |
| Planned work, visits and money of a country reach the regional totals once | Pass |

The tests are in `platform/backend/internal/countryhost` and `internal/countrybuild`. They run on every push as "Separate countries".

## Limits

- The financial year starts in October everywhere.
- Places have four levels at most. Money is in whole units.
- Malawi has no ready-made list of places. Prices and holidays are typed in for each country.
- Only Uganda has map outlines.
- Work saved offline on a phone does not yet carry its country by name. The sign-in keeps it apart today; the name is part of the speed work that follows.
- Moving a member of staff from one country to another means closing one account and opening another.
