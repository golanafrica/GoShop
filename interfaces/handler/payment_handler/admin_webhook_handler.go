package paymenthandler

import (
	"database/sql"
	"encoding/json"
	"net/http"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/interfaces/middl"
	"Goshop/interfaces/utils"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"
)

type AdminWebhookHandler struct {
	paymentRepo repository.PaymentRepository
	db          *sql.DB
}

func NewAdminWebhookHandler(paymentRepo repository.PaymentRepository, db *sql.DB) *AdminWebhookHandler {
	return &AdminWebhookHandler{
		paymentRepo: paymentRepo,
		db:          db,
	}
}

type requeueWebhookRequest struct {
	Provider   string `json:"provider"`
	ExternalID string `json:"external_id"`
	Reason     string `json:"reason"`
}

// RequeueDeadLetterWebhook réinjecte un webhook depuis la Dead Letter Queue
// @Summary Requeue a dead-lettered webhook
// @Tags Admin
// @Accept json
// @Produce json
// @Param request body requeueWebhookRequest true "Provider + external_id + reason"
// @Success 200 {object} map[string]string
// @Failure 400 {object} utils.AppError
// @Failure 401 {object} utils.AppError
// @Failure 500 {object} utils.AppError
// @Security ApiKeyAuth
// @Router /api/admin/webhooks/requeue [post]
func (h *AdminWebhookHandler) RequeueDeadLetterWebhook(w http.ResponseWriter, r *http.Request) error {
	logger := zerolog.Ctx(r.Context())
	ctx := r.Context()

	var req requeueWebhookRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return utils.ErrInvalidPayload
	}
	if req.Provider == "" || req.ExternalID == "" {
		return utils.ErrInvalidPayload
	}

	adminID, ok := utils.UserIDFromContext(ctx)
	if !ok || adminID == "" {
		return utils.ErrUnauthorized
	}

	provider := entity.PaymentProvider(req.Provider)

	if err := h.paymentRepo.RequeueDeadLetterWebhook(ctx, provider, req.ExternalID); err != nil {
		logger.Error().Err(err).
			Str("provider", req.Provider).
			Str("external_id", req.ExternalID).
			Msg("Failed to requeue dead-letter webhook")
		return utils.ErrInternalServer
	}

	// 🆕 PR-139 : Audit trail (safe si db nil en test)
	if h.db != nil {
		_, auditErr := h.db.ExecContext(ctx, `
			INSERT INTO webhook_requeue_audit (provider, external_id, admin_user_id, reason)
			VALUES ($1, $2, $3, $4)
		`, req.Provider, req.ExternalID, adminID, req.Reason)
		if auditErr != nil {
			logger.Warn().Err(auditErr).Msg("Failed to write requeue audit trail")
		}
	}

	logger.Info().
		Str("provider", req.Provider).
		Str("external_id", req.ExternalID).
		Str("admin_id", adminID).
		Msg("Webhook requeued from dead letter")

	utils.WriteJSON(w, http.StatusOK, map[string]string{
		"status":      "requeued",
		"provider":    req.Provider,
		"external_id": req.ExternalID,
	})
	return nil
}

// RegisterAdminRoutes enregistre les routes admin des webhooks
func (h *AdminWebhookHandler) RegisterAdminRoutes(r chi.Router) {
	r.Post("/webhooks/requeue", middl.ErrorHandler(h.RequeueDeadLetterWebhook))
}
