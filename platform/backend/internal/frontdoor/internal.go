package frontdoor

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countrybuild"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/parcels"
)

// What the copies and the places say to the door, each with its own key.
// ActorHeader and ActorEmailHeader are who is asking, on the management
// calls: the copy has signed them in, and the door checks for itself that
// they are a platform administrator.
const (
	ActorHeader      = "X-Edify-Actor"
	ActorEmailHeader = "X-Edify-Actor-Email"
)

// A country's list of places can be long.
const internalLimit = 32 << 20

func bearer(r *http.Request) string {
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(key) < 32 {
		return ""
	}
	return key
}

func (d *Door) fail(w http.ResponseWriter, err error) {
	var refused ErrRefused
	var spec countrybuild.ErrSpec
	switch {
	case errors.As(err, &refused):
		writeJSON(w, http.StatusConflict, map[string]string{"error": refused.Error()})
	case errors.As(err, &spec):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": spec.Error()})
	default:
		d.Logger.Error("the door could not answer", slog.String("error", err.Error()))
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "The list of countries cannot be reached just now."})
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, internalLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The request could not be read."})
		return false
	}
	return true
}

func (d *Door) internal() http.Handler {
	mux := http.NewServeMux()
	byCopy := func(do func(w http.ResponseWriter, r *http.Request, code string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			key := bearer(r)
			if key == "" {
				http.NotFound(w, r)
				return
			}
			code, ok, err := d.Store.CopyOf(r.Context(), key)
			switch {
			case err != nil:
				d.fail(w, err)
			case !ok:
				http.NotFound(w, r)
			default:
				do(w, r, code)
			}
		}
	}
	mux.HandleFunc("PUT /internal/door/people", byCopy(func(w http.ResponseWriter, r *http.Request, code string) {
		var in struct {
			People []PersonDigest `json:"people"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if err := d.Store.SetPeople(r.Context(), code, in.People); err != nil {
			d.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("PUT /internal/door/totals", byCopy(func(w http.ResponseWriter, r *http.Request, code string) {
		var in struct {
			Day     string  `json:"day"`
			Figures Figures `json:"figures"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		day, err := time.Parse(time.DateOnly, in.Day)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The day could not be read."})
			return
		}
		if err := d.Store.SetTotal(r.Context(), code, day, in.Figures); err != nil {
			d.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("GET /internal/door/totals", byCopy(func(w http.ResponseWriter, r *http.Request, _ string) {
		totals, err := d.Store.Totals(r.Context())
		if err != nil {
			d.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"countries": totals})
	}))
	// What one country's copy has for another's goes through the door, as
	// neither can reach the other.
	mux.HandleFunc("PUT /internal/door/parcels", byCopy(func(w http.ResponseWriter, r *http.Request, code string) {
		var in struct {
			Parcels []parcels.Parcel `json:"parcels"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		refused := []parcels.Receipt{}
		for _, p := range in.Parcels {
			err := d.Store.Post(r.Context(), code, p)
			var words ErrRefused
			switch {
			case errors.As(err, &words):
				refused = append(refused, parcels.Receipt{Kind: p.Kind, ID: p.ID, To: p.To, Problem: words.Error()})
			case err != nil:
				d.fail(w, err)
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"refused": refused})
	}))
	mux.HandleFunc("GET /internal/door/parcels", byCopy(func(w http.ResponseWriter, r *http.Request, code string) {
		list, err := d.Store.Waiting(r.Context(), code)
		if err != nil {
			d.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"parcels": list})
	}))
	mux.HandleFunc("PUT /internal/door/parcels/taken", byCopy(func(w http.ResponseWriter, r *http.Request, code string) {
		var in struct {
			Receipts []parcels.Receipt `json:"receipts"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if err := d.Store.Take(r.Context(), code, in.Receipts); err != nil {
			d.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("GET /internal/door/parcels/{kind}/sent", byCopy(func(w http.ResponseWriter, r *http.Request, code string) {
		list, err := d.Store.Receipts(r.Context(), code, r.PathValue("kind"))
		if err != nil {
			d.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"receipts": list})
	}))

	byPlace := func(do func(w http.ResponseWriter, r *http.Request, place string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			key := bearer(r)
			if key == "" {
				http.NotFound(w, r)
				return
			}
			place, ok, err := d.Store.PlaceOf(r.Context(), key)
			switch {
			case err != nil:
				d.fail(w, err)
			case !ok:
				http.NotFound(w, r)
			default:
				do(w, r, place)
			}
		}
	}
	mux.HandleFunc("GET /internal/door/place/work", byPlace(func(w http.ResponseWriter, r *http.Request, place string) {
		work, err := d.Store.WorkFor(r.Context(), place)
		if err != nil {
			d.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"countries": work})
	}))
	mux.HandleFunc("POST /internal/door/place/report", byPlace(func(w http.ResponseWriter, r *http.Request, place string) {
		var in Report
		if !readJSON(w, r, &in) {
			return
		}
		if err := d.Store.Record(r.Context(), place, in); err != nil {
			d.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))

	byManager := func(do func(w http.ResponseWriter, r *http.Request, actor string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if d.ManagerKey == "" || subtle.ConstantTimeCompare([]byte(bearer(r)), []byte(d.ManagerKey)) != 1 {
				http.NotFound(w, r)
				return
			}
			allowed, err := d.Store.IsPlatformAdmin(r.Context(), r.Header.Get(ActorEmailHeader))
			if err != nil {
				d.fail(w, err)
				return
			}
			if !allowed || r.Header.Get(ActorHeader) == "" {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "Only a platform administrator can add countries."})
				return
			}
			do(w, r, r.Header.Get(ActorHeader))
		}
	}
	mux.HandleFunc("GET /internal/door/manage/countries", byManager(func(w http.ResponseWriter, r *http.Request, _ string) {
		list, err := d.Store.Countries(r.Context())
		if err != nil {
			d.fail(w, err)
			return
		}
		places, err := d.Store.Places(r.Context())
		if err != nil {
			d.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"countries": list, "places": places})
	}))
	mux.HandleFunc("POST /internal/door/manage/countries", byManager(func(w http.ResponseWriter, r *http.Request, actor string) {
		var in struct {
			Spec  countrybuild.Spec `json:"spec"`
			Place string            `json:"place"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if err := d.Store.Request(r.Context(), in.Spec, in.Place, actor); err != nil {
			d.fail(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("POST /internal/door/manage/countries/{code}/{action}", byManager(func(w http.ResponseWriter, r *http.Request, actor string) {
		var in struct {
			DataRules string `json:"dataRules"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if err := d.Store.Act(r.Context(), r.PathValue("code"), r.PathValue("action"), in.DataRules, actor); err != nil {
			d.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))
	return mux
}
