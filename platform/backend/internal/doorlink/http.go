package doorlink

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countrybuild"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolimport"
)

// Authenticator authenticates a Bearer Authorization header.
type Authenticator interface {
	Authenticate(ctx context.Context, header string) (auth.Principal, error)
}

const (
	roleAdmin = "Admin"
	// A list of 100,000 places is about 5 MB as a spreadsheet.
	fileLimit = 16 << 20
)

func say(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, status int, words string) {
	say(w, status, map[string]string{"error": words})
}

// Register mounts "add a country" and the region's totals. Both work with a
// nil Link: the first says it is not set up here, the second likewise.
func Register(mux *http.ServeMux, auther Authenticator, l *Link, logger *slog.Logger) {
	as := func(may func(role string) bool, refusal string, do func(w http.ResponseWriter, r *http.Request, p auth.Principal)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			p, err := auther.Authenticate(r.Context(), r.Header.Get("Authorization"))
			switch {
			case err != nil:
				refuse(w, http.StatusUnauthorized, "Sign in first.")
			case p.MustChangePassword:
				refuse(w, http.StatusForbidden, "Choose your own password first.")
			case !may(p.ActiveRole):
				refuse(w, http.StatusForbidden, refusal)
			default:
				do(w, r, p)
			}
		}
	}
	admin := func(do func(w http.ResponseWriter, r *http.Request, p auth.Principal)) http.HandlerFunc {
		return as(func(role string) bool { return role == roleAdmin }, "Only a platform administrator can add countries.", do)
	}
	manages := l != nil && l.cfg.ManagerKey != ""
	forward := func(w http.ResponseWriter, r *http.Request, p auth.Principal, method, path string, body any) {
		if !manages {
			refuse(w, http.StatusServiceUnavailable, "Countries cannot be added from this copy of Edify.")
			return
		}
		a, err := l.call(r.Context(), method, path, l.cfg.ManagerKey, body, map[string]string{
			frontdoor.ActorHeader: p.UserID, frontdoor.ActorEmailHeader: p.Email})
		if err != nil {
			logger.Error("onboarding", slog.String("error", err.Error()))
			refuse(w, http.StatusServiceUnavailable, "The list of countries cannot be reached just now. Try again in a moment.")
			return
		}
		if a.status == http.StatusNotFound {
			// The door knows neither the key nor the address.
			logger.Error("onboarding: the front door refused the manager's key")
			refuse(w, http.StatusServiceUnavailable, "Countries cannot be added from this copy of Edify.")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(a.status)
		_, _ = w.Write(a.body)
	}

	mux.HandleFunc("GET /api/v1/onboarding", admin(func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		forward(w, r, p, http.MethodGet, "/internal/door/manage/countries", nil)
	}))
	mux.HandleFunc("POST /api/v1/onboarding", admin(func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		var in struct {
			Spec  countrybuild.Spec `json:"spec"`
			Place string            `json:"place"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, answerLimit))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil {
			refuse(w, http.StatusBadRequest, "The country's details could not be read.")
			return
		}
		forward(w, r, p, http.MethodPost, "/internal/door/manage/countries", in)
	}))
	mux.HandleFunc("POST /api/v1/onboarding/{code}/{action}", admin(func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		var in struct {
			DataRules string `json:"dataRules"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in) != nil {
			refuse(w, http.StatusBadRequest, "The request could not be read.")
			return
		}
		code, action := r.PathValue("code"), r.PathValue("action")
		if !plain(code) || !plain(action) {
			refuse(w, http.StatusNotFound, "There is no such country.")
			return
		}
		forward(w, r, p, http.MethodPost, "/internal/door/manage/countries/"+code+"/"+action, in)
	}))
	// Reads an uploaded list of places and says what is in it, or what to
	// correct. Nothing is kept.
	mux.HandleFunc("POST /api/v1/onboarding-places", admin(func(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
		content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, fileLimit))
		if err != nil {
			refuse(w, http.StatusRequestEntityTooLarge, "The file is larger than 16 MB.")
			return
		}
		q := r.URL.Query()
		levels := countrybuild.Levels{Region: q.Get("region"), District: q.Get("district"), SubCounty: q.Get("subCounty"), Parish: q.Get("parish")}
		places, err := readPlaces(q.Get("name"), content, levels)
		if err != nil {
			refuse(w, http.StatusBadRequest, err.Error())
			return
		}
		say(w, http.StatusOK, map[string]any{"places": places, "count": count(places)})
	}))

	mux.HandleFunc("GET /api/v1/country-totals", as(func(role string) bool { return role == roleAdmin || country.IsRegional(role) },
		"The countries' totals are for the regional team.", func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
			if l == nil {
				refuse(w, http.StatusServiceUnavailable, "This copy of Edify is not joined to the other countries.")
				return
			}
			a, err := l.call(r.Context(), http.MethodGet, "/internal/door/totals", l.cfg.Key, nil, nil)
			if err != nil || a.status != http.StatusOK {
				refuse(w, http.StatusServiceUnavailable, "The countries' totals cannot be reached just now. Try again in a moment.")
				return
			}
			var out struct {
				Countries []json.RawMessage `json:"countries"`
			}
			if err := json.Unmarshal(a.body, &out); err != nil {
				refuse(w, http.StatusServiceUnavailable, "The countries' totals cannot be read just now. Try again in a moment.")
				return
			}
			if p.ActiveRole != roleAdmin {
				if out.Countries, err = l.reached(r.Context(), p, out.Countries); err != nil {
					logger.Error("country totals", slog.String("error", err.Error()))
					refuse(w, http.StatusServiceUnavailable, "The countries' totals cannot be read just now. Try again in a moment.")
					return
				}
			}
			say(w, http.StatusOK, out)
		}))
}

// reached keeps, of the countries' totals, this copy's own country and those
// of the regions the reader is appointed to or was granted (owner, 30
// December 2026).
func (l *Link) reached(ctx context.Context, p auth.Principal, list []json.RawMessage) ([]json.RawMessage, error) {
	access, err := orgstructure.Resolve(ctx, l.db, p, l.now())
	if err != nil {
		return nil, err
	}
	kept := []json.RawMessage{}
	for _, x := range list {
		var c struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(x, &c); err != nil {
			return nil, err
		}
		if strings.EqualFold(c.Code, homecountry.Code) || access.Reaches(strings.ToUpper(c.Code)) {
			kept = append(kept, x)
		}
	}
	return kept, nil
}

func plain(s string) bool {
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return s != ""
}

func readPlaces(name string, content []byte, levels countrybuild.Levels) ([]countrybuild.Place, error) {
	rows, err := schoolimport.RecordsUpTo(name, content, countrybuild.MaxPlaces)
	if err != nil {
		var file schoolimport.ErrFile
		if errors.As(err, &file) {
			return nil, file
		}
		return nil, errors.New("The file could not be read. Save it as .xlsx or .csv and choose it again.") //nolint:staticcheck // shown to the person as it is
	}
	places, err := countrybuild.PlacesFromRows(rows, levels)
	if err != nil {
		return nil, err
	}
	return countrybuild.CleanPlaces(places, levels)
}

type counts struct {
	Regions     int `json:"regions"`
	Districts   int `json:"districts"`
	SubCounties int `json:"subCounties"`
	Parishes    int `json:"parishes"`
}

func count(places []countrybuild.Place) counts {
	type path [4]string
	seen := map[path]bool{}
	var c counts
	add := func(p path, n *int) {
		if !seen[p] {
			seen[p] = true
			*n++
		}
	}
	for _, p := range places {
		add(path{p.Region}, &c.Regions)
		add(path{p.Region, p.District}, &c.Districts)
		if p.SubCounty != "" {
			add(path{p.Region, p.District, p.SubCounty}, &c.SubCounties)
		}
		if p.Parish != "" {
			add(path{p.Region, p.District, p.SubCounty, p.Parish}, &c.Parishes)
		}
	}
	return c
}
