package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	qrcode "github.com/skip2/go-qrcode"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"

	"wa-notif/internal/domain/entity"
	"wa-notif/internal/domain/repository"
)

var _ repository.WhatsAppGateway = (*WhatsmeowAdapter)(nil)

// adapterHooks: callback ke SessionManager. Dipanggil di goroutine sendiri,
// jadi boleh memblokir.
type adapterHooks struct {
	// OnPaired: pairing QR berhasil; jid adalah device JID baru.
	OnPaired func(jid string)
	// OnLoggedOut: device dicabut (dari HP atau lewat Logout). Device store
	// sudah dihapus whatsmeow, jadi sesi perlu device baru untuk pairing ulang.
	OnLoggedOut func()
}

// WhatsmeowAdapter adalah satu sesi WhatsApp (satu device).
type WhatsmeowAdapter struct {
	client    *whatsmeow.Client
	hooks     adapterHooks
	status    entity.SessionStatus
	latestQR  string
	qrMu      sync.RWMutex
	sendMu    sync.Mutex
	lastSent  time.Time
	rateLimit time.Duration
	logger    waLog.Logger

	// reconnectPaused dipasang setelah StreamReplaced (sesi diambil alih
	// instance lain) agar loop sambung ulang tidak saling rebut dengannya.
	reconnectPaused atomic.Bool
}

// newWhatsmeowAdapter membuat sesi untuk device yang diberikan (device
// tersimpan, atau container.NewDevice() untuk pairing baru).
func newWhatsmeowAdapter(device *store.Device, rateLimitSeconds float64, wlog waLog.Logger, hooks adapterHooks) *WhatsmeowAdapter {
	client := whatsmeow.NewClient(device, wlog)

	adapter := &WhatsmeowAdapter{
		client:    client,
		hooks:     hooks,
		status:    entity.StatusDisconnected,
		rateLimit: time.Duration(rateLimitSeconds * float64(time.Second)),
		logger:    wlog,
	}

	client.AddEventHandler(adapter.handleEvent)

	return adapter
}

func (a *WhatsmeowAdapter) handleEvent(evt interface{}) {
	switch v := evt.(type) {
	case *events.Connected:
		a.qrMu.Lock()
		a.status = entity.StatusConnected
		a.latestQR = ""
		a.qrMu.Unlock()
		a.reconnectPaused.Store(false)
		a.logger.Infof("WhatsApp connected successfully! JID: %s", a.client.Store.ID.String())

	case *events.PairSuccess:
		a.logger.Infof("WhatsApp paired: %s", v.ID.String())
		if a.hooks.OnPaired != nil {
			go a.hooks.OnPaired(v.ID.String())
		}

	case *events.LoggedOut:
		a.qrMu.Lock()
		a.status = entity.StatusDisconnected
		a.latestQR = ""
		a.qrMu.Unlock()
		a.logger.Warnf("WhatsApp device logged out. Reason: %v", v.Reason)
		if a.hooks.OnLoggedOut != nil {
			go a.hooks.OnLoggedOut()
		}

	case *events.StreamReplaced:
		a.qrMu.Lock()
		a.status = entity.StatusDisconnected
		a.qrMu.Unlock()
		a.reconnectPaused.Store(true)
		a.logger.Warnf("WhatsApp stream replaced (logged in on another device or concurrent session)")
	}
}

func (a *WhatsmeowAdapter) Connect(ctx context.Context) error {
	if a.client.Store.ID == nil {
		// Device is not paired yet, request QR channel with background context
		qrChan, err := a.client.GetQRChannel(context.Background())
		if err != nil {
			return fmt.Errorf("failed to get qr channel: %w", err)
		}

		err = a.client.Connect()
		if err != nil {
			return fmt.Errorf("failed to connect whatsapp client: %w", err)
		}

		go func() {
			for evt := range qrChan {
				switch evt.Event {
				case "code":
					a.qrMu.Lock()
					a.latestQR = evt.Code
					a.status = entity.StatusPairing
					a.qrMu.Unlock()

					a.logger.Infof("New QR code generated! Scan via Web UI or Terminal.")
					// Render terminal ASCII QR
					if qrObj, err := qrcode.New(evt.Code, qrcode.Medium); err == nil {
						fmt.Println("\n" + qrObj.ToSmallString(false))
					}
				case "success":
					a.qrMu.Lock()
					a.status = entity.StatusConnected
					a.latestQR = ""
					a.qrMu.Unlock()
					a.logger.Infof("QR pairing successful!")
				case "timeout":
					a.qrMu.Lock()
					a.latestQR = ""
					a.status = entity.StatusDisconnected
					a.qrMu.Unlock()
					a.logger.Warnf("QR pairing timed out.")
				}
			}
		}()
	} else {
		// Already paired, reconnect. Status CONNECTED dipasang oleh event
		// Connected setelah login berhasil, bukan di sini.
		if err := a.TryConnect(); err != nil {
			return fmt.Errorf("failed to reconnect whatsapp client: %w", err)
		}
	}

	return nil
}

// NeedsReconnect: sesi tersimpan ada, websocket tidak tersambung, dan sambung
// ulang tidak dijeda. Saat websocket tersambung tetapi login masih berjalan,
// hasilnya false supaya handshake tidak diganggu.
func (a *WhatsmeowAdapter) NeedsReconnect() bool {
	if a.client.Store.ID == nil || a.reconnectPaused.Load() {
		return false
	}
	return !a.client.IsConnected()
}

// TryConnect membuka koneksi sekali. "Sudah tersambung" tidak dianggap galat.
func (a *WhatsmeowAdapter) TryConnect() error {
	err := a.client.Connect()
	if errors.Is(err, whatsmeow.ErrAlreadyConnected) {
		return nil
	}
	return err
}

// RunReconnectLoop menjaga sesi yang sudah di-pairing tetap tersambung sampai
// ctx selesai: bila koneksi awal gagal (mis. DNS/jaringan belum siap saat
// boot) atau koneksi putus dan tidak pulih, ia mencoba lagi dengan backoff.
// Berhenti mencoba bila sesi dicabut (logout) atau diambil alih instance lain.
func (a *WhatsmeowAdapter) RunReconnectLoop(ctx context.Context) {
	superviseConnection(ctx, a, defaultReconnectConfig, a.logger)
}

func (a *WhatsmeowAdapter) Disconnect() {
	a.client.Disconnect()
	a.qrMu.Lock()
	a.status = entity.StatusDisconnected
	a.qrMu.Unlock()
}

func (a *WhatsmeowAdapter) IsConnected() bool {
	return a.client.IsConnected() && a.client.IsLoggedIn()
}

func (a *WhatsmeowAdapter) GetSessionStatus() entity.SessionStatus {
	a.qrMu.RLock()
	defer a.qrMu.RUnlock()

	if a.IsConnected() {
		return entity.StatusConnected
	}
	if a.status == entity.StatusPairing {
		return entity.StatusPairing
	}
	return entity.StatusDisconnected
}

func (a *WhatsmeowAdapter) GetDeviceInfo() *entity.DeviceInfo {
	if a.client.Store.ID == nil {
		return &entity.DeviceInfo{Connected: false}
	}

	return &entity.DeviceInfo{
		JID:       a.client.Store.ID.String(),
		PushName:  a.client.Store.PushName,
		Platform:  a.client.Store.Platform,
		Connected: a.IsConnected(),
	}
}

func (a *WhatsmeowAdapter) GetLatestQRCode() (string, bool) {
	a.qrMu.Lock()
	defer a.qrMu.Unlock()

	if a.latestQR != "" {
		return a.latestQR, true
	}

	// Jika belum connected dan belum ada QR / QR expired, reconnect untuk minta QR baru
	if !a.IsConnected() && a.client.Store.ID == nil {
		go func() {
			a.client.Disconnect()
			_ = a.Connect(context.Background())
		}()
	}

	return "", false
}

func (a *WhatsmeowAdapter) applyRateLimit() {
	a.sendMu.Lock()
	defer a.sendMu.Unlock()

	if !a.lastSent.IsZero() {
		elapsed := time.Since(a.lastSent)
		if elapsed < a.rateLimit {
			time.Sleep(a.rateLimit - elapsed)
		}
	}
	a.lastSent = time.Now()
}

func (a *WhatsmeowAdapter) SendMessage(ctx context.Context, msg *entity.Message) (string, error) {
	targetJID, err := types.ParseJID(msg.To)
	if err != nil {
		return "", fmt.Errorf("invalid recipient JID %s: %w", msg.To, err)
	}

	a.applyRateLimit()

	protoMsg := &waProto.Message{
		Conversation: proto.String(msg.Body),
	}

	resp, err := a.client.SendMessage(ctx, targetJID, protoMsg)
	if err != nil {
		return "", err
	}

	return resp.ID, nil
}

func (a *WhatsmeowAdapter) SendMedia(ctx context.Context, msg *entity.Message) (string, error) {
	targetJID, err := types.ParseJID(msg.To)
	if err != nil {
		return "", fmt.Errorf("invalid recipient JID %s: %w", msg.To, err)
	}

	a.applyRateLimit()

	var mediaType whatsmeow.MediaType
	if msg.Type == entity.MessageTypeImage {
		mediaType = whatsmeow.MediaImage
	} else {
		mediaType = whatsmeow.MediaDocument
	}

	uploaded, err := a.client.Upload(ctx, msg.MediaData, mediaType)
	if err != nil {
		return "", fmt.Errorf("failed to upload media to whatsapp servers: %w", err)
	}

	var protoMsg *waProto.Message

	if msg.Type == entity.MessageTypeImage {
		protoMsg = &waProto.Message{
			ImageMessage: &waProto.ImageMessage{
				Caption:       proto.String(msg.Body),
				URL:           proto.String(uploaded.URL),
				DirectPath:    proto.String(uploaded.DirectPath),
				MediaKey:      uploaded.MediaKey,
				Mimetype:      proto.String(msg.MimeType),
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    proto.Uint64(uploaded.FileLength),
			},
		}
	} else {
		protoMsg = &waProto.Message{
			DocumentMessage: &waProto.DocumentMessage{
				Title:         proto.String(msg.FileName),
				FileName:      proto.String(msg.FileName),
				Caption:       proto.String(msg.Body),
				URL:           proto.String(uploaded.URL),
				DirectPath:    proto.String(uploaded.DirectPath),
				MediaKey:      uploaded.MediaKey,
				Mimetype:      proto.String(msg.MimeType),
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    proto.Uint64(uploaded.FileLength),
			},
		}
	}

	resp, err := a.client.SendMessage(ctx, targetJID, protoMsg)
	if err != nil {
		return "", err
	}

	return resp.ID, nil
}

func (a *WhatsmeowAdapter) Logout(ctx context.Context) error {
	wasPaired := a.client.Store.ID != nil
	if wasPaired {
		err := a.client.Logout(ctx)
		if err != nil {
			return err
		}
	}
	a.qrMu.Lock()
	a.status = entity.StatusDisconnected
	a.latestQR = ""
	a.qrMu.Unlock()
	if wasPaired && a.hooks.OnLoggedOut != nil {
		go a.hooks.OnLoggedOut()
	}
	return nil
}
