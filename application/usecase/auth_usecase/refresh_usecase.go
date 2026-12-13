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

func (uc *RefreshUsecase) Execute(ctx context.Context, oldRefreshToken string) (string, string, error) {
	start := time.Now()
	logger := zerolog.Ctx(ctx)

	logger.Info().
		Str("operation", "execute").
		Int("token_length", len(oldRefreshToken)).
		Msg("Starting refresh token process")

	claims, err := uc.validateToken(oldRefreshToken)
	if err != nil {
		logger.Warn().Err(err).Msg("Refresh token validation failed")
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

	// 🆕 PR-136 : Rotation atomique
	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		logger.Error().Err(err).Msg("Failed to begin refresh rotation transaction")
		return "", "", utils.ErrInternalServer
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	repoTx := uc.repo.WithTX(tx)

	if err = repoTx.Revoke(jti); err != nil {
		logger.Error().Err(err).Msg("Failed to revoke refresh token")
		return "", "", utils.ErrInternalServer
	}

	newJti := uc.newJTI()
	expiresAt := now.Add(uc.refreshExpiryDelta)

	newSession := &authentity.RefreshSession{
		ID:        newJti,
		UserID:    sub,
		ExpiresAt: expiresAt,
		Revoked:   false,
		CreatedAt: now,
	}

	if err = repoTx.Create(newSession); err != nil {
		logger.Error().Err(err).Msg("Failed to create new refresh session")
		return "", "", utils.ErrInternalServer
	}

	if err = tx.Commit(); err != nil {
		logger.Error().Err(err).Msg("Failed to commit refresh rotation")
		return "", "", utils.ErrInternalServer
	}
	err = nil

	access, err := uc.generateAccess(sub, role)
	if err != nil {
		return "", "", utils.ErrInternalServer
	}

	refresh, err := uc.generateRefresh(sub, newJti, role)
	if err != nil {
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
