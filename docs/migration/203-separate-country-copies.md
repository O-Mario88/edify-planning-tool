# 203. A separate copy of Edify for each country, added from the app

2026-12-26. Decided by Edwin: one database for each country, each country running its own copy of the app (the same code, one address, one phone app), every school carrying its country, and a platform super admin able to add a country from the app with no new code and no app update. It replaces the shared-database choice in [80](80-multi-country-phase-0.md) §4 and the plan in [country-sharding-and-uganda-continuity.md](country-sharding-and-uganda-continuity.md).

Nothing here is in production. Every program below refuses to run against production, as the gateway does. All testing used made-up places, schools, people and money.

## How it fits together

| Part | What it does | Code |
|---|---|---|
| Front door | The one address. It sends each person to their own country's copy and never opens a country's database. | `cmd/frontdoor`, `internal/frontdoor` |
| A country's copy | Its own gateway, background jobs, web, database, database sign-in and secrets. | The existing programs, told their country in `EDIFY_COUNTRY` |
| Country host | Runs in a hosting place. It makes the database of each new country, starts its copy, keeps it running and restarts it if it stops. | `cmd/countryhost`, `internal/countryhost` |
| Country setup | Fills a new database from the form: places, country settings, first administrator. | `internal/countrybuild` |
| The pages | Countries, Add a country, Country Totals. | `platform/web/src/app/countries`, `country-totals` |

## Adding a country

1. A platform super admin opens **Countries**, then **Add a country**.
2. They choose the country. Its currency, time zone, telephone code and map limits are filled in and can be changed.
3. For the ten countries under [Ready-made places](#ready-made-places) the names of the levels and every place are filled in too, with their source and year. The list can be changed, added to or cleared. Elsewhere they add the places with **Add province**, **Add district** and so on, in the country's own words, or from a CSV or Excel file, or both. A file adds to what is typed, and every place can be corrected or removed on the screen. At least one province with one district is needed. They also name the country's first administrator.
4. The country host makes the database and starts the copy. The page shows each step.
5. The page gives a one-time link for the first administrator to choose a password. At this point only that country's administrators can get in.
6. The super admin records where it was checked that the country's law lets its data be kept there, then opens the country to staff.

A country can be paused and opened again. A setup that stops says why, and **Try again** starts it cleanly. Nothing else with the same database name is ever removed.

The country's own administrator can add to every level later, on **Geographical Location Setup**. That right is given in a new country's own database only (`internal/countrybuild`), so no role file changes and Uganda's page stays as it is. A place added there reaches the country registry the next time `countryhost` starts. Renaming or removing a place after the country opens is not built.

A platform super admin is an Admin whose address was granted with `frontdoor grant-admin`. An ordinary Admin cannot add a country.

## What keeps countries apart

- Each database is **sealed** to its country when it is made. A copy opened on another country's database stops before it reads or writes a row.
- Each copy's database sign-in can open its own database only. Each has its own signing key, so a session from one country is refused in every other.
- A database trigger gives every school its country, and the record cannot be removed. In Uganda's database, schools added by Go get theirs as they are saved; schools added by Django get theirs from `countryctl seed-legacy`.
- Each copy's uploaded files go in a folder or bucket with the country in its name. The host refuses a shared one.
- The front door keeps email addresses only as keyed hashes. It holds no record of a country's work.
- **Country Totals** are counts and sums that each copy sends. A country that has sent nothing reads "Not sent yet", never zero.
- The phone app keeps saved work for each country apart.

## Uploading schools

**School Upload** asks for the country first and lists every open country. Each copy keeps its own country's schools only, so choosing another country is refused with how to sign in there. The file is then checked (`internal/importbatch/whose.go`):

| What the file says | What happens |
|---|---|
| Any row's Country column names another country | The whole file is rejected |
| No row's place is in this country, or every phone is another country's | The whole file is rejected |
| One row's District is not in this country | That row is left out, with the reason |
| One row's phone is another country's and it has no Country | That row is left out. Writing this country in its Country column lets it in |
| Nothing says where the school is | It is accepted, as before |

A rejected file saves nothing. The template has a Country column; a file without one still works. This applies in Uganda too, where a row with an unknown district used to be added with a note.

## Uganda

With `EDIFY_COUNTRY` unset, a copy is Uganda's and behaves as before. Uganda's database gets one new table and one index in the registry schema (`0008_installation.sql`) and no change to an existing table. No role file in `platform/deploy/db` changed.

A phone app too old to name a country goes to Uganda's copy, so nobody in Uganda has to update.

The Countries pages belong to the new app. Until Uganda moves off Django, the copy that manages countries has to be another one.

## Ready-made places

`scripts/build_country_places.py` makes one list for each country, kept in `platform/web/src/data/places` and loaded only when that country is chosen. They go into the country's own database when it is made. Uganda's live database is not touched.

| Country | Levels, with how many | Source and year |
|---|---|---|
| Kenya | Region 8, County 47, Sub-county 290, Ward 1,450 | IEBC, 2025; wards from geoBoundaries |
| Rwanda | Province 5, District 30, Sector 416, Cell 2,147 | NISR, 2018; cells from geoBoundaries |
| Tanzania | Region 31, District 170, Ward 3,643, Village (typed) | NBS, 2018 |
| Burundi | Province 5, Commune 42, Zone 451, Colline 3,046 | BCG, 2026 |
| South Sudan | State 11, County 79, Payam 512, Boma (typed) | NBS and partners, 2024 |
| Ethiopia | Region 14, Zone 104, Woreda 1,129, Kebele (typed) | CSA and regional bureaus, 2026 |
| Somalia | Region 18, District 90 | OCHA, 2026 |
| DR Congo | Province 26, Territory or city 165, Sector or chiefdom (typed), Groupement (typed) | GRID3 and Ministry of Health, 2026 |
| Djibouti | Region 6, Sub-prefecture 23 | DISED, 2023 |
| Eritrea | Region 6, Sub-region 58 | OCHA, 2025 |

The base lists are the UN's Common Operational Datasets (`https://data.humdata.org/dataset/cod-ab-<iso>`), licensed CC BY-IGO. The Kenyan wards and Rwandan cells are from [geoBoundaries](https://www.geoboundaries.org), CC BY 4.0, and DR Congo's from GRID3, CC BY 4.0. Keep the attribution, which the form shows.

What is known to be missing or judged:

- **Kenya.** Regions are the eight former provinces, still used by the national government. Sub-counties are the 290 constituencies; the national administration draws some differently. Forty or so wards sat in the wrong constituency in the source. They were placed by the electoral commission's gazetted lists of 2013 and 2022. The ward total of every county adds up to the commission's 1,450, but the wards of 19 of the 47 counties were not read against those lists.
- **Tanzania.** The list is of 2018. Districts and wards made since are missing.
- **Rwanda.** Officially there are 2,148 cells. The source draws one twice, so one may be missing, in Ruhashya sector (Huye).
- **South Sudan.** Abyei is listed beside the ten states. The Pibor and Ruweng administrative areas are under Jonglei and Unity, as the UN has them.
- **Ethiopia.** Three areas in dispute (18 woredas) are left out. Zones called only "Central" or "Southern" in Sidama and Tigray carry the region's name, because a level 2 name is used once in a country.
- **Somalia.** The 18 regions are the UN's, and Somaliland's are among them. The app takes no position on borders.
- **DR Congo.** The source's lower levels are health zones and health areas, which are not administrative units, so they were left out.
- Villages, and levels under the fourth, are not kept.
- National parks, reserves and the Ilemi Triangle are left out.

Uganda's app holds 4 regions and 10 sub-regions (`apps/geography/subregions.py`). The 2024 census reports use a finer grouping, with Buganda, Kigezi, Ankole, Bukedi, Busoga and others. The change is prepared, with a preview and a way back, and Edwin chose on 26 December 2026 to make it when the new app launches: see [206](206-census-sub-regions.md).

To refresh a list, download the source files, run the script, and correct the expected counts in it. It stops when a count is not the one written there.

## Setting up a hosting place (an engineer, once for each place)

The database server must hold no other system, and never Uganda's.

```
frontdoor add-place --name=europe-1 --label="Europe (Amsterdam)"   # prints the place's key once
platform/deploy/country/make-blank.sh                               # the blank database countries are copied from
countryhost run
```

The server's administrator needs the right to make roles and databases, not to be a superuser: tried on PostgreSQL 16 on 27 December 2026 with those rights only, as DigitalOcean gives, but not on DigitalOcean itself.

After an app update, run `make-blank.sh --update` and restart `countryhost`. Settings are documented in `cmd/countryhost`, `cmd/frontdoor` and `internal/countryhost/settings.go`. A copy that already runs joins with `frontdoor register`.

## How it was checked

`internal/countryhost` starts the real programs as separate processes with real databases. It adds Rwanda, Kenya and an invented country at once, and with `EDIFY_TEST_WEB` it adds Tanzania through a real browser. It checks:

- sessions, databases and administrators do not cross between countries;
- a school goes from an empty list to a completed, accounted visit in each country's own money;
- background jobs finish, and totals arrive;
- a killed copy comes back, other copies do not notice, and copies run while the front door is down;
- pause, resume, a stopped setup, try again, and a lost link;
- each of the ten ready-made lists makes a database with every place in it, and Burundi is added in a browser from its whole list;
- places are typed, uploaded, corrected and put back, and the country's administrator adds to every level afterwards;
- a school file for another country is rejected in every country, and its own is kept;
- the first administrator's pages show no Ugandan words.

The Go gateway's existing Uganda tests also pass. CI runs the countries' tests in the job "Separate countries".

### Faults found and fixed on the way

- Four background jobs starting together could wait on each other for ever, because each held a database connection while asking for a second. This could have happened in Uganda too.
- Signing in straight after choosing or resetting a password was refused.
- Renewing a sign-in behind the front door sent the browser to an internal address.

## Limits

- **Financial year** starts in October in every country.
- **Places** have four levels. Some pages still say "Sub-county" and "Parish".
- **Money** is in whole units, so no cents.
- **Prices, compliance rules and holidays** are entered by each country. Only Uganda's holidays are built in.
- **Schools** still need a Salesforce ID.
- **The map** has no district outlines outside Uganda.
- **Language** is English.
- **Adding a country** is on the web, not in the phone app. People in new countries need the updated phone app.
- Not tried: a real phone, a real hosting place, or real data.

## Needed before production

- Edwin's approval of `0008_installation.sql`.
- A hosting place and its database server.
- A decision for each country on where its data may be kept.
