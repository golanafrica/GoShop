package paymentusecase

import (
	"context"
	"fmt"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

// InspectRefundTreasuryStatement is internal and read-only. No provider
// statement adapter is implemented. Never hold a financial DB lock while
// reading an external service. Re-read current facts afterwards; a change
// invalidates the diagnostic, not the durable uncertainty fence.
func (uc *RefundPaymentUsecase) InspectRefundTreasuryStatement(ctx context.Context,paymentID,refundID,claimID uuid.UUID,reader repository.RefundTreasuryStatementReader) (*entity.RefundTreasuryStatementReview,error) {
	shop,err:=tenant.FromContext(ctx)
	if err!=nil { return nil,fmt.Errorf("multi-tenant: %w",err) }
	repo,ok:=uc.paymentRepo.(repository.RefundTreasuryReadinessRepository)
	if !ok || paymentID==uuid.Nil || refundID==uuid.Nil || claimID==uuid.Nil { return nil,repository.ErrRefundTreasuryReadinessReview }
	load:=func() (*entity.RefundSettlementReadiness,error) {
		x,err:=repo.LoadRefundSettlementReadiness(ctx,paymentID,refundID,claimID)
		if err!=nil { return nil,err }
		if x==nil || !x.Safe() || x.PaymentID!=paymentID || x.RefundID!=refundID || x.ClaimID!=claimID || x.ShopID!=shop.ID { return nil,repository.ErrRefundTreasuryReadinessReview }
		return x,nil
	}
	before,err:=load()
	if err!=nil { return nil,err }
	started:=time.Now().UTC()
	q,canRead:=before.StatementQuery()
	if !canRead || reader==nil {
		result:=before.CompareStatement(nil,started,time.Now().UTC())
		return &result,nil
	}
	statement,readErr:=reader.ReadRefundTreasuryStatement(ctx,q)
	if ctx.Err()!=nil { return nil,ctx.Err() }
	after,err:=load()
	if err!=nil { return nil,err }
	if *after!=*before {
		return &entity.RefundTreasuryStatementReview{Local:*after,Status:"local_evidence_changed_review_required"},nil
	}
	if readErr!=nil { statement=nil }
	result:=after.CompareStatement(statement,started,time.Now().UTC())
	return &result,nil
}
