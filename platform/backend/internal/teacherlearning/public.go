package teacherlearning

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
)

//go:embed web
var webFiles embed.FS

// Public serves what a teacher opens without an account: the registration
// form, their invitation to a meeting, and what they thought of a course. No
// page sets or reads a cookie, and none shows what somebody else sent.
type Public struct {
	service *Service
	desk    *desk.Desk
	keys    loans.Keys
	limits  *loans.Limiter
	trust   bool
	logger  *slog.Logger
	pages   *template.Template
	version string
}

// Rate limits per client address. A training room shares one address, so a
// whole workshop can register in it at once.
const (
	viewsPerMinute     = 240
	sendsPer10Minutes  = 150
	lookupsPerMinute   = 600
	quickestForm       = 3 * time.Second
	formLasts          = 24 * time.Hour
	mostFormBytes      = 64 << 10
	mostSchoolsOffered = 12
)

// NewPublic returns the public pages.
func NewPublic(s *Service, d *desk.Desk, keys loans.Keys, limits *loans.Limiter, trustProxy bool, logger *slog.Logger) (*Public, error) {
	pages, err := template.ParseFS(webFiles, "web/*.html")
	if err != nil {
		return nil, err
	}
	script, err := webFiles.ReadFile("web/register.js")
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(append([]byte(loans.AssetVersion()), script...))
	return &Public{service: s, desk: d, keys: keys, limits: limits, trust: trustProxy, logger: logger, pages: pages, version: hex.EncodeToString(sum[:])[:10]}, nil
}

// Register adds the public addresses to mux.
func (p *Public) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+RegisterPath+"{code}", p.guard("view", viewsPerMinute, time.Minute, p.form))
	mux.HandleFunc("POST "+RegisterPath+"{code}", p.guard("send", sendsPer10Minutes, 10*time.Minute, p.submit))
	mux.HandleFunc("GET "+RegisterPath+"{code}/schools", p.guard("look", lookupsPerMinute, time.Minute, p.schools))
	mux.HandleFunc("GET "+RegisterPath+"{code}/qr.png", p.guard("view", viewsPerMinute, time.Minute, p.picture))
	mux.HandleFunc("GET /learn/registered/{token}", p.guard("view", viewsPerMinute, time.Minute, p.registered))
	mux.HandleFunc("GET "+meetings.InvitationPath+"{token}", p.guard("view", viewsPerMinute, time.Minute, p.invitation))
	mux.HandleFunc("POST "+meetings.InvitationPath+"{token}", p.guard("send", sendsPer10Minutes, 10*time.Minute, p.answer))
	mux.HandleFunc("GET "+meetings.InvitationPath+"{token}/calendar.ics", p.guard("view", viewsPerMinute, time.Minute, p.calendar))
	mux.HandleFunc("GET "+FeedbackPath+"{token}", p.guard("view", viewsPerMinute, time.Minute, p.opinion))
	mux.HandleFunc("POST "+FeedbackPath+"{token}", p.guard("send", sendsPer10Minutes, 10*time.Minute, p.saveOpinion))
	mux.HandleFunc("GET /learn/privacy", p.guard("view", viewsPerMinute, time.Minute, func(w http.ResponseWriter, _ *http.Request) {
		p.render(w, http.StatusOK, "privacy", sheet{Title: "How we use your details", Eyebrow: "Teacher online learning"})
	}))
	mux.HandleFunc("GET /learn/static/register.js", p.script)
}

func (p *Public) guard(kind string, most int, during time.Duration, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !p.limits.Allow("learn-"+kind+":"+loans.ClientKey(p.keys, p.trust, r), most, during) {
			w.Header().Set("Retry-After", "60")
			p.say(w, http.StatusTooManyRequests, "Please wait a moment", "We have had many requests from your connection. Please wait a minute and try again.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, mostFormBytes)
		if r.Method == http.MethodPost {
			if err := r.ParseForm(); err != nil {
				p.say(w, http.StatusBadRequest, "The form could not be read", "Please go back, check your answers and send it again.")
				return
			}
		}
		next(w, r)
	}
}

// sheet is what a page is drawn from.
type sheet struct {
	Title, Eyebrow, Lede                        string
	Facts                                       []string
	Version                                     string
	Script                                      bool
	Message, Problem, Said, Gone                string
	Action, Key, Stamp, Reference, Join         string
	Values                                      url.Values
	Districts, Posts, Grades, Qualifications    desk.Choices
	Internets, Levels, Answers, Scores, Details desk.Choices
	Unlisted, Open, Rate                        bool
}

// Get is a field as it was last sent.
func (s sheet) Get(name string) string { return s.Values.Get(name) }

// Is is whether a field holds a value.
func (s sheet) Is(name, value string) bool { return s.Values.Get(name) == value }

// Has is whether a field with several values holds one.
func (s sheet) Has(name, value string) bool { return slices.Contains(s.Values[name], value) }

func (p *Public) render(w http.ResponseWriter, status int, name string, x sheet) {
	x.Version = p.version
	loans.PageHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := p.pages.ExecuteTemplate(w, name, x); err != nil {
		p.logger.Error("teacher learning: drawing a public page", slog.String("page", name), slog.String("error", err.Error()))
	}
}

func (p *Public) say(w http.ResponseWriter, status int, title, message string) {
	p.render(w, status, "message", sheet{Title: title, Eyebrow: "Teacher online learning", Message: message})
}

func (p *Public) broken(w http.ResponseWriter, err error) {
	p.logger.Error("teacher learning: a public page failed", slog.String("error", err.Error()))
	p.say(w, http.StatusServiceUnavailable, "Something went wrong", "We could not do that just now, and nothing was sent. Please try again in a few minutes.")
}

func (p *Public) script(w http.ResponseWriter, _ *http.Request) {
	raw, err := webFiles.ReadFile("web/register.js")
	if err != nil {
		p.broken(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	_, _ = w.Write(raw)
}

// linked is the cohort a public link opens.
type linked struct {
	Link string
	cohort
	// Free is whether a place is left.
	Free bool
}

var errNoLink = errors.New("teacher learning: no such link")

func (p *Public) linked(ctx context.Context, code string) (linked, error) {
	c := p.desk.System(ctx)
	x := linked{}
	var id string
	if found, err := c.One(`SELECT id::text, cohort_id::text FROM teacher_learning.link WHERE code = $1 AND revoked_at IS NULL`, []any{code}, &x.Link, &id); err != nil {
		return x, err
	} else if !found {
		return x, errNoLink
	}
	list, err := desk.Rows[cohort](c, cohortSQL+`h.id = $1::uuid`, id)
	if err != nil {
		return x, err
	}
	if len(list) == 0 {
		return x, errNoLink
	}
	x.cohort = list[0]
	x.Free = true
	if x.Capacity > 0 {
		var taken int
		if _, err := c.One(`SELECT count(*)::int FROM teacher_learning.application WHERE cohort_id = $1::uuid AND status = 'approved'`, []any{x.ID}, &taken); err != nil {
			return x, err
		}
		x.Free = taken < x.Capacity
	}
	return x, nil
}

// open is a link's cohort while it takes registrations; otherwise it says
// why not, and answers false.
func (p *Public) open(w http.ResponseWriter, r *http.Request) (linked, bool) {
	x, err := p.linked(r.Context(), r.PathValue("code"))
	today := p.service.today()
	switch {
	case errors.Is(err, errNoLink):
		p.say(w, http.StatusNotFound, "This link does not work", "It may have been replaced. Ask whoever sent it for the new one.")
	case err != nil:
		p.broken(w, err)
	case x.Status != "open" || today.After(x.Closes):
		p.say(w, http.StatusGone, "Registration is closed", "Registration for "+x.Course+", "+x.Name+", is closed. Ask your Edify officer about the next cohort.")
	case today.Before(x.Opens):
		p.say(w, http.StatusOK, "Registration is not open yet", "Registration for "+x.Course+", "+x.Name+", opens on "+x.Opens.Format("2 January 2006")+".")
	default:
		return x, true
	}
	return x, false
}

func (p *Public) blank(ctx context.Context, x linked, code string, values url.Values) (sheet, error) {
	places := make([]place, 0, len(x.Countries))
	for _, id := range x.Countries {
		places = append(places, place{Country: countryRef(id)})
	}
	districts, err := districtsOf(p.desk.System(ctx), places)
	if err != nil {
		return sheet{}, err
	}
	key := values.Get("key")
	if !loans.FormKey(key) {
		if key, err = loans.NewIdempotencyKey(); err != nil {
			return sheet{}, err
		}
	}
	out := sheet{Title: "Register for " + x.Course, Eyebrow: "Teacher online learning", Lede: x.Name + ". Learning begins on " + x.Starts.Format("2 January 2006") + " and ends on " + x.Ends.Format("2 January 2006") + ".",
		Facts: []string{"About 3 minutes", "No Edify account needed", "Register by " + x.Closes.Format("2 January")}, Script: true, Action: RegisterPath + code, Key: key, Stamp: p.keys.FormStamp(p.service.Now()), Values: values,
		Districts: districts, Posts: Posts, Grades: Grades, Qualifications: Qualifications, Internets: Internets, Levels: Levels, Unlisted: x.Unlisted}
	if !x.Free {
		if x.Waitlist {
			out.Facts = append(out.Facts, "The cohort is full: you join its waiting list")
		} else {
			out.Problem = "This cohort is full."
		}
	}
	return out, nil
}

func (p *Public) form(w http.ResponseWriter, r *http.Request) {
	x, ok := p.open(w, r)
	if !ok {
		return
	}
	page, err := p.blank(r.Context(), x, r.PathValue("code"), url.Values{"post": {"teacher"}})
	if err != nil {
		p.broken(w, err)
		return
	}
	p.render(w, http.StatusOK, "register", page)
}

// schools offers the names of a district's schools as one is typed: the name
// and where it is, and nothing else Edify knows of it.
func (p *Public) schools(w http.ResponseWriter, r *http.Request) {
	x, err := p.linked(r.Context(), r.PathValue("code"))
	if errors.Is(err, errNoLink) {
		http.NotFound(w, r)
		return
	}
	out := []string{}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if err == nil && len([]rune(q)) >= 2 {
		list, lookErr := p.offered(p.desk.System(r.Context()), x.Countries, r.URL.Query().Get("district"), `AND s.name ILIKE $3 ORDER BY s.name ILIKE $4 DESC, s.name LIMIT `+strconv.Itoa(mostSchoolsOffered), like(q), strings.TrimPrefix(like(q), "%"))
		err = lookErr
		for _, s := range list {
			if words := s.words(list); !slices.Contains(out, words) {
				out = append(out, words)
			}
		}
	}
	if err != nil {
		p.logger.Error("teacher learning: offering schools", slog.String("error", err.Error()))
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, max-age=60")
	_ = json.NewEncoder(w).Encode(map[string][]string{"schools": out})
}

type offer struct{ ID, Name, Area string }

// words are a school's name, with where it is when another has the same name.
func (o offer) words(all []offer) string {
	n := 0
	for _, x := range all {
		if strings.EqualFold(x.Name, o.Name) {
			n++
		}
	}
	if n > 1 && o.Area != "" {
		return o.Name + " (" + o.Area + ")"
	}
	return o.Name
}

func (p *Public) offered(c *desk.Call, countries []string, district, more string, args ...any) ([]offer, error) {
	return desk.Rows[offer](c, `SELECT s.id, s.name, COALESCE(z.name, '') FROM school s LEFT JOIN sub_county z ON z.id = s.sub_county_id WHERE s.deleted_at IS NULL AND s.closed_at IS NULL AND s.district_id = $1 AND EXISTS (SELECT 1 FROM district d JOIN region r ON r.id = d.region_id JOIN country_registry.country_alias al ON al.alias = r.country WHERE d.id = s.district_id AND al.country_id::text = ANY($2)) `+more, append([]any{district, countries}, args...)...)
}

// chosen finds the school somebody typed or picked. A name that several
// schools of the district have, with nothing to tell them apart, comes back
// as one to look at: the teacher cannot know which record is theirs.
func (p *Public) chosen(c *desk.Call, countries []string, district, typed string) (id string, unsure *Unlisted, err error) {
	list, err := p.offered(c, countries, district, "ORDER BY s.name, s.id")
	if err != nil {
		return "", nil, err
	}
	plain := loans.NormalizeSchoolName(typed)
	for _, same := range []func(offer) bool{
		func(s offer) bool { return s.Area != "" && strings.EqualFold(s.Name+" ("+s.Area+")", typed) },
		func(s offer) bool { return strings.EqualFold(s.Name, typed) },
		func(s offer) bool { return loans.NormalizeSchoolName(s.Name) == plain },
	} {
		found := []offer{}
		for _, s := range list {
			if same(s) {
				found = append(found, s)
			}
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return found[0].ID, nil, nil
		}
		u := &Unlisted{Name: found[0].Name, Listed: true}
		if !slices.ContainsFunc(found, func(s offer) bool { return s.Area != found[0].Area }) {
			u.Area = found[0].Area
		}
		return "", u, nil
	}
	return "", nil, nil
}

func (p *Public) submit(w http.ResponseWriter, r *http.Request) {
	x, ok := p.open(w, r)
	if !ok {
		return
	}
	ctx, values := r.Context(), r.PostForm
	again := func(problem string) {
		page, err := p.blank(ctx, x, r.PathValue("code"), values)
		if err != nil {
			p.broken(w, err)
			return
		}
		page.Problem = problem
		p.render(w, http.StatusUnprocessableEntity, "register", page)
	}
	if strings.TrimSpace(values.Get("website")) != "" {
		again("We could not accept this form. Please reload the page and try again.")
		return
	}
	switch age, ok := p.keys.StampAge(values.Get("stamp"), p.service.Now()); {
	case !ok || age > formLasts:
		again("This form was open for too long. Please check your answers and send it again.")
		return
	case age < quickestForm:
		again("Please check your answers, then send it again.")
		return
	}
	if values.Get("consent") == "" {
		again("We can only register you if you agree that Edify keeps these details.")
		return
	}
	text := func(name string) string { return strings.TrimSpace(strings.ReplaceAll(values.Get(name), "\x00", "")) }
	c := p.desk.System(ctx)
	var made Registered
	err := c.InTx(func() error {
		e := Entry{Cohort: x.ID, Link: x.Link, Source: "public", Name: text("name"), Email: text("email"), Phone: text("phone"), Whatsapp: text("whatsapp"), District: text("district"), Post: text("post"), Subjects: strings.Split(text("subjects"), ","), Grades: values["grades"], Qualification: text("qualification"), Language: text("language"),
			Smartphone: values.Has("smartphone"), Computer: values.Has("computer"), Internet: text("internet"), Before: values.Has("before"), HasAccount: values.Has("account"), Needs: text("needs"), Consent: true, MayWrite: values.Has("write")}
		if key := values.Get("key"); loans.FormKey(key) {
			e.Key = key
		}
		if n, err := strconv.Atoi(text("experience")); err == nil {
			e.Experience = &n
		}
		// The district says which country the teacher is in.
		if found, err := c.One(`SELECT al.country_id::text FROM district d JOIN region r ON r.id = d.region_id JOIN country_registry.country_alias al ON al.alias = r.country WHERE d.id = $1 AND al.country_id::text = ANY($2) LIMIT 1`, []any{e.District, x.Countries}, &e.Country); err != nil {
			return err
		} else if !found {
			return desk.Refuse("Choose your district from the list.")
		}
		typed := cut(text("school"), 300)
		if typed == "" {
			return desk.Refuse("Give the name of your school.")
		}
		var err error
		if e.School, e.Unlisted, err = p.chosen(c, []string{e.Country}, e.District, typed); err != nil {
			return err
		}
		if e.School == "" && e.Unlisted == nil {
			e.Unlisted = &Unlisted{Name: typed, Area: text("area"), Level: text("level"), ContactName: text("contact_name"), ContactPhone: text("contact_phone")}
		}
		if made, err = p.service.Register(c, e); err != nil {
			return err
		}
		if made.Repeat {
			return desk.Refuse("You are registered for this cohort already, so there is nothing more to do. Ask whoever sent you this link if something should change.")
		}
		return nil
	})
	if words, said := desk.Said(err); said {
		again(words)
		return
	}
	if err != nil {
		p.broken(w, err)
		return
	}
	http.Redirect(w, r, "/learn/registered/"+p.service.token("registered", made.Application), http.StatusSeeOther)
}

// registered is the receipt: the reference, and nothing about the person.
func (p *Public) registered(w http.ResponseWriter, r *http.Request) {
	id, ok := p.service.applicationOf("registered", r.PathValue("token"))
	var reference, status, course, cohort string
	if ok {
		found, err := p.desk.System(r.Context()).One(`SELECT a.reference, a.status, k.name, h.name FROM teacher_learning.application a JOIN teacher_learning.cohort h ON h.id = a.cohort_id JOIN teacher_learning.course k ON k.id = h.course_id WHERE a.id = $1::uuid`, []any{id}, &reference, &status, &course, &cohort)
		if err != nil {
			p.broken(w, err)
			return
		}
		ok = found
	}
	if !ok {
		p.say(w, http.StatusNotFound, "This page is not here", "Check the link, or ask whoever sent it.")
		return
	}
	title, words := "You are registered", "Your registration for "+course+", "+cohort+", has arrived. Edify looks at it and tells you what was decided."
	if status == "waitlisted" {
		title, words = "You are on the waiting list", course+", "+cohort+", is full. You are on its waiting list, and we write to you if a place becomes free."
	}
	p.render(w, http.StatusOK, "done", sheet{Title: title, Eyebrow: "Teacher online learning", Message: words, Reference: reference})
}

func (p *Public) picture(w http.ResponseWriter, r *http.Request) {
	x, err := p.linked(r.Context(), r.PathValue("code"))
	if errors.Is(err, errNoLink) {
		http.NotFound(w, r)
		return
	}
	var body []byte
	if err == nil {
		body, err = loans.QR(p.service.BaseURL + RegisterPath + r.PathValue("code"))
	}
	if err != nil {
		p.broken(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Disposition", `inline; filename="register-`+strings.ToLower(x.Code)+`.png"`)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(body)
}

var scores = desk.Choices{{"5", "5, very"}, {"4", "4"}, {"3", "3"}, {"2", "2"}, {"1", "1, not at all"}}

func (p *Public) showInvitation(w http.ResponseWriter, status int, x meetings.Invitation, token, said, problem string) {
	now := p.service.Now()
	out := sheet{Title: x.Title, Eyebrow: "You are invited", Action: meetings.InvitationPath + token, Said: said, Problem: problem, Values: url.Values{"answer": {x.Answer}}, Scores: scores,
		Answers: desk.Choices{{"yes", "Yes, I will come"}, {"no", "No, I cannot"}, {"help", "I want to, but I need help to join"}}, Details: desk.Choices{{"When", x.When() + " (" + x.Clock() + ")"}}}
	if x.Rating != nil {
		out.Values.Set("rating", strconv.Itoa(*x.Rating))
	}
	for _, d := range [][2]string{{"Where", x.Venue}, {"Led by", x.Facilitator}, {"What it is for", x.Purpose}, {"Agenda", x.Agenda}, {"How to join", x.AccessNotes}, {"Questions", x.OwnerContact}} {
		if d[1] != "" {
			out.Details = append(out.Details, d)
		}
	}
	switch {
	case x.Status == meetings.Cancelled:
		out.Gone = "This meeting was cancelled."
	case x.Status == meetings.Completed:
		out.Gone = "This meeting is over."
		out.Rate = x.Attendance == "present" || x.Attendance == "partial"
	case x.Over().Before(now):
		out.Gone = "This meeting is over."
	default:
		out.Open, out.Join = true, x.Meeting.Link
	}
	p.render(w, status, "invitation", out)
}

func (p *Public) invited(w http.ResponseWriter, r *http.Request) (meetings.Invitation, *desk.Call, bool) {
	c := p.desk.System(r.Context())
	x, err := p.service.Meetings.Invited(c, c.Q, r.PathValue("token"))
	if errors.Is(err, meetings.ErrNone) {
		p.say(w, http.StatusNotFound, "This invitation does not work", "You may have been taken off the list, or the link was cut short. Ask whoever sent it.")
		return x, nil, false
	}
	if err != nil {
		p.broken(w, err)
		return x, nil, false
	}
	return x, c, true
}

func (p *Public) invitation(w http.ResponseWriter, r *http.Request) {
	if x, _, ok := p.invited(w, r); ok {
		p.showInvitation(w, http.StatusOK, x, r.PathValue("token"), "", "")
	}
}

func (p *Public) answer(w http.ResponseWriter, r *http.Request) {
	x, c, ok := p.invited(w, r)
	if !ok {
		return
	}
	token, said := r.PathValue("token"), ""
	err := c.InTx(func() error {
		var err error
		if r.PostForm.Has("rating") {
			n, wrong := strconv.Atoi(r.PostForm.Get("rating"))
			if wrong != nil {
				return desk.Refuse("Choose from 1 to 5.")
			}
			x, err = p.service.Meetings.Rate(c, token, n, r.PostForm.Get("comment"))
			said = "Thank you. We read every answer."
			return err
		}
		x, err = p.service.Meetings.Respond(c, token, r.PostForm.Get("answer"), r.PostForm.Get("note"))
		said = map[string]string{"yes": "Thank you. We look forward to seeing you.", "no": "Thank you for telling us.", "help": "Thank you. Somebody will help you join."}[x.Answer]
		return err
	})
	if words, refused := desk.Said(err); refused {
		p.showInvitation(w, http.StatusUnprocessableEntity, x, token, "", words)
		return
	}
	if err != nil {
		p.broken(w, err)
		return
	}
	p.showInvitation(w, http.StatusOK, x, token, said, "")
}

func (p *Public) calendar(w http.ResponseWriter, r *http.Request) {
	x, _, ok := p.invited(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="edify-meeting.ics"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(p.service.Meetings.Calendar(x, p.service.Now())))
}

// finished is a registration whose teacher completed the course.
func (p *Public) finished(w http.ResponseWriter, r *http.Request) (id, course string, ok bool) {
	id, ok = p.service.applicationOf("feedback", r.PathValue("token"))
	if ok {
		found, err := p.desk.System(r.Context()).One(`SELECT k.name FROM teacher_learning.application a JOIN teacher_learning.cohort h ON h.id = a.cohort_id JOIN teacher_learning.course k ON k.id = h.course_id WHERE a.id = $1::uuid AND a.completed_on IS NOT NULL`, []any{id}, &course)
		if err != nil {
			p.broken(w, err)
			return "", "", false
		}
		ok = found
	}
	if !ok {
		p.say(w, http.StatusNotFound, "This page is not here", "Check the link, or ask whoever sent it.")
	}
	return id, course, ok
}

func (p *Public) opinion(w http.ResponseWriter, r *http.Request) {
	if _, course, ok := p.finished(w, r); ok {
		p.render(w, http.StatusOK, "feedback", sheet{Title: "How was " + course + "?", Eyebrow: "Teacher online learning", Action: FeedbackPath + r.PathValue("token"), Scores: scores, Values: url.Values{}})
	}
}

func (p *Public) saveOpinion(w http.ResponseWriter, r *http.Request) {
	id, course, ok := p.finished(w, r)
	if !ok {
		return
	}
	useful, wrong := strconv.Atoi(r.PostForm.Get("useful"))
	confident, wrong2 := strconv.Atoi(r.PostForm.Get("confident"))
	if wrong != nil || wrong2 != nil || useful < 1 || useful > 5 || confident < 1 || confident > 5 {
		p.render(w, http.StatusUnprocessableEntity, "feedback", sheet{Title: "How was " + course + "?", Eyebrow: "Teacher online learning", Action: FeedbackPath + r.PathValue("token"), Scores: scores, Values: r.PostForm, Problem: "Please answer both questions from 1 to 5."})
		return
	}
	c := p.desk.System(r.Context())
	if err := c.InTx(func() error {
		_, err := c.Exec(`INSERT INTO teacher_learning.feedback AS g (application_id, useful, confident, comment, at) VALUES ($1::uuid, $2, $3, $4, $5) ON CONFLICT (application_id) DO UPDATE SET useful = EXCLUDED.useful, confident = EXCLUDED.confident, comment = EXCLUDED.comment, at = EXCLUDED.at`, id, useful, confident, cut(strings.TrimSpace(strings.ReplaceAll(r.PostForm.Get("comment"), "\x00", "")), 2000), c.Now)
		return err
	}); err != nil {
		p.broken(w, err)
		return
	}
	p.say(w, http.StatusOK, "Thank you", "Your answer helps Edify make "+course+" better for other teachers.")
}

// Sender sends what waits to be sent to teachers.
type Sender struct {
	Desk   *desk.Desk
	Mail   meetings.Mailer
	Text   meetings.Texter
	Logger *slog.Logger
	Now    func() time.Time
}

// mostTries is how often a message is tried before it has failed.
const mostTries = 6

// Run sends until ctx ends. ready says whether the tables are there.
func (s *Sender) Run(ctx context.Context, ready func(context.Context) error) {
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		if ready(ctx) == nil {
			if err := s.Once(ctx); err != nil && ctx.Err() == nil {
				s.Logger.Error("teacher learning: sending messages failed", slog.String("error", err.Error()))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Once sends what is due. A message is taken by one sender; that a provider
// took it is not that anybody got it, and is never called so.
func (s *Sender) Once(ctx context.Context) error {
	day := s.Desk.System(ctx)
	if err := day.InTx(func() error { return s.round(day) }); err != nil {
		return err
	}
	channels := []string{}
	if s.Mail != nil {
		channels = append(channels, "email")
	}
	if s.Text != nil {
		channels = append(channels, "sms")
	}
	if len(channels) == 0 {
		return nil
	}
	type message struct {
		ID, Channel, Subject, Body, Email, Phone string
		Tries                                    int
	}
	for {
		var batch []message
		c := s.Desk.System(ctx)
		// In the order they were written: "you have a place" comes before
		// "you finished".
		if err := c.InTx(func() (err error) {
			batch, err = desk.Rows[message](c, `WITH taken AS (UPDATE teacher_learning.message m SET tries = m.tries + 1, due_at = $1::timestamptz + interval '5 minutes' FROM teacher_learning.teacher t WHERE t.id = m.teacher_id AND m.id IN (SELECT id FROM teacher_learning.message WHERE state = 'waiting' AND due_at <= $1 AND channel = ANY($2) ORDER BY due_at LIMIT 50 FOR UPDATE SKIP LOCKED)
 RETURNING m.id::text, m.channel, m.subject, m.body, t.email, t.phone, m.tries, m.created_at)
 SELECT id, channel, subject, body, email, phone, tries FROM taken ORDER BY created_at, id`, s.Now(), channels)
			return err
		}); err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		for _, m := range batch {
			var ref string
			var sent error
			if m.Channel == "email" {
				ref, sent = s.Mail(ctx, m.Email, m.Subject, m.Body+"\n\nEdify")
			} else {
				ref, sent = s.Text(ctx, m.Phone, "Edify: "+m.Body)
			}
			state, problem, due := "accepted", "", s.Now()
			if sent != nil {
				state, problem, due = "waiting", cut(sent.Error(), 300), s.Now().Add(time.Duration(m.Tries*m.Tries)*time.Minute)
				if m.Tries >= mostTries {
					state = "failed"
				}
			}
			c := s.Desk.System(ctx)
			if err := c.InTx(func() error {
				_, err := c.Exec(`UPDATE teacher_learning.message SET state = $2::text, provider_ref = $3, problem = $4, due_at = $5, settled_at = CASE WHEN $2::text = 'waiting' THEN NULL ELSE $6::timestamptz END WHERE id = $1::uuid`, m.ID, state, cut(ref, 200), problem, due, s.Now())
				return err
			}); err != nil {
				return err
			}
		}
	}
}
