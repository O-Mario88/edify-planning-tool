// Package crossing keeps the work that countries share in step between
// their copies of Edify: the meetings and cohorts planned for several of
// them, and the counts that come back (internal/parcels). It hands this
// copy's to the front door, takes what is waiting there, and says what
// became of it. A copy that is away gets everything later; nothing is ever
// made twice, because each thing keeps one id in every copy.
package crossing

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/parcels"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teacherlearning"
)

const (
	// Every is how often a copy exchanges, unless it is set otherwise.
	Every = 30 * time.Second
	// What has not changed is handed over again this often, in case the
	// door lost it.
	again = 15 * time.Minute
	// sendAt is how many parcels go in one request.
	sendAt = 100
)

// Post is the line to the other copies (internal/doorlink).
type Post interface {
	// Open are the countries that have Edify now, by code and name.
	Open(ctx context.Context) []country.Neighbour
	Send(ctx context.Context, list []parcels.Parcel) ([]parcels.Receipt, error)
	Waiting(ctx context.Context) ([]parcels.Parcel, error)
	Taken(ctx context.Context, list []parcels.Receipt) error
	Receipts(ctx context.Context, kind string) ([]parcels.Receipt, error)
}

// Worker is one copy's side of the exchange.
type Worker struct {
	Post     Post
	Desk     *desk.Desk
	Meetings *meetings.Service
	Learning *teacherlearning.Service
	Logger   *slog.Logger
	// Every is how often it exchanges; 0 is the usual.
	Every time.Duration

	sent map[string][sha256.Size]byte
	at   time.Time
}

// Run exchanges until ctx ends. ready says whether the tables are there.
func (w *Worker) Run(ctx context.Context, ready func(context.Context) error) {
	every := w.Every
	if every <= 0 {
		every = Every
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if ready(ctx) == nil {
			if err := w.Once(ctx); err != nil && ctx.Err() == nil {
				w.Logger.Warn("shared work was not exchanged with the other countries", slog.String("error", err.Error()))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Once is one round: take first, so that what is sent back counts it.
func (w *Worker) Once(ctx context.Context) error {
	if err := w.take(ctx); err != nil {
		return err
	}
	return w.give(ctx)
}

func (w *Worker) take(ctx context.Context) error {
	list, err := w.Post.Waiting(ctx)
	if err != nil || len(list) == 0 {
		return err
	}
	done := make([]parcels.Receipt, 0, len(list))
	for _, p := range list {
		r := parcels.Receipt{Kind: p.Kind, ID: p.ID, From: p.From, Seq: p.Seq, Taken: true}
		// Each in its own transaction: one that cannot be taken holds no
		// other up, and is tried again on the next round.
		c := w.Desk.System(ctx)
		if err := c.InTx(func() error { return w.apply(c, p) }); err != nil {
			words, said := desk.Said(err)
			if !said {
				w.Logger.Error("something another country sent could not be taken", slog.String("kind", p.Kind), slog.String("id", p.ID), slog.String("from", p.From), slog.String("error", err.Error()))
				words = "It could not be saved there. It is tried again."
			}
			r.Taken, r.Problem = false, words
		}
		done = append(done, r)
	}
	return w.Post.Taken(ctx, done)
}

func (w *Worker) apply(c *desk.Call, p parcels.Parcel) error {
	body, err := p.Open()
	if err != nil {
		return err
	}
	switch x := body.(type) {
	case *parcels.Meeting:
		return w.Meetings.Receive(c, p.From, *x)
	case *parcels.MeetingCounts:
		return w.Meetings.Counted(c, p.From, p.ID, *x)
	case *parcels.Cohort:
		return w.Learning.Receive(c, p.From, *x)
	case *parcels.CohortCounts:
		return w.Learning.Counted(c, p.From, p.ID, *x)
	case *parcels.CountryLearning:
		return w.Learning.Yearly(c, p.From, p.ID, *x)
	}
	return desk.Refuse("This copy of Edify does not know this kind of work yet.")
}

func (w *Worker) give(ctx context.Context) error {
	c := w.Desk.System(ctx)
	var list []parcels.Parcel
	open := w.Post.Open(ctx)
	codes := []string{}
	for _, k := range open {
		codes = append(codes, k.Code)
	}
	if err := c.InTx(func() error {
		if _, err := country.MeetNeighbours(ctx, c.Tx(), open, "crossing"); err != nil {
			return err
		}
		gatherings, err := w.Meetings.Outgoing(c)
		if err != nil {
			return err
		}
		learning, err := w.Learning.Outgoing(c, codes)
		// The cohort goes before the meetings of its teachers.
		list = append(learning, gatherings...)
		return err
	}); err != nil {
		return err
	}
	if w.sent == nil || c.Now.Sub(w.at) > again {
		w.sent, w.at = map[string][sha256.Size]byte{}, c.Now
	}
	name := func(kind, id, to string) string { return kind + " " + id + " " + to }
	fresh := []parcels.Parcel{}
	for _, p := range list {
		if w.sent[name(p.Kind, p.ID, p.To)] != sha256.Sum256(p.Body) {
			fresh = append(fresh, p)
		}
	}
	refused := []parcels.Receipt{}
	for len(fresh) > 0 {
		n := min(sendAt, len(fresh))
		back, err := w.Post.Send(ctx, fresh[:n])
		if err != nil {
			return err
		}
		for _, p := range fresh[:n] {
			w.sent[name(p.Kind, p.ID, p.To)] = sha256.Sum256(p.Body)
		}
		for _, r := range back {
			delete(w.sent, name(r.Kind, r.ID, r.To))
		}
		refused, fresh = append(refused, back...), fresh[n:]
	}
	for kind, note := range map[string]func(*desk.Call, []parcels.Receipt) error{parcels.OfMeeting: w.Meetings.Reached, parcels.OfCohort: w.Learning.Reached} {
		back, err := w.Post.Receipts(ctx, kind)
		if err != nil {
			return err
		}
		for _, r := range refused {
			if r.Kind == kind {
				back = append(back, r)
			}
		}
		c := w.Desk.System(ctx)
		if err := c.InTx(func() error { return note(c, back) }); err != nil {
			return err
		}
	}
	return nil
}
