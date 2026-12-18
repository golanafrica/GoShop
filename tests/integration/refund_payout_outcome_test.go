package integration

import (
	"context"
	"testing"
	"time"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	paymentpostgres "Goshop/infrastructure/postgres/payment"
	txmanager "Goshop/infrastructure/postgres/tx_manager"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type refundOutcomeReaderFunc func(context.Context, entity.RefundPayoutOutcomeExpectation) (*entity.RefundPayoutOutcomeObservation,error)

func (f refundOutcomeReaderFunc) ReadRefundPayoutOutcome(ctx context.Context, x entity.RefundPayoutOutcomeExpectation) (*entity.RefundPayoutOutcomeObservation,error) {
	return f(ctx,x)
}

func hasUncertainRefundFixture(t *testing.T, paymentID uuid.UUID) bool {
	t.Helper()
	var exists bool
	require.NoError(t,sharedDB.QueryRow(`SELECT EXISTS (SELECT 1 FROM refund_payout_dispatch_claims
	WHERE payment_id = $1 AND status = 'submission_uncertain')`,paymentID).Scan(&exists))
	return exists
}

func TestRefundPayoutOutcome_CommittedFenceAndLateCorrection(t *testing.T) {
	// The test database already contains independently named test shops.
	// This explicit opt-in retains the terminal quarantine fixture rather
	// than disable immutable financial constraints to delete it.
	f := setupProtectedRefund(t,true)
	payinRef := "intent-" + uuid.NewString()
	_, err := sharedDB.Exec(`
		UPDATE payments SET provider = 'yenga_pay', currency = 'XOF', provider_ref = $2,
		  customer_phone = '+22671234567',
		  metadata = '{"customer_number":"71234567","payment_source":"OrangeMoneyAPI"}'::jsonb
		WHERE id = $1
	`,f.paymentID,payinRef)
	require.NoError(t,err)
	id,owner := requestPrincipalFixture(t,f,0,true)
	t.Cleanup(func() {
		if hasUncertainRefundFixture(t,f.paymentID) {
			return
		}
		require.NoError(t,f.uc.CancelRefundRequest(f.ctx,f.paymentID,id))
		for _,query := range []string{
			"DELETE FROM refund_payout_dispatch_claims WHERE refund_id = $1",
			"DELETE FROM refund_payin_observations WHERE refund_id = $1",
			"DELETE FROM refund_payin_evidence WHERE refund_id = $1",
			"DELETE FROM refund_payout_identities WHERE refund_id = $1",
		} {
			_,err := sharedDB.Exec(query,id)
			require.NoError(t,err)
		}
	})
	_,err = sharedDB.Exec("INSERT INTO merchant_wallets (shop_id,balance_cents) VALUES ($1,2200)",f.shopID)
	require.NoError(t,err)
	_,err = f.uc.ReserveRefundPrincipalByOwner(f.ctx,f.paymentID,id,owner)
	require.NoError(t,err)
	scope := entity.RefundPayoutScope{Environment:"sandbox",OrganizationID:"test-org",ProjectID:"test-payout",PaymentMethod:"ORANGE_MONEY"}
	_,err = f.uc.PrepareRefundPayoutIdentityByOwner(f.ctx,f.paymentID,id,owner,scope)
	require.NoError(t,err)
	_,err = f.uc.VerifyRefundPayinByOwner(f.ctx,f.paymentID,id,owner,refundPayinReaderFunc(func(_ context.Context,x entity.RefundPayinExpectation)(*entity.RefundPayinEvidence,error){
		return &entity.RefundPayinEvidence{
			RefundID:id,PaymentID:f.paymentID,TransactionID:"YP-"+f.paymentID.String(),PaymentIntentID:payinRef,
			Environment:scope.Environment,OrganizationID:scope.OrganizationID,PayinProjectID:"test-payin",
			NetCents:49000,FeesCents:1000,GrossCents:50000,ObservedAt:time.Now().UTC(),
		},nil
	}))
	require.NoError(t,err)
	claim,err := f.uc.PrepareRefundPayoutDispatchClaimByOwner(f.ctx,f.paymentID,id,owner,refundGuaranteeReaderFunc(func(_ context.Context,x entity.RefundPayoutPreflightSnapshot)(*entity.RefundPayoutProviderGuarantee,error){
		fee,limit := int64(200),int64(50200)
		now := time.Now().UTC()
		return &entity.RefundPayoutProviderGuarantee{
			Scope:x.Identity.Scope,LocalReference:x.Identity.LocalReference,Destination:x.Identity.DestNumber,
			Currency:x.Identity.Currency,PrincipalCents:x.Identity.AmountCents,GuaranteedFeeCeilingCents:&fee,
			ExclusivelyReservedDebitCents:&limit,FeeGuaranteeID:"fee-"+id.String(),LiquidityGuaranteeID:"liquidity-"+id.String(),
			ObservedAt:now,ValidUntil:now.Add(time.Minute),
		},nil
	}))
	require.NoError(t,err)
	noRead := refundOutcomeReaderFunc(func(context.Context,entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		t.Error("reader reached without a committed, matching uncertain claim")
		return nil,repository.ErrRefundPayoutOutcomeReview
	})
	_,err = f.uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,noRead)
	require.ErrorIs(t,err,repository.ErrRefundPayoutOutcomeReview)
	uncertain,err := f.uc.MarkRefundPayoutSubmissionUncertainByOwner(f.ctx,f.paymentID,id,claim.ID,owner)
	require.NoError(t,err)
	require.Equal(t,entity.RefundPayoutClaimUncertain,uncertain.Status)
	require.False(t,uncertain.DispatchAllowed)

	// Fresh repository/use case after committed uncertainty, with no
	// in-memory claim or guarantee. Freeze must not prevent evidence read.
	uc := paymentusecase.NewRefundPaymentUsecase(paymentpostgres.NewPaymentRepositoryPostgres(sharedDB),nil,txmanager.NewTxManagerPostgresInfra(sharedDB))
	_,err = sharedDB.Exec("UPDATE merchant_wallets SET is_frozen = TRUE WHERE shop_id = $1",f.shopID)
	require.NoError(t,err)
	view,err := uc.GetRefundRequest(f.ctx,f.paymentID,id,owner)
	require.NoError(t,err)
	require.NotNil(t,view.PayoutOutcomeReview)
	require.Equal(t,entity.RefundPayoutOutcomeAwaiting,view.PayoutOutcomeReview.Status)
	require.ErrorIs(t,uc.CancelRefundRequest(f.ctx,f.paymentID,id),repository.ErrRefundDispatchUncertain)
	foreign := tenant.WithTenant(context.Background(),&entity.Shop{ID:uuid.New()})
	_,err = uc.ReconcileRefundPayoutOutcome(foreign,f.paymentID,id,claim.ID,noRead)
	require.ErrorIs(t,err,repository.ErrRefundPayoutOutcomeReview)
	_,err = uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,uuid.New(),noRead)
	require.ErrorIs(t,err,repository.ErrRefundPayoutOutcomeReview)
	providerID := "YPPO-"+id.String()
	makeObservation := func(x entity.RefundPayoutOutcomeExpectation,status string)*entity.RefundPayoutOutcomeObservation{
		return &entity.RefundPayoutOutcomeObservation{
			Scope:x.Scope,LocalReference:x.LocalReference,ProviderPayoutID:providerID,
			Currency:x.Currency,Destination:x.Destination,PrincipalCents:x.PrincipalCents,
			Status:status,OutgoingFeeCents:200,ObservedAt:time.Now().UTC(),
		}
	}
	_,err = uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		o:=makeObservation(x,"SUCCESS")
		o.Destination="+22672345678"
		return o,nil
	}))
	require.ErrorIs(t,err,repository.ErrRefundPayoutOutcomeReview)
	_,err = uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		o:=makeObservation(x,"SUCCESS")
		o.ObservedAt=x.SubmissionStartedAt.Add(-time.Second)
		return o,nil
	}))
	require.ErrorIs(t,err,repository.ErrRefundPayoutOutcomeReview)
	var n int
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM refund_payout_outcome_bindings WHERE refund_id = $1",id).Scan(&n))
	require.Zero(t,n)

	success:=refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		return makeObservation(x,"SUCCESS"),nil
	})
	review,err:=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,success)
	require.NoError(t,err)
	require.Equal(t,entity.RefundPayoutOutcomeSuccess,review.Status)
	require.Equal(t,int64(1),review.FactCount)
	require.False(t,review.SettlementAllowed)
	require.False(t,review.RetryAllowed)
	review,err=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,success)
	require.NoError(t,err)
	require.Equal(t,int64(1),review.FactCount)
	_,err=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		require.Equal(t,providerID,x.ProviderPayoutID)
		o:=makeObservation(x,"FAILED")
		o.ProviderPayoutID="YPPO-other-"+id.String()
		return o,nil
	}))
	require.ErrorIs(t,err,repository.ErrRefundPayoutOutcomeIdentityConflict)

	// A correction can arrive without independently verified project credit.
	// Both terminal states survive, and a subsequent SUCCESS replay cannot
	// erase the conflict or unlock any funds.
	failed:=refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		return makeObservation(x,"FAILED"),nil
	})
	review,err=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,failed)
	require.NoError(t,err)
	require.Equal(t,entity.RefundPayoutOutcomeConflict,review.Status)
	require.Equal(t,int64(2),review.FactCount)
	require.False(t,review.FullRecreditObserved)
	review,err=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		o:=makeObservation(x,"FAILED")
		credit:=int64(50200)
		o.RecreditedCents=&credit
		return o,nil
	}))
	require.NoError(t,err)
	require.True(t,review.FullRecreditObserved)
	require.Equal(t,entity.RefundPayoutOutcomeConflict,review.Status)
	review,err=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,success)
	require.NoError(t,err)
	require.Equal(t,int64(3),review.FactCount)
	require.Equal(t,entity.RefundPayoutOutcomeConflict,review.Status)
	require.False(t,review.SettlementAllowed)
	require.False(t,review.RetryAllowed)
	// Fee overruns and partial recredit are evidence of an anomaly, not
	// successful reconciliation and not grounds for an automatic release.
	review,err=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		o:=makeObservation(x,"FAILED")
		o.OutgoingFeeCents=300
		credit:=int64(50000)
		o.RecreditedCents=&credit
		return o,nil
	}))
	require.NoError(t,err)
	require.True(t,review.FeeAnomaly)
	require.True(t,review.RecreditAnomaly)
	require.Equal(t,int64(4),review.FactCount)
	view,err=uc.GetRefundRequest(f.ctx,f.paymentID,id,owner)
	require.NoError(t,err)
	require.Equal(t,entity.RefundPayoutOutcomeConflict,view.PayoutOutcomeReview.Status)
	require.Equal(t,"payout_conflicting_terminal_outcomes_review_required",view.FundingBlocker)
	require.False(t,view.DispatchAllowed)
	require.False(t,view.PayoutOutcomeReview.SettlementAllowed)
	_,err=sharedDB.Exec("UPDATE refund_payout_outcome_bindings SET provider_payout_id = 'YPPO-other' WHERE refund_id = $1",id)
	require.ErrorContains(t,err,"immutable")
	_,err=sharedDB.Exec("DELETE FROM refund_payout_outcome_observations WHERE refund_id = $1",id)
	require.ErrorContains(t,err,"immutable")
	_,err=sharedDB.Exec("UPDATE refund_principal_reservations SET status = 'released', released_at = NOW() WHERE refund_id = $1",id)
	require.Error(t,err)
	require.ErrorIs(t,uc.CancelRefundRequest(f.ctx,f.paymentID,id),repository.ErrRefundDispatchUncertain)
	assertPrincipalWallet(t,f.shopID,2200,0,0,2200)
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM wallet_transactions WHERE shop_id = $1",f.shopID).Scan(&n))
	require.Zero(t,n)
	var refunded,commission int64
	require.NoError(t,sharedDB.QueryRow("SELECT refunded_amount_cents, commission_cents FROM payments WHERE id = $1",f.paymentID).Scan(&refunded,&commission))
	require.Zero(t,refunded)
	require.Equal(t,int64(1000),commission)
}
