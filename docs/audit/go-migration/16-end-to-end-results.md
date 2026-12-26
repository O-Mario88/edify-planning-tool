# 16. The 25 journeys

Every journey has a server test that walks it through each role, on a real database with no old backend. All pass. "Seen" says where it was also walked or looked at on a screen; no journey was walked on a real phone.

| # | Journey | Server test | Result | Seen |
|--:|---|---|---|---|
| 1 | Admin adds a country, staff sign in | `TestASuperAdminOnboardsCountriesFromTheApp` | Pass | Web |
| 2 | Country priority to performance | `TestACountryPriorityBecomesAnOfficersResult` | Pass | Pages on both |
| 3 | School added, assessed, improved | `TestANewSchoolGoesFromTheRegisterToClearedAccounts` | Pass | Pages on both |
| 4 | Visit, budget, money, accounts | The same | Pass | Pages on both |
| 5 | Partner's work to payment | `TestAPartnersWorkGoesFromAssignmentToPayment` | Pass | Payment on both |
| 6 | Training | `TestAClusterMeetsTrainsAndCountsWhoCame` | Pass | Pages on both |
| 7 | Cluster | The same | Pass | Pages on both |
| 8 | Loan | `TestALendersLoanGoesFromItsRecordToItsRepayments`, `TestTheLoanPortalFromApplicationToLender` | Pass | Pages on both |
| 9 | EdTech, a school's own entry | `TestASchoolGoesFromAddedToPaidInEachEdTechProgram` | Pass | Pages on both |
| 10 | EdTech loan | `TestALoansDevicesAreFollowedFromPaymentToTheFigures` | Pass | Pages on both |
| 11 | Innovation exhibition | `TestAnExhibitionIsPlannedApprovedTwiceAndCompleted` | Pass | Pages on both |
| 12 | Leave | `TestLeaveGoesFromTheRequestToThePlan` | Pass | Pages on both |
| 13 | Performance review | `TestAPerformanceReviewGoesFromTheDraftToTheArchive` | Pass | Pages on both |
| 14 | Acting Program Lead | `TestAnActingProgramLeadWorksInTheLeadsSeat` | Pass | No |
| 15 | Acting Country Director | `TestAnActingCountryDirectorFollowsUpAndDecidesNothing` | Pass | No |
| 16 | Director's follow-up | `TestADirectorsFollowUpReachesTheOfficerAndCloses` | Pass | Pages on both |
| 17 | Phone with no connection | 34 phone tests, and the save's own server test | Pass | Not on a real phone |
| 18 | Completing work in bulk | `TestAFileOfCompletedVisitsReachesTheCalendarAndTheTargets` | Pass | Pages on both |
| 19 | Country's work to the regional dashboard | `TestACountrysWorkReachesTheRegionalDashboard`, `TestTheRegionsTotals` | Pass, by pushed totals. There is no CDC | Web |
| 20 | Staff move country | `TestSixCountriesAndTheThirtyWaysAcross` | Pass: the old sign-in opens nothing in the new country. There is no single "move" button | No |
| 21 | Financial year closes | `TestAFinancialYearStartsOnceAndKeepsTheOldOne` | Pass | No |
| 22 | A country is down | `TestACountryThatStopsIsTriedAgain` | Pass | No |
| 23 | Message to phone to read | `TestAMessageReachesThePhoneAndIsReadInItsConversation` | Pass to the phone's queue. No real phone received it | Phone preview |
| 24 | Money approval tells the next person | `TestANewSchoolGoesFromTheRegisterToClearedAccounts` | Pass | Pages on both |
| 25 | Everything with the old backend stopped | The whole suite | See below | Both sweeps |

**The whole suite.** The last full local run had 405 passes and 2 failures. Both were fixed and pass alone. The full suite then runs on GitHub for each push; pull request 339 shows the result for the commit being read.

**Rated AMBER for web and phone**, because "each journey on every client" was shown by server tests plus a look at every page, not by walking each journey by hand in both apps.
