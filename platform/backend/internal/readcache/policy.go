package readcache

import (
	"strings"
	"time"
)

// Policy is how long a kind of page may be kept. A page is always made again
// once something it was made from changed; these are the limits beside that.
type Policy struct {
	// Keep is how long a page is used without looking again. Zero: never
	// kept.
	Keep time.Duration
	// Unchanged is how much longer it is used when nothing it was made from
	// changed: it is shown at once and made anew behind the reader, for the
	// words that only the clock changes ("3 days late").
	Unchanged time.Duration
	// Behind is how old a page may be shown after somebody else changed
	// something in it, while it is made anew. Zero: made anew first. The
	// reader's own changes are never shown late.
	Behind time.Duration
}

// figures is for what Do keeps: used only while nothing changed.
var figures = Policy{Keep: 10 * time.Minute}

// hold is long enough for a page prepared before the working day to be ready
// when its reader comes.
const hold = 4 * time.Hour

func reads(keep, behind time.Duration) Policy {
	return Policy{Keep: keep, Unchanged: hold, Behind: behind}
}

// pages are the pages that may be kept, by the longest beginning of their
// address that is listed. A page that is not listed is made anew each time.
//
// Left out on purpose, and to be left out: money (requests, approvals,
// payments, budgets, accountability, pay, loans), accounts, rights and
// settings, leave and performance records, support and employee relations,
// messages, and the lists somebody decides from (verification and approval
// queues). Those are always read as they stand.
var pages = map[string]Policy{
	"/dashboard":                  reads(30*time.Second, 30*time.Second),
	"/country-planning-oversight": reads(30*time.Second, 30*time.Second),
	"/team-planning-oversight":    reads(30*time.Second, 30*time.Second),
	"/planning-monitor":           reads(30*time.Second, 30*time.Second),
	"/partner-oversight":          reads(30*time.Second, 30*time.Second),
	"/core-schools-oversight":     reads(3*time.Minute, 30*time.Second),
	"/cluster-oversight":          reads(time.Minute, 30*time.Second),
	"/country-map":                reads(30*time.Second, 30*time.Second),
	"/team-performance":           reads(time.Minute, 30*time.Second),
	"/region":                     reads(time.Minute, 30*time.Second),

	"/my-plan":      reads(30*time.Second, 15*time.Second),
	"/planning":     reads(30*time.Second, 15*time.Second),
	"/work-plan":    reads(30*time.Second, 15*time.Second),
	"/calendar":     reads(30*time.Second, 15*time.Second),
	"/todos":        reads(30*time.Second, 15*time.Second),
	"/visits":       reads(30*time.Second, 15*time.Second),
	"/trainings":    reads(30*time.Second, 15*time.Second),
	"/schools":      reads(3*time.Minute, 30*time.Second),
	"/clusters":     reads(5*time.Minute, 30*time.Second),
	"/core-schools": reads(3*time.Minute, 30*time.Second),
	"/projects":     reads(2*time.Minute, 30*time.Second),
	"/ia/dashboard": reads(time.Minute, 30*time.Second),
	"/ia/analytics": reads(time.Minute, 30*time.Second),
	"/my-targets":   reads(time.Minute, 15*time.Second),
	"/team-targets": reads(time.Minute, 15*time.Second),
	"/priorities":   reads(time.Minute, 15*time.Second),
	// Teacher online learning, but for the registrations, which somebody
	// decides from, and the files being checked.
	"/teacher-learning/dashboard":  reads(30*time.Second, 30*time.Second),
	"/teacher-learning/courses":    reads(5*time.Minute, 30*time.Second),
	"/teacher-learning/cohorts":    reads(time.Minute, 30*time.Second),
	"/teacher-learning/teachers":   reads(time.Minute, 15*time.Second),
	"/teacher-learning/schools":    reads(3*time.Minute, 30*time.Second),
	"/teacher-learning/monitoring": reads(time.Minute, 15*time.Second),
	"/teacher-learning/resources":  reads(5*time.Minute, 30*time.Second),
	"/teacher-learning/analytics":  reads(time.Minute, 30*time.Second),
	"/public-holidays":             reads(6*time.Hour, 0),
	"/help-center":                 reads(6*time.Hour, 0),
}

// never are addresses under a listed one that are not to be kept.
var never = []string{
	"/projects/capacity", "/planning/visit-requests", "/planning/recent-changes", "/calendar/events",
	"/dashboard/", "/priorities/approvals",
}

// The screens with a contract of their own.
var (
	homePolicy      = reads(30*time.Second, 15*time.Second)
	menuPolicy      = reads(time.Minute, 10*time.Second)
	directoryPolicy = reads(3*time.Minute, 30*time.Second)
	profilePolicy   = reads(5*time.Minute, 30*time.Second)
	planPolicy      = reads(30*time.Second, 15*time.Second)
)

// policyOf is the policy of a page's address.
func policyOf(path string) Policy {
	path = strings.TrimSuffix(path, "/")
	for _, left := range never {
		if strings.HasPrefix(path+"/", strings.TrimSuffix(left, "/")+"/") && (path != strings.TrimSuffix(left, "/") || !strings.HasSuffix(left, "/")) {
			return Policy{}
		}
	}
	for at := path; at != ""; {
		if p, ok := pages[at]; ok {
			return p
		}
		cut := strings.LastIndexByte(at, '/')
		if cut < 0 {
			break
		}
		at = at[:cut]
	}
	return Policy{}
}
