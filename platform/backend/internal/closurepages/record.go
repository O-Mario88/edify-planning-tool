package closurepages

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/calendarpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closedschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
)

// One activity's Closure Workspace (/activities/{id}/closure:
// closure_views.activity_closure_detail_view) and, once it is closed, its
// Completed Activity Record (/completed-activities/{id}:
// completed_activity_detail_view).
//
// The existing workspace writes the activity's checklist and blockers each
// time it is opened. Here a page only reads: the checks are worked out from
// the same facts (readFacts), and the nightly refresh and the close itself
// store them.

var (
	workspacePath = regexp.MustCompile(`^/activities/([a-z0-9][a-z0-9_-]*)/closure/?$`)
	recordPath    = regexp.MustCompile(`^` + CompletedPath + `/([a-z0-9][a-z0-9_-]*)/?$`)
)

// reopenRoles may reopen a closed activity from its workspace.
var reopenRoles = []string{"Admin", "CountryDirector", "ImpactAssessment"}

type buildRecord func(context.Context, auth.Principal, string) (*screensv1.GetPageResponse, bool, error)

// recordOf is the activity a path names and the page it opens, nil for a
// path that is neither page.
func (s *Service) recordOf(path string) (string, buildRecord) {
	if m := workspacePath.FindStringSubmatch(path); m != nil && m[1] != "closure" {
		return m[1], s.workspace
	}
	if m := recordPath.FindStringSubmatch(path); m != nil {
		return m[1], s.record
	}
	return "", nil
}

// closing is one activity as the two pages name it.
type closing struct {
	id, kind, status, delivery, salesforce, schoolID, schoolName string
	owner                                                        *string
	planned                                                      *time.Time
	files                                                        int
}

// readClosing is _scoped_activity: the live activity in the reader's reach,
// or the refusal of one that is not there.
func (s *Service) readClosing(ctx context.Context, p auth.Principal, id string) (a closing, err error) {
	if !schoolprofile.MayPlan(p.ActiveRole) {
		return a, pagegate.ErrNotAvailable
	}
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, s.now())
	if err != nil {
		return a, err
	}
	reach, args := reachOf(scope, p, "a")
	args = append(args, id)
	err = s.db.QueryRow(ctx, `
SELECT a.id, a.activity_type, a.status, COALESCE(a.delivery_type, ''), COALESCE(a.salesforce_activity_id, ''),
  COALESCE(sc.id, ''), COALESCE(sc.name, ''), a.responsible_staff_id, a.planned_date,
  (SELECT count(*) FROM evidence_record e WHERE e.activity_id = a.id AND NOT e.quarantined)
FROM activity a LEFT JOIN school sc ON sc.id = a.school_id
WHERE a.id = $`+strconv.Itoa(len(args))+` AND `+reach, args...).
		Scan(&a.id, &a.kind, &a.status, &a.delivery, &a.salesforce, &a.schoolID, &a.schoolName, &a.owner, &a.planned, &a.files)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, pagegate.ErrNotAvailable
	}
	if err != nil {
		return a, fmt.Errorf("closurepages: reading the activity: %w", err)
	}
	return a, nil
}

// step is one ActivityTimelineEvent.
type step struct {
	name, text string
	at         time.Time
}

func (s *Service) readSteps(ctx context.Context, id string) ([]step, error) {
	rows, err := s.db.Query(ctx, `SELECT event_name, COALESCE(description, ''), timestamp FROM activity_timeline_event
WHERE activity_id = $1 ORDER BY timestamp DESC, id`, id)
	if err != nil {
		return nil, fmt.Errorf("closurepages: reading the activity's timeline: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (e step, err error) {
		return e, row.Scan(&e.name, &e.text, &e.at)
	})
	if err != nil {
		return nil, fmt.Errorf("closurepages: reading the activity's timeline: %w", err)
	}
	return out, nil
}

// stepList is the timeline, newest first.
func stepList(title, layout, empty string, steps []step) *screensv1.PageBlock {
	list := &screensv1.PageList{Title: title, Empty: empty}
	for _, e := range steps {
		item := &screensv1.PageListItem{Title: e.name, Lines: []string{e.at.In(calendarpage.Location()).Format(layout)}}
		if e.text != "" {
			item.Lines = append(item.Lines, e.text)
		}
		list.Items = append(list.Items, item)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}
}

func titled(title string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title,
		Badges: []*screensv1.PageBadge{}, Items: items}}}
}

func fields(facts ...*screensv1.PageFact) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Fields{Fields: &screensv1.PageFacts{Facts: facts}}}
}

func fact(label, value string) *screensv1.PageFact {
	return &screensv1.PageFact{Label: label, Value: value}
}

func opens(label, href string, primary bool) *screensv1.PageAction {
	return &screensv1.PageAction{Key: "button", Label: label, Primary: primary, Enabled: true, Drawer: true, Href: href}
}

// what is "Activity #id — type at school", the line under both titles.
func (a closing) what() string {
	line := "Activity #" + a.id + " — " + calendarpage.ActivityTypeLabel(a.kind)
	if a.schoolID != "" {
		line += " at " + a.schoolName
	}
	return line
}

// place is the activity's school, opening its profile for a role that may.
func (a closing) place(role string) *screensv1.PageFact {
	f := fact("School / Cluster", "Cluster-wide")
	if a.schoolID != "" {
		f.Value = a.schoolName
		if rules.Roles[role].OpenSchool {
			f.Href = "/schools/" + a.schoolID
		}
	}
	return f
}

// check is one line of the closure checklist: what it asks, and its state.
func check(label, asks string, met bool, yes, no string) *screensv1.PageRow {
	state := &screensv1.PageCell{Text: no, Tone: "danger", Badge: true}
	if met {
		state.Text, state.Tone = yes, "success"
	}
	return &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: label, Strong: true}, {Text: asks}, state}}
}

func (s *Service) workspace(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, bool, error) {
	a, err := s.readClosing(ctx, p, id)
	if err != nil {
		return nil, true, err
	}
	found, err := readFacts(ctx, s.db, `a.id = $1`, id, rules.Queue.MovedAdvance, rules.Queue.ClearedAdvance)
	if err != nil {
		return nil, true, err
	}
	if len(found) == 0 {
		return nil, true, pagegate.ErrNotAvailable
	}
	steps, err := s.readSteps(ctx, id)
	if err != nil {
		return nil, true, err
	}
	f := found[0].facts
	closed := a.status == "closed"
	badge := &screensv1.PageBadge{Text: coreschools.WorkStatusLabel(a.delivery, a.status), Tone: "primary"}
	if closed {
		badge.Tone = "success"
	}
	h := &screensv1.PageHeader{BackLabel: "Readiness Workspace", BackHref: QueuePath + "/", Eyebrow: "Finance", Title: "Closure Workspace",
		Description: a.what() + ". Close it once every readiness check is met.",
		Badges:      []*screensv1.PageBadge{badge}, Actions: []*screensv1.PageAction{}}
	at := "/activities/" + id
	switch {
	case closed && slices.Contains(reopenRoles, p.ActiveRole):
		h.Actions = append(h.Actions, opens("Reopen Closed Activity", at+"/reopen", false))
	case !closed && f.coreMet():
		h.Actions = append(h.Actions, opens("Close & Lock Activity", at+"/closure/close", true))
	}
	return &screensv1.GetPageResponse{Header: h, Tabs: []*screensv1.PageTab{}, Dialogs: []*screensv1.PageDialog{}, WebPath: at + "/closure",
		Blocks: []*screensv1.PageBlock{
			titled("Activity", fields(a.place(p.ActiveRole), fact("Delivery Type", deliveryLabel(a.delivery)), fact("Planned Date", dayOr(a.planned, "—")))),
			checklist(a, f), operations(closed, f),
			stepList("Vertical Activity Journey Stream", "Jan 02, 2006 15:04", "Timeline starts on next action trigger.", steps),
		}}, true, nil
}

// checklist is the page's Closure Details Checklist. The fifth check stands
// only where the activity has money on it.
func checklist(a closing, f storedFacts) *screensv1.PageBlock {
	number := a.salesforce
	if number == "" {
		// A record type that carries no Salesforce ID meets the check without one.
		number = "Not required"
	}
	rows := []*screensv1.PageRow{
		check("1. Activity Execution Proof", "Activity must have transitioned out of scheduled/planned states.", f.executed, "Yes", "No"),
		check("2. Field Evidence Attached", "Requires at least one clean upload (Visit Form, stamp, or attendance).", f.evidence, "Yes", "No"),
		check("3. Program Salesforce entry (SF ID)", "Proves entry of activity details into the primary system.", f.salesforce, number, "Missing ID"),
		check("4. Impact Assessment Quality Check", "Audited by verification officer in IA queue.", f.verified, "Verified", "Pending IA"),
	}
	if f.financeRequired {
		rows = append(rows, check("5. Accountant Clearance & NetSuite Expense Reference", "Disbursed cash matches spend claims. Reconciled with NetSuite.",
			f.accountsCleared && f.netsuiteEntered, "Cleared", "Finance Pending"))
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: &screensv1.PageTable{Title: "Closure Details Checklist",
		Columns: []*screensv1.PageColumn{{Label: "Check"}, {Label: "What it asks"}, {Label: "Status"}}, Rows: rows}}}
}

// operations says whether the activity can be closed, and what stands in the
// way when it cannot.
func operations(closed bool, f storedFacts) *screensv1.PageBlock {
	const title = "Closure Operations"
	if closed {
		return titled(title, text("This activity is fully verified, closed, and locked in the archives. Core values cannot be edited."))
	}
	if f.coreMet() {
		return titled(title, text("Every readiness check is met. This activity can be closed and locked."))
	}
	items := []*screensv1.PagePanelItem{text("Cannot Close Yet • Blocker items pending."),
		{Kind: &screensv1.PagePanelItem_Heading{Heading: "Blockers"}}}
	for _, b := range f.specs() {
		item := text(b[0] + " (Assignee: " + b[1] + ")")
		item.Tone = "danger"
		items = append(items, item)
	}
	return titled(title, items...)
}

func deliveryLabel(v string) string {
	if v == "" {
		return "—"
	}
	return strings.ToUpper(v[:1]) + v[1:]
}

func filesOnRecord(n int) string {
	if n == 1 {
		return "1 File"
	}
	return strconv.Itoa(n) + " Files"
}

func dayOr(t *time.Time, none string) string {
	if t == nil {
		return none
	}
	return t.Format(time.DateOnly)
}

func (s *Service) record(ctx context.Context, p auth.Principal, id string) (*screensv1.GetPageResponse, bool, error) {
	a, err := s.readClosing(ctx, p, id)
	if err != nil {
		return nil, true, err
	}
	if a.status != "closed" {
		return nil, true, pagegate.ErrNotAvailable
	}
	budget, paid, spent, netsuite := "—", "—", "—", "—"
	var b, d, sp int64
	var ns string
	err = s.db.QueryRow(ctx, `SELECT final_budget_amount, disbursed_amount, actual_spend_amount, COALESCE(netsuite_expense_id, '')
FROM completed_activity_snapshot WHERE activity_id = $1`, id).Scan(&b, &d, &sp, &ns)
	switch {
	case err == nil:
		money := func(n int64) string { return closedschools.Comma(n) + " " + homecountry.Currency }
		budget, paid, spent = money(b), money(d), money(sp)
		if ns != "" {
			netsuite = ns
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, true, fmt.Errorf("closurepages: reading the frozen figures: %w", err)
	}
	var published bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM analytics_publish_record WHERE activity_id = $1 AND status = 'published')`, id).Scan(&published); err != nil {
		return nil, true, fmt.Errorf("closurepages: reading whether the record was published: %w", err)
	}
	steps, err := s.readSteps(ctx, id)
	if err != nil {
		return nil, true, err
	}
	owner := "—"
	if a.owner != nil {
		owner = *a.owner
		names, err := ownerNames(ctx, s.db, owner)
		if err != nil {
			return nil, true, err
		}
		if names != "" {
			owner = names
		}
	}
	number, who, reports := a.salesforce, "PL", "Not published"
	if number == "" {
		number = "Unlinked"
	}
	if a.delivery == "partner" {
		who = "IA"
	}
	if published {
		reports = "Published"
	}
	h := &screensv1.PageHeader{BackLabel: "Completed Work", BackHref: CompletedPath, Title: "Completed Activity Record",
		Description: a.what() + ". A permanent record: certified, closed and no longer editable.",
		Badges:      []*screensv1.PageBadge{{Text: "Archived & Locked", Tone: "success"}}, Actions: []*screensv1.PageAction{}}
	if slices.Contains(reopenRoles, p.ActiveRole) {
		h.Actions = append(h.Actions, opens("Reopen Closed Activity", "/activities/"+id+"/reopen", false))
	}
	return &screensv1.GetPageResponse{Header: h, Tabs: []*screensv1.PageTab{}, Dialogs: []*screensv1.PageDialog{}, WebPath: CompletedPath + "/" + id,
		Blocks: []*screensv1.PageBlock{
			titled("Final Certified Record", fields(fact("Activity ID", "#"+id), fact("Salesforce Activity ID", number), fact("Owner", owner),
				a.place(p.ActiveRole), fact("Delivery Type", deliveryLabel(a.delivery)), fact("Actual Date", dayOr(a.planned, "—")))),
			titled("Frozen Financial Snapshot", fields(fact("Final Budget", budget), fact("Disbursed Amount", paid), fact("Actual Spend", spent),
				fact("NetSuite Expense reference ID", netsuite))),
			titled("Verification Ledger", fields(fact(who+" Verification", "Passed"), fact("Evidence Files", filesOnRecord(a.files)),
				fact("Analytics published", reports))),
			stepList("Timeline checkpoints", "Jan 02, 2006", "No checkpoints were recorded for this activity.", steps),
		}}, true, nil
}

// ownerNames is the name behind an activity's responsible id, which is
// either a People record's or, on older rows, an account's.
func ownerNames(ctx context.Context, db schooldirectory.Querier, id string) (name string, err error) {
	err = db.QueryRow(ctx, `SELECT u.name FROM "user" u LEFT JOIN staff_profile sp ON sp.user_id = u.id
WHERE sp.id = $1 OR u.id = $1 ORDER BY (sp.id = $1) DESC NULLS LAST LIMIT 1`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("closurepages: reading the owner's name: %w", err)
	}
	return name, nil
}
