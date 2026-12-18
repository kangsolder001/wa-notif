package usecase

import (
	"context"
	"sort"
	"sync"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/domain/repository"
)

// fakeGateway: sesi WhatsApp palsu yang mencatat pesan terkirim.
type fakeGateway struct {
	mu           sync.Mutex
	connected    bool
	own          string // OwnJID
	sent         []*entity.Message
	loggedOut    bool
	pairingPhone string // nomor yang diminta StartPhonePairing
}

func (g *fakeGateway) Connect(context.Context) error { return nil }
func (g *fakeGateway) Disconnect()                   {}
func (g *fakeGateway) IsConnected() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.connected
}
func (g *fakeGateway) GetSessionStatus() entity.SessionStatus {
	if g.IsConnected() {
		return entity.StatusConnected
	}
	if g.pairingPhone != "" {
		return entity.StatusPairing
	}
	return entity.StatusDisconnected
}
func (g *fakeGateway) GetDeviceInfo() *entity.DeviceInfo { return nil }
func (g *fakeGateway) GetLatestQRCode() (string, bool)   { return "", false }
func (g *fakeGateway) SendMessage(_ context.Context, m *entity.Message) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sent = append(g.sent, m)
	return "MSG1", nil
}
func (g *fakeGateway) SendMedia(_ context.Context, m *entity.Message) (string, error) {
	return g.SendMessage(context.Background(), m)
}
func (g *fakeGateway) Logout(context.Context) error { g.loggedOut = true; return nil }
func (g *fakeGateway) OwnJID() string               { return g.own }

// sentTo: isi pesan yang dikirim ke JID to.
func (g *fakeGateway) sentTo(to string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, m := range g.sent {
		if m.To == to {
			out = append(out, m.Body)
		}
	}
	return out
}

func (g *fakeGateway) setConnected(own string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.connected, g.own = true, own
}

// fakeSessions: registry sesi palsu (map clientID → sesi).
type fakeSessions map[string]*fakeGateway

var fakeSessionsMu sync.Mutex

func (s fakeSessions) Session(id string) (repository.WhatsAppGateway, bool) {
	fakeSessionsMu.Lock()
	defer fakeSessionsMu.Unlock()
	g, ok := s[id]
	if !ok {
		return nil, false
	}
	return g, true
}

func (s fakeSessions) SessionIDs() []string {
	fakeSessionsMu.Lock()
	defer fakeSessionsMu.Unlock()
	ids := make([]string, 0, len(s))
	for id := range s {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (s fakeSessions) StartPhonePairing(_ context.Context, clientID, phone string) (string, error) {
	fakeSessionsMu.Lock()
	defer fakeSessionsMu.Unlock()
	s[clientID] = &fakeGateway{pairingPhone: phone}
	return "ABCD-EFGH", nil
}

func (s fakeSessions) Remove(clientID string) {
	fakeSessionsMu.Lock()
	defer fakeSessionsMu.Unlock()
	delete(s, clientID)
}

func (s fakeSessions) get(id string) *fakeGateway {
	fakeSessionsMu.Lock()
	defer fakeSessionsMu.Unlock()
	return s[id]
}
