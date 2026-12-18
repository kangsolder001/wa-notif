package usecase

import (
	"context"
	"sort"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/domain/repository"
)

// fakeGateway: sesi WhatsApp palsu yang mencatat pesan terkirim.
type fakeGateway struct {
	connected bool
	sent      []*entity.Message
	loggedOut bool
}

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
func (g *fakeGateway) SendMessage(_ context.Context, m *entity.Message) (string, error) {
	g.sent = append(g.sent, m)
	return "MSG1", nil
}
func (g *fakeGateway) SendMedia(_ context.Context, m *entity.Message) (string, error) {
	g.sent = append(g.sent, m)
	return "MSG2", nil
}
func (g *fakeGateway) Logout(context.Context) error { g.loggedOut = true; return nil }

type fakeSessions map[string]*fakeGateway

func (s fakeSessions) Session(id string) (repository.WhatsAppGateway, bool) {
	g, ok := s[id]
	if !ok {
		return nil, false
	}
	return g, true
}

func (s fakeSessions) SessionIDs() []string {
	ids := make([]string, 0, len(s))
	for id := range s {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
