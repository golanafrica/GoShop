package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"Goshop/domain/entity"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// This harness is compiled only into integration tests. Every write targets a
// dedicated test schema, never public financial tables. A projection is not
// settlement authority, and the harness has no PSP, handler or scheduler.
var errAtomicRefundInjected = errors.New("injected atomic refund failure")

type atomicRefundState struct {
	Balance, Held, OtherReserved, Reserved, Debt, Ledger int64
	Frozen bool
	Released, Consumed, Remaining, Commission int64
	Refunded, Treasury int64
	PaymentStatus, RefundStatus string
	OrderHeld bool
	Operations, LedgerEntries int64
}

func seedAtomicRefund(t *testing.T, p *entity.RefundEscrowConsumptionRehearsal) atomicRefundState {
	t.Helper()
	// Fail if the schema already exists. Never drop somebody else's schema.
	_, err := sharedDB.Exec("CREATE SCHEMA refund_atomic_test")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := sharedDB.Exec("DROP SCHEMA refund_atomic_test CASCADE")
		require.NoError(t, err)
	})
	_, err = sharedDB.Exec(`
		CREATE TABLE refund_atomic_test.wallet (
			shop_id uuid PRIMARY KEY, balance bigint NOT NULL CHECK (balance >= 0),
			held bigint NOT NULL CHECK (held >= 0), other_reserved bigint NOT NULL CHECK (other_reserved >= 0),
			reserved bigint NOT NULL CHECK (reserved >= 0), debt bigint NOT NULL CHECK (debt >= 0),
			frozen boolean NOT NULL DEFAULT false
		);
		CREATE TABLE refund_atomic_test.escrow (
			id uuid PRIMARY KEY, shop_id uuid NOT NULL, entitlement bigint NOT NULL,
			released bigint NOT NULL CHECK (released >= 0), consumed bigint NOT NULL CHECK (consumed >= 0),
			remaining bigint NOT NULL CHECK (remaining >= 0), commission bigint NOT NULL,
			CHECK (entitlement = released + consumed + remaining)
		);
		CREATE TABLE refund_atomic_test.payment (
			id uuid PRIMARY KEY, shop_id uuid NOT NULL, gross bigint NOT NULL,
			refunded bigint NOT NULL CHECK (refunded >= 0 AND refunded <= gross), status text NOT NULL
		);
		CREATE TABLE refund_atomic_test.refund (
			id uuid PRIMARY KEY, shop_id uuid NOT NULL, payment_id uuid NOT NULL, escrow_id uuid NOT NULL,
			status text NOT NULL CHECK (status IN ('requested','settled_test','review_required_test'))
		);
		CREATE TABLE refund_atomic_test.order_guard (
			refund_id uuid PRIMARY KEY, held boolean NOT NULL
		);
		CREATE TABLE refund_atomic_test.treasury (
			shop_id uuid PRIMARY KEY, cash bigint NOT NULL CHECK (cash >= 0)
		);
		CREATE TABLE refund_atomic_test.operations (
			batch_id uuid PRIMARY KEY, refund_id uuid NOT NULL REFERENCES refund_atomic_test.refund(id),
			kind text NOT NULL CHECK (kind IN ('debit','recredit')),
			reverses_batch_id uuid REFERENCES refund_atomic_test.operations(batch_id),
			plan text NOT NULL,
			wallet_delta bigint NOT NULL, escrow_delta bigint NOT NULL, cash_delta bigint NOT NULL,
			commission_delta bigint NOT NULL CHECK (commission_delta = 0),
			CHECK (wallet_delta + escrow_delta = cash_delta),
			CHECK ((kind = 'debit' AND reverses_batch_id IS NULL) OR
			       (kind = 'recredit' AND reverses_batch_id IS NOT NULL)),
			UNIQUE(refund_id,kind), UNIQUE(reverses_batch_id)
		);
		CREATE TABLE refund_atomic_test.wallet_ledger (
			id uuid PRIMARY KEY, shop_id uuid NOT NULL,
			batch_id uuid UNIQUE REFERENCES refund_atomic_test.operations(batch_id),
			delta bigint NOT NULL
		);
	`)
	require.NoError(t, err)

	// Construct a deliberately balanced synthetic account from the canonical
	// amounts. The source fixture is quarantined/frozen with mismatched ledger
	// and cannot itself be settled. Unrelated holds/reservations stay untouched.
	initial := atomicRefundState{
		Held: 311, OtherReserved: 907, Reserved: -p.WalletReservedDeltaCents,
		Released: p.ReleasedPrincipalBeforeCents, Consumed: p.RefundConsumedBeforeCents,
		Remaining: p.MerchantPrincipalRemainingBeforeCents, Commission: p.RetainedCommissionCents,
		Treasury: -p.ProviderCashDeltaCents + 1234, PaymentStatus: "success",
		RefundStatus: "requested", OrderHeld: true, LedgerEntries: 1,
	}
	initial.Balance = initial.Held + initial.OtherReserved + initial.Reserved + 500
	initial.Ledger = initial.Balance
	tx, err := sharedDB.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`INSERT INTO refund_atomic_test.wallet
		(shop_id,balance,held,other_reserved,reserved,debt) VALUES ($1,$2,$3,$4,$5,0)`,
		p.ShopID, initial.Balance, initial.Held, initial.OtherReserved, initial.Reserved)
	require.NoError(t, err)
	_, err = tx.Exec(`INSERT INTO refund_atomic_test.wallet_ledger (id,shop_id,delta) VALUES ($1,$2,$3)`,
		uuid.New(), p.ShopID, initial.Balance)
	require.NoError(t, err)
	_, err = tx.Exec(`INSERT INTO refund_atomic_test.escrow VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		p.EscrowID, p.ShopID, p.OriginalMerchantEntitlementCents,
		initial.Released, initial.Consumed, initial.Remaining, initial.Commission)
	require.NoError(t, err)
	_, err = tx.Exec(`INSERT INTO refund_atomic_test.payment VALUES ($1,$2,$3,0,'success')`,
		p.PaymentID, p.ShopID, p.PrincipalCents)
	require.NoError(t, err)
	_, err = tx.Exec(`INSERT INTO refund_atomic_test.refund VALUES ($1,$2,$3,$4,'requested')`,
		p.RefundID, p.ShopID, p.PaymentID, p.EscrowID)
	require.NoError(t, err)
	_, err = tx.Exec(`INSERT INTO refund_atomic_test.order_guard VALUES ($1,true)`, p.RefundID)
	require.NoError(t, err)
	_, err = tx.Exec(`INSERT INTO refund_atomic_test.treasury VALUES ($1,$2)`, p.ShopID, initial.Treasury)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	return initial
}

func readAtomicRefund(t *testing.T, p *entity.RefundEscrowConsumptionRehearsal) atomicRefundState {
	t.Helper()
	var s atomicRefundState
	require.NoError(t, sharedDB.QueryRow(`
		SELECT w.balance,w.held,w.other_reserved,w.reserved,w.debt,
			(SELECT COALESCE(SUM(delta),0)::bigint FROM refund_atomic_test.wallet_ledger WHERE shop_id=w.shop_id),
			w.frozen,e.released,e.consumed,e.remaining,e.commission,p.refunded,c.cash,p.status,r.status,o.held,
			(SELECT COUNT(*) FROM refund_atomic_test.operations WHERE refund_id=r.id),
			(SELECT COUNT(*) FROM refund_atomic_test.wallet_ledger WHERE shop_id=w.shop_id)
		FROM refund_atomic_test.refund r
		JOIN refund_atomic_test.wallet w ON w.shop_id=r.shop_id
		JOIN refund_atomic_test.escrow e ON e.id=r.escrow_id
		JOIN refund_atomic_test.payment p ON p.id=r.payment_id
		JOIN refund_atomic_test.order_guard o ON o.refund_id=r.id
		JOIN refund_atomic_test.treasury c ON c.shop_id=r.shop_id
		WHERE r.id=$1`, p.RefundID).Scan(&s.Balance,&s.Held,&s.OtherReserved,&s.Reserved,&s.Debt,&s.Ledger,
		&s.Frozen,&s.Released,&s.Consumed,&s.Remaining,&s.Commission,&s.Refunded,&s.Treasury,
		&s.PaymentStatus,&s.RefundStatus,&s.OrderHeld,&s.Operations,&s.LedgerEntries))
	return s
}

func atomicRefundExecOne(ctx context.Context, tx *sql.Tx, q string, args ...interface{}) error {
	res, err := tx.ExecContext(ctx,q,args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("isolated refund mutation affected %d rows", n)
	}
	return nil
}

// Check the exact inverse including principal/fee allocation, historical
// released amount, consumption, identity and original batch. A correction
// restores a held review state, not a second dispatch permission.
func atomicRefundInverse(d, c *entity.RefundEscrowConsumptionRehearsal) bool {
	return d.Kind == "debit" && c.Kind == "recredit" && c.ReversesBatchID.Valid &&
		c.ReversesBatchID.UUID == d.BatchID &&
		c.RefundID == d.RefundID && c.PaymentID == d.PaymentID && c.ShopID == d.ShopID && c.EscrowID == d.EscrowID &&
		c.Currency == d.Currency && c.PrincipalCents == d.PrincipalCents &&
		c.OriginalFeesCents == d.OriginalFeesCents && c.OriginalEscrowTotalCents == d.OriginalEscrowTotalCents &&
		c.OriginalMerchantEntitlementCents == d.OriginalMerchantEntitlementCents &&
		c.OriginalEscrowStatus == d.OriginalEscrowStatus &&
		c.ReleasedPrincipalBeforeCents == d.ReleasedPrincipalAfterCents &&
		c.ReleasedPrincipalAfterCents == d.ReleasedPrincipalBeforeCents &&
		c.RefundConsumedBeforeCents == d.RefundConsumedAfterCents &&
		c.RefundConsumedAfterCents == d.RefundConsumedBeforeCents &&
		c.MerchantPrincipalRemainingBeforeCents == d.MerchantPrincipalRemainingAfterCents &&
		c.MerchantPrincipalRemainingAfterCents == d.MerchantPrincipalRemainingBeforeCents &&
		c.RefundConsumedDeltaCents == -d.RefundConsumedDeltaCents &&
		c.EscrowLiabilityDeltaCents == -d.EscrowLiabilityDeltaCents &&
		c.WalletPrincipalDeltaCents == -d.WalletPrincipalDeltaCents &&
		c.WalletOutgoingFeeDeltaCents == -d.WalletOutgoingFeeDeltaCents &&
		c.WalletBalanceDeltaCents == -d.WalletBalanceDeltaCents && c.WalletReservedDeltaCents == -d.WalletReservedDeltaCents &&
		c.CustomerRefundedPrincipalDeltaCents == -d.CustomerRefundedPrincipalDeltaCents &&
		c.ProviderCashDeltaCents == -d.ProviderCashDeltaCents &&
		c.RetainedCommissionCents == d.RetainedCommissionCents && c.CommissionDeltaCents == 0 && d.CommissionDeltaCents == 0
}

// applyAtomicRefund executes canonical sandbox deltas over synthetic state.
// injectedStage 1 fails after wallet/ledger, 2 after all writes before commit.
func applyAtomicRefund(ctx context.Context, db *sql.DB, p *entity.RefundEscrowConsumptionRehearsal, injectedStage int) error {
	if !p.SandboxOnly || p.SettlementAllowed || p.RetryAllowed || p.ReleaseAllowed || p.Currency != "XOF" ||
		p.CommissionDeltaCents != 0 || p.PrincipalCents <= 0 ||
		p.ReleasedPrincipalBeforeCents != p.ReleasedPrincipalAfterCents ||
		p.RefundConsumedAfterCents-p.RefundConsumedBeforeCents != p.RefundConsumedDeltaCents ||
		p.EscrowLiabilityDeltaCents != -p.RefundConsumedDeltaCents ||
		p.WalletPrincipalDeltaCents+p.WalletOutgoingFeeDeltaCents != p.WalletBalanceDeltaCents ||
		p.WalletBalanceDeltaCents+p.EscrowLiabilityDeltaCents != p.ProviderCashDeltaCents {
		return errors.New("invalid isolated refund projection")
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx,nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var state string
	// Lock the canonical refund first, with shop/payment/escrow scope.
	err = tx.QueryRowContext(ctx,`
		SELECT status FROM refund_atomic_test.refund
		WHERE id=$1 AND shop_id=$2 AND payment_id=$3 AND escrow_id=$4 FOR UPDATE
	`,p.RefundID,p.ShopID,p.PaymentID,p.EscrowID).Scan(&state)
	if err != nil {
		return err
	}
	var existing string
	err = tx.QueryRowContext(ctx,`SELECT plan FROM refund_atomic_test.operations WHERE batch_id=$1 AND refund_id=$2`,
		p.BatchID,p.RefundID).Scan(&existing)
	if err == nil {
		if existing != string(encoded) {
			return errors.New("conflicting isolated refund replay")
		}
		return tx.Commit()
	}
	if !errors.Is(err,sql.ErrNoRows) {
		return err
	}
	var nextState, paymentBefore, paymentAfter string
	var refundedBefore, reserveBefore int64
	var orderBefore bool
	var reverses interface{}
	switch p.Kind {
	case "debit":
		if state != "requested" || p.ReversesBatchID.Valid ||
			p.CustomerRefundedPrincipalDeltaCents != p.PrincipalCents || p.WalletBalanceDeltaCents >= 0 ||
			p.WalletReservedDeltaCents >= 0 || -p.WalletReservedDeltaCents < -p.WalletBalanceDeltaCents ||
			p.RefundConsumedDeltaCents < 0 || p.WalletOutgoingFeeDeltaCents > 0 {
			return errors.New("isolated refund debit not eligible")
		}
		nextState, paymentBefore, paymentAfter = "settled_test","success","refunded"
		reserveBefore, orderBefore = -p.WalletReservedDeltaCents,true
	case "recredit":
		if state != "settled_test" || !p.ReversesBatchID.Valid {
			return errors.New("isolated refund correction requires original debit")
		}
		var original string
		err = tx.QueryRowContext(ctx,`SELECT plan FROM refund_atomic_test.operations WHERE batch_id=$1 AND refund_id=$2 AND kind='debit'`,
			p.ReversesBatchID.UUID,p.RefundID).Scan(&original)
		if err != nil {
			return err
		}
		var d entity.RefundEscrowConsumptionRehearsal
		if err := json.Unmarshal([]byte(original),&d); err != nil || !atomicRefundInverse(&d,p) {
			return errors.New("isolated refund correction not exact inverse")
		}
		reverses = p.ReversesBatchID.UUID
		nextState, paymentBefore, paymentAfter = "review_required_test","refunded","success"
		refundedBefore = p.PrincipalCents
	default:
		return errors.New("unknown isolated refund operation")
	}
	// The journal and all balances commit together. Unrelated holds and
	// reservations are preserved; a ledger mismatch, freeze, debt or
	// insufficient wallet funds fail the guarded write.
	if err := atomicRefundExecOne(ctx,tx,`
		INSERT INTO refund_atomic_test.operations VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
	`,p.BatchID,p.RefundID,p.Kind,reverses,string(encoded),p.WalletBalanceDeltaCents,
		p.EscrowLiabilityDeltaCents,p.ProviderCashDeltaCents,p.CommissionDeltaCents); err != nil {
		return err
	}
	if err := atomicRefundExecOne(ctx,tx,`
		UPDATE refund_atomic_test.wallet w SET balance=balance+$2,reserved=reserved+$3
		WHERE shop_id=$1 AND reserved=$4 AND NOT frozen AND debt=0
			AND balance=(SELECT COALESCE(SUM(delta),0) FROM refund_atomic_test.wallet_ledger WHERE shop_id=w.shop_id)
			AND balance+ $2 >= held+other_reserved+reserved+$3
	`,p.ShopID,p.WalletBalanceDeltaCents,p.WalletReservedDeltaCents,reserveBefore); err != nil {
		return err
	}
	if err := atomicRefundExecOne(ctx,tx,`
		INSERT INTO refund_atomic_test.wallet_ledger (id,shop_id,batch_id,delta) VALUES ($1,$2,$3,$4)
	`,uuid.New(),p.ShopID,p.BatchID,p.WalletBalanceDeltaCents); err != nil {
		return err
	}
	if injectedStage == 1 {
		return errAtomicRefundInjected
	}
	if err := atomicRefundExecOne(ctx,tx,`
		UPDATE refund_atomic_test.escrow SET consumed=$6,remaining=$7
		WHERE id=$1 AND shop_id=$2 AND released=$3 AND consumed=$4 AND remaining=$5 AND commission=$8 AND entitlement=$9
	`,p.EscrowID,p.ShopID,p.ReleasedPrincipalBeforeCents,p.RefundConsumedBeforeCents,
		p.MerchantPrincipalRemainingBeforeCents,p.RefundConsumedAfterCents,p.MerchantPrincipalRemainingAfterCents,
		p.RetainedCommissionCents,p.OriginalMerchantEntitlementCents); err != nil {
		return err
	}
	if err := atomicRefundExecOne(ctx,tx,`
		UPDATE refund_atomic_test.payment SET refunded=refunded+$4,status=$5
		WHERE id=$1 AND shop_id=$2 AND refunded=$3 AND gross=$6 AND status=$7
	`,p.PaymentID,p.ShopID,refundedBefore,p.CustomerRefundedPrincipalDeltaCents,paymentAfter,p.PrincipalCents,paymentBefore); err != nil {
		return err
	}
	if err := atomicRefundExecOne(ctx,tx,`
		UPDATE refund_atomic_test.treasury SET cash=cash+$2 WHERE shop_id=$1 AND cash+$2>=0
	`,p.ShopID,p.ProviderCashDeltaCents); err != nil {
		return err
	}
	if err := atomicRefundExecOne(ctx,tx,`
		UPDATE refund_atomic_test.order_guard SET held=$3 WHERE refund_id=$1 AND held=$2
	`,p.RefundID,orderBefore,!orderBefore); err != nil {
		return err
	}
	if err := atomicRefundExecOne(ctx,tx,`
		UPDATE refund_atomic_test.refund SET status=$2 WHERE id=$1 AND status=$3
	`,p.RefundID,nextState,state); err != nil {
		return err
	}
	if injectedStage == 2 {
		return errAtomicRefundInjected
	}
	return tx.Commit()
}

func assertAtomicRefundSettlement(t *testing.T, debit, credit *entity.RefundEscrowConsumptionRehearsal) {
	t.Helper()
	initial := seedAtomicRefund(t,debit)
	require.Equal(t,initial,readAtomicRefund(t,debit))
	ctx, cancel := context.WithTimeout(context.Background(),30*time.Second)
	defer cancel()
	apply := func(p *entity.RefundEscrowConsumptionRehearsal, stage int) error {
		return applyAtomicRefund(ctx,sharedDB,p,stage)
	}
	// No correction before its original debit. Scope and permissions fail closed.
	require.Error(t,apply(credit,0))
	foreign := *debit
	foreign.ShopID = uuid.New()
	require.Error(t,apply(&foreign,0))
	foreign = *debit
	foreign.SettlementAllowed = true
	require.Error(t,apply(&foreign,0))
	require.Equal(t,initial,readAtomicRefund(t,debit))

	// Each deliberately bad state must roll back even the journal insert.
	for _, q := range []string{
		"UPDATE refund_atomic_test.wallet SET frozen=true",
		"UPDATE refund_atomic_test.wallet SET debt=1",
		"UPDATE refund_atomic_test.wallet SET balance=balance+1",
		"UPDATE refund_atomic_test.wallet SET balance=held+other_reserved",
	} {
		_, err := sharedDB.Exec(q)
		require.NoError(t,err)
		// Match the ledger in the last (genuinely insufficient) case.
		if q == "UPDATE refund_atomic_test.wallet SET balance=held+other_reserved" {
			_, err = sharedDB.Exec("UPDATE refund_atomic_test.wallet_ledger SET delta=$1",initial.Held+initial.OtherReserved)
			require.NoError(t,err)
		}
		blocked := readAtomicRefund(t,debit)
		require.Error(t,apply(debit,0))
		require.Equal(t,blocked,readAtomicRefund(t,debit))
		_, err = sharedDB.Exec("UPDATE refund_atomic_test.wallet SET frozen=false,debt=0,balance=$1",initial.Balance)
		require.NoError(t,err)
		_, err = sharedDB.Exec("UPDATE refund_atomic_test.wallet_ledger SET delta=$1",initial.Balance)
		require.NoError(t,err)
	}
	// A late treasury failure occurs after wallet, ledger, escrow and
	// payment writes. All must disappear, not just the final cash update.
	_, err := sharedDB.Exec("UPDATE refund_atomic_test.treasury SET cash=0")
	require.NoError(t,err)
	blockedCash := readAtomicRefund(t,debit)
	require.Error(t,apply(debit,0))
	require.Equal(t,blockedCash,readAtomicRefund(t,debit))
	_, err = sharedDB.Exec("UPDATE refund_atomic_test.treasury SET cash=$1",initial.Treasury)
	require.NoError(t,err)
	require.Equal(t,initial,readAtomicRefund(t,debit))

	// Rollback after a partial write and immediately before commit.
	for _, stage := range []int{1,2} {
		require.ErrorIs(t,apply(debit,stage),errAtomicRefundInjected)
		require.Equal(t,initial,readAtomicRefund(t,debit))
	}
	// Concurrent replay must create one debit and one ledger entry.
	results := make(chan error,2)
	start := make(chan struct{})
	for i:=0;i<2;i++ {
		go func(){ <-start; results <- apply(debit,0) }()
	}
	close(start)
	first, second := <-results, <-results
	require.NoError(t,first)
	require.NoError(t,second)

	settled := initial
	settled.Balance += debit.WalletBalanceDeltaCents
	settled.Ledger += debit.WalletBalanceDeltaCents
	settled.Reserved += debit.WalletReservedDeltaCents
	settled.Consumed = debit.RefundConsumedAfterCents
	settled.Remaining = debit.MerchantPrincipalRemainingAfterCents
	settled.Refunded = debit.PrincipalCents
	settled.Treasury += debit.ProviderCashDeltaCents
	settled.PaymentStatus, settled.RefundStatus, settled.OrderHeld = "refunded","settled_test",false
	settled.Operations, settled.LedgerEntries = 1,2
	require.Equal(t,settled,readAtomicRefund(t,debit))
	require.NoError(t,apply(debit,0))
	conflict := *debit
	conflict.BatchID = uuid.New()
	require.Error(t,apply(&conflict,0))
	conflict = *debit
	conflict.OriginalFeesCents++
	require.Error(t,apply(&conflict,0))
	badCredit := *credit
	badCredit.ReversesBatchID.UUID = uuid.New()
	require.Error(t,apply(&badCredit,0))
	badCredit = *credit
	badCredit.OriginalFeesCents++
	require.Error(t,apply(&badCredit,0))
	require.Equal(t,settled,readAtomicRefund(t,debit))

	// Exact correction, never a compensating retry. Crash and replay are safe.
	require.ErrorIs(t,apply(credit,2),errAtomicRefundInjected)
	require.Equal(t,settled,readAtomicRefund(t,debit))
	require.NoError(t,apply(credit,0))
	require.NoError(t,apply(credit,0))
	restored := initial
	restored.RefundStatus = "review_required_test"
	restored.Operations, restored.LedgerEntries = 2,3
	require.Equal(t,restored,readAtomicRefund(t,debit))
	require.NoError(t,apply(debit,0)) // historical replay is a no-op, not a new payout
	newDebit := *debit
	newDebit.BatchID = uuid.New()
	require.Error(t,apply(&newDebit,0))
	require.Equal(t,restored,readAtomicRefund(t,debit))
}
