# Readiness

**The role is built and works end to end on made-up data. It is not ready for
production until the owner approves the database changes and the phone app has
been tried on a phone.** 28 December 2026.

## Acceptance criteria

| Criterion | State |
|---|---|
| Reports to the RVP; works through Go sign-in | Met |
| All applicable pages and actions work | Met |
| Authorized regional access; country limits intact | Met |
| Own activities, multi-country meetings, country visits | Met |
| Regional budgeting and accountability | Met |
| Planning and execution oversight accurate | Met; main figures counted separately |
| Priorities and target distribution | Met |
| Quality, coaching, corrective actions | Met |
| Core schools, clusters, SSA | Met |
| Business Transformation, EdTech, Special Projects | Met |
| Teacher Online Learning | Not part of the role, the owner's decision |
| Notifications and messages | Met; sending a message was not part of the tests |
| Regional reporting; RVP follows the RPL's performance | Met |
| Python accurate and isolated | Met |
| Redis respects authorization and freshness | Met |
| No double counting over countries | Met |
| Exports hold School IDs | Met |
| Mobile verified | **Partly: browser at phone width and automated tests, no phone** |
| No dependency on Django | Met |
| No Uganda production data altered | Met: no production system was used |
| All scenarios have verified results | 59 of 60; RPL-36 does not apply |
| No critical or high defect open | Met |

## Before production

1. The owner's approval of the database changes listed in
   `docs/migration/220-regional-program-lead.md`.
2. A visit recorded on a real phone with the signal off, and country
   switching on it.
3. Each country's Country Director sets its planning rule.
4. HR and the RVP approve the performance weights, and the RVP the rubrics.
5. A trial with two country copies on separate servers.

## Known limits

- Oversight pages take 30 to 50 ms where the brief asks for 20 (09).
- Schools and staff of a country with its own database are opened in that
  country's copy, not on the regional pages.
- One NetSuite code clears one activity; this changes the rule for every role.
