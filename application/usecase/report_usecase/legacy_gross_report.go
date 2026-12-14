package reportusecase

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

type LegacyGrossAmountRecord struct {
	ID                string
	ShopID            string
	TransactionType   string
	AmountCents       int64
	BalanceAfterCents int64
	ReferenceType     sql.NullString
	ReferenceID       sql.NullString
	Description       sql.NullString
	CreatedAt         time.Time
	Status            string
	Hint              string
}

type LegacyGrossReportUsecase struct {
	db *sql.DB
}

func NewLegacyGrossReportUsecase(db *sql.DB) *LegacyGrossReportUsecase {
	return &LegacyGrossReportUsecase{db: db}
}

func (uc *LegacyGrossReportUsecase) GetLegacyTransactions(ctx context.Context) ([]LegacyGrossAmountRecord, error) {
	query := `
		SELECT
			wt.id::text, wt.shop_id, wt.transaction_type, wt.amount_cents,
			wt.balance_after_cents, wt.reference_type, wt.reference_id,
			wt.description, wt.created_at, wt.status,
			CASE WHEN wt.description ILIKE '%debt_sweep%' THEN 'possible_debt_sweep' ELSE 'unknown' END AS hint
		FROM wallet_transactions wt
		WHERE wt.gross_amount_cents IS NULL
		  AND wt.status = 'completed'
		ORDER BY wt.created_at DESC
		LIMIT 1000
	`
	rows, err := uc.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query legacy gross amounts: %w", err)
	}
	defer rows.Close()

	var records []LegacyGrossAmountRecord
	for rows.Next() {
		var r LegacyGrossAmountRecord
		if err := rows.Scan(
			&r.ID, &r.ShopID, &r.TransactionType, &r.AmountCents,
			&r.BalanceAfterCents, &r.ReferenceType, &r.ReferenceID,
			&r.Description, &r.CreatedAt, &r.Status, &r.Hint,
		); err != nil {
			return nil, fmt.Errorf("scan legacy gross amount: %w", err)
		}
		records = append(records, r)
	}
	return records, rows.Err()
}
