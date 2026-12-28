package frontdoor

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// CountryCookie remembers, in the browser, which country's copy to use.
	// It chooses where a request goes and gives no access: every copy signs
	// its own sessions with its own key.
	CountryCookie = "edify_country"
	// CountryHeader is how the phone app says the same.
	CountryHeader = "X-Edify-Country"

	cookieAge   = 400 * 24 * time.Hour
	formLimit   = 64 << 10
	listRefresh = 2 * time.Second
	// An answer about an address takes at least this long, so its time says
	// nothing about whether the address was found.
	findTime = 250 * time.Millisecond
)

// sessionCookies are the web's own (platform/web/src/lib/session.ts), each
// with the path it is kept at. A browser taken to another country leaves
// them behind.
var sessionCookies = []struct{ name, path string }{{"edify_at", "/"}, {"edify_rt", "/auth"}, {"edify_challenge", "/auth"}}

// Door is the front door's handler.
type Door struct {
	Store  *Store
	Logger *slog.Logger
	// TrustProxy reads the visitor's address from X-Forwarded-For, for a
	// door behind a load balancer that sets it.
	TrustProxy bool
	// ManagerKey is held by the one copy whose administrators may add
	// countries. Empty turns that off.
	ManagerKey string

	mu    sync.Mutex
	list  []Country
	at    time.Time
	limit limiter
}

// Handler is everything the door answers.
func (d *Door) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /door/healthz", func(w http.ResponseWriter, r *http.Request) {
		if _, err := d.countries(r.Context()); err != nil {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok")
	})
	mux.HandleFunc("GET /door/countries", d.listed)
	mux.HandleFunc("POST /door/find", d.find)
	mux.HandleFunc("GET /door/choose", d.choose)
	mux.HandleFunc("GET /door/leave", d.leave)
	mux.HandleFunc("/c/{code}", d.enter)
	mux.HandleFunc("/c/{code}/{rest...}", d.enter)
	mux.HandleFunc("POST /auth/sign-in", d.byEmail)
	mux.HandleFunc("POST /auth/forgot-password", d.byEmail)
	mux.Handle("/internal/door/", d.internal())
	// What copies keep for themselves is never passed on from outside.
	mux.HandleFunc("/internal/", http.NotFound)
	mux.HandleFunc("/", d.pass)
	return mux
}

func (d *Door) countries(ctx context.Context) ([]Country, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.list != nil && time.Since(d.at) < listRefresh {
		return d.list, nil
	}
	list, err := d.Store.Countries(ctx)
	if err != nil {
		if d.list != nil {
			// Every country keeps working while the door's database is away.
			d.Logger.Warn("the list of countries is not fresh", slog.String("error", err.Error()))
			d.at = time.Now()
			return d.list, nil
		}
		return nil, err
	}
	d.list, d.at = list, time.Now()
	return list, nil
}

// open is a country people can be taken to now.
func open(c Country) bool { return c.State == Live || c.State == Ready }

func (d *Door) country(ctx context.Context, code string) (Country, bool) {
	list, err := d.countries(ctx)
	if err != nil {
		return Country{}, false
	}
	i := slices.IndexFunc(list, func(c Country) bool { return c.Code == code })
	if i < 0 {
		return Country{}, false
	}
	return list[i], true
}

func (d *Door) live(ctx context.Context) []Country {
	list, _ := d.countries(ctx)
	out := []Country{}
	for _, c := range list {
		if c.State == Live {
			out = append(out, c)
		}
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// choice is a country as the phone app needs it before anybody signs in:
// where to go, and the money, clock and map it works with there.
type choice struct {
	Code     string             `json:"code"`
	Name     string             `json:"name"`
	Currency string             `json:"currency"`
	TimeZone string             `json:"timeZone"`
	DialCode string             `json:"dialCode"`
	Bounds   homecountry.Bounds `json:"bounds"`
}

func choiceOf(c Country) choice {
	return choice{c.Code, c.Name, c.Settings.Currency, c.Settings.TimeZone, c.Settings.DialCode, c.Settings.Bounds}
}

func (d *Door) listed(w http.ResponseWriter, r *http.Request) {
	out := []choice{}
	for _, c := range d.live(r.Context()) {
		out = append(out, choiceOf(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"countries": out})
}

// destination is the country an address is taken to. A country the person
// chose is used as it is. An address nobody has is taken to one of the live
// countries by its own hash, always the same one, and is refused there in
// the same words as a wrong password: the door never says whether it knows
// an address, or where it belongs.
//
// before is the country the browser used last: it is kept for somebody with
// an account in several, and for an address not on a list yet, such as an
// administrator who chose their password a moment ago.
func (d *Door) destination(ctx context.Context, email, chosen, before string) (Country, bool, error) {
	if chosen != "" {
		c, ok := d.country(ctx, chosen)
		return c, ok && open(c), nil
	}
	homes, err := d.Store.Homes(ctx, email)
	if err != nil {
		return Country{}, false, err
	}
	if at := slices.Index(homes, before); at > 0 {
		homes[0], homes[at] = homes[at], homes[0]
	}
	if len(homes) == 0 && before != "" {
		homes = []string{before}
	}
	for _, code := range homes {
		if c, ok := d.country(ctx, code); ok && open(c) {
			return c, true, nil
		}
	}
	live := d.live(ctx)
	if len(live) == 0 {
		return Country{}, false, nil
	}
	mac := hmac.New(sha256.New, d.Store.pepper)
	mac.Write([]byte("nobody:" + EmailDigest(email)))
	return live[binary.BigEndian.Uint64(mac.Sum(nil))%uint64(len(live))], true, nil
}

func settle(ctx context.Context, since time.Time) {
	select {
	case <-ctx.Done():
	case <-time.After(findTime - time.Since(since)):
	}
}

// find is the phone app asking where to sign in.
func (d *Door) find(w http.ResponseWriter, r *http.Request) {
	since := time.Now()
	if !d.limit.allow(d.visitor(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many attempts. Wait a minute and try again."})
		return
	}
	var in struct {
		Email   string `json:"email"`
		Country string `json:"country"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, formLimit)).Decode(&in); err != nil || strings.TrimSpace(in.Email) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Enter your email address."})
		return
	}
	c, ok, err := d.destination(r.Context(), in.Email, in.Country, "")
	settle(r.Context(), since)
	if err != nil || !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Edify cannot be reached just now. Try again in a moment."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"country": choiceOf(c)})
}

// byEmail reads the address off a sign-in or a forgotten-password form and
// passes the form on to that person's country.
func (d *Door) byEmail(w http.ResponseWriter, r *http.Request) {
	since := time.Now()
	if from := r.Header.Get("Origin"); from != "" && from != "null" {
		// Another site's form may not move a browser to another country.
		if u, err := url.Parse(from); err != nil || !strings.EqualFold(u.Host, r.Host) {
			http.Redirect(w, r, "/login?error=forbidden", http.StatusSeeOther)
			return
		}
	}
	if !d.limit.allow(d.visitor(r)) {
		http.Redirect(w, r, "/login?error=throttled", http.StatusSeeOther)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, formLimit))
	if err != nil {
		http.Error(w, "The form is too large.", http.StatusRequestEntityTooLarge)
		return
	}
	read := r.Clone(r.Context())
	read.Body = io.NopCloser(bytes.NewReader(body))
	email, chosen := read.PostFormValue("email"), read.PostFormValue("country")
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	if strings.TrimSpace(email) == "" {
		d.pass(w, r)
		return
	}
	before := ""
	if had, err := r.Cookie(CountryCookie); err == nil {
		before = had.Value
	}
	c, ok, err := d.destination(r.Context(), email, chosen, before)
	settle(r.Context(), since)
	if err != nil || !ok {
		http.Redirect(w, r, "/login?error=unavailable", http.StatusSeeOther)
		return
	}
	d.take(w, r, c)
	d.proxy(w, r, c, c.WebURL)
}

func secure(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
}

// take makes c the browser's country. Coming from another one, the session
// it had there is left behind, in the browser and on this request.
func (d *Door) take(w http.ResponseWriter, r *http.Request, c Country) {
	if had, err := r.Cookie(CountryCookie); err == nil && had.Value == c.Code {
		return
	}
	for _, s := range sessionCookies {
		http.SetCookie(w, &http.Cookie{Name: s.name, Path: s.path, MaxAge: -1, HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteLaxMode})
	}
	http.SetCookie(w, &http.Cookie{Name: CountryCookie, Value: c.Code, Path: "/", MaxAge: int(cookieAge.Seconds()), HttpOnly: true, Secure: secure(r),
		SameSite: http.SameSiteLaxMode})
	kept := r.Cookies()
	r.Header.Del("Cookie")
	for _, k := range kept {
		if k.Name != CountryCookie && !slices.ContainsFunc(sessionCookies, func(s struct{ name, path string }) bool { return s.name == k.Name }) {
			r.AddCookie(k)
		}
	}
}

// enter is a link that carries its country, as every emailed link does:
// /c/RW/set-password?token=….
func (d *Door) enter(w http.ResponseWriter, r *http.Request) {
	c, ok := d.country(r.Context(), r.PathValue("code"))
	if !ok || !open(c) {
		d.closed(w, r, c)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Open this link in a browser.", http.StatusMethodNotAllowed)
		return
	}
	d.take(w, r, c)
	to := "/" + strings.TrimLeft(r.PathValue("rest"), "/")
	if strings.HasPrefix(to, "/\\") || strings.HasPrefix(to, "/c/") {
		to = "/"
	}
	target := url.URL{Path: to, RawQuery: r.URL.RawQuery}
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, target.String(), http.StatusSeeOther)
}

// leave forgets the browser's country, to sign in to another.
func (d *Door) leave(w http.ResponseWriter, r *http.Request) {
	for _, s := range append(slices.Clone(sessionCookies), struct{ name, path string }{CountryCookie, "/"}) {
		http.SetCookie(w, &http.Cookie{Name: s.name, Path: s.path, MaxAge: -1, HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteLaxMode})
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// public are the pages somebody without an account opens. Without a country
// they ask for one; a request is never guessed into a country.
var public = regexp.MustCompile(`^/(loans/(apply|track)|loan-applications|apply/school-loan|learn|lender|loan/(statement|agreement|track))(/|$)`)

// program are the gateway's own addresses, which only the phone app asks for
// without a cookie.
var program = regexp.MustCompile(`^/(edify\.[a-z]+\.v1\.|api/v1/)`)

// pass sends a request to its country's copy.
func (d *Door) pass(w http.ResponseWriter, r *http.Request) {
	if code := r.Header.Get(CountryHeader); code != "" {
		c, ok := d.country(r.Context(), code)
		if !ok || !open(c) {
			// The phone reads this as the gateway's own refusals.
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "unavailable", "message": closedWords(c)})
			return
		}
		d.proxy(w, r, c, c.GatewayURL)
		return
	}
	cookie, err := r.Cookie(CountryCookie)
	if err == nil {
		c, ok := d.country(r.Context(), cookie.Value)
		if !ok || !open(c) {
			d.closed(w, r, c)
			return
		}
		d.proxy(w, r, c, c.WebURL)
		return
	}
	if public.MatchString(r.URL.Path) {
		http.Redirect(w, r, "/door/choose?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	live := d.live(r.Context())
	if len(live) == 0 {
		d.closed(w, r, Country{})
		return
	}
	// The copy that was here before the door, or the first of the others.
	first := live[max(0, slices.IndexFunc(live, func(c Country) bool { return c.Existing }))]
	if program.MatchString(r.URL.Path) {
		// A phone whose app is older than the countries names none: it was
		// signed in before there were others. Any other country's session is
		// refused there.
		d.proxy(w, r, first, first.GatewayURL)
		return
	}
	// Nobody has signed in: the sign-in page is the same in every copy. It is
	// sent no session.
	for _, s := range sessionCookies {
		if _, err := r.Cookie(s.name); err == nil {
			// A session whose country is not known is nobody's.
			d.leave(w, r)
			return
		}
	}
	d.proxy(w, r, first, first.WebURL)
}

func (d *Door) visitor(r *http.Request) string {
	if d.TrustProxy {
		if at := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0]); at != "" {
			return at
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (d *Door) proxy(w http.ResponseWriter, r *http.Request, c Country, to string) {
	target, err := url.Parse(to)
	if err != nil || target.Host == "" {
		d.closed(w, r, c)
		return
	}
	visitor, isSecure := d.visitor(r), secure(r) && (r.TLS != nil || d.TrustProxy)
	proxy := httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.Out.Host = p.In.Host
			p.Out.Header.Set("X-Forwarded-For", visitor)
			p.Out.Header.Set("X-Forwarded-Host", p.In.Host)
			p.Out.Header.Set("X-Forwarded-Proto", map[bool]string{true: "https", false: "http"}[isSecure])
			p.Out.Header.Set(CountryHeader, c.Code)
		},
		ModifyResponse: func(res *http.Response) error {
			// Two countries' answers are never the same answer: a shared
			// cache in front of the door keeps them apart.
			res.Header.Add("Vary", CountryHeader)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return
			}
			d.Logger.Error("a country's copy did not answer", slog.String("country", c.Code), slog.String("error", err.Error()))
			c.State = ""
			d.closed(w, r, c)
		},
		ErrorLog: slog.NewLogLogger(d.Logger.Handler(), slog.LevelWarn),
	}
	proxy.ServeHTTP(w, r)
}

func closedWords(c Country) string {
	switch {
	case c.Name == "":
		return "Choose your country again."
	case c.State == Paused:
		return fmt.Sprintf("Edify in %s is paused. Ask your administrator when it will open again.", c.Name)
	}
	return fmt.Sprintf("Edify in %s cannot be reached just now. Try again in a moment.", c.Name)
}

var pages = template.Must(template.New("page").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>{{.Title}} - Edify</title><style>body{font:16px/1.5 system-ui,sans-serif;margin:0;background:#f6f7f9;color:#1c2430}main{max-width:26rem;margin:15vh auto;padding:0 1.25rem}
h1{font-size:1.25rem}ul{list-style:none;padding:0}li a{display:block;padding:.75rem 1rem;margin:.5rem 0;background:#fff;border:1px solid #d5dae1;border-radius:.5rem;color:inherit;text-decoration:none}
a:focus-visible{outline:3px solid #2563eb;outline-offset:2px}</style></head><body><main><h1>{{.Title}}</h1>{{with .Text}}<p>{{.}}</p>{{end}}
{{if .Countries}}<ul>{{range .Countries}}<li><a href="/c/{{.Code}}{{$.Next}}">{{.Name}}</a></li>{{end}}</ul>{{end}}{{if .Leave}}<p><a href="/door/leave">Sign in to another country</a></p>{{end}}</main></body></html>`))

type page struct {
	Title, Text string
	Countries   []Country
	Next        template.URL
	Leave       bool
}

func (d *Door) show(w http.ResponseWriter, status int, p page) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_ = pages.Execute(w, p)
}

func (d *Door) closed(w http.ResponseWriter, r *http.Request, c Country) {
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": closedWords(c), "code": "unavailable", "message": closedWords(c)})
		return
	}
	d.show(w, http.StatusServiceUnavailable, page{Title: "Edify is not open here", Text: closedWords(c), Leave: true})
}

func (d *Door) choose(w http.ResponseWriter, r *http.Request) {
	next := r.URL.Query().Get("next")
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") || strings.HasPrefix(next, "/c/") {
		next = "/"
	}
	d.show(w, http.StatusOK, page{Title: "Choose your country", Countries: d.live(r.Context()), Next: template.URL(next)}) //nolint:gosec // a path on this site, checked above
}

// limiter allows each visitor thirty address questions a minute, in bursts.
type limiter struct {
	mu   sync.Mutex
	seen map[string]*bucket
}

type bucket struct {
	left float64
	at   time.Time
}

const perMinute = 30

func (l *limiter) allow(who string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.seen == nil {
		l.seen = map[string]*bucket{}
	}
	if len(l.seen) > 50_000 {
		for k, b := range l.seen {
			if now.Sub(b.at) > time.Minute {
				delete(l.seen, k)
			}
		}
	}
	b, ok := l.seen[who]
	if !ok {
		b = &bucket{left: perMinute, at: now}
		l.seen[who] = b
	}
	b.left = min(perMinute, b.left+now.Sub(b.at).Minutes()*perMinute)
	b.at = now
	if b.left < 1 {
		return false
	}
	b.left--
	return true
}
