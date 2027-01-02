package server

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teacherlearning"
	teacherschema "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teacherlearning/schema"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todos"
)

// learningService is teacher online learning over the shared meetings.
func learningService(cfg config.Config, pool *pgxpool.Pool, gatherings *meetings.Service, files desk.Files) *teacherlearning.Service {
	return &teacherlearning.Service{DB: pool, Now: time.Now, Files: files, Meetings: gatherings, BaseURL: publicBase(cfg), Key: []byte(cfg.JWTSecret),
		Email: loans.NewMailer(cfg.Loans) != nil, SMS: loans.NewSMSProvider(cfg.Loans) != nil}
}

// outsideDesk saves what somebody without an account, or a worker, does.
func outsideDesk(pool *pgxpool.Pool, logger *slog.Logger) *desk.Desk {
	return &desk.Desk{Pool: pool, Push: plreview.PushReadinessFrom(os.Getenv, os.ReadFile).QueueCopy, Logger: logger, Now: time.Now, Zone: homecountry.Zone()}
}

// TeacherMessages sends what teachers are written about their courses.
func TeacherMessages(cfg config.Config, pool *pgxpool.Pool, logger *slog.Logger) *teacherlearning.Sender {
	mail, text := messengers(cfg)
	return &teacherlearning.Sender{Desk: outsideDesk(pool, logger), Mail: mail, Text: text, Logger: logger, Now: time.Now}
}

// messengers are the providers the server has; nil where it has none.
func messengers(cfg config.Config) (mail meetings.Mailer, text meetings.Texter) {
	if m := loans.NewMailer(cfg.Loans); m != nil {
		mail = func(ctx context.Context, to, subject, body string) (string, error) {
			return m.Send(ctx, loans.Message{To: to, Subject: subject, Text: body})
		}
	}
	if sms := loans.NewSMSProvider(cfg.Loans); sms != nil {
		text = sms.Send
	}
	return mail, text
}

// TeacherSchemaReady is whether teacher online learning's tables are there.
func TeacherSchemaReady(pool *pgxpool.Pool) func(context.Context) error {
	return func(ctx context.Context) error { return teacherschema.Spec.Ready(ctx, pool) }
}

func learningTodos(s *teacherlearning.Service) todos.Outside {
	return func(ctx context.Context, p auth.Principal) ([]todos.Ask, error) {
		list, err := s.Waiting(ctx, p)
		if err != nil {
			return nil, err
		}
		out := make([]todos.Ask, 0, len(list))
		for _, x := range list {
			out = append(out, todos.Ask{ID: x.ID, Title: x.Title, Linked: x.About, Label: x.Label, URL: x.URL, Due: x.Due, Category: "Teacher online learning", Shape: x.Shape})
		}
		return out, nil
	}
}
