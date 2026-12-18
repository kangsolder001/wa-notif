package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"wa-notif/internal/adapter/http/middleware"
	"wa-notif/internal/domain/entity"
	"wa-notif/internal/usecase"
	"wa-notif/internal/usecase/dto"
)

// requireClient: klien dari middleware.RequireAuth. Bila tidak ada (route
// salah dipasang tanpa auth), jawab 500 alih-alih mengirim tanpa pemilik.
func requireClient(w http.ResponseWriter, r *http.Request) (*entity.Client, bool) {
	client, ok := middleware.ClientFrom(r.Context())
	if !ok {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(dto.APIResponse{
			Success: false,
			Error:   &dto.APIError{Code: "NO_CLIENT", Message: "request is not bound to a client"},
		})
	}
	return client, ok
}

type MessageHandler struct {
	sendMsgUC *usecase.SendMessageUseCase
}

func NewMessageHandler(sendMsgUC *usecase.SendMessageUseCase) *MessageHandler {
	return &MessageHandler{
		sendMsgUC: sendMsgUC,
	}
}

func (h *MessageHandler) SendText(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	client, ok := requireClient(w, r)
	if !ok {
		return
	}

	var req dto.SendMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(dto.APIResponse{
			Success: false,
			Error: &dto.APIError{
				Code:    "INVALID_REQUEST_BODY",
				Message: "Malformed JSON payload: " + err.Error(),
			},
		})
		return
	}

	res, err := h.sendMsgUC.SendTextMessage(r.Context(), client, req)
	if err != nil {
		status := http.StatusInternalServerError
		code := "SEND_FAILED"
		if errors.Is(err, usecase.ErrNotConnected) {
			status = http.StatusServiceUnavailable
			code = "WA_NOT_CONNECTED"
		}

		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(dto.APIResponse{
			Success: false,
			Error: &dto.APIError{
				Code:    code,
				Message: err.Error(),
			},
		})
		return
	}

	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(dto.APIResponse{
		Success: true,
		Data:    res,
	})
}

func (h *MessageHandler) SendMedia(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	client, ok := requireClient(w, r)
	if !ok {
		return
	}

	var req dto.SendMediaRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(dto.APIResponse{
			Success: false,
			Error: &dto.APIError{
				Code:    "INVALID_REQUEST_BODY",
				Message: "Malformed JSON payload: " + err.Error(),
			},
		})
		return
	}

	res, err := h.sendMsgUC.SendMediaMessage(r.Context(), client, req)
	if err != nil {
		status := http.StatusInternalServerError
		code := "SEND_FAILED"
		if errors.Is(err, usecase.ErrNotConnected) {
			status = http.StatusServiceUnavailable
			code = "WA_NOT_CONNECTED"
		}

		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(dto.APIResponse{
			Success: false,
			Error: &dto.APIError{
				Code:    code,
				Message: err.Error(),
			},
		})
		return
	}

	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(dto.APIResponse{
		Success: true,
		Data:    res,
	})
}
