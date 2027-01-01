package installmentusecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/infrastructure/payment"

	"github.com/google/uuid"
)

// ErrInstallmentPaymentInProgress est retourné lorsqu'un paiement est déjà en cours ou confirmé pour cette tranche.
var ErrInstallmentPaymentInProgress = errors.New("installment payment already in progress or completed")

// InstallmentPaymentRegistry est l'interface locale minimale pour récupérer un provider de paiement disponible.
type InstallmentPaymentRegistry interface {
	GetAvailable(ctx context.Context, providerCode entity.PaymentProvider) (payment.Provider, error)
}

// InstallmentPaymentExecutor est l'interface locale minimale pour régler une tranche confirmée.
type InstallmentPaymentExecutor interface {
	Execute(ctx context.Context, req ProcessPaymentRequest) error
}

// InitiateInstallmentPaymentRequest représente la requête d'initiation de paiement d'une tranche.
type InitiateInstallmentPaymentRequest struct {
	ShopID        string
	OrderID       string
	TrancheNum    int
	Provider      entity.PaymentProvider
	PhoneNumber   string
	CustomerEmail string
	Description   string
	CallbackURL   string
	Metadata      map[string]interface{}
}

// InitiateInstallmentPaymentResponse représente la réponse d'initiation de paiement d'une tranche.
type InitiateInstallmentPaymentResponse struct {
	PaymentID   string
	ProviderRef string
	Status      entity.PaymentStatus
	USSDCode    string
	RedirectURL string
	ExpiresAt   int64
	Settled     bool
	Metadata    map[string]interface{}
}

// InitiateInstallmentPaymentUsecase orchestre l'initiation d'un paiement de tranche via un provider externe.
type InitiateInstallmentPaymentUsecase struct {
	installmentRepo      repository.OrderInstallmentRepository
	orderRepo            repository.OrderRepository
	paymentRepo          repository.PaymentRepository
	registry             InstallmentPaymentRegistry
	shopRepo             repository.ShopRepository
	processInstallmentUC  InstallmentPaymentExecutor
	minTrancheAmountCents int64
}

// NewInitiateInstallmentPaymentUsecase crée une nouvelle instance du usecase d'initiation de paiement de tranche.
func NewInitiateInstallmentPaymentUsecase(
	installmentRepo repository.OrderInstallmentRepository,
	orderRepo repository.OrderRepository,
	paymentRepo repository.PaymentRepository,
	registry InstallmentPaymentRegistry,
	shopRepo repository.ShopRepository,
) *InitiateInstallmentPaymentUsecase {
	return &InitiateInstallmentPaymentUsecase{
		installmentRepo: installmentRepo,
		orderRepo:       orderRepo,
		paymentRepo:     paymentRepo,
		registry:        registry,
		shopRepo:        shopRepo,
	}
}

// WithProcessInstallmentPaymentUC configure le usecase exécuté lors d'un succès immédiat (ONE_STEP).
func (uc *InitiateInstallmentPaymentUsecase) WithProcessInstallmentPaymentUC(exec InstallmentPaymentExecutor) *InitiateInstallmentPaymentUsecase {
	uc.processInstallmentUC = exec
	return uc
}

// WithMinTrancheAmountCents configure le montant minimum encaissable pour une tranche.
func (uc *InitiateInstallmentPaymentUsecase) WithMinTrancheAmountCents(minCents int64) *InitiateInstallmentPaymentUsecase {
	uc.minTrancheAmountCents = minCents
	return uc
}

// Execute valide la demande, crée le paiement, appelle le provider et règle la tranche si ONE_STEP.
func (uc *InitiateInstallmentPaymentUsecase) Execute(ctx context.Context, req InitiateInstallmentPaymentRequest) (*InitiateInstallmentPaymentResponse, error) {
	shopUUID, err := uuid.Parse(strings.TrimSpace(req.ShopID))
	if err != nil {
		return nil, fmt.Errorf("invalid shop_id: %w", err)
	}
	orderUUID, err := uuid.Parse(strings.TrimSpace(req.OrderID))
	if err != nil {
		return nil, fmt.Errorf("invalid order_id: %w", err)
	}
	if req.TrancheNum < 1 {
		return nil, errors.New("tranche_num must be >= 1")
	}
	if strings.TrimSpace(string(req.Provider)) == "" {
		return nil, errors.New("payment provider is required")
	}
	if uc.registry == nil {
		return nil, errors.New("payment registry is required")
	}

	provider, err := uc.registry.GetAvailable(ctx, req.Provider)
	if err != nil {
		return nil, fmt.Errorf("provider not available: %w", err)
	}

	customerRef := req.ShopID
	if uc.shopRepo != nil {
		shop, err := uc.shopRepo.FindByID(ctx, shopUUID)
		if err != nil {
			return nil, fmt.Errorf("shop not found: %w", err)
		}
		if shop != nil && strings.TrimSpace(shop.OwnerID) != "" {
			customerRef = shop.OwnerID
		}
	}

	order, err := uc.orderRepo.FindByID(ctx, req.OrderID)
	if err != nil || order == nil {
		return nil, fmt.Errorf("order not found: %w", err)
	}
	if order.ShopID != req.ShopID {
		return nil, errors.New("order does not belong to shop")
	}
	switch entity.OrderStatus(order.Status) {
	case entity.OrderStatusCancelled, entity.OrderStatusRejected, entity.OrderStatusExpired:
		return nil, fmt.Errorf("cannot initiate installment payment for order in status %s", order.Status)
	}

	installments, err := uc.installmentRepo.GetByOrderID(ctx, req.OrderID)
	if err != nil {
		return nil, fmt.Errorf("failed to load installments: %w", err)
	}

	var targetInst *entity.OrderInstallment
	for _, inst := range installments {
		if inst.TrancheNumber == req.TrancheNum {
			targetInst = inst
			break
		}
	}
	if targetInst == nil {
		return nil, fmt.Errorf("installment tranche %d not found for order %s", req.TrancheNum, req.OrderID)
	}
	if targetInst.IsPaid() || targetInst.Status == entity.InstallmentPaid {
		return nil, fmt.Errorf("installment tranche %d is already paid", req.TrancheNum)
	}
	if targetInst.AmountCents <= 0 {
		return nil, fmt.Errorf("installment tranche %d amount must be positive", req.TrancheNum)
	}
	if err := entity.ValidateFCFAEncashableAmount(targetInst.AmountCents, uc.minTrancheAmountCents); err != nil {
		return nil, fmt.Errorf("installment tranche %d: %w", req.TrancheNum, err)
	}

	existingPayments, err := uc.paymentRepo.FindByOrderID(ctx, orderUUID)
	if err != nil {
		return nil, fmt.Errorf("failed to check existing payments: %w", err)
	}
	for _, p := range existingPayments {
		if p == nil || p.ReferenceType == nil || p.ReferenceID == nil {
			continue
		}
		if *p.ReferenceType == "installment" && *p.ReferenceID == targetInst.ID {
			if p.Status == entity.PaymentStatusPending || p.Status == entity.PaymentStatusProcessing || p.Status == entity.PaymentStatusSuccess {
				return nil, fmt.Errorf("%w: tranche %d", ErrInstallmentPaymentInProgress, req.TrancheNum)
			}
		}
	}

	newPayment, err := entity.NewPayment(shopUUID, orderUUID, req.Provider, targetInst.AmountCents)
	if err != nil {
		return nil, fmt.Errorf("create payment entity: %w", err)
	}
	if err := entity.ValidatePaymentCurrency(newPayment.Currency); err != nil {
		return nil, fmt.Errorf("invalid payment currency: %w", err)
	}

	refType := "installment"
	refID := targetInst.ID
	newPayment.ReferenceType = &refType
	newPayment.ReferenceID = &refID
	newPayment.CommissionStatus = entity.CommissionStatusEscrowRetained

	if strings.TrimSpace(req.PhoneNumber) != "" {
		phone := strings.TrimSpace(req.PhoneNumber)
		newPayment.CustomerPhone = &phone
	}
	if strings.TrimSpace(req.CustomerEmail) != "" {
		email := strings.TrimSpace(req.CustomerEmail)
		newPayment.CustomerEmail = &email
	}
	if strings.TrimSpace(req.Description) != "" {
		desc := strings.TrimSpace(req.Description)
		newPayment.Description = &desc
	}

	newPayment.Metadata = entity.SanitizePersistedClientMetadata(req.Metadata)
	newPayment.Metadata["tranche_num"] = targetInst.TrancheNumber
	newPayment.Metadata["installment_id"] = targetInst.ID

	if err := uc.paymentRepo.Create(ctx, newPayment); err != nil {
		errStr := err.Error()
		if strings.Contains(errStr, "23505") ||
			strings.Contains(errStr, "uq_payments_one_active_installment") ||
			strings.Contains(strings.ToLower(errStr), "duplicate key") {
			return nil, fmt.Errorf("%w: active payment already exists for tranche %d", ErrInstallmentPaymentInProgress, targetInst.TrancheNumber)
		}
		return nil, fmt.Errorf("save payment: %w", err)
	}

	providerReq := &payment.PaymentRequest{
		PaymentID:   newPayment.ID.String(),
		AmountCents: targetInst.AmountCents,
		Currency:    newPayment.Currency,
		PhoneNumber: req.PhoneNumber,
		CustomerRef: customerRef,
		Description: req.Description,
		CallbackURL: req.CallbackURL,
		Metadata: entity.MergeClientMetadataForProvider(map[string]interface{}{
			"order_id":       order.ID,
			"shop_id":        req.ShopID,
			"tranche_num":    targetInst.TrancheNumber,
			"installment_id": targetInst.ID,
		}, req.Metadata),
	}

	providerResp, err := provider.InitiatePayment(ctx, providerReq)
	if err != nil {
		var initUnknown *payment.ErrPaymentInitUnknown
		if errors.As(err, &initUnknown) ||
			errors.Is(err, context.DeadlineExceeded) ||
			errors.Is(err, context.Canceled) {
			if newPayment.Metadata == nil {
				newPayment.Metadata = make(map[string]interface{})
			}
			newPayment.Metadata["reconciliation_required"] = true
			newPayment.Metadata["last_init_error"] = err.Error()
			persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			updateErr := uc.paymentRepo.Update(persistCtx, newPayment)
			cancel()
			if updateErr != nil {
				return nil, fmt.Errorf("installment payment initiation outcome uncertain (reconciliation required; persist metadata failed: %v): %w", updateErr, err)
			}
			return nil, fmt.Errorf("installment payment initiation outcome uncertain (reconciliation required): %w", err)
		}
		_ = newPayment.MarkFailed(err.Error())
		persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		updateErr := uc.paymentRepo.Update(persistCtx, newPayment)
		cancel()
		if updateErr != nil {
			return nil, fmt.Errorf("initiate installment payment with provider (persist failed status error: %v): %w", updateErr, err)
		}
		return nil, fmt.Errorf("initiate installment payment with provider: %w", err)
	}

	if providerResp.ProviderRef != "" {
		ref := providerResp.ProviderRef
		newPayment.ProviderRef = &ref
	}
	if providerResp.Metadata != nil {
		for k, v := range entity.SanitizePersistedClientMetadata(providerResp.Metadata) {
			newPayment.Metadata[k] = v
		}
	}

	if providerResp.Status == entity.PaymentStatusSuccess {
		if err := newPayment.MarkSuccess(providerResp.ProviderRef); err != nil {
			return nil, fmt.Errorf("mark payment as success: %w", err)
		}
	} else {
		if err := newPayment.MarkProcessing(); err != nil {
			return nil, fmt.Errorf("mark payment as processing: %w", err)
		}
	}

	if err := uc.paymentRepo.Update(ctx, newPayment); err != nil {
		return nil, fmt.Errorf("update payment: %w", err)
	}

	settled := false
	if providerResp.Status == entity.PaymentStatusSuccess && uc.processInstallmentUC != nil {
		if err := uc.processInstallmentUC.Execute(ctx, ProcessPaymentRequest{
			OrderID:     req.OrderID,
			TrancheNum:  targetInst.TrancheNumber,
			PaymentRef:  providerResp.ProviderRef,
			AmountCents: targetInst.AmountCents,
			ShopID:      req.ShopID,
			PaymentID:   newPayment.ID.String(),
			Provider:    string(req.Provider),
			Currency:    string(newPayment.Currency),
		}); err != nil {
			return nil, fmt.Errorf("settle confirmed installment payment: %w", err)
		}
		settled = true
	}

	var expiresAt int64
	if newPayment.ExpiresAt != nil {
		expiresAt = newPayment.ExpiresAt.Unix()
	} else {
		expiresAt = time.Now().Add(30 * time.Minute).Unix()
	}

	return &InitiateInstallmentPaymentResponse{
		PaymentID:   newPayment.ID.String(),
		ProviderRef: providerResp.ProviderRef,
		Status:      newPayment.Status,
		USSDCode:    providerResp.USSDCode,
		RedirectURL: providerResp.RedirectURL,
		ExpiresAt:   expiresAt,
		Settled:     settled,
		Metadata:    newPayment.Metadata,
	}, nil
}
