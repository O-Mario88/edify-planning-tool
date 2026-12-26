// Package homecountry is the one country this running copy of Edify serves.
//
// Every country runs its own copy of the same build against its own
// database (docs/migration/203-separate-country-copies.md). What differs is
// data, never code: the copy is told its country in EDIFY_COUNTRY, a JSON
// object the country setup writes, and the gateway refuses to start when the
// database it opens is sealed to another country (internal/installation).
//
// Unset, the copy is the existing one: Uganda, exactly as it has always
// run. The values are read once, before any other package's variables, so a
// query or a label can be built from them.
package homecountry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // A country's clock must not depend on the host's files.
)

// Env names the setting.
const Env = "EDIFY_COUNTRY"

// Bounds is the box a school's location in the country must fall in.
type Bounds struct {
	MinLat float64 `json:"minLat"`
	MaxLat float64 `json:"maxLat"`
	MinLng float64 `json:"minLng"`
	MaxLng float64 `json:"maxLng"`
}

// Settings is a country as its own copy needs to know it.
type Settings struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Currency string `json:"currency"`
	TimeZone string `json:"timeZone"`
	// DialCode is the telephone country code, digits only.
	DialCode string `json:"dialCode"`
	Bounds   Bounds `json:"bounds"`
	// HeadOfficeDistricts are the districts near enough to the head office
	// that its staff's visits there cost the shorter journey.
	HeadOfficeDistricts []string `json:"headOfficeDistricts,omitempty"`
}

// uganda is the existing copy.
var uganda = Settings{Code: "UG", Name: "Uganda", Currency: "UGX", TimeZone: "Africa/Kampala",
	DialCode: "256", Bounds: Bounds{MinLat: -1.6, MaxLat: 4.4, MinLng: 29.4, MaxLng: 35.2},
	HeadOfficeDistricts: []string{"Kampala", "Wakiso", "Mukono"}}

var (
	home, location, loadErr = load(os.Getenv(Env))

	// Code is the country's two-letter code, Name its name as the tables
	// that keep a country as text hold it, Currency the ISO currency its
	// amounts are in and ZoneName its IANA time zone.
	Code, Name, Currency, ZoneName = home.Code, home.Name, home.Currency, home.TimeZone

	// DialCode is the country's telephone code with its plus sign.
	DialCode = "+" + home.DialCode

	// SQLName is Name as the inside of a SQL string literal.
	SQLName = strings.ReplaceAll(home.Name, "'", "''")
)

// Set says whether the copy was told its country: a copy of its own, which
// must open a database sealed to that country.
func Set() bool { return strings.TrimSpace(os.Getenv(Env)) != "" }

// Err is why EDIFY_COUNTRY cannot be used, or nil. A process that serves
// anything checks it first: the values fall back to nothing usable.
func Err() error { return loadErr }

// Current is the country's settings.
func Current() Settings { return home }

// Zone is the country's clock.
func Zone() *time.Location { return location }

var (
	codeShape     = regexp.MustCompile(`^[A-Z]{2}$`)
	dialShape     = regexp.MustCompile(`^[1-9][0-9]{0,3}$`)
	currencyShape = regexp.MustCompile(`^[A-Z]{3}$`)
	// A name is put into labels, formats and SQL: letters, spaces, hyphens,
	// apostrophes, points and brackets only.
	nameShape = regexp.MustCompile(`^[\p{L}][\p{L} .'()-]{1,79}$`)
)

// Validate says what is wrong with s, in words, or nil.
func (s Settings) Validate() error {
	switch {
	case !codeShape.MatchString(s.Code):
		return errors.New("the country code must be two capital letters, such as RW")
	case !nameShape.MatchString(s.Name):
		return errors.New("the country name must be 2 to 80 letters")
	case !currencyShape.MatchString(s.Currency):
		return errors.New("the currency must be a three-letter code, such as RWF")
	case !dialShape.MatchString(s.DialCode):
		return errors.New("the telephone code must be 1 to 4 digits, such as 250")
	case s.TimeZone == "" || s.TimeZone == "Local" || strings.ContainsAny(s.TimeZone, "'%\\"):
		return errors.New("the time zone must be a name such as Africa/Kigali")
	case s.Bounds.MinLat >= s.Bounds.MaxLat || s.Bounds.MinLng >= s.Bounds.MaxLng ||
		s.Bounds.MinLat < -90 || s.Bounds.MaxLat > 90 || s.Bounds.MinLng < -180 || s.Bounds.MaxLng > 180:
		return errors.New("the country's borders must be a south, north, west and east limit in degrees")
	}
	if _, err := time.LoadLocation(s.TimeZone); err != nil {
		return errors.New("the time zone must be a name such as Africa/Kigali")
	}
	return nil
}

// HasBuiltInHolidays says whether the national holiday calendar written into
// the page rules is this country's: it is Uganda's. Any other country's
// holidays are the ones recorded under Public Holidays.
func HasBuiltInHolidays() bool { return IsUganda() }

// IsUganda says whether this is the existing copy, whose standard amounts
// and examples are written into the pages.
func IsUganda() bool { return Code == uganda.Code }

// ClockName is what times on the country's clock are called: Kampala time,
// Kigali time.
func ClockName() string {
	return strings.ReplaceAll(ZoneName[strings.LastIndex(ZoneName, "/")+1:], "_", " ")
}

// Example is a hint in a form: Uganda's own, or one that fits anywhere.
func Example(uganda, anywhere string) string {
	if IsUganda() {
		return uganda
	}
	return anywhere
}

var (
	countryWord  = regexp.MustCompile(`\bUganda\b`)
	currencyWord = regexp.MustCompile(`\bUGX\b`)
	zoneWord     = regexp.MustCompile(`Africa/(Kampala|Nairobi)`)
)

// Localize puts this country in a page's embedded rules or template, which
// are written for Uganda. Uganda's own come back untouched.
func Localize(text []byte) []byte { return localize(text, home) }

func localize(text []byte, s Settings) []byte {
	if s.Code == uganda.Code {
		return text
	}
	text = countryWord.ReplaceAllLiteral(text, []byte(s.Name))
	text = currencyWord.ReplaceAllLiteral(text, []byte(s.Currency))
	return zoneWord.ReplaceAllLiteral(text, []byte(s.TimeZone))
}

func load(raw string) (Settings, *time.Location, error) {
	if strings.TrimSpace(raw) == "" {
		// The existing code writes this clock as EAT, whatever the host
		// calls it.
		return uganda, time.FixedZone("EAT", 3*60*60), nil
	}
	var s Settings
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Settings{TimeZone: "UTC"}, time.UTC, fmt.Errorf("%s is not a country's settings", Env)
	}
	if err := s.Validate(); err != nil {
		return Settings{TimeZone: "UTC"}, time.UTC, fmt.Errorf("%s: %w", Env, err)
	}
	loc, err := time.LoadLocation(s.TimeZone)
	return s, loc, err
}
