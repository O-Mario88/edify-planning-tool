// Package activitypages is one activity's own reading pages: its evidence
// packet (/activities/{id}/evidence/detail, my_plan_views.
// evidence_packet_view) and its timeline (/activities/{id}/timeline).
//
// The existing application has two timelines a slash apart: Impact
// Assessment's (ia_views.activity_timeline_view, with the slash), and the
// drawer My Plan opens (my_plan_views.activity_timeline_drawer_view). A
// phone or browser asks for either spelling, so the reader decides here: who
// may open Impact Assessment's, for work in its reach, reads that one;
// everyone else reads My Plan's.
//
// It is also where Impact Assessment reads one activity to decide it
// (review.go).
package activitypages

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/calendarpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

var (
	evidencePath = regexp.MustCompile(`^/activities/([a-z0-9][a-z0-9_-]*)/evidence/detail/?$`)
	timelinePath = regexp.MustCompile(`^/activities/([a-z0-9][a-z0-9_-]*)/timeline/?$`)
)

const (
	stamp = "Jan 02, 2006 15:04"
	day   = "Jan 02, 2006"
)

// Service builds the pages.
type Service struct {
	db  schooldirectory.Querier
	now func() time.Time
	// flags is what looks wrong in each of a partner's activities.
	flags func(context.Context, []string) (map[string][]string, error)
}

// WithFlags puts what looks wrong on a partner's evidence review.
func (s *Service) WithFlags(read func(context.Context, []string) (map[string][]string, error)) *Service {
	s.flags = read
	return s
}

// NewService is the pages over db.
func NewService(db schooldirectory.Querier, now func() time.Time) *Service {
	return &Service{db: db, now: now}
}

// Build answers the pages; every other path is not its own.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, _ url.Values) (*screensv1.GetPageResponse, bool, error) {
	if m := evidencePath.FindStringSubmatch(path); m != nil {
		page, err := s.packet(ctx, p, m[1])
		return page, true, err
	}
	if m := timelinePath.FindStringSubmatch(path); m != nil {
		page, err := s.timeline(ctx, p, m[1])
		return page, true, err
	}
	if m := workspacePath.FindStringSubmatch(path); m != nil {
		page, err := s.workspace(ctx, p, m[1])
		return page, true, err
	}
	if m := partnerPath.FindStringSubmatch(path); m != nil {
		page, err := s.partnerReview(ctx, p, m[1])
		return page, true, err
	}
	return nil, false, nil
}

// work is the activity a page is about.
type work struct {
	id, kind, status, delivery, evidence, salesforce string
	schoolID, schoolName, code, clusterName          string
	planned                                          *time.Time
	created, updated                                 time.Time
}

func (a work) label() string { return calendarpage.ActivityTypeLabel(a.kind) }

// place is the school, or the cluster when the work is at no one school.
func (a work) place() string {
	if a.schoolID != "" {
		return a.schoolName
	}
	return a.clusterName
}

func (s *Service) read(ctx context.Context, id string) (a work, err error) {
	err = s.db.QueryRow(ctx, `
SELECT a.id, a.activity_type, a.status, COALESCE(a.delivery_type, ''), COALESCE(a.evidence_status, ''), COALESCE(a.salesforce_activity_id, ''),
  COALESCE(sc.id, ''), COALESCE(sc.name, ''), COALESCE(CASE WHEN sc.deleted_at IS NULL THEN sc.school_id END, ''), COALESCE(cl.name, ''),
  a.planned_date, a.created_at, a.updated_at
FROM activity a LEFT JOIN school sc ON sc.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id
WHERE a.id = $1 AND a.deleted_at IS NULL`, id).
		Scan(&a.id, &a.kind, &a.status, &a.delivery, &a.evidence, &a.salesforce, &a.schoolID, &a.schoolName, &a.code, &a.clusterName, &a.planned, &a.created, &a.updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, pagegate.ErrNotAvailable
	}
	if err != nil {
		return a, fmt.Errorf("activitypages: reading the activity: %w", err)
	}
	return a, nil
}

// opens is whether the reader's role may open a page at all.
func (s *Service) opens(ctx context.Context, p auth.Principal, link string) (bool, error) {
	member, err := partnerassigned.IsTeamMember(ctx, s.db, p)
	return err == nil && pageaccess.CanOpen(p.ActiveRole, member, link), err
}

// mine is the activity for a reader of My Plan: refused when the role does
// not open My Plan or the work is not theirs to read.
func (s *Service) mine(ctx context.Context, p auth.Principal, id string) (work, error) {
	yes, err := s.opens(ctx, p, "/my-plan")
	if err != nil {
		return work{}, err
	}
	if yes {
		yes, err = partnerassigned.ActivityVisible(ctx, s.db, p, id, s.now())
		if err != nil {
			return work{}, err
		}
	}
	if !yes {
		return work{}, pagegate.ErrNotAvailable
	}
	return s.read(ctx, id)
}

func (s *Service) schoolFact(ctx context.Context, p auth.Principal, a work) (*screensv1.PageFact, error) {
	f := &screensv1.PageFact{Label: "School / Cluster", Value: "Cluster-wide"}
	if a.schoolID == "" {
		if a.clusterName != "" {
			f.Value = a.clusterName
		}
		return f, nil
	}
	f.Label, f.Value = "School", a.schoolName
	link := "/schools/" + a.schoolID
	yes, err := s.opens(ctx, p, link)
	if yes {
		f.Href = link
	}
	return f, err
}

func local(t time.Time) time.Time { return t.In(calendarpage.Location()) }

func badge(text, tone string) *screensv1.PageBadge {
	return &screensv1.PageBadge{Text: text, Tone: tone}
}

func (a work) statusBadge() *screensv1.PageBadge {
	return badge(coreschools.WorkStatusLabel(a.delivery, a.status), "primary")
}

func page(h *screensv1.PageHeader, path string, blocks ...*screensv1.PageBlock) *screensv1.GetPageResponse {
	return &screensv1.GetPageResponse{Header: h, Blocks: blocks, Tabs: []*screensv1.PageTab{}, Dialogs: []*screensv1.PageDialog{}, WebPath: path}
}

func facts(title string, list ...*screensv1.PageFact) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Badges: []*screensv1.PageBadge{},
		Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Fields{Fields: &screensv1.PageFacts{Facts: list}}}}}}}
}

func fact(label, value string) *screensv1.PageFact {
	return &screensv1.PageFact{Label: label, Value: value}
}

// sentence is a stored word as a title: "evidence_upload" reads "Evidence
// upload".
func sentence(v string) string {
	v = strings.ReplaceAll(v, "_", " ")
	if v == "" {
		return v
	}
	return strings.ToUpper(v[:1]) + strings.ToLower(v[1:])
}
