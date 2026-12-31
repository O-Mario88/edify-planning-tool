// Package evidencecenter is the Evidence Center a member of staff reads at
// /evidence/ (my_plan_views.evidence_center_view, pages/evidence/index.html
// and partials/evidence/workspace.html): the activities in the reader's
// scope by workflow state, each state's count, the active state's records
// fifty a page, newest first, and the one action each record offers.
//
// Decided (doc 189, 2026-12-01): the feed reads this template as segments
// that each repeat the active state's records, with a stray school name for
// a caption; Go draws what the template says instead: the states as link
// tabs carrying their counts, the records as cards, and the pager.
package evidencecenter

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

//go:embed rules.json
var rulesJSON []byte

type strip struct {
	Tabs []struct {
		Label, Href string
		Active      bool
	} `json:"tabs"`
	Label   string `json:"label"`
	Scrolls bool   `json:"scrolls"`
}

var rules = func() (r struct {
	StatusLabels          map[string]string `json:"statusLabels"`
	EvidenceLabels        map[string]string `json:"evidenceLabels"`
	VerificationLabels    map[string]string `json:"verificationLabels"`
	ActivityTypeLabels    map[string]string `json:"activityTypeLabels"`
	CompletedWorkStatuses []string          `json:"completedWorkStatuses"`
	NotInPlanStatuses     []string          `json:"notInPlanStatuses"`
	SubmittedStatuses     []string          `json:"submittedStatuses"`
	ReturnedStatuses      []string          `json:"returnedStatuses"`
	Tabs                  [][2]string       `json:"tabs"`
	Strips                map[string]strip  `json:"strips"`
}) {
	if err := json.Unmarshal(rulesJSON, &r); err != nil {
		panic(fmt.Sprintf("evidencecenter: reading rules.json: %v", err))
	}
	if len(r.Tabs) != 7 || len(r.StatusLabels) == 0 {
		panic("evidencecenter: rules.json lacks the tabs or the labels")
	}
	return r
}()

const (
	// Path is the page, with and without its trailing slash.
	Path      = "/evidence"
	pageSize  = 50
	searchMax = 100
	firstTab  = "pending"
	noPlace   = "No location assigned"
	noOwner   = "Unassigned"
	noDistict = "District not assigned"
	emptyHead = "No records in this workflow state"
	emptySaid = "New evidence will appear here as activities move through review."
	emptyFind = "Try a broader search or clear the filter."
)

// Service reads the Evidence Center.
type Service struct {
	db  schooldirectory.Querier
	now func() time.Time
}

// NewService is the Evidence Center over the database.
func NewService(db schooldirectory.Querier, now func() time.Time) *Service {
	return &Service{db: db, now: now}
}

// Build answers /evidence/ for a staff login the page is open to; a
// partner's Evidence page is its own (internal/partnerassigned).
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if strings.TrimSuffix(path, "/") != Path {
		return nil, false, nil
	}
	if !pageaccess.CanOpen(p.RoleKey(), false, Path+"/") {
		return nil, true, pagegate.ErrNotAvailable
	}
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, s.now())
	if err != nil {
		return nil, true, fmt.Errorf("evidencecenter: the reader's scope: %w", err)
	}
	tab := query.Get("tab")
	if !knownTab(tab) {
		tab = firstTab
	}
	search := []rune(strings.TrimSpace(query.Get("q")))
	if len(search) > searchMax {
		search = search[:searchMax]
	}
	v := view{tab: tab, search: string(search), page: query.Get("page")}
	where, args := scoped(p, scope)
	counts, err := s.counts(ctx, where, args)
	if err != nil {
		return nil, true, err
	}
	recs, total, page, err := s.records(ctx, where, args, v)
	if err != nil {
		return nil, true, err
	}
	return draw(p, v, counts, recs, total, page, pageaccess.CanOpen(p.RoleKey(), false, "/schools/0")), true, nil
}

func knownTab(tab string) bool {
	for _, t := range rules.Tabs {
		if t[0] == tab {
			return true
		}
	}
	return false
}

// view is the state, search and page asked for.
type view struct {
	tab, search, page string
}

// scoped is the view's activities for the reader: not called off, and in
// its scope (a summary reader none; a country reader all; a reader with
// schools theirs or their team's work; anyone else their own).
func scoped(p auth.Principal, sc schooldirectory.Scope) (string, []any) {
	where := `a.deleted_at IS NULL AND NOT (COALESCE(a.status, '') = ANY($1))`
	args := []any{rules.NotInPlanStatuses}
	switch {
	case sc.SummaryOnly:
		where += ` AND false`
	case sc.CountryScope:
	case len(sc.SchoolIDs) > 0:
		staff := nonEmpty(append(append([]string{sc.StaffID}, sc.SupervisedStaffIDs...), p.UserID))
		where += ` AND (a.school_id = ANY($2) OR a.responsible_staff_id = ANY($3))`
		args = append(args, sc.SchoolIDs, staff)
	default:
		where += ` AND a.responsible_staff_id = ANY($2)`
		args = append(args, nonEmpty([]string{sc.StaffID, p.UserID}))
	}
	return where, args
}

func nonEmpty(values []string) []string {
	out := []string{}
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// tabFilter is each state's condition (tab_filters).
func tabFilter(tab string) string {
	switch tab {
	case "sf_missing":
		return `a.evidence_status = 'uploaded' AND COALESCE(a.salesforce_activity_id, '') = ''`
	case "submitted":
		return `a.status = ANY(` + list(rules.SubmittedStatuses) + `)`
	case "returned":
		return `a.status = ANY(` + list(rules.ReturnedStatuses) + `)`
	case "ia_pending":
		return `a.status = 'awaiting_ia_verification' AND a.ia_verification_status = 'pending'`
	case "verified":
		return `a.ia_verification_status = 'confirmed'`
	case "partner_ev":
		return `a.delivery_type = 'partner'`
	}
	return `a.status = ANY(` + list(rules.CompletedWorkStatuses) + `) AND a.evidence_status = 'none'`
}

// list is a fixed set of the rules' own words as an SQL array; the rules
// hold plain identifiers only.
func list(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "'" + strings.ReplaceAll(v, "'", "") + "'"
	}
	return "ARRAY[" + strings.Join(quoted, ", ") + "]::text[]"
}

// counts is each state's count in the reader's scope.
func (s *Service) counts(ctx context.Context, where string, args []any) (map[string]int, error) {
	parts := make([]string, len(rules.Tabs))
	for i, t := range rules.Tabs {
		parts[i] = `COUNT(*) FILTER (WHERE ` + tabFilter(t[0]) + `)`
	}
	values := make([]int, len(rules.Tabs))
	targets := make([]any, len(values))
	for i := range values {
		targets[i] = &values[i]
	}
	if err := s.db.QueryRow(ctx, `SELECT `+strings.Join(parts, ", ")+` FROM activity a WHERE `+where, args...).
		Scan(targets...); err != nil {
		return nil, fmt.Errorf("evidencecenter: counting the states: %w", err)
	}
	out := map[string]int{}
	for i, t := range rules.Tabs {
		out[t[0]] = values[i]
	}
	return out, nil
}

// record is one card of the active state.
type record struct {
	id, kind, status, delivery, evidence, verification string
	place, code, district, owner, salesforce           string
	updated                                            time.Time
}

// records is the active state's page: the search over the school's name and
// School ID, the cluster's name, the Salesforce ID and the activity type, the
// newest first, fifty a page; its total and the page drawn.
func (s *Service) records(ctx context.Context, where string, args []any, v view) ([]record, int, int, error) {
	where += ` AND ` + tabFilter(v.tab)
	if v.search != "" {
		args = append(args, v.search)
		n := strconv.Itoa(len(args))
		where += ` AND (strpos(upper(COALESCE(sc.name, '')), upper($` + n + `)) > 0 OR strpos(upper(COALESCE(sc.school_id, '')), upper($` + n + `)) > 0
  OR strpos(upper(COALESCE(cl.name, '')), upper($` + n + `)) > 0 OR strpos(upper(COALESCE(a.salesforce_activity_id, '')), upper($` + n + `)) > 0
  OR strpos(upper(COALESCE(a.activity_type, '')), upper($` + n + `)) > 0)`
	}
	from := ` FROM activity a LEFT JOIN school sc ON sc.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id `
	var total int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*)`+from+`WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, 0, fmt.Errorf("evidencecenter: counting the records: %w", err)
	}
	page := pageOf(v.page, total)
	rows, err := s.db.Query(ctx, `SELECT a.id, COALESCE(a.activity_type, ''), COALESCE(a.status, ''), COALESCE(a.delivery_type, ''),
  COALESCE(a.evidence_status, ''), COALESCE(a.ia_verification_status, ''), COALESCE(sc.name, cl.name, ''),
  COALESCE(sc.school_id, ''), COALESCE(sd.name, cd.name, ''), COALESCE(a.salesforce_activity_id, ''), a.updated_at,
  COALESCE(CASE WHEN a.delivery_type = 'partner'
    THEN (SELECT name FROM partner WHERE id = a.assigned_partner_id AND deleted_at IS NULL)
    ELSE (SELECT u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
          WHERE a.responsible_staff_id IN (sp.id, sp.user_id) AND sp.deleted_at IS NULL LIMIT 1) END, '')
`+from+`LEFT JOIN district sd ON sd.id = sc.district_id LEFT JOIN district cd ON cd.id = cl.district_id
WHERE `+where+` ORDER BY a.updated_at DESC, a.id DESC LIMIT `+strconv.Itoa(pageSize)+` OFFSET `+strconv.Itoa((page-1)*pageSize), args...)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("evidencecenter: reading the records: %w", err)
	}
	recs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (record, error) {
		var r record
		err := row.Scan(&r.id, &r.kind, &r.status, &r.delivery, &r.evidence, &r.verification, &r.place, &r.code,
			&r.district, &r.salesforce, &r.updated, &r.owner)
		return r, err
	})
	if err != nil {
		return nil, 0, 0, fmt.Errorf("evidencecenter: reading the records: %w", err)
	}
	return recs, total, page, nil
}

// pageOf is Paginator.get_page: a number in range, the first for anything
// that is not a number, the last for one out of range either side
// (EmptyPage).
func pageOf(raw string, total int) int {
	last := max(1, (total+pageSize-1)/pageSize)
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	switch {
	case err != nil:
		return 1
	case n < 1 || n > last:
		return last
	}
	return n
}
