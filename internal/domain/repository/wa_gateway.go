package repository

import (
	"context"
	"wa-notif/internal/domain/entity"
)

type WhatsAppGateway interface {
	Connect(ctx context.Context) error
	Disconnect()
	IsConnected() bool
	GetSessionStatus() entity.SessionStatus
	GetDeviceInfo() *entity.DeviceInfo
	GetLatestQRCode() (string, bool)
	SendMessage(ctx context.Context, msg *entity.Message) (string, error)
	SendMedia(ctx context.Context, msg *entity.Message) (string, error)
	Logout(ctx context.Context) error
	// OwnJID: JID nomor sesi ini (tanpa device), mis. "628…@s.whatsapp.net";
	// "" bila belum pairing.
	OwnJID() string
}

// SessionProvider memberi sesi WhatsApp milik tiap klien.
type SessionProvider interface {
	// Session mengembalikan sesi klien; false bila klien tidak punya sesi.
	Session(clientID string) (WhatsAppGateway, bool)
	// SessionIDs: ID klien yang punya sesi, terurut.
	SessionIDs() []string
}

// SessionRegistry: SessionProvider yang juga bisa membuat dan menghapus sesi.
type SessionRegistry interface {
	SessionProvider
	// StartPhonePairing menyiapkan sesi baru (belum pairing) untuk klien dan
	// meminta kode pairing untuk nomor phone (format internasional, angka saja).
	StartPhonePairing(ctx context.Context, clientID, phone string) (code string, err error)
	// Remove menghentikan dan membuang sesi klien.
	Remove(clientID string)
}
