package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/domain/repository"
	"wa-notif/internal/usecase"
)

type fakeGateway struct{ connected bool }

func (g *fakeGateway) Connect(context.Context) error { return nil }
func (g *fakeGateway) Disconnect()                   {}
func (g *fakeGateway) IsConnected() bool             { return g.connected }
func (g *fakeGateway) GetSessionStatus() entity.SessionStatus {
	if g.connected {
		return entity.StatusConnected
	}
	return entity.StatusDisconnected
}
func (g *fakeGateway) GetDeviceInfo() *entity.DeviceInfo { return nil }
func (g *fakeGateway) GetLatestQRCode() (string, bool)   { return "", false }
func (g *fakeGateway) SendMessage(context.Context, *entity.Message) (string, error) {
	return "", nil
}
func (g *fakeGateway) SendMedia(context.Context, *entity.Message) (string, error) {
	return "", nil
}
func (g *fakeGateway) Logout(context.Context) error { return nil }
func (g *fakeGateway) OwnJID() string               { return "" }

type fakeSessions map[string]*fakeGateway

func (s fakeSessions) Session(id string) (repository.WhatsAppGateway, bool) {
	g, ok := s[id]
	return g, ok
}

func (s fakeSessions) SessionIDs() []string {
	var ids []string
	for id := range s {
		ids = append(ids, id)
	}
	return ids
}

func TestReady(t *testing.T) {
	tests := []struct {
		name       string
		sessions   fakeSessions
		wantCode   int
		wantStatus string
	}{
		{"all connected", fakeSessions{"default": {true}, "photo": {true}}, http.StatusOK, "UP"},
		{"one disconnected", fakeSessions{"default": {true}, "photo": {false}}, http.StatusServiceUnavailable, "DOWN"},
	}
	for _, tt := range tests {
		h := NewSessionHandler(usecase.NewSessionUseCase(tt.sessions))
		rec := httptest.NewRecorder()
		h.Ready(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))

		if rec.Code != tt.wantCode {
			t.Errorf("%s: want code %d, got %d", tt.name, tt.wantCode, rec.Code)
		}
		var body struct {
			Status   string            `json:"status"`
			Sessions map[string]string `json:"sessions"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body.Status != tt.wantStatus || len(body.Sessions) != len(tt.sessions) {
			t.Errorf("%s: unexpected body %+v", tt.name, body)
		}
	}
}
