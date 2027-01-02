package schoolprofile

import (
	"context"
	"net/url"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// What a record's own page (a special project's, a partner organisation's)
// reads here: the shared profile sections over the record's schools, drawn
// as tabs after the page's own, and the list of its planned and completed
// work.

// Record is a page whose first tab is its own and whose other tabs are the
// shared sections (frontend.views.profile_views.profile_context with lead).
type Record struct {
	// Kind picks the sections ("project", "partner"); Covers is what the
	// scope line calls the schools.
	Kind, Key, Name, Covers string
	// Schools is a condition on school s, its arguments numbered from $2.
	Schools string
	Args    []any
	// WorkColumn is the activity column that names this record: only that
	// work is counted. Partner narrows the hand-overs to one Partner's.
	WorkColumn, Partner string
	// Base is the page's address; Lead its own tab; Labels rename a section.
	Base   string
	Lead   [2]string
	Labels map[string]string
	Header *screensv1.PageHeader
}

// RecordTab is the tab a request opens: the page's own unless a section or
// a figure's records are asked for.
func (sp *ScopePages) RecordTab(r Record, query url.Values) string {
	if record, ok := rules.Engine.Scope.Records[query.Get("what")]; ok {
		if contains(rules.Engine.Scope.SectionsOf[r.Kind], record[0]) {
			return record[0]
		}
		return "overview"
	}
	if tab := query.Get("tab"); contains(rules.Engine.Scope.SectionsOf[r.Kind], tab) {
		return tab
	}
	return r.Lead[0]
}

// RecordTabs is the page's strip of tabs with one open.
func (sp *ScopePages) RecordTabs(r Record, active string) []*screensv1.PageTab {
	tabs := []*screensv1.PageTab{{Key: r.Lead[0], Label: r.Lead[1], Active: r.Lead[0] == active}}
	names := map[string]string{}
	for _, section := range rules.Engine.Scope.Sections {
		names[section[0]] = section[1]
	}
	for _, key := range rules.Engine.Scope.SectionsOf[r.Kind] {
		label := names[key]
		if renamed := r.Labels[key]; renamed != "" {
			label = renamed
		}
		tabs = append(tabs, &screensv1.PageTab{Key: key, Label: label, Active: key == active})
	}
	return tabs
}

// RecordSection draws one of the shared sections under the page's own
// header: the scope line, the year and period filters, then the section.
func (sp *ScopePages) RecordSection(ctx context.Context, p auth.Principal, r Record, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	page := scopePage{
		scope: scopeOf{kind: r.Kind, key: r.Key, name: r.Name, covers: r.Covers, where: r.Schools, args: r.Args,
			work: ownWork{column: r.WorkColumn, id: r.Key}, partner: r.Partner},
		base:  r.Base,
		facts: func(*scopeProfile) []*screensv1.PageFact { return nil },
	}
	answer, served, err := sp.s.scopePage(ctx, p, page, query)
	if err != nil || !served {
		return answer, served, err
	}
	// The record's page names what the figures cover where a place's
	// profile shows its facts.
	answer.Blocks[0] = &screensv1.PageBlock{Kind: &screensv1.PageBlock_ScopeLine{ScopeLine: answer.GetHeader().GetDescription()}}
	answer.Header, answer.Tabs, answer.WebPath = r.Header, sp.RecordTabs(r, sp.RecordTab(r, query)), r.Base
	return answer, true, nil
}

// Activities is profile_activities over a record's own work: source picks
// it as a condition on activity a (with its school s and cluster cl),
// appending its arguments; param prefixes the list's query parameters. The
// selection is the bar for ticked rows, or nil.
func (sp *ScopePages) Activities(ctx context.Context, p auth.Principal, source func(args *[]any) string, param, caption string,
	query url.Values) (*screensv1.PageBlock, *screensv1.PageSelection, error) {
	s := sp.s
	now := s.now()
	reader, err := schooldirectory.ResolveScope(ctx, s.db, p, now)
	if err != nil {
		return nil, nil, err
	}
	list, err := s.scopeActivityList(ctx, p, reader, rules.Doors[p.ActiveRole], source, param, query, kampalaDay(now))
	if err != nil {
		return nil, nil, err
	}
	return list.block(caption), list.selection(), nil
}
