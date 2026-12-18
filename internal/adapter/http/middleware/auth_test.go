package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/usecase"
)

type fakeAuth map[string]string // token -> client id

func (f fakeAuth) Authenticate(_ context.Context, token string) (*entity.Client, error) {
	if token == "boom" {
		return nil, errors.New("database is locked")
	}
	if id, ok := f[token]; ok {
		return &entity.Client{ID: id}, nil
	}
	return nil, usecase.ErrUnauthorized
}

func TestRequireAuth(t *testing.T) {
	m := NewAuthMiddleware(fakeAuth{"tok-simrs": "simrs"})
	var gotClient string
	h := m.RequireAuth(func(w http.ResponseWriter, r *http.Request) {
		c, ok := ClientFrom(r.Context())
		if !ok {
			t.Fatal("client missing from context")
		}
		gotClient = c.ID
	})

	tests := []struct {
		name, header, query string
		wantCode            int
		wantClient          string
	}{
		{"bearer header", "Bearer tok-simrs", "", http.StatusOK, "simrs"},
		{"query token", "", "tok-simrs", http.StatusOK, "simrs"},
		{"unknown token", "Bearer nope", "", http.StatusUnauthorized, ""},
		{"no token", "", "", http.StatusUnauthorized, ""},
		{"backend error", "Bearer boom", "", http.StatusInternalServerError, ""},
	}
	for _, tt := range tests {
		gotClient = ""
		url := "/api/v1/messages/send"
		if tt.query != "" {
			url += "?token=" + tt.query
		}
		req := httptest.NewRequest(http.MethodPost, url, nil)
		if tt.header != "" {
			req.Header.Set("Authorization", tt.header)
		}
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != tt.wantCode || gotClient != tt.wantClient {
			t.Errorf("%s: code=%d client=%q, want %d %q", tt.name, rec.Code, gotClient, tt.wantCode, tt.wantClient)
		}
	}
}

func TestOptionalAuth(t *testing.T) {
	m := NewAuthMiddleware(fakeAuth{"tok-simrs": "simrs"})
	var gotClient string
	var called bool
	h := m.OptionalAuth(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if c, ok := ClientFrom(r.Context()); ok {
			gotClient = c.ID
		}
	})

	tests := []struct {
		name, header string
		wantCode     int
		wantCalled   bool
		wantClient   string
	}{
		{"no token: passes without client", "", http.StatusOK, true, ""},
		{"valid token: client in context", "Bearer tok-simrs", http.StatusOK, true, "simrs"},
		{"invalid token: rejected, not treated as anonymous", "Bearer nope", http.StatusUnauthorized, false, ""},
		{"non-bearer scheme: rejected", "Basic dXNlcjpwYXNz", http.StatusUnauthorized, false, ""},
	}
	for _, tt := range tests {
		gotClient, called = "", false
		req := httptest.NewRequest(http.MethodGet, "/api/v1/session/status", nil)
		if tt.header != "" {
			req.Header.Set("Authorization", tt.header)
		}
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != tt.wantCode || called != tt.wantCalled || gotClient != tt.wantClient {
			t.Errorf("%s: code=%d called=%v client=%q", tt.name, rec.Code, called, gotClient)
		}
	}
}
