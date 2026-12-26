package activities

import (
	"context"
	"testing"
)

// Work already handed in is told so; work not begun is told what comes first.
func TestAFinishedWorksSecondPressSaysItWasSaved(t *testing.T) {
	for status, want := range map[string]string{"completed": sentAlready, "ia_verified": sentAlready, handedInStatus: sentAlready, "cancelled": startFirst} {
		err := startInTx(context.Background(), nil, &workPlan{}, &work{status: status}, false)
		if err == nil || err.Error() != want {
			t.Errorf("%s work answers %v, want %q", status, err, want)
		}
	}
}
