package integration

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	paymentdto "Goshop/application/dto/payment_dto"
	disputeusecase "Goshop/application/usecase/dispute_usecase"
	installmentusecase "Goshop/application/usecase/installment_usecase"
	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	paymentinfra "Goshop/infrastructure/payment"
	disputeinfra "Goshop/infrastructure/postgres/dispute"
	"Goshop/infrastructure/postgres/escrow"
	"Goshop/infrastructure/postgres/installment"
	"Goshop/infrastructure/postgres/order"
	"Goshop/infrastructure/postgres/payment"
	"Goshop/infrastructure/postgres/shop"
	txmanager "Goshop/infrastructure/postgres/tx_manager"
	"Goshop/infrastructure/postgres/wallet"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type v625FakePaymentProvider struct {
	code           entity.PaymentProvider
	initCalls      atomic.Int64
	initDelay      time.Duration
	initStatus     entity.PaymentStatus
	initMetadata   map[string]interface{}
	completeResp   *paymentinfra.CompletePaymentResponse
	completeErr    error
	mu             sync.Mutex
	statuses       map[string]*paymentinfra.PaymentStatus
	webhooks       map[string]*paymentinfra.WebhookEvent
}

func newV625FakePaymentProvider(code entity.PaymentProvider) *v625FakePaymentProvider {
	return &v625FakePaymentProvider{
		code:       code,
		initStatus: entity.PaymentStatusPending,
		statuses:   make(map[string]*paymentinfra.PaymentStatus),
		webhooks:   make(map[string]*paymentinfra.WebhookEvent),
	}
}

func (p *v625FakePaymentProvider) Code() entity.PaymentProvider {
	return p.code
}

func (p *v625FakePaymentProvider) InitiatePayment(_ context.Context, req *paymentinfra.PaymentRequest) (*paymentinfra.PaymentResponse, error) {
	p.initCalls.Add(1)
	if p.initDelay > 0 {
		time.Sleep(p.initDelay)
	}
	meta := map[string]interface{}{
		"currency": string(req.Currency),
	}
	for k, v := range p.initMetadata {
		meta[k] = v
	}
	ref := "YP-V625-" + req.PaymentID[:8] + "-" + uuid.NewString()[:8]
	return &paymentinfra.PaymentResponse{
		ProviderRef: ref,
		Status:      p.initStatus,
		ExpiresAt:   time.Now().Add(30 * time.Minute).Unix(),
		Metadata:    meta,
	}, nil
}

func (p *v625FakePaymentProvider) CompletePayment(_ context.Context, paymentIntentID, operatorCode, customerMSISDN, otp string) (*paymentinfra.CompletePaymentResponse, error) {
	if p.completeErr != nil {
		return nil, p.completeErr
	}
	if p.completeResp != nil {
		return p.completeResp, nil
	}
	return &paymentinfra.CompletePaymentResponse{
		Status:        "DONE",
		TransactionID: "TXN-V625-" + uuid.NewString()[:8],
		Amount:        100,
		Fees:          0,
		TotalAmount:   100,
	}, nil
}

func (p *v625FakePaymentProvider) CheckStatus(_ context.Context, providerRef string) (*paymentinfra.PaymentStatus, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.statuses[providerRef]
	if !ok {
		return nil, paymentinfra.ErrProviderUnavailable
	}
	return st, nil
}

func (p *v625FakePaymentProvider) ValidateWebhook(_ context.Context, payload []byte, _ string) (*paymentinfra.WebhookEvent, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ev, ok := p.webhooks[string(payload)]
	if !ok {
		return nil, paymentinfra.ErrInvalidWebhook
	}
	return ev, nil
}

func (p *v625FakePaymentProvider) Refund(_ context.Context, _ string, _ int64, _ string, _ string) error {
	return nil
}

func (p *v625FakePaymentProvider) IsAvailable(_ context.Context) bool {
	return true
}

var (
	_ paymentinfra.Provider            = (*v625FakePaymentProvider)(nil)
	_ paymentinfra.ProviderCompletable = (*v625FakePaymentProvider)(nil)
)

type v625FakePaymentRegistry struct {
	mu        sync.Mutex
	providers map[entity.PaymentProvider]paymentinfra.Provider
}

func newV625FakePaymentRegistry(p paymentinfra.Provider) *v625FakePaymentRegistry {
	return &v625FakePaymentRegistry{
		providers: map[entity.PaymentProvider]paymentinfra.Provider{
			p.Code(): p,
		},
	}
}

func (r *v625FakePaymentRegistry) Get(code entity.PaymentProvider) (paymentinfra.Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[code]
	if !ok {
		return nil, paymentinfra.ErrProviderUnavailable
	}
	return p, nil
}

func (r *v625FakePaymentRegistry) GetAvailable(_ context.Context, code entity.PaymentProvider) (paymentinfra.Provider, error) {
	return r.Get(code)
}

func (r *v625FakePaymentRegistry) List() []paymentinfra.Provider {
	r.mu.Lock()
	defer r.mu.Unlock()
	res := make([]paymentinfra.Provider, 0, len(r.providers))
	for _, p := range r.providers {
		res = append(res, p)
	}
	return res
}

func (r *v625FakePaymentRegistry) Register(p paymentinfra.Provider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers[p.Code()] = p
}

// TestV625_OTPCompletePaymentSettlesInstallmentWithoutClassicEscrow (V624-01)
func TestV625_OTPCompletePaymentSettlesInstallmentWithoutClassicEscrow(t *testing.T) {
	fx := setupV623ShopFixture(t, string(entity.OrderStatusPending), 10000)

	_, err := sharedDB.Exec(`
		INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
		VALUES ($1, $2, 1, 10000, NOW(), 'pending', NOW())
	`, uuid.New(), fx.orderID)
	require.NoError(t, err)

	txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	shopRepo := shop.NewShopRepositoryInfrastructure(sharedDB)
	escrowRepo := escrow.NewEscrowAccountRepositoryInfrastructure(sharedDB)
	walletRepo := wallet.NewMerchantWalletRepositoryInfrastructure(sharedDB)
	walletTxnRepo := wallet.NewWalletTransactionRepositoryInfrastructure(sharedDB)
	installmentRepo := installment.NewOrderInstallmentRepository(sharedDB)
	escrowResRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)
	allocRepo := installment.NewInstallmentPaymentAllocationRepository(sharedDB)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)

	fakeProvider := newV625FakePaymentProvider(entity.PaymentProvider("yenga_pay"))
	fakeProvider.initStatus = entity.PaymentStatusProcessing
	fakeProvider.initMetadata = map[string]interface{}{
		"operator": "ORANGE_BF",
	}
	fakeProvider.completeResp = &paymentinfra.CompletePaymentResponse{
		Status:        "DONE",
		TransactionID: "TXN-V625-OTP-01",
		Amount:        100,
		Fees:          0,
		TotalAmount:   100,
	}
	registry := newV625FakePaymentRegistry(fakeProvider)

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

	completeUC := paymentusecase.NewCompletePaymentUsecase(
		paymentRepo,
		orderRepo,
		registry,
		shopRepo,
		escrowRepo,
	).
		WithUnitOfWork(txManager).
		WithInstallmentProcessor(processUC)

	initResp, err := initiateUC.Execute(fx.ctx, installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:      fx.shopID.String(),
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		Provider:    entity.PaymentProvider("yenga_pay"),
		PhoneNumber: "+22670000001",
		Description: "Tranche 1 OTP",
	})
	require.NoError(t, err)
	require.NotNil(t, initResp)
	require.NotEmpty(t, initResp.PaymentID)

	completeResp, err := completeUC.Execute(fx.ctx, &paymentdto.CompletePaymentRequest{
		PaymentID: initResp.PaymentID,
		OTP:       "123456",
	})
	require.NoError(t, err)
	require.NotNil(t, completeResp)
	require.Equal(t, entity.PaymentStatusSuccess, completeResp.Status)

	var trancheStatus string
	var escrowCount, allocCount, saleCreditCount int
	var balanceCents, ledgerSum int64

	require.NoError(t, sharedDB.QueryRow(`SELECT status FROM order_installments WHERE order_id = $1 AND tranche_number = 1`, fx.orderID).Scan(&trancheStatus))
	require.Equal(t, string(entity.InstallmentPaid), trancheStatus)

	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM escrow_accounts WHERE order_id = $1`, fx.orderID).Scan(&escrowCount))
	require.Equal(t, 0, escrowCount)

	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM installment_payment_allocations WHERE order_id = $1`, fx.orderID).Scan(&allocCount))
	require.Equal(t, 1, allocCount)

	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM wallet_transactions WHERE shop_id = $1 AND transaction_type = 'sale_credit'`, fx.shopID).Scan(&saleCreditCount))
	require.Equal(t, 1, saleCreditCount)

	require.NoError(t, sharedDB.QueryRow(`SELECT COALESCE(SUM(amount_cents), 0) FROM wallet_transactions WHERE shop_id = $1`, fx.shopID).Scan(&ledgerSum))
	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&balanceCents))
	require.Equal(t, balanceCents, ledgerSum)
}

// TestV625_ConcurrentTrancheInitiationAllowsOnlyOneProviderCall (V624-02)
func TestV625_ConcurrentTrancheInitiationAllowsOnlyOneProviderCall(t *testing.T) {
	fx := setupV623ShopFixture(t, string(entity.OrderStatusPending), 10000)

	_, err := sharedDB.Exec(`
		INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
		VALUES ($1, $2, 1, 10000, NOW(), 'pending', NOW())
	`, uuid.New(), fx.orderID)
	require.NoError(t, err)

	txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	shopRepo := shop.NewShopRepositoryInfrastructure(sharedDB)
	walletRepo := wallet.NewMerchantWalletRepositoryInfrastructure(sharedDB)
	walletTxnRepo := wallet.NewWalletTransactionRepositoryInfrastructure(sharedDB)
	installmentRepo := installment.NewOrderInstallmentRepository(sharedDB)
	escrowResRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)
	allocRepo := installment.NewInstallmentPaymentAllocationRepository(sharedDB)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)

	fakeProvider := newV625FakePaymentProvider(entity.PaymentProvider("yenga_pay"))
	fakeProvider.initDelay = 100 * time.Millisecond
	registry := newV625FakePaymentRegistry(fakeProvider)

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

	const workers = 5
	startCh := make(chan struct{})
	errs := make([]error, workers)
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startCh
			_, err := initiateUC.Execute(fx.ctx, installmentusecase.InitiateInstallmentPaymentRequest{
				ShopID:      fx.shopID.String(),
				OrderID:     fx.orderID.String(),
				TrancheNum:  1,
				Provider:    entity.PaymentProvider("yenga_pay"),
				PhoneNumber: "+22670000001",
				Description: "Tranche 1 concurrent",
			})
			errs[idx] = err
		}(i)
	}

	close(startCh)
	wg.Wait()

	var successCount, inProgressCount int
	for _, e := range errs {
		if e == nil {
			successCount++
		} else if errors.Is(e, installmentusecase.ErrInstallmentPaymentInProgress) {
			inProgressCount++
		} else {
			t.Fatalf("unexpected error during concurrent initiation: %v", e)
		}
	}

	require.Equal(t, 1, successCount)
	require.Equal(t, 4, inProgressCount)
	require.Equal(t, int64(1), fakeProvider.initCalls.Load())

	var activeCount int
	require.NoError(t, sharedDB.QueryRow(`
		SELECT COUNT(*) FROM payments
		WHERE order_id = $1
		  AND reference_type = 'installment'
		  AND status IN ('pending', 'processing')
	`, fx.orderID).Scan(&activeCount))
	require.Equal(t, 1, activeCount)
}

// TestV625_DurableReconciliationAfterConfirmedUnallocatedPayment (V624-03)
func TestV625_DurableReconciliationAfterConfirmedUnallocatedPayment(t *testing.T) {
	fx := setupV623ShopFixture(t, string(entity.OrderStatusPending), 10000)

	_, err := sharedDB.Exec(`
		INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
		VALUES ($1, $2, 1, 10000, NOW(), 'pending', NOW())
	`, uuid.New(), fx.orderID)
	require.NoError(t, err)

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

	ref := "YP-V625-RECON-" + uuid.NewString()
	_ = createV623SuccessPayment(t, paymentRepo, fx.ctx, fx.shopID, fx.orderID, 10000, ref, 1)

	var preAllocCount int
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM installment_payment_allocations WHERE order_id = $1`, fx.orderID).Scan(&preAllocCount))
	require.Equal(t, 0, preAllocCount)

	reconcileUC := installmentusecase.NewReconcileInstallmentPaymentsUsecase(
		allocRepo,
		installmentRepo,
		processUC,
	)

	summary1, err := reconcileUC.Execute(fx.ctx, 50)
	require.NoError(t, err)
	require.NotNil(t, summary1)
	require.GreaterOrEqual(t, summary1.Reconciled, 1)

	var trancheStatus string
	var allocCount, txnCount int
	require.NoError(t, sharedDB.QueryRow(`SELECT status FROM order_installments WHERE order_id = $1 AND tranche_number = 1`, fx.orderID).Scan(&trancheStatus))
	require.Equal(t, string(entity.InstallmentPaid), trancheStatus)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM installment_payment_allocations WHERE order_id = $1`, fx.orderID).Scan(&allocCount))
	require.Equal(t, 1, allocCount)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM wallet_transactions WHERE shop_id = $1`, fx.shopID).Scan(&txnCount))
	require.Equal(t, 1, txnCount)

	summary2, err := reconcileUC.Execute(fx.ctx, 50)
	require.NoError(t, err)
	require.NotNil(t, summary2)

	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM installment_payment_allocations WHERE order_id = $1`, fx.orderID).Scan(&allocCount))
	require.Equal(t, 1, allocCount)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM wallet_transactions WHERE shop_id = $1`, fx.shopID).Scan(&txnCount))
	require.Equal(t, 1, txnCount)
}

// TestV625_OpenDisputeUsecaseOnInstallmentOrderBlocksRelease (V624-04)
func TestV625_OpenDisputeUsecaseOnInstallmentOrderBlocksRelease(t *testing.T) {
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
	escrowRepo := escrow.NewEscrowAccountRepositoryInfrastructure(sharedDB)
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

	for tranche := 1; tranche <= 2; tranche++ {
		ref := "YP-V625-DISP-" + uuid.NewString()
		p := createV623SuccessPayment(t, paymentRepo, fx.ctx, fx.shopID, fx.orderID, 5000, ref, tranche)
		require.NoError(t, processUC.Execute(fx.ctx, installmentusecase.ProcessPaymentRequest{
			OrderID:     fx.orderID.String(),
			TrancheNum:  tranche,
			PaymentRef:  ref,
			AmountCents: 5000,
			ShopID:      fx.shopID.String(),
			PaymentID:   p.ID.String(),
			Provider:    "yenga_pay",
		}))
	}

	var escrowCount, reservationCount int
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM escrow_accounts WHERE order_id = $1`, fx.orderID).Scan(&escrowCount))
	require.Equal(t, 0, escrowCount)
	require.NoError(t, sharedDB.QueryRow(`SELECT COUNT(*) FROM installment_escrow_reservations WHERE order_id = $1`, fx.orderID).Scan(&reservationCount))
	require.GreaterOrEqual(t, reservationCount, 1)

	openDisputeUC := disputeusecase.NewOpenDisputeUsecase(
		disputeRepo,
		orderRepo,
		escrowRepo,
		txManager,
	).
		WithInstallmentEscrowReader(escrowResRepo).
		WithUnitOfWork(txManager)

	dispute, err := openDisputeUC.Execute(fx.ctx, &disputeusecase.OpenDisputeRequest{
		OrderID:       fx.orderID.String(),
		ShopID:        fx.shopID,
		InitiatorID:   uuid.New(),
		InitiatorRole: entity.InitiatorRole("customer"),
		Reason:        "Produit non conforme (V624-04)",
	})
	require.NoError(t, err)
	require.NotNil(t, dispute)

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

	_, err = releaseUC.Execute(fx.ctx, fx.orderID.String())
	require.Error(t, err)
	require.True(t, errors.Is(err, repository.ErrInstallmentReleaseBlockedByDispute), "expected ErrInstallmentReleaseBlockedByDispute, got: %v", err)

	var availableBalance int64
	require.NoError(t, sharedDB.QueryRow(`SELECT balance_cents - pending_cents FROM merchant_wallets WHERE shop_id = $1`, fx.shopID).Scan(&availableBalance))
	require.Equal(t, int64(0), availableBalance)
}

// TestV625_UnifiedMinAmountAndMetadataPolicyPostgres (V624-05)
func TestV625_UnifiedMinAmountAndMetadataPolicyPostgres(t *testing.T) {
	fx := setupV623ShopFixture(t, string(entity.OrderStatusPending), 15000)

	_, err := sharedDB.Exec(`
		INSERT INTO order_installments (id, order_id, tranche_number, amount_cents, due_date, status, created_at)
		VALUES ($1, $2, 1, 5000, NOW(), 'pending', NOW()),
		       ($3, $2, 2, 10000, NOW(), 'pending', NOW())
	`, uuid.New(), fx.orderID, uuid.New())
	require.NoError(t, err)

	txManager := txmanager.NewTxManagerPostgresInfra(sharedDB)
	orderRepo := order.NewOrderPostgresInfra(sharedDB)
	shopRepo := shop.NewShopRepositoryInfrastructure(sharedDB)
	walletRepo := wallet.NewMerchantWalletRepositoryInfrastructure(sharedDB)
	walletTxnRepo := wallet.NewWalletTransactionRepositoryInfrastructure(sharedDB)
	installmentRepo := installment.NewOrderInstallmentRepository(sharedDB)
	escrowResRepo := installment.NewInstallmentEscrowReservationRepository(sharedDB)
	allocRepo := installment.NewInstallmentPaymentAllocationRepository(sharedDB)
	paymentRepo := payment.NewPaymentRepositoryPostgres(sharedDB)

	fakeProvider := newV625FakePaymentProvider(entity.PaymentProvider("yenga_pay"))
	fakeProvider.initMetadata = map[string]interface{}{
		"escrow_pending":          true,
		"ESCROW_PENDING":          true,
		"reconciliation_required": true,
		"operator":                "ORANGE_BF",
	}
	registry := newV625FakePaymentRegistry(fakeProvider)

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
	).
		WithProcessInstallmentPaymentUC(processUC).
		WithMinTrancheAmountCents(entity.DefaultMinProviderAmountCents)

	// Tranche 1 : 5000 centimes (50 FCFA) doit être rejetée
	_, err = initiateUC.Execute(fx.ctx, installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:      fx.shopID.String(),
		OrderID:     fx.orderID.String(),
		TrancheNum:  1,
		Provider:    entity.PaymentProvider("yenga_pay"),
		PhoneNumber: "+22670000001",
		Description: "Tranche trop faible",
	})
	require.Error(t, err)

	// Tranche 2 : 10000 centimes (100 FCFA) doit être acceptée et nettoyée de ses métadonnées interdites
	resp, err := initiateUC.Execute(fx.ctx, installmentusecase.InitiateInstallmentPaymentRequest{
		ShopID:      fx.shopID.String(),
		OrderID:     fx.orderID.String(),
		TrancheNum:  2,
		Provider:    entity.PaymentProvider("yenga_pay"),
		PhoneNumber: "+22670000001",
		Description: "Tranche valide",
	})
	require.NoError(t, err)
	require.NotNil(t, resp)

	var rawMeta []byte
	require.NoError(t, sharedDB.QueryRow(`SELECT metadata FROM payments WHERE id = $1`, resp.PaymentID).Scan(&rawMeta))

	var meta map[string]interface{}
	require.NoError(t, json.Unmarshal(rawMeta, &meta))

	_, hasEscrowPendingLower := meta["escrow_pending"]
	_, hasEscrowPendingUpper := meta["ESCROW_PENDING"]
	_, hasReconRequired := meta["reconciliation_required"]
	require.False(t, hasEscrowPendingLower, "metadata must not contain escrow_pending")
	require.False(t, hasEscrowPendingUpper, "metadata must not contain ESCROW_PENDING")
	require.False(t, hasReconRequired, "metadata must not contain reconciliation_required")
}
