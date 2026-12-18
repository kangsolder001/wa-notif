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

func TestClientSoftDeleteReleasesJID(t *testing.T) {
	ctx := context.Background()
	repo := NewClientRepo(openTestDB(t))
	jid := "628222:5@s.whatsapp.net"
	if err := repo.Create(ctx, &entity.Client{ID: "a", Name: "A", JID: jid, Phone: "628222"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := repo.GetByID(ctx, "a"); c.Phone != "628222" || c.PhoneNumber() != "628222" {
		t.Fatalf("phone not stored: %+v", c)
	}
	if err := repo.SoftDelete(ctx, "a", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetByID(ctx, "a"); !errors.Is(err, entity.ErrClientNotFound) {
		t.Fatalf("deleted client still visible: %v", err)
	}
	if taken, _ := repo.IDTaken(ctx, "a"); !taken {
		t.Fatal("id of deleted client must stay taken")
	}
	if taken, _ := repo.IDTaken(ctx, "b"); taken {
		t.Fatal("unused id reported taken")
	}
	// JID dilepas: nomor yang sama bisa dipakai klien baru.
	if err := repo.Create(ctx, &entity.Client{ID: "b", Name: "B", JID: jid}); err != nil {
		t.Fatalf("JID not released by soft delete: %v", err)
	}
	if err := repo.SoftDelete(ctx, "a", time.Now()); !errors.Is(err, entity.ErrClientNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestTokenReminderQueries(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	clients, tokens := NewClientRepo(db), NewTokenRepo(db)
	if err := clients.Create(ctx, &entity.Client{ID: "c1", Name: "C1"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	at := func(d time.Duration) *time.Time { t := now.Add(d); return &t }
	mk := func(h string, expires *time.Time, used *time.Time) *entity.APIToken {
		tok := &entity.APIToken{ClientID: "c1", Hash: []byte(h), Prefix: h, ExpiresAt: expires}
		if err := tokens.Create(ctx, tok); err != nil {
			t.Fatal(err)
		}
		if used != nil {
			_ = tokens.TouchLastUsed(ctx, tok.ID, *used)
		}
		return tok
	}
	due := mk("due", at(30*time.Minute), at(-time.Hour))
	mk("later", at(3*time.Hour), at(-time.Hour))       // belum masuk jendela
	mk("unused", at(30*time.Minute), nil)              // tidak dipakai
	mk("stale", at(30*time.Minute), at(-48*time.Hour)) // dipakai sudah lama
	mk("forever", nil, at(-time.Minute))               // tanpa kedaluwarsa

	list, err := tokens.ListNeedingReminder(ctx, now, time.Hour, now.Add(-24*time.Hour))
	if err != nil || len(list) != 1 || list[0].ID != due.ID {
		t.Fatalf("ListNeedingReminder = %v, %v", list, err)
	}
	if err := tokens.MarkReminded(ctx, due.ID, now); err != nil {
		t.Fatal(err)
	}
	if list, _ := tokens.ListNeedingReminder(ctx, now, time.Hour, now.Add(-24*time.Hour)); len(list) != 0 {
		t.Fatalf("reminded token listed again: %v", list)
	}

	if err := tokens.RevokeAll(ctx, "c1", now); err != nil {
		t.Fatal(err)
	}
	if active, _ := tokens.ListActiveByClient(ctx, "c1", now); len(active) != 0 {
		t.Fatalf("active after RevokeAll: %d", len(active))
	}
}
