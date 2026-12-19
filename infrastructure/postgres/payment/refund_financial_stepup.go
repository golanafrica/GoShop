package payment

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	cryptoinfra "Goshop/infrastructure/crypto"

	"github.com/google/uuid"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// Authenticate the exact presented code against the DB clock, accepting
// the current or immediately preceding counter only. No future counters.
func financialTOTPStep(secret,code string,now time.Time) (int64,error) {
	step:=now.Unix()/30
	matched:=int64(-1)
	for _,candidate:=range []int64{step,step-1} {
		expected,err:=totp.GenerateCodeCustom(secret,time.Unix(candidate*30,0).UTC(),
			totp.ValidateOpts{Period:30,Skew:0,Digits:otp.DigitsSix,Algorithm:otp.AlgorithmSHA1})
		if err!=nil { return -1,errors.New("financial 2FA configuration unavailable") }
		if subtle.ConstantTimeCompare([]byte(code),[]byte(expected))==1 {
			if matched>=0 { return -1,nil }
			matched=candidate
		}
	}
	return matched,nil
}

func (r *RefundFinancialReviewPostgres) IssueRefundFinancialStepUp(ctx context.Context,shop uuid.UUID,actor entity.RefundFinancialReviewActor,purpose,code string) (*entity.RefundFinancialStepUp,error) {
	denied:=repository.ErrRefundFinancialReviewForbidden
	if shop==uuid.Nil || !actor.Valid() || !entity.ValidRefundFinancialStepUpPurpose(purpose) || !entity.ValidRefundFinancialTOTPCode(code) { return nil,denied }
	tx,err:=r.db.BeginTx(ctx,nil)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	defer func(){ _=tx.Rollback() }()
	var encrypted string
	var lastStep int64
	var legacyUsed sql.NullTime
	var legacyCode sql.NullString
	var now time.Time
	err=tx.QueryRowContext(ctx,`SELECT secret_encrypted,last_used_code,last_used_at,last_step,observed_at
		FROM public.prepare_refund_financial_totp($1,$2,$3,$4,$5)`,
		shop,actor.UserID.String(),actor.SessionID,actor.TokenDigest,purpose).Scan(&encrypted,&legacyCode,&legacyUsed,&lastStep,&now)
	if errors.Is(err,sql.ErrNoRows) { return nil,denied }
	if err!=nil { return nil,refundFinancialReviewError(err) }
	secret,err:=cryptoinfra.Decrypt(encrypted)
	if err!=nil { return nil,errors.New("financial 2FA configuration unavailable") }
	step,err:=financialTOTPStep(secret,code,now)
	if err!=nil { return nil,err }
	if step>=0 && (step<=lastStep || (legacyCode.Valid && legacyCode.String==code && legacyUsed.Valid && now.Sub(legacyUsed.Time)<90*time.Second)) { return nil,denied }
	if step<0 {
		_,err=tx.ExecContext(ctx,`SELECT public.record_refund_financial_totp_failure($1,$2,$3,$4,$5)`,
			shop,actor.UserID.String(),actor.SessionID,actor.TokenDigest,purpose)
		if err!=nil { return nil,refundFinancialReviewError(err) }
		if err=tx.Commit();err!=nil { return nil,refundFinancialReviewError(err) }
		return nil,denied
	}
	var raw [32]byte
	if _,err=rand.Read(raw[:]);err!=nil { return nil,err }
	token:=hex.EncodeToString(raw[:])
	var expires time.Time
	err=tx.QueryRowContext(ctx,`SELECT public.record_refund_financial_totp_success($1,$2,$3,$4,$5,$6,$7)`,
		shop,actor.UserID.String(),actor.SessionID,actor.TokenDigest,purpose,step,entity.HashToken(token)).Scan(&expires)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	if err=tx.Commit();err!=nil { return nil,refundFinancialReviewError(err) }
	return &entity.RefundFinancialStepUp{Token:token,Purpose:purpose,ExpiresAt:expires},nil
}

func (r *RefundFinancialReviewPostgres) LoadRefundFinancialGrant(ctx context.Context,shop,target uuid.UUID,actor entity.RefundFinancialReviewActor) (*entity.RefundFinancialGrantStatus,error) {
	tx,err:=r.db.BeginTx(ctx,nil)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	defer func(){ _=tx.Rollback() }()
	var proof uuid.UUID
	err=tx.QueryRowContext(ctx,`SELECT public.authorize_refund_financial_review($1,$2,$3,$4,$5,'grant_manager')`,shop,actor.UserID.String(),actor.SessionID,actor.TokenDigest,actor.StepUpDigest).Scan(&proof)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	x:=entity.RefundFinancialGrantStatus{ShopID:shop,UserID:target}
	err=tx.QueryRowContext(ctx,`SELECT capability,enabled,revision FROM public.refund_financial_review_grants WHERE shop_id=$1 AND user_id=$2`,shop,target.String()).Scan(&x.Capability,&x.Enabled,&x.Revision)
	if err!=nil && !errors.Is(err,sql.ErrNoRows) { return nil,refundFinancialReviewError(err) }
	if err=tx.Commit();err!=nil { return nil,refundFinancialReviewError(err) }
	return &x,nil
}

func (r *RefundFinancialReviewPostgres) ChangeRefundFinancialGrant(ctx context.Context,shop,target uuid.UUID,actor entity.RefundFinancialReviewActor,input entity.RefundFinancialGrantInput) (int64,error) {
	if !input.Valid() { return 0,repository.ErrRefundFinancialReviewConflict }
	var revision int64
	err:=r.db.QueryRowContext(ctx,`SELECT public.change_refund_financial_grant($1,$2,$3,$4,$5,$6,$7,$8,$9)`,shop,actor.UserID.String(),actor.SessionID,actor.TokenDigest,actor.StepUpDigest,target.String(),input.Capability,*input.Enabled,*input.ExpectedRevision).Scan(&revision)
	if err!=nil { return 0,refundFinancialReviewError(err) }
	return revision,nil
}
