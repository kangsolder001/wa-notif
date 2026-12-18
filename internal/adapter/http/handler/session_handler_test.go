package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"wa-notif/internal/domain/entity"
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

func TestReady(t *testing.T) {
	tests := []struct {
		connected  bool
		wantCode   int
		wantStatus string
		wantWA     string
	}{
		{connected: true, wantCode: http.StatusOK, wantStatus: "UP", wantWA: "CONNECTED"},
		{connected: false, wantCode: http.StatusServiceUnavailable, wantStatus: "DOWN", wantWA: "DISCONNECTED"},
	}
	for _, tt := range tests {
		h := NewSessionHandler(usecase.NewSessionUseCase(&fakeGateway{connected: tt.connected}))
		rec := httptest.NewRecorder()
		h.Ready(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))

		if rec.Code != tt.wantCode {
			t.Errorf("connected=%v: want code %d, got %d", tt.connected, tt.wantCode, rec.Code)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["status"] != tt.wantStatus || body["whatsapp"] != tt.wantWA {
			t.Errorf("connected=%v: unexpected body %v", tt.connected, body)
		}
	}
}
