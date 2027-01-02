package countrydesk

import (
	"fmt"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// The decision review on the Country Profile's Overview
// (frontend.views.profile_decisions): what the leadership and budget engines
// recommend, unreviewed and riskiest first, with the reader's decision on
// each. The engines recommend; recording a decision changes nothing else.

const (
	profilePage   = "/country-profile"
	decisionsPath = "/country-profile/decisions"
	operational   = "leadership"
	financial     = "budget"
	aboutPeople   = "staff_hr"
	insightsShown = 10

	noInsight    = "Insight not found."
	mayNotReview = "You may not review %s decisions."
	mayNotRescan = "You may not rescan the decision engines."
)

// queue is one engine's insights and who may review them.
type queue struct {
	kind, noun, table, permission, about, none string
	// The queue's own writes, each statement whole.
	insertSQL, clearSQL, decideSQL string
}

var queues = []queue{
	{kind: operational, noun: "operational", table: "leadership_decision_insight", permission: "leadership.review",
		about: "Recruitment · capacity · partners · HR risk · regional investment",
		none:  "No operational signal crossed a threshold in this year. Rescan to check against current data.",
		insertSQL: `INSERT INTO leadership_decision_insight (id, created_at, updated_at, generated_at, fy, scope_type, scope_id, scope_name, recommendation, reason, risk_level,
 confidence_level, confidence_score, suggested_action, risk_flags, metrics, financial_implication, status, decision_type, quarter)
VALUES ($1, $2, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, 'new', $16, $17)`,
		clearSQL:  `DELETE FROM leadership_decision_insight WHERE fy = $1 AND scope_id LIKE 'auto:%' AND status = 'new' AND reviewed_at IS NULL`,
		decideSQL: `UPDATE leadership_decision_insight SET status = $2, reviewed_by_user_id = $3, reviewed_by_role = $4, reviewed_at = $5, review_note = $6 WHERE id = $1`},
	{kind: financial, noun: "financial", table: "budget_intelligence_insight", permission: "budgetDecision.review",
		about: "Aged advances · cash variance · returned cash · oversized advances",
		none:  "No cash variance, aged advance or oversized request crossed its threshold in this year.",
		insertSQL: `INSERT INTO budget_intelligence_insight (id, created_at, updated_at, generated_at, fy, scope_type, scope_id, scope_name, recommendation, reason, risk_level,
 confidence_level, confidence_score, suggested_action, risk_flags, metrics, financial_implication, status, insight_type, period_type, period, impact_yield, amount_affected)
VALUES ($1, $2, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, 'new', $16, 'fy', $3, $17, $18::float8::numeric(16,2))`,
		clearSQL:  `DELETE FROM budget_intelligence_insight WHERE fy = $1 AND scope_id LIKE 'auto:%' AND status = 'new' AND reviewed_at IS NULL`,
		decideSQL: `UPDATE budget_intelligence_insight SET status = $2, reviewed_by_user_id = $3, reviewed_by_role = $4, reviewed_at = $5, review_note = $6 WHERE id = $1`},
}

func queueOf(kind string) queue {
	if kind == financial {
		return queues[1]
	}
	return queues[0]
}

// verdicts are the decisions a reviewer may record: the ends a person
// chooses, not the engines' own bookkeeping.
var verdicts = desk.Choices{{"accepted", "Accept"}, {"accepted_with_conditions", "Accept with conditions"}, {"rejected", "Reject"}, {"deferred", "Defer"}}

type insight struct {
	ID, Kind, Scope, Name, Recommendation, Reason, Risk, Level string
	Confidence                                                 float64
	Suggested, Implication, Status, Note                       string
	Amount                                                     *float64
}

func (i insight) open() bool { return i.Status == "new" || i.Status == "under_review" }

func (q queue) columns() string {
	kind, amount := "decision_type", "NULL::float8"
	if q.kind == financial {
		kind, amount = "insight_type", "amount_affected::float8"
	}
	return `SELECT id, ` + kind + `, COALESCE(scope_id, ''), COALESCE(scope_name, ''), recommendation, reason, risk_level, confidence_level, confidence_score,
  suggested_action, COALESCE(financial_implication, ''), status, COALESCE(review_note, ''), ` + amount + ` FROM ` + q.table
}

// seesPeople is _may_see_people_insight: an insight about one person's
// improvement plan is HR's, the Director's and the Admin's, and their own
// Lead's.
func seesPeople(c *desk.Call) (func(insight) bool, error) {
	var team []string
	if c.Is(rbac.ProgramLead) {
		scope, err := schooldirectory.ResolveScope(c, c.Q, c.Person, c.Now)
		if err != nil {
			return nil, err
		}
		team = scope.SupervisedStaffIDs
	}
	return func(i insight) bool {
		return i.Kind != aboutPeople || c.Is(humanResources, director, rbac.Admin) || slices.Contains(team, i.Scope)
	}, nil
}

func (q queue) read(c *desk.Call, fy string) ([]insight, error) {
	all, err := desk.Rows[insight](c, q.columns()+` WHERE fy = $1 ORDER BY (status IN ('new', 'under_review')) DESC,
 CASE risk_level WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 9 END, confidence_score DESC, generated_at DESC, id`, fy)
	if err != nil {
		return nil, err
	}
	sees, err := seesPeople(c)
	return slices.DeleteFunc(all, func(i insight) bool { return err == nil && !sees(i) }), err
}

func (q queue) one(c *desk.Call, id, lock string) (insight, error) {
	if !c.May(q.permission) {
		return insight{}, desk.Refuse(mayNotReview, q.noun)
	}
	found, err := desk.Rows[insight](c, q.columns()+` WHERE id = $1`+lock, id)
	if err != nil {
		return insight{}, err
	}
	sees, err := seesPeople(c)
	if err != nil {
		return insight{}, err
	}
	if len(found) == 0 || !sees(found[0]) {
		return insight{}, desk.Refuse(noInsight)
	}
	return found[0], nil
}

// facts are what the engine says for an insight, beside its recommendation.
func (i insight) facts() []string {
	out := []string{"Why", i.Reason, "Suggested", i.Suggested}
	if i.Implication != "" {
		out = append(out, "Financial impact", i.Implication)
	}
	if i.Amount != nil && *i.Amount != 0 {
		out = append(out, "Amount affected", homecountry.Currency+" "+desk.Thousands(int64(*i.Amount)))
	}
	out = append(out, "Confidence", fmt.Sprintf("%.0f%% (%s)", i.Confidence*100, i.Level))
	if i.Note != "" {
		out = append(out, "Review note", i.Note)
	}
	return out
}

// ── The page ───────────────────────────────────────────────────────────────

func yearShown(c *desk.Call) string {
	if fy := c.Query.Get("fy"); slices.Contains(schooldirectory.FYOptions(c.Now), fy) {
		return fy
	}
	return schooldirectory.OperationalFY(c.Now)
}

var riskTones = map[string]string{"critical": "alert", "high": "caution", "low": "good"}

func drawDecisions(c *desk.Call, page *screensv1.GetPageResponse) error {
	if tab := c.Query.Get("tab"); (tab != "" && tab != "overview") || !c.Opens(decisionsPath) {
		return nil
	}
	fy, may := yearShown(c), false
	blocks := []*screensv1.PageBlock{}
	for _, q := range queues {
		list, err := q.read(c, fy)
		if err != nil {
			return err
		}
		waiting := 0
		for _, i := range list {
			if i.open() {
				waiting++
			}
		}
		review := c.May(q.permission)
		may = may || review
		shown := tablepager.Paginate(len(list), insightsShown, c.Query, q.kind+"_page")
		t := &screensv1.PageTable{Title: fmt.Sprintf("%s decisions · %d awaiting", desk.Upper1(q.noun), waiting), Subtitle: q.about, EmptyMessage: q.none, Pager: shown.Pager,
			Columns: []*screensv1.PageColumn{{Label: "Risk"}, {Label: "Where"}, {Label: "Recommendation"}, {Label: "Suggested"}, {Label: "Status"}, {Label: ""}}}
		for _, i := range list[shown.Start:shown.End] {
			row := &screensv1.PageRow{Cells: []*screensv1.PageCell{
				{Text: desk.Upper1(i.Risk), Tone: riskTones[i.Risk], Badge: true}, {Text: i.Name}, {Text: i.Recommendation, Strong: true}, {Text: i.Suggested},
				{Text: desk.Upper1(strings.ReplaceAll(i.Status, "_", " ")), Badge: true}, {}}}
			facts := i.facts()
			for k := 0; k < len(facts); k += 2 {
				row.Details = append(row.Details, &screensv1.PageFact{Label: facts[k], Value: facts[k+1]})
			}
			if review && i.open() {
				desk.Act(row, desk.Button("Record", decisionsPath+"/"+q.kind+"/"+i.ID, true))
			}
			t.Rows = append(t.Rows, row)
		}
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}})
	}
	page.Blocks = append(append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Section{Section: "Decisions Awaiting You"}}), blocks...)
	if may && page.GetHeader() != nil {
		page.Header.Actions = append(page.Header.Actions, desk.Button("Rescan FY"+fy, decisionsPath+"/rescan?fy="+fy, false))
	}
	return nil
}

// ── Recording a decision ───────────────────────────────────────────────────

func decisionDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	i, err := queueOf(c.Args[0]).one(c, c.Args[1], "")
	if err != nil {
		return nil, err
	}
	about := []*desk.Item{desk.Line(i.Recommendation), desk.Lines(i.facts()...)}
	if !i.open() {
		return desk.Informs("Reviewed", i.Name, about...), nil
	}
	return desk.Form("Record a decision", i.Name, "Record", append(about,
		desk.Select("status", "Decision", "", true, verdicts.Options("Decide…")),
		desk.Area("note", "Note", "", false, 0, "Optional note for the record"))...), nil
}

func decide(c *desk.Call) (desk.Answer, error) {
	q := queueOf(c.Args[0])
	i, err := q.one(c, c.Args[1], " FOR UPDATE")
	if err != nil {
		return desk.Answer{}, err
	}
	if !verdicts.Has(c.Values.Text("status")) {
		return desk.Answer{}, desk.Refuse("Choose a decision.")
	}
	if !i.open() {
		return desk.Answer{}, desk.Refuse("This decision has already been recorded.")
	}
	if _, err := c.Exec(q.decideSQL,
		i.ID, c.Values.Text("status"), c.Person.UserID, c.Person.ActiveRole, c.Now, c.Values.Text("note")); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Decision recorded."}, nil
}

// ── Rescanning ─────────────────────────────────────────────────────────────

func mayRescan(c *desk.Call) error {
	if !c.May(queues[0].permission) && !c.May(queues[1].permission) {
		return desk.Refuse(mayNotRescan)
	}
	return nil
}

func rescanDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if err := mayRescan(c); err != nil {
		return nil, err
	}
	fy := yearShown(c)
	return desk.Confirm("Rescan FY"+fy, "Decisions Awaiting You",
		"Both engines read this year's records again. Recommendations nobody has reviewed are replaced; reviewed ones stay.", "Rescan FY"+fy)(c)
}

func rescan(c *desk.Call) (desk.Answer, error) {
	if err := mayRescan(c); err != nil {
		return desk.Answer{}, err
	}
	fy := yearShown(c)
	// One rescan at a time: two at once would each write every insight.
	if _, err := c.Exec(`SELECT pg_advisory_xact_lock(hashtext('decision engines ' || $1))`, fy); err != nil {
		return desk.Answer{}, err
	}
	led, err := findings(c, fy, operationalDetectors)
	if err != nil {
		return desk.Answer{}, err
	}
	money, err := findings(c, fy, financialDetectors)
	if err != nil {
		return desk.Answer{}, err
	}
	leads, err := queues[0].replace(c, fy, led)
	if err != nil {
		return desk.Answer{}, err
	}
	funds, err := queues[1].replace(c, fy, money)
	if err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: fmt.Sprintf("Rescanned %s: %d operational and %d financial insights.", fy, leads, funds)}, nil
}

// replace puts the engine's own unreviewed insights of the year aside for
// what it finds now. A scope someone has already reviewed keeps their review
// and gets no second insight.
func (q queue) replace(c *desk.Call, fy string, found []finding) (int, error) {
	if _, err := c.Exec(q.clearSQL, fy); err != nil {
		return 0, err
	}
	reviewed, err := desk.Column[string](c, `SELECT scope_id FROM `+q.table+` WHERE fy = $1 AND scope_id LIKE 'auto:%'`, fy)
	if err != nil {
		return 0, err
	}
	written := 0
	for _, f := range found {
		if slices.Contains(reviewed, f.scopeID) {
			continue
		}
		if err := q.insert(c, fy, f); err != nil {
			return 0, err
		}
		written++
	}
	return written, nil
}

func (q queue) insert(c *desk.Call, fy string, f finding) error {
	args := []any{cuid.New(), c.Now, fy, f.scopeType, f.scopeID, clip(f.scopeName, 255), f.recommendation, f.reason, f.risk, f.level, f.confidence,
		f.suggested, f.flags, f.metrics, orNull(f.implication), f.kind}
	if q.kind == financial {
		args = append(args, f.yield, f.amount)
	} else {
		args = append(args, quarterOf(c.Today()))
	}
	_, err := c.Exec(q.insertSQL, args...)
	return err
}

func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func clip(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most])
	}
	return s
}

// daysSince is whole days, as a duration's days are counted.
func daysSince(now, then time.Time) int { return int(now.Sub(then) / (24 * time.Hour)) }

// quarterOf is the year's quarter a day falls in; the year opens in October.
func quarterOf(day time.Time) string { return fmt.Sprintf("Q%d", (int(day.Month())+2)%12/3+1) }
