package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/domain/repository"
)

var (
	_ repository.ClientRepository = (*ClientRepo)(nil)
	_ repository.TokenRepository  = (*TokenRepo)(nil)
)

type ClientRepo struct{ db *sql.DB }

func NewClientRepo(db *sql.DB) *ClientRepo { return &ClientRepo{db: db} }

func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

const clientColumns = `id, name, jid, phone, default_recipient, created_at, deleted_at`

func scanClient(row interface{ Scan(...any) error }) (*entity.Client, error) {
	var (
		c         entity.Client
		jid       sql.NullString
		createdAt int64
		deletedAt sql.NullInt64
	)
	if err := row.Scan(&c.ID, &c.Name, &jid, &c.Phone, &c.DefaultRecipient, &createdAt, &deletedAt); err != nil {
		return nil, err
	}
	c.JID = jid.String
	c.CreatedAt = fromMillis(createdAt)
	c.DeletedAt = fromMillisPtr(deletedAt)
	return &c, nil
}

func (r *ClientRepo) Create(ctx context.Context, c *entity.Client) error {
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now()
	}
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO wn_clients (id, name, jid, phone, default_recipient, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		c.ID, c.Name, nullString(c.JID), c.Phone, c.DefaultRecipient, toMillis(c.CreatedAt))
	if err != nil {
		return fmt.Errorf("create client %s: %w", c.ID, err)
	}
	return nil
}

func (r *ClientRepo) GetByID(ctx context.Context, id string) (*entity.Client, error) {
	c, err := scanClient(r.db.QueryRowContext(ctx,
		`SELECT `+clientColumns+` FROM wn_clients WHERE id = ? AND deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, entity.ErrClientNotFound
	}
	return c, err
}

func (r *ClientRepo) List(ctx context.Context) ([]*entity.Client, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+clientColumns+` FROM wn_clients WHERE deleted_at IS NULL ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*entity.Client
	for rows.Next() {
		c, err := scanClient(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *ClientRepo) CountAll(ctx context.Context) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM wn_clients`).Scan(&n)
	return n, err
}

func (r *ClientRepo) UpdateJID(ctx context.Context, id, jid string) error {
	return r.updateOne(ctx, `UPDATE wn_clients SET jid = ? WHERE id = ? AND deleted_at IS NULL`, nullString(jid), id)
}

func (r *ClientRepo) UpdateDefaultRecipient(ctx context.Context, id, recipient string) error {
	return r.updateOne(ctx, `UPDATE wn_clients SET default_recipient = ? WHERE id = ? AND deleted_at IS NULL`, recipient, id)
}

func (r *ClientRepo) SoftDelete(ctx context.Context, id string, at time.Time) error {
	return r.updateOne(ctx, `UPDATE wn_clients SET deleted_at = ?, jid = NULL WHERE id = ? AND deleted_at IS NULL`, toMillis(at), id)
}

func (r *ClientRepo) IDTaken(ctx context.Context, id string) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM wn_clients WHERE id = ?`, id).Scan(&n)
	return n > 0, err
}

func (r *ClientRepo) updateOne(ctx context.Context, query string, args ...any) error {
	res, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return entity.ErrClientNotFound
	}
	return nil
}

type TokenRepo struct{ db *sql.DB }

func NewTokenRepo(db *sql.DB) *TokenRepo { return &TokenRepo{db: db} }

const tokenColumns = `id, client_id, token_hash, prefix, created_at, expires_at, revoked_at, last_used_at`

// activeAt: kondisi SQL "token aktif pada waktu ?".
const activeAt = `revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`

func scanToken(row interface{ Scan(...any) error }) (*entity.APIToken, error) {
	var (
		t                             entity.APIToken
		createdAt                     int64
		expiresAt, revokedAt, lastUse sql.NullInt64
	)
	if err := row.Scan(&t.ID, &t.ClientID, &t.Hash, &t.Prefix, &createdAt, &expiresAt, &revokedAt, &lastUse); err != nil {
		return nil, err
	}
	t.CreatedAt = fromMillis(createdAt)
	t.ExpiresAt = fromMillisPtr(expiresAt)
	t.RevokedAt = fromMillisPtr(revokedAt)
	t.LastUsedAt = fromMillisPtr(lastUse)
	return &t, nil
}

func (r *TokenRepo) Create(ctx context.Context, t *entity.APIToken) error {
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO wn_tokens (client_id, token_hash, prefix, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		t.ClientID, t.Hash, t.Prefix, toMillis(t.CreatedAt), toMillisPtr(t.ExpiresAt))
	if err != nil {
		return fmt.Errorf("create token for client %s: %w", t.ClientID, err)
	}
	t.ID, err = res.LastInsertId()
	return err
}

func (r *TokenRepo) FindActiveByHash(ctx context.Context, hash []byte, now time.Time) (*entity.APIToken, error) {
	t, err := scanToken(r.db.QueryRowContext(ctx,
		`SELECT `+tokenColumns+` FROM wn_tokens WHERE token_hash = ? AND `+activeAt, hash, toMillis(now)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, entity.ErrTokenNotFound
	}
	return t, err
}

func (r *TokenRepo) ListActiveByClient(ctx context.Context, clientID string, now time.Time) ([]*entity.APIToken, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+tokenColumns+` FROM wn_tokens WHERE client_id = ? AND `+activeAt+` ORDER BY created_at, id`,
		clientID, toMillis(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*entity.APIToken
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (r *TokenRepo) ExpireOthers(ctx context.Context, clientID string, keepID int64, until time.Time) error {
	u := toMillis(until)
	_, err := r.db.ExecContext(ctx,
		`UPDATE wn_tokens SET expires_at = ?
		 WHERE client_id = ? AND id <> ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`,
		u, clientID, keepID, u)
	return err
}

func (r *TokenRepo) RevokeOthers(ctx context.Context, clientID string, keepID int64, now time.Time) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE wn_tokens SET revoked_at = ? WHERE client_id = ? AND id <> ? AND revoked_at IS NULL`,
		toMillis(now), clientID, keepID)
	return err
}

func (r *TokenRepo) RevokeAll(ctx context.Context, clientID string, now time.Time) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE wn_tokens SET revoked_at = ? WHERE client_id = ? AND revoked_at IS NULL`, toMillis(now), clientID)
	return err
}

func (r *TokenRepo) ListNeedingReminder(ctx context.Context, now time.Time, within time.Duration, usedSince time.Time) ([]*entity.APIToken, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+tokenColumns+` FROM wn_tokens
		 WHERE revoked_at IS NULL AND reminded_at IS NULL
		   AND expires_at > ? AND expires_at <= ?
		   AND last_used_at >= ?
		 ORDER BY expires_at, id`,
		toMillis(now), toMillis(now.Add(within)), toMillis(usedSince))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*entity.APIToken
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (r *TokenRepo) MarkReminded(ctx context.Context, id int64, at time.Time) error {
	_, err := r.db.ExecContext(ctx, `UPDATE wn_tokens SET reminded_at = ? WHERE id = ?`, toMillis(at), id)
	return err
}

func (r *TokenRepo) TouchLastUsed(ctx context.Context, id int64, at time.Time) error {
	_, err := r.db.ExecContext(ctx, `UPDATE wn_tokens SET last_used_at = ? WHERE id = ?`, toMillis(at), id)
	return err
}
