package partnerassigned

import (
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pricing"
)

// The Schedule drawer's payment note says what schedule_assignment_drawer.html
// says: the amount and its lines, or that the catalogue has no rate yet.
func TestPaymentNote(t *testing.T) {
	cases := []struct {
		name       string
		preview    *pricing.PartnerPreview
		text, tone string
	}{
		{"priced", &pricing.PartnerPreview{Amount: 40000, Labels: []string{"Client Partner Visit"}},
			"Payment for this work: UGX 40,000 · Client Partner Visit. It is priced from the Cost Catalogue when you schedule.", ""},
		{"priced without lines", &pricing.PartnerPreview{Amount: 1250000, Labels: []string{}},
			"Payment for this work: UGX 1,250,000. It is priced from the Cost Catalogue when you schedule.", ""},
		{"several lines", &pricing.PartnerPreview{Amount: 60000, Labels: []string{"Visit", "Transport"}},
			"Payment for this work: UGX 60,000 · Visit, Transport. It is priced from the Cost Catalogue when you schedule.", ""},
		{"a rate missing", &pricing.PartnerPreview{Amount: 40000, Missing: true}, noRateNote, "warning"},
		{"nothing to pay", &pricing.PartnerPreview{}, noRateNote, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			note := paymentNote(c.preview).GetNote()
			if note.GetText() != c.text || note.GetTone() != c.tone {
				t.Fatalf("note = %q (%q), want %q (%q)", note.GetText(), note.GetTone(), c.text, c.tone)
			}
		})
	}
	if paymentNote(nil) != nil {
		t.Fatal("no preview should draw no note")
	}
}
