package rowtext

import (
	"testing"
	"unsafe"
)

func TestAWordIsHeldOnce(t *testing.T) {
	var a, b string
	targets := New().Into(&a, &b)
	raw := []byte("Kampala")
	scan := func(i int, value []byte) {
		if err := targets[i].(interface{ ScanBytes([]byte) error }).ScanBytes(value); err != nil {
			t.Fatal(err)
		}
	}
	scan(0, raw)
	scan(1, raw)
	copy(raw, "Another") // the driver uses its buffer again
	if a != "Kampala" || b != "Kampala" {
		t.Errorf("read %q and %q", a, b)
	}
	if unsafe.StringData(a) != unsafe.StringData(b) {
		t.Error("the same word is held twice")
	}
	if scan(0, nil); a != "" {
		t.Errorf("a null is read as %q", a)
	}
}
