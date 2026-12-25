package schoolprofile

import (
	"context"
	"fmt"
	"net/url"
	"slices"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const schoolPrefix = "/schools/"

// schoolRecords draws /schools/<id>?what=…: the records behind a figure of
// one school's profile, under the profile's own header and tabs.
func (sp *ScopePages) schoolRecords(ctx context.Context, p auth.Principal, key string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	record, known := rules.Engine.Scope.Records[query.Get("what")]
	if !known {
		return nil, false, nil
	}
	doors := rules.Doors[p.ActiveRole]
	if !doors.Profile {
		return nil, true, pagegate.ErrNotAvailable
	}
	s := sp.s
	now := s.now()
	reader, err := schooldirectory.ResolveScope(ctx, s.db, p, now)
	if err != nil {
		return nil, true, err
	}
	id, err := schooldirectory.Openable(ctx, s.db, p, reader, key, rules.ClosedStatuses, doors.Take)
	if err != nil {
		return nil, true, err
	}
	if id == "" {
		return nil, true, ErrNotFound
	}
	sc, err := s.load(ctx, id)
	if err != nil {
		return nil, true, err
	}
	header, err := s.header(ctx, p, reader, sc, now)
	if err != nil {
		return nil, true, err
	}
	base := schoolPrefix + id
	scope := scopeOf{kind: "school", key: id, name: sc.Name, covers: "Single school", where: "s.id = $2", args: []any{id}}
	answer, served, err := s.scopePage(ctx, p, scopePage{scope: scope, base: base,
		facts: func(*scopeProfile) []*screensv1.PageFact { return nil }}, query)
	if err != nil || !served {
		return answer, served, err
	}
	home := record[0]
	if !contains(rules.Engine.Scope.SectionsOf["school"], home) {
		home = "overview"
	}
	answer.Header, answer.Tabs, answer.WebPath = header, tabs(sc, home), base
	return answer, true, nil
}

// visibleTo is profile_activities.visible_to: a place's activities narrowed
// to the reader's own reach. A country reader keeps every one.
func (s *Service) visibleTo(ctx context.Context, reader schooldirectory.Scope, source func(args *[]any) string) (func(args *[]any) string, error) {
	if reader.CountryScope {
		return source, nil
	}
	clusters, _, err := schooldirectory.ScopeGeography(ctx, s.db, reader)
	if err != nil {
		return nil, err
	}
	mine := []string{}
	for _, id := range []string{reader.StaffID, reader.UserID} {
		if id != "" {
			mine = append(mine, id)
		}
	}
	// A person's work is written in either id space.
	staff := append(slices.Clone(mine), reader.SupervisedStaffIDs...)
	rows, err := s.db.Query(ctx, `SELECT user_id FROM staff_profile WHERE id = ANY($1) AND user_id IS NOT NULL`, reader.SupervisedStaffIDs)
	if err != nil {
		return nil, fmt.Errorf("schoolprofile: reading the reader's team: %w", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		staff = append(staff, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return func(args *[]any) string {
		where := source(args)
		*args = append(*args, reader.SchoolIDs, clusters, staff, mine)
		n := len(*args)
		return fmt.Sprintf("(%s) AND (a.school_id = ANY($%d) OR a.cluster_id = ANY($%d) OR a.responsible_staff_id = ANY($%d) OR a.monitored_by_staff_id = ANY($%d))",
			where, n-3, n-2, n-1, n)
	}, nil
}
