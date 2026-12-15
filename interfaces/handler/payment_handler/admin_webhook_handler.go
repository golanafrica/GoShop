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
// @Failure 404 {object} utils.AppError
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

	// 🆕 PR-C : Si db est nil (mode test), on utilise le repo directement sans audit transactionnel
	if h.db == nil {
		if err := h.paymentRepo.RequeueDeadLetterWebhook(ctx, provider, req.ExternalID); err != nil {
			logger.Error().Err(err).Msg("Failed to requeue dead-letter webhook (test mode)")
			return utils.ErrInternalServer
		}
		utils.WriteJSON(w, http.StatusOK, map[string]string{
			"status":      "requeued",
			"provider":    req.Provider,
			"external_id": req.ExternalID,
		})
		return nil
	}

	// Mode production : Requeue + audit dans une seule transaction atomique
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		logger.Error().Err(err).Msg("Failed to begin requeue transaction")
		return utils.ErrInternalServer
	}

	var txErr error
	defer func() {
		if txErr != nil {
			_ = tx.Rollback()
		}
	}()

	// 1. Requeue via requête directe pour rester dans la même TX
	res, err := tx.ExecContext(ctx, `
		UPDATE payment_webhooks
		SET dead_lettered = false,
		    dead_lettered_at = NULL,
		    retry_count = 0,
		    claimed_at = NULL,
		    last_error = NULL,
		    updated_at = NOW()
		WHERE provider = $1 AND external_id = $2
		  AND dead_lettered = true
	`, provider, req.ExternalID)
	if err != nil {
		txErr = err
		logger.Error().Err(err).Msg("Failed to requeue webhook")
		return utils.ErrInternalServer
	}

	n, _ := res.RowsAffected()
	if n == 0 {
		txErr = utils.ErrNotFound
		return utils.ErrNotFound
	}

	// 2. Audit dans la même transaction
	_, err = tx.ExecContext(ctx, `
		INSERT INTO webhook_requeue_audit (provider, external_id, admin_user_id, reason)
		VALUES ($1, $2, $3, $4)
	`, req.Provider, req.ExternalID, adminID, req.Reason)
	if err != nil {
		txErr = err
		logger.Error().Err(err).Msg("Failed to write requeue audit")
		return utils.ErrInternalServer
	}

	if err = tx.Commit(); err != nil {
		txErr = err
		logger.Error().Err(err).Msg("Failed to commit requeue transaction")
		return utils.ErrInternalServer
	}
	// Commit réussi, on annule le flag de rollback
	txErr = nil

	logger.Info().
		Str("provider", req.Provider).
		Str("external_id", req.ExternalID).
		Str("admin_id", adminID).
		Msg("Webhook requeued from dead letter with audit")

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
