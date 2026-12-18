package handler

import (
	"encoding/json"
	"net/http"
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

func (h *SessionHandler) GetStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	status := h.sessionUC.GetStatus()

	_ = json.NewEncoder(w).Encode(dto.APIResponse{
		Success: true,
		Data:    status,
	})
}

// Ready adalah readiness probe: 200 hanya bila sesi WhatsApp tersambung,
// selain itu 503. Berbeda dengan /health yang hanya menandakan proses hidup.
func (h *SessionHandler) Ready(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	status := h.sessionUC.GetStatus()

	body := map[string]interface{}{
		"status":   "UP",
		"whatsapp": status.Status,
	}
	if !status.Connected {
		body["status"] = "DOWN"
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(body)
}

func (h *SessionHandler) GetQRCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	qrRes, err := h.sessionUC.GetQRCode()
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

func (h *SessionHandler) Logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	err := h.sessionUC.Logout(r.Context())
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
