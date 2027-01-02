// Package countrybuild makes a new country's own database (owner,
// 2026-12-26: one database per country; "the platform super admin can
// onboard a country from the app without having to go through fresh coding").
//
// Everything about the country is data in a Spec, filled in on the app's
// "Add a country" page. The database is cloned from a blank one that already
// has the platform's tables, cleaned of what the platform's own migrations
// write for Uganda, given the country's places, settings and first
// administrator, and sealed to the country (internal/installation). A last
// check reads the whole database and refuses to finish while anything in it
// still names Uganda.
package countrybuild

import (
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// Place is one line of the country's list of places, from its largest area
// down: the platform keeps four levels, and the last two may be blank.
type Place struct {
	Region    string `json:"region"`
	District  string `json:"district"`
	SubCounty string `json:"subCounty,omitempty"`
	Parish    string `json:"parish,omitempty"`
}

// Levels are what the country calls its four levels.
type Levels struct {
	Region    string `json:"region"`
	District  string `json:"district"`
	SubCounty string `json:"subCounty"`
	Parish    string `json:"parish"`
}

// Person is the country's first administrator.
type Person struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Spec is everything needed to make a country's database.
type Spec struct {
	Settings   homecountry.Settings `json:"settings"`
	MinorUnits int                  `json:"minorUnits"`
	Language   string               `json:"language"`
	Languages  []string             `json:"languages"`
	Levels     Levels               `json:"levels"`
	Places     []Place              `json:"places"`
	FirstAdmin Person               `json:"firstAdmin"`
}

// MaxPlaces is the longest list of places a country may have.
const MaxPlaces = 100_000

var (
	languageShape = regexp.MustCompile(`^[a-z]{2,3}$`)
	control       = regexp.MustCompile(`[\x00-\x1f\x7f]`)
)

// ErrSpec is a spec somebody can correct: its message is for them.
type ErrSpec string

func (e ErrSpec) Error() string { return string(e) }

// Clean is the spec tidied and checked, or what to correct.
func (s Spec) Clean() (Spec, error) {
	s.Settings.Code = strings.ToUpper(strings.TrimSpace(s.Settings.Code))
	s.Settings.Currency = strings.ToUpper(strings.TrimSpace(s.Settings.Currency))
	s.Settings.Name = strings.Join(strings.Fields(s.Settings.Name), " ")
	s.Settings.DialCode = strings.TrimPrefix(strings.TrimSpace(s.Settings.DialCode), "+")
	s.Settings.TimeZone = strings.TrimSpace(s.Settings.TimeZone)
	if err := s.Settings.Validate(); err != nil {
		return s, ErrSpec(sentence(err))
	}
	if s.Settings.Code == "UG" || strings.EqualFold(s.Settings.Name, "Uganda") {
		return s, ErrSpec("Uganda already has its own database, and it stays where it is.")
	}
	if s.MinorUnits < 0 || s.MinorUnits > 3 {
		return s, ErrSpec("The currency's smallest unit must be 0 to 3 digits.")
	}
	if len(s.Languages) == 0 {
		s.Languages = []string{"en"}
	}
	if s.Language == "" {
		s.Language = s.Languages[0]
	}
	for _, l := range append([]string{s.Language}, s.Languages...) {
		if !languageShape.MatchString(l) {
			return s, ErrSpec("Languages are two or three small letters, such as en or fr.")
		}
	}
	if !slices.Contains(s.Languages, s.Language) {
		return s, ErrSpec("The main language must be one of the country's languages.")
	}
	for _, l := range []struct {
		at       *string
		fallback string
	}{{&s.Levels.Region, "Region"}, {&s.Levels.District, "District"}, {&s.Levels.SubCounty, "Sub-county"}, {&s.Levels.Parish, "Parish"}} {
		if *l.at = strings.Join(strings.Fields(*l.at), " "); *l.at == "" {
			*l.at = l.fallback
		}
		if len(*l.at) > 80 || control.MatchString(*l.at) {
			return s, ErrSpec("Each level's name must be at most 80 letters.")
		}
	}
	places, err := CleanPlaces(s.Places, s.Levels)
	if err != nil {
		return s, err
	}
	s.Places = places
	for _, name := range s.Settings.HeadOfficeDistricts {
		if !slices.ContainsFunc(places, func(p Place) bool { return p.District == name }) {
			return s, ErrSpec(fmt.Sprintf("%q is not one of the places listed, so it cannot be a head office %s.", name, strings.ToLower(s.Levels.District)))
		}
	}
	s.FirstAdmin.Name = strings.Join(strings.Fields(s.FirstAdmin.Name), " ")
	s.FirstAdmin.Email = strings.ToLower(strings.TrimSpace(s.FirstAdmin.Email))
	if s.FirstAdmin.Name == "" {
		return s, ErrSpec("Enter the first administrator's name.")
	}
	if at, err := mail.ParseAddress(s.FirstAdmin.Email); err != nil || at.Address != s.FirstAdmin.Email {
		return s, ErrSpec("Enter the first administrator's email address.")
	}
	return s, nil
}

// CleanPlaces tidies the list, drops repeated lines and says, by line, what
// stops it being used: a missing name, or a district written under two
// regions (the platform finds a district by its name alone).
func CleanPlaces(in []Place, levels Levels) ([]Place, error) {
	if len(in) == 0 {
		return nil, ErrSpec("Upload the country's list of places.")
	}
	if len(in) > MaxPlaces {
		return nil, ErrSpec(fmt.Sprintf("The list has more than %d places.", MaxPlaces))
	}
	seen, regionOf := map[string]bool{}, map[string]string{}
	spelt := map[string]string{}
	out := make([]Place, 0, len(in))
	for i, p := range in {
		// The first spelling of a name in its parent is the one kept.
		path := ""
		for _, at := range []*string{&p.Region, &p.District, &p.SubCounty, &p.Parish} {
			*at = strings.Join(strings.Fields(*at), " ")
			if len(*at) > 200 || control.MatchString(*at) {
				return nil, ErrSpec(fmt.Sprintf("Place %d has a name that is too long.", i+1))
			}
			path += "\x00" + strings.ToLower(*at)
			if first, ok := spelt[path]; ok {
				*at = first
			} else {
				spelt[path] = *at
			}
		}
		if p.Region == "" || p.District == "" {
			return nil, ErrSpec(fmt.Sprintf("Place %d needs both a %s and a %s.", i+1, strings.ToLower(levels.Region), strings.ToLower(levels.District)))
		}
		if p.SubCounty == "" && p.Parish != "" {
			return nil, ErrSpec(fmt.Sprintf("Place %d has a %s but no %s.", i+1, strings.ToLower(levels.Parish), strings.ToLower(levels.SubCounty)))
		}
		district := strings.ToLower(p.District)
		if other, ok := regionOf[district]; ok && other != p.Region {
			return nil, ErrSpec(fmt.Sprintf("%s is under both %s and %s. Give each a different name.", p.District, other, p.Region))
		}
		regionOf[district] = p.Region
		if !seen[path] {
			seen[path] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// PlacesFromRows reads the places from an uploaded list: a header line, then
// the four levels, largest first. The country's own words for them are the
// headings, or the platform's.
func PlacesFromRows(rows [][]string, levels Levels) ([]Place, error) {
	if len(rows) < 2 {
		return nil, ErrSpec("The file needs a heading line and at least one place.")
	}
	plain := func(s string) string {
		return strings.NewReplacer(" ", "", "-", "", "_", "").Replace(strings.ToLower(strings.TrimSpace(s)))
	}
	names := [4][]string{{"region", levels.Region}, {"district", levels.District}, {"subcounty", levels.SubCounty}, {"parish", levels.Parish}}
	at := [4]int{-1, -1, -1, -1}
	for col, head := range rows[0] {
		for level, options := range names {
			for _, o := range options {
				if at[level] < 0 && o != "" && plain(head) == plain(o) {
					at[level] = col
				}
			}
		}
	}
	if at[0] < 0 || at[1] < 0 {
		return nil, ErrSpec(fmt.Sprintf("The first line must name the columns: %s and %s are needed, %s and %s are optional.",
			or(levels.Region, "Region"), or(levels.District, "District"), or(levels.SubCounty, "Sub-county"), or(levels.Parish, "Parish")))
	}
	var out []Place
	for _, row := range rows[1:] {
		cell := func(level int) string {
			if at[level] < 0 || at[level] >= len(row) {
				return ""
			}
			return strings.TrimSpace(row[at[level]])
		}
		p := Place{cell(0), cell(1), cell(2), cell(3)}
		if p != (Place{}) {
			out = append(out, p)
		}
	}
	return out, nil
}

func or(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func sentence(err error) string {
	s := err.Error()
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

var errNotBlank = errors.New("countrybuild: the blank database is not blank")
