package usecase

import (
	"context"
	"errors"
	"strings"
	"time"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/domain/repository"
	"wa-notif/pkg/apitoken"
)

var ErrUnauthorized = errors.New("missing, invalid, revoked or expired api token")

// lastUsedResolution: last_used_at ditulis paling sering sekali per interval
// ini per token, supaya tidak ada tulis SQLite di setiap request.
const lastUsedResolution = time.Minute

type AuthUseCase struct {
	clients repository.ClientRepository
	tokens  repository.TokenRepository
	now     func() time.Time
}

func NewAuthUseCase(clients repository.ClientRepository, tokens repository.TokenRepository) *AuthUseCase {
	return &AuthUseCase{clients: clients, tokens: tokens, now: time.Now}
}

// Authenticate memetakan bearer token ke klien pemiliknya.
// Mengembalikan ErrUnauthorized bila token tidak dikenal, dicabut,
// kedaluwarsa, atau kliennya sudah dihapus.
func (uc *AuthUseCase) Authenticate(ctx context.Context, plain string) (*entity.Client, error) {
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return nil, ErrUnauthorized
	}

	now := uc.now()
	tok, err := uc.tokens.FindActiveByHash(ctx, apitoken.Hash(plain), now)
	if errors.Is(err, entity.ErrTokenNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}

	client, err := uc.clients.GetByID(ctx, tok.ClientID)
	if errors.Is(err, entity.ErrClientNotFound) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}

	if tok.LastUsedAt == nil || now.Sub(*tok.LastUsedAt) >= lastUsedResolution {
		// Gagal mencatat pemakaian tidak boleh menggagalkan request.
		_ = uc.tokens.TouchLastUsed(ctx, tok.ID, now)
	}
	return client, nil
}
