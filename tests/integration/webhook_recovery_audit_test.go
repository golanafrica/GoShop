package integration

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"Goshop/domain/entity"
	paymentrepo "Goshop/infrastructure/postgres/payment"
	paymenthandler "Goshop/interfaces/handler/payment_handler"
	"Goshop/interfaces/utils"
	"Goshop/tests/testutils"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWebhookRecovery_RealSchemaAndAuditedRequeue(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	server := testutils.NewTestServer(t)
	ctx := context.Background()
	repo := paymentrepo.NewPaymentRepositoryPostgres(server.DB)
	provider := entity.ProviderYengaPay
	id := uuid.NewString()
	fresh := uuid.NewString()
	invalid := uuid.NewString()
	oldClaim := uuid.NewString()

	t.Cleanup(func() {
		_, err := server.DB.Exec("DELETE FROM webhook_requeue_audit WHERE provider = $1 AND external_id = $2", provider, id)
		require.NoError(t, err)
		_, err = server.DB.Exec("DELETE FROM payment_webhooks WHERE provider = $1 AND external_id IN ($2, $3, $4)", provider, id, fresh, invalid)
		require.NoError(t, err)
	})

	_, err := server.DB.Exec(`
		INSERT INTO payment_webhooks (provider, external_id, event_type, payload,
			signature, signature_validated, processed, processing_error, received_at, claim_id, retry_count)
		VALUES ($1, $2, 'payment.success', '{"raw":"{}"}', 'signature', true, false, 'PROCESSING',
			NOW() - INTERVAL '1 hour', $3, 4),
		       ($1, $4, 'payment.success', '{"raw":"{}"}', 'signature', true, false, NULL,
			NOW(), NULL, 0),
		       ($1, $5, 'payment.success', '{"raw":"{}"}', 'signature', false, false, NULL,
			NOW() - INTERVAL '1 hour', NULL, 0)
	`, provider, id, oldClaim, fresh, invalid)
	require.NoError(t, err)

	stuck, err := repo.FindStuckWebhooks(ctx, 15, 2000)
	require.NoError(t, err)
	found := false
	for _, wh := range stuck {
		require.NotEqual(t, fresh, wh.ExternalID, "fresh webhook must not be recovered early")
		require.NotEqual(t, invalid, wh.ExternalID, "invalid signature must not be recovered")
		if wh.ExternalID == id {
			found = true
			require.Equal(t, 4, wh.RetryCount)
		}
	}
	require.True(t, found, "legacy claim with null claimed_at must use received_at")

	require.NoError(t, repo.IncrementWebhookRetryCount(ctx, provider, id))
	require.Error(t, repo.IncrementWebhookRetryCount(ctx, provider, id), "retry budget must not be exceeded")
	stuck, err = repo.FindStuckWebhooks(ctx, 15, 2000)
	require.NoError(t, err)
	found = false
	for _, wh := range stuck {
		if wh.ExternalID == id {
			found = true
			require.Equal(t, 5, wh.RetryCount)
		}
	}
	require.True(t, found, "exhausted webhook must be discoverable after a scheduler crash")
	require.NoError(t, repo.MarkWebhookDeadLetter(ctx, provider, id, "exhausted"))

	// Simulate a legacy DLQ row that still contains an old claim token.
	_, err = server.DB.Exec("UPDATE payment_webhooks SET claim_id = $1 WHERE provider = $2 AND external_id = $3", oldClaim, provider, id)
	require.NoError(t, err)

	handler := paymenthandler.NewAdminWebhookHandler(repo, server.DB)
	requeue := func() error {
		body := fmt.Sprintf(`{"provider":"%s","external_id":"%s","reason":"verified manual retry"}`, provider, id)
		req := httptest.NewRequest(http.MethodPost, "/api/admin/webhooks/requeue", strings.NewReader(body))
		req = req.WithContext(utils.WithUserID(ctx, "integration-admin"))
		return handler.RequeueDeadLetterWebhook(httptest.NewRecorder(), req)
	}
	require.NoError(t, requeue())
	require.Equal(t, utils.ErrNotFound, requeue(), "second requeue must not create another audit")

	var deadLettered, processed bool
	var retry int
	var claimID, processingError sql.NullString
	var claimedAt sql.NullTime
	err = server.DB.QueryRow(`
		SELECT dead_lettered, processed, retry_count, claim_id, processing_error, claimed_at
		FROM payment_webhooks WHERE provider = $1 AND external_id = $2
	`, provider, id).Scan(&deadLettered, &processed, &retry, &claimID, &processingError, &claimedAt)
	require.NoError(t, err)
	require.False(t, deadLettered)
	require.False(t, processed)
	require.Zero(t, retry)
	require.False(t, claimID.Valid)
	require.False(t, claimedAt.Valid)
	require.False(t, processingError.Valid)

	var auditCount int
	err = server.DB.QueryRow(`
		SELECT COUNT(*) FROM webhook_requeue_audit
		WHERE provider = $1 AND external_id = $2 AND admin_user_id = 'integration-admin'
		  AND reason = 'verified manual retry'
	`, provider, id).Scan(&auditCount)
	require.NoError(t, err)
	require.Equal(t, 1, auditCount)
}
