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
	required:="read"
	if purpose=="manage_grants" { required="grant_manager" }
	tx,err:=r.db.BeginTx(ctx,nil)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	defer func(){ _=tx.Rollback() }()
	var sid,factor uuid.UUID
	err=tx.QueryRowContext(ctx,`SELECT refund_financial_live_actor($1,$2,$3,$4,$5)`,shop,actor.UserID.String(),actor.SessionID,actor.TokenDigest,required).Scan(&sid)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	var encrypted,capability string
	var revision,lastStep int64
	var enabled bool
	var enabledAt,legacyLock,legacyUsed,lockedUntil sql.NullTime
	var legacyCode sql.NullString
	err=tx.QueryRowContext(ctx,`SELECT f.id,f.secret_encrypted,f.is_enabled,f.enabled_at,f.locked_until,
		f.last_used_code,f.last_used_at,g.capability,g.revision
		FROM user_2fa f JOIN refund_financial_review_grants g ON g.user_id=f.user_id AND g.shop_id=$2
		WHERE f.user_id=$1 FOR UPDATE OF f`,actor.UserID.String(),shop).Scan(&factor,&encrypted,&enabled,&enabledAt,&legacyLock,&legacyCode,&legacyUsed,&capability,&revision)
	if errors.Is(err,sql.ErrNoRows) { return nil,denied }
	if err!=nil { return nil,refundFinancialReviewError(err) }
	if !enabled || !enabledAt.Valid || encrypted=="" { return nil,denied }
	_,err=tx.ExecContext(ctx,`INSERT INTO refund_financial_totp_state(user_id) VALUES($1) ON CONFLICT DO NOTHING`,actor.UserID.String())
	if err!=nil { return nil,refundFinancialReviewError(err) }
	var failures int
	err=tx.QueryRowContext(ctx,`SELECT last_step,failed_attempts,locked_until FROM refund_financial_totp_state WHERE user_id=$1 FOR UPDATE`,actor.UserID.String()).Scan(&lastStep,&failures,&lockedUntil)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	var now time.Time
	err=tx.QueryRowContext(ctx,`SELECT clock_timestamp()`).Scan(&now)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	if (legacyLock.Valid && now.Before(legacyLock.Time)) || (lockedUntil.Valid && now.Before(lockedUntil.Time)) { return nil,denied }
	if lockedUntil.Valid { failures=0 }
	secret,err:=cryptoinfra.Decrypt(encrypted)
	if err!=nil { return nil,errors.New("financial 2FA configuration unavailable") }
	step,err:=financialTOTPStep(secret,code,now)
	if err!=nil { return nil,err }
	if step>=0 && (step<=lastStep || (legacyCode.Valid && legacyCode.String==code && legacyUsed.Valid && now.Sub(legacyUsed.Time)<90*time.Second)) { return nil,denied }
	if step<0 {
		failures++
		var until interface{}
		if failures>=entity.MaxFailedAttempts { failures=entity.MaxFailedAttempts; until=now.Add(entity.LockoutDuration) }
		_,err=tx.ExecContext(ctx,`UPDATE refund_financial_totp_state SET failed_attempts=$2,locked_until=$3 WHERE user_id=$1`,actor.UserID.String(),failures,until)
		if err!=nil { return nil,refundFinancialReviewError(err) }
		if err=tx.Commit();err!=nil { return nil,refundFinancialReviewError(err) }
		return nil,denied
	}
	var raw [32]byte
	if _,err=rand.Read(raw[:]);err!=nil { return nil,err }
	token:=hex.EncodeToString(raw[:])
	_,err=tx.ExecContext(ctx,`UPDATE refund_financial_totp_state SET last_step=$2,failed_attempts=0,locked_until=NULL WHERE user_id=$1`,actor.UserID.String(),step)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	expires:=now.Add(2*time.Minute)
	_,err=tx.ExecContext(ctx,`INSERT INTO refund_financial_stepups(shop_id,actor_id,session_record_id,purpose,capability,grant_revision,
		factor_id,factor_enabled_at,factor_fingerprint,totp_step,proof_sha256,issued_at,expires_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,shop,actor.UserID.String(),sid,purpose,capability,revision,
		factor,enabledAt.Time,entity.HashToken(encrypted),step,entity.HashToken(token),now,expires)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	if err=tx.Commit();err!=nil { return nil,refundFinancialReviewError(err) }
	return &entity.RefundFinancialStepUp{Token:token,Purpose:purpose,ExpiresAt:expires},nil
}

func (r *RefundFinancialReviewPostgres) LoadRefundFinancialGrant(ctx context.Context,shop,target uuid.UUID,actor entity.RefundFinancialReviewActor) (*entity.RefundFinancialGrantStatus,error) {
	tx,err:=r.db.BeginTx(ctx,nil)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	defer func(){ _=tx.Rollback() }()
	var proof uuid.UUID
	err=tx.QueryRowContext(ctx,`SELECT authorize_refund_financial_review($1,$2,$3,$4,$5,'grant_manager')`,shop,actor.UserID.String(),actor.SessionID,actor.TokenDigest,actor.StepUpDigest).Scan(&proof)
	if err!=nil { return nil,refundFinancialReviewError(err) }
	x:=entity.RefundFinancialGrantStatus{ShopID:shop,UserID:target}
	err=tx.QueryRowContext(ctx,`SELECT capability,enabled,revision FROM refund_financial_review_grants WHERE shop_id=$1 AND user_id=$2`,shop,target.String()).Scan(&x.Capability,&x.Enabled,&x.Revision)
	if err!=nil && !errors.Is(err,sql.ErrNoRows) { return nil,refundFinancialReviewError(err) }
	if err=tx.Commit();err!=nil { return nil,refundFinancialReviewError(err) }
	return &x,nil
}

func (r *RefundFinancialReviewPostgres) ChangeRefundFinancialGrant(ctx context.Context,shop,target uuid.UUID,actor entity.RefundFinancialReviewActor,input entity.RefundFinancialGrantInput) (int64,error) {
	if !input.Valid() { return 0,repository.ErrRefundFinancialReviewConflict }
	var revision int64
	err:=r.db.QueryRowContext(ctx,`SELECT change_refund_financial_grant($1,$2,$3,$4,$5,$6,$7,$8,$9)`,shop,actor.UserID.String(),actor.SessionID,actor.TokenDigest,actor.StepUpDigest,target.String(),input.Capability,*input.Enabled,*input.ExpectedRevision).Scan(&revision)
	if err!=nil { return 0,refundFinancialReviewError(err) }
	return revision,nil
}
