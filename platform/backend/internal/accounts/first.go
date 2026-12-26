package accounts

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

// FirstAdministrator adds the first account of a new country's database
// (internal/countrybuild), inside the transaction that makes it, and returns
// the one-time invitation token they choose their password with. There is
// nobody yet to invite them, so the invitation is recorded as their own; it
// refuses a database that already has an account.
func FirstAdministrator(ctx context.Context, tx pgx.Tx, name, email, country string, now time.Time) (string, error) {
	var any bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "user")`).Scan(&any); err != nil {
		return "", fmt.Errorf("accounts: looking for accounts: %w", err)
	}
	if any {
		return "", errors.New("accounts: the database already has accounts")
	}
	password, err := storedPassword("")
	if err != nil {
		return "", err
	}

	id := cuid.New()
	if _, err := tx.Exec(ctx, `
INSERT INTO "user" (id, email, name, password, roles, active_role, status, is_active, must_change_password, is_superuser, is_staff,
  created_at, updated_at, failed_login_count, lockout_cycle_count, lockout_escalated, mfa_enabled, mfa_channel, sms_money_alerts,
  last_seen_path, last_seen_action, environment, source)
VALUES ($1, $2, $3, $4, ARRAY['Admin'], 'Admin', $5, false, false, false, false, $6, $6, 0, 0, false, false, 'email', true, '', '',
  'production', 'manual_upload')`, id, normalEmail(email), name, password, statusPending, now); err != nil {
		return "", fmt.Errorf("accounts: creating the first administrator: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO staff_profile (id, user_id, title, country, onboarding_state, environment, source, created_at, updated_at)
VALUES ($1, $2, 'Admin', $3, 'pending', 'production', 'manual_upload', $4, $4)`, cuid.New(), id, country, now); err != nil {
		return "", fmt.Errorf("accounts: creating the first administrator's profile: %w", err)
	}
	return newInvitation(ctx, tx, id, id, now)
}

// ReinviteFirstAdministrator makes a new invitation for the first
// administrator, while they have not used the one before: a lost or expired
// link is replaced and the old one stops working.
func ReinviteFirstAdministrator(ctx context.Context, tx pgx.Tx, now time.Time) (string, error) {
	var id, status string
	err := tx.QueryRow(ctx, `SELECT id, status FROM "user" ORDER BY created_at, id LIMIT 1 FOR UPDATE`).Scan(&id, &status)
	if err != nil {
		return "", fmt.Errorf("accounts: finding the first administrator: %w", err)
	}
	if status != statusPending {
		return "", ErrAdministratorActive
	}
	if err := revokeOpenInvitations(ctx, tx, id, now); err != nil {
		return "", fmt.Errorf("accounts: withdrawing the old invitation: %w", err)
	}
	return newInvitation(ctx, tx, id, id, now)
}

// ErrAdministratorActive is returned when the first administrator already
// signs in: a new link would let someone else choose their password.
var ErrAdministratorActive = errors.New("accounts: the first administrator already has a password")
