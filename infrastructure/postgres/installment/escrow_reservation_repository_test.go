package installment

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"Goshop/domain/repository"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
)

type stubTx struct {
	repository.Tx
	execCalls int
	execQuery string
	execArgs  []any
	execFn    func(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (t *stubTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	t.execCalls++
	t.execQuery = query
	t.execArgs = args
	if t.execFn != nil {
		return t.execFn(ctx, query, args...)
	}
	return sqlmock.NewResult(0, 1), nil
}

func TestClaimRelease_Success(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewInstallmentEscrowReservationRepository(db)
	orderID := uuid.New()
	shopID := uuid.New()
	const amountCents int64 = 10000

	mock.ExpectExec(`UPDATE installment_escrow_reservations\s+SET status = 'released',\s+released_cents = \$3,\s+released_at = NOW\(\),\s+updated_at = NOW\(\)\s+WHERE order_id = \$1\s+AND shop_id = \$2\s+AND status = 'held'\s+AND held_cents = \$3`).
		WithArgs(orderID, shopID, amountCents).
		WillReturnResult(sqlmock.NewResult(0, 1))

	if err := repo.ClaimRelease(context.Background(), orderID, shopID, amountCents); err != nil {
		t.Fatalf("ClaimRelease unexpected error: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sqlmock expectations: %v", err)
	}
}

func TestClaimRelease_NotFound_NoInsert(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewInstallmentEscrowReservationRepository(db)
	orderID := uuid.New()
	shopID := uuid.New()
	const amountCents int64 = 10000

	mock.ExpectExec(`UPDATE installment_escrow_reservations`).
		WithArgs(orderID, shopID, amountCents).
		WillReturnResult(sqlmock.NewResult(0, 0))

	mock.ExpectQuery(`SELECT shop_id, status, held_cents\s+FROM installment_escrow_reservations\s+WHERE order_id = \$1`).
		WithArgs(orderID).
		WillReturnError(sql.ErrNoRows)

	err = repo.ClaimRelease(context.Background(), orderID, shopID, amountCents)
	if !errors.Is(err, repository.ErrInstallmentEscrowNotFound) {
		t.Fatalf("expected ErrInstallmentEscrowNotFound, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sqlmock expectations (must not run INSERT): %v", err)
	}
}

func TestClaimRelease_InsufficientHeld_AmountMismatch(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewInstallmentEscrowReservationRepository(db)
	orderID := uuid.New()
	shopID := uuid.New()
	const heldCents int64 = 12000
	const requestedCents int64 = 10000

	mock.ExpectExec(`UPDATE installment_escrow_reservations`).
		WithArgs(orderID, shopID, requestedCents).
		WillReturnResult(sqlmock.NewResult(0, 0))

	rows := sqlmock.NewRows([]string{"shop_id", "status", "held_cents"}).
		AddRow(shopID, "held", heldCents)
	mock.ExpectQuery(`SELECT shop_id, status, held_cents\s+FROM installment_escrow_reservations\s+WHERE order_id = \$1`).
		WithArgs(orderID).
		WillReturnRows(rows)

	err = repo.ClaimRelease(context.Background(), orderID, shopID, requestedCents)
	if !errors.Is(err, repository.ErrInstallmentEscrowInsufficientHeld) {
		t.Fatalf("expected ErrInstallmentEscrowInsufficientHeld, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sqlmock expectations: %v", err)
	}
}

func TestClaimRelease_AlreadyReleased(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewInstallmentEscrowReservationRepository(db)
	orderID := uuid.New()
	shopID := uuid.New()
	const amountCents int64 = 10000

	mock.ExpectExec(`UPDATE installment_escrow_reservations`).
		WithArgs(orderID, shopID, amountCents).
		WillReturnResult(sqlmock.NewResult(0, 0))

	rows := sqlmock.NewRows([]string{"shop_id", "status", "held_cents"}).
		AddRow(shopID, "released", amountCents)
	mock.ExpectQuery(`SELECT shop_id, status, held_cents\s+FROM installment_escrow_reservations\s+WHERE order_id = \$1`).
		WithArgs(orderID).
		WillReturnRows(rows)

	err = repo.ClaimRelease(context.Background(), orderID, shopID, amountCents)
	if !errors.Is(err, repository.ErrInstallmentEscrowAlreadyReleased) {
		t.Fatalf("expected ErrInstallmentEscrowAlreadyReleased, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sqlmock expectations: %v", err)
	}
}

func TestRecordHoldAndClaimRelease_RejectNonPositiveAmount(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewInstallmentEscrowReservationRepository(db)
	orderID := uuid.New()
	shopID := uuid.New()

	for _, amount := range []int64{0, -1, -500} {
		if err := repo.RecordHold(context.Background(), orderID, shopID, amount); err == nil {
			t.Fatalf("RecordHold(%d): expected error, got nil", amount)
		}
		if err := repo.ClaimRelease(context.Background(), orderID, shopID, amount); err == nil {
			t.Fatalf("ClaimRelease(%d): expected error, got nil", amount)
		}
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expected no DB calls for non-positive amounts: %v", err)
	}
}

func TestWithTX_RoutesRecordHoldThroughTx(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	tx := &stubTx{}
	baseRepo := NewInstallmentEscrowReservationRepository(db)
	txRepo := baseRepo.WithTX(tx)

	orderID := uuid.New()
	shopID := uuid.New()
	const amountCents int64 = 10000

	if err := txRepo.RecordHold(context.Background(), orderID, shopID, amountCents); err != nil {
		t.Fatalf("RecordHold via WithTX unexpected error: %v", err)
	}
	if tx.execCalls != 1 {
		t.Fatalf("expected 1 tx.ExecContext call, got %d", tx.execCalls)
	}
	if len(tx.execArgs) != 3 || tx.execArgs[0] != orderID || tx.execArgs[1] != shopID || tx.execArgs[2] != amountCents {
		t.Fatalf("unexpected tx.ExecContext args: %#v", tx.execArgs)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expected no direct DB calls when bound via WithTX: %v", err)
	}
}
