// Package desk is how a page's action becomes a Go save: a route (the web
// path the form posts to), the drawer it opens from and the save itself. The
// desk does what every existing view does around its service call — the
// page's gate, one transaction, the audit row with its stamps, the notices —
// so a route holds only its own rules and words.
package desk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/calendarpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/realtime"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workflowmsg"
)

// NoPage is the page gate's refusal.
const NoPage = "You do not have permission to open this."

const (
	tooLong      = "One of these is too long to save. Shorten it and try again."
	actingInRole = "This form is not available while you are acting in another role."

	stringTooLong = "22001"
)

// Refused is what the existing application refuses, in its words. Nothing
// was written.
type Refused struct {
	Message string
	// Drawer is the form drawn again with its errors, when the web draws it.
	Drawer *screensv1.PageDrawer
}

func (r *Refused) Error() string { return r.Message }

// Refuse is a refusal in these words.
func Refuse(format string, args ...any) error {
	if len(args) == 0 {
		return &Refused{Message: format}
	}
	return &Refused{Message: fmt.Sprintf(format, args...)}
}

// Querier reads and writes rows: the pool, or a save's transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Values is a form's values by name; a checklist's are joined by commas.
type Values map[string]string

// Text is a value, trimmed.
func (v Values) Text(name string) string { return strings.TrimSpace(v[name]) }

// On is whether a checkbox is ticked.
func (v Values) On(name string) bool {
	switch strings.ToLower(v.Text(name)) {
	case "", "0", "false", "off", "no":
		return false
	}
	return true
}

// List is a checklist's ticked values, in order, blanks dropped.
func (v Values) List(name string) []string {
	out := []string{}
	for _, x := range strings.Split(v[name], ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// Answer is a save's confirmation and where the web goes next.
type Answer struct{ Message, Redirect string }

// Call is one drawer's reading or one save.
type Call struct {
	context.Context
	Person auth.Principal
	Path   string
	// Args are the route's captured parts.
	Args   []string
	Query  url.Values
	Values Values
	Origin activities.Origin
	Now    time.Time
	Zone   *time.Location
	// Q is the save's transaction, or the pool for a drawer. Pool is the
	// pool in both: what must be read or written outside the save.
	Q    Querier
	Pool *pgxpool.Pool

	desk  *Desk
	tx    pgx.Tx
	cover map[string]any
	held  bool
	live  []string
	last  []func()
	after []func(context.Context)
	undo  []func(context.Context)
}

// Route is one path a page's action posts to, and the drawer at the same
// path when it has one.
type Route struct {
	// Path is the web path, a capture for each id: `/schools/([^/]+)/close`.
	Path string
	// Form is the page form's key, for a form on the page itself.
	Form string
	// Gate is the page the view is gated on when it is not the path's own:
	// empty reads the existing URL's gate (pageaccess). Open skips it, for a
	// path the existing application does not have.
	Gate string
	Open bool
	// Roles, when set, are the only roles the view lets in; Denied is what
	// it says to the others (NoPage when empty).
	Roles  []string
	Denied string
	Drawer func(*Call) (*screensv1.PageDrawer, error)
	Save   func(*Call) (Answer, error)
	// Own is a save that opens its own transactions (it calls another Go
	// save): Q is the pool.
	Own bool
}

type route struct {
	Route
	match *regexp.Regexp
}

// Desk answers the routes registered with it.
type Desk struct {
	Pool   *pgxpool.Pool
	Push   activities.NoticePush
	Live   activities.NoticePublisher
	Logger *slog.Logger
	Now    func() time.Time
	Zone   *time.Location

	routes    []route
	options   map[string]options
	dressings []dressing
}

// ErrPass is a route's answer for a record it does not take: the drawer or
// save the path has elsewhere in Go answers instead.
var ErrPass = errors.New("desk: another drawer answers this record")

// options answers a field's choices when another field changes.
type options struct {
	gate string
	read func(c *Call, value string) (Choices, error)
}

// Offer answers the choices a field reloads from a path, for whoever may
// open the gate's page.
func (d *Desk) Offer(path, gate string, read func(c *Call, value string) (Choices, error)) {
	if d.options == nil {
		d.options = map[string]options{}
	}
	d.options[path] = options{gate: gate, read: read}
}

// Options reads them. Served is false for a path nobody offers.
func (d *Desk) Options(ctx context.Context, p auth.Principal, path, value string) (Choices, bool, error) {
	o, ok := d.options[strings.TrimSuffix(path, "/")]
	if !ok {
		return nil, false, nil
	}
	c := d.call(ctx, p, path, nil, url.Values{})
	if err := d.admits(c, &route{Route: Route{Gate: o.gate}}); err != nil {
		return nil, true, err
	}
	list, err := o.read(c, value)
	return list, true, err
}

// Add registers routes; the first that matches answers.
func (d *Desk) Add(routes ...Route) *Desk {
	for _, r := range routes {
		d.routes = append(d.routes, route{Route: r, match: regexp.MustCompile(`^` + strings.TrimSuffix(r.Path, "/") + `/?$`)})
	}
	return d
}

func (d *Desk) find(path, form string, saving bool) (*route, []string) {
	for i := range d.routes {
		r := &d.routes[i]
		if r.Form != form || (saving && r.Save == nil) || (!saving && r.Drawer == nil) {
			continue
		}
		if m := r.match.FindStringSubmatch(path); m != nil {
			return r, m[1:]
		}
	}
	return nil, nil
}

// Changes is whether a path's drawer (or the page form named) sends a change:
// it has a save.
func (d *Desk) Changes(path, form string) bool {
	r, _ := d.find(path, form, true)
	return r != nil
}

// PageOf is the page a save is made under: its gate, for a route that names
// one, or "".
func (d *Desk) PageOf(path, form string) string {
	if r, _ := d.find(path, form, true); r != nil {
		return r.Gate
	}
	return ""
}

func (d *Desk) call(ctx context.Context, p auth.Principal, path string, args []string, query url.Values) *Call {
	return &Call{Context: ctx, Person: p, Path: path, Args: args, Query: query, Values: Values{}, Now: d.Now().UTC(), Zone: d.Zone,
		Q: d.Pool, Pool: d.Pool, desk: d}
}

// admits is the view's decorators.
func (d *Desk) admits(c *Call, r *route) error {
	if c.Person.InActingAppointment {
		return Refuse(actingInRole)
	}
	if !r.Open {
		link := r.Gate
		if link == "" {
			link = c.Path
		}
		opens, err := c.opens(link)
		if err != nil {
			return err
		}
		if !opens {
			return Refuse(NoPage)
		}
	}
	if len(r.Roles) > 0 && !Among(c.Person.ActiveRole, r.Roles...) {
		if r.Denied != "" {
			return &Refused{Message: r.Denied}
		}
		return Refuse(NoPage)
	}
	return nil
}

// Drawer reads a drawer. Served is false for a path no route answers.
func (d *Desk) Drawer(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.PageDrawer, bool, error) {
	r, args := d.find(path, "", false)
	if r == nil {
		return nil, false, nil
	}
	c := d.call(ctx, p, path, args, query)
	if err := d.admits(c, r); err != nil {
		return nil, true, err
	}
	drawn, err := r.Drawer(c)
	if errors.Is(err, ErrPass) {
		return nil, false, nil
	}
	return drawn, true, err
}

// Save makes the save at a path. Served is false for a path no route answers.
func (d *Desk) Save(ctx context.Context, p auth.Principal, path string, query url.Values, form string, values map[string]string,
	origin activities.Origin) (Answer, bool, error) {
	r, args := d.find(path, form, true)
	if r == nil {
		return Answer{}, false, nil
	}
	c := d.call(ctx, p, path, args, query)
	c.Origin = origin
	if values != nil {
		c.Values = values
	}
	if err := d.admits(c, r); err != nil {
		return Answer{}, true, err
	}
	answer, err := d.save(c, r)
	if errors.Is(err, ErrPass) {
		return Answer{}, false, nil
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == stringTooLong {
		err = Refuse(tooLong)
	}
	return answer, true, err
}

func (d *Desk) save(c *Call, r *route) (Answer, error) {
	if r.Own {
		return r.Save(c)
	}
	var answer Answer
	err := c.InTx(func() (err error) {
		answer, err = r.Save(c)
		return err
	})
	if err != nil {
		return Answer{}, err
	}
	return answer, nil
}

// InTx runs do in the save's one transaction, then tells the open pages of
// whoever was notified.
func (c *Call) InTx(do func() error) error {
	tx, err := c.Pool.BeginTx(c, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return fmt.Errorf("desk: opening the save: %w", err)
	}
	defer func() { _ = tx.Rollback(c) }()
	c.tx, c.Q, c.live, c.last, c.after, c.undo = tx, tx, nil, nil, nil, nil
	stands := false
	defer func() {
		if !stands {
			for _, f := range c.undo {
				f(context.WithoutCancel(c))
			}
		}
	}()
	defer func() { c.tx, c.Q = nil, c.Pool }()
	if err := do(); err != nil {
		return err
	}
	for _, f := range c.last {
		f()
	}
	if err := tx.Commit(c); err != nil {
		return fmt.Errorf("desk: committing the save: %w", err)
	}
	stands = true
	for _, who := range c.live {
		if c.desk.Live != nil {
			c.desk.Live.Publish(realtime.Event{Type: "notification.created", TargetUserID: who})
		}
	}
	for _, f := range c.after {
		f(c)
	}
	return nil
}

// BeforeCommit runs f last in the save's transaction, once everything else
// is written: the announcements an existing save makes on commit. They are
// best effort (Tells), so the save stands without them.
func (c *Call) BeforeCommit(f func()) { c.last = append(c.last, f) }

// AfterCommit runs f once the save has committed; what it does cannot undo it.
func (c *Call) AfterCommit(f func(context.Context)) { c.after = append(c.after, f) }

// Tx is the save's transaction, for another package's writer.
func (c *Call) Tx() pgx.Tx { return c.tx }

// Try runs do in a savepoint: what it wrote is undone when it fails, and the
// save goes on (the existing best-effort blocks).
func (c *Call) Try(do func() error) error {
	outer := c.tx
	sp, err := outer.Begin(c)
	if err != nil {
		return fmt.Errorf("desk: opening a savepoint: %w", err)
	}
	c.tx, c.Q = sp, sp
	err = do()
	c.tx, c.Q = outer, outer
	if err != nil {
		if undo := sp.Rollback(c); undo != nil {
			return errors.Join(err, undo)
		}
		return err
	}
	return sp.Commit(c)
}

// Logger is the desk's.
func (c *Call) Logger() *slog.Logger { return c.desk.Logger }

// May is whether the person's role holds a permission.
func (c *Call) May(permission string) bool { return rbac.Grants(c.Person.RoleKey(), permission) }

// Opens is whether this person's role opens a page.
func (c *Call) Opens(link string) bool {
	opens, err := c.opens(link)
	return err == nil && opens
}

func (c *Call) opens(link string) (bool, error) {
	member, err := partnerassigned.IsTeamMember(c, c.Pool, c.Person)
	return err == nil && pageaccess.CanOpen(c.Person.RoleKey(), member, link), err
}

// Is is whether the person works in one of these roles.
func (c *Call) Is(roles ...string) bool { return Among(c.Person.ActiveRole, roles...) }

// Among is whether a value is one of these.
func Among(v string, list ...string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Today is the day in Kampala.
func (c *Call) Today() time.Time {
	y, m, d := c.Now.In(c.Zone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// OpenDay refuses a coming public holiday. A day already gone is a record of
// what was done, which is not planning.
func (c *Call) OpenDay(d time.Time) error {
	if d.Before(c.Today()) {
		return nil
	}
	said, err := calendarpage.HolidayRefusal(c, c.Q, d, d)
	if err == nil && said != "" {
		err = Refuse("%s", said)
	}
	return err
}

// Exec runs a write and answers how many rows it touched.
func (c *Call) Exec(sql string, args ...any) (int64, error) {
	tag, err := c.Q.Exec(c, sql, args...)
	if err != nil {
		return 0, fmt.Errorf("desk: %s: %w", c.Path, err)
	}
	return tag.RowsAffected(), nil
}

// One scans one row; found is false when there is none.
func (c *Call) One(sql string, args []any, into ...any) (found bool, err error) {
	err = c.Q.QueryRow(c, sql, args...).Scan(into...)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("desk: %s: %w", c.Path, err)
	}
	return true, nil
}

// Rows collects a query's rows into a struct per row, by position.
func Rows[T any](c *Call, sql string, args ...any) ([]T, error) {
	rows, err := c.Q.Query(c, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("desk: %s: %w", c.Path, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if err != nil {
		return nil, fmt.Errorf("desk: %s: %w", c.Path, err)
	}
	return out, nil
}

// Column collects a query's only column.
func Column[T any](c *Call, sql string, args ...any) ([]T, error) {
	rows, err := c.Q.Query(c, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("desk: %s: %w", c.Path, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if err != nil {
		return nil, fmt.Errorf("desk: %s: %w", c.Path, err)
	}
	return out, nil
}

// Row is an audit row beyond the usual one. An empty Actor or Role is the
// person's; None writes neither.
type Row struct {
	Action, Kind, ID string
	Actor, Role      string
	// NoRole writes no role: a service whose log() call names none.
	NoRole bool
	// System writes no actor: the platform's own row.
	System  bool
	Failed  bool
	Reason  string
	Payload map[string]any
}

// Audit appends the save's row, with its payload stamped as log() does.
func (c *Call) Audit(action, kind, id string, payload map[string]any) error {
	return c.AuditRow(Row{Action: action, Kind: kind, ID: id, Payload: payload})
}

// AuditRow appends a row in the save's transaction.
func (c *Call) AuditRow(r Row) error {
	if r.Actor == "" && !r.System {
		r.Actor = c.Person.UserID
	}
	if r.Role == "" && !r.NoRole {
		r.Role = c.Person.ActiveRole
	}
	if !c.held && !r.System {
		cover, err := audit.CoverageStamp(c, c.Q, r.Actor, c.Now)
		if err != nil {
			return err
		}
		c.cover, c.held = cover, true
	}
	cover := c.cover
	if r.System {
		cover = nil
	}
	e := audit.Entry{Action: r.Action, SubjectKind: audit.Text(r.Kind), SubjectID: orNull(r.ID), ActorID: orNull(r.Actor),
		ActorRole: orNull(r.Role), Success: !r.Failed, Reason: orNull(r.Reason),
		IPAddress: audit.Text(c.Origin.IP), UserAgent: audit.Text(c.Origin.UserAgent), CorrelationID: audit.Text(c.Origin.CorrelationID)}
	payload, _ := plain(r.Payload).(map[string]any)
	if stamped := audit.WithStamps(payload, cover); stamped != nil {
		e.Payload = stamped
	}
	_, err := audit.Append(c, c.tx, e, c.Now)
	return err
}

// plain is a payload in the types the audit chain hashes: lists of any kind as
// []any.
func plain(v any) any {
	switch v := v.(type) {
	case map[string]any:
		if v == nil {
			return v
		}
		out := make(map[string]any, len(v))
		for k, x := range v {
			out[k] = plain(x)
		}
		return out
	case []string:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = x
		}
		return out
	case []map[string]any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = plain(x)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = plain(x)
		}
		return out
	}
	return v
}

// AuditAlone appends a row in a transaction of its own: a refusal the view
// records, which must stay when the save it refused is undone.
func (c *Call) AuditAlone(r Row) error {
	alone := *c
	return alone.InTx(func() error { return alone.AuditRow(r) })
}

func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Notify is WorkflowNotificationService.trigger in the save's transaction.
func (c *Call) Notify(contextID string, n activities.Notice, to ...activities.NoticeTo) error {
	if len(to) == 0 {
		return nil
	}
	if _, err := activities.NotifyInTxFrom(c, c.tx, c.desk.Push, c.desk.Logger, c.Now, contextID, c.Origin, n, to); err != nil {
		return err
	}
	for _, t := range to {
		c.live = append(c.live, t.UserID)
	}
	return nil
}

// Tell is notify_from_person: a notice one person sends another. New is
// whether the person had none of its kind.
func (c *Call) Tell(n activities.PersonNotice) (id string, isNew bool, err error) {
	id, isNew, err = activities.NotifyFromPerson(c, c.tx, c.desk.Push, c.Now, n)
	if errors.Is(err, activities.ErrPhoneCopy) {
		c.desk.Logger.WarnContext(c, "the notice's phone copy was not queued", slog.String("notice", id), slog.String("error", err.Error()))
		err = nil
	}
	if err == nil {
		c.live = append(c.live, n.Recipient)
	}
	return id, isNew, err
}

// Settle is resolve_condition: the notices asking for this are answered.
func (c *Call) Settle(event, kind, id string) error {
	_, err := c.Exec(`SELECT gateway_notifications.resolve_condition($1, $2, $3, $4)`, event, kind, id, c.Now)
	return err
}

// SettleFor is resolve_condition for one person's own notices.
func (c *Call) SettleFor(event, kind, id, userID string) error {
	_, err := c.Exec(`SELECT gateway_notifications.resolve_condition_for($1, $2, $3, $4, $5)`, event, kind, id, userID, c.Now)
	return err
}

// Message is workflow_message: the system's thread about a record. The
// platform wrote it unless sender names a person.
func (c *Call) Message(m workflowmsg.Message) {
	c.live = append(c.live, workflowmsg.Post(c, c.tx, c.desk.Push, c.desk.Logger, c.Now, m)...)
}

// Holders are a role's active holders, newest account first; a country
// narrows them to its staff.
func (c *Call) Holders(role, country string) ([]string, error) {
	return Column[string](c, `SELECT u.id FROM "user" u WHERE u.roles @> ARRAY[$1::varchar] AND u.status = 'active' AND u.deleted_at IS NULL
  AND ($2 = '' OR EXISTS (SELECT 1 FROM staff_profile sp WHERE sp.user_id = u.id AND sp.country = $2)) ORDER BY u.created_at DESC`,
		role, country)
}

// RoleRecipients is role_recipients: everyone who holds a role, whichever
// they are working in now, but one; a country narrows them to its staff.
func (c *Call) RoleRecipients(role, except, country string) ([]string, error) {
	return Column[string](c, `SELECT u.id FROM "user" u WHERE u.roles @> ARRAY[$1::varchar] AND u.is_active AND u.deleted_at IS NULL AND u.id <> $2
  AND ($3 = '' OR EXISTS (SELECT 1 FROM staff_profile sp WHERE sp.user_id = u.id AND sp.country = $3)) ORDER BY u.created_at DESC`,
		role, except, country)
}

// Nudge is notify_role_queue: every holder of a role told that a record
// waits on their queue, the record's thread, and its audit row.
type Nudge struct {
	Role, Subject, Body, Kind, ID, Event, Route, Action, Priority string
	// Sender is the person asking; empty for the platform itself.
	Sender, SenderRole string
}

// NudgeQueue sends it, and answers how many were told: none is the
// existing refusal's to word.
func (c *Call) NudgeQueue(n Nudge) (int, error) {
	country := ""
	if n.Role == rbac.ImpactAssessment && n.Sender != "" {
		if _, err := c.One(`SELECT TRIM(COALESCE(country, '')) FROM staff_profile WHERE user_id = $1`, []any{n.Sender}, &country); err != nil {
			return 0, err
		}
	}
	holders, err := c.Holders(n.Role, country)
	if err != nil || len(holders) == 0 {
		return 0, err
	}
	for _, id := range holders {
		if _, _, err := c.Tell(activities.PersonNotice{Recipient: id, ContextType: n.Kind, ContextID: n.ID, Event: n.Event, Sender: n.Sender,
			Fields: map[string]any{"recipient_role": n.Role, "title": n.Subject, "body": n.Body, "category": "planning",
				"target_route": n.Route, "action_label": n.Action, "action_required": true, "priority": n.Priority,
				"status": "unread", "read_at": nil}}); err != nil {
			return 0, err
		}
	}
	c.Message(workflowmsg.Message{ContextType: n.Kind, ContextID: n.ID, Label: workflowmsg.FallbackLabel(n.Kind, n.ID), Subject: n.Subject,
		Body: n.Body, Recipients: holders, Category: "planning", Priority: n.Priority, Sender: n.Sender})
	row := Row{Action: "oversight.role_queue_nudged", Kind: n.Kind, ID: n.ID, Actor: n.Sender, Role: n.SenderRole, NoRole: n.Sender == "",
		System: n.Sender == "", Payload: map[string]any{"role": n.Role, "event": n.Event, "recipients": len(holders)}}
	return len(holders), c.AuditRow(row)
}

// Pairs collects a two-column query as choices.
func (c *Call) Pairs(sql string, args ...any) (Choices, error) {
	rows, err := c.Q.Query(c, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("desk: %s: %w", c.Path, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p [2]string, err error) {
		err = row.Scan(&p[0], &p[1])
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("desk: %s: %w", c.Path, err)
	}
	return out, nil
}

// Said is a refusal's own words; ok is false for any other error.
func Said(err error) (words string, ok bool) {
	var r *Refused
	if errors.As(err, &r) {
		return r.Message, true
	}
	return "", false
}

// IfUndone runs f when the save does not commit: what it did outside the
// database (a kept file) is taken back.
func (c *Call) IfUndone(f func(context.Context)) { c.undo = append(c.undo, f) }

// Files is where private uploads are kept (privatestore.Store).
type Files interface {
	Put(ctx context.Context, ns, name string, body []byte, contentType string) error
	Get(ctx context.Context, ns, name string) ([]byte, error)
	Delete(ctx context.Context, ns, name string) error
}

// KeepFile copies a sent file from the staging namespace into a domain's
// own: gone again if the save fails, and the staged copy removed once it
// stands.
func KeepFile(c *Call, files Files, from, to, name, contentType string) error {
	body, err := files.Get(c, from, name)
	if err != nil {
		return fmt.Errorf("desk: reading the sent file: %w", err)
	}
	if err := files.Put(c, to, name, body, contentType); err != nil {
		return fmt.Errorf("desk: keeping the file: %w", err)
	}
	c.IfUndone(func(ctx context.Context) { _ = files.Delete(ctx, to, name) })
	c.AfterCommit(func(ctx context.Context) {
		if err := files.Delete(ctx, from, name); err != nil {
			c.desk.Logger.WarnContext(ctx, "the staged copy of a file was not removed", slog.String("error", err.Error()))
		}
	})
	return nil
}

// Push queues a notice's phone copies, for a save that sends its own.
func (c *Call) Push() activities.NoticePush { return c.desk.Push }

// Reached adds people another package's send told, so their open pages are
// told once the save is kept.
func (c *Call) Reached(people ...string) { c.live = append(c.live, people...) }

// System is a call no person makes: the platform's own scheduled work.
func (d *Desk) System(ctx context.Context) *Call {
	return d.call(ctx, auth.Principal{}, "", nil, url.Values{})
}
