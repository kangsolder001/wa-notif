package usecase

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"wa-notif/internal/adapter/storage"
	"wa-notif/internal/domain/entity"
	"wa-notif/pkg/apitoken"
)

func newBootstrap(t *testing.T) (*BootstrapUseCase, *storage.ClientRepo, *storage.TokenRepo) {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "wa.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := storage.Migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	clients, tokens := storage.NewClientRepo(db), storage.NewTokenRepo(db)
	return NewBootstrapUseCase(clients, tokens), clients, tokens
}

func TestEnsureDefaultClient_MigratesLegacyInstall(t *testing.T) {
	ctx := context.Background()
	uc, clients, tokens := newBootstrap(t)

	legacy := LegacyConfig{
		BearerToken:      "  rahasia-lama  ",
		DefaultRecipient: "6281234567890",
		DeviceJID:        "628999:7@s.whatsapp.net",
	}
	res, err := uc.EnsureDefaultClient(ctx, legacy)
	if err != nil {
		t.Fatal(err)
	}
	if !res.CreatedDefault || !res.ImportedToken || !res.DefaultHasToken || res.LegacyTokenIgnored {
		t.Fatalf("unexpected result %+v", res)
	}

	c, err := clients.GetByID(ctx, entity.DefaultClientID)
	if err != nil || c.JID != legacy.DeviceJID || c.DefaultRecipient != legacy.DefaultRecipient {
		t.Fatalf("default client = %+v, %v", c, err)
	}

	// Token lama (tanpa spasi) tetap berlaku dan tidak kedaluwarsa.
	tok, err := tokens.FindActiveByHash(ctx, apitoken.Hash("rahasia-lama"), time.Now().Add(365*24*time.Hour))
	if err != nil || tok.ClientID != entity.DefaultClientID {
		t.Fatalf("legacy token lookup = %+v, %v", tok, err)
	}

	// Start berikutnya: tidak membuat ulang, tetapi menyamakan default_recipient.
	legacy.DefaultRecipient = "6280000000000"
	res, err = uc.EnsureDefaultClient(ctx, legacy)
	if err != nil || res.CreatedDefault || res.ImportedToken || !res.DefaultHasToken {
		t.Fatalf("second run = %+v, %v", res, err)
	}
	c, _ = clients.GetByID(ctx, entity.DefaultClientID)
	if c.DefaultRecipient != "6280000000000" {
		t.Fatalf("default_recipient not synced: %q", c.DefaultRecipient)
	}
}

func TestEnsureDefaultClient_ChangedLegacyTokenIsIgnored(t *testing.T) {
	ctx := context.Background()
	uc, _, tokens := newBootstrap(t)

	if _, err := uc.EnsureDefaultClient(ctx, LegacyConfig{BearerToken: "pertama"}); err != nil {
		t.Fatal(err)
	}
	res, err := uc.EnsureDefaultClient(ctx, LegacyConfig{BearerToken: "diganti-di-config"})
	if err != nil || !res.LegacyTokenIgnored {
		t.Fatalf("want LegacyTokenIgnored, got %+v, %v", res, err)
	}
	if _, err := tokens.FindActiveByHash(ctx, apitoken.Hash("diganti-di-config"), time.Now()); err != entity.ErrTokenNotFound {
		t.Fatalf("changed config token must not become valid, got %v", err)
	}
}

func TestEnsureDefaultClient_NoLegacyToken(t *testing.T) {
	uc, clients, _ := newBootstrap(t)
	res, err := uc.EnsureDefaultClient(context.Background(), LegacyConfig{})
	if err != nil || !res.CreatedDefault || res.ImportedToken || res.DefaultHasToken {
		t.Fatalf("got %+v, %v", res, err)
	}
	c, err := clients.GetByID(context.Background(), entity.DefaultClientID)
	if err != nil || c.JID != "" {
		t.Fatalf("default client = %+v, %v", c, err)
	}
}
