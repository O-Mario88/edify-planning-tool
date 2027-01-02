# 7. Loan workflow

## Comparison

Current times are estimates from counted steps, except the app's own speed, which was measured. Future times are targets.

| Workflow | Current steps | Proposed steps | Current time | Est. future time | Improvement |
|---|---|---|---|---|---|
| Report a loan already paid out | Application, match, acknowledge, review, approve, disburse, assign, terms, refer, register, reserve, plan and baseline, by 3 roles; then an error | One drawer by the lender | Cannot finish | 2 min | Possible at last |
| New Edify-supported loan | About 15 steps by 4 roles *(code)*; stops at the same place | Application, decision, paid out | Cannot finish | Same day decisions; 3 min of typing | Fewer handoffs |
| Record a repayment | Web: none. Phone: 7 fields, receipt, second person | One drawer: 3 fields | Cannot finish | 30 s | |
| Report the loan's position | 17 fields | None; calculated | 4 to 6 min a loan | 0 | Removed |
| Confirm 30 loans in Salesforce | 30 × (open, type, confirm) | Confirm and next, or one file | About 10 min | 5 min, or 2 min by file | Half or less |
| Verify use | A To-Do that cannot be completed | Five questions inside a normal visit | Cannot finish | 2 min in the visit | No extra visit |
| Close a loan | Phone action | Suggested at zero balance; a person confirms | Not reached | 15 s | |

## Two ways in

**A. New loan Edify helps arrange.** Application, lender's decision, paid out. Assessment, recommendation and collateral stay available and become optional, because a lender already does them in its own system.

**B. Loan the lender has already issued.** Straight to Add loan, with the true dates. Today this is refused: "A disbursement cannot be dated before the application was submitted." Edify's checks still apply afterwards: the agreement is attached, use is verified, and Salesforce is confirmed.

## Add loan

![Add loan](wireframes/04-add-loan.png)

The lender types about 12 values. The system fills in the lender, place, category, CCEO, currency, loan ID, schedule and balances. The learner number confirmed here is kept as a dated snapshot, and never overwrites the school's official enrollment.

| Purpose | Extra question |
|---|---|
| Classrooms, dormitories, laboratories | How many |
| Land | Area and plot |
| Computers, tablets, televisions, projectors | How many of each |
| School van or bus | How many |
| Teacher development | Teachers supported |
| Rehabilitation, other | What, and how much |

## Record repayment

![Record repayment](wireframes/05-record-repayment.png)

The effect is shown before saving. Approved rules decide how a payment is split. The lender sees it, and does not type it.

## Salesforce

![Salesforce queue](wireframes/09-salesforce-queue.png)

Only paid-out loans enter the queue. Canceled and unpaid ones do not. The bulk file shows each match, duplicates and refusals before anything is saved.

## Who does what

| Stage | Owner | Automatic |
|---|---|---|
| Add loan | Lender | Schedule, currency, school facts, notice to the BTO |
| Repayment | Lender | Split, balance, next date, lateness |
| Correction or reversal | Lender's administrator, with a reason | Balance restored, history kept |
| Salesforce | BTO | Queue, format and duplicate checks |
| Use check | CCEO or PL, in a visit | Added to the next visit |
| Verification | Impact Assessment | Queue |
| Default, restructure, write-off, closure | A person decides | Suggested only |
