package deadlock

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

func TestARequestADeadlockUndidIsMadeAgain(t *testing.T) {
	undone, other := &pgconn.PgError{Code: "40P01"}, errors.New("not saved")
	for _, x := range []struct {
		name  string
		does  func(w *watch, try int) error
		tries int
		fails bool
	}{
		{"a save", func(*watch, int) error { return nil }, 1, false},
		{"a refusal", func(*watch, int) error { return other }, 1, true},
		{"undone once", func(w *watch, try int) error {
			if try == 1 {
				w.saw(undone)
				return other
			}
			return nil
		}, 2, false},
		{"always undone", func(w *watch, _ int) error { w.saw(undone); return other }, tries, true},
		{"undone after a step was kept", func(w *watch, _ int) error { w.kept.Store(true); w.saw(undone); return other }, 1, true},
		{"undone in work the save did without", func(w *watch, _ int) error { w.saw(undone); return nil }, 1, false},
	} {
		t.Run(x.name, func(t *testing.T) {
			made := 0
			request := connect.NewRequest(&screensv1.SaveDrawerRequest{Path: "/my-plan/a/cancel-drawer"})
			_, err := Interceptor(slog.New(slog.DiscardHandler))(func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
				made++
				message := r.Any().(*screensv1.SaveDrawerRequest)
				if message.GetPath() != "/my-plan/a/cancel-drawer" {
					t.Errorf("try %d was given %q", made, message.GetPath())
				}
				message.Path = "changed by the handler"
				return nil, x.does(watched(ctx), made)
			})(t.Context(), request)
			if made != x.tries || (err != nil) != x.fails {
				t.Errorf("made %d times, error %v; want %d, failing %v", made, err, x.tries, x.fails)
			}
		})
	}
}

func TestOnlyACommitOfWritesIsKept(t *testing.T) {
	for _, x := range []struct {
		name  string
		runs  []string
		tag   string
		keeps bool
	}{
		{"a read", []string{"SELECT gateway_day_money.not_fundable()"}, "SELECT 1", false},
		{"a read-only transaction", []string{"begin read only", "commit"}, "COMMIT", false},
		{"a save", []string{"begin isolation level read committed read write", "commit"}, "COMMIT", true},
		{"a save given up", []string{"begin read write", "rollback"}, "ROLLBACK", false},
		{"a commit that rolled back", []string{"begin read write", "commit"}, "ROLLBACK", false},
	} {
		w := &watch{}
		ctx, conn := context.WithValue(t.Context(), watchKey{}, w), &pgx.Conn{}
		for _, sql := range x.runs {
			at := Tracer{}.TraceQueryStart(ctx, conn, pgx.TraceQueryStartData{SQL: sql})
			Tracer{}.TraceQueryEnd(at, conn, pgx.TraceQueryEndData{CommandTag: pgconn.NewCommandTag(x.tag)})
		}
		if w.kept.Load() != x.keeps {
			t.Errorf("%s: kept %v, want %v", x.name, w.kept.Load(), x.keeps)
		}
	}
}

// The reader's presence is stamped before each save and commits by itself;
// the save is still made again.
func TestAWriteAsideIsNotAStepOfTheSave(t *testing.T) {
	w := &watch{}
	ctx := context.WithValue(t.Context(), watchKey{}, w)
	run := func(ctx context.Context) {
		for _, sql := range []string{"begin read write", "UPDATE x SET a = 1", "commit"} {
			ended := (Tracer{}).TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: sql})
			(Tracer{}).TraceQueryEnd(ended, nil, pgx.TraceQueryEndData{CommandTag: pgconn.NewCommandTag("COMMIT")})
		}
	}
	run(Aside(ctx))
	if w.kept.Load() {
		t.Error("the stamp was taken for a step of the save")
	}
	run(ctx)
	if !w.kept.Load() {
		t.Error("the save's own commit was not seen")
	}
}
