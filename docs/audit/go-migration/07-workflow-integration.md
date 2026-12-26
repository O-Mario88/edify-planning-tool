# 7. Workflows that cross roles

Each row is a chain of hand-overs, tested from the first person to the last on the server with no old backend.

| Chain | People | Test |
|---|---|---|
| Country priority to an officer's result | CD, PL, CCEO | `TestACountryPriorityBecomesAnOfficersResult` |
| New school, assessment, visit, budget, money, accounts | CCEO, IA, PL, Accountant | `TestANewSchoolGoesFromTheRegisterToClearedAccounts` |
| Work given to a partner until it is paid | CCEO, PL, Partner, IA, Accountant | `TestAPartnersWorkGoesFromAssignmentToPayment` |
| Cluster meeting and training | CCEO, Cluster Leader | `TestAClusterMeetsTrainsAndCountsWhoCame` |
| Loan application to repayments | School, BT Officer, Lender | `TestALendersLoanGoesFromItsRecordToItsRepayments`, `TestTheLoanPortalFromApplicationToLender` |
| Leave and the plan it touches | CCEO, PL, HR | `TestLeaveGoesFromTheRequestToThePlan` |
| Performance review | Staff, PL, HR | `TestAPerformanceReviewGoesFromTheDraftToTheArchive` |
| Director's follow-up | CD, PL, CCEO | `TestADirectorsFollowUpReachesTheOfficerAndCloses` |
| Message to phone to read | Anyone | `TestAMessageReachesThePhoneAndIsReadInItsConversation` |

**What each step leaves behind.** The next person gets a To-Do and a notice, the record's state changes in one transaction with its audit line, and a refusal goes back to the sender with its reason. To-Do lists were compared with the old app's for the same people and matched.

**Planning rules as the owner set them.** Public holidays block planning completely. Leave, Sundays and blackout days only warn, and work planned on them is marked red. Work that really happened on a holiday can still be recorded. A visit limit of 560 for a CCEO and 280 for a Program Lead is enforced.

**Still open (P3).** A project's own work that is not a course cannot be completed in a bulk file.
