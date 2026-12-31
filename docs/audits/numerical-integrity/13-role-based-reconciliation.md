# 13. Roles

Each role was signed in and read. A page a role may not open refuses it, and the refusals were as expected.

| Role | Pages read | Figures seen |
|---|--:|--:|
| CCEO | 390 | 17,521 |
| Program Lead | 389 | 14,965 |
| CountryDirector | 394 | 17,459 |
| ImpactAssessment | 394 | 18,190 |
| Accountant | 368 | 9,793 |
| RegionalVicePresident | 395 | 5,843 |
| RegionalProgramLead | 307 | 4,546 |
| HumanResources | 106 | 2,208 |
| AssociateCountryDirector | 94 | 680 |
| BusinessTransformationOfficer | 98 | 1,072 |
| RegionalEducationTechnologyLead | 102 | 673 |
| OnlineTrainingCoordinator | 163 | 1,704 |
| ProjectCoordinator | 394 | 7,812 |
| PartnerAdmin | 180 | 1,009 |
| PartnerFieldOfficer | 176 | 990 |
| MfiPartnerAdmin | 48 | 505 |
| MfiLoanOfficer | 15 | 50 |
| Admin | 371 | 7,087 |

"Figures seen" counts a figure again on each page it is on.

**The same question gives the same answer.** For the country, CD, IA and RVP are compared one by one in `check.py` and agree. The Regional Program Lead's planned work (517) and the admin's (517) agree with theirs.

**A smaller reach gives a smaller answer, from the same rule.** One officer: 178 planned, 163 done, 158 approved, at 88 schools.

**Acting roles.** A person acting for another reads with the acting role's reach. The existing tests pass (`TestAnActingAppointmentKeepsToItsCountryAndItsMonth`, `TestAnAppointeeWorksInTheActingCapacityAndLeavesIt`). Acting Program Leads and Country Directors were not crawled.

**Limits.** At most 400 pages and two records of each kind were read for a role. Home, Messages and the School Directory were read by hand.
