package usecase

import (
	"context"
	"fmt"
	"strings"
	"time"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/domain/repository"
	"wa-notif/pkg/apitoken"
)

// LegacyConfig: nilai dari config.json versi satu sesi.
type LegacyConfig struct {
	BearerToken      string // auth.bearer_token
	DefaultRecipient string // whatsapp.default_recipient
	DeviceJID        string // device whatsmeow yang sudah tersimpan, bila ada
}

type BootstrapResult struct {
	CreatedDefault  bool // klien default baru dibuat (migrasi pertama)
	ImportedToken   bool // bearer_token lama diimpor sebagai token klien default
	DefaultHasToken bool // klien default punya minimal satu token aktif
	// LegacyTokenIgnored: bearer_token di config terisi tetapi bukan token aktif.
	// bearer_token hanya dibaca saat migrasi pertama; setelah itu token dikelola
	// di database (rotasi/cabut), jadi mengubahnya di config tidak berpengaruh.
	LegacyTokenIgnored bool
}

type BootstrapUseCase struct {
	clients repository.ClientRepository
	tokens  repository.TokenRepository
}

func NewBootstrapUseCase(clients repository.ClientRepository, tokens repository.TokenRepository) *BootstrapUseCase {
	return &BootstrapUseCase{clients: clients, tokens: tokens}
}

// EnsureDefaultClient memigrasikan instalasi satu sesi menjadi klien "default":
//   - Bila belum ada klien sama sekali: buat klien default dengan device yang
//     sudah ada (bila ada) dan impor bearer_token lama sebagai token tanpa
//     kedaluwarsa, sehingga klien lama (mis. SIMRS) tetap jalan tanpa perubahan.
//   - Bila sudah ada: samakan default_recipient klien default dengan config,
//     supaya mengubah whatsapp.default_recipient tetap berpengaruh.
func (uc *BootstrapUseCase) EnsureDefaultClient(ctx context.Context, legacy LegacyConfig) (BootstrapResult, error) {
	var res BootstrapResult
	legacyToken := strings.TrimSpace(legacy.BearerToken)

	n, err := uc.clients.CountAll(ctx)
	if err != nil {
		return res, fmt.Errorf("count clients: %w", err)
	}

	if n == 0 {
		c := &entity.Client{
			ID:               entity.DefaultClientID,
			Name:             "Default",
			JID:              legacy.DeviceJID,
			DefaultRecipient: legacy.DefaultRecipient,
		}
		if err := uc.clients.Create(ctx, c); err != nil {
			return res, err
		}
		res.CreatedDefault = true

		if legacyToken != "" {
			// Awalan token lama tidak disimpan: bisa jadi token buatan tangan yang pendek.
			t := &entity.APIToken{ClientID: c.ID, Hash: apitoken.Hash(legacyToken), Prefix: "legacy"}
			if err := uc.tokens.Create(ctx, t); err != nil {
				return res, err
			}
			res.ImportedToken = true
		}
	} else if legacy.DefaultRecipient != "" {
		c, err := uc.clients.GetByID(ctx, entity.DefaultClientID)
		switch {
		case err == entity.ErrClientNotFound:
			// klien default sudah dihapus; tidak ada yang perlu disamakan
		case err != nil:
			return res, err
		case c.DefaultRecipient != legacy.DefaultRecipient:
			if err := uc.clients.UpdateDefaultRecipient(ctx, c.ID, legacy.DefaultRecipient); err != nil {
				return res, err
			}
		}
	}

	now := time.Now()
	active, err := uc.tokens.ListActiveByClient(ctx, entity.DefaultClientID, now)
	if err != nil {
		return res, err
	}
	res.DefaultHasToken = len(active) > 0

	if legacyToken != "" && !res.ImportedToken {
		if _, err := uc.tokens.FindActiveByHash(ctx, apitoken.Hash(legacyToken), now); err == entity.ErrTokenNotFound {
			res.LegacyTokenIgnored = true
		} else if err != nil {
			return res, err
		}
	}
	return res, nil
}
