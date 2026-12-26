package partnerpayments

import "testing"

// Impact Assessment reads the payments and may not open the invoice itself,
// so it is not offered it.
func TestOnlyFinanceIsOfferedTheInvoice(t *testing.T) {
	for finance, want := range map[bool]int{true: 2, false: 0} {
		block := invoiceTable([]invoice{{id: "i1", partner: "A", document: true}}, roleRules{}, finance, "UGX")
		cells := block.GetTable().GetRows()[0].GetCells()
		if got := len(cells[len(cells)-1].GetActions()); got != want {
			t.Errorf("finance %v is offered %d actions, not %d", finance, got, want)
		}
	}
}
