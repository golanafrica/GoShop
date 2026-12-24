package wallet

import (
	"context"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestGetLedgerSum_UsesBalanceDeltas(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	const shopID = "11111111-1111-1111-1111-111111111111"
	shopUUID := uuid.MustParse(shopID)
	const query = `
		SELECT
			COALESCE(SUM(CASE WHEN amount_cents > 0 THEN amount_cents ELSE 0 END), 0) as total_credits,
			COALESCE(SUM(CASE WHEN amount_cents < 0 THEN amount_cents ELSE 0 END), 0) as total_debits
		FROM wallet_transactions
		WHERE shop_id = $1 AND status = 'completed'
	`
	mock.ExpectQuery(regexp.QuoteMeta(query)).
		WithArgs(shopUUID).
		WillReturnRows(sqlmock.NewRows([]string{"total_credits", "total_debits"}).AddRow(7000, -1000))

	repo := NewMerchantWalletRepositoryInfrastructure(db)
	sum, err := repo.GetLedgerSum(context.Background(), shopUUID)
	require.NoError(t, err)
	require.EqualValues(t, 7000, sum.TotalCredits)
	require.EqualValues(t, -1000, sum.TotalDebits)
	require.EqualValues(t, 6000, sum.NetBalance)
	require.NoError(t, mock.ExpectationsWereMet())
}
