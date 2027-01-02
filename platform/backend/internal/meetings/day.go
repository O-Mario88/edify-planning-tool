package meetings

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// carriedDays is how far ahead a person's plan is kept on their device.
const carriedDays = 7

// Carried is one planned meeting or visit as the phone keeps it, to be read
// where there is no signal. Joining codes and the people invited stay out.
type Carried struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Starts time.Time `json:"starts"`
	When   string    `json:"when"`
	Place  string    `json:"place"`
	Lines  []string  `json:"lines"`
}

// Ahead is what the person themself planned for today and the days after.
func (s *Pages) Ahead(ctx context.Context, p auth.Principal) ([]Carried, error) {
	now, home := s.Now(), homecountry.Zone()
	y, m, d := now.In(home).Date()
	from := time.Date(y, m, d, 0, 0, 0, 0, home)
	list, err := read(ctx, s.DB, `s.owner_user_id = $1 AND s.status = 'planned' AND s.origin = '' AND s.starts_at >= $2 AND s.starts_at < $3 ORDER BY s.starts_at, s.id LIMIT 40`, p.UserID, from, from.AddDate(0, 0, carriedDays))
	if err != nil || len(list) == 0 {
		return []Carried{}, err
	}
	a, err := orgstructure.Resolve(ctx, s.DB, p, now)
	if err != nil {
		return nil, err
	}
	out := []Carried{}
	for _, m := range list {
		in, names := []orgstructure.Country{}, []string{}
		for _, c := range a.Countries(m.Region, orgstructure.Meetings) {
			if slices.Contains(m.Countries, c.ID) {
				in, names = append(in, c), append(names, c.Name)
			}
		}
		if len(in) == 0 {
			continue
		}
		zone, err := time.LoadLocation(m.Zone)
		if err != nil {
			zone = home
		}
		at := m.Starts.In(zone)
		x := Carried{ID: m.ID, Title: m.Title, Starts: m.Starts, When: at.Format("Mon 2 Jan, 15:04") + " to " + at.Add(time.Duration(m.Minutes)*time.Minute).Format("15:04"), Place: strings.TrimSpace(m.Venue)}
		if x.Place == "" {
			x.Place = Modes.Label(m.Mode)
		}
		add := func(label, words string) {
			if words = strings.TrimSpace(words); words != "" {
				x.Lines = append(x.Lines, label+": "+words)
			}
		}
		add("Countries", strings.Join(names, ", "))
		schools, err := schoolsOf(ctx, s.DB, m, in)
		if err != nil {
			return nil, err
		}
		for _, k := range schools {
			words := k.Name + " (" + k.Code + ")"
			if k.Owner != "" {
				words += ", with " + k.Owner
			}
			words += ". SSA " + regional.Decimal(k.Before) + " last year, " + regional.Decimal(k.Now) + " this year. " + regional.Plural(k.Visits, "visit", "visits") + " and " + regional.Plural(k.Trainings, "training", "trainings") + " done this year"
			if k.Last != nil {
				words += ", the last on " + k.Last.Format("2 Jan 2006")
			}
			add("School", words+".")
		}
		add("Purpose", m.Purpose)
		add("Agenda", m.Agenda)
		add("Bring", m.Materials)
		add("Travel", m.TravelNotes)
		add("Join", m.Link)
		out = append(out, x)
	}
	return out, nil
}

// RegisterHTTP mounts GET /api/v1/my-day, which the web keeps on the phone.
func (s *Pages) RegisterHTTP(mux *http.ServeMux, who interface {
	Authenticate(ctx context.Context, header string) (auth.Principal, error)
}) {
	mux.HandleFunc("GET /api/v1/my-day", func(w http.ResponseWriter, r *http.Request) {
		say := func(status int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(v)
		}
		p, err := who.Authenticate(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			say(http.StatusUnauthorized, map[string]string{"error": "Sign in first."})
			return
		}
		list, err := s.Ahead(r.Context(), p)
		if err != nil {
			say(http.StatusInternalServerError, map[string]string{"error": "Your plan could not be read."})
			return
		}
		say(http.StatusOK, map[string]any{"items": list})
	})
}
