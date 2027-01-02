# Regional and country databases

- Each country may have its own copy and database (`docs/migration/203`). The
  regional records of the RPL are in schema `program_lead` of the copy the
  region works in.
- A country's copy sends counts and sums, never a name, through the front
  door. No dashboard request queries another country's database.
- **How fresh.** A copy looks for changes every 10 seconds and then works its
  figures out anew; the regional copy asks the front door at most every 5
  seconds. A change is on the dashboard in about 16 seconds at worst, from
  these settings and a reading of about a second at 15,488 schools. This was
  worked out, not measured between real servers. In its own copy a figure is
  at most 30 seconds old.
- **When a country is silent.** Its last totals stand with the time they
  came. With none, the row says why and the country is left out of the totals.
- A country sends its whole year, so a month, a district or a priority leaves
  it out, and the page says so.
- Schools and people of such a country are opened in its own copy.
- A country outside the region is not shown (tested with Malawi).
- One regional activity is one record in the regional copy.

Tested with six countries in `TestCountriesKeptInTheirOwnDatabasesAreReadTogether`
and `internal/frontdoor`. The six ran on one machine; no network of real
country servers was available.
