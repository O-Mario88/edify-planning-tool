package debriefs

import (
	"strings"
	"testing"
	"time"
)

// Work given a day and no hour is stored at midnight: the row says no time
// rather than 12:00 AM.
func TestADayWithoutAnHourSaysNoTime(t *testing.T) {
	midnight := time.Date(2026, 12, 26, 0, 0, 0, 0, zone)
	if got := (dailyWork{scheduled: &midnight, status: "planned"}).words("", midnight); strings.Contains(got, ":00") {
		t.Errorf("a day alone reads %q", got)
	}
	nine := midnight.Add(9 * time.Hour)
	if got := (dailyWork{scheduled: &nine, status: "planned"}).words("", midnight); !strings.Contains(got, "9:00 AM") {
		t.Errorf("nine o'clock reads %q", got)
	}
}
