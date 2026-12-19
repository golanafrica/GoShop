package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	paymentinfra "Goshop/infrastructure/payment"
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

type refundShadowTreasuryReaderFunc func(context.Context, entity.RefundShadowJournalExpectation) (*entity.RefundShadowTreasuryEvidence,error)

func (f refundShadowTreasuryReaderFunc) ReadRefundShadowTreasuryMovement(ctx context.Context, x entity.RefundShadowJournalExpectation) (*entity.RefundShadowTreasuryEvidence,error) {
	return f(ctx,x)
}

func TestRefundPayoutOutcome_CommittedFenceAndLateCorrection(t *testing.T) {
	t.Run("held escrow",func(t *testing.T){testRefundPayoutOutcomeAndShadowJournal(t,"funds_held")})
	t.Run("disputed escrow",func(t *testing.T){testRefundPayoutOutcomeAndShadowJournal(t,"disputed")})
	t.Run("released escrow",func(t *testing.T){testRefundPayoutOutcomeAndShadowJournal(t,"released")})
}

func testRefundPayoutOutcomeAndShadowJournal(t *testing.T,escrowStatus string) {
	released := escrowStatus == "released"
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
	walletBalance,escrowContribution,merchantPrincipal := int64(2200),int64(48000),int64(2000)
	if released {
		_,err = sharedDB.Exec("UPDATE escrow_accounts SET status = 'released', released_amount_cents = 48000 WHERE id = $1",f.escrowID)
		require.NoError(t,err)
		walletBalance,escrowContribution,merchantPrincipal = 50200,0,50000
	} else if escrowStatus == "disputed" {
		_,err = sharedDB.Exec("UPDATE escrow_accounts SET status = 'disputed' WHERE id = $1",f.escrowID)
		require.NoError(t,err)
	}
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
	_,err = sharedDB.Exec("INSERT INTO merchant_wallets (shop_id,balance_cents) VALUES ($1,$2)",f.shopID,walletBalance)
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
	// Only committed uncertain claims have treasury-review context.
	noStatementRead := refundTreasuryStatementReaderFunc(func(context.Context,entity.RefundTreasuryStatementQuery)(*entity.RefundTreasuryStatement,error){
		t.Error("external statement reader reached without complete movement context")
		return nil,repository.ErrRefundTreasuryReadinessReview
	})
	_,err=f.uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,claim.ID,noStatementRead)
	require.ErrorIs(t,err,repository.ErrRefundTreasuryReadinessReview)
	_,err=f.uc.InspectRefundExternalReview(f.ctx,f.paymentID,id,claim.ID)
	require.ErrorIs(t,err,repository.ErrRefundExternalReview)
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
	awaiting,err:=f.uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,claim.ID,noStatementRead)
	require.NoError(t,err)
	assertTreasuryReviewBlocked(t,awaiting)
	require.Equal(t,entity.RefundPayoutOutcomeAwaiting,awaiting.Local.OutcomeStatus)
	require.Zero(t,awaiting.Local.ShadowBatchCount)
	require.False(t,awaiting.Local.LocalTreasuryMatches)
	require.False(t,awaiting.Local.StatementContextReady)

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
	noTreasuryRead := refundShadowTreasuryReaderFunc(func(context.Context,entity.RefundShadowJournalExpectation)(*entity.RefundShadowTreasuryEvidence,error){
		t.Error("treasury reader reached without eligible journal context")
		return nil,repository.ErrRefundShadowJournalReview
	})
	_,err=uc.RecordRefundPayoutShadowJournal(f.ctx,f.paymentID,id,claim.ID,entity.RefundShadowDebit,noTreasuryRead)
	require.ErrorIs(t,err,repository.ErrRefundShadowJournalReview)
	makeProof := func(x entity.RefundShadowJournalExpectation)*entity.RefundShadowTreasuryEvidence{
		now:=time.Now().UTC()
		return &entity.RefundShadowTreasuryEvidence{
			Scope:x.Scope,ProviderPayoutID:x.ProviderPayoutID,LocalReference:x.LocalReference,Kind:x.Kind,
			MovementRef:"treasury-"+x.Kind+"-"+id.String(),OriginalMovementRef:x.OriginalMovementRef,
			Currency:x.Currency,AmountCents:x.TreasuryAmountCents,MovementAt:now,ObservedAt:now,
		}
	}
	treasury:=refundShadowTreasuryReaderFunc(func(_ context.Context,x entity.RefundShadowJournalExpectation)(*entity.RefundShadowTreasuryEvidence,error){
		return makeProof(x),nil
	})
	providerID := "YPPO-"+id.String()
	makeObservation := func(x entity.RefundPayoutOutcomeExpectation,status string)*entity.RefundPayoutOutcomeObservation{
		return &entity.RefundPayoutOutcomeObservation{
			Scope:x.Scope,LocalReference:x.LocalReference,ProviderPayoutID:providerID,
			Currency:x.Currency,Destination:x.Destination,PrincipalCents:x.PrincipalCents,
			Status:status,OutgoingFeeCents:100,ObservedAt:time.Now().UTC(),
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
	// A transport failure or a response arriving after cancellation must
	// not create evidence or clear the committed uncertainty fence. A
	// fresh use case can safely resume the read against the same claim.
	_,err = uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,refundOutcomeReaderFunc(func(context.Context,entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		return nil,errors.New("simulated provider read interruption")
	}))
	require.ErrorIs(t,err,repository.ErrRefundPayoutOutcomeReview)
	cancelledCtx,cancelRead:=context.WithCancel(f.ctx)
	_,err = uc.ReconcileRefundPayoutOutcome(cancelledCtx,f.paymentID,id,claim.ID,refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		cancelRead()
		return makeObservation(x,"SUCCESS"),nil
	}))
	cancelRead()
	require.ErrorIs(t,err,context.Canceled)
	require.ErrorIs(t,uc.CancelRefundRequest(f.ctx,f.paymentID,id),repository.ErrRefundDispatchUncertain)
	assertPrincipalWallet(t,f.shopID,walletBalance,0,0,walletBalance)

	var n int
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM refund_payout_outcome_bindings WHERE refund_id = $1",id).Scan(&n))
	require.Zero(t,n)

	success:=refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		return makeObservation(x,"SUCCESS"),nil
	})
	uc = paymentusecase.NewRefundPaymentUsecase(paymentpostgres.NewPaymentRepositoryPostgres(sharedDB),nil,txmanager.NewTxManagerPostgresInfra(sharedDB))
	binding:=paymentinfra.RefundEvidenceBinding{
		Route:entity.LegacyYengaRefundEvidenceRoute(scope,entity.CurrencyXOF),
		PayinProjectID:"test-payin",PayoutOutcome:success,TreasuryMovement:treasury,
	}
	registry,err:=paymentinfra.NewRefundEvidenceRegistry(binding)
	require.NoError(t,err)
	wrong:=binding
	wrong.Route.Scope.ProjectID="other-payout"
	wrong.PayoutOutcome=noRead
	wrongRegistry,err:=paymentinfra.NewRefundEvidenceRegistry(wrong)
	require.NoError(t,err)
	_,err=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,wrongRegistry.LegacyYengaReader())
	require.ErrorIs(t,err,repository.ErrRefundPayoutOutcomeReview)
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM refund_payout_outcome_bindings WHERE refund_id = $1",id).Scan(&n))
	require.Zero(t,n)
	reader:=registry.LegacyYengaReader()
	review,err:=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,reader)
	require.NoError(t,err)
	require.Equal(t,entity.RefundPayoutOutcomeSuccess,review.Status)
	require.Equal(t,int64(1),review.FactCount)
	require.False(t,review.SettlementAllowed)
	require.False(t,review.RetryAllowed)
	review,err=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,reader)
	require.NoError(t,err)
	require.Equal(t,int64(1),review.FactCount)
	_,err=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		require.Equal(t,providerID,x.ProviderPayoutID)
		o:=makeObservation(x,"FAILED")
		o.ProviderPayoutID="YPPO-other-"+id.String()
		return o,nil
	}))
	require.ErrorIs(t,err,repository.ErrRefundPayoutOutcomeIdentityConflict)

	// Neither provider SUCCESS alone nor a mismatched cash movement books a batch.
	_,err=uc.RecordRefundPayoutShadowJournal(foreign,f.paymentID,id,claim.ID,entity.RefundShadowDebit,noTreasuryRead)
	require.ErrorIs(t,err,repository.ErrRefundShadowJournalReview)
	_,err=uc.RecordRefundPayoutShadowJournal(f.ctx,f.paymentID,id,claim.ID,entity.RefundShadowDebit,refundShadowTreasuryReaderFunc(func(_ context.Context,x entity.RefundShadowJournalExpectation)(*entity.RefundShadowTreasuryEvidence,error){
		p:=makeProof(x)
		p.AmountCents++
		return p,nil
	}))
	require.ErrorIs(t,err,repository.ErrRefundShadowJournalReview)
	_,err=uc.RecordRefundPayoutShadowJournal(f.ctx,f.paymentID,id,claim.ID,entity.RefundShadowDebit,refundShadowTreasuryReaderFunc(func(_ context.Context,x entity.RefundShadowJournalExpectation)(*entity.RefundShadowTreasuryEvidence,error){
		p:=makeProof(x)
		p.Scope.ProjectID="other-project"
		return p,nil
	}))
	require.ErrorIs(t,err,repository.ErrRefundShadowJournalReview)
	loadRepo,ok:=f.repo.(repository.RefundShadowJournalRepository)
	require.True(t,ok)
	x,err:=loadRepo.LoadRefundShadowJournalExpectation(f.ctx,f.paymentID,id,claim.ID,entity.RefundShadowDebit)
	require.NoError(t,err)
	tx,err:=f.manager.BeginTx(f.ctx)
	require.NoError(t,err)
	defer tx.Rollback()
	wr,ok:=f.repo.WithTX(tx).(repository.RefundShadowJournalRepository)
	require.True(t,ok)
	_,err=wr.RecordRefundShadowJournalBatch(f.ctx,*x,*makeProof(*x))
	require.NoError(t,err)
	require.NoError(t,tx.Rollback())
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM refund_payout_shadow_batches WHERE refund_id=$1",id).Scan(&n))
	require.Zero(t,n)

	// Two independent readers observe the same movement before either writes.
	// Only one committed batch may survive, even under competing transactions.
	ctx,cancel:=context.WithTimeout(f.ctx,10*time.Second)
	defer cancel()
	ready:=make(chan struct{},2)
	release:=make(chan struct{})
	concurrentReader:=refundShadowTreasuryReaderFunc(func(ctx context.Context,x entity.RefundShadowJournalExpectation)(*entity.RefundShadowTreasuryEvidence,error){
		ready<-struct{}{}
		select {
		case <-release:
			return makeProof(x),nil
		case <-ctx.Done():
			return nil,ctx.Err()
		}
	})
	type journalResult struct { batch *entity.RefundShadowJournalBatch; err error }
	results:=make(chan journalResult,2)
	for i:=0;i<2;i++{
		go func(){
			b,e:=uc.RecordRefundPayoutShadowJournal(ctx,f.paymentID,id,claim.ID,entity.RefundShadowDebit,concurrentReader)
			results<-journalResult{b,e}
		}()
	}
	for i:=0;i<2;i++{
		select {
		case <-ready:
		case <-ctx.Done(): t.Fatal("concurrent readers did not reach barrier")
		}
	}
	close(release)
	var debit *entity.RefundShadowJournalBatch
	for i:=0;i<2;i++{
		res:=<-results
		if res.err==nil{
			require.Nil(t,debit)
			debit=res.batch
		}else{
			require.True(t,errors.Is(res.err,repository.ErrRefundShadowJournalReview)||errors.Is(res.err,repository.ErrRefundShadowJournalExists),res.err)
		}
	}
	require.NotNil(t,debit)
	require.True(t,debit.SandboxOnly)
	require.False(t,debit.SettlementAllowed)
	require.False(t,debit.RetryAllowed)
	require.Equal(t,int64(50000),debit.PrincipalCents)
	require.Equal(t,escrowContribution,debit.EscrowContributionCents)
	require.Equal(t,merchantPrincipal,debit.MerchantPrincipalCents)
	require.Equal(t,int64(1000),debit.OriginalFeesCents)
	require.Equal(t,int64(1000),debit.RetainedCommissionCents)
	require.Equal(t,int64(100),debit.OutgoingFeeCents)
	require.Equal(t,int64(50100),debit.TreasuryAmountCents)
	var dr,cr int64
	require.NoError(t,sharedDB.QueryRow("SELECT sum(debit_cents)::bigint,sum(credit_cents)::bigint FROM refund_payout_shadow_journal_lines WHERE batch_id=$1",debit.ID).Scan(&dr,&cr))
	require.Equal(t,int64(50100),dr)
	require.Equal(t,dr,cr)
	_,err=uc.RecordRefundPayoutShadowJournal(f.ctx,f.paymentID,id,claim.ID,entity.RefundShadowDebit,noTreasuryRead)
	require.ErrorIs(t,err,repository.ErrRefundShadowJournalExists)

	// A shadow journal alone is insufficient: the consumption projection
	// must refer to a committed atomic rehearsal (091).
	consumptionReader,readerOK := paymentpostgres.NewPaymentRepositoryPostgres(sharedDB).(repository.RefundEscrowConsumptionRehearsalReader)
	require.True(t,readerOK)
	_,err = consumptionReader.LoadRefundEscrowConsumptionRehearsal(f.ctx,f.paymentID,id,debit.ID)
	require.ErrorIs(t,err,repository.ErrRefundSettlementRehearsalReview)

	commissionReader,commissionReaderOK := f.repo.(repository.RefundCommissionReconciliationReader)
	require.True(t,commissionReaderOK)
	_,err = commissionReader.LoadRefundCommissionReconciliation(f.ctx,f.paymentID,id,debit.ID)
	require.ErrorIs(t,err,repository.ErrRefundSettlementRehearsalReview)

	shadowOnly,err:=uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,claim.ID,noStatementRead)
	require.NoError(t,err)
	assertTreasuryReviewBlocked(t,shadowOnly)
	require.Equal(t,int64(1),shadowOnly.Local.ShadowBatchCount)
	require.Zero(t,shadowOnly.Local.RehearsalCount)
	require.Equal(t,int64(50100),shadowOnly.Local.ShadowNetDebitCents)
	require.Equal(t,int64(50100),shadowOnly.Local.JournalNetDebitCents)
	require.Zero(t,shadowOnly.Local.RehearsalNetDebitCents)
	require.False(t,shadowOnly.Local.LocalTreasuryMatches)
	// Rehearsal is separately atomic and can never consume the real hold.
	_,err=uc.RecordRefundSettlementRehearsal(foreign,f.paymentID,id,debit.ID)
	require.ErrorIs(t,err,repository.ErrRefundSettlementRehearsalReview)
	_,err=uc.RecordRefundSettlementRehearsal(f.ctx,f.paymentID,id,uuid.New())
	require.ErrorIs(t,err,repository.ErrRefundSettlementRehearsalReview)
	// Direct SQL cannot bind the journal to a different tenant.
	_,err=sharedDB.Exec("INSERT INTO refund_settlement_rehearsals(batch_id,refund_id,payment_id,shop_id) VALUES ($1,$2,$3,$4)",
		debit.ID,id,f.paymentID,uuid.New())
	require.Error(t,err)
	tx2,err:=f.manager.BeginTx(f.ctx)
	require.NoError(t,err)
	defer tx2.Rollback()
	prepRepo,ok:=f.repo.WithTX(tx2).(repository.RefundSettlementRehearsalRepository)
	require.True(t,ok)
	_,err=prepRepo.RecordRefundSettlementRehearsal(f.ctx,f.paymentID,id,debit.ID)
	require.NoError(t,err)
	require.NoError(t,tx2.Rollback())
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM refund_settlement_rehearsals WHERE refund_id=$1",id).Scan(&n))
	require.Zero(t,n)
	_,err = consumptionReader.LoadRefundEscrowConsumptionRehearsal(f.ctx,f.paymentID,id,debit.ID)
	require.ErrorIs(t,err,repository.ErrRefundSettlementRehearsalReview)
	type rehearsalResult struct { rehearsal *entity.RefundSettlementRehearsal; err error }
	prepResults:=make(chan rehearsalResult,2)
	for i:=0;i<2;i++ {
		go func(){
			b,e:=uc.RecordRefundSettlementRehearsal(ctx,f.paymentID,id,debit.ID)
			prepResults<-rehearsalResult{b,e}
		}()
	}
	var prep *entity.RefundSettlementRehearsal
	for i:=0;i<2;i++ {
		res:=<-prepResults
		if res.err!=nil {
			require.ErrorIs(t,res.err,repository.ErrRefundSettlementRehearsalReview)
			continue
		}
		prep=res.rehearsal
	}
	require.NotNil(t,prep)
	require.Equal(t,"would_settle",prep.ProjectedRefundState)
	require.Equal(t,-merchantPrincipal-100,prep.WalletBalanceDeltaCents)
	require.Equal(t,prep.WalletBalanceDeltaCents,prep.WalletLedgerDeltaCents)
	require.Equal(t,-walletBalance,prep.WalletReservedDeltaCents)
	require.Equal(t,-escrowContribution,prep.EscrowLiabilityDeltaCents)
	require.Equal(t,int64(50000),prep.RefundedPrincipalDeltaCents)
	require.Equal(t,int64(-50100),prep.ProviderCashDeltaCents)
	require.Equal(t,int64(100),prep.UnusedFeeCeilingCents)
	require.Equal(t,int64(1000),prep.RetainedCommissionCents)
	require.Zero(t,prep.CommissionDeltaCents)
	require.True(t,prep.SandboxOnly)
	require.False(t,prep.SettlementAllowed)
	require.False(t,prep.RetryAllowed)
	// Fixture balance was seeded directly (no real ledger), diagnose mismatch.
	require.False(t,prep.WalletLedgerMatchedAtRecording)
	require.True(t,prep.WalletFrozenBefore)
	replayed,err:=uc.RecordRefundSettlementRehearsal(f.ctx,f.paymentID,id,debit.ID)
	require.NoError(t,err)
	require.Equal(t,prep,replayed)
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM refund_settlement_rehearsals WHERE refund_id=$1",id).Scan(&n))
	require.Equal(t,1,n)
	assertPrincipalWallet(t,f.shopID,walletBalance,0,0,walletBalance)

	// Merchant entitlement is decomposed into released + consumed + remaining.
	// Historical commission is preserved, never treated as already recognized.
	consumed,err := consumptionReader.LoadRefundEscrowConsumptionRehearsal(f.ctx,f.paymentID,id,debit.ID)
	require.NoError(t,err)
	require.Equal(t,f.escrowID,consumed.EscrowID)
	require.Equal(t,f.shopID,consumed.ShopID)
	require.Equal(t,"debit",consumed.Kind)
	require.Equal(t,"XOF",consumed.Currency)
	require.False(t,consumed.ReversesBatchID.Valid)
	require.Equal(t,escrowStatus,consumed.OriginalEscrowStatus)
	require.Equal(t,escrowStatus,consumed.ObservedEscrowStatus)
	require.Equal(t,int64(50000),consumed.PrincipalCents)
	require.Equal(t,int64(1000),consumed.OriginalFeesCents)
	require.Equal(t,int64(49000),consumed.OriginalEscrowTotalCents)
	require.Equal(t,int64(48000),consumed.OriginalMerchantEntitlementCents)
	releasedPrincipal := int64(0)
	expectedState,commissionReview := "merchant_principal_consumed","held_commission_recognition_review_required"
	if released {
		releasedPrincipal = 48000
		expectedState,commissionReview = "already_released_wallet_funded","historical_commission_reconciliation_required"
	}
	require.Equal(t,releasedPrincipal,consumed.ReleasedPrincipalBeforeCents)
	require.Equal(t,releasedPrincipal,consumed.ReleasedPrincipalAfterCents)
	require.Zero(t,consumed.RefundConsumedBeforeCents)
	require.Equal(t,escrowContribution,consumed.RefundConsumedAfterCents)
	require.Equal(t,escrowContribution,consumed.RefundConsumedDeltaCents)
	require.Equal(t,escrowContribution,consumed.MerchantPrincipalRemainingBeforeCents)
	require.Zero(t,consumed.MerchantPrincipalRemainingAfterCents)
	require.Equal(t,-merchantPrincipal,consumed.WalletPrincipalDeltaCents)
	require.Equal(t,int64(-100),consumed.WalletOutgoingFeeDeltaCents)
	require.Equal(t,prep.WalletBalanceDeltaCents,consumed.WalletBalanceDeltaCents)
	require.Equal(t,prep.WalletReservedDeltaCents,consumed.WalletReservedDeltaCents)
	require.Equal(t,prep.EscrowLiabilityDeltaCents,consumed.EscrowLiabilityDeltaCents)
	require.Equal(t,prep.RefundedPrincipalDeltaCents,consumed.CustomerRefundedPrincipalDeltaCents)
	require.Equal(t,prep.ProviderCashDeltaCents,consumed.ProviderCashDeltaCents)
	require.Equal(t,int64(1000),consumed.RetainedCommissionCents)
	require.Zero(t,consumed.CommissionDeltaCents)
	require.Equal(t,commissionReview,consumed.CommissionReview)
	require.Equal(t,expectedState,consumed.ProjectedEscrowState)
	require.True(t,consumed.SandboxOnly)
	require.False(t,consumed.SettlementAllowed)
	require.False(t,consumed.RetryAllowed)
	require.False(t,consumed.ReleaseAllowed)
	for _,ids := range [][3]uuid.UUID{{uuid.New(),id,debit.ID},{f.paymentID,uuid.New(),debit.ID},{f.paymentID,id,uuid.New()}} {
		_,err = consumptionReader.LoadRefundEscrowConsumptionRehearsal(f.ctx,ids[0],ids[1],ids[2])
		require.ErrorIs(t,err,repository.ErrRefundSettlementRehearsalReview)
	}
	_,err = consumptionReader.LoadRefundEscrowConsumptionRehearsal(foreign,f.paymentID,id,debit.ID)
	require.ErrorIs(t,err,repository.ErrRefundSettlementRehearsalReview)
	for _,q := range []string{
		"UPDATE refund_escrow_consumption_rehearsal SET refund_consumed_after_cents=0 WHERE batch_id=$1",
		"DELETE FROM refund_escrow_consumption_rehearsal WHERE batch_id=$1",
		"INSERT INTO refund_escrow_consumption_rehearsal(batch_id) VALUES ($1)",
	} {
		_,err = sharedDB.Exec(q,debit.ID)
		require.Error(t,err)
	}

	// The shadow movement, ledger and rehearsal now agree, but local wallet
	// and commission are not reconciled and the actual provider has no reader.
	local,err:=uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,claim.ID,nil)
	require.NoError(t,err)
	assertTreasuryReviewBlocked(t,local)
	require.Equal(t,"statement_unavailable_review_required",local.Status)
	require.True(t,local.Local.LocalTreasuryMatches)
	require.True(t,local.Local.StatementContextReady)
	require.True(t,local.Local.FundingHoldActive)
	require.True(t,local.Local.CurrentFundingIdentityMatches)
	require.True(t,local.Local.WalletReserveMatches)
	require.False(t,local.Local.WalletLedgerMatchesAtRecording)
	require.False(t,local.Local.WalletLedgerMatchesNow)
	require.False(t,local.Local.CommissionEvidenceMatches)
	require.True(t,local.Local.WalletFrozen)
	require.Contains(t,local.Local.Blockers(),"wallet_ledger_not_matched")
	require.Contains(t,local.Local.Blockers(),"commission_recognition_review_required")
	require.Equal(t,int64(50100),local.Local.RehearsalNetDebitCents)
	_,err=uc.InspectRefundTreasuryStatement(foreign,f.paymentID,id,claim.ID,noStatementRead)
	require.ErrorIs(t,err,repository.ErrRefundTreasuryReadinessReview)
	_,err=uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,uuid.New(),noStatementRead)
	require.ErrorIs(t,err,repository.ErrRefundTreasuryReadinessReview)
	for _,q := range []string{
		"UPDATE refund_settlement_readiness SET settlement_allowed=TRUE WHERE refund_id=$1",
		"DELETE FROM refund_settlement_readiness WHERE refund_id=$1",
		"INSERT INTO refund_settlement_readiness(refund_id) VALUES ($1)",
	} {
		_,err=sharedDB.Exec(q,id)
		require.Error(t,err)
	}
	statementReader:=refundTreasuryStatementReaderFunc(func(_ context.Context,q entity.RefundTreasuryStatementQuery)(*entity.RefundTreasuryStatement,error){
		require.Equal(t,scope,q.Scope)
		require.Equal(t,providerID,q.ProviderPayoutID)
		return sandboxStatementFor(local.Local,q),nil
	})
	matchedStatement,err:=uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,claim.ID,statementReader)
	require.NoError(t,err)
	assertTreasuryReviewBlocked(t,matchedStatement)
	require.True(t,matchedStatement.StatementMatches)
	require.Equal(t,"statement-test",matchedStatement.StatementRef)
	require.True(t,matchedStatement.ObservedAmountsAvailable)
	require.Equal(t,int64(50100),matchedStatement.ObservedDebitCents)
	require.Equal(t,"sandbox_statement_matched_review_required",matchedStatement.Status)
	badStatement,err:=uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,claim.ID,refundTreasuryStatementReaderFunc(func(_ context.Context,q entity.RefundTreasuryStatementQuery)(*entity.RefundTreasuryStatement,error){
		p:=sandboxStatementFor(local.Local,q)
		p.Entries[0].AmountCents+=100
		return p,nil
	}))
	require.NoError(t,err)
	assertTreasuryReviewBlocked(t,badStatement)
	require.False(t,badStatement.StatementMatches)
	require.True(t,badStatement.ObservedAmountsAvailable)
	require.Equal(t,int64(50200),badStatement.ObservedDebitCents)
	require.Equal(t,"statement_amount_mismatch_review_required",badStatement.Status)
	evidenceDigest := collectUnverifiedRefundEvidence(t,uc,f.ctx,foreign,f.paymentID,id,claim.ID)

	// A correction can arrive without independently verified project credit.
	// Both terminal states survive, and a subsequent SUCCESS replay cannot
	// erase the conflict or unlock any funds.
	failed:=refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		return makeObservation(x,"FAILED"),nil
	})
	// Simulate a correction committing while the independent read is in
	// progress. A stale "matched" statement must never survive the reread.
	changed,err:=uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,claim.ID,refundTreasuryStatementReaderFunc(func(_ context.Context,q entity.RefundTreasuryStatementQuery)(*entity.RefundTreasuryStatement,error){
		p:=sandboxStatementFor(local.Local,q)
		var readErr error
		review,readErr=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,failed)
		require.NoError(t,readErr)
		return p,nil
	}))
	require.NoError(t,err)
	assertTreasuryReviewBlocked(t,changed)
	require.Equal(t,"local_evidence_changed_review_required",changed.Status)
	require.False(t,changed.StatementMatches)
	require.False(t,changed.Local.StatementContextReady)
	assertExternalEvidenceStaleAfterCorrection(t,uc,f.ctx,f.paymentID,id,claim.ID,evidenceDigest)
	financialReview := exerciseRefundFinancialReview(t,f.ctx,entity.RefundFinancialReviewScope{ShopID:f.shopID,PaymentID:f.paymentID,RefundID:id,ClaimID:claim.ID})
	require.Equal(t,entity.RefundPayoutOutcomeConflict,review.Status)
	require.Equal(t,int64(2),review.FactCount)
	require.False(t,review.FullRecreditObserved)
	_,err=uc.RecordRefundPayoutShadowJournal(f.ctx,f.paymentID,id,claim.ID,entity.RefundShadowRecredit,noTreasuryRead)
	require.ErrorIs(t,err,repository.ErrRefundShadowJournalReview)
	review,err=uc.ReconcileRefundPayoutOutcome(f.ctx,f.paymentID,id,claim.ID,refundOutcomeReaderFunc(func(_ context.Context,x entity.RefundPayoutOutcomeExpectation)(*entity.RefundPayoutOutcomeObservation,error){
		o:=makeObservation(x,"FAILED")
		credit:=int64(50100)
		o.RecreditedCents=&credit
		return o,nil
	}))
	require.NoError(t,err)
	require.True(t,review.FullRecreditObserved)
	assertFinancialReviewInvalidated(t,f.ctx,financialReview)
	_,err=uc.RecordRefundPayoutShadowJournal(f.ctx,f.paymentID,id,claim.ID,entity.RefundShadowRecredit,refundShadowTreasuryReaderFunc(func(_ context.Context,x entity.RefundShadowJournalExpectation)(*entity.RefundShadowTreasuryEvidence,error){
		p:=makeProof(x)
		p.OriginalMovementRef="unrelated-debit"
		return p,nil
	}))
	require.ErrorIs(t,err,repository.ErrRefundShadowJournalReview)
	reversal,err:=uc.RecordRefundPayoutShadowJournal(f.ctx,f.paymentID,id,claim.ID,entity.RefundShadowRecredit,reader)
	require.NoError(t,err)
	_,err=consumptionReader.LoadRefundEscrowConsumptionRehearsal(f.ctx,f.paymentID,id,reversal.ID)
	require.ErrorIs(t,err,repository.ErrRefundSettlementRehearsalReview)
	restore,err:=uc.RecordRefundSettlementRehearsal(f.ctx,f.paymentID,id,reversal.ID)
	require.NoError(t,err)
	require.Equal(t,"would_restore_hold_review",restore.ProjectedRefundState)
	require.Equal(t,-prep.WalletBalanceDeltaCents,restore.WalletBalanceDeltaCents)
	require.Equal(t,-prep.WalletLedgerDeltaCents,restore.WalletLedgerDeltaCents)
	require.Equal(t,-prep.WalletReservedDeltaCents,restore.WalletReservedDeltaCents)
	require.Equal(t,-prep.EscrowLiabilityDeltaCents,restore.EscrowLiabilityDeltaCents)
	require.Equal(t,-prep.RefundedPrincipalDeltaCents,restore.RefundedPrincipalDeltaCents)
	require.Equal(t,-prep.ProviderCashDeltaCents,restore.ProviderCashDeltaCents)
	require.Zero(t,restore.CommissionDeltaCents)
	require.False(t,restore.SettlementAllowed)
	require.False(t,restore.RetryAllowed)
	recredited,err := consumptionReader.LoadRefundEscrowConsumptionRehearsal(f.ctx,f.paymentID,id,reversal.ID)
	require.NoError(t,err)
	require.True(t,recredited.ReversesBatchID.Valid)
	require.Equal(t,debit.ID,recredited.ReversesBatchID.UUID)
	require.Equal(t,"recredit",recredited.Kind)
	require.Equal(t,consumed.OriginalEscrowStatus,recredited.OriginalEscrowStatus)
	require.Equal(t,consumed.ReleasedPrincipalAfterCents,recredited.ReleasedPrincipalBeforeCents)
	require.Equal(t,consumed.ReleasedPrincipalBeforeCents,recredited.ReleasedPrincipalAfterCents)
	require.Equal(t,consumed.RefundConsumedAfterCents,recredited.RefundConsumedBeforeCents)
	require.Equal(t,consumed.RefundConsumedBeforeCents,recredited.RefundConsumedAfterCents)
	require.Equal(t,-consumed.RefundConsumedDeltaCents,recredited.RefundConsumedDeltaCents)
	require.Equal(t,consumed.MerchantPrincipalRemainingAfterCents,recredited.MerchantPrincipalRemainingBeforeCents)
	require.Equal(t,consumed.MerchantPrincipalRemainingBeforeCents,recredited.MerchantPrincipalRemainingAfterCents)
	require.Equal(t,-consumed.EscrowLiabilityDeltaCents,recredited.EscrowLiabilityDeltaCents)
	require.Equal(t,-consumed.WalletPrincipalDeltaCents,recredited.WalletPrincipalDeltaCents)
	require.Equal(t,-consumed.WalletOutgoingFeeDeltaCents,recredited.WalletOutgoingFeeDeltaCents)
	require.Equal(t,-consumed.WalletBalanceDeltaCents,recredited.WalletBalanceDeltaCents)
	require.Equal(t,-consumed.WalletReservedDeltaCents,recredited.WalletReservedDeltaCents)
	require.Equal(t,-consumed.CustomerRefundedPrincipalDeltaCents,recredited.CustomerRefundedPrincipalDeltaCents)
	require.Equal(t,-consumed.ProviderCashDeltaCents,recredited.ProviderCashDeltaCents)
	require.Equal(t,consumed.RetainedCommissionCents,recredited.RetainedCommissionCents)
	require.Zero(t,recredited.CommissionDeltaCents)
	require.Equal(t,consumed.CommissionReview,recredited.CommissionReview)
	if released {
		require.Equal(t,"already_released_wallet_funded",recredited.ProjectedEscrowState)
	} else {
		require.Equal(t,"merchant_principal_restored_review",recredited.ProjectedEscrowState)
	}
	require.True(t,recredited.SandboxOnly)
	require.False(t,recredited.SettlementAllowed)
	require.False(t,recredited.RetryAllowed)
	require.False(t,recredited.ReleaseAllowed)
	// Execute the two canonical projections against isolated test accounts,
	// never against the actual quarantined refund or its financial tables.
	t.Run("isolated atomic accounting", func(t *testing.T) {
		assertAtomicRefundSettlement(t, consumed, recredited)
	})
	historical,err := consumptionReader.LoadRefundEscrowConsumptionRehearsal(f.ctx,f.paymentID,id,debit.ID)
	require.NoError(t,err)
	require.Equal(t,consumed,historical)
	_,err=sharedDB.Exec("UPDATE refund_settlement_rehearsals SET wallet_debit_cents=0 WHERE batch_id=$1",debit.ID)
	require.ErrorContains(t,err,"immutable")
	_,err=sharedDB.Exec("DELETE FROM refund_settlement_rehearsals WHERE batch_id=$1",reversal.ID)
	require.ErrorContains(t,err,"immutable")
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM refund_settlement_rehearsals WHERE refund_id=$1",id).Scan(&n))
	require.Equal(t,2,n)
	require.Equal(t,debit.ID,reversal.ReversesBatchID)
	require.Equal(t,debit.TreasuryAmountCents,reversal.TreasuryAmountCents)
	require.NoError(t,sharedDB.QueryRow("SELECT sum(debit_cents)::bigint,sum(credit_cents)::bigint FROM refund_payout_shadow_journal_lines WHERE batch_id=$1",reversal.ID).Scan(&dr,&cr))
	require.Equal(t,int64(50100),dr)
	require.Equal(t,dr,cr)
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM (SELECT account_code FROM refund_payout_shadow_journal_lines WHERE refund_id=$1 GROUP BY account_code HAVING sum(debit_cents-credit_cents)<>0) x",id).Scan(&n))
	require.Zero(t,n)
	var net int64
	var status string
	require.NoError(t,sharedDB.QueryRow("SELECT shadow_net_debit_cents,shadow_status FROM refund_payout_shadow_journal_review WHERE refund_id=$1",id).Scan(&net,&status))
	require.Zero(t,net)
	require.Equal(t,"shadow_recredited_review_required",status)
	pair,err:=uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,claim.ID,nil)
	require.NoError(t,err)
	assertTreasuryReviewBlocked(t,pair)
	require.True(t,pair.Local.LocalTreasuryMatches)
	require.True(t,pair.Local.StatementContextReady)
	require.Equal(t,int64(2),pair.Local.ShadowBatchCount)
	require.Equal(t,int64(2),pair.Local.RehearsalCount)
	require.Zero(t,pair.Local.ShadowNetDebitCents)
	require.Zero(t,pair.Local.JournalNetDebitCents)
	require.Zero(t,pair.Local.RehearsalNetDebitCents)
	require.Contains(t,pair.Local.Blockers(),"outcome_not_uncontested_success")
	require.Contains(t,pair.Local.Blockers(),"full_recredit_review_required")
	pairMatch,err:=uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,claim.ID,refundTreasuryStatementReaderFunc(func(_ context.Context,q entity.RefundTreasuryStatementQuery)(*entity.RefundTreasuryStatement,error){
		p:=sandboxStatementFor(pair.Local,q)
		p.Entries[0],p.Entries[1]=p.Entries[1],p.Entries[0] // independent order
		return p,nil
	}))
	require.NoError(t,err)
	assertTreasuryReviewBlocked(t,pairMatch)
	require.True(t,pairMatch.StatementMatches)
	require.Equal(t,int64(50100),pairMatch.ObservedDebitCents)
	require.Equal(t,int64(50100),pairMatch.ObservedRecreditCents)
	// A net-zero statement with missing individual movements is not reconciliation.
	emptyPair,err:=uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,claim.ID,refundTreasuryStatementReaderFunc(func(_ context.Context,q entity.RefundTreasuryStatementQuery)(*entity.RefundTreasuryStatement,error){
		p:=sandboxStatementFor(pair.Local,q)
		p.Entries=nil
		return p,nil
	}))
	require.NoError(t,err)
	assertTreasuryReviewBlocked(t,emptyPair)
	require.False(t,emptyPair.StatementMatches)
	require.Equal(t,"statement_movement_count_review_required",emptyPair.Status)
	_,err=uc.RecordRefundPayoutShadowJournal(f.ctx,f.paymentID,id,claim.ID,entity.RefundShadowRecredit,noTreasuryRead)
	require.ErrorIs(t,err,repository.ErrRefundShadowJournalExists)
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
	anomalous,err:=uc.InspectRefundTreasuryStatement(f.ctx,f.paymentID,id,claim.ID,noStatementRead)
	require.NoError(t,err)
	assertTreasuryReviewBlocked(t,anomalous)
	require.True(t,anomalous.Local.FeeAnomaly)
	require.True(t,anomalous.Local.RecreditAnomaly)
	require.False(t,anomalous.Local.StatementContextReady)
	require.False(t,anomalous.StatementMatches)
	require.Zero(t,anomalous.Local.ShadowNetDebitCents)
	require.Contains(t,anomalous.Local.Blockers(),"fee_anomaly")
	require.Contains(t,anomalous.Local.Blockers(),"recredit_anomaly")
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
	_,err=sharedDB.Exec("UPDATE refund_payout_shadow_batches SET outgoing_fee_cents=0 WHERE batch_id=$1",debit.ID)
	require.ErrorContains(t,err,"immutable")
	_,err=sharedDB.Exec("DELETE FROM refund_payout_shadow_batches WHERE batch_id=$1",reversal.ID)
	require.ErrorContains(t,err,"immutable")
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM refund_payout_shadow_batches WHERE refund_id=$1",id).Scan(&n))
	require.Equal(t,2,n)
	assertPrincipalWallet(t,f.shopID,walletBalance,0,0,walletBalance)
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM wallet_transactions WHERE shop_id = $1",f.shopID).Scan(&n))
	require.Zero(t,n)
	var refunded,commission int64
	require.NoError(t,sharedDB.QueryRow("SELECT refunded_amount_cents, commission_cents FROM payments WHERE id = $1",f.paymentID).Scan(&refunded,&commission))
	require.Zero(t,refunded)
	require.Equal(t,int64(1000),commission)
	var actualStatus string
	var actualReleased,actualTotal,actualCommission int64
	require.NoError(t,sharedDB.QueryRow("SELECT status,released_amount_cents,total_amount_cents,commission_cents FROM escrow_accounts WHERE id=$1",f.escrowID).Scan(&actualStatus,&actualReleased,&actualTotal,&actualCommission))
	require.Equal(t,escrowStatus,actualStatus)
	require.Equal(t,releasedPrincipal,actualReleased)
	require.Equal(t,int64(49000),actualTotal)
	require.Equal(t,int64(1000),actualCommission)
	var holdID uuid.UUID
	require.NoError(t,sharedDB.QueryRow("SELECT refund_hold_id FROM orders WHERE id=$1",f.orderID).Scan(&holdID))
	require.Equal(t,id,holdID)
	require.NoError(t,sharedDB.QueryRow("SELECT count(*) FROM refund_escrow_consumption_rehearsal WHERE refund_id=$1",id).Scan(&n))
	require.Equal(t,2,n)
	assertRefundCommissionReconciliation(t,f,id,debit.ID,reversal.ID,escrowStatus,walletBalance)
}
