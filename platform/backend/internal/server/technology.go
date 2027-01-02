package server

import (
	"context"
	"slices"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todos"
)

type menu func(context.Context, auth.Principal) ([]navigation.Extra, error)

// regionMenu is the pages a reader's position opens, one set after another.
func regionMenu(parts ...menu) menu {
	return func(ctx context.Context, p auth.Principal) ([]navigation.Extra, error) {
		out := []navigation.Extra{}
		for _, part := range parts {
			more, err := part(ctx, p)
			if err != nil {
				return nil, err
			}
			out = append(out, more...)
		}
		return out, nil
	}
}

// programLeadOnly is whether somebody's one regional position is Regional
// Program Lead.
func programLeadOnly(q orgstructure.Querier) func(context.Context, auth.Principal) (bool, error) {
	return func(ctx context.Context, p auth.Principal) (bool, error) {
		if p.InActingAppointment || !slices.Contains(orgstructure.Planners, p.ActiveRole) {
			return false, nil
		}
		y, m, d := time.Now().In(homecountry.Zone()).Date()
		access, err := orgstructure.Resolve(ctx, q, p, time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
		if err != nil || len(access.Held) == 0 {
			return false, err
		}
		return !slices.ContainsFunc(access.Held, func(a orgstructure.Appointment) bool { return a.Position.Key != orgstructure.RPL }), nil
	}
}

// programLeadMenu orders the menu of somebody whose one regional position is
// Regional Program Lead, by that position's own pages.
func programLeadMenu(q orgstructure.Querier) func(context.Context, auth.Principal) (*navigation.Plan, error) {
	return func(ctx context.Context, p auth.Principal) (*navigation.Plan, error) {
		if only, err := programLeadOnly(q)(ctx, p); err != nil || !only {
			return nil, err
		}
		return &navigation.Plan{Entries: programlead.Layout, Account: programlead.Personal, Folded: programlead.Folded}, nil
	}
}

// either is whether any of some tests holds.
func either(tests ...func(context.Context, auth.Principal) (bool, error)) func(context.Context, auth.Principal) (bool, error) {
	return func(ctx context.Context, p auth.Principal) (bool, error) {
		for _, test := range tests {
			if yes, err := test(ctx, p); yes || err != nil {
				return yes, err
			}
		}
		return false, nil
	}
}

// menus is the first plan that answers for a reader.
func menus(plans ...func(context.Context, auth.Principal) (*navigation.Plan, error)) func(context.Context, auth.Principal) (*navigation.Plan, error) {
	return func(ctx context.Context, p auth.Principal) (*navigation.Plan, error) {
		for _, plan := range plans {
			if found, err := plan(ctx, p); found != nil || err != nil {
				return found, err
			}
		}
		return nil, nil
	}
}

// technologyTodos puts what EdTech asks of a person on their To-Do list.
func technologyTodos(s *edtech.Service) todos.Outside {
	return func(ctx context.Context, p auth.Principal) ([]todos.Ask, error) {
		list, err := s.Waiting(ctx, p)
		if err != nil {
			return nil, err
		}
		out := make([]todos.Ask, 0, len(list))
		for _, x := range list {
			out = append(out, todos.Ask{ID: x.ID, Title: x.Title, Linked: x.About, Label: x.Label, URL: x.URL, Due: x.Due})
		}
		return out, nil
	}
}
