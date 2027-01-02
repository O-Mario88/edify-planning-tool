# 11. Mobile usability

Tested in a browser at 390 × 844. The phone app was read in code only. No real phone and no weak connection was used.

| Check | Result |
|---|---|
| Page fits the width | Yes, on the four pages tested |
| Tables stay tables and scroll sideways | Yes. The lender's register is 2,225 pixels wide in a 350 pixel window |
| Key figures readable | **No.** "UGX 458…" and "UGX 718.…" are cut off |
| Key figures centered | No, they are left-aligned |
| Touch targets of 44 pixels | 64 of 90 controls on Loans and 56 of 58 on My Loans are smaller |
| Number keyboard for amounts | **No** on the web forms. Yes in the phone app *(code)* |
| Amounts with separators while typing | No on the web |
| Form length | The Loans page is about 6,400 pixels long, over seven screens |
| Main actions within reach | No Add or Record button on the lender's first screen |
| Drafts | None found |
| Sent twice | The server refuses the same bank reference and the same Salesforce number |
| False success | None seen; messages came after the server answered |

![Loan Partner on a phone](wireframes/12-mobile-partner.png)

A payment kept without a signal must read "Waiting to send" until Edify answers.
