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
}

// SessionProvider memberi sesi WhatsApp milik tiap klien.
type SessionProvider interface {
	// Session mengembalikan sesi klien; false bila klien tidak punya sesi.
	Session(clientID string) (WhatsAppGateway, bool)
	// SessionIDs: ID klien yang punya sesi, terurut.
	SessionIDs() []string
}
