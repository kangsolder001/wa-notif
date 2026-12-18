package whatsapp

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"sync"

	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/domain/repository"
)

var _ repository.SessionRegistry = (*SessionManager)(nil)

// SessionManager mengelola satu sesi whatsmeow per klien.
type SessionManager struct {
	container *sqlstore.Container
	rateLimit float64
	log       waLog.Logger
	onPaired  func(clientID, jid string)
	onExpired func(clientID string)
	onCommand func(clientID string, msg entity.IncomingMessage)

	// Fitur simpan gambar (/saveimage) untuk sesi default
	imageDir     string
	imageAllowed []string

	mu       sync.RWMutex
	ctx      context.Context // induk loop sambung ulang; diisi Start
	sessions map[string]*managedSession
}

type managedSession struct {
	adapter *WhatsmeowAdapter
	cancel  context.CancelFunc // menghentikan loop sambung ulang sesi ini
}

// NewSessionManager memakai db SQLite yang sudah dibuka (lihat package
// storage) dan memastikan skema whatsmeow_* terbaru.
func NewSessionManager(db *sql.DB, rateLimitSeconds float64, logLevel string) (*SessionManager, error) {
	wlog := waLog.Stdout("Whatsmeow", logLevel, true)
	container := sqlstore.NewWithDB(db, "sqlite3", wlog)
	if err := container.Upgrade(context.Background()); err != nil {
		return nil, fmt.Errorf("failed to upgrade whatsmeow schema: %w", err)
	}
	return &SessionManager{
		container: container,
		rateLimit: rateLimitSeconds,
		log:       wlog,
		sessions:  map[string]*managedSession{},
	}, nil
}

// OnPaired dipanggil setelah pairing QR berhasil untuk sesi klien.
// Pasang sebelum Start.
func (m *SessionManager) OnPaired(fn func(clientID, jid string)) { m.onPaired = fn }

// EnableImageSaving memasang fitur simpan gambar (/help, /saveimage,
// /saveimagedone) di sesi klien default (nomor service). Pasang sebelum Start.
func (m *SessionManager) EnableImageSaving(dir string, allowedSenders []string) {
	m.imageDir, m.imageAllowed = dir, allowedSenders
}

// OnPairingExpired dipanggil bila QR/kode pairing sesi klien habis.
func (m *SessionManager) OnPairingExpired(fn func(clientID string)) { m.onExpired = fn }

// OnCommand dipanggil untuk pesan perintah (#…) yang diterima sesi klien.
func (m *SessionManager) OnCommand(fn func(clientID string, msg entity.IncomingMessage)) {
	m.onCommand = fn
}

// FirstDeviceJID: JID device pertama yang tersimpan (instalasi satu sesi),
// atau "" bila belum ada. Dipakai untuk migrasi klien default.
func (m *SessionManager) FirstDeviceJID(ctx context.Context) (string, error) {
	devices, err := m.container.GetAllDevices(ctx)
	if err != nil {
		return "", err
	}
	for _, d := range devices {
		if d.ID != nil {
			return d.ID.String(), nil
		}
	}
	return "", nil
}

// Start membuka sesi untuk tiap klien, mencoba tersambung, dan menjalankan
// loop sambung ulang per sesi sampai ctx selesai. Klien yang belum pairing
// hanya disiapkan; kecuali klien default, yang langsung menampilkan QR
// (terminal dan halaman /login) seperti versi satu sesi.
func (m *SessionManager) Start(ctx context.Context, clients []*entity.Client) {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()

	for _, c := range clients {
		device, err := m.deviceFor(ctx, c)
		if err != nil {
			m.log.Errorf("[%s] failed to load WhatsApp device %s: %v", c.ID, c.JID, err)
			continue
		}
		a, _ := m.open(c.ID, device, nil)
		if a == nil || (device.ID == nil && c.ID != entity.DefaultClientID) {
			continue
		}
		if err := a.Connect(ctx); err != nil {
			m.log.Warnf("[%s] WhatsApp initial connect failed, reconnect loop will retry: %v", c.ID, err)
		}
	}
}

// deviceFor: device tersimpan milik klien, atau device baru bila klien belum
// pairing atau device-nya sudah hilang (mis. dicabut dari HP saat service mati).
func (m *SessionManager) deviceFor(ctx context.Context, c *entity.Client) (*store.Device, error) {
	if c.JID == "" {
		return m.container.NewDevice(), nil
	}
	jid, err := types.ParseJID(c.JID)
	if err != nil {
		return nil, fmt.Errorf("invalid client JID: %w", err)
	}
	device, err := m.container.GetDevice(ctx, jid)
	if err != nil {
		return nil, err
	}
	if device == nil {
		m.log.Warnf("[%s] stored device %s not found (logged out?); waiting for new pairing", c.ID, c.JID)
		return m.container.NewDevice(), nil
	}
	return device, nil
}

// open membuat adapter untuk device, menggantikan sesi lama klien bila ada,
// dan menjalankan loop sambung ulangnya. Bila expect tidak nil, penggantian
// hanya dilakukan bila sesi klien saat ini adalah expect (false bila tidak).
func (m *SessionManager) open(clientID string, device *store.Device, expect *WhatsmeowAdapter) (*WhatsmeowAdapter, bool) {
	a := newWhatsmeowAdapter(device, m.rateLimit, m.log.Sub(clientID), adapterHooks{})
	if clientID == entity.DefaultClientID && m.imageDir != "" {
		a.images = newImageCollector(m.imageDir, m.imageAllowed)
	}
	a.hooks = adapterHooks{
		OnPaired: func(jid string) {
			if m.onPaired != nil {
				m.onPaired(clientID, jid)
			}
		},
		OnLoggedOut: func() { m.reset(clientID, a) },
		OnPairingTimeout: func() {
			if m.onExpired != nil && m.isCurrent(clientID, a) {
				m.onExpired(clientID)
			}
		},
		OnCommand: func(msg entity.IncomingMessage) {
			if m.onCommand != nil && m.isCurrent(clientID, a) {
				m.onCommand(clientID, msg)
			}
		},
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx == nil || m.ctx.Err() != nil {
		return nil, false // belum Start atau sedang shutdown
	}
	old, ok := m.sessions[clientID]
	if expect != nil && (!ok || old.adapter != expect) {
		return nil, false
	}
	if ok {
		old.cancel()
		old.adapter.Disconnect()
	}
	loopCtx, cancel := context.WithCancel(m.ctx)
	m.sessions[clientID] = &managedSession{adapter: a, cancel: cancel}
	go a.RunReconnectLoop(loopCtx)
	return a, true
}

// reset mengganti sesi yang sudah logout dengan device baru (belum pairing).
// Tidak langsung tersambung: QR baru diminta saat halaman pairing membukanya.
// Diabaikan bila sesi klien sudah bukan `from` (reset ganda).
func (m *SessionManager) reset(clientID string, from *WhatsmeowAdapter) {
	if _, ok := m.open(clientID, m.container.NewDevice(), from); ok {
		m.log.Infof("[%s] session logged out; ready for new pairing", clientID)
	}
}

// isCurrent: a masih sesi aktif klien (bukan sesi lama yang sudah diganti).
func (m *SessionManager) isCurrent(clientID string, a *WhatsmeowAdapter) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[clientID]
	return ok && s.adapter == a
}

// StartPhonePairing mengganti sesi klien dengan device baru dan meminta kode
// pairing untuk phone.
func (m *SessionManager) StartPhonePairing(ctx context.Context, clientID, phone string) (string, error) {
	a, ok := m.open(clientID, m.container.NewDevice(), nil)
	if !ok {
		return "", fmt.Errorf("session manager is not running")
	}
	return a.StartPhonePairing(ctx, phone)
}

// Remove menghentikan dan membuang sesi klien.
func (m *SessionManager) Remove(clientID string) {
	m.mu.Lock()
	s, ok := m.sessions[clientID]
	delete(m.sessions, clientID)
	m.mu.Unlock()
	if ok {
		s.cancel()
		s.adapter.Disconnect()
	}
}

// Session mengembalikan sesi milik klien.
func (m *SessionManager) Session(clientID string) (repository.WhatsAppGateway, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[clientID]
	if !ok {
		return nil, false
	}
	return s.adapter, true
}

// SessionIDs: ID klien yang punya sesi, terurut.
func (m *SessionManager) SessionIDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// StopAll menghentikan semua loop sambung ulang dan memutus semua sesi.
func (m *SessionManager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		s.cancel()
		s.adapter.Disconnect()
	}
}
