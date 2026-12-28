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

// programLeadMenu orders the menu of somebody whose one regional position is
// Regional Program Lead, by that position's own pages.
func programLeadMenu(q orgstructure.Querier) func(context.Context, auth.Principal) (*navigation.Plan, error) {
	return func(ctx context.Context, p auth.Principal) (*navigation.Plan, error) {
		if p.InActingAppointment || !slices.Contains(orgstructure.Planners, p.ActiveRole) {
			return nil, nil
		}
		y, m, d := time.Now().In(homecountry.Zone()).Date()
		access, err := orgstructure.Resolve(ctx, q, p, time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
		if err != nil {
			return nil, err
		}
		if len(access.Held) == 0 || slices.ContainsFunc(access.Held, func(a orgstructure.Appointment) bool { return a.Position.Key != orgstructure.RPL }) {
			return nil, nil
		}
		return &navigation.Plan{Groups: programlead.Layout, Folded: programlead.Folded}, nil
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
