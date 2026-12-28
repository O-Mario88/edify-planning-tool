package navigation

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/decisionlog"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Service builds the reader's navigation.
type Service struct {
	db    schooldirectory.Querier
	rules Rules
	// region is what a reader's regional position adds to their menu.
	region func(context.Context, auth.Principal) ([]Extra, error)
	// plan is how a reader's position orders their menu, nil for the usual one.
	plan   func(context.Context, auth.Principal) (*Plan, error)
	logger *slog.Logger
}

// Extra is a page a reader's position opens beyond their role's menu. Icon
// is the page key of the existing item whose drawing it uses.
// Section is the group it goes in, REGION where it names none.
type Extra struct{ Label, URL, Icon, Key, Section string }

// WithRegion adds the regional organization's pages to a reader's menu.
func (s *Service) WithRegion(region func(context.Context, auth.Principal) ([]Extra, error), logger *slog.Logger) *Service {
	s.region, s.logger = region, logger
	return s
}

// Entry is one line of a menu a position orders its own way: a kind of work,
// and the pages kept under it, which are drawn as tabs over each other.
type Entry struct {
	Label, URL string
	// Icon is the page key of the existing item whose drawing it uses.
	Icon string
	// Pages are the pages under it, URL among them when it has a tab. Also
	// are further addresses it is the open one on.
	Pages []Page
	Also  []string
	// Bottom is whether the phone's bottom bar holds it.
	Bottom bool
}

// Page is a tab of an entry. Label is its own name there; empty keeps the
// menu's. Always is for a page every reader in the position opens, which no
// other menu lists: it is a tab without being looked for.
type Page struct {
	URL, Label string
	Always     bool
}

// Plan is how a position orders its menu: its entries, the pages about the
// reader themself, which the account menu opens, and the pages it leaves out
// because another of its pages opens them.
type Plan struct {
	Entries []Entry
	Account []Page
	Folded  []string
}

// WithPlan orders the menu of the readers plan answers for.
func (s *Service) WithPlan(plan func(context.Context, auth.Principal) (*Plan, error)) *Service {
	s.plan = plan
	return s
}

// arrange puts a menu in its reader's own order. A page the plan does not
// name keeps a place in a last group, so that a new one is never lost.
func (s *Service) arrange(ctx context.Context, p auth.Principal, out *screensv1.GetNavigationResponse) {
	if s.plan == nil {
		return
	}
	plan, err := s.plan(ctx, p)
	if err != nil {
		s.logger.WarnContext(ctx, "a menu was left in its usual order", slog.String("error", err.Error()))
		return
	}
	if plan == nil {
		return
	}
	trim := func(url string) string { return strings.TrimSuffix(url, "/") }
	left := []*screensv1.NavItem{}
	for _, section := range out.Sections {
		for _, item := range section.Items {
			if !slices.Contains(plan.Folded, trim(item.Url)) {
				left = append(left, item)
			}
		}
	}
	take := func(p Page, icon string) *screensv1.NavItem {
		i := slices.IndexFunc(left, func(x *screensv1.NavItem) bool { return trim(x.Url) == p.URL })
		if i < 0 {
			if p.Always {
				return &screensv1.NavItem{Label: p.Label, Url: p.URL, IconSvg: s.rules.Icons[s.icon(icon)]}
			}
			return nil
		}
		x := left[i]
		left = slices.Delete(left, i, i+1)
		x.Label = cmp.Or(p.Label, x.Label)
		return x
	}
	main := &screensv1.NavSection{}
	out.Bottom = nil
	for _, e := range plan.Entries {
		item := &screensv1.NavItem{Label: e.Label, Url: e.URL, IconSvg: s.rules.Icons[s.icon(e.Icon)], PageKey: "entry_" + strings.ToLower(strings.ReplaceAll(e.Label, " ", "_")), Also: e.Also}
		for _, p := range e.Pages {
			if x := take(p, e.Icon); x != nil {
				item.Pages = append(item.Pages, x)
			}
		}
		if len(item.Pages) == 0 {
			take(Page{URL: e.URL}, "") // Its own page is the entry itself.
		}
		main.Items = append(main.Items, item)
		if e.Bottom {
			out.Bottom = append(out.Bottom, item)
		}
	}
	out.Sections = []*screensv1.NavSection{main}
	for _, p := range plan.Account {
		if x := take(p, ""); x != nil {
			out.Account = append(out.Account, x)
		}
	}
	if len(left) > 0 {
		out.Sections = append(out.Sections, &screensv1.NavSection{Label: "MORE", Items: left})
	}
}

// addRegion puts the regional pages after the menu's first group. A menu
// without them still serves, so a failure only leaves them out.
func (s *Service) addRegion(ctx context.Context, p auth.Principal, out *screensv1.GetNavigationResponse) {
	if s.region == nil {
		return
	}
	list, err := s.region(ctx, p)
	if err != nil {
		s.logger.WarnContext(ctx, "the regional pages were left out of a menu", slog.String("error", err.Error()))
		return
	}
	if len(list) == 0 {
		return
	}
	groups := []*screensv1.NavSection{}
	for _, x := range list {
		label := cmp.Or(x.Section, "REGION")
		i := slices.IndexFunc(groups, func(g *screensv1.NavSection) bool { return g.Label == label })
		if i < 0 {
			i, groups = len(groups), append(groups, &screensv1.NavSection{Label: label})
		}
		section := groups[i]
		section.Items = append(section.Items, &screensv1.NavItem{Label: x.Label, Url: x.URL, IconSvg: s.rules.Icons[s.icon(x.Icon)], PageKey: x.Key})
	}
	at := min(1, len(out.Sections))
	out.Sections = slices.Insert(out.Sections, at, groups...)
}

// icon is the drawing the existing item with a page key uses.
func (s *Service) icon(key string) int {
	for _, role := range slices.Sorted(maps.Keys(s.rules.Roles)) {
		menu := s.rules.Roles[role]
		for _, item := range menu.items() {
			if item.PageKey == key {
				return item.Icon
			}
		}
	}
	return 0
}

// NewService reads partner teams through db.
func NewService(db schooldirectory.Querier) *Service {
	return &Service{db: db, rules: rules}
}

// Build answers the reader's navigation, including staff working in an acting
// capacity. served is false where the existing application still answers: a
// role or acting policy key the rules do not name, and a Partner Admin on a
// team whose partner record is not theirs (whether they lead it is the
// existing partner scope's).
func (s *Service) Build(ctx context.Context, p auth.Principal) (*screensv1.GetNavigationResponse, bool, error) {
	if p.InActingAppointment {
		if p.Acting == nil {
			return nil, false, nil
		}
		menu, ok := s.rules.Acting[p.Acting.RoleKey]
		if !ok {
			return nil, false, nil
		}
		return s.response(menu), true, nil
	}
	menu, ok := s.rules.Roles[p.ActiveRole]
	if !ok {
		return nil, false, nil
	}
	member, err := decisionlog.PartnerTeamMember(ctx, s.db, p, s.rules.PartnerTeam)
	switch {
	case err != nil:
		return nil, false, err
	case member == decisionlog.Undecided:
		return nil, false, nil
	case member == decisionlog.TeamMember:
		if menu, ok = s.rules.TeamMembers[p.ActiveRole]; !ok {
			return nil, false, nil
		}
	}
	out := s.response(menu)
	s.addRegion(ctx, p, out)
	s.arrange(ctx, p, out)
	return out, true, nil
}

// response is a fresh message for one menu; nothing in it is shared.
func (s *Service) response(menu Menu) *screensv1.GetNavigationResponse {
	out := &screensv1.GetNavigationResponse{Bottom: s.items(menu.Bottom)}
	for _, section := range menu.Sections {
		out.Sections = append(out.Sections, &screensv1.NavSection{Label: section.Label, Items: s.items(section.Items)})
	}
	return out
}

func (s *Service) items(items []Item) []*screensv1.NavItem {
	out := make([]*screensv1.NavItem, 0, len(items))
	for _, item := range items {
		out = append(out, &screensv1.NavItem{
			Label:   item.Label,
			Url:     item.URL,
			IconSvg: s.rules.Icons[item.Icon],
			PageKey: item.PageKey,
			Native:  item.Native,
		})
	}
	return out
}
