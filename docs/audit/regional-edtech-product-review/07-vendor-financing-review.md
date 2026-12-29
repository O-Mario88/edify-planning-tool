# 7. Vendors, financing and equipment

## The journey of one investment

Loan or own money, purchase, delivery, confirmation, working, in use, result.

| Step | Where it is today | Who enters it |
|---|---|---|
| Loan paid out | Loans tab, lending pages | Lending partner |
| What the loan bought | Loan report | Lending partner |
| Own purchase | Purchases tab | RETL or coordinator |
| Delivered | Equipment | Project Coordinator |
| Confirmed | Confirmed column | Impact Assessment |
| Working, hours used | Equipment check on the school | Project Coordinator |
| Count at a visit | Devices partners found | Training partner |

One school's history is complete on its EdTech page. A list across schools is not: it takes three tabs.

## Faults

1. **Money.** 30 EdTech loans of UGX 20,000,000 each are listed. Nothing adds them up. "Technology paid for" counts purchase records only and shows none. Reporting it to the RVP as technology investment would be wrong by UGX 600,000,000 in this test.
2. **Year.** The regional page shows "EdTech Loans 0" beside "Loans with devices confirmed 22". The loans were paid in August 2026, so they belong to last year. The two columns use different periods and do not say so.
3. **Use.** A confirmed check that found 0 hours of use appears in the school's records but the "In use" columns say "Not reported".
4. **Same item, two records.** A purchase can be linked to a loan, but nothing stops a second record. The test found no double count of devices, because each unit was entered once.
5. **No vendor on a loan.** "Schools buying from them: 0" for every vendor while 440 desktops were bought with loans.

## Equipment states the brief asks for

| State | Today |
|---|---|
| Ordered | Yes, on purchases |
| Acquired | Yes, "Reported" |
| Verified | Yes, "Confirmed" |
| Functional | Yes, "Working" |
| In use | Partly. Hours at the school, not a number of devices |
| Unused | No. Can be worked out from the check |
| Under repair | Partly, as an open fault |
| Retired | Not found |

**The 30-computer example.** The tool can show 30 bought, 28 confirmed and 25 working. It cannot show 15 used and 10 working but unused, because the check asks for hours a week, not devices in use. Do not add a field for this. "Working, used less than two hours a week" leads to the same action.

## One acquisition table

School, Paid by, Equipment, Acquired, Confirmed, Working, In use, Next step. Filters: country, kind, "Not used", "Waiting for confirmation". The money total stands above it, loans and own purchases apart. See `wireframes/06-acquisition.png`. It replaces Purchases, Loans and Equipment as lists. The BTO keeps the loan pages and the RETL reads them.

Your list of kinds stands: printers and projectors count as devices; routers, licenses, solar power and laboratories are listed apart.

## Vendors

| Needed | Today |
|---|---|
| Contact, countries, solutions, price, warranty | Yes, one page |
| Agreements, repair days, warning before the end | Yes |
| Interest in the vendor declared | Yes, and it is required. Keep |
| Rating | Only after rated deliveries. "Not rated yet, 0 of 5" |
| Schools supplied | Empty for loan purchases |
| Open faults, late repairs | Not on the vendor page |
| Meetings, commitments | No |
| Comparison of solutions | No. Costs over three years exist per purchase only |

**Proposal.** The vendor page opens with what is open: faults past the agreed repair days, late deliveries, agreement end. Then schools supplied, then solutions. The table shows Vendor, Countries, What they supply, Schools, Agreement, Open issues. No customer management system: meetings come from the Schedule form.

**Faults.** Six open faults produce six "Press the vendor" items, each telling the RETL to call or write to the vendor. One message for each vendor with all its faults listed, checked by the RETL before it is sent, is enough.
