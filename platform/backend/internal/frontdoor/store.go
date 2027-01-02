// Package frontdoor is Edify's one address for every country (owner,
// 2026-12-26: "same code, one address, one phone app", each country running
// its own copy). It finds the country a person belongs to, passes their
// request to that country's copy and to no other, and keeps the list of
// countries that a platform administrator adds to from the app.
//
// It never opens a country's database and never reads a country's records.
package frontdoor

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countrybuild"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

//go:embed schema.sql
var schemaSQL string

// States of a country.
const (
	Requested = "requested"
	Building  = "building"
	Ready     = "ready"
	Live      = "live"
	Paused    = "paused"
	Failed    = "failed"
)

// Store is the door's database.
type Store struct {
	db     *pgxpool.Pool
	pepper []byte
}

// NewStore makes the door's tables when they are missing. pepper keys the
// hashes email addresses are kept as.
func NewStore(ctx context.Context, db *pgxpool.Pool, pepper string) (*Store, error) {
	if len(pepper) < 32 {
		return nil, errors.New("frontdoor: the key for email addresses must be at least 32 characters")
	}
	if _, err := db.Exec(ctx, schemaSQL); err != nil {
		return nil, fmt.Errorf("frontdoor: making the door's tables: %w", err)
	}
	return &Store{db: db, pepper: []byte(pepper)}, nil
}

// EmailDigest is what a country's copy sends for a person: the address
// itself never leaves the country.
func EmailDigest(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	return hex.EncodeToString(sum[:])
}

// key is how the door keeps a digest: useless without the door's own key.
func (s *Store) key(digest string) []byte {
	mac := hmac.New(sha256.New, s.pepper)
	mac.Write([]byte(digest))
	return mac.Sum(nil)
}

// KeyHash is how the door keeps the key a copy or a place signs in with.
func KeyHash(key string) []byte {
	sum := sha256.Sum256([]byte(key))
	return sum[:]
}

// Country is one country as the door knows it.
type Country struct {
	Code       string               `json:"code"`
	Name       string               `json:"name"`
	State      string               `json:"state"`
	Place      string               `json:"place"`
	Settings   homecountry.Settings `json:"settings"`
	Step       string               `json:"step"`
	Problem    string               `json:"problem"`
	Invitation string               `json:"invitation"`
	GatewayURL string               `json:"-"`
	WebURL     string               `json:"-"`
	// Existing is the copy that was running before the door: it is
	// registered, not made, and runs in no place of the door's.
	Existing    bool       `json:"existing"`
	RequestedAt time.Time  `json:"requestedAt"`
	LiveAt      *time.Time `json:"liveAt,omitempty"`
	HeardAt     *time.Time `json:"heardAt,omitempty"`
}

const countrySQL = `SELECT code, name, state, COALESCE(place, ''), settings, step, problem, invitation, gateway_url, web_url, place IS NULL,
  requested_at, live_at, heard_at FROM door.country`

func scanCountry(row pgx.CollectableRow) (Country, error) {
	var c Country
	var settings []byte
	if err := row.Scan(&c.Code, &c.Name, &c.State, &c.Place, &settings, &c.Step, &c.Problem, &c.Invitation, &c.GatewayURL, &c.WebURL, &c.Existing,
		&c.RequestedAt, &c.LiveAt, &c.HeardAt); err != nil {
		return c, err
	}
	return c, json.Unmarshal(settings, &c.Settings)
}

// Countries is every country, by name.
func (s *Store) Countries(ctx context.Context) ([]Country, error) {
	rows, err := s.db.Query(ctx, countrySQL+` ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("frontdoor: listing the countries: %w", err)
	}
	return pgx.CollectRows(rows, scanCountry)
}

// Homes are the countries an address may be taken to: live ones, and ones
// still closed to staff where it is an administrator's.
func (s *Store) Homes(ctx context.Context, email string) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT p.code FROM door.person p JOIN door.country c ON c.code = p.code
WHERE p.email_key = $1 AND (c.state = 'live' OR (c.state = 'ready' AND p.administrator)) ORDER BY c.state, p.code`, s.key(EmailDigest(email)))
	if err != nil {
		return nil, fmt.Errorf("frontdoor: finding the person's country: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// IsPlatformAdmin says whether the address may add countries.
func (s *Store) IsPlatformAdmin(ctx context.Context, email string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM door.platform_admin WHERE email_key = $1)`, s.key(EmailDigest(email))).Scan(&ok)
	return ok, err
}

// SetPlatformAdmin adds or removes a platform administrator. Only whoever
// runs the door's own server can (cmd/frontdoor), never the app.
func (s *Store) SetPlatformAdmin(ctx context.Context, email string, on bool) error {
	sql := `DELETE FROM door.platform_admin WHERE email_key = $1`
	if on {
		sql = `INSERT INTO door.platform_admin (email_key) VALUES ($1) ON CONFLICT DO NOTHING`
	}
	_, err := s.db.Exec(ctx, sql, s.key(EmailDigest(email)))
	return err
}

// Place is somewhere countries' copies can run.
type Place struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	// Up is whether the place has spoken to the door in the last minute.
	Up bool `json:"up"`
}

// AddPlace registers a place, or gives it a new key.
func (s *Store) AddPlace(ctx context.Context, name, label, key string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO door.place (name, label, key_hash) VALUES ($1, $2, $3)
ON CONFLICT (name) DO UPDATE SET label = EXCLUDED.label, key_hash = EXCLUDED.key_hash`, name, label, KeyHash(key))
	return err
}

// Places is every place, by label.
func (s *Store) Places(ctx context.Context) ([]Place, error) {
	rows, err := s.db.Query(ctx, `SELECT name, label, COALESCE(heard_at > now() - interval '1 minute', false) FROM door.place ORDER BY label`)
	if err != nil {
		return nil, fmt.Errorf("frontdoor: listing the places: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Place])
}

// Register records a copy that was already running before the door, such as
// Uganda's: nothing of it is made, moved or changed.
func (s *Store) Register(ctx context.Context, settings homecountry.Settings, gatewayURL, webURL, key string) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	tag, err := s.db.Exec(ctx, `INSERT INTO door.country (code, name, state, settings, gateway_url, web_url, key_hash, requested_by, live_at)
VALUES ($1, $2, 'live', $3, $4, $5, $6, 'door', now())
ON CONFLICT (code) DO UPDATE SET settings = EXCLUDED.settings, gateway_url = EXCLUDED.gateway_url, web_url = EXCLUDED.web_url,
  key_hash = EXCLUDED.key_hash, updated_at = now() WHERE door.country.place IS NULL`,
		settings.Code, settings.Name, raw, gatewayURL, webURL, KeyHash(key))
	if err != nil {
		return fmt.Errorf("frontdoor: registering the copy: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrRefused(settings.Name + " was added from the app and is looked after by its place.")
	}
	return nil
}

// ErrRefused is something the person asking can put right; its message is
// for them.
type ErrRefused string

func (e ErrRefused) Error() string { return string(e) }

func note(ctx context.Context, tx pgx.Tx, code, what, actor string) error {
	_, err := tx.Exec(ctx, `INSERT INTO door.event (code, what, actor) VALUES ($1, $2, $3)`, code, what, actor)
	return err
}

// Request asks for a new country. A country that could not be made may be
// asked for again, with what was wrong corrected.
func (s *Store) Request(ctx context.Context, spec countrybuild.Spec, place, actor string) error {
	spec, err := spec.Clean()
	if err != nil {
		return err
	}
	settings, err := json.Marshal(spec.Settings)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var known bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM door.place WHERE name = $1)`, place).Scan(&known); err != nil {
			return err
		}
		if !known {
			return ErrRefused("Choose where the country's data will be kept.")
		}
		tag, err := tx.Exec(ctx, `INSERT INTO door.country (code, name, state, place, settings, spec, requested_by)
VALUES ($1, $2, 'requested', $3, $4, $5, $6)
ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name, state = 'requested', place = EXCLUDED.place, settings = EXCLUDED.settings, spec = EXCLUDED.spec,
  step = '', problem = '', requested_by = EXCLUDED.requested_by, requested_at = now(), updated_at = now() WHERE door.country.state = 'failed'`,
			spec.Settings.Code, spec.Settings.Name, place, settings, raw, actor)
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return ErrRefused("A country with that name is already here.")
		}
		if err != nil {
			return fmt.Errorf("frontdoor: adding the country: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrRefused(spec.Settings.Name + " is already here.")
		}
		return note(ctx, tx, spec.Settings.Code, "asked for", actor)
	})
}

// Act changes a country's state from the app: "open" to its staff, "pause",
// "resume", "retry" a failed build, or a new "invite" for its administrator.
func (s *Store) Act(ctx context.Context, code, action, dataRules, actor string) error {
	dataRules = strings.TrimSpace(dataRules)
	acts := map[string]struct{ from, sql, what string }{
		"open":   {Ready, `state = 'live', live_at = now(), data_rules = $2`, "opened to staff"},
		"pause":  {Live, `state = 'paused', data_rules = CASE WHEN $2 = '' THEN data_rules ELSE $2 END`, "paused"},
		"resume": {Paused, `state = 'live', data_rules = CASE WHEN $2 = '' THEN data_rules ELSE $2 END`, "opened again"},
		"retry":  {Failed, `state = 'requested', step = '', data_rules = CASE WHEN $2 = '' THEN data_rules ELSE $2 END`, "tried again"},
		"invite": {Ready, `invitation_wanted = true, invitation = '', data_rules = CASE WHEN $2 = '' THEN data_rules ELSE $2 END`, "given a new administrator link"},
	}
	act, ok := acts[action]
	if !ok {
		return ErrRefused("That cannot be done to a country.")
	}
	if action == "open" && len(dataRules) < 10 {
		return ErrRefused("Say where it was checked that this country's law lets its data be kept in the chosen place.")
	}
	if len(dataRules) > 1000 {
		return ErrRefused("Use at most 1,000 characters.")
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE door.country SET `+act.sql+`, problem = '', updated_at = now() WHERE code = $1 AND state = $3 AND place IS NOT NULL`, code, dataRules, act.from)
		if err != nil {
			return fmt.Errorf("frontdoor: changing the country: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrRefused("The country has changed since the page was opened. Look at it again.")
		}
		return note(ctx, tx, code, act.what, actor)
	})
}

// ── what a country's copy says ────────────────────────────────────────────

// CopyOf is the country a key belongs to.
func (s *Store) CopyOf(ctx context.Context, key string) (string, bool, error) {
	var code string
	err := s.db.QueryRow(ctx, `UPDATE door.country SET heard_at = now() WHERE key_hash = $1 RETURNING code`, KeyHash(key)).Scan(&code)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return code, err == nil, err
}

// PersonDigest is one person a copy can sign in.
type PersonDigest struct {
	Digest        string `json:"digest"`
	Administrator bool   `json:"administrator,omitempty"`
}

// SetPeople replaces the list of people a country's copy can sign in. It
// touches no other country's.
func (s *Store) SetPeople(ctx context.Context, code string, people []PersonDigest) error {
	keys, admins, seen := make([][]byte, 0, len(people)), make([]bool, 0, len(people)), map[string]bool{}
	hasAdmin := false
	for _, p := range people {
		if len(p.Digest) != 64 || seen[p.Digest] {
			continue
		}
		seen[p.Digest] = true
		keys, admins = append(keys, s.key(p.Digest)), append(admins, p.Administrator)
		hasAdmin = hasAdmin || p.Administrator
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM door.person WHERE code = $1 AND email_key <> ALL ($2)`, code, keys); err != nil {
			return fmt.Errorf("frontdoor: removing people who left: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO door.person (email_key, code, administrator) SELECT k, $1, a FROM unnest($2::bytea[], $3::boolean[]) AS x (k, a)
ON CONFLICT (email_key, code) DO UPDATE SET administrator = EXCLUDED.administrator WHERE door.person.administrator <> EXCLUDED.administrator`, code, keys, admins); err != nil {
			return fmt.Errorf("frontdoor: adding people: %w", err)
		}
		if hasAdmin {
			// An administrator who can sign in has used their link.
			_, err := tx.Exec(ctx, `UPDATE door.country SET invitation = '' WHERE code = $1 AND invitation <> ''`, code)
			return err
		}
		return nil
	})
}

// SetTotal keeps a country's figures for a day.
func (s *Store) SetTotal(ctx context.Context, code string, day time.Time, figures Figures) error {
	raw, err := json.Marshal(figures)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO door.total (code, day, figures) VALUES ($1, $2, $3)
ON CONFLICT (code, day) DO UPDATE SET figures = EXCLUDED.figures, received_at = now()`, code, day, raw)
	return err
}

// Figures are a country's totals: counts, and sums in its own currency.
// There is no field for a name, so none can be sent.
type Figures struct {
	Currency        string `json:"currency"`
	FY              string `json:"fy"`
	Schools         int64  `json:"schools"`
	ClientSchools   int64  `json:"clientSchools"`
	CoreSchools     int64  `json:"coreSchools"`
	Learners        int64  `json:"learners"`
	Staff           int64  `json:"staff"`
	ActivitiesDone  int64  `json:"activitiesDone"`
	ActivitiesAhead int64  `json:"activitiesPlanned"`
	SSAConfirmed    int64  `json:"ssaConfirmed"`
	// SSAAverageTenths is the average confirmed score in tenths; absent with
	// none confirmed.
	SSAAverageTenths *int64 `json:"ssaAverageTenths,omitempty"`
	MoneySpent       int64  `json:"moneySpent"`
	// Program is what the Regional Program Lead reads; absent from a copy
	// that does not send it yet.
	Program *Program `json:"program,omitempty"`
	// Lending is what Business Transformation reads; absent from a copy that
	// does not send it yet.
	Lending *Lending `json:"lending,omitempty"`
	// EdTech is what the Regional EdTech Lead reads; absent from a copy that
	// does not send it yet.
	EdTech *EdTech `json:"edtech,omitempty"`
}

// EdTech is where education technology stands in a country's schools: counts,
// and sums in whole units of its own currency. No school or vendor is named.
type EdTech struct {
	// FY is the year that everything called "this year" is of.
	FY string `json:"fy"`
	// Schools open today. Reached are all those with confirmed support this year,
	// each once, and Learners their enrollment.
	Open int64 `json:"open"`
	Core int64 `json:"core"`
	// Assigned are the open schools a CCEO or a Program Lead assigned for
	// EdTech, those of them that are core, and those supported this year. The
	// stages and the issues below count only them.
	Assigned        int64 `json:"assigned"`
	CoreAssigned    int64 `json:"coreAssigned"`
	AssignedReached int64 `json:"assignedReached"`
	Reached         int64 `json:"reached"`
	Learners        int64 `json:"learners"`
	// Trained are the schools with a verified training this year, Attendances
	// teachers' places at one.
	Trained     int64 `json:"trained"`
	Attendances int64 `json:"attendances"`
	// Each stage counts every school that has it, whatever else it has.
	Assessed      int64 `json:"assessed"`
	Equipped      int64 `json:"equipped"`
	Ready         int64 `json:"ready"`
	EverTrained   int64 `json:"everTrained"`
	Seen          int64 `json:"seen"`
	Using         int64 `json:"using"`
	UsingLearners int64 `json:"usingLearners"`
	CoreUsing     int64 `json:"coreUsing"`
	CoreFull      int64 `json:"coreFull"`
	CoreNever     int64 `json:"coreNever"`
	Sustained     int64 `json:"sustained"`
	Unsafe        int64 `json:"unsafe"`
	// Devices, those a report of the last six months speaks for, and those it
	// found working.
	Units        int64 `json:"units"`
	UnitsChecked int64 `json:"unitsChecked"`
	UnitsWorking int64 `json:"unitsWorking"`
	CheckDue     int64 `json:"checkDue"`
	Faults       int64 `json:"faults"`
	// Teachers observed in a year, and those applying what they learned.
	Observed int64 `json:"observed"`
	Applying int64 `json:"applying"`
	// EdTech loans, this year and ever, and what else paid for technology this
	// year. Other is what a purchase paid in another way, by that way.
	Loans     int64            `json:"loans"`
	LoansEver int64            `json:"loansEver"`
	Lent      int64            `json:"lent"`
	LentEver  int64            `json:"lentEver"`
	Other     map[string]int64 `json:"other,omitempty"`
	// Change is the sum of the Learning Environment changes, in hundredths,
	// of the Compared schools.
	Compared int64 `json:"compared"`
	Change   int64 `json:"change"`
	// Issues are how many schools each thing to follow up is about.
	Issues   map[string]int64 `json:"issues"`
	Programs []EdTechProgram  `json:"programs"`
	Numbers  []EdTechNumber   `json:"numbers"`
}

// EdTechProgram is one training program this year. Each count but Submitted
// is the schools that reached that step or went further.
type EdTechProgram struct {
	Code      string `json:"code"`
	Submitted int64  `json:"submitted"`
	Accepted  int64  `json:"accepted"`
	Assigned  int64  `json:"assigned"`
	Scheduled int64  `json:"scheduled"`
	Completed int64  `json:"completed"`
	Followed  int64  `json:"followed"`
	Using     int64  `json:"using"`
}

// EdTechNumber is a priority's number for the year, what is done, and what is
// due by today in tenths.
type EdTechNumber struct {
	Code   string `json:"code"`
	Target int64  `json:"target"`
	Done   int64  `json:"done"`
	Due    int64  `json:"due"`
}

// Lending is a country's school loans and the support beside them: counts,
// and sums in whole units of its own currency. No lender or school is named.
type Lending struct {
	// Where every loan stands today.
	Partners  int64 `json:"partners"`
	Loans     int64 `json:"loans"`
	Schools   int64 `json:"schools"`
	Active    int64 `json:"active"`
	Defaulted int64 `json:"defaulted"`
	PaidOut   int64 `json:"paidOut"`
	Left      int64 `json:"left"`
	Overdue   int64 `json:"overdue"`
	Late      int64 `json:"late"`
	// LongLate are the loans late enough for Edify to step in, and their
	// overdue money.
	LongLate        int64 `json:"longLate"`
	LongLateOverdue int64 `json:"longLateOverdue"`
	DueSoFar        int64 `json:"dueSoFar"`
	PaidOfDue       int64 `json:"paidOfDue"`
	// ToValidate are the loans Impact Assessment has not confirmed yet.
	ToValidate int64 `json:"toValidate"`
	// The schools behind the support pages.
	FinanceFalling int64 `json:"financeFalling"`
	FinanceWeak    int64 `json:"financeWeak"`
	Outstanding    int64 `json:"requirementsOutstanding"`
	// Year is the financial year so far, and Quarters its last ones, newest
	// first.
	Year     LendingPeriod   `json:"year"`
	Quarters []LendingPeriod `json:"quarters"`
}

// LendingPeriod is what happened in a quarter or a year. Left and LongLate
// are how things stood at its end.
type LendingPeriod struct {
	FY              string `json:"fy"`
	Quarter         string `json:"quarter,omitempty"`
	Loans           int64  `json:"loans"`
	Value           int64  `json:"value"`
	Schools         int64  `json:"schools"`
	EdTech          int64  `json:"edtech"`
	Students        int64  `json:"students"`
	Due             int64  `json:"due"`
	Collected       int64  `json:"collected"`
	Installments    int64  `json:"installments"`
	OnTime          int64  `json:"onTime"`
	Left            int64  `json:"left"`
	LongLate        int64  `json:"longLate"`
	UseDue          int64  `json:"useDue"`
	UseVerified     int64  `json:"useVerified"`
	Positive        int64  `json:"positive"`
	Trainings       int64  `json:"trainings"`
	SchoolsTrained  int64  `json:"schoolsTrained"`
	FinanceRose     int64  `json:"financeRose"`
	FinanceFell     int64  `json:"financeFell"`
	RequirementsMet int64  `json:"requirementsMet"`
}

// Program is a country's program work in the financial year: counts of
// schools and of activities, and sums of confirmed SSA scores in
// hundredths, so that countries can be added up without an average of
// averages.
type Program struct {
	Schools            int64 `json:"schools"`
	Core               int64 `json:"core"`
	Client             int64 `json:"client"`
	Champion           int64 `json:"champion"`
	Visited            int64 `json:"visited"`
	WithVisit          int64 `json:"withVisit"`
	Trained            int64 `json:"trained"`
	Clustered          int64 `json:"clustered"`
	Assessed           int64 `json:"assessed"`
	Compared           int64 `json:"compared"`
	Improved           int64 `json:"improved"`
	Declined           int64 `json:"declined"`
	SSASum             int64 `json:"ssaSum"`
	SSABefore          int64 `json:"ssaBefore"`
	SSANow             int64 `json:"ssaNow"`
	CoreSet            int64 `json:"coreSet"`
	CoreComplete       int64 `json:"coreComplete"`
	CoreOnPace         int64 `json:"coreOnPace"`
	Attention          int64 `json:"attention"`
	Expected           int64 `json:"expected"`
	Scheduled          int64 `json:"scheduled"`
	Due                int64 `json:"due"`
	Done               int64 `json:"done"`
	DueDone            int64 `json:"dueDone"`
	OnTime             int64 `json:"onTime"`
	Verified           int64 `json:"verified"`
	Owed               int64 `json:"owed"`
	Overdue            int64 `json:"overdue"`
	Visits             int64 `json:"visits"`
	VisitsDone         int64 `json:"visitsDone"`
	Trainings          int64 `json:"trainings"`
	TrainingsDone      int64 `json:"trainingsDone"`
	PartnerDone        int64 `json:"partnerDone"`
	VisitsRequired     int64 `json:"visitsRequired"`
	VisitsCovered      int64 `json:"visitsCovered"`
	SchoolsWithoutRule int64 `json:"schoolsWithoutRule"`
	// SchoolsUnplanned are the schools due a visit in the year with none
	// planned; WithVisit are those due one that have it.
	SchoolsUnplanned int64  `json:"schoolsUnplanned"`
	PriorityTenths   *int64 `json:"priorityTenths,omitempty"`
}

// Total is a country's newest figures, or none.
type Total struct {
	Code    string     `json:"code"`
	Name    string     `json:"name"`
	State   string     `json:"state"`
	Day     *time.Time `json:"day,omitempty"`
	Figures *Figures   `json:"figures,omitempty"`
	// Received is when they came.
	Received *time.Time `json:"received,omitempty"`
}

// Totals is every open country's newest figures: one that has sent none is
// listed with none, so a missing country is never read as nothing done.
func (s *Store) Totals(ctx context.Context) ([]Total, error) {
	rows, err := s.db.Query(ctx, `SELECT c.code, c.name, c.state, t.day, t.figures, t.received_at FROM door.country c
LEFT JOIN LATERAL (SELECT day, figures, received_at FROM door.total t WHERE t.code = c.code ORDER BY day DESC LIMIT 1) t ON true
WHERE c.state IN ('live', 'paused') ORDER BY c.name`)
	if err != nil {
		return nil, fmt.Errorf("frontdoor: reading the totals: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Total, error) {
		var t Total
		var raw []byte
		if err := row.Scan(&t.Code, &t.Name, &t.State, &t.Day, &raw, &t.Received); err != nil || raw == nil {
			return t, err
		}
		t.Figures = &Figures{}
		return t, json.Unmarshal(raw, t.Figures)
	})
}

// ── what a place says ─────────────────────────────────────────────────────

// Work is one country a place looks after.
type Work struct {
	Code             string               `json:"code"`
	State            string               `json:"state"`
	Settings         homecountry.Settings `json:"settings"`
	Spec             *countrybuild.Spec   `json:"spec,omitempty"`
	InvitationWanted bool                 `json:"invitationWanted,omitempty"`
}

// PlaceOf is the place a key belongs to.
func (s *Store) PlaceOf(ctx context.Context, key string) (string, bool, error) {
	var name string
	err := s.db.QueryRow(ctx, `UPDATE door.place SET heard_at = now() WHERE key_hash = $1 RETURNING name`, KeyHash(key)).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return name, err == nil, err
}

// WorkFor is what a place should be making and running.
func (s *Store) WorkFor(ctx context.Context, place string) ([]Work, error) {
	rows, err := s.db.Query(ctx, `SELECT code, state, settings, CASE WHEN state IN ('requested', 'building') THEN spec END, invitation_wanted
FROM door.country WHERE place = $1 AND state <> 'failed' ORDER BY requested_at, code`, place)
	if err != nil {
		return nil, fmt.Errorf("frontdoor: reading the place's work: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Work, error) {
		var w Work
		var settings, spec []byte
		if err := row.Scan(&w.Code, &w.State, &settings, &spec, &w.InvitationWanted); err != nil {
			return w, err
		}
		if err := json.Unmarshal(settings, &w.Settings); err != nil || spec == nil {
			return w, err
		}
		w.Spec = &countrybuild.Spec{}
		return w, json.Unmarshal(spec, w.Spec)
	})
}

// Report is what a place says about one of its countries.
type Report struct {
	Code string `json:"code"`
	// Step is what is being done, while it is being made.
	Step string `json:"step,omitempty"`
	// Problem ends the making.
	Problem string `json:"problem,omitempty"`
	// Made: the database is there and the copy answers at these addresses.
	Made       bool   `json:"made,omitempty"`
	GatewayURL string `json:"gatewayUrl,omitempty"`
	WebURL     string `json:"webUrl,omitempty"`
	CopyKey    string `json:"copyKey,omitempty"`
	Invitation string `json:"invitation,omitempty"`
}

// Record keeps a place's report, for its own countries only.
func (s *Store) Record(ctx context.Context, place string, r Report) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var state string
		err := tx.QueryRow(ctx, `SELECT state FROM door.country WHERE code = $1 AND place = $2 FOR UPDATE`, r.Code, place).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRefused("not one of this place's countries")
		}
		if err != nil {
			return err
		}
		making := state == Requested || state == Building
		if r.Invitation != "" {
			if _, err := tx.Exec(ctx, `UPDATE door.country SET invitation = $2, invitation_wanted = false, problem = '' WHERE code = $1`, r.Code, r.Invitation); err != nil {
				return err
			}
		}
		switch {
		case r.Problem != "" && making:
			if _, err := tx.Exec(ctx, `UPDATE door.country SET state = 'failed', problem = $2, updated_at = now() WHERE code = $1`, r.Code, r.Problem); err != nil {
				return err
			}
			return note(ctx, tx, r.Code, "could not be made", place)
		case r.Problem != "":
			_, err := tx.Exec(ctx, `UPDATE door.country SET problem = $2, invitation_wanted = false, updated_at = now() WHERE code = $1`, r.Code, r.Problem)
			return err
		case r.Made:
			if r.GatewayURL == "" || r.CopyKey == "" {
				return ErrRefused("a copy needs an address and a key")
			}
			// The places and the first administrator's details are in the
			// country's own database now, and the door forgets them.
			if _, err := tx.Exec(ctx, `UPDATE door.country SET state = CASE WHEN state IN ('requested', 'building') THEN 'ready' ELSE state END,
  gateway_url = $2, web_url = $3, key_hash = $4, spec = NULL, step = '', problem = '', updated_at = now() WHERE code = $1`,
				r.Code, r.GatewayURL, r.WebURL, KeyHash(r.CopyKey)); err != nil {
				return err
			}
			if making {
				return note(ctx, tx, r.Code, "made", place)
			}
			return nil
		case r.Step != "" && making:
			_, err := tx.Exec(ctx, `UPDATE door.country SET state = 'building', step = $2, updated_at = now() WHERE code = $1`, r.Code, r.Step)
			return err
		}
		return nil
	})
}
