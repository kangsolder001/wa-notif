package usecase

import (
	"context"
	"encoding/base64"
	"fmt"

	qrcode "github.com/skip2/go-qrcode"
	"wa-notif/internal/domain/entity"
	"wa-notif/internal/domain/repository"
	"wa-notif/internal/usecase/dto"
)

type SessionUseCase struct {
	sessions repository.SessionProvider
}

func NewSessionUseCase(sessions repository.SessionProvider) *SessionUseCase {
	return &SessionUseCase{sessions: sessions}
}

// GetStatus: status sesi WhatsApp milik klien clientID.
func (uc *SessionUseCase) GetStatus(clientID string) dto.SessionStatusResponse {
	gw, ok := uc.sessions.Session(clientID)
	if !ok {
		return dto.SessionStatusResponse{Status: string(entity.StatusDisconnected)}
	}

	resp := dto.SessionStatusResponse{
		Status:    string(gw.GetSessionStatus()),
		Connected: gw.IsConnected(),
	}
	if devInfo := gw.GetDeviceInfo(); devInfo != nil {
		resp.JID = devInfo.JID
		resp.PushName = devInfo.PushName
		resp.Platform = devInfo.Platform
	}
	return resp
}

// GetQRCode: QR pairing untuk sesi klien clientID (kosong bila sudah tersambung
// atau QR belum tersedia).
func (uc *SessionUseCase) GetQRCode(clientID string) (dto.QRCodeResponse, error) {
	gw, ok := uc.sessions.Session(clientID)
	if !ok {
		return dto.QRCodeResponse{Connected: false}, nil
	}
	if gw.IsConnected() {
		return dto.QRCodeResponse{Connected: true}, nil
	}

	qrCodeStr, ok := gw.GetLatestQRCode()
	if !ok || qrCodeStr == "" {
		return dto.QRCodeResponse{Connected: false}, nil
	}

	// Generate PNG QR Code bytes
	pngBytes, err := qrcode.Encode(qrCodeStr, qrcode.Medium, 256)
	if err != nil {
		return dto.QRCodeResponse{}, fmt.Errorf("failed to encode qr code image: %w", err)
	}

	b64Image := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)

	return dto.QRCodeResponse{
		QRCode:     qrCodeStr,
		QRCodeData: b64Image,
		Connected:  false,
	}, nil
}

// Logout memutus tautan device milik klien clientID.
func (uc *SessionUseCase) Logout(ctx context.Context, clientID string) error {
	gw, ok := uc.sessions.Session(clientID)
	if !ok {
		return nil
	}
	return gw.Logout(ctx)
}

// Readiness: true bila ada minimal satu sesi dan semua sesi tersambung.
// statuses berisi status per klien.
func (uc *SessionUseCase) Readiness() (ready bool, statuses map[string]string) {
	ids := uc.sessions.SessionIDs()
	statuses = make(map[string]string, len(ids))
	ready = len(ids) > 0
	for _, id := range ids {
		gw, ok := uc.sessions.Session(id)
		if !ok {
			statuses[id] = string(entity.StatusDisconnected)
			ready = false
			continue
		}
		statuses[id] = string(gw.GetSessionStatus())
		if !gw.IsConnected() {
			ready = false
		}
	}
	return ready, statuses
}
