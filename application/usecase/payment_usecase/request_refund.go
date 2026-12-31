package paymentusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	
	paymentdto "Goshop/application/dto/payment_dto"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

// Execute records an unsubmitted refund intent for trusted internal callers.
// HTTP callers must use ExecuteByOwner. A future settlement worker
// must validate funding allocation and provider evidence before dispatch
// or finalization. Never treat the existence of an intent as refunded money.
func (uc *RefundPaymentUsecase) Execute(ctx context.Context, req *paymentdto.RefundPaymentRequest) (*paymentdto.PaymentResponse, error) {
	return uc.executeRefundRequest(ctx, req, nil)
}

// ExecuteByOwner authorizes creation and replay against the current active
// shop owner under a lock held until the request transaction ends.
func (uc *RefundPaymentUsecase) ExecuteByOwner(ctx context.Context, req *paymentdto.RefundPaymentRequest, ownerID uuid.UUID) (*paymentdto.PaymentResponse, error) {
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	return uc.executeRefundRequest(ctx, req, &ownerID)
}

func (uc *RefundPaymentUsecase) executeRefundRequest(ctx context.Context, req *paymentdto.RefundPaymentRequest, ownerID *uuid.UUID) (resp *paymentdto.PaymentResponse, err error) {
	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if req == nil {
		return nil, fmt.Errorf("invalid request")
	}
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("invalid request: %w", err)
	}
	paymentID, err := uuid.Parse(req.PaymentID)
	if err != nil {
		return nil, fmt.Errorf("invalid payment_id: %w", err)
	}
	if uc.uow != nil {
		var result *paymentdto.PaymentResponse
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			if ownerID != nil {
				authorizer, ok := uc.paymentRepo.(repository.RefundRequestOwnerAuthorizer)
				if !ok {
					return fmt.Errorf("refund request owner authorization unavailable")
				}
				if err := authorizer.LockRefundRequestOwner(txCtx, *ownerID); err != nil {
					return err
				}
			}
			p, err := uc.paymentRepo.FindByID(txCtx, paymentID)
			if err != nil {
				return fmt.Errorf("payment lookup: %w", err)
			}
			if p == nil || p.ShopID != shop.ID {
				return repository.ErrPaymentNotFound
			}
			if uc.orderRepo != nil && p.OrderID != uuid.Nil {
				if locker, ok := uc.orderRepo.(repository.OrderLockingReader); ok {
					if _, err := locker.FindByIDForUpdate(txCtx, p.OrderID.String()); err != nil {
						return err
					}
				}
			}

			replay := func(existing *entity.PaymentRefund) error {
				if existing == nil || existing.Status != entity.PaymentRefundRequested ||
					existing.PaymentID != paymentID || existing.ShopID != shop.ID ||
					existing.RequestedFull != (req.AmountCents == 0) ||
					(req.AmountCents > 0 && existing.AmountCents != req.AmountCents) ||
					existing.Reason != req.Reason {
					return repository.ErrRefundRequestConflict
				}
				result = refundRequestResponse(p, existing)
				return nil
			}

			existing, err := uc.paymentRepo.FindPaymentRefundByIdempotency(txCtx, shop.ID, req.IdempotencyKey)
			if err != nil {
				return fmt.Errorf("lookup refund request: %w", err)
			}
			if existing != nil {
				return replay(existing)
			}

			if (p.Status != entity.PaymentStatusSuccess && p.Status != entity.PaymentStatusPartiallyRefunded) ||
				p.RefundedAmountCents < 0 || p.RefundedAmountCents >= p.AmountCents {
				return repository.ErrRefundRequestConflict
			}
			if p.Provider == entity.ProviderMock {
				return fmt.Errorf("%w: mock payments are not eligible for refunds", repository.ErrRefundRequestConflict)
			}
			if p.Metadata != nil {
				if seedVal, exists := p.Metadata["seed_fallback"]; exists {
					isFalse := false
					switch v := seedVal.(type) {
					case bool:
						isFalse = !v
					case string:
						isFalse = strings.EqualFold(strings.TrimSpace(v), "false")
					}
					if !isFalse {
						return fmt.Errorf("%w: seed_fallback payments are not eligible for refunds", repository.ErrRefundRequestConflict)
					}
				}
			}
			if strings.TrimSpace(string(p.Provider)) == "" || p.ProviderRef == nil || strings.TrimSpace(*p.ProviderRef) == "" {
				return fmt.Errorf("%w: payment provider and provider_ref are required for refunds", repository.ErrRefundRequestConflict)
			}
			amount := req.AmountCents
			if amount == 0 {
				amount = p.AmountCents - p.RefundedAmountCents
			}
			if amount <= 0 || amount > p.AmountCents-p.RefundedAmountCents {
				return repository.ErrRefundRequestConflict
			}
			row := &entity.PaymentRefund{
				ID:             uuid.New(),
				PaymentID:      paymentID,
				ShopID:         shop.ID,
				AmountCents:    amount,
				Status:         entity.PaymentRefundRequested,
				Reason:         req.Reason,
				IdempotencyKey: req.IdempotencyKey,
				RequestedFull:  req.AmountCents == 0,
			}
			if err := uc.paymentRepo.CreatePaymentRefund(txCtx, row); err != nil {
				if !errors.Is(err, repository.ErrRefundRequestConflict) {
					return fmt.Errorf("create refund request: %w", err)
				}
				winner, lookupErr := uc.paymentRepo.FindPaymentRefundByIdempotency(txCtx, shop.ID, req.IdempotencyKey)
				if lookupErr != nil {
					return fmt.Errorf("lookup concurrent refund request: %w", lookupErr)
				}
				return replay(winner)
			}
			result = refundRequestResponse(p, row)
			return nil
		}); err != nil {
			return nil, err
		}
		return result, nil
	}
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin refund request: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			resp = nil
			err = errors.Join(err, fmt.Errorf("rollback refund request: %w", rbErr))
		}
	}()
	txRepo := uc.paymentRepo.WithTX(tx)
	if ownerID != nil {
		authorizer, ok := txRepo.(repository.RefundRequestOwnerAuthorizer)
		if !ok {
			return nil, fmt.Errorf("refund request owner authorization unavailable")
		}
		if err := authorizer.LockRefundRequestOwner(ctx, *ownerID); err != nil {
			return nil, err
		}
	}
	p, err := txRepo.FindByID(ctx, paymentID)
	if err != nil {
		return nil, fmt.Errorf("payment lookup: %w", err)
	}
	if p == nil || p.ShopID != shop.ID {
		return nil, repository.ErrPaymentNotFound
	}
	if uc.orderRepo != nil && p.OrderID != uuid.Nil {
		orderRepoTx := uc.orderRepo.WithTX(tx)
		if locker, ok := orderRepoTx.(repository.OrderLockingReader); ok {
			if _, err := locker.FindByIDForUpdate(ctx, p.OrderID.String()); err != nil {
				return nil, err
			}
		}
	}

	replay := func(existing *entity.PaymentRefund) (*paymentdto.PaymentResponse, error) {
		// Do not reinterpret historical completed/pending rows or silently
		// change the amount/reason of the original intent.
		if existing == nil || existing.Status != entity.PaymentRefundRequested ||
			existing.PaymentID != paymentID || existing.ShopID != shop.ID ||
			existing.RequestedFull != (req.AmountCents == 0) ||
			(req.AmountCents > 0 && existing.AmountCents != req.AmountCents) ||
			existing.Reason != req.Reason {
			return nil, repository.ErrRefundRequestConflict
		}
		return refundRequestResponse(p, existing), nil
	}

	existing, err := txRepo.FindPaymentRefundByIdempotency(ctx, shop.ID, req.IdempotencyKey)
	if err != nil {
		return nil, fmt.Errorf("lookup refund request: %w", err)
	}
	if existing != nil {
		return replay(existing)
	}

	if (p.Status != entity.PaymentStatusSuccess && p.Status != entity.PaymentStatusPartiallyRefunded) ||
		p.RefundedAmountCents < 0 || p.RefundedAmountCents >= p.AmountCents {
		return nil, repository.ErrRefundRequestConflict
	}
		if p.Provider == entity.ProviderMock {
		return nil, fmt.Errorf("%w: mock payments are not eligible for refunds", repository.ErrRefundRequestConflict)
	}
	if p.Metadata != nil {
		if seedVal, exists := p.Metadata["seed_fallback"]; exists {
			isFalse := false
			switch v := seedVal.(type) {
			case bool:
				isFalse = !v
			case string:
				isFalse = strings.EqualFold(strings.TrimSpace(v), "false")
			}
			if !isFalse {
				return nil, fmt.Errorf("%w: seed_fallback payments are not eligible for refunds", repository.ErrRefundRequestConflict)
			}
		}
	}
	if strings.TrimSpace(string(p.Provider)) == "" || p.ProviderRef == nil || strings.TrimSpace(*p.ProviderRef) == "" {
		return nil, fmt.Errorf("%w: payment provider and provider_ref are required for refunds", repository.ErrRefundRequestConflict)
	}
amount := req.AmountCents
	if amount == 0 {
		amount = p.AmountCents - p.RefundedAmountCents
	}
	if amount <= 0 || amount > p.AmountCents-p.RefundedAmountCents {
		return nil, repository.ErrRefundRequestConflict
	}
	row := &entity.PaymentRefund{
		ID: uuid.New(),
		PaymentID: paymentID,
		ShopID: shop.ID,
		AmountCents: amount,
		Status: entity.PaymentRefundRequested,
		Reason: req.Reason,
		IdempotencyKey: req.IdempotencyKey,
		RequestedFull: req.AmountCents == 0,
	}
	if err := txRepo.CreatePaymentRefund(ctx, row); err != nil {
		if !errors.Is(err, repository.ErrRefundRequestConflict) {
			return nil, fmt.Errorf("create refund request: %w", err)
		}
		// A concurrent winner can be visible in this READ COMMITTED
		// transaction after ON CONFLICT DO NOTHING. No provider call occurs.
		winner, lookupErr := txRepo.FindPaymentRefundByIdempotency(ctx, shop.ID, req.IdempotencyKey)
		if lookupErr != nil {
			return nil, fmt.Errorf("lookup concurrent refund request: %w", lookupErr)
		}
		return replay(winner)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund request: %w", err)
	}
	return refundRequestResponse(p, row), nil
}

func refundRequestResponse(p *entity.Payment, row *entity.PaymentRefund) *paymentdto.PaymentResponse {
	resp := mapPaymentToResponse(p)
	resp.RefundRequestID = row.ID.String()
	resp.RefundRequestStatus = row.Status
	resp.RefundRequestAmountCents = row.AmountCents
	resp.RefundFundingStatus = row.FundingStatus
	resp.RefundProtectedEscrowCents = row.ProtectedEscrowCents
	return resp
}
