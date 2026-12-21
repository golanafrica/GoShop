package entity

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRefundPayoutIdentityScopeAndCandidate(t *testing.T) {
	scope := RefundPayoutScope{Environment: "sandbox", OrganizationID: "org-1", ProjectID: "payout-1", PaymentMethod: "ORANGE_MONEY"}
	require.NoError(t, scope.Validate())
	badScope := scope
	badScope.Environment = ""
	require.Error(t, badScope.Validate())
	badScope = scope
	badScope.ProjectID = "../payin"
	require.Error(t, badScope.Validate())
	badScope = scope
	badScope.PaymentMethod = "orange_money"
	require.Error(t, badScope.Validate())

	for _, number := range []string{"71234567", "22671234567", "0022671234567", "+22671234567"} {
		got, err := RefundPayoutCandidate(number, "+22671234567", "ORANGE_MONEY")
		require.NoError(t, err)
		require.Equal(t, "+22671234567", got)
	}
	for _, number := range []string{"", "70000000", "+22670123456", "22571234567", "71 23 45 67", "71234568"} {
		_, err := RefundPayoutCandidate(number, "+22671234567", "ORANGE_MONEY")
		require.Error(t, err)
	}
	_, err := RefundPayoutCandidate("70000000", "+22670000000", "ORANGE_MONEY")
	require.Error(t, err)
	_, err = RefundPayoutCandidate("71234567", "+22671234567", "")
	require.Error(t, err)
	require.False(t, ValidOriginalRefundPayinRef("YPPO123"))
	require.False(t, ValidOriginalRefundPayinRef("ypco123"))
	require.False(t, ValidOriginalRefundPayinRef(" "))
	require.True(t, ValidOriginalRefundPayinRef("YP20260210.1512.91155279"))

	id := uuid.New()
	require.Equal(t, "goshop-refund-"+id.String(), RefundPayoutLocalReference(id))
	require.NotEqual(t, RefundPayoutLocalReference(id), RefundPayoutLocalReference(uuid.New()))
}
