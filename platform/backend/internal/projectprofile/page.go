package projectprofile

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectspage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

const (
	// pageSize is {% paginate %}'s own.
	pageSize = 50
	dayText  = "2 Jan 2006"

	roleCoordinator = "ProjectCoordinator"
	permConfigure   = "project.configurePriorities"

	// The page's own forms, by PageForm.key.
	formStaff  = "staff"
	formSchool = "school"
)

// countryAssigners is PROJECT_COUNTRY_ASSIGNER_ROLES.
var countryAssigners = []string{"ImpactAssessment", "CountryDirector", "Admin"}

// siblings are the pages under /projects/ that are not a project's.
var siblings = []string{"analytics", "capacity", "create", "export", "filter", "filters-drawer", "monitoring", "my-plan", "planning"}

var kampala = func() *time.Location {
	zone, err := time.LoadLocation(homecountry.ZoneName)
	if err != nil {
		panic("projectprofile: " + err.Error())
	}
	return zone
}()

var address = regexp.MustCompile(`^/projects/([^/]+)(/.*)?$`)

// recordOf splits a project's address into its id and what follows it.
func recordOf(path string) (id, rest string, ok bool) {
	m := address.FindStringSubmatch(strings.TrimSuffix(path, "/"))
	if m == nil || slices.Contains(siblings, m[1]) {
		return "", "", false
	}
	return m[1], m[2], true
}

// Service builds the page and makes its saves.
type Service struct {
	db       schooldirectory.Querier
	now      func() time.Time
	sections *schoolprofile.ScopePages
	places   *projectcapacity.Service
	saves    *saver
}

// NewService is the page over db, with the shared profile sections.
func NewService(db schooldirectory.Querier, now func() time.Time) *Service {
	return &Service{db: db, now: now, sections: schoolprofile.NewScopePages(db, now), places: projectcapacity.NewService(db, now)}
}

// WithClusterCards gives the page its Clusters tab.
func (s *Service) WithClusterCards(c schoolprofile.ClusterCards) *Service {
	s.sections.WithClusterCards(c)
	return s
}

// configures is _can_configure_project_priorities.
func configures(p auth.Principal) bool { return rbac.Grants(p.RoleKey(), permConfigure) }

// owns is _assert_project_owner: a country role, or the coordinator who
// runs the project.
func owns(p auth.Principal, pr project) bool {
	return configures(p) && (slices.Contains(countryAssigners, p.ActiveRole) || (p.StaffProfileID != "" && p.StaffProfileID == pr.manager))
}

// Build answers /projects/<id>; every other path is not a project's page.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	id, rest, ok := recordOf(path)
	if !ok || rest != "" {
		return nil, false, nil
	}
	if !rules.Roles[p.ActiveRole].Page {
		return nil, true, pagegate.ErrNotAvailable
	}
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, s.now())
	if err != nil {
		return nil, true, err
	}
	switch err := s.places.Readable(ctx, p, scope, id); {
	case errors.Is(err, projectcapacity.ErrNoProject):
		return nil, true, pagegate.ErrNotAvailable
	case errors.Is(err, projectcapacity.ErrNotManaged):
		return nil, true, pagegate.ErrForbidden
	case err != nil:
		return nil, true, err
	}
	pr, err := readProject(ctx, s.db, id)
	if err != nil {
		return nil, true, err
	}
	work, err := readDelivery(ctx, s.db, pr)
	if err != nil {
		return nil, true, err
	}
	record := schoolprofile.Record{Kind: "project", Key: id, Name: pr.name, Covers: "Project schools",
		Schools: "s.id IN (SELECT school_id FROM project_school_assignment WHERE project_id = $2)", Args: []any{id},
		WorkColumn: "project_id", Base: "/projects/" + id, Lead: [2]string{"delivery", "Delivery"},
		Labels: map[string]string{"overview": "Summary"}}
	record.Header = header(p, pr, work)
	tab := s.sections.RecordTab(record, query)
	if tab != record.Lead[0] {
		answer, served, err := s.sections.RecordSection(ctx, p, record, query)
		if err != nil || !served {
			return nil, served, err
		}
		answer.Blocks = append([]*screensv1.PageBlock{workspaceNav(pr)}, answer.Blocks...)
		return answer, true, nil
	}
	answer := &screensv1.GetPageResponse{Header: record.Header, Tabs: s.sections.RecordTabs(record, tab), WebPath: record.Base}
	answer.Blocks = append(answer.Blocks, workspaceNav(pr))
	if err := s.deliveryTab(ctx, p, scope, pr, work, query, answer); err != nil {
		return nil, true, err
	}
	return answer, true, nil
}

func header(p auth.Principal, pr project, work delivery) *screensv1.PageHeader {
	h := &screensv1.PageHeader{BackLabel: "Projects", BackHref: "/projects", Eyebrow: "Special Projects", Title: pr.name,
		Description: "Monitoring and execution tracker for specialized initiative.",
		Badges:      []*screensv1.PageBadge{{Text: "Project", Tone: "info"}, {Text: rules.Statuses.label(pr.status), Tone: statusTone(pr.status)}}}
	if rules.Roles[p.ActiveRole].CanExport {
		h.Actions = append(h.Actions, &screensv1.PageAction{Key: "export", Label: "Export", Enabled: true, Download: true,
			Href: "/team-planning-oversight/projects/" + url.PathEscape(pr.id) + "/export"})
	}
	if !owns(p, pr) {
		return h
	}
	base := "/projects/" + url.PathEscape(pr.id)
	remove := &screensv1.PageAction{Key: "delete", Label: "Delete Project", Enabled: true, Href: base + "/delete", Drawer: true}
	if work.filed > 0 {
		remove = &screensv1.PageAction{Key: "delete", Label: "Delete Project", Reason: fmt.Sprintf("%d %s been filed against this Project, "+
			"so it cannot be deleted. Ask the RVP to close it instead.", work.filed, plural(work.filed, "activity has", "activities have"))}
	}
	h.Actions = append(h.Actions,
		&screensv1.PageAction{Key: "edit", Label: "Edit Project", Primary: true, Enabled: true, Href: base + "/edit", Drawer: true}, remove)
	return h
}

// statusTone is project_summary.status_tone.
func statusTone(status string) string {
	switch status {
	case "active", "scaling":
		return "good"
	case "proposed", "under_review", "paused":
		return "caution"
	}
	return "plain"
}

// workspaceNav is partials/projects/workspace_nav.html.
func workspaceNav(pr project) *screensv1.PageBlock {
	id := url.QueryEscape(pr.id)
	t := &screensv1.PageLinkTabs{Label: pr.name, Scrolls: true}
	for i, l := range [][2]string{
		{"Overview", "/projects/" + id}, {"Schools", "/projects/" + id + "#participating-schools"},
		{"Plan", "/projects/planning?project=" + id}, {"Activities", "/projects/my-plan?project=" + id},
		{"Partners", "/projects/planning?project=" + id + "&partner_type=partner"}, {"Budget", "/projects/" + id + "#budget-execution"},
		{"Impact", "/projects/analytics?project=" + id}, {"Issues", "/projects/my-plan?project=" + id + "#project-attention"},
	} {
		t.Tabs = append(t.Tabs, &screensv1.PageLinkTab{Label: l[0], Href: l[1], Active: i == 0})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: t}}
}

// adds is whether the reader may add schools to the project: they configure
// projects, hold schools of their own, manage it or are on its staff.
func adds(p auth.Principal, pr project, staff []priority, own int) bool {
	return configures(p) || own > 0 || p.StaffProfileID != "" && (p.StaffProfileID == pr.manager ||
		slices.ContainsFunc(staff, func(x priority) bool { return x.staffID == p.StaffProfileID }))
}

func (s *Service) deliveryTab(ctx context.Context, p auth.Principal, scope schooldirectory.Scope, pr project, work delivery,
	query url.Values, answer *screensv1.GetPageResponse) error {
	now := s.now()
	coordinator, err := projectspage.CoordinatorName(ctx, s.db, pr.manager)
	if err != nil {
		return err
	}
	schools, err := readSchools(ctx, s.db, pr.id, schooldirectory.OperationalFY(now))
	if err != nil {
		return err
	}
	leaving, err := s.places.MarkLeaving(ctx, p, pr.id, enrolments(schools))
	if err != nil {
		return err
	}
	canWithdraw := false
	for i := range schools {
		schools[i].leaving = leaving[schools[i].ID]
		canWithdraw = canWithdraw || schools[i].leaving.Can()
	}
	priorities, err := readPriorities(ctx, s.db, pr.id)
	if err != nil {
		return err
	}
	own, err := s.places.OwnSchools(ctx, scope)
	if err != nil {
		return err
	}
	canAdd := adds(p, pr, priorities, len(own))
	if canAdd {
		answer.Header.Actions = append(answer.Header.Actions, &screensv1.PageAction{Key: "add_schools", Label: "Add Schools", Enabled: true,
			Href: "/projects/" + url.PathEscape(pr.id) + "/schools/bulk-assign-drawer", Drawer: true})
	}

	answer.Blocks = append(answer.Blocks, overview(pr, work), decision(pr, work, coordinator), figures(len(schools), len(priorities)))
	saves := pagegate.DjangoAbsent(ctx)
	forms := []*screensv1.PageBlock{}
	if configures(p) {
		staff, err := activeStaff(ctx, s.db)
		if err != nil {
			return err
		}
		forms = append(forms, staffForm(staff, saves))
	}
	if canAdd {
		forms = append(forms, schoolForm(own, saves))
	}
	for _, f := range forms {
		f.Group = "project-forms"
	}
	answer.Blocks = append(answer.Blocks, forms...)
	answer.Blocks = append(answer.Blocks, schoolTable(pr, schools, canWithdraw, query))
	acts, bar, err := s.sections.Activities(ctx, p, func(args *[]any) string {
		*args = append(*args, pr.id)
		return fmt.Sprintf("a.project_id = $%d", len(*args))
	}, "project_acts", "Visits, trainings and sessions planned under this project.", query)
	if err != nil {
		return err
	}
	answer.Selection = bar
	if canWithdraw {
		// One bar ticks one kind of record: here it is the schools. Each
		// activity's own menu still reschedules or cancels it.
		dropTicks(acts)
		answer.Selection = &screensv1.PageSelection{Noun: "selected", Actions: []*screensv1.PageSelectionAction{{Label: "Withdraw selected",
			Href: "/projects/" + url.PathEscape(pr.id) + "/schools/bulk-withdraw", Param: "school_ids", Joined: true}}}
	}
	answer.Blocks = append(answer.Blocks, acts, priorityList(priorities), details(pr))
	return nil
}

func dropTicks(b *screensv1.PageBlock) {
	for _, segment := range b.GetSegments().GetSegments() {
		for _, inner := range segment.GetBlocks() {
			for _, row := range inner.GetTable().GetRows() {
				row.PickId, row.PickLabel = "", ""
			}
		}
	}
}

func strip(title, subtitle string, metrics ...*screensv1.PageMetric) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Strip{Strip: &screensv1.PageStrip{Title: title, Subtitle: subtitle, Metrics: metrics}}}
}

// percent is round(closed / total * 100), half to even.
func percent(part, whole int) int {
	if whole == 0 {
		return 0
	}
	return int(math.RoundToEven(float64(part) / float64(whole) * 100))
}

func or(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func overview(pr project, work delivery) *screensv1.PageBlock {
	left := "—"
	if pr.ceiling != nil && *pr.ceiling != 0 {
		left = projectspage.UGX(max(*pr.ceiling-work.planned, 0))
	}
	progress := "N/A"
	if work.total > 0 {
		progress = fmt.Sprintf("%d%%", percent(work.closed, work.total))
	}
	return strip("Delivery overview", or(pr.code, "No project code")+" · "+rules.Categories.label(pr.category)+" · "+rules.SchoolFocuses.label(pr.focus),
		&screensv1.PageMetric{Label: "Delivery progress", Value: progress,
			Helper: fmt.Sprintf("%d of %d activities closed", work.closed, work.total)},
		&screensv1.PageMetric{Label: "Planned budget", Value: projectspage.UGX(work.planned)},
		&screensv1.PageMetric{Label: "Budget remaining", Value: left})
}

func (p project) window() string {
	switch {
	case p.startFY != "" && p.endFY != "":
		return "FY " + p.startFY + " – FY " + p.endFY
	case p.startFY != "":
		return "From FY " + p.startFY
	}
	return "Not set"
}

func decision(pr project, work delivery, coordinator string) *screensv1.PageBlock {
	targets := []string{}
	for _, t := range pr.targets() {
		targets = append(targets, interventionLabel(t))
	}
	ceiling := "Not set"
	if pr.ceiling != nil && *pr.ceiling != 0 {
		ceiling = projectspage.UGX(*pr.ceiling)
	}
	latest := rules.Statuses.label(pr.status) + " · " + or(work.decider, "Not recorded")
	if pr.decidedAt != nil {
		latest += " · " + pr.decidedAt.In(kampala).Format(dayText)
	}
	return panel("Project details and latest decision",
		fields("Coordinator", coordinator, "Target interventions", or(strings.Join(targets, ", "), "Not set"),
			"Measurement window", pr.window(), "Budget ceiling", ceiling, "Latest leadership decision", latest),
		&screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: or(pr.decision, "No leadership note recorded.")}})
}

func fields(pairs ...string) *screensv1.PagePanelItem {
	f := &screensv1.PageFacts{}
	for i := 0; i+1 < len(pairs); i += 2 {
		f.Facts = append(f.Facts, &screensv1.PageFact{Label: pairs[i], Value: pairs[i+1]})
	}
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Fields{Fields: f}}
}

func panel(title string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Items: items}}}
}

func figures(schools, staff int) *screensv1.PageBlock {
	return strip("Project context", "",
		&screensv1.PageMetric{Label: rules.MetricLabels[0], Value: count(schools), Helper: "Cohort schools"},
		&screensv1.PageMetric{Label: rules.MetricLabels[1], Value: count(staff), Helper: "Project priorities"})
}

func schoolTable(pr project, schools []school, canWithdraw bool, query url.Values) *screensv1.PageBlock {
	page := tablepager.Paginate(len(schools), pageSize, query, "portfolio_page")
	awaiting := 0
	for _, sc := range schools {
		if sc.planned == 0 {
			awaiting++
		}
	}
	t := &screensv1.PageTable{Title: "Participating Schools", Count: fmt.Sprintf("%d Schools", len(schools)), Pager: page.Pager,
		EmptyMessage: "No schools assigned to this project yet."}
	if awaiting > 0 {
		t.Count += fmt.Sprintf(" · %d awaiting planning", awaiting)
	}
	for _, label := range []string{"School ID", "School", "District", "School owner", "Added by", "Date added", "Eligibility", "Previous FY SSA",
		"Planning", "Visit", "Training", "Partner", "Action"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: label})
	}
	plain := func(text string) *screensv1.PageCell { return &screensv1.PageCell{Text: text} }
	for _, sc := range schools[page.Start:page.End] {
		profile := "/schools/" + url.PathEscape(or(sc.code, sc.SchoolID))
		planning := plain(sc.planning())
		if sc.planned == 0 {
			planning.Tone = "warning"
		}
		visit := &screensv1.PageCell{Text: sc.visit.Label, Tone: sc.visit.Tone, Badge: true}
		if sc.visit.Next != nil {
			visit.Text += " " + sc.visit.Next.Format("2 Jan")
		}
		actions := []*screensv1.PageAction{{Key: "button", Label: "View Profile", Enabled: true, Href: profile}}
		row := &screensv1.PageRow{}
		if canWithdraw {
			leave := &screensv1.PageAction{Key: "danger", Label: "Withdraw", Enabled: true, Drawer: true,
				Href: "/projects/" + url.PathEscape(pr.id) + "/schools/bulk-withdraw?school_ids=" + url.QueryEscape(sc.SchoolID)}
			if why := sc.leaving.Reason(); why != "" {
				leave = &screensv1.PageAction{Key: "danger", Label: "Withdraw", Reason: why}
			} else {
				row.PickId, row.PickLabel = sc.SchoolID, "Select "+sc.name+" to withdraw"
			}
			actions = append(actions, leave)
		}
		row.Cells = []*screensv1.PageCell{plain(or(sc.code, "—")), {Text: sc.name, Href: profile, Strong: true}, plain(or(sc.district, "—")),
			plain(sc.owner), plain(sc.addedBy), plain(sc.added.In(kampala).Format(dayText)), plain(sc.eligibility), plain(sc.ssa()),
			planning, visit, plain(sc.training), plain(sc.partner), {Actions: actions}}
		t.Rows = append(t.Rows, row)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}
}

func priorityList(list []priority) *screensv1.PageBlock {
	l := &screensv1.PageList{Title: "Assigned Staff Priorities", Subtitle: fmt.Sprintf("%d Staff", len(list)), Empty: "No staff priorities assigned yet."}
	for _, x := range list {
		line := x.role + " · " + rules.Responsibilities.label(x.responsibility)
		if x.due != nil {
			line += " · due " + x.due.Format(dayText)
		}
		l.Items = append(l.Items, &screensv1.PageListItem{Title: x.name, Lines: []string{line},
			Badges: []*screensv1.PageBadge{{Text: "Priority assigned", Tone: "good"}}})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: l}}
}

func details(pr project) *screensv1.PageBlock {
	measured := "Not specified"
	if pr.startFY != "" {
		measured = "FY" + pr.startFY
		if pr.endFY != "" && pr.endFY != pr.startFY {
			measured += " – FY" + pr.endFY
		}
	}
	return panel("Project Details", fields("Project name", pr.name, "Code", or(pr.code, "Not specified"),
		"Category", rules.Categories.label(pr.category), "School focus", rules.SchoolFocuses.label(pr.focus), "Measured", measured))
}
