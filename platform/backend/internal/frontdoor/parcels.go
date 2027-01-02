package frontdoor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/parcels"
)

// postLimit is how many parcels a copy is given at once.
const postLimit = 200

// Post keeps a copy's parcel for another copy, in place of the one before
// it. One that is the same as before is not sent again.
func (s *Store) Post(ctx context.Context, from string, p parcels.Parcel) error {
	if from == p.To || !p.Named() {
		return ErrRefused("This cannot be sent to that country.")
	}
	body, err := p.Open()
	if err != nil {
		return ErrRefused("This cannot be sent to another country.")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO door.parcel (from_code, to_code, kind, id, body) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (from_code, to_code, kind, id) DO UPDATE SET body = EXCLUDED.body, seq = nextval('door.parcel_seq'), problem = '', at = now() WHERE door.parcel.body <> EXCLUDED.body`, from, p.To, p.Kind, p.ID, raw)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" {
		return ErrRefused("This country does not have Edify yet.")
	}
	if err != nil {
		return fmt.Errorf("frontdoor: keeping a parcel: %w", err)
	}
	return nil
}

// Waiting are the parcels a copy has not taken yet, oldest first. What one
// of them ran into does not hold the others up: it goes to the end.
func (s *Store) Waiting(ctx context.Context, to string) ([]parcels.Parcel, error) {
	rows, err := s.db.Query(ctx, `SELECT kind, id, to_code, from_code, seq, body FROM door.parcel WHERE to_code = $1 AND taken < seq ORDER BY problem <> '', seq LIMIT $2`, to, postLimit)
	if err != nil {
		return nil, fmt.Errorf("frontdoor: reading the parcels: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[parcels.Parcel])
}

// Take notes what a copy did with the parcels it was given.
func (s *Store) Take(ctx context.Context, to string, list []parcels.Receipt) error {
	batch := &pgx.Batch{}
	for _, r := range list {
		if r.Problem != "" {
			batch.Queue(`UPDATE door.parcel SET problem = left($5, 300) WHERE to_code = $1 AND from_code = $2 AND kind = $3 AND id = $4 AND seq = $6`, to, r.From, r.Kind, r.ID, r.Problem, r.Seq)
			continue
		}
		batch.Queue(`UPDATE door.parcel SET taken = GREATEST(taken, $5), problem = '' WHERE to_code = $1 AND from_code = $2 AND kind = $3 AND id = $4 AND seq >= $5`, to, r.From, r.Kind, r.ID, r.Seq)
	}
	if err := s.db.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("frontdoor: noting what was taken: %w", err)
	}
	return nil
}

// Receipts are what became of a copy's own parcels of one kind.
func (s *Store) Receipts(ctx context.Context, from, kind string) ([]parcels.Receipt, error) {
	rows, err := s.db.Query(ctx, `SELECT kind, id, to_code, from_code, seq, taken >= seq, problem FROM door.parcel WHERE from_code = $1 AND kind = $2 AND at > now() - interval '400 days' ORDER BY seq`, from, kind)
	if err != nil {
		return nil, fmt.Errorf("frontdoor: reading what was taken: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[parcels.Receipt])
}
