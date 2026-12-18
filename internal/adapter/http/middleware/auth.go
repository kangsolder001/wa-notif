package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/usecase"
	"wa-notif/internal/usecase/dto"
)

// ClientAuthenticator memetakan bearer token ke klien pemiliknya.
type ClientAuthenticator interface {
	Authenticate(ctx context.Context, token string) (*entity.Client, error)
}

type AuthMiddleware struct {
	auth ClientAuthenticator
}

func NewAuthMiddleware(auth ClientAuthenticator) *AuthMiddleware {
	return &AuthMiddleware{auth: auth}
}

type clientKey struct{}

// ClientFrom mengembalikan klien yang diautentikasi RequireAuth.
func ClientFrom(ctx context.Context) (*entity.Client, bool) {
	c, ok := ctx.Value(clientKey{}).(*entity.Client)
	return c, ok
}

// WithClient menaruh klien di context (dipakai RequireAuth dan tes).
func WithClient(ctx context.Context, c *entity.Client) context.Context {
	return context.WithValue(ctx, clientKey{}, c)
}

// tokenFrom: bearer token dari header Authorization, atau query ?token=
// (fallback untuk request dari browser).
func tokenFrom(r *http.Request) string {
	if authHeader := r.Header.Get("Authorization"); strings.HasPrefix(authHeader, "Bearer ") {
		return strings.TrimPrefix(authHeader, "Bearer ")
	}
	return r.URL.Query().Get("token")
}

// RequireAuth mewajibkan token klien yang aktif dan menaruh kliennya di
// context request. Tidak ada lagi mode "token kosong = semua boleh".
func (m *AuthMiddleware) RequireAuth(next http.HandlerFunc) http.HandlerFunc {
	return m.authenticate(next, false)
}

// OptionalAuth: tanpa token request diteruskan tanpa klien di context; dengan
// token, token wajib valid (401 bila tidak) dan kliennya ditaruh di context.
// Token yang salah tidak pernah diam-diam diperlakukan sebagai "tanpa token".
func (m *AuthMiddleware) OptionalAuth(next http.HandlerFunc) http.HandlerFunc {
	return m.authenticate(next, true)
}

func (m *AuthMiddleware) authenticate(next http.HandlerFunc, optional bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := tokenFrom(r)
		if optional && strings.TrimSpace(token) == "" && strings.TrimSpace(r.Header.Get("Authorization")) == "" {
			next(w, r)
			return
		}

		client, err := m.auth.Authenticate(r.Context(), token)
		if err != nil {
			status, code, msg := http.StatusUnauthorized, "UNAUTHORIZED", "Missing or invalid Bearer token in Authorization header"
			if !errors.Is(err, usecase.ErrUnauthorized) {
				slog.Error("authentication failed", "error", err)
				status, code, msg = http.StatusInternalServerError, "AUTH_ERROR", "Failed to verify token"
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(dto.APIResponse{
				Success: false,
				Error:   &dto.APIError{Code: code, Message: msg},
			})
			return
		}

		next(w, r.WithContext(WithClient(r.Context(), client)))
	}
}
