package handler

import (
	"encoding/json"
	"net/http"

	"wa-notif/internal/adapter/http/middleware"
	"wa-notif/internal/domain/entity"
	"wa-notif/internal/usecase"
	"wa-notif/internal/usecase/dto"
)

type SessionHandler struct {
	sessionUC *usecase.SessionUseCase
}

func NewSessionHandler(sessionUC *usecase.SessionUseCase) *SessionHandler {
	return &SessionHandler{
		sessionUC: sessionUC,
	}
}

// GetStatus: status sesi klien pemilik token (lewat middleware.OptionalAuth),
// atau klien default bila request tanpa token (halaman pairing).
func (h *SessionHandler) GetStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	clientID := entity.DefaultClientID
	if client, ok := middleware.ClientFrom(r.Context()); ok {
		clientID = client.ID
	}
	status := h.sessionUC.GetStatus(clientID)

	_ = json.NewEncoder(w).Encode(dto.APIResponse{
		Success: true,
		Data:    status,
	})
}

// Ready adalah readiness probe: 200 hanya bila semua sesi WhatsApp
// tersambung, selain itu 503. Body memuat status per klien (tanpa nomor).
// Berbeda dengan /health yang hanya menandakan proses hidup.
func (h *SessionHandler) Ready(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	ready, statuses := h.sessionUC.Readiness()

	body := map[string]interface{}{
		"status":   "UP",
		"sessions": statuses,
	}
	if !ready {
		body["status"] = "DOWN"
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(body)
}

// GetQRCode (publik): QR pairing klien default, untuk halaman pairing lama.
func (h *SessionHandler) GetQRCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	qrRes, err := h.sessionUC.GetQRCode(entity.DefaultClientID)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(dto.APIResponse{
			Success: false,
			Error: &dto.APIError{
				Code:    "QR_GENERATION_FAILED",
				Message: err.Error(),
			},
		})
		return
	}

	_ = json.NewEncoder(w).Encode(dto.APIResponse{
		Success: true,
		Data:    qrRes,
	})
}

// Logout memutus tautan device milik klien pemilik token.
func (h *SessionHandler) Logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	client, ok := requireClient(w, r)
	if !ok {
		return
	}
	err := h.sessionUC.Logout(r.Context(), client.ID)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(dto.APIResponse{
			Success: false,
			Error: &dto.APIError{
				Code:    "LOGOUT_FAILED",
				Message: err.Error(),
			},
		})
		return
	}

	_ = json.NewEncoder(w).Encode(dto.APIResponse{
		Success: true,
		Data: map[string]string{
			"status":  "DISCONNECTED",
			"message": "Device successfully unlinked / logged out",
		},
	})
}
