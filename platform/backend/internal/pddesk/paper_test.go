package pddesk

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/formpdf"
)

func TestTheFundFormIsOneReadablePage(t *testing.T) {
	name := signature{Name: "Zoé Nakato (Lead)", Day: "2026-12-26"}
	body, err := drawn(&paper{Name: "Zoé Nakato", Position: "CCEO", Manager: "Program Lead", Purpose: "A purpose far too long for the small box it is given on the paper form",
		Start: "2027-01-04", End: "2027-01-06", Duration: "3 days", Title: "Coaching", Impact: strings.Repeat("I will coach teachers better. ", 40),
		Cost: "$400.00", Asked: "$400.00", FY: "2027", Decision: "approved", Note: "Useful\nindeed", Entitlement: "900", Balance: "500", Lead: name, HR: name, Director: name, Paid: name})
	if err != nil {
		t.Fatal(err)
	}
	if _, pages, err := formpdf.Merge([]formpdf.Source{{Name: "form.pdf", Body: body}}, 5); err != nil || pages != 1 {
		t.Fatalf("the form reads as %d pages: %v", pages, err)
	}
	for _, words := range []string{"Zo\xe9 Nakato \\(Lead\\)", "STAFF DEVELOPMENT FUND REQUEST FORM", "(500)", "/Logo Do"} {
		if !bytes.Contains(body, []byte(words)) {
			t.Errorf("the form lacks %q", words)
		}
	}
	if at := os.Getenv("EDIFY_WRITE_FORM"); at != "" {
		if err := os.WriteFile(at, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
