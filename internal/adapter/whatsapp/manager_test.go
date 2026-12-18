package whatsapp

import (
	"context"
	"path/filepath"
	"testing"

	"wa-notif/internal/adapter/storage"
	"wa-notif/internal/domain/entity"
)

// Tes ini tidak membuka koneksi ke WhatsApp: device yang belum pairing tidak
// disambung oleh loop sambung ulang, dan open() tidak memanggil Connect.
func newTestManager(t *testing.T) *SessionManager {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "wa.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	m, err := NewSessionManager(db, 0, "ERROR")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); m.StopAll() })
	m.ctx = ctx
	return m
}

func TestSessionManager_OpenAndReset(t *testing.T) {
	m := newTestManager(t)

	if jid, err := m.FirstDeviceJID(context.Background()); err != nil || jid != "" {
		t.Fatalf("FirstDeviceJID on empty store = %q, %v", jid, err)
	}

	a1, ok := m.open("simrs", m.container.NewDevice(), nil)
	if !ok {
		t.Fatal("open failed")
	}
	if _, ok := m.open("photo", m.container.NewDevice(), nil); !ok {
		t.Fatal("open photo failed")
	}
	if ids := m.SessionIDs(); len(ids) != 2 || ids[0] != "photo" || ids[1] != "simrs" {
		t.Fatalf("SessionIDs = %v", ids)
	}
	if gw, ok := m.Session("simrs"); !ok || gw != a1 {
		t.Fatal("Session(simrs) did not return the opened adapter")
	}
	if _, ok := m.Session("unknown"); ok {
		t.Fatal("unknown client must have no session")
	}

	// Logout → sesi diganti device baru.
	m.reset("simrs", a1)
	gw, _ := m.Session("simrs")
	a2 := gw.(*WhatsmeowAdapter)
	if a2 == a1 {
		t.Fatal("reset did not replace the session")
	}
	if a2.client.Store.ID != nil {
		t.Fatal("new session must be unpaired")
	}

	// Reset ganda dari adapter lama diabaikan.
	m.reset("simrs", a1)
	if gw, _ := m.Session("simrs"); gw != a2 {
		t.Fatal("stale reset replaced the current session")
	}
}

func TestSessionManager_MissingDeviceFallsBackToPairing(t *testing.T) {
	m := newTestManager(t)
	d, err := m.deviceFor(context.Background(), &entity.Client{ID: "simrs", JID: "6281234567890:7@s.whatsapp.net"})
	if err != nil {
		t.Fatal(err)
	}
	if d == nil || d.ID != nil {
		t.Fatalf("want a fresh unpaired device, got %+v", d)
	}

}

func TestSessionManager_NoOpenAfterShutdown(t *testing.T) {
	m := newTestManager(t)
	a, _ := m.open("simrs", m.container.NewDevice(), nil)

	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
	cancel()

	m.reset("simrs", a)
	if gw, _ := m.Session("simrs"); gw != a {
		t.Fatal("reset during shutdown must not open a new session")
	}
}

func TestSessionManager_ImageSavingOnlyOnDefault(t *testing.T) {
	m := newTestManager(t)
	m.EnableImageSaving(t.TempDir(), nil)

	def, _ := m.open(entity.DefaultClientID, m.container.NewDevice(), nil)
	other, _ := m.open("simrs", m.container.NewDevice(), nil)
	if def.images == nil {
		t.Fatal("default session must have image saving")
	}
	if other.images != nil {
		t.Fatal("client sessions must not have image saving (would answer /help to anyone)")
	}

	// Sesi default yang diganti (logout → device baru) tetap punya fitur gambar.
	m.reset(entity.DefaultClientID, def)
	gw, _ := m.Session(entity.DefaultClientID)
	if gw.(*WhatsmeowAdapter).images == nil {
		t.Fatal("image saving lost after default session reset")
	}
}
