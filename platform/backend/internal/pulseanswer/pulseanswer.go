// Package pulseanswer is the page a pulse survey's notice opens
// (/pulse/{id}, hr_programme_views.pulse_respond): five statements answered
// from 1 to 5 and an optional comment, kept with no name on it.
//
// No account is stored with an answer. What refuses a second one is a keyed
// hash of the survey and the person (rewards_wellbeing_service.
// _respondent_key), so the key must be the one the existing application
// hashes with while a survey it opened still runs.
package pulseanswer

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	formKey     = "answer"
	mostComment = 2000
	notOpen     = "This survey is not open to you."
	uniqueKey   = "23505"
)

var (
	path = regexp.MustCompile(`^/pulse/([A-Za-z0-9]{1,30})/?$`)
	// questions are PULSE_QUESTIONS' keys, in the statements' order
	// (hrforms.PulseQuestions).
	questions = []string{"purpose", "support", "workload", "recognition", "growth"}
	scale     = desk.Choices{{"1", "1 · Strongly disagree"}, {"2", "2 · Disagree"}, {"3", "3 · Neutral"}, {"4", "4 · Agree"}, {"5", "5 · Strongly agree"}}
)

// kampala is the platform's day.
var kampala = func() *time.Location {
	if z, err := time.LoadLocation(homecountry.ZoneName); err == nil {
		return z
	}
	return homecountry.Zone()
}()

// Service shows the page and keeps the answer.
type Service struct {
	db  schooldirectory.Querier
	now func() time.Time
	// key hashes who has answered.
	key []byte
}

// NewService is the page over db.
func NewService(db schooldirectory.Querier, now func() time.Time, key []byte) *Service {
	return &Service{db: db, now: now, key: key}
}

func (s *Service) respondent(survey, user string) string {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(survey + ":" + user))
	return hex.EncodeToString(mac.Sum(nil))
}

// survey is one survey and whether it is this person's to answer.
type survey struct {
	id, title, country string
	closes             time.Time
	open, answered     bool
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *Service) read(ctx context.Context, db querier, p auth.Principal, id string, today time.Time) (survey, bool, error) {
	v := survey{id: id}
	err := db.QueryRow(ctx, `
SELECT ps.title, ps.closes_on, COALESCE(sp.country, ''),
  ps.status = 'open' AND $3::date BETWEEN ps.opens_on AND ps.closes_on AND sp.id IS NOT NULL AND ps.countries ? COALESCE(sp.country, ''),
  EXISTS (SELECT 1 FROM hr_pulse_response r WHERE r.survey_id = ps.id AND r.respondent_key = $4)
FROM hr_pulse_survey ps LEFT JOIN staff_profile sp ON sp.user_id = $2 AND sp.deleted_at IS NULL
WHERE ps.id = $1`, id, p.UserID, today, s.respondent(id, p.UserID)).Scan(&v.title, &v.closes, &v.country, &v.open, &v.answered)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, false, nil
	}
	if err != nil {
		return v, false, fmt.Errorf("pulseanswer: reading the survey: %w", err)
	}
	return v, true, nil
}

// Build answers the page; every other path is not its own.
func (s *Service) Build(ctx context.Context, p auth.Principal, at string, _ url.Values) (*screensv1.GetPageResponse, bool, error) {
	m := path.FindStringSubmatch(at)
	if m == nil {
		return nil, false, nil
	}
	if !pageaccess.CanOpen(p.ActiveRole, false, at) {
		return nil, true, pagegate.ErrNotAvailable
	}
	v, found, err := s.read(ctx, s.db, p, m[1], s.now().In(kampala))
	if err == nil && !found {
		err = pagegate.ErrNotAvailable
	}
	if err != nil {
		return nil, true, err
	}
	header := &screensv1.PageHeader{Eyebrow: "Staff pulse", Title: v.title,
		Description: "Your answers are anonymous. Results are only shown for groups of five or more, so no one's answer can be singled out."}
	block := pagedraw.Form(form(v))
	switch {
	case v.answered:
		block = pagedraw.Card("", "", pagedraw.Text("You have answered this survey. Thank you.", "good"))
	case !v.open:
		block = pagedraw.Card("", "", pagedraw.Text("This survey is not open to you. It may have closed, or it may be for another country.", ""))
	}
	return pagedraw.Page("/pulse/"+v.id, header, block), true, nil
}

func form(v survey) *screensv1.PageForm {
	f := &screensv1.PageForm{Key: formKey, SubmitLabel: "Submit anonymously", Text: "Open until " + v.closes.Format("2 Jan 2006") + "."}
	for i, q := range questions {
		f.Items = append(f.Items, pagedraw.Field(&screensv1.DrawerField{Name: q, Label: hrforms.PulseQuestions[i], Kind: "select", Required: true,
			Options: scale.Options("Choose an answer")}))
	}
	most := int32(mostComment)
	f.Items = append(f.Items, pagedraw.Field(&screensv1.DrawerField{Name: "comment", Label: "Anything else HR should hear? (optional)", Kind: "textarea",
		MaxLength: &most, Placeholder: "Please do not include names."}))
	return f
}

// Routes are the page's save.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{{Path: `/pulse/([A-Za-z0-9]{1,30})`, Form: formKey, Save: s.answer}}
}

// answer is respond: one anonymous answer; a second is refused.
func (s *Service) answer(c *desk.Call) (desk.Answer, error) {
	id := c.Args[0]
	v, found, err := s.read(c, c.Q, c.Person, id, c.Today())
	if err != nil {
		return desk.Answer{}, err
	}
	if !found || !v.open {
		return desk.Answer{}, desk.Refuse(notOpen)
	}
	scores := map[string]int{}
	for _, q := range questions {
		given := c.Values.Text(q)
		if !scale.Has(given) {
			return desk.Answer{}, desk.Refuse("Answer every statement from 1 to 5.")
		}
		scores[q] = int(given[0] - '0')
	}
	comment := strings.TrimSpace(c.Values["comment"])
	if letters := []rune(comment); len(letters) > mostComment {
		comment = string(letters[:mostComment])
	}
	_, err = c.Exec(`INSERT INTO hr_pulse_response (id, created_at, updated_at, survey_id, respondent_key, country, scores, comment) VALUES ($1, $2, $2, $3, $4, $5, $6, $7)`,
		cuid.New(), c.Now, id, s.respondent(id, c.Person.UserID), v.country, scores, comment)
	var taken *pgconn.PgError
	if errors.As(err, &taken) && taken.Code == uniqueKey {
		return desk.Answer{}, desk.Refuse("You have already answered this survey.")
	}
	return desk.Answer{Message: "Thank you. Your answer is recorded anonymously."}, err
}
