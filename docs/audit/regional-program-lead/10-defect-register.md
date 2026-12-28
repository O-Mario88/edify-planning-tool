# Defect register

Found while building and testing the Regional Program Lead, 28 December 2026.
"Tested" names the automated test that fails without the fix; "seen" is a
fault confirmed by hand only.

| No. | Severity | Defect | State | Evidence |
|---|---|---|---|---|
| RPL-D01 | High | The fund requests of the two regional roles went to any Country Director, and the Regional Vice President was refused | Fixed on the owner's decision | Tested: `TestTheRegionalRolesMoneyGoesToTheVicePresident` |
| RPL-D02 | High | An activity with several cost lines cannot be accounted for by any role: one NetSuite code clears one advance | Fixed on the owner's decision: one code per activity | Tested: `TestTheRegionalRolesMoneyGoesToTheVicePresident`, `AdvanceNetSuiteIdUniquenessTest` |
| RPL-D03 | High | The gateway's database role could not read how far the `program_lead`, `edtech`, `org_structure` and `teacher_learning` schemas were, so their workers never ran | Fixed; the last two on the Teacher Online Learning Manager's branch | Tested: `TestTheGatewayReadsHowFarItsSchemasAre` |
| RPL-D04 | High | A country that did not answer was shown as zero | Fixed | Tested: `TestCountriesKeptInTheirOwnDatabasesAreReadTogether` |
| RPL-D05 | High | The Regional Program Lead was given the Teacher Online Learning Manager's pages | Fixed on the owner's decision | Tested: `TestRegionalPagesRefuseEveryoneElse` |
| RPL-D06 | Medium | An activity's own page showed its estimated cost at a hundredth, for every role | Fixed | Tested: `TestTheRegionalRolesMoneyGoesToTheVicePresident` |
| RPL-D07 | Medium | The dashboard took 23 seconds over 15,466 schools | Fixed: 1.1 seconds the first time, 35 ms after | Measured |
| RPL-D08 | Medium | The menu named Program Oversight twice, and its main button opened the wrong page | Fixed | Tested: `TestTheProgramLeadsMenuIsShortAndLosesNothing` |
| RPL-D09 | Medium | Both regional roles were offered each other's activities to plan, and saw each other's meetings | Fixed on the Teacher Online Learning Manager's branch | Tested there: `regional_roles_test.go` |
| RPL-D10 | Medium | Planning, My Plan and Completed Activities opened for both roles but were in neither menu | Fixed on the Teacher Online Learning Manager's branch | Seen |
| RPL-D11 | Low | A count of zero overdue coaching sessions has a red icon | Left: every figure tile in the application takes its icon's color from its name | Seen |
| RPL-D12 | Medium | Lists and files of schools and activities did not name the School ID | Fixed | Tested: `TestTheProgramLeadsReachEndsWhereItShould` |
| RPL-D13 | Low | Work at no school stood under a Program Lead without a name | Fixed | Tested: `TestTheProgramDashboardOpensWhatIsBehindEachFigure` |
| RPL-D14 | Medium | EdTech downloads had lost their addresses when the two roles' branches were joined | Fixed | Tested: web tests |
| RPL-D15 | High | A country visit could not be recorded without a signal | Fixed | Tested: `offlineForms`, `TestAMeetingFromPlanToFollowUp`. Not on a phone |
| RPL-D16 | High | A country's copy could send figures from before the save that made it send, and then nothing for 15 minutes | Fixed | Tested: `TestTheRegionFollowsACountrysWorkAndKeepsItsYears` |
| RPL-D17 | High | The regional dashboard could be kept with another country's old figures in it | Fixed | Tested: `TestCountriesKeptInTheirOwnDatabasesAreReadTogether` |
| RPL-D18 | Medium | On the test copy, notifications opened an address of the older application, which is not there | Fixed in the copy's settings; no code was wrong | Seen |
| RPL-D19 | Low | Tick boxes in three forms were too close together for a finger | Fixed | Seen, at phone width |
| RPL-D20 | High | A form opened from a line of a list did nothing on a computer, in every role's lists | Fixed | Tested: `FeedLink.test.tsx`. Seen |
| RPL-D21 | Medium | The Regional Vice President was offered the Regional Program Lead's coaching and follow-up buttons | Fixed | Tested: `TestAVisitIsScheduledShortlyAndCarried` |
| RPL-D22 | Medium | A country with its own copy was said to have no Country Director | Fixed | Tested: `TestCountriesKeptInTheirOwnDatabasesAreReadTogether` |

The faults found by the evaluation of 28 December 2026 are described in
`docs/migration/220-regional-program-lead.md`, "The redesign".

No critical or high defect is open.
