package paymenthandler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	paymentdto "Goshop/application/dto/payment_dto"
	"Goshop/application/metrics"
	paymentusecase "Goshop/application/usecase/payment_usecase"
	withdrawalusecase "Goshop/application/usecase/withdrawal_usecase"
	"Goshop/domain/entity"
	paymentinfra "Goshop/infrastructure/payment"
	"Goshop/interfaces/utils"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"
)

const maxWebhookSize = 1 << 20 // 1 MB

type ProcessWebhookUseCaseInterface interface {
	Execute(ctx context.Context, providerCode entity.PaymentProvider, payload []byte, signature string) error
}

// WebhookHandler gère les webhooks des providers
type WebhookHandler struct {
	processUC       ProcessWebhookUseCaseInterface
	processPayoutUC *withdrawalusecase.ProcessPayoutWebhookUsecase
	registry        *paymentinfra.Registry
}

// NewWebhookHandler crée une nouvelle instance
func NewWebhookHandler(
	processUC ProcessWebhookUseCaseInterface,
	processPayoutUC *withdrawalusecase.ProcessPayoutWebhookUsecase,
	registry *paymentinfra.Registry,
) *WebhookHandler {
	return &WebhookHandler{
		processUC:       processUC,
		processPayoutUC: processPayoutUC,
		registry:        registry,
	}
}

func (h *WebhookHandler) HandleWebhook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	start := time.Now()
	logger := zerolog.Ctx(ctx)

	providerCode := chi.URLParam(r, "provider")
	if providerCode == "" {
		return utils.ErrInvalidPayload
	}

	provider := entity.PaymentProvider(providerCode)
	validProviders := map[entity.PaymentProvider]bool{
		entity.ProviderOrangeMoney: true,
		entity.ProviderMoovMoney:   true,
		entity.ProviderWave:        true,
		entity.ProviderYengaPay:    true,
	}
	if !validProviders[provider] {
		return utils.NewAppError("INVALID_PROVIDER", "unknown provider: "+providerCode, http.StatusBadRequest)
	}

	limitedBody := io.LimitReader(r.Body, maxWebhookSize+1)
	payload, err := io.ReadAll(limitedBody)
	if err != nil {
		logger.Error().Err(err).Msg("Failed to read webhook payload")
		return utils.ErrInvalidPayload
	}
	defer r.Body.Close()

	if int64(len(payload)) > maxWebhookSize {
		logger.Warn().Str("provider", providerCode).Int64("size", int64(len(payload))).Msg("Webhook payload too large")
		return utils.NewAppError("PAYLOAD_TOO_LARGE", "webhook payload exceeds 1MB limit", http.StatusRequestEntityTooLarge)
	}

	signature := r.Header.Get("x-webhook-hash")
	if signature == "" {
		signature = r.Header.Get("X-Webhook-Hash")
	}
	if signature == "" {
		signature = r.Header.Get("X-Signature")
	}
	if signature == "" {
		signature = r.URL.Query().Get("signature")
	}

	eventType := r.Header.Get("x-yengapay-event")
	if eventType == "" {
		eventType = r.Header.Get("X-Yengapay-Event")
	}
	if eventType == "" {
		eventType = "unknown"
	}

	metrics.WebhookReceivedTotal.WithLabelValues(providerCode, eventType).Inc()

	logger.Info().
		Str("provider", providerCode).
		Str("event_type", eventType).
		Int("payload_size", len(payload)).
		Bool("has_signature", signature != "").
		Msg("Processing webhook")

	// ROUTAGE : payout YengaPay -> usecase dedie, sinon paiement entrant
	if provider == entity.ProviderYengaPay && strings.HasPrefix(eventType, "payout.") {
		err = h.handlePayoutWebhook(ctx, provider, payload, signature, eventType)
	} else {
		err = h.processUC.Execute(ctx, provider, payload, signature)
	}

	duration := time.Since(start).Seconds()
	metrics.WebhookProcessingDuration.WithLabelValues(providerCode).Observe(duration)

	if err != nil {
		metrics.WebhookProcessedTotal.WithLabelValues(providerCode, "error").Inc()
		metrics.ApplicationErrorsTotal.WithLabelValues("webhook_processing", "webhook_handler").Inc()

		if errors.Is(err, paymentusecase.ErrWebhookValidation) {
			logger.Warn().Err(err).Msg("Webhook validation failed")
			return utils.NewAppError("WEBHOOK_VALIDATION_FAILED", err.Error(), http.StatusBadRequest)
		}

		// 🛡️ CORRECTION CRITIQUE : C'est le SEUL cas où on retourne 200 OK pour une "erreur"
		// Cela dit au fournisseur : "J'ai déjà traité cet événement, arrête de me l'envoyer."
		if errors.Is(err, paymentusecase.ErrWebhookAlreadyProcessed) {
			logger.Info().Msg("Webhook already processed (idempotent, returning 200)")
			metrics.WebhookProcessedTotal.WithLabelValues(providerCode, "duplicate").Inc()
			response := paymentdto.WebhookResponse{
				Status:  "received",
				Message: "webhook already processed",
			}
			utils.WriteJSON(w, http.StatusOK, response)
			return nil
		}

		// 🛡️ CORRECTION CRITIQUE : Pour toute autre erreur de traitement, on retourne 500.
		// Cela force le fournisseur (Yenga, Orange, etc.) à réessayer l'envoi du webhook plus tard.
		logger.Error().Err(err).Msg("Webhook processing failed (returning 500 to trigger provider retry)")
		return utils.NewAppError("WEBHOOK_PROCESSING_FAILED", err.Error(), http.StatusInternalServerError)
	}

	metrics.WebhookProcessedTotal.WithLabelValues(providerCode, "success").Inc()

	response := paymentdto.WebhookResponse{
		Status:  "received",
		Message: "webhook processed",
	}
	utils.WriteJSON(w, http.StatusOK, response)
	return nil
}

// handlePayoutWebhook traite les webhooks de retrait (Cash-Out)
func (h *WebhookHandler) handlePayoutWebhook(
	ctx context.Context,
	provider entity.PaymentProvider,
	payload []byte,
	signature string,
	eventType string,
) error {
	logger := zerolog.Ctx(ctx)

	providerInstance, err := h.registry.Get(provider)
	if err != nil {
		logger.Error().Err(err).Str("provider", string(provider)).Msg("Provider not found in registry for payout webhook")
		return err
	}

	// Verify the HMAC over the raw body before using any of its fields.
	event, err := providerInstance.ValidateWebhook(ctx, payload, signature)
	if err != nil {
		logger.Warn().Err(err).Msg("Invalid payout webhook")
		return fmt.Errorf("%w: invalid payout webhook", paymentusecase.ErrWebhookValidation)
	}
	if event == nil {
		return fmt.Errorf("%w: missing validated webhook", paymentusecase.ErrWebhookValidation)
	}

	providerRef, signedPayload, err := parseSignedPayoutPayload(payload, eventType)
	if err != nil {
		return fmt.Errorf("%w: %v", paymentusecase.ErrWebhookValidation, err)
	}
	if h.processPayoutUC == nil {
		return fmt.Errorf("payout webhook processor not configured")
	}

	err = h.processPayoutUC.Execute(ctx, providerRef, eventType, signedPayload)
	if err != nil {
		logger.Error().Err(err).Str("provider_ref", providerRef).Msg("Failed to process payout webhook")
		return err // Cette erreur sera catchée par HandleWebhook et retournera un 500
	}

	logger.Info().
		Str("provider_ref", providerRef).
		Str("event_type", eventType).
		Msg("Payout webhook processed successfully")
	return nil
}

// parseSignedPayoutPayload is called only after HMAC verification. The header
// is not covered by that HMAC, so its claimed outcome must agree with status
// in the signed JSON. A withdrawal stores the cash-out response's id; do not
// substitute a payment intent ID or an unrelated operator transaction ID.
func parseSignedPayoutPayload(payload []byte, eventType string) (string, map[string]interface{}, error) {
	var body map[string]interface{}
	if err := json.Unmarshal(payload, &body); err != nil {
		return "", nil, fmt.Errorf("invalid payout JSON: %w", err)
	}
	for _, key := range []string{"paymentStatus", "paymentIntentId"} {
		if value, exists := body[key]; exists && value != nil {
			if str, ok := value.(string); !ok || str != "" {
				return "", nil, fmt.Errorf("incoming payment fields in payout webhook")
			}
		}
	}
	status, _ := body["status"].(string)
	switch eventType {
	case "payout.success":
		if status != "SUCCESS" {
			return "", nil, fmt.Errorf("payout event does not match signed SUCCESS status")
		}
	case "payout.failed":
		if status != "FAILED" {
			return "", nil, fmt.Errorf("payout event does not match signed FAILED status")
		}
	default:
		return "", nil, fmt.Errorf("unsupported payout event type")
	}
	id, _ := body["id"].(string)
	if id == "" || strings.TrimSpace(id) != id {
		return "", nil, fmt.Errorf("missing or invalid signed payout id")
	}
	return id, body, nil
}
