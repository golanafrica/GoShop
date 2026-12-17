package paymenthandler

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/interfaces/middl"
	"Goshop/interfaces/utils"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"
)

type AdminWebhookHandler struct {
	db *sql.DB
}

// The repository argument is retained for existing route wiring. The audited
// operation must always use the database transaction, never a repo-only fallback.
func NewAdminWebhookHandler(_ repository.PaymentRepository, db *sql.DB) *AdminWebhookHandler {
	return &AdminWebhookHandler{db: db}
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

	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" {
		return utils.ErrInvalidPayload
	}
	provider := entity.PaymentProvider(req.Provider)

	// Never requeue without the ability to write the corresponding audit.
	if h.db == nil {
		logger.Error().Msg("Requeue requires an audit database")
		return utils.ErrInternalServer
	}

	// Mode production : Requeue + audit dans une seule transaction atomique
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		logger.Error().Err(err).Msg("Failed to begin requeue transaction")
		return utils.ErrInternalServer
	}

	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			logger.Error().Err(err).Msg("Failed to rollback requeue transaction")
		}
	}()

	// 1. Requeue via requête directe pour rester dans la même TX
	res, err := tx.ExecContext(ctx, `
		UPDATE payment_webhooks
		SET dead_lettered = false,
		    dead_lettered_at = NULL,
		    retry_count = 0,
		    claimed_at = NULL,
		    claim_id = NULL,
		    processing_error = NULL,
		    last_error = NULL
		WHERE provider = $1 AND external_id = $2
		  AND dead_lettered = true AND processed = false
		  AND signature_validated = true
	`, provider, req.ExternalID)
	if err != nil {
		logger.Error().Err(err).Msg("Failed to requeue webhook")
		return utils.ErrInternalServer
	}

	n, err := res.RowsAffected()
	if err != nil {
		logger.Error().Err(err).Msg("Failed to read requeue rows affected")
		return utils.ErrInternalServer
	}
	if n == 0 {
		return utils.ErrNotFound
	}
	if n != 1 {
		logger.Error().Int64("rows", n).Msg("Unexpected requeue row count")
		return utils.ErrInternalServer
	}

	// 2. Audit dans la même transaction
	_, err = tx.ExecContext(ctx, `
		INSERT INTO webhook_requeue_audit (provider, external_id, admin_user_id, reason)
		VALUES ($1, $2, $3, $4)
	`, req.Provider, req.ExternalID, adminID, req.Reason)
	if err != nil {
		logger.Error().Err(err).Msg("Failed to write requeue audit")
		return utils.ErrInternalServer
	}

	if err = tx.Commit(); err != nil {
		logger.Error().Err(err).Msg("Failed to commit requeue transaction")
		return utils.ErrInternalServer
	}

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
