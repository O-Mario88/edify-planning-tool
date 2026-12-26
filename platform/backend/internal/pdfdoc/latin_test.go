package pdfdoc

import "testing"

func TestAnAccentedNameIsPrintedWhole(t *testing.T) {
	for text, want := range map[string]string{
		"École Sainte-Thérèse": "\xc9cole Sainte-Th\xe9r\xe8se",
		"Gĩkũyũ":               "Gikuyu",
		"Plain":                "Plain",
		"a\tb":                 "a b",
		"学":                    "?",
	} {
		if got := Latin(text); got != want {
			t.Errorf("%q is written %q, want %q", text, got, want)
		}
	}
}
