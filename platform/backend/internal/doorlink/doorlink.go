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
	peopleAgain    = 10 * time.Minute
	totalsEvery    = 15 * time.Minute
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
		if time.Since(totalsAt) > totalsEvery {
			if err := l.SendTotals(ctx); err != nil {
				l.warn(ctx, "totals", err)
			} else {
				totalsAt = time.Now()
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

// SendTotals works out the copy's figures and sends them.
func (l *Link) SendTotals(ctx context.Context) error {
	now := l.now().In(homecountry.Zone())
	f, err := Totals(ctx, l.db, now)
	if err != nil {
		return err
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
