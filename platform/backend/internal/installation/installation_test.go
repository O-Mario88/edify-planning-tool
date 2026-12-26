package installation

import (
	"errors"
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

func TestACopyOpensOnlyItsOwnCountrysDatabase(t *testing.T) {
	rw := homecountry.Settings{Code: "RW", Name: "Rwanda", Currency: "RWF"}
	ke := homecountry.Settings{Code: "KE", Name: "Kenya", Currency: "KES"}
	ug := homecountry.Current()
	other := rw
	other.Currency = "USD"
	for _, tc := range []struct {
		name           string
		told, isSealed bool
		copyOf, sealed homecountry.Settings
		ok             bool
	}{
		{"Uganda's copy on the existing database", false, false, ug, homecountry.Settings{}, true},
		{"Rwanda's copy on Rwanda's", true, true, rw, rw, true},
		{"Uganda's copy on Rwanda's", false, true, ug, rw, false},
		{"Rwanda's copy on the existing database", true, false, rw, homecountry.Settings{}, false},
		{"Rwanda's copy on Kenya's", true, true, rw, ke, false},
		{"Rwanda's copy with other settings", true, true, other, rw, false},
	} {
		err := compare(tc.told, tc.copyOf, tc.sealed, tc.isSealed)
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrWrongDatabase)) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
