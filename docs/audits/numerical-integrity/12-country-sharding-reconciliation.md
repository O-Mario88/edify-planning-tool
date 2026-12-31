# 12. Countries

Each country has its own database and its own copy of the app. A regional reader sees the countries' totals put together.

| Check | Result |
|---|---|
| A country's reader sees only that country | Holds, in the page, the export and the database (`TestTwoCountriesAreMadeAndKeptApart`, `TestAPersonReachesTheirOwnCountryAndNoOther`, `TestTheDatabaseKeepsEachRequestToItsCountry`). |
| Region = sum of its countries | Holds (`TestTheRegionsTotals`, `TestEdTechTotalsFromTwoCountries`, `TestLoansInEveryCountry`). |
| Averages across countries weigh by schools | Holds (`regional/totals_test.go`). |
| A country that does not answer | Is named under the total ("Not in these totals: ...") and is not counted as 0. Its own page says it cannot be reached (`TestSixCountriesAndTheThirtyWaysAcross`). |
| Work in several countries | Counts once for the region (`TestAnActivityInSeveralCountriesCountsOnce`). |
| Different currencies | Never added. |

**Corrected:** closed schools in the region's clusters and learners, work of a person with no school, and deleted loans in a lender's money (NUM-030 to NUM-032).

**Not covered:** the independent data set holds one country. Several countries were tested with the existing tests, whose countries are small.
