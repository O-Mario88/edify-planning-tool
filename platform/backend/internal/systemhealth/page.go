// Package systemhealth draws System Health (/system-health) in Go once the
// existing application no longer runs: test data in a live database, the
// audit chain, the scheduling rules, the background jobs, the time staff
// spend on the platform, slow pages, the event queue, the outside systems,
// the data-quality queues, locked accounts, unmatched SSA rows, professional
// development, and the ledger of every operational exception. It reads and
// never writes, counts records and names none of them but a locked
// account's address and a course's person, as the existing page does.
//
// Two of the existing page's sections check that application's own source
// code (its page addresses' guards and its templates' design rules). Their
// Go counterparts run before a release, not on this page.
//
// The lists the counts use are exported to rules.json by
// `manage.py export_system_health_rules`.
package systemhealth

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
)

// Path is the page this package answers.
const Path = "/system-health"

//go:embed rules.json
var rulesJSON []byte

var rules = func() (r struct {
	PageRoles          []string            `json:"page_roles"`
	Lists              map[string][]string `json:"lists"`
	AssessmentCostedAs string              `json:"assessment_costed_as"`
	FieldRoles         []string            `json:"field_roles"`
	CeilingSeconds     int                 `json:"ceiling_seconds"`
	Jobs               map[string]struct {
		Does string `json:"does"`
		Runs string `json:"runs"`
	} `json:"jobs"`
}) {
	if err := json.Unmarshal(rulesJSON, &r); err != nil || len(r.PageRoles) == 0 || len(r.Lists) == 0 {
		panic(fmt.Sprintf("systemhealth: the embedded rules are unreadable: %v", err))
	}
	return r
}()

// Facts are what the gateway was started with.
type Facts struct {
	// Production says this copy serves live data.
	Production bool
	// Telemetry says requests are being noted (INTERACTION_TELEMETRY_ENABLED).
	Telemetry bool
	// Salesforce and NetSuite say each system's sync is switched on.
	Salesforce, NetSuite bool
}

// Service answers System Health.
type Service struct {
	db           schooldirectory.Querier
	facts        Facts
	missingLines func(ctx context.Context) (int, error)
	now          func() time.Time
}

// NewService is the page over db. missingLines counts the activities whose
// budget lines are missing, as the Admin dashboard does.
func NewService(db schooldirectory.Querier, facts Facts, missingLines func(ctx context.Context) (int, error), now func() time.Time) *Service {
	return &Service{db: db, facts: facts, missingLines: missingLines, now: now}
}

const (
	good = "success"
	warn = "warning"
	bad  = "danger"
)

// partsAtOnce is how many of the page's parts are read side by side.
const partsAtOnce = 4

// reading is one draw of the page: its moment and the lists the counts use.
type reading struct {
	*Service
	at   time.Time
	args pgx.NamedArgs
}

// Build answers /system-health when the existing application is absent;
// every other path is not its own.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if path != Path || !pagegate.DjangoAbsent(ctx) {
		return nil, false, nil
	}
	if !slices.Contains(rules.PageRoles, p.ActiveRole) {
		return nil, true, pagegate.ErrNotAvailable
	}
	now := s.now().In(homecountry.Zone())
	r := reading{Service: s, at: now, args: pgx.NamedArgs{"fy": schooldirectory.OperationalFY(now), "today": now.Format(time.DateOnly), "now": now,
		"zone": homecountry.Zone().String(), "country": homecountry.Current().Name, "assessment_costed_as": rules.AssessmentCostedAs}}
	for name, list := range rules.Lists {
		r.args[name] = list
	}
	parts := []struct {
		title string
		draw  func(context.Context) (*screensv1.PageBlock, error)
	}{
		{"Operational Exception Ledger", func(ctx context.Context) (*screensv1.PageBlock, error) { return r.exceptions(ctx, query) }},
		{"Data Leakage Scan", r.leakage},
		{"Audit Chain Integrity", r.auditChain},
		{"Scheduling Rules", r.scheduling},
		{"Background Automation", r.automation},
		{"Staff Time Standard", r.staffTime},
		{"Route Performance", r.routes},
		{"Durable Outbox", r.outbox},
		{"External Integrations", r.integrations},
		{"Data Quality Queues", r.dataQuality},
		{"Authentication Lockout", r.lockout},
		{"Unmatched SSA Queue", r.unmatched},
		{"Professional Development", r.development},
	}
	blocks := make([]*screensv1.PageBlock, len(parts))
	var drawing errgroup.Group
	drawing.SetLimit(partsAtOnce)
	for i, part := range parts {
		drawing.Go(func() error {
			block, err := part.draw(ctx)
			if err != nil {
				// A part that cannot be read says so and leaves the others: this
				// page is where people look when something fails.
				block = pagedraw.Card(part.title, "", pagedraw.Text("This check could not be read: "+err.Error(), bad))
			}
			blocks[i] = block
			return nil
		})
	}
	_ = drawing.Wait() // No part answers an error.
	return pagedraw.Page(Path, &screensv1.PageHeader{Eyebrow: "System Monitor", Title: "System Health & Integrity",
		Description: "Autonomous monitoring of workflow exceptions, audit integrity and data-leakage safeguards.",
		Actions: []*screensv1.PageAction{
			{Key: "platform", Label: "Platform Health", Enabled: true, Href: "/platform-health"},
			{Key: "delivery", Label: "Notification delivery health", Enabled: true, Href: "/system-health/notifications"},
		}}, blocks...), true, nil
}

// line is one line of a section.
func line(label, meta, value, tone string) *screensv1.PageDataRow {
	return &screensv1.PageDataRow{Label: label, Meta: meta, Value: value, Tone: tone}
}

func lines(rows ...*screensv1.PageDataRow) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Rows{Rows: &screensv1.PageDataRows{Rows: rows}}}
}

func plural(n int64, word string) string {
	switch {
	case n == 1:
		return "1 " + word
	case word == "Batch":
		return fmt.Sprintf("%d Batches", n)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// rowsPerPage keeps the whole ledger on one page: an exception out of sight
// is one nobody works.
const rowsPerPage = 60

func (r reading) exceptions(ctx context.Context, query url.Values) (*screensv1.PageBlock, error) {
	queries := make([]string, len(ledger))
	for i, e := range ledger {
		queries[i] = e.count
	}
	counts, err := r.counts(ctx, queries, r.args)
	if err != nil {
		return nil, err
	}
	missing, err := r.missingLines(ctx)
	if err != nil {
		return nil, err
	}
	t := pagedraw.Table("Operational Exception Ledger", "No checks available.", "Check", "What it means", "Result")
	t.Subtitle = "FY" + r.args["fy"].(string) + " checks"
	open := 0
	for i, e := range ledger {
		n := counts[i]
		if e.count == "" {
			n = int64(missing)
		}
		row := pagedraw.Row(fmt.Sprintf("%d. %s", i+1, e.title), e.about, "Clean")
		row.Cells[1].Href = e.href
		result := row.Cells[2]
		result.Badge, result.Tone = true, "green"
		if n > 0 {
			open++
			result.Text, result.Tone = plural(n, e.unit), "rose"
			if e.unit == "Missing" {
				result.Text = "Missing"
			}
		}
		t.Rows = append(t.Rows, row)
	}
	t.Subtitle += fmt.Sprintf(": %d of %d need attention", open, len(ledger))
	shown := tablepager.Paginate(len(t.Rows), rowsPerPage, query, "page")
	t.Rows, t.Pager = t.Rows[shown.Start:shown.End], shown.Pager
	return pagedraw.Block(t), nil
}
