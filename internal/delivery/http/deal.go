package httpdelivery

import (
	"context"
	"errors"
	"escrow-service/internal/entity"
	"escrow-service/internal/usecase"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/shopspring/decimal"
)

type DealUsecase interface {
	Create(ctx context.Context, input usecase.CreateDealInput) (*entity.Deal, error)
	GetByID(ctx context.Context, dealID, userID int64) (*entity.Deal, error)
	ListByUserID(ctx context.Context, userID int64) ([]*entity.Deal, error)
	Fund(ctx context.Context, dealID, userID int64) (*entity.Deal, error)
	Complete(ctx context.Context, dealID, userID int64) (*entity.Deal, error)
	Cancel(ctx context.Context, dealID, userID int64) (*entity.Deal, error)
	Dispute(ctx context.Context, dealID, userID int64) (*entity.Deal, error)
	ResolveDispute(ctx context.Context, dealID int64, releaseToSeller bool) (*entity.Deal, error)
}

type DealHandler struct {
	deals DealUsecase
}

func NewDealHandler(deals DealUsecase) *DealHandler {
	if isNilInterface(deals) {
		panic("httpdelivery: NewDealHandler requires non-nil DealUsecase")
	}

	return &DealHandler{
		deals: deals,
	}
}

type createDealRequest struct {
	SellerID    int64           `json:"seller_id"`
	Amount      decimal.Decimal `json:"amount"`
	Description string          `json:"description"`
}

type resolveDisputeRequest struct {
	ReleaseToSeller *bool `json:"release_to_seller"`
}

type dealResponse struct {
	ID          int64             `json:"id"`
	BuyerID     int64             `json:"buyer_id"`
	SellerID    int64             `json:"seller_id"`
	Amount      string            `json:"amount"`
	Currency    string            `json:"currency"`
	Status      entity.DealStatus `json:"status"`
	Description string            `json:"description"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

type listDealsResponse struct {
	Deals []dealResponse `json:"deals"`
}

func parseDealID(r *http.Request) (int64, error) {
	raw := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, entity.ErrInvalidInput
	}
	return id, nil
}

func toDealResponse(deal *entity.Deal) (dealResponse, error) {
	if deal == nil {
		return dealResponse{}, errors.New("deal usecase returned nil deal")
	}

	return dealResponse{
		ID:          deal.ID,
		BuyerID:     deal.BuyerID,
		SellerID:    deal.SellerID,
		Amount:      deal.Amount.StringFixed(2),
		Currency:    deal.Currency,
		Status:      deal.Status,
		Description: deal.Description,
		CreatedAt:   deal.CreatedAt,
		UpdatedAt:   deal.UpdatedAt,
	}, nil
}

func toListDealsResponse(deals []*entity.Deal) (listDealsResponse, error) {
	items := make([]dealResponse, 0, len(deals))
	for _, deal := range deals {
		item, err := toDealResponse(deal)
		if err != nil {
			return listDealsResponse{}, err
		}
		items = append(items, item)
	}

	return listDealsResponse{
		Deals: items,
	}, nil
}

func writeDealResponse(ctx context.Context, w http.ResponseWriter, status int, deal *entity.Deal) {
	resp, err := toDealResponse(deal)
	if err != nil {
		handleError(ctx, w, err)
		return
	}

	writeJSON(ctx, w, status, resp)
}

func (h *DealHandler) handleDealAction(
	w http.ResponseWriter,
	r *http.Request,
	action func(ctx context.Context, dealID, userID int64) (*entity.Deal, error),
) {
	userID, ok := userIDFromContext(r.Context())
	if !ok {
		handleError(r.Context(), w, errors.New("authenticated user not found in context"))
		return
	}

	dealID, err := parseDealID(r)
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	deal, err := action(r.Context(), dealID, userID)
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	writeDealResponse(r.Context(), w, http.StatusOK, deal)
}

func (h *DealHandler) Create(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r.Context())
	if !ok {
		handleError(r.Context(), w, errors.New("authenticated user not found in context"))
		return
	}

	var req createDealRequest
	if err := decodeJSON(w, r, &req); err != nil {
		handleError(r.Context(), w, err)
		return
	}

	deal, err := h.deals.Create(r.Context(), usecase.CreateDealInput{
		BuyerID:     userID,
		SellerID:    req.SellerID,
		Amount:      req.Amount,
		Description: req.Description,
	})
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	writeDealResponse(r.Context(), w, http.StatusCreated, deal)
}

func (h *DealHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r.Context())
	if !ok {
		handleError(r.Context(), w, errors.New("authenticated user not found in context"))
		return
	}

	deals, err := h.deals.ListByUserID(r.Context(), userID)
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	resp, err := toListDealsResponse(deals)
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	writeJSON(r.Context(), w, http.StatusOK, resp)
}

func (h *DealHandler) GetByID(w http.ResponseWriter, r *http.Request) {
	h.handleDealAction(w, r, h.deals.GetByID)
}

func (h *DealHandler) Fund(w http.ResponseWriter, r *http.Request) {
	h.handleDealAction(w, r, h.deals.Fund)
}

func (h *DealHandler) Complete(w http.ResponseWriter, r *http.Request) {
	h.handleDealAction(w, r, h.deals.Complete)
}

func (h *DealHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	h.handleDealAction(w, r, h.deals.Cancel)
}

func (h *DealHandler) Dispute(w http.ResponseWriter, r *http.Request) {
	h.handleDealAction(w, r, h.deals.Dispute)
}

func (h *DealHandler) ResolveDispute(w http.ResponseWriter, r *http.Request) {
	dealID, err := parseDealID(r)
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	var req resolveDisputeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		handleError(r.Context(), w, err)
		return
	}
	if req.ReleaseToSeller == nil {
		handleError(r.Context(), w, entity.ErrInvalidInput)
		return
	}

	deal, err := h.deals.ResolveDispute(r.Context(), dealID, *req.ReleaseToSeller)
	if err != nil {
		handleError(r.Context(), w, err)
		return
	}

	writeDealResponse(r.Context(), w, http.StatusOK, deal)
}
