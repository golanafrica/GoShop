package installmenthandler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	installment_dto "Goshop/application/dto/installment_dto"
	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/interfaces/middl"
	"Goshop/interfaces/utils"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"
)

// ============================================================
// INTERFACES (Découplage du handler)
// ============================================================

type ConfigurePlanUC interface {
	Execute(ctx context.Context, req installmentusecase.ConfigurePlanRequest) (*entity.InstallmentPlan, error)
}

type GetInstallmentsUC interface {
	Execute(ctx context.Context, orderID string) (*installmentusecase.InstallmentsResponse, error)
}

type ReleaseEscrowUC interface {
	Execute(ctx context.Context, orderID string) (*installmentusecase.ReleaseResponse, error)
}

type GetMerchantDashboardUC interface {
	Execute(ctx context.Context, shopID string) (*installment_dto.MerchantInstallmentDashboardResponse, []*installment_dto.InstallmentOrderSummary, error)
}

type ProcessInstallmentPaymentUC interface {
	Execute(ctx context.Context, req installmentusecase.ProcessPaymentRequest) error
}

// ============================================================
// HANDLER
// ============================================================

type InstallmentHandler struct {
	configurePlanUC        ConfigurePlanUC
	createOrderUC          *installmentusecase.CreateInstallmentOrderUsecase // 🆕 AJOUTÉ
	getInstallmentsUC      GetInstallmentsUC
	releaseEscrowUC        ReleaseEscrowUC
	getMerchantDashboardUC GetMerchantDashboardUC
	processPaymentUC       ProcessInstallmentPaymentUC
	initiateInstallmentPaymentUC *installmentusecase.InitiateInstallmentPaymentUsecase
}

func NewInstallmentHandler(
	configurePlanUC ConfigurePlanUC,
	createOrderUC *installmentusecase.CreateInstallmentOrderUsecase,
	getInstallmentsUC GetInstallmentsUC,
	releaseEscrowUC ReleaseEscrowUC,
	getMerchantDashboardUC GetMerchantDashboardUC,
) *InstallmentHandler {
	return &InstallmentHandler{
		configurePlanUC:        configurePlanUC,
		createOrderUC:          createOrderUC,
		getInstallmentsUC:      getInstallmentsUC,
		releaseEscrowUC:        releaseEscrowUC,
		getMerchantDashboardUC: getMerchantDashboardUC,
	}
}

func (h *InstallmentHandler) WithProcessInstallmentPaymentUC(uc ProcessInstallmentPaymentUC) *InstallmentHandler {
	h.processPaymentUC = uc
	return h
}

func (h *InstallmentHandler) WithInitiateInstallmentPaymentUC(uc *installmentusecase.InitiateInstallmentPaymentUsecase) *InstallmentHandler {
	h.initiateInstallmentPaymentUC = uc
	return h
}

func (h *InstallmentHandler) RegisterRoutes(r chi.Router, collabRepo repository.ShopCollaboratorRepository, idempotency func(http.Handler) http.Handler) {
	r.With(middl.RequireShopPermission(collabRepo, middl.ShopPermissionManageProducts), idempotency).Post("/products/{product_id}/installment-plan", middl.ErrorHandler(h.ConfigurePlan))
	r.Get("/products/{product_id}/installment-plan", middl.ErrorHandler(h.GetPlan))

	// 🆕 AJOUT : Endpoint pour créer une commande en tranches
	r.With(middl.RequireShopPermission(collabRepo, middl.ShopPermissionManageOrders), idempotency).Post("/orders/installment", middl.ErrorHandler(h.CreateInstallmentOrder))

	r.Get("/orders/{order_id}/installments", middl.ErrorHandler(h.GetInstallments))
	r.With(middl.RequireShopOwner(), idempotency).Post("/orders/{order_id}/release-escrow", middl.ErrorHandler(h.ReleaseEscrow))
	r.With(middl.RequireShopPermission(collabRepo, middl.ShopPermissionManageOrders), idempotency).Post("/orders/{order_id}/installments/pay", middl.ErrorHandler(h.PayInstallment))
	r.With(middl.RequireShopPermission(collabRepo, middl.ShopPermissionManageOrders), idempotency).Post("/orders/{order_id}/installments/initiate", middl.ErrorHandler(h.InitiateInstallmentPayment))
	// 🆕 v5.3.0 : Routes Dashboard Marchand
	r.With(middl.RequireShopPermission(collabRepo, middl.ShopPermissionViewReports)).Get("/merchant/installments/dashboard", middl.ErrorHandler(h.GetMerchantDashboard))
}

// ============================================================
// POST /api/products/{product_id}/installment-plan
// ============================================================
func (h *InstallmentHandler) ConfigurePlan(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	start := time.Now()
	logger := zerolog.Ctx(ctx)

	productID := chi.URLParam(r, "product_id")
	if productID == "" {
		return utils.NewAppError("INVALID_PRODUCT_ID", "ID du produit manquant", http.StatusBadRequest)
	}

	var req struct {
		NbTranches       int    `json:"nb_tranches"`
		DelaiJours       int    `json:"delai_jours"`
		DeliveryZoneCode string `json:"delivery_zone_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		logger.Error().Err(err).Msg("Invalid JSON payload for installment plan")
		return utils.ErrInvalidPayload
	}

	plan, err := h.configurePlanUC.Execute(ctx, installmentusecase.ConfigurePlanRequest{
		ProductID:        productID,
		NbTranches:       req.NbTranches,
		DelaiJours:       req.DelaiJours,
		DeliveryZoneCode: req.DeliveryZoneCode,
	})
	duration := time.Since(start).Seconds()

	if err != nil {
		logger.Error().Err(err).Str("product_id", productID).Float64("duration_seconds", duration).Msg("Failed to configure installment plan")
		return utils.NewAppError("CONFIGURE_PLAN_FAILED", err.Error(), http.StatusBadRequest)
	}

	logger.Info().Str("product_id", productID).Str("plan_id", plan.ID).Int("tranches", plan.NbTranches).Float64("duration_seconds", duration).Msg("Installment plan configured successfully")

	utils.WriteJSON(w, http.StatusOK, map[string]interface{}{"success": true, "plan": plan})
	return nil
}

// ============================================================
// GET /api/products/{product_id}/installment-plan
// ============================================================
func (h *InstallmentHandler) GetPlan(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	logger := zerolog.Ctx(ctx)

	productID := chi.URLParam(r, "product_id")
	if productID == "" {
		return utils.NewAppError("INVALID_PRODUCT_ID", "ID du produit manquant", http.StatusBadRequest)
	}

	plan, err := h.configurePlanUC.Execute(ctx, installmentusecase.ConfigurePlanRequest{
		ProductID:  productID,
		NbTranches: 0,
		DelaiJours: 0,
	})

	if err != nil || plan == nil {
		logger.Debug().Str("product_id", productID).Msg("No installment plan found")
		utils.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"success": true, "plan": nil, "message": "Aucun plan configuré",
		})
		return nil
	}

	utils.WriteJSON(w, http.StatusOK, map[string]interface{}{"success": true, "plan": plan})
	return nil
}

// ============================================================
// 🆕 POST /api/orders/installment
// ============================================================
func (h *InstallmentHandler) CreateInstallmentOrder(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	logger := zerolog.Ctx(ctx)

	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return utils.NewAppError("UNAUTHORIZED", "Boutique non identifiée", http.StatusUnauthorized)
	}

	var req struct {
		CustomerID    string `json:"customer_id"`
		PaymentMethod string `json:"payment_method"`
		Items         []struct {
			ProductID  string `json:"product_id"`
			Quantity   int    `json:"quantity"`
			PriceCents int64  `json:"price_cents"`
		} `json:"items"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		logger.Error().Err(err).Msg("Invalid JSON payload for installment order")
		return utils.ErrInvalidPayload
	}

	if len(req.Items) == 0 {
		return utils.NewAppError("INVALID_PAYLOAD", "Au moins un article est requis", http.StatusBadRequest)
	}

	var items []*entity.OrderItem
	var totalCents int64
	for _, item := range req.Items {
		items = append(items, &entity.OrderItem{
			ProductID:  item.ProductID,
			Quantity:   item.Quantity,
			PriceCents: item.PriceCents,
		})
		totalCents += item.PriceCents * int64(item.Quantity)
	}

	order, err := h.createOrderUC.Execute(ctx, shop.ID.String(), req.CustomerID, totalCents, items)
	if err != nil {
		logger.Error().Err(err).Msg("Failed to create installment order")
		return utils.NewAppError("CREATE_ORDER_FAILED", err.Error(), http.StatusBadRequest)
	}

	logger.Info().Str("order_id", order.ID).Msg("Installment order created successfully")
	utils.WriteJSON(w, http.StatusCreated, map[string]interface{}{"success": true, "order": order})
	return nil
}

// ============================================================
// GET /api/orders/{order_id}/installments
// ============================================================
func (h *InstallmentHandler) GetInstallments(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	logger := zerolog.Ctx(ctx)

	orderID := chi.URLParam(r, "order_id")
	if orderID == "" {
		return utils.NewAppError("INVALID_ORDER_ID", "ID de commande manquant", http.StatusBadRequest)
	}

	resp, err := h.getInstallmentsUC.Execute(ctx, orderID)
	if err != nil {
		logger.Error().Err(err).Str("order_id", orderID).Msg("Failed to get installments")
		return utils.NewAppError("GET_INSTALLMENTS_FAILED", err.Error(), http.StatusInternalServerError)
	}

	utils.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success":         true,
		"installments":    resp.Installments,
		"total_paid":      resp.TotalPaid,
		"total_remaining": resp.TotalRemaining,
	})
	return nil
}

// ============================================================
// POST /api/orders/{order_id}/release-escrow
// ============================================================
func (h *InstallmentHandler) ReleaseEscrow(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	start := time.Now()
	logger := zerolog.Ctx(ctx)

	orderID := chi.URLParam(r, "order_id")
	if orderID == "" {
		return utils.NewAppError("INVALID_ORDER_ID", "ID de commande manquant", http.StatusBadRequest)
	}

	resp, err := h.releaseEscrowUC.Execute(ctx, orderID)
	duration := time.Since(start).Seconds()

	if err != nil {
		logger.Error().Err(err).Str("order_id", orderID).Float64("duration_seconds", duration).Msg("Failed to release escrow funds")
		return utils.NewAppError("RELEASE_ESCROW_FAILED", err.Error(), http.StatusBadRequest)
	}

	logger.Info().Str("order_id", orderID).Int64("net_cents", resp.NetMerchantCents).Int64("commission_cents", resp.CommissionCents).Float64("duration_seconds", duration).Msg("Escrow funds released successfully")

	utils.WriteJSON(w, http.StatusOK, map[string]interface{}{"success": true, "release": resp})
	return nil
}

// ============================================================
// 🆕 v5.3.0 : GET /api/merchant/installments/dashboard
// ============================================================
func (h *InstallmentHandler) GetMerchantDashboard(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	logger := zerolog.Ctx(ctx)

	shop, err := tenant.FromContext(ctx)
	if err != nil {
		logger.Warn().Err(err).Msg("Shop not found in context")
		return utils.NewAppError("UNAUTHORIZED", "Boutique non identifiée", http.StatusUnauthorized)
	}

	dashboard, summaries, err := h.getMerchantDashboardUC.Execute(ctx, shop.ID.String())
	if err != nil {
		logger.Error().Err(err).Str("shop_id", shop.ID.String()).Msg("Failed to get merchant dashboard")
		return utils.NewAppError("DASHBOARD_FETCH_FAILED", err.Error(), http.StatusInternalServerError)
	}

	utils.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success":   true,
		"dashboard": dashboard,
		"orders":    summaries,
	})
	return nil
}

// ============================================================
// POST /api/orders/{order_id}/installments/pay
// ============================================================
func (h *InstallmentHandler) PayInstallment(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	logger := zerolog.Ctx(ctx)

	if h.processPaymentUC == nil {
		return utils.NewAppError("INSTALLMENT_PAYMENT_UNAVAILABLE", "Encaissement d'échéance indisponible", http.StatusServiceUnavailable)
	}

	orderID := chi.URLParam(r, "order_id")
	if orderID == "" {
		return utils.NewAppError("INVALID_ORDER_ID", "ID de commande manquant", http.StatusBadRequest)
	}

	shop, err := tenant.FromContext(ctx)
	if err != nil || shop == nil {
		return utils.NewAppError("UNAUTHORIZED", "Boutique non identifiée", http.StatusUnauthorized)
	}

	var body struct {
		TrancheNum  int    `json:"tranche_num"`
		PaymentRef  string `json:"payment_ref"`
		AmountCents int64  `json:"amount_cents"`
		PaymentID   string `json:"payment_id"`
		Provider    string `json:"provider"`
		Currency    string `json:"currency"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		logger.Error().Err(err).Msg("Invalid JSON payload for installment payment")
		return utils.ErrInvalidPayload
	}

	paymentRef := strings.TrimSpace(body.PaymentRef)
	if body.TrancheNum <= 0 || paymentRef == "" || body.AmountCents <= 0 {
		return utils.NewAppError("INVALID_PAYLOAD", "tranche_num > 0, payment_ref non vide et amount_cents > 0 requis", http.StatusBadRequest)
	}

	if err := h.processPaymentUC.Execute(ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     orderID,
		TrancheNum:  body.TrancheNum,
		PaymentRef:  paymentRef,
		AmountCents: body.AmountCents,
		ShopID:      shop.ID.String(),
		PaymentID:   strings.TrimSpace(body.PaymentID),
		Provider:    strings.TrimSpace(body.Provider),
		Currency:    strings.TrimSpace(body.Currency),
	}); err != nil {
		logger.Error().Err(err).Str("order_id", orderID).Int("tranche_num", body.TrancheNum).Msg("Failed to process installment payment")
		return utils.NewAppError("INSTALLMENT_PAYMENT_FAILED", err.Error(), http.StatusBadRequest)
	}

	utils.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success":     true,
		"order_id":    orderID,
		"tranche_num": body.TrancheNum,
		"payment_ref": paymentRef,
	})
	return nil
}
// ============================================================
// POST /api/orders/{order_id}/installments/initiate
// ============================================================
func (h *InstallmentHandler) InitiateInstallmentPayment(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	logger := zerolog.Ctx(ctx)

	if h.initiateInstallmentPaymentUC == nil {
		return utils.NewAppError("INSTALLMENT_INITIATE_UNAVAILABLE", "Initiation de paiement d'échéance indisponible", http.StatusServiceUnavailable)
	}

	orderID := chi.URLParam(r, "order_id")
	if orderID == "" {
		return utils.NewAppError("INVALID_ORDER_ID", "ID de commande manquant", http.StatusBadRequest)
	}

	shop, err := tenant.FromContext(ctx)
	if err != nil || shop == nil {
		return utils.NewAppError("UNAUTHORIZED", "Boutique non identifiée", http.StatusUnauthorized)
	}

	var body struct {
		TrancheNum  int                    `json:"tranche_num"`
		Provider    string                 `json:"provider"`
		PhoneNumber string                 `json:"phone_number"`
		CustomerRef string                 `json:"customer_ref"`
		CallbackURL string                 `json:"callback_url"`
		WebhookURL  string                 `json:"webhook_url"`
		Metadata    map[string]interface{} `json:"metadata"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		logger.Error().Err(err).Msg("Invalid JSON payload for installment payment initiation")
		return utils.ErrInvalidPayload
	}

	provider := strings.TrimSpace(body.Provider)
	if body.TrancheNum <= 0 || provider == "" {
		return utils.NewAppError("INVALID_PAYLOAD", "tranche_num > 0 et provider non vide requis", http.StatusBadRequest)
	}

	metadata := make(map[string]interface{}, len(body.Metadata)+2)
	for k, v := range body.Metadata {
		metadata[k] = v
	}
	if ref := strings.TrimSpace(body.CustomerRef); ref != "" {
		metadata["customer_ref"] = ref
	}
	if wh := strings.TrimSpace(body.WebhookURL); wh != "" {
		metadata["webhook_url"] = wh
	}

	resp, err := h.initiateInstallmentPaymentUC.Execute(ctx, installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:      shop.ID.String(),
		OrderID:     orderID,
		TrancheNum:  body.TrancheNum,
		Provider:    entity.PaymentProvider(provider),
		PhoneNumber: strings.TrimSpace(body.PhoneNumber),
		CallbackURL: strings.TrimSpace(body.CallbackURL),
		Metadata:    metadata,
	})
	if err != nil {
		logger.Error().Err(err).Str("order_id", orderID).Int("tranche_num", body.TrancheNum).Msg("Failed to initiate installment payment")
		if errors.Is(err, installmentusecase.ErrInstallmentPaymentInProgress) {
			return utils.NewAppError("INSTALLMENT_PAYMENT_IN_PROGRESS", err.Error(), http.StatusConflict)
		}
		return utils.NewAppError("INSTALLMENT_INITIATE_FAILED", err.Error(), http.StatusBadRequest)
	}

	utils.WriteJSON(w, http.StatusCreated, resp)
	return nil
}
