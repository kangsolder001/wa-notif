package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	// OnPairingTimeout: QR/kode pairing habis sebelum ada yang menautkan.
	OnPairingTimeout func()
	// OnCommand: pesan teks diawali "#" (bukan grup) yang pengirimnya jelas.
	OnCommand func(msg entity.IncomingMessage)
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

	// images: fitur simpan gambar (/saveimage); hanya dipasang di sesi
	// default (nomor service), nil di sesi klien lain.
	images *imageCollector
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

	case *events.Message:
		// Perintah /help, /saveimage, /saveimagedone dan gambar (sesi default saja)
		a.handleIncomingMessage(v)
		// Perintah multi-klien (#…)
		if a.hooks.OnCommand != nil {
			if msg, ok := a.toCommand(v); ok {
				go a.hooks.OnCommand(msg)
			}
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
					if a.hooks.OnPairingTimeout != nil {
						go a.hooks.OnPairingTimeout()
					}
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

// StartPhonePairing memulai pairing "Tautkan dengan nomor telepon" untuk
// device yang belum pairing dan mengembalikan kode (mis. "ABCD-EFGH").
// Kode berlaku selama koneksi pairing hidup (±160 detik); setelah itu
// OnPairingTimeout dipanggil.
func (a *WhatsmeowAdapter) StartPhonePairing(ctx context.Context, phone string) (string, error) {
	if a.client.Store.ID != nil {
		return "", errors.New("session is already paired")
	}

	qrChan, err := a.client.GetQRChannel(context.Background())
	if err != nil {
		return "", fmt.Errorf("failed to start pairing: %w", err)
	}
	if err := a.client.Connect(); err != nil {
		return "", fmt.Errorf("failed to connect for pairing: %w", err)
	}

	// PairPhone baru boleh dipanggil setelah koneksi siap, ditandai item
	// pertama dari QR channel.
	ready := make(chan struct{})
	var readyOnce sync.Once
	go func() {
		defer readyOnce.Do(func() { close(ready) })
		for evt := range qrChan {
			switch evt.Event {
			case "code":
				readyOnce.Do(func() { close(ready) })
				a.qrMu.Lock()
				a.status = entity.StatusPairing
				a.qrMu.Unlock()
			case "success":
				a.logger.Infof("Phone-number pairing successful")
			case "timeout":
				a.qrMu.Lock()
				a.status = entity.StatusDisconnected
				a.qrMu.Unlock()
				a.logger.Warnf("Phone-number pairing timed out")
				if a.hooks.OnPairingTimeout != nil {
					go a.hooks.OnPairingTimeout()
				}
			default:
				a.logger.Warnf("Phone-number pairing ended: %s (%v)", evt.Event, evt.Error)
			}
		}
	}()

	select {
	case <-ready:
	case <-time.After(20 * time.Second):
		a.client.Disconnect()
		return "", errors.New("timed out waiting for pairing connection")
	case <-ctx.Done():
		a.client.Disconnect()
		return "", ctx.Err()
	}

	code, err := a.client.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
	if err != nil {
		a.client.Disconnect()
		return "", fmt.Errorf("failed to request pairing code: %w", err)
	}
	return code, nil
}

// OwnJID: JID nomor sesi ini tanpa device, atau "" bila belum pairing.
func (a *WhatsmeowAdapter) OwnJID() string {
	if a.client.Store.ID == nil {
		return ""
	}
	return a.client.Store.ID.ToNonAD().String()
}

// toCommand menyaring pesan masuk menjadi kandidat perintah: teks diawali
// "#", bukan grup/broadcast, dan pengirimnya bisa dipastikan.
func (a *WhatsmeowAdapter) toCommand(v *events.Message) (entity.IncomingMessage, bool) {
	info := v.Info
	if info.IsGroup || info.Chat.Server == types.BroadcastServer || v.Message == nil {
		return entity.IncomingMessage{}, false
	}
	text := v.Message.GetConversation()
	if text == "" {
		text = v.Message.GetExtendedTextMessage().GetText()
	}
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "#") {
		return entity.IncomingMessage{}, false
	}

	own := a.client.Store.ID
	if own == nil {
		return entity.IncomingMessage{}, false
	}
	msg := entity.IncomingMessage{Text: text, Timestamp: info.Timestamp}

	if info.IsFromMe {
		// Hanya chat ke diri sendiri; pesan pemilik ke orang lain bukan perintah.
		ownLID := a.client.Store.LID
		if info.Chat.User != own.User && (ownLID.IsEmpty() || info.Chat.User != ownLID.User) {
			return entity.IncomingMessage{}, false
		}
		msg.SelfChat = true
		msg.ReplyTo = own.ToNonAD().String()
		return msg, true
	}

	phone := a.senderPhone(info)
	if phone == "" {
		a.logger.Warnf("Ignoring command from unresolvable sender %s", info.Sender)
		return entity.IncomingMessage{}, false
	}
	msg.SenderPhone = phone
	msg.ReplyTo = types.NewJID(phone, types.DefaultUserServer).String()
	return msg, true
}

// senderPhone: nomor asli pengirim, juga bila WhatsApp memakai LID.
func (a *WhatsmeowAdapter) senderPhone(info types.MessageInfo) string {
	if info.Sender.Server == types.DefaultUserServer {
		return info.Sender.User
	}
	if info.SenderAlt.Server == types.DefaultUserServer {
		return info.SenderAlt.User
	}
	if info.Sender.Server == types.HiddenUserServer && a.client.Store.LIDs != nil {
		pn, err := a.client.Store.LIDs.GetPNForLID(context.Background(), info.Sender.ToNonAD())
		if err == nil && !pn.IsEmpty() {
			return pn.User
		}
	}
	return ""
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
