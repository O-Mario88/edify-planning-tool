// Package parcels is what one country's copy of Edify may tell another's
// about work they share: a meeting or a cohort planned for several
// countries, and the counts that come back. The front door passes them on
// (internal/frontdoor) and refuses any other shape. None has a place for a
// teacher, a school or anybody invited, so none can be sent: a country's
// people stay in its own copy.
package parcels

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// The kinds of parcel one country's copy sends another's.
const (
	// OfMeeting and OfCohort are what a region's organizer planned
	// for several countries; each country's copy invites and registers its
	// own people by them.
	OfMeeting = "meeting"
	OfCohort  = "cohort"
	// OfMeetingCounts and OfCohortCounts are how many answered, came,
	// registered and finished there.
	OfMeetingCounts = "meeting_counts"
	OfCohortCounts  = "cohort_counts"
	// OfLearning is a country's teacher online learning of one year.
	OfLearning = "learning"
)

// Meeting is a meeting as another country's copy needs it. Countries, the
// catalogue and the course are named by codes, which every copy shares.
type Meeting struct {
	ID           string    `json:"id"`
	Revision     int       `json:"revision"`
	Status       string    `json:"status"`
	Kind         string    `json:"kind"`
	Mode         string    `json:"mode"`
	Title        string    `json:"title"`
	Item         string    `json:"item"`
	Starts       time.Time `json:"starts"`
	Minutes      int       `json:"minutes"`
	LastDay      string    `json:"lastDay,omitempty"`
	Zone         string    `json:"zone"`
	Purpose      string    `json:"purpose"`
	Description  string    `json:"description"`
	Expected     string    `json:"expected"`
	Course       string    `json:"course"`
	Cohort       string    `json:"cohort"`
	Intervention string    `json:"intervention"`
	Platform     string    `json:"platform"`
	Link         string    `json:"link"`
	AccessNotes  string    `json:"accessNotes"`
	Venue        string    `json:"venue"`
	TravelNotes  string    `json:"travelNotes"`
	Agenda       string    `json:"agenda"`
	Materials    string    `json:"materials"`
	Facilitator  string    `json:"facilitator"`
	Organizer    string    `json:"organizer"`
	Position     string    `json:"position,omitempty"`
	Contact      string    `json:"contact"`
	Countries    []string  `json:"countries"`
	// Audience is whom it is for: first the plan's, then groups added since.
	Audience  []Audience `json:"audience"`
	Reminders []int      `json:"reminders"`
	Series    string     `json:"series,omitempty"`
	Place     int        `json:"place"`
	Repeats   string     `json:"repeats"`
	Sent      *time.Time `json:"sent,omitempty"`
	Started   *time.Time `json:"started,omitempty"`
	HeldFrom  *time.Time `json:"heldFrom,omitempty"`
	HeldTo    *time.Time `json:"heldTo,omitempty"`
	Outcome   string     `json:"outcome"`
}

// Audience is whom a meeting is for, in words every country can follow: it
// names groups, never a place, an officer or a person of one country.
type Audience struct {
	Groups     []string `json:"groups,omitempty"`
	SchoolType string   `json:"schoolType,omitempty"`
	Courses    []string `json:"courses,omitempty"`
	Cohorts    []string `json:"cohorts,omitempty"`
	Subject    string   `json:"subject,omitempty"`
	Grade      string   `json:"grade,omitempty"`
	Post       string   `json:"post,omitempty"`
	Ready      string   `json:"ready,omitempty"`
	Missed     string   `json:"missed,omitempty"`
}

// MeetingCounts are who a country invited and who came, as numbers.
type MeetingCounts struct {
	Districts     int `json:"districts"`
	Schools       int `json:"schools"`
	Teachers      int `json:"teachers"`
	Leaders       int `json:"leaders"`
	Others        int `json:"others"`
	Invited       int `json:"invited"`
	Yes           int `json:"yes"`
	No            int `json:"no"`
	Help          int `json:"help"`
	Came          int `json:"came"`
	Absent        int `json:"absent"`
	TeachersCame  int `json:"teachers_came"`
	LeadersCame   int `json:"leaders_came"`
	OthersCame    int `json:"others_came"`
	SchoolsCame   int `json:"schools_came"`
	DistrictsCame int `json:"districts_came"`
}

// Cohort is a cohort and its course as another country's copy needs them.
type Cohort struct {
	ID            string   `json:"id"`
	Revision      int      `json:"revision"`
	Code          string   `json:"code"`
	Name          string   `json:"name"`
	Course        string   `json:"course"`
	CourseName    string   `json:"courseName"`
	Focus         string   `json:"focus"`
	Interventions []string `json:"interventions"`
	PassMark      int      `json:"passMark"`
	Opens         string   `json:"opens"`
	Closes        string   `json:"closes"`
	Starts        string   `json:"starts"`
	Ends          string   `json:"ends"`
	// Seats are the places kept for this country; 0 is no limit.
	Seats     int      `json:"seats"`
	PerSchool int      `json:"perSchool"`
	Waitlist  bool     `json:"waitlist"`
	Unlisted  bool     `json:"unlisted"`
	Status    string   `json:"status"`
	Countries []string `json:"countries"`
	// Dropped is a country taken off the cohort again.
	Dropped bool `json:"dropped"`
}

// Learning is how far a group of teachers are, as numbers.
type Learning struct {
	Registered int `json:"registered"`
	Approved   int `json:"approved"`
	Onboarded  int `json:"onboarded"`
	Started    int `json:"started"`
	Completed  int `json:"completed"`
	Certified  int `json:"certified"`
}

// CohortCounts are a cohort's registrations in one country. Link is the
// country's own public registration address.
type CohortCounts struct {
	Learning
	Waiting   int    `json:"waiting"`
	Schools   int    `json:"schools"`
	Prospects int    `json:"prospects"`
	Link      string `json:"link"`
}

// CountryLearning is a country's teacher online learning of one fiscal year:
// each teacher once, then the registrations of each course.
type CountryLearning struct {
	Learning
	Active    int                 `json:"active"`
	Unknown   int                 `json:"unknown"`
	Schools   int                 `json:"schools"`
	Prospects int                 `json:"prospects"`
	Learners  int                 `json:"learners"`
	Courses   map[string]Learning `json:"courses"`
}

// Parcel is one thing on its way.
type Parcel struct {
	Kind string          `json:"kind"`
	ID   string          `json:"id"`
	To   string          `json:"to,omitempty"`
	From string          `json:"from,omitempty"`
	Seq  int64           `json:"seq,omitempty"`
	Body json.RawMessage `json:"body"`
}

// Receipt is what became of a parcel: whether the other copy took its newest
// version, or what keeps it from doing so.
type Receipt struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	To      string `json:"to,omitempty"`
	From    string `json:"from,omitempty"`
	Seq     int64  `json:"seq,omitempty"`
	Taken   bool   `json:"taken"`
	Problem string `json:"problem,omitempty"`
}

var id = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

const limit = 256 << 10

// Named is whether the parcel's own name and size are fit to keep.
func (p Parcel) Named() bool { return id.MatchString(p.ID) && len(p.Body) <= limit }

// Open reads a parcel's body as its kind; a field no kind has is refused.
func (p Parcel) Open() (any, error) {
	var into any
	switch p.Kind {
	case OfMeeting:
		into = &Meeting{}
	case OfCohort:
		into = &Cohort{}
	case OfMeetingCounts:
		into = &MeetingCounts{}
	case OfCohortCounts:
		into = &CohortCounts{}
	case OfLearning:
		into = &CountryLearning{}
	default:
		return nil, errors.New("parcels: no such kind of parcel")
	}
	dec := json.NewDecoder(bytes.NewReader(p.Body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return nil, fmt.Errorf("parcels: a parcel could not be read: %w", err)
	}
	return into, nil
}
