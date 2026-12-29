package auth

import (
	"net/http"

	"github.com/BlackWacth/tilo-server/internal/api"
)

type credentialsReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type refreshReq struct {
	RefreshToken string `json:"refresh_token"`
}

type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Register POST /api/v1/auth/register
func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	var req credentialsReq
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	user, tokens, err := h.svc.Register(r.Context(), req.Username, req.Password)
	if err != nil {
		api.WriteError(w, err)
		return
	}
	api.WriteOK(w, http.StatusCreated, map[string]any{"user": user, "tokens": tokens})
}

// Login POST /api/v1/auth/login
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req credentialsReq
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	user, tokens, err := h.svc.Login(r.Context(), req.Username, req.Password)
	if err != nil {
		api.WriteError(w, err)
		return
	}
	api.WriteOK(w, http.StatusOK, map[string]any{"user": user, "tokens": tokens})
}

// Refresh POST /api/v1/auth/refresh
func (h *Handler) Refresh(w http.ResponseWriter, r *http.Request) {
	var req refreshReq
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	tokens, err := h.svc.Refresh(r.Context(), req.RefreshToken)
	if err != nil {
		api.WriteError(w, err)
		return
	}
	api.WriteOK(w, http.StatusOK, map[string]any{"tokens": tokens})
}

// Logout POST /api/v1/auth/logout
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	var req refreshReq
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if err := h.svc.Logout(r.Context(), req.RefreshToken); err != nil {
		api.WriteError(w, err)
		return
	}
	api.WriteOK(w, http.StatusOK, map[string]any{"revoked": true})
}
