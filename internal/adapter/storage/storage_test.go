package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"wa-notif/internal/domain/entity"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := Migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestMigrateIsIdempotent(t *testing.T) {
	db := openTestDB(t)
	if err := Migrate(context.Background(), db); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	var v int
	if err := db.QueryRow(`SELECT version FROM wn_version`).Scan(&v); err != nil || v != len(migrations) {
		t.Fatalf("version=%d err=%v, want %d", v, err, len(migrations))
	}
}

func TestClientRepo(t *testing.T) {
	ctx := context.Background()
	repo := NewClientRepo(openTestDB(t))

	if n, _ := repo.CountAll(ctx); n != 0 {
		t.Fatalf("want 0 clients, got %d", n)
	}
	if err := repo.Create(ctx, &entity.Client{ID: "simrs", Name: "SIMRS"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, &entity.Client{ID: "photo", Name: "Photo", JID: "628111:3@s.whatsapp.net"}); err != nil {
		t.Fatal(err)
	}
	// JID unik
	if err := repo.Create(ctx, &entity.Client{ID: "dup", Name: "Dup", JID: "628111:3@s.whatsapp.net"}); err == nil {
		t.Fatal("want unique violation on duplicate JID")
	}

	if err := repo.UpdateJID(ctx, "simrs", "628222:5@s.whatsapp.net"); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateDefaultRecipient(ctx, "simrs", "62812"); err != nil {
		t.Fatal(err)
	}
	c, err := repo.GetByID(ctx, "simrs")
	if err != nil || c.JID != "628222:5@s.whatsapp.net" || c.DefaultRecipient != "62812" || c.Name != "SIMRS" {
		t.Fatalf("GetByID = %+v, %v", c, err)
	}

	if _, err := repo.GetByID(ctx, "nope"); !errors.Is(err, entity.ErrClientNotFound) {
		t.Fatalf("want ErrClientNotFound, got %v", err)
	}
	if err := repo.UpdateJID(ctx, "nope", "x"); !errors.Is(err, entity.ErrClientNotFound) {
		t.Fatalf("want ErrClientNotFound on update, got %v", err)
	}

	list, err := repo.List(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %d clients, %v", len(list), err)
	}
}

func TestTokenRepo(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	clients, tokens := NewClientRepo(db), NewTokenRepo(db)
	if err := clients.Create(ctx, &entity.Client{ID: "c1", Name: "C1"}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Truncate(time.Millisecond)
	mk := func(h string, at time.Time) *entity.APIToken {
		tok := &entity.APIToken{ClientID: "c1", Hash: []byte(h), Prefix: h, CreatedAt: at}
		if err := tokens.Create(ctx, tok); err != nil {
			t.Fatal(err)
		}
		return tok
	}
	old := mk("old", now.Add(-time.Hour))
	mid := mk("mid", now.Add(-time.Minute))
	newest := mk("new", now)

	got, err := tokens.FindActiveByHash(ctx, []byte("old"), now)
	if err != nil || got.ID != old.ID || got.ExpiresAt != nil {
		t.Fatalf("FindActiveByHash(old) = %+v, %v", got, err)
	}

	// Rotasi: token lain kedaluwarsa paling lambat +24 jam.
	until := now.Add(24 * time.Hour)
	if err := tokens.ExpireOthers(ctx, "c1", newest.ID, until); err != nil {
		t.Fatal(err)
	}
	// Rotasi kedua dengan batas lebih lama tidak boleh memperpanjang.
	if err := tokens.ExpireOthers(ctx, "c1", newest.ID, until.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = tokens.FindActiveByHash(ctx, []byte("old"), now)
	if got == nil || got.ExpiresAt == nil || !got.ExpiresAt.Equal(until) {
		t.Fatalf("old token expires_at = %v, want %v", got.ExpiresAt, until)
	}
	if _, err := tokens.FindActiveByHash(ctx, []byte("old"), until.Add(time.Second)); !errors.Is(err, entity.ErrTokenNotFound) {
		t.Fatalf("want expired token rejected after grace, got %v", err)
	}
	got, _ = tokens.FindActiveByHash(ctx, []byte("new"), until.Add(time.Hour))
	if got == nil || got.ExpiresAt != nil {
		t.Fatalf("newest token must stay without expiry, got %+v", got)
	}

	active, _ := tokens.ListActiveByClient(ctx, "c1", now)
	if len(active) != 3 {
		t.Fatalf("want 3 active during grace, got %d", len(active))
	}

	// Cabut lama: hanya yang terbaru tersisa, saat itu juga.
	if err := tokens.RevokeOthers(ctx, "c1", newest.ID, now); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"old", "mid"} {
		if _, err := tokens.FindActiveByHash(ctx, []byte(h), now); !errors.Is(err, entity.ErrTokenNotFound) {
			t.Fatalf("token %s still active after revoke: %v", h, err)
		}
	}
	_ = mid

	if err := tokens.TouchLastUsed(ctx, newest.ID, now); err != nil {
		t.Fatal(err)
	}
	got, _ = tokens.FindActiveByHash(ctx, []byte("new"), now)
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(now) {
		t.Fatalf("last_used_at = %v", got.LastUsedAt)
	}
}
