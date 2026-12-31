package integration

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	paymentdto "Goshop/application/dto/payment_dto"
	installmentusecase "Goshop/application/usecase/installment_usecase"
	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	paymentinfra "Goshop/infrastructure/payment"
	disputeinfra "Goshop/infrastructure/postgres/dispute"
	"Goshop/infrastructure/postgres/installment"
	"Goshop/infrastructure/postgres/order"
	"Goshop/infrastructure/postgres/payment"
	"Goshop/infrastructure/postgres/shop"
	txmanager "Goshop/infrastructure/postgres/tx_manager"
	"Goshop/infrastructure/postgres/wallet"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type v624FakePaymentProvider struct {
	code     entity.PaymentProvider
	mu       sync.Mutex
	statuses map[string]*paymentinfra.PaymentStatus
	webhooks map[string]*paymentinfra.WebhookEvent
}

func newV624FakePaymentProvider(code entity.PaymentProvider) *v624FakePaymentProvider {
	return &v624FakePaymentProvider{
		code:     code,
		statuses: make(map[string]*paymentinfra.PaymentStatus),
		webhooks: make(map[string]*paymentinfra.WebhookEvent),
	}
}

func (p *v624FakePaymentProvider) Code() entity.PaymentProvider {
	return p.code
}

func (p *v624FakePaymentProvider) InitiatePayment(_ context.Context, req *paymentinfra.PaymentRequest) (*paymentinfra.PaymentResponse, error) {
	ref := "YP-V624-" + req.PaymentID[:8] + "-" + uuid.NewString()[:8]
	return &paymentinfra.PaymentResponse{
		ProviderRef: ref,
		Status:      entity.PaymentStatusPending,
		ExpiresAt:   time.Now().Add(30 * time.Minute).Unix(),
		Metadata: map[string]interface{}{
			"currency": string(req.Currency),
		},
	}, nil
}

func (p *v624FakePaymentProvider) CheckStatus(_ context.Context, providerRef string) (*paymentinfra.PaymentStatus, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.statuses[providerRef]
	if !ok {
		return nil, paymentinfra.ErrProviderUnavailable
	}
	return st, nil
}

func (p *v624FakePaymentProvider) ValidateWebhook(_ context.Context, payload []byte, _ string) (*paymentinfra.WebhookEvent, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ev, ok := p.webhooks[string(payload)]
	if !ok {
		return nil, paymentinfra.ErrInvalidWebhook
	}
	return ev, nil
}

func (p *v624FakePaymentProvider) Refund(_ context.Context, _ string, _ int64, _ string, _ string) error {
	return nil
}

func (p *v624FakePaymentProvider) IsAvailable(_ context.Context) bool {
	return true
}

func (p *v624FakePaymentProvider) SetWebhook(payload string, ev *paymentinfra.WebhookEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.webhooks[payload] = ev
}

func (p *v624FakePaymentProvider) SetStatus(providerRef string, st *paymentinfra.PaymentStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.statuses[providerRef] = st
}

type v624FakePaymentRegistry struct {
	mu        sync.Mutex
	providers map[entity.PaymentProvider]paymentinfra.Provider
}

func newV624FakePaymentRegistry(p paymentinfra.Provider) *v624FakePaymentRegistry {
	return &v624FakePaymentRegistry{
		providers: map[entity.PaymentProvider]paymentinfra.Provider{
			p.Code(): p,
		},
	}
}

func (r *v624FakePaymentRegistry) Get(code entity.PaymentProvider) (paymentinfra.Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[code]
	if !ok {
		return nil, paymentinfra.ErrProviderUnavailable
	}
	return p, nil
}

func (r *v624FakePaymentRegistry) GetAvailable(_ context.Context, code entity.PaymentProvider) (paymentinfra.Provider, error) {
	return r.Get(code)
}

func (r *v624FakePaymentRegistry) List() []paymentinfra.Provider {
	r.mu.Lock()
	defer r.mu.Unlock()
	res := make([]paymentinfra.Provider, 0, len(r.providers))
	for _, p := range r.providers {
		res = append(res, p)
	}
	return res
}

func (r *v624FakePaymentRegistry) Register(p paymentinfra.Provider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers[p.Code()] = p
}

// TestV624_TwoTrancheProviderFlowWebhookAndPollingReconciliation (V623-01)
func TestV624_TwoTrancheProviderFlowWebhookAndPollingReconciliation(t *testing.T) {
	fx := setupV623ShopFixture(t, string(entity.OrderStatusPending), 10000)

	for i := 1; i <= 2; i++ {
		_, err := sharedDB.Exec(`
			INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
			VALUES ($1, $2, $3, 5000, NOW(), 'pending', NOW())
		`, uuid.New(), fx.orderID, i)
		require.NoError(t, err)
	}

	txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	shopRepo := shop.NewShopRepositoryInfrastructure(sharedDB)
	walletRepo := wallet.NewMerchantWalletRepositoryInfrastructure(sharedDB)
	walletTxnRepo := wallet.NewWalletTransactionRepositoryInfrastructure(sharedDB)
	installmentRepo := installment.NewOrderInstallmentRepository(sharedDB)
	escrowResRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)
	allocRepo := installment.NewInstallmentPaymentAllocationRepository(sharedDB)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)

	fakeProvider := newV624FakePaymentProvider(entity.PaymentProvider("yenga_pay"))
	registry := newV624FakePaymentRegistry(fakeProvider)

	processUC := installmentusecase.NewProcessInstallmentPaymentUsecase(
		txManager,
		installmentRepo,
		walletRepo,
		orderRepo,
		nil,
	).
		WithUnitOfWork(txManager).
		WithEscrowReservationRepo(escrowResRepo).
		WithPaymentRepo(paymentRepo).
		WithAllocationRepo(allocRepo).
		WithRequirePaymentProof(true).
		WithTxnRepo(walletTxnRepo).
		WithRequireLedger(true)

	initiateUC := installmentusecase.NewInitiateInstallmentPaymentUsecase(
		installmentRepo,
		orderRepo,
		paymentRepo,
		registry,
		shopRepo,
	).WithProcessInstallmentPaymentUC(processUC)

	webhookUC := paymentusecase.NewProcessWebhookUsecase(
		paymentRepo,
		registry,
		txManager,
		sharedDB,
		shopRepo,
		nil,
		nil,
		nil,
		nil,
		orderRepo,
	).
		WithUnitOfWork(txManager).
		WithInstallmentProcessor(processUC)

	checkStatusUC := paymentusecase.NewCheckPaymentStatusUsecase(
		paymentRepo,
		orderRepo,
		registry,
		nil,
		nil,
	).
		WithUnitOfWork(txManager).
		WithInstallmentProcessor(processUC)

	// Initie la tranche 1 via InitiateInstallmentPaymentUsecase
	resp1, err := initiateUC.Execute(fx.ctx, installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:      fx.shopID.String(),
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		Provider:    entity.PaymentProvider("yenga_pay"),
		PhoneNumber: "+22670000001",
		Description: "Tranche 1",
	})
	require.NoError(t, err)
	require.NotNil(t, resp1)
	require.NotEmpty(t, resp1.PaymentID)
	require.NotEmpty(t, resp1.ProviderRef)

	// Confirme la tranche 1 via ProcessWebhookUsecase
	payload1 := `{"event":"payment.success","ref":"` + resp1.ProviderRef + `"}`
	fakeProvider.SetWebhook(payload1, &paymentinfra.WebhookEvent{
		Provider:    entity.PaymentProvider("yenga_pay"),
		EventType:   "payment.success",
		ProviderRef: resp1.ProviderRef,
		ExternalID:  "wh-v624-t1-" + uuid.NewString(),
		Payload:     []byte(payload1),
		Status:      entity.PaymentStatusSuccess,
		AmountCents: 5000,
		Metadata:    map[string]interface{}{"currency": string(entity.CurrencyXOF)},
	})

	err = webhookUC.Execute(fx.ctx, entity.PaymentProvider("yenga_pay"), []byte(payload1), "valid-sig")
	require.NoError(t, err)

	var escrowCount, allocCount, txnCount int
	var tranche1Status string
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM escrow_accounts WHERE order_id = $1`, fx.orderID).Scan(&escrowCount))
	require.Equal(t, 0, escrowCount)
	require.NoError(t, sharedDB.QueryRow(`SELECT status FROM order_installments WHERE order_id = $1 AND tranche_number = 1`, fx.orderID).Scan(&tranche1Status))
	require.Equal(t, string(entity.InstallmentPaid), tranche1Status)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM installment_payment_allocations WHERE order_id = $1`, fx.orderID).Scan(&allocCount))
	require.Equal(t, 1, allocCount)

	// Initie la tranche 2 sur la même commande (pas de collision uq_payments_one_active_order)
	resp2, err := initiateUC.Execute(fx.ctx, installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:      fx.shopID.String(),
		OrderID:     fx.orderID.String(),
		TrancheNum:  2,
		Provider:    entity.PaymentProvider("yenga_pay"),
		PhoneNumber: "+22670000001",
		Description: "Tranche 2",
	})
	require.NoError(t, err)
	require.NotNil(t, resp2)
	require.NotEqual(t, resp1.PaymentID, resp2.PaymentID)
	require.NotEmpty(t, resp2.ProviderRef)

	// Confirme la tranche 2 via CheckPaymentStatusUsecase (polling)
	fakeProvider.SetStatus(resp2.ProviderRef, &paymentinfra.PaymentStatus{
		ProviderRef: resp2.ProviderRef,
		Status:      entity.PaymentStatusSuccess,
		AmountCents: 5000,
		CompletedAt: time.Now().Unix(),
		Metadata:    map[string]interface{}{"currency": string(entity.CurrencyXOF)},
	})

	statusResp, err := checkStatusUC.Execute(fx.ctx, resp2.PaymentID)
	require.NoError(t, err)
	require.NotNil(t, statusResp)
	require.Equal(t, entity.PaymentStatusSuccess, statusResp.Status)

	// Vérifications finales : 0 escrow, 2 allocations distinctes, 2 wallet_transactions, SUM == balance_cents
	var balanceCents, ledgerSum int64
	var distinctAllocPayments int
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM escrow_accounts WHERE order_id = $1`, fx.orderID).Scan(&escrowCount))
	require.Equal(t, 0, escrowCount)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*), COUNT(DISTINCT payment_id) FROM installment_payment_allocations WHERE order_id = $1`, fx.orderID).Scan(&allocCount, &distinctAllocPayments))
	require.Equal(t, 2, allocCount)
	require.Equal(t, 2, distinctAllocPayments)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(amount_cents), 0) FROM wallet_transactions WHERE shop_id = $1`, fx.shopID).Scan(&txnCount, &ledgerSum))
	require.Equal(t, 2, txnCount)
	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&balanceCents))
	require.Equal(t, int64(10000), balanceCents)
	require.Equal(t, balanceCents, ledgerSum)
}

// TestV624_ProofQualificationAndAllocationIdempotencyPostgres (V623-02)
func TestV624_ProofQualificationAndAllocationIdempotencyPostgres(t *testing.T) {
	fx := setupV623ShopFixture(t, string(entity.OrderStatusPending), 10000)

	var inst1ID, inst2ID string
	inst1UUID, inst2UUID := uuid.New(), uuid.New()
	_, err := sharedDB.Exec(`
		INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
		VALUES ($1, $2, 1, 5000, NOW(), 'pending', NOW()),
		       ($3, $2, 2, 5000, NOW(), 'pending', NOW())
	`, inst1UUID, fx.orderID, inst2UUID)
	require.NoError(t, err)
	inst1ID = inst1UUID.String()
	inst2ID = inst2UUID.String()

	txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	walletRepo := wallet.NewMerchantWalletRepositoryInfrastructure(sharedDB)
	walletTxnRepo := wallet.NewWalletTransactionRepositoryInfrastructure(sharedDB)
	installmentRepo := installment.NewOrderInstallmentRepository(sharedDB)
	escrowResRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)
	allocRepo := installment.NewInstallmentPaymentAllocationRepository(sharedDB)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)

	processUC := installmentusecase.NewProcessInstallmentPaymentUsecase(
		txManager,
		installmentRepo,
		walletRepo,
		orderRepo,
		nil,
	).
		WithUnitOfWork(txManager).
		WithEscrowReservationRepo(escrowResRepo).
		WithPaymentRepo(paymentRepo).
		WithAllocationRepo(allocRepo).
		WithRequirePaymentProof(true).
		WithTxnRepo(walletTxnRepo).
		WithRequireLedger(true)

	now := time.Now()

	// 1. Rejet d'un paiement avec reference_type = 'order'
	refOrder := "YP-V624-ORDER-" + uuid.NewString()
	pOrder, err := entity.NewPayment(fx.shopID, fx.orderID, entity.PaymentProvider("yenga_pay"), 5000)
	require.NoError(t, err)
	pOrder.Status = entity.PaymentStatusSuccess
	pOrder.CompletedAt = &now
	pOrder.ProviderRef = &refOrder
	pOrder.Version = 1
	refTypeOrder := "order"
	refIDOrder := fx.orderID.String()
	pOrder.ReferenceType = &refTypeOrder
	pOrder.ReferenceID = &refIDOrder
	require.NoError(t, paymentRepo.Create(fx.ctx, pOrder))

	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		PaymentRef:  refOrder,
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   pOrder.ID.String(),
		Provider:    "yenga_pay",
	})
	require.Error(t, err)

	// 2. Rejet d'un paiement pointant vers la tranche 2 pour payer la tranche 1
	refWrongTranche := "YP-V624-WRONG-T-" + uuid.NewString()
	pWrongTranche := createV623SuccessPayment(t, paymentRepo, fx.ctx, fx.shopID, fx.orderID, 5000, refWrongTranche, 2)
	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		PaymentRef:  refWrongTranche,
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   pWrongTranche.ID.String(),
		Provider:    "yenga_pay",
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrInstallmentPaymentConflict), "expected ErrInstallmentPaymentConflict for wrong tranche, got: %v", err)

	// 3. Rejet d'un provider 'cash'
	refCash := "CASH-V624-" + uuid.NewString()
	pCash, err := entity.NewPayment(fx.shopID, fx.orderID, entity.PaymentProvider("cash"), 5000)
	require.NoError(t, err)
	pCash.Status = entity.PaymentStatusSuccess
	pCash.CompletedAt = &now
	pCash.ProviderRef = &refCash
	pCash.Version = 1
	refTypeInst := "installment"
	pCash.ReferenceType = &refTypeInst
	pCash.ReferenceID = &inst1ID
	require.NoError(t, paymentRepo.Create(fx.ctx, pCash))

	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		PaymentRef:  refCash,
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   pCash.ID.String(),
		Provider:    "cash",
	})
	require.Error(t, err)
	_, err = sharedDB.Exec(`UPDATE payments SET status = 'failed' WHERE id = $1`, pCash.ID)
	require.NoError(t, err)
	
	// 4. Succès sur preuve valide pour la tranche 1
	refValid := "YP-V624-VALID-T1-" + uuid.NewString()
	pValid := createV623SuccessPayment(t, paymentRepo, fx.ctx, fx.shopID, fx.orderID, 5000, refValid, 1)
	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		PaymentRef:  refValid,
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   pValid.ID.String(),
		Provider:    "yenga_pay",
	})
	require.NoError(t, err)

	// 5. Replay idempotent identique -> nil
	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		PaymentRef:  refValid,
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   pValid.ID.String(),
		Provider:    "yenga_pay",
	})
	require.NoError(t, err)

	// 6. Replay avec PaymentID différent sur tranche déjà payée -> ErrInstallmentPaymentConflict
	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		PaymentRef:  refValid,
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   uuid.NewString(),
		Provider:    "yenga_pay",
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrInstallmentPaymentConflict), "expected ErrInstallmentPaymentConflict on PaymentID change, got: %v", err)

	// 7. Replay avec Provider différent sur tranche déjà payée -> ErrInstallmentPaymentConflict
	err = processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		PaymentRef:  refValid,
		AmountCents: 5000,
		ShopID:      fx.shopID.String(),
		PaymentID:   pValid.ID.String(),
		Provider:    "orange_money",
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrInstallmentPaymentConflict), "expected ErrInstallmentPaymentConflict on Provider change, got: %v", err)

	_ = inst2ID
}

// TestV624_OrderForUpdateSerializationAndBeginTxFallback (V623-03, V623-04)
func TestV624_OrderForUpdateSerializationAndBeginTxFallback(t *testing.T) {
	fx := setupV623ShopFixture(t, string(entity.OrderStatusDelivered), 10000)

	for i := 1; i <= 2; i++ {
		_, err := sharedDB.Exec(`
			INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
			VALUES ($1, $2, $3, 5000, NOW(), 'pending', NOW())
		`, uuid.New(), fx.orderID, i)
		require.NoError(t, err)
	}

	txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	walletRepo := wallet.NewMerchantWalletRepositoryInfrastructure(sharedDB)
	walletTxnRepo := wallet.NewWalletTransactionRepositoryInfrastructure(sharedDB)
	installmentRepo := installment.NewOrderInstallmentRepository(sharedDB)
	escrowResRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)
	allocRepo := installment.NewInstallmentPaymentAllocationRepository(sharedDB)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)
	disputeRepo := disputeinfra.NewDisputeRepositoryPostgres(sharedDB)

	processUC := installmentusecase.NewProcessInstallmentPaymentUsecase(
		txManager,
		installmentRepo,
		walletRepo,
		orderRepo,
		nil,
	).
		WithUnitOfWork(txManager).
		WithEscrowReservationRepo(escrowResRepo).
		WithPaymentRepo(paymentRepo).
		WithAllocationRepo(allocRepo).
		WithRequirePaymentProof(true).
		WithTxnRepo(walletTxnRepo).
		WithRequireLedger(true)

	// Fallback BeginTx : uow == nil
	releaseUC := installmentusecase.NewReleaseEscrowFundsUsecase(
		txManager,
		orderRepo,
		walletRepo,
		nil,
	).
		WithTxnRepo(walletTxnRepo).
		WithInstallmentRepo(installmentRepo).
		WithEscrowReservationRepo(escrowResRepo).
		WithDisputeRepo(disputeRepo)
	if guard, ok := any(paymentRepo).(repository.InstallmentRefundGuard); ok {
		releaseUC = releaseUC.WithRefundGuard(guard)
	}

	var firstPaymentID uuid.UUID
	for tranche := 1; tranche <= 2; tranche++ {
		ref := "YP-V624-LOCK-" + uuid.NewString()
		p := createV623SuccessPayment(t, paymentRepo, fx.ctx, fx.shopID, fx.orderID, 5000, ref, tranche)
		if tranche == 1 {
			firstPaymentID = p.ID
		}
		require.NoError(t, processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
			OrderID:     fx.orderID.String(),
			TrancheNum:  tranche,
			PaymentRef:  ref,
			AmountCents: 5000,
			ShopID:      fx.shopID.String(),
			PaymentID:   p.ID.String(),
		}))
	}

	// Ouvre une transaction SQL réelle verrouillant la commande FOR UPDATE
	lockTx, err := sharedDB.BeginTx(context.Background(), &sql.TxOptions{})
	require.NoError(t, err)
	defer func() { _ = lockTx.Rollback() }()

	var lockedOrderID uuid.UUID
	err = lockTx.QueryRow(`SELECT id FROM orders WHERE id = $1 FOR UPDATE`, fx.orderID).Scan(&lockedOrderID)
	require.NoError(t, err)
	require.Equal(t, fx.orderID, lockedOrderID)

	errCh := make(chan error, 1)
	go func() {
		_, execErr := releaseUC.Execute(fx.ctx, fx.orderID.String())
		errCh <- execErr
	}()

	// Vérifie que ReleaseEscrowFundsUsecase attend bien le verrou FOR UPDATE
	select {
	case unexpectedErr := <-errCh:
		t.Fatalf("ReleaseEscrowFundsUsecase returned before FOR UPDATE lock commit: %v", unexpectedErr)
	case <-time.After(250 * time.Millisecond):
	}

	// Insère un litige bloquant dans la transaction verrouillée puis commit
	_, err = lockTx.Exec(`
		INSERT INTO disputes (
			id, order_id, shop_id, payment_id, initiator_id, initiator_role,
			reason, status, resolution_notes, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, 'customer', 'item_not_received', 'pending', '', NOW(), NOW())
	`, uuid.New(), fx.orderID, fx.shopID, firstPaymentID, fx.customerID)
	require.NoError(t, err)
	require.NoError(t, lockTx.Commit())

	select {
	case execErr := <-errCh:
		require.Error(t, execErr)
		require.True(t, errors.Is(execErr, repository.ErrInstallmentReleaseBlockedByDispute), "expected ErrInstallmentReleaseBlockedByDispute, got: %v", execErr)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ReleaseEscrowFundsUsecase after lock commit")
	}

	var balanceCents, heldCents int64
	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents, held_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&balanceCents, &heldCents))
	require.Equal(t, int64(10000), balanceCents)
	require.Equal(t, int64(10000), heldCents)
}

// TestV624_FCFAWholeUnitRoundingAndMetadataProtection (V623-05)
func TestV624_FCFAWholeUnitRoundingAndMetadataProtection(t *testing.T) {
	// Arrondi FCFA entier exact sur 3 tranches
	amounts := entity.CalculateInstallmentAmount(100000, 3)
	require.Equal(t, []int64{33300, 33300, 33400}, amounts)

	var sum int64
	for _, a := range amounts {
		require.Equal(t, int64(0), a%100, "each FCFA tranche must be an exact multiple of 100 centimes")
		sum += a
	}
	require.Equal(t, int64(100000), sum)

	// Protection des métadonnées via InitiatePaymentUsecase
	fx := setupV623ShopFixture(t, string(entity.OrderStatusPending), 10000)
	_, err := sharedDB.Exec("INSERT INTO order_items (id, order_id, product_id, quantity, price_cents, subtotal_cents) VALUES ($1, $2, $3, 1, 10000, 10000)", uuid.New(), fx.orderID, fx.productID)
	require.NoError(t, err)
	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)
	fakeProvider := newV624FakePaymentProvider(entity.PaymentProvider("yenga_pay"))
	registry := newV624FakePaymentRegistry(fakeProvider)

	initiatePaymentUC := paymentusecase.NewInitiatePaymentUsecase(
		paymentRepo,
		orderRepo,
		registry,
		nil,
		nil,
	)

	resp, err := initiatePaymentUC.Execute(fx.ctx, &paymentdto.InitiatePaymentRequest{
		OrderID:     fx.orderID.String(),
		Provider:    entity.PaymentProvider("yenga_pay"),
		PhoneNumber: "+22670000002",
		Description: "Metadata protection test",
		Metadata: map[string]interface{}{
			"escrow_pending": true,
			"ESCROW_PENDING": true,
			"safe_key":       "safe_value",
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)

	persisted, err := paymentRepo.FindByID(fx.ctx, uuid.MustParse(resp.PaymentID))
	require.NoError(t, err)
	require.NotNil(t, persisted)
	require.NotContains(t, persisted.Metadata, "escrow_pending")
	require.NotContains(t, persisted.Metadata, "ESCROW_PENDING")
	require.Equal(t, "safe_value", persisted.Metadata["safe_key"])
}
