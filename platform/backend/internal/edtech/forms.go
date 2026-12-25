package edtech

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// A form is described once: its fields are drawn from the description, and
// what is sent back is checked against the same one. The rights to it are
// decided where it is described, so opening and saving ask the same.

// in is one field.
type in struct {
	name, label, kind, value, help, place string
	// row puts the field beside the others of the same row, under its words.
	row  string
	must bool
	// long is the most characters of a text, 255 when not said.
	long        int
	least, most float64
	pick        desk.Choices
	blank       string
	// past refuses a day after today, ahead one before it.
	past, ahead bool
}

// sheet is one form, as it stands for the person asking.
type sheet struct {
	title, sub, submit string
	in                 []in
	above              []*desk.Item
	// about is the record the form is about.
	about any
}

// call is a request with who asks it.
type call struct {
	*desk.Call
	who *reader
	s   *Service
	// saving is whether the form was sent, rather than opened.
	saving bool
	sent   map[string]string
}

// act is one form and its save.
type act struct {
	path string
	form func(*call) (*sheet, error)
	save func(*call, *sheet) (desk.Answer, error)
}

const formKey = "form_key"

// closed is what a person who may not is told: nothing about the record.
func closed() error { return desk.Refuse("This is not open to you, or it is no longer there.") }

func (s *Service) route(a act) desk.Route {
	begin := func(c *desk.Call, saving bool) (*call, error) {
		who, err := open(c, c.Q, c.Person, c.Today())
		return &call{Call: c, who: who, s: s, saving: saving, sent: map[string]string{}}, err
	}
	return desk.Route{Path: Root + a.path, Open: true,
		Drawer: func(c *desk.Call) (*screensv1.PageDrawer, error) {
			x, err := begin(c, false)
			if err != nil {
				return nil, err
			}
			f, err := a.form(x)
			if err != nil {
				return nil, err
			}
			return f.drawer(cuid.New()), nil
		},
		Save: func(c *desk.Call) (desk.Answer, error) {
			// The same form sent twice, by a second press or a phone that
			// found its signal again, makes one record.
			if key := c.Values.Text(formKey); key != "" {
				n, err := c.Exec(`INSERT INTO edtech.sent_form (form_key, user_id, path, at) VALUES ($1, $2, $3, $4) ON CONFLICT (form_key) DO NOTHING`, short(key, 64), c.Person.UserID, short(c.Path, 400), c.Now)
				if err != nil {
					return desk.Answer{}, err
				}
				if n == 0 {
					return desk.Answer{Message: "This was saved already."}, nil
				}
			}
			x, err := begin(c, true)
			if err != nil {
				return desk.Answer{}, err
			}
			f, err := a.form(x)
			if err != nil {
				return desk.Answer{}, err
			}
			if err := x.read(f); err != nil {
				return desk.Answer{}, err
			}
			// The figures are kept for a minute: a save shows at once.
			c.AfterCommit(func(context.Context) { s.region.Forget() })
			return a.save(x, f)
		}}
}

// drawer draws the form; key is what tells two sends of it apart.
func (f *sheet) drawer(key string) *screensv1.PageDrawer {
	items := append([]*desk.Item{desk.Field(&desk.F{Kind: "hidden", Name: formKey, Value: key})}, f.above...)
	for _, i := range f.in {
		items = append(items, i.draw())
	}
	return desk.Form(f.title, f.sub, f.submit, items...)
}

// headingLine is a heading between the fields: nothing is read from it.
const headingLine = "heading"

func (i in) draw() *desk.Item {
	if i.kind == headingLine {
		return desk.Heading(i.label)
	}
	f := &desk.F{Name: i.name, Label: i.label, Kind: i.kind, Value: i.value, Required: i.must, Help: i.help, Placeholder: i.place, Row: i.row}
	switch i.kind {
	case "":
		f.Kind = "text"
		most := int32(i.limit())
		f.MaxLength = &most
	case "textarea":
		most := int32(i.limit())
		f.MaxLength = &most
	case "number":
		least := i.least
		f.Min = &least
		if i.most > 0 {
			most := i.most
			f.Max = &most
		}
		step := 1.0
		if i.long < 0 {
			step = 0.1
		}
		f.Step = &step
	case "select":
		f.Options = i.pick.Options(i.blank)
	case "checklist":
		f.Options = i.pick.Options("")
	case "file":
		f.FilePurpose = "document"
	case "photo":
		f.Kind = "file"
	}
	return desk.Field(f)
}

// words name the field in a refusal.
func (i in) words() string {
	if i.row != "" {
		return i.row + ", " + lower1(i.label)
	}
	return lower1(i.label)
}

func (i in) limit() int {
	if i.long > 0 {
		return i.long
	}
	if i.kind == "textarea" {
		return 4000
	}
	return 255
}

// read checks what was sent against the form's fields.
func (c *call) read(f *sheet) error {
	for _, i := range f.in {
		if i.kind == headingLine {
			continue
		}
		if i.kind == "file" || i.kind == "photo" {
			if i.must && c.Values.Text(i.name) == "" {
				return desk.Refuse("Attach the file: %s.", i.words())
			}
			continue
		}
		if i.kind == "checklist" {
			for _, x := range c.Values.List(i.name) {
				if !i.pick.Has(x) {
					return desk.Refuse("Choose from the list: %s.", i.words())
				}
			}
			if i.must && len(c.Values.List(i.name)) == 0 {
				return desk.Refuse("Tick at least one: %s.", i.words())
			}
			continue
		}
		if i.kind == "checkbox" {
			if i.must && !c.Values.On(i.name) {
				return desk.Refuse("Tick this first: %s.", i.words())
			}
			continue
		}
		v := c.Values.Text(i.name)
		if v == "" {
			if i.must {
				return desk.Refuse("Fill this in: %s.", i.words())
			}
			continue
		}
		switch i.kind {
		case "select":
			if !i.pick.Has(v) {
				return desk.Refuse("Choose from the list: %s.", i.words())
			}
		case "date":
			d, ok := desk.ISODay(v)
			if !ok {
				return desk.Refuse("Give a day: %s.", i.words())
			}
			if i.past && d.After(c.Today()) {
				return desk.Refuse("This day has not come yet: %s.", i.words())
			}
			if i.ahead && d.Before(c.Today()) {
				return desk.Refuse("Choose a day from today on: %s.", i.words())
			}
		case "number":
			v = strings.ReplaceAll(v, ",", "")
			n, err := strconv.ParseFloat(v, 64)
			if err != nil || n != n || i.long >= 0 && n != float64(int64(n)) {
				return desk.Refuse("Give a whole number: %s.", i.words())
			}
			if n < i.least || i.most > 0 && n > i.most || n > 1e15 {
				if i.most > 0 {
					return desk.Refuse("Give a number from %s to %s: %s.", trimmed(i.least), trimmed(i.most), i.words())
				}
				return desk.Refuse("Give a number of %s or more: %s.", trimmed(i.least), i.words())
			}
		default:
			if len([]rune(v)) > i.limit() {
				return desk.Refuse("Keep this under %d characters: %s.", i.limit(), i.words())
			}
		}
		c.sent[i.name] = v
	}
	return nil
}

func (c *call) text(name string) string { return c.sent[name] }

func (c *call) whole(name string) int64 {
	n, _ := strconv.ParseFloat(c.sent[name], 64)
	return int64(n)
}

// maybe is a number, or nothing when the field was left empty.
func (c *call) maybe(name string) *int64 {
	if c.sent[name] == "" {
		return nil
	}
	n := c.whole(name)
	return &n
}

func (c *call) day(name string) *time.Time {
	d, ok := desk.ISODay(c.sent[name])
	if !ok {
		return nil
	}
	return &d
}

// lock ends a query that a save reads what it changes with.
func (c *call) lock(of string) string {
	if c.saving {
		return " FOR UPDATE OF " + of
	}
	return ""
}

// FileNamespace is where the EdTech files are kept.
const FileNamespace = "edtech-files"

// keep keeps a sent file; both names are empty when none was.
func (c *call) keep(name string) (stored, original string, err error) {
	sent := c.Values.Text(name)
	if sent == "" {
		return "", "", nil
	}
	if c.s.Files == nil {
		return "", "", desk.Refuse("Files cannot be kept here yet. Save without one.")
	}
	file, err := evidence.Take(c, c.Tx(), sent, c.Person.UserID, c.Now)
	var gone *evidence.Refusal
	if errors.As(err, &gone) {
		return "", "", desk.Refuse("%s", gone.Message)
	}
	if err != nil {
		return "", "", err
	}
	return file.Stored, short(file.Name, 255), desk.KeepFile(c.Call, c.s.Files, evidence.Namespace, FileNamespace, file.Stored, file.MIME)
}

// decide keeps a decision on a record, for good.
func (c *call) decide(kind, id, stage, decision, note string) error {
	_, err := c.Exec(`INSERT INTO edtech.decision (subject_kind, subject_id, stage, decision, note, by_user_id, by_role, at) VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8)`,
		kind, id, stage, decision, note, c.Person.UserID, c.Person.ActiveRole, c.Now)
	return err
}

// says tells people about a record of these pages: kind names its page
// (desk.LinkFor).
func (c *call) says(kind, id, title, body, priority string, to ...string) {
	to = slices.DeleteFunc(slices.Clone(to), func(u string) bool { return u == c.Person.UserID || u == "" })
	if len(to) == 0 {
		return
	}
	if len(id) == 36 {
		id = orgstructure.ShortID(id)
	}
	c.Tells(desk.Notice{Event: "edtech." + kind, Category: "planning", Priority: priority, Title: title, Body: short(body, 480), Kind: "edtech_" + kind, ID: id, Sender: c.Person.UserID}, to...)
}

// tell tells an office.
func (c *call) tell(o office, region, kind, id, title, body, priority string) error {
	to, err := c.who.holders(c, o, region)
	if err != nil {
		return err
	}
	c.says(kind, id, title, body, priority, to...)
	return nil
}

func done(message string, back ...string) desk.Answer {
	a := desk.Answer{Message: message}
	if len(back) > 0 {
		a.Redirect = back[0]
	}
	return a
}

func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func lower1(s string) string {
	if len(s) > 1 && s[1] >= 'a' && s[1] <= 'z' {
		return strings.ToLower(s[:1]) + s[1:]
	}
	return s
}

func trimmed(n float64) string { return desk.Thousands(int64(n)) }

func iso(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

func number(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

func onFile(n *int64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatInt(*n, 10)
}

func dayWords(t time.Time) string { return t.Format("2 Jan 2006") }

func countryChoices(list []place) desk.Choices {
	out := desk.Choices{}
	for _, p := range list {
		out = append(out, [2]string{p.ID, p.Name})
	}
	return out
}

func idsOf(list []place) []string {
	out := make([]string, len(list))
	for i, p := range list {
		out[i] = p.ID
	}
	return out
}

func countriesOf(list []place) []orgstructure.Country {
	out := make([]orgstructure.Country, len(list))
	for i, p := range list {
		out[i] = p.Country
	}
	return out
}

// currencies are the registry's own for some countries, and the dollar.
func (c *call) currencies(countries ...string) (desk.Choices, error) {
	list, err := desk.Column[string](c.Call, `SELECT DISTINCT v.currency_code::text FROM (SELECT DISTINCT ON (country_id) currency_code FROM country_registry.country_config_version
 WHERE country_id::text = ANY($1) AND effective_from <= current_date ORDER BY country_id, effective_from DESC) v ORDER BY 1`, countries)
	out := desk.Choices{}
	for _, x := range append(list, "USD") {
		if !out.Has(x) {
			out = append(out, [2]string{x, x})
		}
	}
	return out, err
}

func fail(what string, err error) error { return fmt.Errorf("edtech: %s: %w", what, err) }
