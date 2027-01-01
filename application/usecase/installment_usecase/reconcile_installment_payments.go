package installmentusecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"Goshop/domain/repository"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	"github.com/google/uuid"
)

// ReconcileSummary résume le résultat d'une passe de réconciliation des paiements de tranches.
type ReconcileSummary struct {
	Checked    int
	Reconciled int
	Failed     int
	Errors     []error
}

// ReconcileInstallmentPaymentsUsecase réconcilie les paiements de tranches réussis mais non alloués.
type ReconcileInstallmentPaymentsUsecase struct {
	reconciler      repository.InstallmentPaymentReconciliationReader
	installmentRepo repository.OrderInstallmentRepository
	processor       InstallmentPaymentExecutor
}

// NewReconcileInstallmentPaymentsUsecase crée une nouvelle instance du usecase de réconciliation.
func NewReconcileInstallmentPaymentsUsecase(
	reconciler repository.InstallmentPaymentReconciliationReader,
	installmentRepo repository.OrderInstallmentRepository,
	processor InstallmentPaymentExecutor,
) *ReconcileInstallmentPaymentsUsecase {
	return &ReconcileInstallmentPaymentsUsecase{
		reconciler:      reconciler,
		installmentRepo: installmentRepo,
		processor:       processor,
	}
}

// Execute charge les paiements réussis non alloués et tente de régler chaque tranche correspondante.
func (uc *ReconcileInstallmentPaymentsUsecase) Execute(ctx context.Context, limit int) (*ReconcileSummary, error) {
	if uc.reconciler == nil {
		return nil, errors.New("reconciliation reader is required")
	}
	if uc.processor == nil {
		return nil, errors.New("installment payment processor is required")
	}

	pageSize := limit
	if pageSize <= 0 {
		pageSize = 50
	}
	const maxReconcilePages = 20

	summary := &ReconcileSummary{}
	processPayment := func(p *entity.Payment) {
		if p == nil {
			return
		}
		summary.Checked++

		paymentCtx := ctx
		if p.ShopID != uuid.Nil {
			existingShop, err := tenant.FromContext(ctx)
			if err != nil || existingShop == nil || existingShop.ID != p.ShopID {
				paymentCtx = tenant.WithTenant(ctx, &entity.Shop{ID: p.ShopID})
			}
		}

		trancheNum := 0
		if p.Metadata != nil {
			if raw, ok := p.Metadata["tranche_num"]; ok {
				switch v := raw.(type) {
				case int:
					trancheNum = v
				case int64:
					trancheNum = int(v)
				case int32:
					trancheNum = int(v)
				case float64:
					trancheNum = int(v)
				}
			}
		}

		if trancheNum < 1 && uc.installmentRepo != nil && p.ReferenceID != nil && strings.TrimSpace(*p.ReferenceID) != "" {
			installments, err := uc.installmentRepo.GetByOrderID(paymentCtx, p.OrderID.String())
			if err != nil {
				summary.Failed++
				summary.Errors = append(summary.Errors, fmt.Errorf("payment %s: load installments for order %s: %w", p.ID.String(), p.OrderID.String(), err))
				return
			}
			refID := strings.TrimSpace(*p.ReferenceID)
			for _, inst := range installments {
				if inst != nil && strings.TrimSpace(inst.ID) == refID {
					trancheNum = inst.TrancheNumber
					break
				}
			}
		}

		if trancheNum < 1 {
			summary.Failed++
			summary.Errors = append(summary.Errors, fmt.Errorf("payment %s: unable to resolve tranche number for order %s", p.ID.String(), p.OrderID.String()))
			return
		}

		ref := ""
		if p.ProviderRef != nil {
			ref = strings.TrimSpace(*p.ProviderRef)
		}

		err := uc.processor.Execute(paymentCtx, ProcessPaymentRequest{
			ShopID:      p.ShopID.String(),
			OrderID:     p.OrderID.String(),
			TrancheNum:  trancheNum,
			PaymentID:   p.ID.String(),
			Provider:    string(p.Provider),
			PaymentRef:  ref,
			AmountCents: p.AmountCents,
			Currency:    string(p.Currency),
		})
		if err != nil {
			summary.Failed++
			summary.Errors = append(summary.Errors, fmt.Errorf("payment %s (order %s tranche %d): %w", p.ID.String(), p.OrderID.String(), trancheNum, err))
			return
		}
		summary.Reconciled++
	}

	if paginated, ok := uc.reconciler.(repository.InstallmentPaymentReconciliationPaginatedReader); ok {
		var afterCreatedAt time.Time
		afterID := ""
		for page := 0; page < maxReconcilePages; page++ {
			payments, err := paginated.FindUnallocatedSucceededPaymentsAfter(ctx, afterCreatedAt, afterID, pageSize)
			if err != nil {
				return summary, fmt.Errorf("find unallocated succeeded payments: %w", err)
			}
			if len(payments) == 0 {
				break
			}
			for _, p := range payments {
				processPayment(p)
			}
			last := payments[len(payments)-1]
			if last != nil {
				afterCreatedAt = last.CreatedAt
				afterID = last.ID.String()
			}
			if len(payments) < pageSize {
				break
			}
		}
		return summary, nil
	}

	payments, err := uc.reconciler.FindUnallocatedSucceededPayments(ctx, pageSize)
	if err != nil {
		return nil, fmt.Errorf("find unallocated succeeded payments: %w", err)
	}
	for _, p := range payments {
		processPayment(p)
	}

	return summary, nil
}

