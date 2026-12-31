package cpdlearning

import "testing"

func TestOnlyAFinishedCourseHasItsCertificate(t *testing.T) {
	for status, want := range map[string]string{
		"certificate_uploaded": "Uploaded", "awaiting_hr_signoff": "Uploaded", "completed_closed": "Uploaded",
		"ended": "Pending", "in_progress": "Pending", "submitted_to_hr": "Pending", "returned_by_hr": "Pending", "deferred": "Pending",
		"rejected": "—", "cancelled": "—", "draft": "—", "withdrawn": "—",
	} {
		if got := certificateWord(status); got != want {
			t.Errorf("%s: %s, not %s", status, got, want)
		}
	}
}
