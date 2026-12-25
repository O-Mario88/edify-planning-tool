package schema

import "testing"

func TestTheShippedMigrationsPassTheLint(t *testing.T) {
	migrations, err := Spec.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for i, m := range migrations {
		if m.Version != i+1 || len(m.Checksum) != 64 {
			t.Fatalf("migration %q: version %d, checksum %q", m.Name, m.Version, m.Checksum)
		}
	}
	if len(migrations) == 0 {
		t.Fatal("no migrations")
	}
}
