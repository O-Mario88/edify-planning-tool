package todos

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	registry "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iaframework"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssaverify"
)

// Impact Assessment's review work, and the Country Director's turn of it
// where the country has no second officer: one row per kind of record, with
// how many wait, since when, and never the reader's own.

// lateDays is how old the oldest waiting record is before its row turns
// critical.
const lateDays = 7

// waitingRow is a queue's one row: n records waiting, the oldest since
// oldest (nil when the queue keeps no date), late once that is more than
// late days ago.
func waitingRow(r *reader, id, title, description, category, priority, label, url string, n int, oldest *time.Time, late int) todo {
	t := asked(id, title, description, category, priority, fmt.Sprintf("%d waiting", n), label, url)
	t.StatusTone, t.Due = "warning", &r.today
	if oldest == nil {
		return t
	}
	t.Due, t.DueLabel = oldest, "Oldest "+dayMonth(*oldest)
	if int(r.today.Sub(*oldest)/(24*time.Hour)) > late {
		t.Priority, t.StatusKey, t.StatusLabel, t.StatusTone, t.DueTone = "critical", "overdue", "Overdue", "danger", "danger"
	}
	return t
}

// momentDay is a moment's local day, nil for none.
func momentDay(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	d := localDate(*t)
	return &d
}

// record is a reviewable record: whose it is, where, and since when it
// waits.
type record struct {
	ID, Kind, Status, Author, Country, Reviewer, Activity string
	Since                                                 *time.Time
}

// recordColumns are record's, in order, from a table t; since is the moment
// it waits from.
func recordColumns(kind, author, country, reviewer, activity, since string) string {
	return "t.id::text, '" + kind + "', t.status, COALESCE(" + author + ", ''), COALESCE(" + country + ", ''), COALESCE(" + reviewer + ", ''), COALESCE(" + activity + ", ''), " + since
}

func (s *Service) records(ctx context.Context, sql string, args ...any) ([]record, error) {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[record])
}

// sinceOf is the oldest day the records wait from.
func sinceOf(list []record) *time.Time {
	var oldest *time.Time
	for _, x := range list {
		if x.Since != nil && (oldest == nil || x.Since.Before(*oldest)) {
			oldest = x.Since
		}
	}
	return momentDay(oldest)
}

func recordsWhere(list []record, keep func(record) bool) []record {
	var out []record
	for _, x := range list {
		if keep(x) {
			out = append(out, x)
		}
	}
	return out
}

// reviewable are the records the reader may review
// (review.reviewer_basis): a second officer of the record's country, or its
// Country Director where there is none. anywhere is whether a record of no
// country counts too.
func (s *Service) reviewable(ctx context.Context, r *reader, list []record, anywhere bool) ([]record, error) {
	may, err := iaframework.NewReviewer(ctx, s.db, r.p)
	if err != nil {
		return nil, err
	}
	var out []record
	for _, x := range list {
		if !anywhere && strings.TrimSpace(x.Country) == "" {
			continue
		}
		ok, err := may.May(ctx, x.Author, x.Country)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, x)
		}
	}
	return out, nil
}

// profileCountry is the country on the reader's People record.
func (s *Service) profileCountry(ctx context.Context, r *reader) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, `SELECT btrim(COALESCE(country, '')) FROM staff_profile WHERE user_id = $1 LIMIT 1`, r.p.UserID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// theirCountry are the ids a country-bound reader's records are read by, nil
// for a reader of every country.
func (r *reader) theirCountry() []string {
	if r.scope.CountryScope && r.scope.Country != "" {
		return r.scope.CountryIDs()
	}
	return nil
}

// iaQueueTodos is ia_queue_todos: the verification desk's queues in the
// reader's country, never their own work.
func iaQueueTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	if r.role != roleIA {
		return nil, nil
	}
	var out []todo
	add := func(id, title, description, priority, label, url string, n int, oldest *time.Time, late int) {
		if n > 0 {
			out = append(out, waitingRow(r, id, title, description, rules.IA.Category, priority, label, url, n, momentDay(oldest), late))
		}
	}
	const never = 1 << 30
	n, oldest, err := ssaverify.Decidable(ctx, s.db, r.p, r.scope)
	if err != nil {
		return nil, err
	}
	add("ia-ssa-pending", "Verify "+plural(n, "SSA record"), "Assessment scores wait for a verifier other than the person who collected or uploaded them.",
		"high", "Open SSA Verification", "/ssa/verification/", n, oldest, lateDays)

	ids, own := r.theirCountry(), r.owners
	const (
		all  = `$2::text[] IS NULL OR `
		work = ` FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id`
	)
	reach := `a.deleted_at IS NULL AND (` + all + registry.ActivityIn("a", "s", "cl", "$2") + `)`
	count := func(sql string, args ...any) (n int, oldest *time.Time, err error) {
		err = s.db.QueryRow(ctx, sql, args...).Scan(&n, &oldest)
		return n, oldest, err
	}
	// An unmatched row has no school, so it is placed by who uploaded it, or
	// by the school the import suggested.
	if n, oldest, err = count(`SELECT count(*), min(m.created_at) FROM unmatched_ssa_record m LEFT JOIN ssa_import_batch b ON b.id = m.batch_id LEFT JOIN school s ON s.id = m.suggested_school_id
WHERE m.status = ANY($1) AND (`+all+`(b.uploaded_by IS NOT NULL AND EXISTS (SELECT 1 FROM unnest($2) c(id) WHERE `+registry.AccountIn("b.uploaded_by", "c.id")+`)) OR (s.id IS NOT NULL AND `+registry.SchoolIn("s", "$2")+`))`,
		rules.IA.QueueUnmatchedOpen, ids); err != nil {
		return nil, err
	}
	add("ia-ssa-unmatched", "Match "+plural(n, "imported SSA row")+" to a school", "Until a row is matched its scores belong to no school and enter no analysis.",
		"medium", "Open Unmatched SSA", "/ssa/unmatched", n, oldest, never)

	if n, oldest, err = count(`SELECT count(DISTINCT d.activity_id), min(d.created_at) FROM ia_duplicate_activity d
WHERE d.status = $1 AND d.activity_id IN (SELECT a.id`+work+` WHERE `+reach+`)`, rules.IA.QueueDuplicateOpen, ids); err != nil {
		return nil, err
	}
	noun := "activities"
	if n == 1 {
		noun = "activity"
	}
	add("ia-duplicates", fmt.Sprintf("Review %d potential duplicate %s", n, noun), "A duplicate verified twice is counted twice in every delivery figure.",
		"high", "Open Duplicate Review", "/ia/duplicates/", n, oldest, never)

	if n, oldest, err = count(`SELECT count(*), min(v.sampled_at) FROM ia_verification_sample v WHERE v.status = $1 AND v.original_verifier IS DISTINCT FROM $3
  AND (v.activity_id IN (SELECT a.id`+work+` WHERE `+reach+`)
    OR v.ssa_record_id IN (SELECT x.id FROM ssa_record x JOIN school s ON s.id = x.school_id AND s.deleted_at IS NULL WHERE `+all+registry.SchoolIn("s", "$2")+`))
  AND NOT EXISTS (SELECT 1 FROM activity a WHERE a.id = v.activity_id AND a.responsible_staff_id = ANY($4))
  AND NOT EXISTS (SELECT 1 FROM ssa_record x WHERE x.id = v.ssa_record_id AND x.collected_by_user_id = ANY($4))`,
		rules.IA.QueueSamplePending, ids, r.p.UserID, own); err != nil {
		return nil, err
	}
	add("ia-samples", "Grade "+plural(n, "sample check"), "Verified work drawn for a second look, waiting for a verifier other than the one who certified it.",
		"high", "Open Sample Checks", "/ia/samples/", n, oldest, 14)

	if n, oldest, err = count(`SELECT count(*), min(a.updated_at)`+work+` WHERE a.status = $1 AND `+reach+` AND a.updated_at < $3`,
		"returned_by_ia", ids, r.now.AddDate(0, 0, -lateDays)); err != nil {
		return nil, err
	}
	add("ia-returned-stale", fmt.Sprintf("Chase %s returned over %d days ago", plural(n, "correction"), lateDays), "Work sent back for correction that its owner has not resubmitted.",
		"medium", "Open Returned Activities", "/ia/returned/", n, oldest, never)
	return out, nil
}

// frameworkReviewTodos is framework_todos without its unmapped-activities
// row: the rules and definitions the reader reviews, and an author's own
// that came back.
func frameworkReviewTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	author := `(SELECT sp.country FROM staff_profile sp WHERE sp.user_id = t.author_id LIMIT 1)`
	definition := func(kind, table, country string) string {
		return `SELECT ` + recordColumns(kind, "t.author_id", country, "NULL", "NULL", "CASE WHEN t.status = $2 THEN t.reviewed_at ELSE t.submitted_at END") +
			` FROM ` + table + ` t WHERE t.status IN ($1, $2)`
	}
	mapped, err := s.records(ctx, `SELECT `+recordColumns("rule", "t.submitted_by", "t.country", "NULL", "NULL", "CASE WHEN t.status = $2 THEN t.reviewed_at ELSE t.submitted_at END")+`
FROM activity_intervention_mapping t WHERE NOT t.active AND (t.status = $1 OR (t.status = $2 AND t.reviewed_at IS NOT NULL)) ORDER BY t.created_at, t.id`,
		rules.IA.FrameworkInReview, rules.IA.FrameworkDraft)
	if err != nil {
		return nil, err
	}
	defined, err := s.records(ctx, definition("area", "impact_outcome_area", author)+" UNION ALL "+
		definition("indicator", "impact_indicator_definition", "NULLIF(t.country, ''), "+author), rules.IA.DefinitionInReview, rules.IA.DefinitionReturned)
	if err != nil {
		return nil, err
	}
	waiting := func(status string) func(record) bool { return func(x record) bool { return x.Status == status } }
	toRule, err := s.reviewable(ctx, r, recordsWhere(mapped, waiting(rules.IA.FrameworkInReview)), true)
	if err != nil {
		return nil, err
	}
	toDefine, err := s.reviewable(ctx, r, recordsWhere(defined, waiting(rules.IA.DefinitionInReview)), true)
	if err != nil {
		return nil, err
	}
	category := rules.IA.FrameworkCategory
	const page = "/ia/framework/?tab="
	var out []todo
	if n := len(toRule); n > 0 {
		title, url := "Review "+plural(n, "measurement rule"), page+"rules&status=in_review"
		if r.role == cdRole {
			title = "Acknowledge " + plural(n, "measurement rule")
		}
		if n == 1 {
			url = page + "rules&open=rule-" + toRule[0].ID
		}
		out = append(out, waitingRow(r, "ia-framework-review-rules", title,
			"Submitted by another Impact Assessment officer; a rule measures nothing until a second reviewer publishes it.", category, "high",
			"Open Measurement Rules", url, n, sinceOf(toRule), lateDays))
	}
	tabOf := func(kind string) string { return kind + "s" }
	if n := len(toDefine); n > 0 {
		// Areas are listed first, so the last is an indicator where there is one.
		url := page + tabOf(toDefine[n-1].Kind) + "&status=in_review"
		if n == 1 {
			url = page + tabOf(toDefine[0].Kind) + "&open=" + toDefine[0].Kind + "-" + toDefine[0].ID
		}
		out = append(out, waitingRow(r, "ia-framework-review-definitions", "Review "+plural(n, "framework definition"),
			"Outcome areas and indicators waiting for a second reviewer.", category, "high", "Open Measurement Framework", url, n, sinceOf(toDefine), lateDays))
	}
	if r.role != roleIA {
		return out, nil
	}
	back := recordsWhere(append(mapped, defined...), func(x record) bool {
		return x.Author == r.p.UserID && (x.Kind == "rule" && x.Status == rules.IA.FrameworkDraft || x.Kind != "rule" && x.Status == rules.IA.DefinitionReturned)
	})
	if n := len(back); n > 0 {
		url := page + "rules&status=draft"
		if back[0].Kind != "rule" {
			url = page + tabOf(back[n-1].Kind) + "&status=returned"
		}
		out = append(out, waitingRow(r, "ia-framework-returned", "Revise "+plural(n, "returned definition"), "A reviewer returned your draft with a note.",
			category, "medium", "Open Measurement Framework", url, n, sinceOf(back), lateDays))
	}
	return out, nil
}

// The kinds of school evidence: their tables, what each is called, and the
// register tab each is on, and the day the latest is listed first by (evidence_services.KIND_LABELS and KIND_TAB).
var evidenceKinds = []struct{ key, table, word, tab, on string }{
	{"learning", "impact_learning_result", "learning result", "learning", "assessed_on"},
	{"discipleship", "impact_discipleship_record", "discipleship record", "discipleship", "observed_on"},
	{"edtech", "impact_edtech_deployment", "edtech deployment", "edtech", "deployed_on"},
	{"check", "impact_edtech_check", "edtech check", "edtech", "checked_on"},
}

const fieldDataCategory = "Baseline & Field Data"

// schoolEvidenceTodos is evidence_todos' own-country records to confirm and
// the reader's own that were returned.
func schoolEvidenceTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	reviewer := r.role == roleIA || r.role == cdRole
	var verify, correct []todo
	for _, k := range evidenceKinds {
		list, err := s.records(ctx, `SELECT t.id::text, '', t.verification_status, COALESCE(t.recorded_by_user_id, ''), COALESCE(t.country, ''), '', COALESCE(t.source_activity_id, ''),
  CASE WHEN t.verification_status = $1 THEN t.created_at ELSE t.updated_at END
FROM `+k.table+` t LEFT JOIN school s ON s.id = t.school_id
WHERE t.deleted_at IS NULL AND ((t.verification_status = $2 AND t.recorded_by_user_id = $3)
  OR ($4 AND t.verification_status = $1 AND t.recorded_by_user_id IS DISTINCT FROM $3 AND s.deleted_at IS NULL AND ($5::text[] IS NULL OR `+registry.SchoolIn("s", "$5")+`)))
ORDER BY t.`+k.on+` DESC, t.school_id, t.id`, rules.IA.EvidencePending, rules.EvidenceReturned, r.p.UserID, reviewer, r.theirCountry())
		if err != nil {
			return nil, fmt.Errorf("todos: reading the school evidence: %w", err)
		}
		page := "/ia/school-evidence/?tab=" + k.tab
		if reviewer {
			waiting, err := s.reviewable(ctx, r, recordsWhere(list, func(x record) bool { return x.Status == rules.IA.EvidencePending }), true)
			if err != nil {
				return nil, err
			}
			if n := len(waiting); n > 0 {
				title, url := "Verify "+plural(n, k.word), page+"&status=pending"
				if r.role == cdRole {
					title = "Confirm " + plural(n, k.word) + " (no second IA officer)"
				}
				if n == 1 {
					url += "&open=" + k.key + "-" + waiting[0].ID
				}
				verify = append(verify, waitingRow(r, "ia-school-evidence-verify-"+k.key, title,
					"Recorded by someone else in your country; it counts as school evidence only once confirmed.", fieldDataCategory, "high",
					"Open School Evidence", url, n, sinceOf(waiting), lateDays))
			}
		}
		back := recordsWhere(list, func(x record) bool { return x.Status == rules.EvidenceReturned })
		if n := len(back); n > 0 {
			url, action := page+"&status=returned&open="+k.key+"-"+back[0].ID, "Correct Evidence"
			if back[0].Activity != "" && !reviewer {
				url, action = "/my-plan/"+back[0].Activity+"?learning_results=1", "Correct Results"
			}
			correct = append(correct, waitingRow(r, "ia-school-evidence-returned-"+k.key, "Correct "+plural(n, k.word)+" returned to you",
				"A verifier returned it with a note on what to correct.", fieldDataCategory, "high", action, url, n, sinceOf(back), lateDays))
		}
	}
	return append(verify, correct...), nil
}

// evidenceTodosIA is evidence_todos for Impact Assessment and the Country
// Director: the school evidence to confirm or correct and, for the officer,
// their country's change stories to review.
func evidenceTodosIA(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	out, err := schoolEvidenceTodos(ctx, s, r)
	if err != nil || r.role != roleIA || !r.scope.CountryScope {
		return out, err
	}
	stories, err := s.records(ctx, `SELECT `+recordColumns("story", "t.user_id", "t.country", "NULL", "NULL", "t.created_at")+` FROM mscs_story t LEFT JOIN school s ON s.id = t.school_id
WHERE t.status = $1 AND t.user_id <> $2 AND ($3::text[] IS NULL OR (t.school_id IS NOT NULL AND `+registry.SchoolIn("s", "$3")+`)
  OR (t.school_id IS NULL AND (t.country = $4 OR EXISTS (SELECT 1 FROM unnest($3) c(id) WHERE `+registry.AccountIn("t.user_id", "c.id")+`))))
ORDER BY t.created_at, t.id LIMIT 200`, rules.IA.StorySubmitted, r.p.UserID, r.theirCountry(), r.scope.Country)
	if err != nil || len(stories) == 0 {
		return out, err
	}
	n, title, url := len(stories), "Review 1 change story", "/ia/stories/?open="+stories[0].ID
	if n > 1 {
		title, url = fmt.Sprintf("Review %d change stories", n), "/ia/stories/"
	}
	return append(out, waitingRow(r, "ia-stories-review", title, "Submitted Most Significant Change stories count toward their authors' targets only once reviewed.",
		"School Progress", "high", "Review Stories", url, n, sinceOf(stories), lateDays)), nil
}

// findingTodos is learning_todos' findings: those the reader reviews, and
// an officer's own that came back.
func findingTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	list, err := s.records(ctx, `SELECT `+recordColumns("finding", "t.author_id", "t.country", "NULL", "NULL",
		"CASE WHEN t.status = 'returned' THEN t.updated_at ELSE COALESCE(t.submitted_at, t.updated_at) END")+` FROM impact_finding t
WHERE t.status = 'in_review' OR (t.status = 'returned' AND t.author_id = $1) ORDER BY t.updated_at DESC, t.id`, r.p.UserID)
	if err != nil {
		return nil, err
	}
	waiting, err := s.reviewable(ctx, r, recordsWhere(list, func(x record) bool { return x.Status == "in_review" }), false)
	if err != nil {
		return nil, err
	}
	const category, page = "Analysis & Learning", "/ia/learning/?view=findings&status="
	url := func(status string, l []record) string {
		if len(l) == 1 {
			return page + status + "&open=" + l[0].ID
		}
		return page + status
	}
	var out []todo
	if n := len(waiting); n > 0 {
		title := "Review " + plural(n, "impact finding")
		if r.role == cdRole {
			title = "Acknowledge " + plural(n, "impact finding") + " (no second IA officer)"
		}
		out = append(out, waitingRow(r, "ia-findings-review", title, "Written by someone else in your country; a finding is cited only once reviewed.",
			category, "high", "Open Findings", url("in_review", waiting), n, sinceOf(waiting), lateDays))
	}
	if r.role == roleIA {
		back := recordsWhere(list, func(x record) bool { return x.Status == "returned" })
		if n := len(back); n > 0 {
			out = append(out, waitingRow(r, "ia-findings-returned", "Correct "+plural(n, "impact finding")+" returned to you", "The reviewer left a note on what to change.",
				category, "high", "Correct Finding", url("returned", back), n, sinceOf(back), lateDays))
		}
	}
	return out, nil
}

// releaseLateDays is how long a reviewed report may wait to be released.
const releaseLateDays = 3

// reportTodos is report_todos for Impact Assessment and the Country
// Director: the impact reports to review, correct and release, and the
// recommendations a Director answers.
func reportTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	const category, register = "Reporting & Accountability", "/ia/impact-reports/"
	mine, err := s.profileCountry(ctx, r)
	if err != nil {
		return nil, err
	}
	list, err := s.records(ctx, `SELECT `+recordColumns("report", "t.author_id", "t.country", "t.reviewed_by_id", "NULL",
		"CASE WHEN t.status = 'submitted' THEN COALESCE(t.submitted_at, t.updated_at) ELSE COALESCE(t.reviewed_at, t.updated_at) END")+` FROM impact_report t
WHERE t.status IN ('submitted', 'returned', 'reviewed') AND ($1 = '' OR t.country = $1) ORDER BY t.updated_at DESC, t.id`, mine)
	if err != nil {
		return nil, err
	}
	open := func(l []record, status string) string {
		if len(l) == 1 {
			return register + l[0].ID + "/"
		}
		return register + "?status=" + status
	}
	var out []todo
	add := func(id, title, description, action, status string, l []record, late int) {
		out = append(out, waitingRow(r, id, title, description, category, "high", action, open(l, status), len(l), sinceOf(l), late))
	}
	waiting, err := s.reviewable(ctx, r, recordsWhere(list, func(x record) bool { return x.Status == "submitted" }), false)
	if err != nil {
		return nil, err
	}
	if n := len(waiting); n > 0 {
		title := "Review " + plural(n, "impact report")
		if r.role == cdRole {
			title = "Acknowledge " + plural(n, "impact report") + " (no second IA officer)"
		}
		add("ia-reports-review", title, "Written by someone else in your country; nothing is released until it is reviewed.", "Review Report", "submitted", waiting, lateDays)
	}
	if back := recordsWhere(list, func(x record) bool { return r.role == roleIA && x.Status == "returned" && x.Author == r.p.UserID }); len(back) > 0 {
		add("ia-reports-returned", "Correct "+plural(len(back), "impact report")+" returned to you", "The reviewer left a note; the correction is a new version.",
			"Correct Report", "returned", back, lateDays)
	}
	if ready := recordsWhere(list, func(x record) bool { return x.Status == "reviewed" && x.Reviewer == r.p.UserID }); len(ready) > 0 {
		add("ia-reports-release", "Release "+plural(len(ready), "reviewed impact report")+" to country leadership",
			"You reviewed it; the Country Director reads and answers it once released.", "Release Report", "reviewed", ready, releaseLateDays)
	}
	if r.role != cdRole {
		return out, nil
	}
	for _, q := range []struct {
		id, title, description, action, since, where string
		late                                         int
	}{
		{"ia-report-recommendations-respond", "Respond to %s", "Accept, defer or reject each with a reason; Impact Assessment reads your answer.", "Respond",
			"c.created_at", "c.status = 'proposed' AND $2::date IS NOT NULL", lateDays},
		{"ia-report-recommendations-overdue", "%s past due", "Proposed, accepted or in progress and past the date agreed.", "Update Status",
			"(c.due_date::timestamp + interval '12 hours') AT TIME ZONE 'UTC'", "c.status IN ('proposed', 'accepted', 'in_progress') AND c.due_date < $2", 0},
	} {
		var n, reports int
		var first string
		var oldest *time.Time
		if err := s.db.QueryRow(ctx, `SELECT count(*), count(DISTINCT c.report_id), COALESCE(min(c.report_id::text), ''), min(`+q.since+`) FROM impact_report_recommendation c
JOIN impact_report t ON t.id = c.report_id AND t.status = 'released' AND ($1 = '' OR t.country = $1) WHERE `+q.where, mine, r.today).Scan(&n, &reports, &first, &oldest); err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		url := register + "?status=released"
		if reports == 1 {
			url = register + first + "/#recommendations"
		}
		out = append(out, waitingRow(r, q.id, fmt.Sprintf(q.title, plural(n, "impact report recommendation")), q.description, category, "high", q.action, url, n, momentDay(oldest), q.late))
	}
	return out, nil
}

// donorReleaseTodos is report_todos for the RVP: the donor versions of their
// countries' reports awaiting approval by somebody who neither asked for,
// wrote nor reviewed them.
func donorReleaseTodos(ctx context.Context, s *Service, r *reader) ([]todo, error) {
	regions := []string{}
	if r.scope.SummaryOnly {
		regions = append(regions, r.scope.RegionIDs...)
	}
	list, err := s.records(ctx, `SELECT v.report_id::text, 'donor', v.status, '', '', '', '', v.updated_at FROM impact_report_release v JOIN impact_report t ON t.id = v.report_id
WHERE v.audience = 'donor' AND v.status = 'pending_approval' AND t.status IN ('reviewed', 'released', 'superseded')
  AND $1 NOT IN (COALESCE(v.requested_by_id, ''), COALESCE(t.author_id, ''), COALESCE(t.reviewed_by_id, ''))
  AND (cardinality($2::text[]) = 0 OR t.country IN (SELECT g.country FROM region g WHERE g.id = ANY($2) AND g.country <> '')) ORDER BY v.updated_at, v.id`, r.p.UserID, regions)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	url := "/ia/impact-reports/?status=released"
	if len(list) == 1 {
		url = "/ia/impact-reports/" + list[0].ID + "/#releases"
	}
	return []todo{waitingRow(r, "ia-report-donor-approve", "Approve "+plural(len(list), "donor version")+" of impact reports",
		"Aggregates only, small cells suppressed; approving releases it to donors.", "Reporting & Accountability", "high", "Review Donor Version", url,
		len(list), sinceOf(list), lateDays)}, nil
}
