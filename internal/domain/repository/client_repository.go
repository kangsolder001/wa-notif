package repository

import (
	"context"
	"time"

	"wa-notif/internal/domain/entity"
)

type ClientRepository interface {
	Create(ctx context.Context, c *entity.Client) error
	// GetByID mengembalikan entity.ErrClientNotFound bila tidak ada atau sudah dihapus.
	GetByID(ctx context.Context, id string) (*entity.Client, error)
	// List mengembalikan klien yang belum dihapus, urut waktu dibuat.
	List(ctx context.Context) ([]*entity.Client, error)
	// CountAll menghitung semua klien, termasuk yang sudah dihapus.
	CountAll(ctx context.Context) (int, error)
	UpdateJID(ctx context.Context, id, jid string) error
	UpdateDefaultRecipient(ctx context.Context, id, recipient string) error
	// SoftDelete menandai klien terhapus dan melepas JID-nya, sehingga nomor
	// yang sama bisa didaftarkan lagi sebagai klien baru.
	SoftDelete(ctx context.Context, id string, at time.Time) error
	// IDTaken: id sudah dipakai, termasuk oleh klien yang sudah dihapus.
	IDTaken(ctx context.Context, id string) (bool, error)
}

type TokenRepository interface {
	Create(ctx context.Context, t *entity.APIToken) error
	// FindActiveByHash mengembalikan entity.ErrTokenNotFound bila token tidak
	// ada, sudah dicabut, atau sudah kedaluwarsa pada waktu now.
	FindActiveByHash(ctx context.Context, hash []byte, now time.Time) (*entity.APIToken, error)
	ListActiveByClient(ctx context.Context, clientID string, now time.Time) ([]*entity.APIToken, error)
	// ExpireOthers memberi semua token aktif klien selain keepID batas
	// kedaluwarsa paling lambat `until` (batas yang lebih awal tidak diubah).
	ExpireOthers(ctx context.Context, clientID string, keepID int64, until time.Time) error
	// RevokeOthers mencabut semua token klien selain keepID saat itu juga.
	RevokeOthers(ctx context.Context, clientID string, keepID int64, now time.Time) error
	// RevokeAll mencabut semua token klien saat itu juga.
	RevokeAll(ctx context.Context, clientID string, now time.Time) error
	TouchLastUsed(ctx context.Context, id int64, at time.Time) error
	// ListNeedingReminder: token aktif yang kedaluwarsa dalam (now, now+within],
	// dipakai sejak usedSince, dan belum diberi pengingat.
	ListNeedingReminder(ctx context.Context, now time.Time, within time.Duration, usedSince time.Time) ([]*entity.APIToken, error)
	MarkReminded(ctx context.Context, id int64, at time.Time) error
}
