package authusecase

import (
	"context"
	"errors"
	"time"

	"Goshop/config/setupLogging"
	authentity "Goshop/domain/auth_entity"
	"Goshop/domain/repository"
	authrepository "Goshop/domain/repository/auth_repository"
	"Goshop/interfaces/utils"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rs/zerolog"
)

type RefreshUsecase struct {
	repo               authrepository.RefreshSessionRepository
	sessionRepo        repository.UserSessionRepository
	txManager          repository.TxManager
	uow                repository.UnitOfWork
	validateToken      func(string) (jwt.MapClaims, error)
	generateAccess     func(string, string) (string, error)
	generateRefresh    func(string, string, string) (string, error)
	now                func() time.Time
	newJTI             func() string
	refreshExpiryDelta time.Duration
	logger             *setupLogging.Logger
}

func NewRefreshUsecase(
	repo authrepository.RefreshSessionRepository,
	sessionRepo repository.UserSessionRepository,
	txManager repository.TxManager,
	validateToken func(string) (jwt.MapClaims, error),
	generateAccess func(string, string) (string, error),
	generateRefresh func(string, string, string) (string, error),
	now func() time.Time,
	newJTI func() string,
	refreshExpiry time.Duration,
) *RefreshUsecase {
	return &RefreshUsecase{
		repo:               repo,
		sessionRepo:        sessionRepo,
		txManager:          txManager,
		validateToken:      validateToken,
		generateAccess:     generateAccess,
		generateRefresh:    generateRefresh,
		now:                now,
		newJTI:             newJTI,
		refreshExpiryDelta: refreshExpiry,
	}
}

func (uc *RefreshUsecase) WithUnitOfWork(uow repository.UnitOfWork) *RefreshUsecase {
	uc.uow = uow
	return uc
}

func (uc *RefreshUsecase) Execute(ctx context.Context, oldRefreshToken string) (string, string, error) {
	start := time.Now()
	logger := zerolog.Ctx(ctx)

	claims, err := uc.validateToken(oldRefreshToken)
	if err != nil {
		return "", "", utils.ErrRefreshTokenInvalid
	}

	t, ok := claims["type"].(string)
	if !ok || t != "refresh" {
		return "", "", utils.ErrTokenTypeInvalid
	}

	sub, ok := claims["sub"].(string)
	if !ok || sub == "" {
		return "", "", utils.ErrInvalidPayload
	}

	jti, ok := claims["jti"].(string)
	if !ok || jti == "" {
		return "", "", utils.ErrTokenJTIInvalid
	}

	role, ok := claims["role"].(string)
	if !ok || role == "" {
		role = "merchant"
	}

	session, err := uc.repo.FindByID(jti)
	if err != nil {
		return "", "", utils.ErrRefreshTokenNotFound
	}

	now := uc.now()

	if session.Revoked {
		return "", "", utils.ErrRefreshTokenRevoked
	}
	if session.ExpiresAt.Before(now) {
		return "", "", utils.ErrRefreshTokenExpired
	}
	if session.UserID != sub {
		return "", "", errors.New("refresh token subject mismatch")
	}

	// 🆕 PR-B : Générer les tokens AVANT la transaction
	newJti := uc.newJTI()
	access, err := uc.generateAccess(sub, role)
	if err != nil {
		logger.Error().Err(err).Msg("Failed to generate access token")
		return "", "", utils.ErrInternalServer
	}

	refresh, err := uc.generateRefresh(sub, newJti, role)
	if err != nil {
		logger.Error().Err(err).Msg("Failed to generate refresh token")
		return "", "", utils.ErrInternalServer
	}

	expiresAt := now.Add(uc.refreshExpiryDelta)
	newSession := &authentity.RefreshSession{
		ID:        newJti,
		UserID:    sub,
		ExpiresAt: expiresAt,
		Revoked:   false,
		CreatedAt: now,
	}

	if uc.uow != nil {
		if ctxRepo, ok := uc.repo.(authrepository.RefreshSessionContextRepository); ok {
			if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
				if revokeErr := ctxRepo.RevokeContext(txCtx, jti); revokeErr != nil {
					return revokeErr
				}
				return ctxRepo.CreateContext(txCtx, newSession)
			}); err != nil {
				return "", "", err
			}
			return access, refresh, nil
		}
	}

	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		logger.Error().Err(err).Msg("Failed to begin refresh rotation transaction")
		return "", "", utils.ErrInternalServer
	}

	var txErr error
	defer func() {
		if txErr != nil && tx != nil {
			_ = tx.Rollback()
		}
	}()

	repoTx := uc.repo.WithTX(tx)

	if err = repoTx.Revoke(jti); err != nil {
		txErr = err
		logger.Error().Err(err).Msg("Failed to revoke refresh token")
		return "", "", utils.ErrInternalServer
	}

	if err = repoTx.Create(newSession); err != nil {
		txErr = err
		logger.Error().Err(err).Msg("Failed to create new refresh session")
		return "", "", utils.ErrInternalServer
	}

	if err = tx.Commit(); err != nil {
		txErr = err
		logger.Error().Err(err).Msg("Failed to commit refresh rotation")
		return "", "", utils.ErrInternalServer
	}

	logger.Info().
		Str("old_jti", maskJTI(jti)).
		Str("new_jti", maskJTI(newJti)).
		Dur("duration_ms", time.Since(start)).
		Msg("Token refresh completed successfully")

	return access, refresh, nil
}

func maskUserID(userID string) string {
	if len(userID) <= 8 {
		return userID
	}
	return userID[:4] + "..." + userID[len(userID)-4:]
}

func maskJTI(jti string) string {
	if len(jti) <= 8 {
		return jti
	}
	return jti[:4] + "..." + jti[len(jti)-4:]
}
