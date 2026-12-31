# 13. Roles

Each role was signed in and read. A page a role may not open refuses it, and the refusals were as expected.

| Role | Pages read | Figures seen |
|---|--:|--:|
| CCEO | 393 | 15,555 |
| Program Lead | 392 | 14,368 |
| CountryDirector | 393 | 14,878 |
| ImpactAssessment | 393 | 15,311 |
| Accountant | 254 | 2,946 |
| RegionalVicePresident | 186 | 3,694 |
| RegionalProgramLead | 192 | 4,033 |
| HumanResources | 100 | 2,084 |
| AssociateCountryDirector | 23 | 83 |
| BusinessTransformationOfficer | 26 | 130 |
| RegionalEducationTechnologyLead | 53 | 244 |
| OnlineTrainingCoordinator | 93 | 1,157 |
| ProjectCoordinator | 229 | 2,190 |
| PartnerAdmin | 179 | 962 |
| PartnerFieldOfficer | 175 | 943 |
| MfiPartnerAdmin | 15 | 50 |
| MfiLoanOfficer | 15 | 50 |
| Admin | 372 | 6,625 |

"Figures seen" counts a figure again on each page it is on.

**The same question gives the same answer.** For the country, CD, IA and RVP are compared one by one in `check.py` and agree. The Regional Program Lead's planned work (517) and the admin's (517) agree with theirs.

**A smaller reach gives a smaller answer, from the same rule.** One officer: 178 planned, 163 done, 158 approved, at 88 schools.

**Acting roles.** A person acting for another reads with the acting role's reach. The existing tests pass (`TestAnActingAppointmentKeepsToItsCountryAndItsMonth`, `TestAnAppointeeWorksInTheActingCapacityAndLeavesIt`). Acting Program Leads and Country Directors were not crawled.

**Limits.** At most 400 pages and two records of each kind were read for a role. Home, Messages and the School Directory were read by hand.
