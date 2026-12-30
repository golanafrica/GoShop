package entity

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewPayment_InitializesCommissionStatusPending(t *testing.T) {
	payment, err := NewPayment(uuid.New(), uuid.New(), ProviderYengaPay, 50000)

	require.NoError(t, err)
	require.NotNil(t, payment)
	assert.NotEmpty(t, payment.CommissionStatus)
	assert.Equal(t, CommissionStatusPending, payment.CommissionStatus)
}
