package messaging

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusterpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workplan"
)

// Limits a message is written within (messaging.services.send and reply).
const (
	MaxSubject = 255
	MaxBody    = 50_000
	MaxFiles   = 5
	// recordsShown is how many records the picker offers for one search.
	recordsShown = 12
	// recordsRead is how many matches it reads to find them: a record the
	// person may not open is left out.
	recordsRead = 120
)

// Refusal is why a message was not sent, in the page's words.
type Refusal struct{ Message string }

func (r *Refusal) Error() string { return r.Message }

func refuse(format string, args ...any) error { return &Refusal{Message: fmt.Sprintf(format, args...)} }

// Composer writes for one person: which records they may write about, to
// whom, and what the page says of each.
type Composer struct{ gate *gate }

// NewComposer returns p's composer over db.
func NewComposer(db schooldirectory.Querier, p auth.Principal, now time.Time) *Composer {
	return &Composer{gate: newGate(db, p, now)}
}

// Tabs are the kinds of record the picker offers, in its order.
func Tabs() [][2]string { return slices.Clone(rules.ContextTabs) }

// TypeLabel is a kind of record's name; empty for one nobody defined.
func TypeLabel(contextType string) string { return contextLabel(contextType) }

// NamesOwnRecord is whether a kind of record is written in rather than
// picked: a workflow stage, which has no record of its own.
func NamesOwnRecord(contextType string) bool {
	_, stage := rules.StageContexts[contextType]
	return stage
}

// Categories are the ones the person's role chooses from.
func (c *Composer) Categories() []string {
	if list, ok := rules.RoleCategories[slug(c.gate.p.ActiveRole)]; ok {
		return list
	}
	return rules.RoleCategories[slugAdmin]
}

// PriorityOf is a new message's priority by its category.
func PriorityOf(category string) string {
	if in(rules.HighPriorityCategories, category) {
		return "high"
	}
	return "normal"
}

// MayWriteAbout is can_access_context for the person.
func (c *Composer) MayWriteAbout(ctx context.Context, contextType, contextID string) (bool, error) {
	return c.gate.allows(ctx, contextType, contextID)
}

// Label is resolve_context_label: the record's name, or its kind and id.
func (c *Composer) Label(ctx context.Context, contextType, contextID string) (string, error) {
	rec, err := resolve(ctx, c.gate.db, contextType, contextID)
	if err != nil {
		return "", err
	}
	if rec.kind != kindNone {
		return rec.label, nil
	}
	switch {
	case contextType == "schedule":
		contextType = "school"
	case in(rules.ActivityContexts, contextType) || contextType == "field_debrief":
		return "Activity " + contextID, nil
	case contextType == "accountant_disbursement":
		contextType = "fund_request"
	case contextType == "partner_assignment":
		return "Partner Assignment " + contextID, nil
	}
	kind := contextLabel(contextType)
	if kind == "" {
		kind = contextType
	}
	return kind + " " + contextID, nil
}

// Record is one record the picker offers.
type Record struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Meta   string `json:"meta"`
	Status string `json:"status"`
}

// sameCountry is whether the account %[1]s works in a country the person
// $1 does; someone in no country's register reads every account, as before
// there was one.
const sameCountry = `(NOT EXISTS (SELECT 1 FROM country_registry.country_membership cm WHERE cm.user_id = $1 AND cm.revoked_at IS NULL AND cm.effective_until IS NULL)
  OR EXISTS (SELECT 1 FROM country_registry.country_membership mine JOIN country_registry.country_membership theirs
      ON theirs.country_id = mine.country_id AND theirs.user_id = %[1]s AND theirs.revoked_at IS NULL AND theirs.effective_until IS NULL
     WHERE mine.user_id = $1 AND mine.revoked_at IS NULL AND mine.effective_until IS NULL))`

// Records are search_context_records: the records of one kind the person may
// write about whose name holds words, newest first where they have a date.
func (c *Composer) Records(ctx context.Context, contextType, words string) ([]Record, error) {
	g := c.gate
	args := []any{g.p.UserID, "%" + likeText(strings.TrimSpace(words)) + "%"}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	role := slug(g.p.ActiveRole)
	var statement string
	switch contextType {
	case "schedule", "school":
		scope, err := g.readerScope(ctx)
		if err != nil {
			return nil, err
		}
		statement = `SELECT COALESCE(NULLIF(s.school_id, ''), s.id), s.name, COALESCE('School ID ' || NULLIF(s.school_id, '') || ' · ', '') || COALESCE(d.name, '—'), COALESCE(NULLIF(s.planning_readiness, ''), 'pending')
 FROM school s LEFT JOIN district d ON d.id = s.district_id WHERE $1 <> '' AND s.name ILIKE $2 AND ` + schooldirectory.ReadScope(scope, arg) + ` ORDER BY s.name, s.id`
	case "cluster":
		scope, err := g.readerScope(ctx)
		if err != nil {
			return nil, err
		}
		mine, err := clusterpage.ScopedClusters(ctx, g.db, scope, false, arg)
		if err != nil {
			return nil, err
		}
		statement = `SELECT c.id, c.name, 'Cluster', c.status FROM cluster c WHERE $1 <> '' AND c.deleted_at IS NULL AND c.name ILIKE $2 AND ` + mine + ` ORDER BY c.name, c.id`
	case "field_debrief", "activity":
		mine := "TRUE"
		switch role {
		case slugCCEO:
			mine = "a.responsible_staff_id IN ($1, " + arg(g.p.StaffProfileID) + ")"
		case slugPartner:
			partners, err := partnerassigned.PartnerIDs(ctx, g.db, g.p)
			if err != nil {
				return nil, err
			}
			mine = "a.assigned_partner_id = ANY(" + arg(partners) + ")"
		}
		statement = `SELECT a.id, a.activity_type, COALESCE(s.name, cl.name, '—') || COALESCE(' · ' || a.planned_date, ''), COALESCE(a.status, '')
 FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id
WHERE $1 <> '' AND a.deleted_at IS NULL AND (s.name ILIKE $2 OR cl.name ILIKE $2 OR replace(a.activity_type, '_', ' ') ILIKE $2) AND ` + mine + ` ORDER BY a.created_at DESC, a.id`
	case "fund_request":
		statement = `SELECT w.id, COALESCE(u.name || ', w', 'W') || 'eek of ' || w.week_start_date, '` + homecountry.Currency + ` ' || trim(to_char(w.total_amount, '999,999,999,999,990')), w.status
 FROM weekly_fund_request w LEFT JOIN "user" u ON u.id = w.responsible_user
WHERE (COALESCE(u.name, '') ILIKE $2 OR w.week_start_date::text ILIKE $2) AND (w.responsible_user = $1 OR ` + fmt.Sprintf(sameCountry, "w.responsible_user") + `) ORDER BY w.week_start_date DESC, w.id`
	case "leave":
		// Never the kind of leave: a medical or family matter no picker shows.
		statement = `SELECT l.id, u.name || ' — leave request', l.start_date || ' → ' || l.end_date, l.status
 FROM leave l JOIN staff_profile sp ON sp.id = l.staff_id JOIN "user" u ON u.id = sp.user_id
WHERE u.name ILIKE $2 AND (u.id = $1 OR ` + fmt.Sprintf(sameCountry, "u.id") + `) ORDER BY l.created_at DESC, l.id`
	case "project":
		scope, err := g.readerScope(ctx)
		if err != nil {
			return nil, err
		}
		list, err := workplan.ScopedProjects(ctx, g.db, g.p, scope)
		if err != nil {
			return nil, err
		}
		out := []Record{}
		if _, decided := roleGate(role, contextType); decided && role != slugAdmin {
			return out, nil
		}
		for _, pr := range list {
			if len(out) < recordsShown && strings.Contains(strings.ToLower(pr[1]), strings.ToLower(strings.TrimSpace(words))) {
				out = append(out, Record{ID: pr[0], Title: pr[1], Meta: "Project"})
			}
		}
		return out, nil
	case "partner_assignment":
		statement = `SELECT pa.id, ` + handoverLabel + `, COALESCE(NULLIF(pa.expected_activity_type, ''), 'Assignment'), pa.status
 FROM partner_assignment pa LEFT JOIN partner p ON p.id = pa.partner_id LEFT JOIN school s ON s.id = pa.school_id LEFT JOIN cluster cl ON cl.id = pa.cluster_id
WHERE $1 <> '' AND (s.name ILIKE $2 OR cl.name ILIKE $2 OR p.name ILIKE $2) ORDER BY pa.created_at DESC, pa.id`
	default:
		return []Record{}, nil
	}
	rows, err := g.db.Query(ctx, statement+fmt.Sprintf(" LIMIT %d", recordsRead), args...)
	if err != nil {
		return nil, fmt.Errorf("messaging: reading the records to write about: %w", err)
	}
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Record, error) {
		var r Record
		err := row.Scan(&r.ID, &r.Title, &r.Meta, &r.Status)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("messaging: reading the records to write about: %w", err)
	}
	out := []Record{}
	for _, r := range found {
		if len(out) == recordsShown {
			break
		}
		may, err := g.allows(ctx, contextType, r.ID)
		if err != nil {
			return nil, err
		}
		if !may {
			continue
		}
		if contextType == "activity" || contextType == "field_debrief" {
			r.Title = myplan.TitleWords(r.Title)
		}
		r.Status = myplan.TitleWords(r.Status)
		out = append(out, r)
	}
	return out, nil
}

// likeText is words with LIKE's own marks taken as written.
func likeText(words string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(words)
}

// Person is someone the person may write to.
type Person struct{ ID, Name, Role, Place, staff string }

// People are recipients: active accounts of the person's countries their
// role may write to, by name.
func (c *Composer) People(ctx context.Context) ([]Person, error) {
	g := c.gate
	rows, err := g.db.Query(ctx, `SELECT u.id, COALESCE(u.name, ''), COALESCE(u.active_role, ''), COALESCE(pa.name, d.name, ''), COALESCE(sp.id, '')
 FROM "user" u LEFT JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL LEFT JOIN district d ON d.id = sp.primary_district_id
 LEFT JOIN partner pa ON pa.user_id = u.id
WHERE u.deleted_at IS NULL AND u.status = 'active' AND u.id <> $1 AND `+fmt.Sprintf(sameCountry, "u.id")+` ORDER BY u.name, u.id`, g.p.UserID)
	if err != nil {
		return nil, fmt.Errorf("messaging: reading who may be written to: %w", err)
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Person, error) {
		var p Person
		err := row.Scan(&p.ID, &p.Name, &p.Role, &p.Place, &p.staff)
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("messaging: reading who may be written to: %w", err)
	}
	var team []string
	if g.p.ActiveRole == "Program Lead" {
		scope, err := g.readerScope(ctx)
		if err != nil {
			return nil, err
		}
		team = scope.SupervisedStaffIDs
	}
	out := []Person{}
	for _, p := range all {
		if mayWriteTo(g.p.ActiveRole, p, team) {
			out = append(out, p)
		}
	}
	return out, nil
}

// mayWriteTo is RolePermissionService.can_message_recipient: a partner
// writes to field staff and the Admin, a Regional Vice President and Human
// Resources to everyone but partners, and a Program Lead to officers of
// their own team (every officer while they supervise nobody).
func mayWriteTo(role string, to Person, team []string) bool {
	partner := to.Role == "PartnerAdmin" || to.Role == "PartnerFieldOfficer"
	switch {
	case role == "" || to.Role == "":
		return false
	case role == "PartnerAdmin" || role == "PartnerFieldOfficer":
		return in([]string{"CCEO", "Program Lead", "ProjectCoordinator", "Admin"}, to.Role)
	case role == roleRVP || role == "HumanResources":
		return !partner
	case role == "Program Lead" && to.Role == "CCEO":
		return len(team) == 0 || (to.staff != "" && in(team, to.staff))
	}
	return true
}

// Suggested are suggested_recipients' accounts for a record, nearest first:
// who holds it, who leads them, the partner doing it, and the role that
// answers for it next.
func (c *Composer) Suggested(ctx context.Context, contextType, contextID string) ([]string, error) {
	rec, err := resolve(ctx, c.gate.db, contextType, contextID)
	if err != nil {
		return nil, err
	}
	var holders string
	roles := []string{}
	switch rec.kind {
	case kindSchool:
		holders = `SELECT s.account_owner_id, 1 FROM school s WHERE s.id = $1
 UNION ALL SELECT (SELECT p.user_id FROM partner_assignment pa JOIN partner p ON p.id = pa.partner_id WHERE pa.school_id = $1
   AND pa.status NOT IN ('returned_to_staff', 'returned', 'cancelled') ORDER BY pa.id LIMIT 1), 3`
		roles = []string{"ImpactAssessment"}
	case kindCluster:
		holders, roles = `SELECT responsible_staff_id, 1 FROM cluster WHERE id = $1`, []string{"Program Lead", "ImpactAssessment"}
	case kindActivity:
		holders = `SELECT a.responsible_staff_id, 1 FROM activity a WHERE a.id = $1 UNION ALL SELECT a.monitored_by_staff_id, 3 FROM activity a WHERE a.id = $1
 UNION ALL SELECT p.user_id, 4 FROM activity a JOIN partner p ON p.id = a.assigned_partner_id WHERE a.id = $1`
		if in(rules.IAContexts, contextType) {
			roles = []string{"ImpactAssessment"}
		}
	case kindFundRequest:
		holders, roles = `SELECT responsible_user, 1 FROM weekly_fund_request WHERE id = $1`, []string{"Program Lead", "CountryDirector", "Accountant", "RegionalVicePresident"}
	case kindLeave:
		holders, roles = `SELECT staff_id, 1 FROM leave WHERE id = $1 UNION ALL SELECT covering_staff_id, 3 FROM leave WHERE id = $1`, []string{"HumanResources"}
	case kindPartnerAssignment:
		holders = `SELECT p.user_id, 1 FROM partner_assignment pa JOIN partner p ON p.id = pa.partner_id WHERE pa.id = $1
 UNION ALL SELECT assigning_staff_id, 3 FROM partner_assignment WHERE id = $1`
		roles = []string{"Program Lead"}
	default:
		switch {
		case in(rules.FinanceContexts, contextType):
			roles = []string{"Accountant", "CountryDirector"}
		case in(rules.IAContexts, contextType):
			roles = []string{"ImpactAssessment"}
		}
		holders = `SELECT NULLIF($1, $1), 1`
	}
	rows, err := c.gate.db.Query(ctx, `WITH holders (who, n) AS (`+holders+`),
people AS (SELECT u.id, sp.id AS staff, h.n FROM holders h JOIN "user" u ON u.id = h.who OR u.id = (SELECT x.user_id FROM staff_profile x WHERE x.id = h.who)
  LEFT JOIN staff_profile sp ON sp.user_id = u.id),
leads AS (SELECT DISTINCT ON (p.id) l.user_id AS id, 2 AS n FROM people p JOIN staff_supervisor_assignment a ON a.supervisee_id = p.staff
  JOIN staff_profile l ON l.id = a.supervisor_id WHERE p.n = 1 ORDER BY p.id, a.id)
SELECT id FROM (SELECT id, n FROM people UNION ALL SELECT id, n FROM leads
 UNION ALL SELECT (SELECT u.id FROM "user" u WHERE u.roles @> ARRAY[r.role]::varchar[] AND u.status = 'active' AND u.deleted_at IS NULL ORDER BY u.id LIMIT 1), 10 + r.o
  FROM unnest($2::text[]) WITH ORDINALITY AS r (role, o)) x WHERE id IS NOT NULL GROUP BY id ORDER BY min(n), id`, rec.keyOr(contextID), roles)
	if err != nil {
		return nil, fmt.Errorf("messaging: reading who answers for the record: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("messaging: reading who answers for the record: %w", err)
	}
	return out, nil
}

func (r record) keyOr(typed string) string {
	if r.id != "" {
		return r.id
	}
	return typed
}

// Draft is a message as written so far (MessageDraft).
type Draft struct {
	ID          string    `json:"id"`
	Subject     string    `json:"subject"`
	Category    string    `json:"category"`
	ContextType string    `json:"contextType"`
	ContextID   string    `json:"contextId"`
	To          []string  `json:"to"`
	CC          []string  `json:"cc"`
	Body        string    `json:"body"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Drafts are the person's own, newest first.
func (c *Composer) Drafts(ctx context.Context) ([]Draft, error) {
	rows, err := c.gate.db.Query(ctx, `SELECT id, subject, category, context_type, context_id, recipient_ids, cc_ids, body, updated_at FROM gateway_messaging.drafts($1)`, c.gate.p.UserID)
	if err != nil {
		return nil, fmt.Errorf("messaging: reading the drafts: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Draft, error) {
		var d Draft
		var to, cc []byte
		if err := row.Scan(&d.ID, &d.Subject, &d.Category, &d.ContextType, &d.ContextID, &to, &cc, &d.Body, &d.UpdatedAt); err != nil {
			return d, err
		}
		if err := json.Unmarshal(to, &d.To); err != nil {
			return d, err
		}
		return d, json.Unmarshal(cc, &d.CC)
	})
	if err != nil {
		return nil, fmt.Errorf("messaging: reading the drafts: %w", err)
	}
	return out, nil
}

// Item is another record a message is also about.
type Item struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Outgoing is a new message, checked: ready for gateway_messaging.start_thread.
type Outgoing struct {
	To, CC                          []string
	Subject, Body, Category         string
	ContextType, ContextID, Context string
	Linked                          []Item
}

// Check is what services.send asks before it writes: a recipient, a record
// the sender and everyone written to may open, and words within bounds. o.To
// and o.CC come back without repeats, and Linked with the ones the sender
// may open.
func (c *Composer) Check(ctx context.Context, o *Outgoing, linked []string) error {
	if o.Subject == "" || o.Body == "" {
		return refuse("Subject and message are required.")
	}
	o.To, o.CC = distinct(o.To, nil), distinct(o.CC, o.To)
	if len(o.To) == 0 {
		return refuse("Recipient ID is required.")
	}
	if o.ContextType == "" || o.ContextID == "" {
		return refuse("All new messages must have a context (contextType and contextId).")
	}
	may, err := c.MayWriteAbout(ctx, o.ContextType, o.ContextID)
	if err != nil {
		return err
	}
	if !may {
		return refuse("You cannot message about a record you cannot access.")
	}
	people, err := c.People(ctx)
	if err != nil {
		return err
	}
	for _, id := range append(slices.Clone(o.To), o.CC...) {
		if id == c.gate.p.UserID {
			return refuse("You cannot add yourself as a recipient.")
		}
		at := slices.IndexFunc(people, func(p Person) bool { return p.ID == id })
		if at < 0 {
			return c.notWrittenTo(ctx, id)
		}
		to := people[at]
		reads, err := newGate(c.gate.db, auth.Principal{Account: auth.Account{UserID: to.ID, Name: to.Name, Roles: []string{to.Role}, ActiveRole: to.Role,
			StaffProfileID: to.staff, Status: "active", Country: c.gate.p.Country}}, c.gate.now).allows(ctx, o.ContextType, o.ContextID)
		if err != nil {
			return err
		}
		if !reads {
			return refuse("%s cannot open this record, so they cannot be written to about it.", to.Name)
		}
	}
	switch {
	case utf8.RuneCountInString(o.Subject) > MaxSubject:
		return refuse("Subject cannot exceed 255 characters.")
	case utf8.RuneCountInString(o.Body) > MaxBody:
		return refuse("Message cannot exceed 50,000 characters.")
	case o.Category != "" && !in(c.Categories(), o.Category):
		return refuse("Choose a category from the list.")
	}
	if o.Context, err = c.Label(ctx, o.ContextType, o.ContextID); err != nil {
		return err
	}
	o.Linked = []Item{}
	for _, id := range distinct(linked, []string{o.ContextID}) {
		may, err := c.MayWriteAbout(ctx, o.ContextType, id)
		if err != nil {
			return err
		}
		if !may {
			continue
		}
		label, err := c.Label(ctx, o.ContextType, id)
		if err != nil {
			return err
		}
		o.Linked = append(o.Linked, Item{ID: id, Label: label})
	}
	return nil
}

// notWrittenTo says why someone is not among the people the sender writes to.
func (c *Composer) notWrittenTo(ctx context.Context, id string) error {
	var live bool
	if err := c.gate.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "user" u WHERE u.id = $2 AND u.deleted_at IS NULL AND u.status = 'active' AND `+
		fmt.Sprintf(sameCountry, "u.id")+`)`, c.gate.p.UserID, id).Scan(&live); err != nil {
		return fmt.Errorf("messaging: reading a recipient: %w", err)
	}
	if !live {
		return refuse("Recipient not found.")
	}
	return refuse("Your active role is not permitted to message this user.")
}

// distinct is list in order, without blanks, repeats or anything in except.
func distinct(list, except []string) []string {
	out := []string{}
	for _, v := range list {
		if v = strings.TrimSpace(v); v != "" && !in(out, v) && !in(except, v) {
			out = append(out, v)
		}
	}
	return out
}

// Preview is a message's opening words, as a notice shows them.
func Preview(body string) string {
	if r := []rune(strings.TrimSpace(body)); len(r) > 120 {
		return string(r[:117]) + "…"
	}
	return strings.TrimSpace(body)
}

// Thread is a conversation the person may open.
type Thread struct {
	ID, Subject, ContextType, ContextID, First string
}

// Thread reads a conversation the person takes part in and whose record they
// still may open (_require_thread_access; one about no record is the Admin's
// alone, as the inbox has it).
func (c *Composer) Thread(ctx context.Context, threadID string) (Thread, error) {
	g := c.gate
	t := Thread{ID: threadID}
	var part bool
	rows, err := g.db.Query(ctx, `SELECT t.subject, COALESCE(t.context_type, ''), COALESCE(t.context_id, ''), gateway_messaging.takes_part(t.id, $2) FROM messaging_messagethread t WHERE t.id = $1`, threadID, g.p.UserID)
	if err != nil {
		return t, fmt.Errorf("messaging: reading the conversation: %w", err)
	}
	if _, err = pgx.ForEachRow(rows, []any{&t.Subject, &t.ContextType, &t.ContextID, &part}, func() error { return nil }); err != nil {
		return t, fmt.Errorf("messaging: reading the conversation: %w", err)
	}
	if t.Subject == "" && !part {
		return t, refuse("Thread not found.")
	}
	if !part {
		return t, refuse("You are not a participant in this conversation thread.")
	}
	if slug(g.p.ActiveRole) != slugAdmin {
		may, err := g.allows(ctx, t.ContextType, t.ContextID)
		if err != nil {
			return t, err
		}
		if !may {
			return t, refuse("You no longer have access to the record this conversation is about.")
		}
	}
	return t, nil
}

// Opening is a conversation's first words, for passing it on.
func (c *Composer) Opening(ctx context.Context, threadID string) (string, error) {
	rows, err := c.gate.db.Query(ctx, `SELECT body FROM gateway_messaging.read_thread_messages($1, $2) LIMIT 1`, threadID, c.gate.p.UserID)
	if err != nil {
		return "", fmt.Errorf("messaging: reading the conversation: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(list) == 0 {
		return "", err
	}
	return list[0], nil
}
