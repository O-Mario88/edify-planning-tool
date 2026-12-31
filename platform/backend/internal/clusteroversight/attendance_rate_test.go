package clusteroversight

import (
	"fmt"
	"testing"
)

// 100 schools invited, 80 of them came and 10 others came too: 80 invitations
// kept is 80%, not 90%, while 90 schools attended.
func TestSchoolsNobodyInvitedDoNotRaiseTheAttendanceRate(t *testing.T) {
	s := session{invited: map[string]bool{}, attended: map[string]bool{}}
	for n := range 100 {
		s.invited[fmt.Sprint("school ", n)] = true
	}
	for n := range 80 {
		s.attended[fmt.Sprint("school ", n)] = true
	}
	for n := range 10 {
		s.attended[fmt.Sprint("guest ", n)] = true
	}
	if r := s.rate(); r == nil || *r != 80 || s.kept() != 80 || len(s.invited)-s.kept() != 20 || len(s.attended) != 90 {
		t.Errorf("rate %v, kept %d, attended %d", r, s.kept(), len(s.attended))
	}
	if r := (session{attended: s.attended}).rate(); r != nil {
		t.Errorf("a session that invited nobody has a rate of %d%%", *r)
	}
}
