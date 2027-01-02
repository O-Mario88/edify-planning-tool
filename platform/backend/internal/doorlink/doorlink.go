// Package doorlink is a country's copy speaking to the front door
// (internal/frontdoor). It tells the door which addresses it can sign in,
// as hashes, and its totals, as counts and sums; nothing that names a
// person, a school or a payment leaves the country's copy. In the copy that
// holds the manager's key it also carries a platform administrator's
// "add a country" requests from the app to the door.
package doorlink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	peopleEvery = 10 * time.Second
	// A list that has not changed is sent again this often, in case the
	// door lost it.
	peopleAgain = 10 * time.Minute
	// The totals go again this often when nothing changed, so that the
	// region knows the copy is there.
	totalsEvery    = 15 * time.Minute
	totalsKept     = 5 * time.Second
	countriesEvery = 30 * time.Second
	answerLimit    = 32 << 20
)

// Link is the copy's line to the door.
type Link struct {
	cfg    config.Door
	db     *pgxpool.Pool
	logger *slog.Logger
	client *http.Client
	now    func() time.Time

	mu     sync.Mutex
	open   []Country
	openAt time.Time

	program func(context.Context) (*frontdoor.Program, error)
	lending func(context.Context) (*frontdoor.Lending, error)
	edtech  func(context.Context) (*frontdoor.EdTech, error)

	region   sync.Mutex
	totals   []frontdoor.Total
	totalsAt time.Time
}

// WithEdTech adds what the Regional EdTech Lead reads to the totals sent.
func (l *Link) WithEdTech(edtech func(context.Context) (*frontdoor.EdTech, error)) *Link {
	if l != nil {
		l.edtech = edtech
	}
	return l
}

// WithLending adds what Business Transformation reads to the totals sent.
func (l *Link) WithLending(lending func(context.Context) (*frontdoor.Lending, error)) *Link {
	if l != nil {
		l.lending = lending
	}
	return l
}

// WithProgram adds what the Regional Program Lead reads to the totals sent.
func (l *Link) WithProgram(program func(context.Context) (*frontdoor.Program, error)) *Link {
	if l != nil {
		l.program = program
	}
	return l
}

// Totals are what every country's copy sent last, asked of the door at most
// every few seconds. While the door is away the last answer stands beside
// the error: each total says when it was received.
func (l *Link) Totals(ctx context.Context) ([]frontdoor.Total, error) {
	l.region.Lock()
	defer l.region.Unlock()
	if !l.totalsAt.IsZero() && l.now().Sub(l.totalsAt) < totalsKept {
		return l.totals, nil
	}
	soon, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	a, err := l.call(soon, http.MethodGet, "/internal/door/totals", l.cfg.Key, nil, nil)
	if err == nil && a.status != http.StatusOK {
		err = fmt.Errorf("doorlink: the front door answered %d", a.status)
	}
	var out struct {
		Countries []frontdoor.Total `json:"countries"`
	}
	if err == nil {
		err = json.Unmarshal(a.body, &out)
	}
	if err != nil {
		l.warn(ctx, "totals read", err)
		return l.totals, err
	}
	l.totals, l.totalsAt = out.Countries, l.now()
	return l.totals, nil
}

// New is nil where the copy stands alone.
func New(cfg config.Door, db *pgxpool.Pool, logger *slog.Logger) *Link {
	if cfg.URL == "" {
		return nil
	}
	return &Link{cfg: cfg, db: db, logger: logger, client: &http.Client{Timeout: 20 * time.Second}, now: time.Now}
}

// answer is what the door said.
type answer struct {
	status int
	body   []byte
}

func (l *Link) call(ctx context.Context, method, path, key string, body any, head map[string]string) (answer, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return answer{}, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, l.cfg.URL+path, reader)
	if err != nil {
		return answer{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	for k, v := range head {
		req.Header.Set(k, v)
	}
	res, err := l.client.Do(req)
	if err != nil {
		var addressed *url.Error
		if errors.As(err, &addressed) {
			err = addressed.Err
		}
		return answer{}, fmt.Errorf("doorlink: the front door did not answer: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, answerLimit))
	return answer{res.StatusCode, raw}, err
}

func (l *Link) put(ctx context.Context, path string, body any) error {
	a, err := l.call(ctx, http.MethodPut, path, l.cfg.Key, body, nil)
	if err != nil {
		return err
	}
	if a.status != http.StatusOK {
		return fmt.Errorf("doorlink: the front door answered %d", a.status)
	}
	return nil
}

// Country is one Edify is open in.
type Country struct {
	Code string `json:"code"`
	Name string `json:"name"`
	// Its clock and its money, for work planned with it.
	TimeZone string `json:"timeZone"`
	Currency string `json:"currency"`
}

// Countries are the ones open now, as the door lists them to anybody. It
// waits only briefly: a door that is away gives the last list it gave.
func (l *Link) Countries(ctx context.Context) []Country {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.openAt.IsZero() && l.now().Sub(l.openAt) < countriesEvery {
		return l.open
	}
	soon, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	a, err := l.call(soon, http.MethodGet, "/door/countries", l.cfg.Key, nil, nil)
	var out struct {
		Countries []Country `json:"countries"`
	}
	if err == nil && a.status == http.StatusOK {
		err = json.Unmarshal(a.body, &out)
	} else if err == nil {
		err = fmt.Errorf("doorlink: the front door answered %d", a.status)
	}
	if err != nil {
		l.warn(ctx, "countries", err)
	} else {
		l.open = out.Countries
	}
	l.openAt = l.now()
	return l.open
}

// Run keeps the door informed until ctx ends. The copy works the same
// whether or not the door hears it.
func (l *Link) Run(ctx context.Context) {
	if l == nil {
		return
	}
	var sent [sha256.Size]byte
	var told string
	var peopleAt, totalsAt time.Time
	tick := time.NewTicker(peopleEvery)
	defer tick.Stop()
	for {
		if people, sum, err := l.people(ctx); err != nil {
			l.warn(ctx, "people", err)
		} else if sum != sent || time.Since(peopleAt) > peopleAgain {
			if err := l.put(ctx, "/internal/door/people", map[string]any{"people": people}); err != nil {
				l.warn(ctx, "people", err)
			} else {
				sent, peopleAt = sum, time.Now()
			}
		}
		if written, err := l.written(ctx); err != nil {
			l.warn(ctx, "totals", err)
		} else if written != told || time.Since(totalsAt) > totalsEvery {
			if err := l.SendTotals(ctx); err != nil {
				l.warn(ctx, "totals", err)
			} else {
				told, totalsAt = written, time.Now()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (l *Link) warn(ctx context.Context, what string, err error) {
	if ctx.Err() == nil {
		l.logger.Warn("the front door was not told", slog.String("what", what), slog.String("error", err.Error()))
	}
}

func (l *Link) people(ctx context.Context) ([]frontdoor.PersonDigest, [sha256.Size]byte, error) {
	rows, err := l.db.Query(ctx, `SELECT email, status = 'active' AND is_active AND 'Admin' = ANY (roles) FROM "user" WHERE deleted_at IS NULL ORDER BY email`)
	if err != nil {
		return nil, [32]byte{}, fmt.Errorf("doorlink: reading the accounts: %w", err)
	}
	people, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (frontdoor.PersonDigest, error) {
		var email string
		var p frontdoor.PersonDigest
		err := row.Scan(&email, &p.Administrator)
		p.Digest = frontdoor.EmailDigest(email)
		return p, err
	})
	if err != nil {
		return nil, [32]byte{}, fmt.Errorf("doorlink: reading the accounts: %w", err)
	}
	raw, err := json.Marshal(people)
	return people, sha256.Sum256(raw), err
}

// written changes when a table the totals are counted from was written to,
// or the day did: PostgreSQL's own count of the rows written, so that a
// quiet copy works nothing out.
func (l *Link) written(ctx context.Context) (string, error) {
	var n int64
	err := l.db.QueryRow(ctx, `SELECT COALESCE(sum(n_tup_ins + n_tup_upd + n_tup_del), 0)::bigint FROM pg_stat_user_tables
WHERE relname IN ('school', 'cluster', 'activity', 'ssa_record', 'ssa_score', 'core_plan', 'planning_rule', 'hr_milestone_allocation', 'hr_milestone_progress_credit', 'advance_request', 'user', 'staff_supervisor_assignment',
  'bt_mfi_organization', 'bt_mfi_loan', 'bt_loan_disbursement', 'bt_loan_disbursement_reversal', 'bt_loan_repayment_installment', 'bt_repayment_transaction', 'bt_repayment_allocation',
  'bt_loan_verification_requirement', 'bt_loan_impact_assessment', 'bt_enrolment_snapshot', 'bt_school_compliance_assessment',
  'impact_edtech_deployment', 'impact_edtech_check', 'project_school_assignment', 'partner_assignment', 'online_session', 'online_session_school')
  OR schemaname = 'edtech'`).Scan(&n)
	if err != nil {
		return "", fmt.Errorf("doorlink: reading what was written: %w", err)
	}
	return fmt.Sprintf("%s/%d", l.now().In(homecountry.Zone()).Format(time.DateOnly), n), nil
}

// SendTotals works out the copy's figures and sends them.
func (l *Link) SendTotals(ctx context.Context) error {
	now := l.now().In(homecountry.Zone())
	f, err := Totals(ctx, l.db, now)
	if err != nil {
		return err
	}
	if l.program != nil {
		if f.Program, err = l.program(ctx); err != nil {
			return err
		}
	}
	if l.lending != nil {
		if f.Lending, err = l.lending(ctx); err != nil {
			return err
		}
	}
	if l.edtech != nil {
		if f.EdTech, err = l.edtech(ctx); err != nil {
			return err
		}
	}
	return l.put(ctx, "/internal/door/totals", map[string]any{"day": now.Format(time.DateOnly), "figures": f})
}

// Totals are the figures this copy gives the region for the financial year.
func Totals(ctx context.Context, db *pgxpool.Pool, now time.Time) (frontdoor.Figures, error) {
	f := frontdoor.Figures{Currency: homecountry.Currency, FY: schooldirectory.OperationalFY(now)}
	err := db.QueryRow(ctx, `
SELECT s.*, u.staff, a.*, r.*, m.spent FROM
 (SELECT count(*), count(*) FILTER (WHERE school_type = 'client'), count(*) FILTER (WHERE school_type IN ('core', 'champion')), COALESCE(sum(enrollment), 0)
  FROM school WHERE deleted_at IS NULL AND operational_status = 'active') s,
 (SELECT count(*) AS staff FROM "user" WHERE deleted_at IS NULL AND is_active AND status = 'active') u,
 (SELECT count(*) FILTER (WHERE ia_verification_status = 'confirmed'), count(*) FILTER (WHERE status NOT IN ('completed', 'cancelled', 'canceled') AND ia_verification_status <> 'confirmed')
  FROM activity WHERE deleted_at IS NULL AND fy = $1) a,
 (SELECT count(*), round(avg(average_score) * 10)::bigint FROM ssa_record WHERE deleted_at IS NULL AND fy = $1 AND verification_status = 'confirmed') r,
 (SELECT COALESCE(sum(COALESCE(disbursed_amount, 0) + COALESCE(reimbursed_amount, 0) - COALESCE(returned_amount, 0)), 0)::bigint AS spent
  FROM advance_request WHERE fy = $1) m`, f.FY).Scan(&f.Schools, &f.ClientSchools, &f.CoreSchools, &f.Learners, &f.Staff,
		&f.ActivitiesDone, &f.ActivitiesAhead, &f.SSAConfirmed, &f.SSAAverageTenths, &f.MoneySpent)
	if err != nil {
		return f, fmt.Errorf("doorlink: working out the totals: %w", err)
	}
	return f, nil
}
