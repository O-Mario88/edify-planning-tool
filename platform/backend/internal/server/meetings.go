package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/crossing"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/doorlink"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
	orgschema "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure/schema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todos"
)

// publicBase is where links sent to people outside Edify lead.
func publicBase(cfg config.Config) string {
	if cfg.Loans.PublicBaseURL != "" {
		return cfg.Loans.PublicBaseURL
	}
	return cfg.SignIn.AppBaseURL
}

func meetingService(cfg config.Config, work *activities.Service, files desk.Files) *meetings.Service {
	return &meetings.Service{Work: work, BaseURL: publicBase(cfg), Key: []byte(cfg.JWTSecret), Email: loans.NewMailer(cfg.Loans) != nil, SMS: loans.NewSMSProvider(cfg.Loans) != nil, Files: files, Joined: cfg.Door.URL != ""}
}

// MeetingMessages sends the meetings' invitations and reminders, by the
// providers the server has.
func MeetingMessages(cfg config.Config, pool *pgxpool.Pool, logger *slog.Logger) *meetings.Worker {
	w := &meetings.Worker{Pool: pool, Service: meetingService(cfg, nil, nil), Logger: logger, Now: time.Now,
		Desk: outsideDesk(pool, logger)}
	w.Mail, w.Text = messengers(cfg)
	return w
}

// SharedWork exchanges meetings, cohorts and counts with the copies of Edify
// that other countries keep; nil where this one stands alone.
func SharedWork(cfg config.Config, pool *pgxpool.Pool, door *doorlink.Link, logger *slog.Logger) *crossing.Worker {
	if door == nil {
		return nil
	}
	gatherings := meetingService(cfg, nil, nil)
	return &crossing.Worker{Post: door, Desk: outsideDesk(pool, logger), Meetings: gatherings, Learning: learningService(cfg, pool, gatherings, nil), Logger: logger, Every: cfg.Door.ShareEvery}
}

// RegionSchemaReady is whether the regional organization's tables are there.
func RegionSchemaReady(pool *pgxpool.Pool) func(context.Context) error {
	return func(ctx context.Context) error { return orgschema.Spec.Ready(ctx, pool) }
}

// asks puts what each of these asks of a person on their To-Do list.
func asks(parts ...todos.Outside) todos.Outside {
	return func(ctx context.Context, p auth.Principal) ([]todos.Ask, error) {
		out := []todos.Ask{}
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

func meetingTodos(s *meetings.Pages) todos.Outside {
	return func(ctx context.Context, p auth.Principal) ([]todos.Ask, error) {
		actions, late, err := s.Waiting(ctx, p.UserID)
		if err != nil {
			return nil, err
		}
		out := []todos.Ask{}
		for _, x := range actions {
			out = append(out, todos.Ask{ID: "mact-" + x.ID, Title: x.What, Linked: x.Meeting, Label: "Mark done", URL: meetings.Root + "/actions/" + x.ID + "/done", Due: &x.Due, Category: "Meetings", Shape: meetings.Root + "/actions/{id}/done"})
		}
		for _, x := range late {
			out = append(out, todos.Ask{ID: "mhold-" + x.ID, Title: "Complete a Meeting", Linked: x.Meeting, Label: "Open", URL: meetings.Root + "/" + x.MeetingID, Due: &x.Due, Category: "Meetings", Shape: meetings.Root + "/{id}"})
		}
		return out, nil
	}
}

// programTodos are the reviews, reports and answers the Regional Program
// Lead's pages wait for.
func programTodos(s *programlead.Service) todos.Outside {
	return func(ctx context.Context, p auth.Principal) ([]todos.Ask, error) {
		list, err := s.Waiting(ctx, p)
		if err != nil {
			return nil, err
		}
		out := []todos.Ask{}
		for _, x := range list {
			id := "prog-" + x.Key
			if x.ID != "" {
				id += "-" + x.ID
			}
			out = append(out, todos.Ask{ID: id, Title: x.Title, Linked: x.About, Label: x.Label, URL: x.Page, Due: x.Due, Category: "Regional Program", Shape: x.Shape})
		}
		return out, nil
	}
}
