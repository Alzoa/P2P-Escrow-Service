package httpdelivery

import (
	"context"
	"errors"
	"escrow-service/internal/usecase"
	"net/http"
	"time"
)

type AuthUsecase interface {
	Register(ctx context.Context, reg usecase.RegisterInput) (*usecase.AuthOutput, error)
	Login(ctx context.Context, input usecase.LoginInput) (*usecase.AuthOutput, error)
	Refresh(ctx context.Context, refreshToken string) (*usecase.AuthOutput, error)
	Logout(ctx context.Context, refreshToken string) error
}

type AuthHandler struct {
	auth AuthUsecase
}

func NewAuthHandler(auth AuthUsecase) *AuthHandler {
	if isNilInterface(auth) {
		panic("httpdelivery: NewAuthHandler requires non-nil AuthUsecase")
	}

	return &AuthHandler{
		auth: auth,
	}
}

type registerRequest struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type refreshTokenRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type userResponse struct {
	ID        int64     `json:"id"`
	Username  string    `json:"username"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type authResponse struct {
	User         userResponse `json:"user"`
	AccessToken  string       `json:"access_token"`
	RefreshToken string       `json:"refresh_token"`
}

func toAuthResponse(out *usecase.AuthOutput) (authResponse, error) {
	if out == nil || out.User == nil {
		return authResponse{}, errors.New("auth usecase returned empty output")
	}

	return authResponse{
		User: userResponse{
			ID:        out.User.ID,
			Username:  out.User.UserName,
			Email:     out.User.Email,
			CreatedAt: out.User.CreatedAt,
			UpdatedAt: out.User.UpdatedAt,
		},
		AccessToken:  out.AccessToken,
		RefreshToken: out.RefreshToken,
	}, nil
}

func writeAuthResponse(ctx context.Context, w http.ResponseWriter, status int, out *usecase.AuthOutput) {
	resp, err := toAuthResponse(out)
	if err != nil {
		handleError(ctx, w, err)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(ctx, w, status, resp)
}

func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := decodeJSON(w, r, &req); err != nil {
		handleError(r.Context(), w, err)
		return
	}

	out, err := h.auth.Register(r.Context(), usecase.RegisterInput{
		Username: req.Username,
		Email:    req.Email,
		Password: req.Password,
	})
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	writeAuthResponse(r.Context(), w, http.StatusCreated, out)
}

func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		handleError(r.Context(), w, err)
		return
	}

	out, err := h.auth.Login(r.Context(), usecase.LoginInput{
		Email:    req.Email,
		Password: req.Password,
	})
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	writeAuthResponse(r.Context(), w, http.StatusOK, out)
}

func (h *AuthHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	var req refreshTokenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		handleError(r.Context(), w, err)
		return
	}

	out, err := h.auth.Refresh(r.Context(), req.RefreshToken)
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	writeAuthResponse(r.Context(), w, http.StatusOK, out)
}

func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	var req refreshTokenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		handleError(r.Context(), w, err)
		return
	}

	if err := h.auth.Logout(r.Context(), req.RefreshToken); err != nil {
		handleError(r.Context(), w, err)
		return
	}

	writeJSON(r.Context(), w, http.StatusNoContent, nil)
}
