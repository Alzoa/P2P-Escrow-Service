package httpdelivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"escrow-service/internal/entity"
	"escrow-service/pkg/authenticator"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
)

const maxBodyBytes int64 = 1 << 20 // 1 MB

var (
	errBodyTooLarge   = errors.New("request body too large")
	errInvalidJSON    = errors.New("invalid JSON payload")
	errRequestTimeout = errors.New("request read timeout")
)

type invalidJSONError struct {
	msg       string
	err       error
	logDetail bool
}

func (e *invalidJSONError) Error() string {
	if e.err != nil {
		return fmt.Sprintf("%s: %v", e.msg, e.err)
	}
	return e.msg
}

func (e *invalidJSONError) Unwrap() []error {
	if e.err != nil {
		return []error{errInvalidJSON, e.err}
	}
	return []error{errInvalidJSON}
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorResponse struct {
	Error errorBody `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	if status == http.StatusNoContent || data == nil {
		w.WriteHeader(status)
		return
	}

	payload, err := json.Marshal(data)
	if err != nil {
		log.Printf("failed to marshal JSON response: %v", err)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		if _, writeErr := w.Write([]byte(`{"error":{"code":"INTERNAL_ERROR","message":"internal server error"}}`)); writeErr != nil {
			log.Printf("failed to write fallback error response: %v", writeErr)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if _, err := w.Write(payload); err != nil {
		log.Printf("failed to write JSON response: %v", err)
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return &invalidJSONError{msg: "request body must not be empty"}
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)

	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return classifyReadDecodeError(err)
	}

	var extra struct{}
	if err := dec.Decode(&extra); err != nil {
		if !errors.Is(err, io.EOF) {
			return classifyTrailingDecodeError(err)
		}
	} else {
		return &invalidJSONError{msg: "request body must contain a single JSON object"}
	}

	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return &invalidJSONError{msg: "request body must not be null"}
	}

	bodyDec := json.NewDecoder(bytes.NewReader(raw))
	bodyDec.DisallowUnknownFields()

	if err := bodyDec.Decode(dst); err != nil {
		var invalidUnmarshalErr *json.InvalidUnmarshalError
		var unmarshalTypeErr *json.UnmarshalTypeError

		switch {
		case errors.As(err, &invalidUnmarshalErr):
			return err
		case errors.As(err, &unmarshalTypeErr):
			if unmarshalTypeErr.Field != "" {
				return &invalidJSONError{
					msg: fmt.Sprintf("invalid value type for field %q", unmarshalTypeErr.Field),
					err: err,
				}
			}
			return &invalidJSONError{
				msg: "invalid value type in JSON body",
				err: err,
			}
		case strings.HasPrefix(err.Error(), "json: unknown field "):
			field := strings.TrimPrefix(err.Error(), "json: unknown field ")
			return &invalidJSONError{
				msg: fmt.Sprintf("unknown field %s", field),
				err: err,
			}
		default:
			return &invalidJSONError{
				msg:       "invalid field value in JSON body",
				err:       err,
				logDetail: true,
			}
		}
	}

	return nil
}

func classifyTransportOrLimitError(err error) (error, bool) {
	var maxBytesErr *http.MaxBytesError
	var netErr net.Error

	switch {
	case errors.As(err, &maxBytesErr):
		return fmt.Errorf("request body exceeds %d bytes: %w", maxBodyBytes, errBodyTooLarge), true
	case errors.Is(err, context.Canceled):
		return err, true
	case errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, os.ErrDeadlineExceeded),
		errors.As(err, &netErr) && netErr.Timeout():
		return fmt.Errorf("%w: %w", errRequestTimeout, err), true
	case errors.As(err, &netErr):
		return fmt.Errorf("read request body: %w", err), true
	default:
		return nil, false
	}
}

func classifyReadDecodeError(err error) error {
	if mapped, ok := classifyTransportOrLimitError(err); ok {
		return mapped
	}

	var syntaxErr *json.SyntaxError
	switch {
	case errors.As(err, &syntaxErr):
		return &invalidJSONError{
			msg: fmt.Sprintf("malformed JSON at position %d", syntaxErr.Offset),
			err: err,
		}
	case errors.Is(err, io.ErrUnexpectedEOF):
		return &invalidJSONError{
			msg: "malformed JSON",
			err: err,
		}
	case errors.Is(err, io.EOF):
		return &invalidJSONError{
			msg: "request body must not be empty",
			err: err,
		}
	default:
		return fmt.Errorf("read request body: %w", err)
	}
}

func classifyTrailingDecodeError(err error) error {
	if mapped, ok := classifyTransportOrLimitError(err); ok {
		return mapped
	}

	var syntaxErr *json.SyntaxError
	var unmarshalTypeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntaxErr),
		errors.As(err, &unmarshalTypeErr),
		errors.Is(err, io.ErrUnexpectedEOF):
		return &invalidJSONError{
			msg: "request body must contain a single JSON object",
			err: err,
		}
	default:
		return fmt.Errorf("read request body: %w", err)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorResponse{
		Error: errorBody{
			Code:    code,
			Message: message,
		},
	})
}

func handleError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}

	var jsonErr *invalidJSONError

	switch {
	case errors.Is(err, context.Canceled):
		return
	case errors.Is(err, errRequestTimeout):
		log.Printf("request read timeout: %v", err)
		markTransientError(w)
		writeError(w, http.StatusRequestTimeout, "REQUEST_TIMEOUT", "request read timeout")
	case errors.Is(err, errBodyTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body too large")
	case errors.As(err, &jsonErr):
		if jsonErr.logDetail && jsonErr.err != nil {
			log.Printf("invalid JSON payload: %v", jsonErr.err)
		}
		writeError(w, http.StatusBadRequest, "INVALID_JSON", jsonErr.msg)
	case errors.Is(err, errInvalidJSON):
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid JSON request body")
	case errors.Is(err, entity.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "invalid input")
	case errors.Is(err, entity.ErrSelfDeal):
		writeError(w, http.StatusBadRequest, "SELF_DEAL", "cannot create a deal with yourself")
	case errors.Is(err, entity.ErrInvalidLogin):
		writeError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "invalid email or password")
	case errors.Is(err, authenticator.ErrExpiredToken):
		writeError(w, http.StatusUnauthorized, "TOKEN_EXPIRED", "token has expired")
	case errors.Is(err, authenticator.ErrInvalidToken),
		errors.Is(err, authenticator.ErrInvalidMethod),
		errors.Is(err, entity.ErrInvalidTokenType),
		errors.Is(err, entity.ErrTokenRevoked):
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid or revoked token")
	case errors.Is(err, entity.ErrAccessDenied):
		writeError(w, http.StatusForbidden, "ACCESS_DENIED", "access denied")
	case errors.Is(err, entity.ErrUserNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "user not found")
	case errors.Is(err, entity.ErrWalletNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "wallet not found")
	case errors.Is(err, entity.ErrDealNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "deal not found")
	case errors.Is(err, entity.ErrUserAlreadyExists):
		writeError(w, http.StatusConflict, "USER_ALREADY_EXISTS", "user already exists")
	case errors.Is(err, entity.ErrInvalidDealStatus):
		writeError(w, http.StatusConflict, "INVALID_DEAL_STATUS", "invalid deal status for this operation")
	case errors.Is(err, entity.ErrResourceLocked):
		markTransientError(w)
		writeError(w, http.StatusConflict, "RESOURCE_LOCKED", "resource is currently locked")
	case errors.Is(err, entity.ErrIdempotencyInProgress):
		markTransientError(w)
		writeError(w, http.StatusConflict, "IDEMPOTENCY_IN_PROGRESS", "request is already in progress")
	case errors.Is(err, entity.ErrInsufficientFunds):
		writeError(w, http.StatusUnprocessableEntity, "INSUFFICIENT_FUNDS", "insufficient funds")
	case errors.Is(err, entity.ErrIdempotencyMismatch):
		writeError(w, http.StatusUnprocessableEntity, "IDEMPOTENCY_MISMATCH", "idempotency key reused with different request")
	default:
		log.Printf("internal server error: %v", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
	}
}
