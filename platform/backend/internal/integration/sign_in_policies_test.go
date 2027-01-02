//go:build integration

package integration

import (
	"context"
	"testing"
)

// Someone who joins after a policy was published owes it from their first
// sign-in: HR's register counts it before they open a policy, and signing in
// again asks nothing twice.
func TestSigningInRecordsThePoliciesOwed(t *testing.T) {
	ctx := context.Background()
	id := borrowAccount(t, "cceo2@edify.org")
	if _, err := admin.Exec(ctx, `DELETE FROM document_acknowledgement WHERE user_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	client := signInClient(t)
	for range 2 {
		if _, err := signIn(t, client, "cceo2@edify.org", seededPassword); err != nil {
			t.Fatal(err)
		}
		var owed, asked int
		if err := admin.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'pending'), (SELECT count(*) FROM document_asset
  WHERE status = 'effective' AND acknowledgement_required) FROM document_acknowledgement WHERE user_id = $1`, id).Scan(&owed, &asked); err != nil {
			t.Fatal(err)
		}
		if owed != asked || asked == 0 {
			t.Fatalf("%d of the %d policies in force are owed", owed, asked)
		}
	}
}
