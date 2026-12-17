package paymentusecase

import (
	"context"
	"errors"
	"testing"

	"Goshop/domain/entity"
	"Goshop/infrastructure/payment"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestWebhookClaim_InitialLeaseAndDeadLetterFence(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	uc := &ProcessWebhookUsecase{db: db}
	ctx := context.Background()
	event := &payment.WebhookEvent{EventType: "payment.success", ExternalID: "evt-123"}

	// Require the lease on INSERT as well as the fence in the conflict update.
	// The regex checks the specific clauses without depending on indentation.
	query := `(?s)INSERT INTO payment_webhooks .*claim_id, claimed_at.*VALUES .*NOW\(\).*ON CONFLICT .*WHERE payment_webhooks.processed = false AND payment_webhooks.dead_lettered = false.*COALESCE\(payment_webhooks.claimed_at, payment_webhooks.received_at\)`
	expect := func() *sqlmock.ExpectedExec {
		return mock.ExpectExec(query).
			WithArgs("yenga_pay", "payment.success", "evt-123", sqlmock.AnyArg(), "sig", true, sqlmock.AnyArg(), int(webhookClaimLease.Seconds()))
	}
	expect().WillReturnResult(sqlmock.NewResult(0, 1))
	claim, err := uc.recordWebhook(ctx, entity.ProviderYengaPay, event, []byte("{}"), "sig", true, "")
	require.NoError(t, err)
	require.NotEmpty(t, claim)

	expect().WillReturnResult(sqlmock.NewResult(0, 0))
	_, err = uc.recordWebhook(ctx, entity.ProviderYengaPay, event, []byte("{}"), "sig", true, "")
	require.ErrorIs(t, err, ErrWebhookAlreadyProcessed)

	expect().WillReturnResult(sqlmock.NewErrorResult(errors.New("rows unavailable")))
	_, err = uc.recordWebhook(ctx, entity.ProviderYengaPay, event, []byte("{}"), "sig", true, "")
	require.ErrorContains(t, err, "rows affected")
	require.NoError(t, mock.ExpectationsWereMet())
}
