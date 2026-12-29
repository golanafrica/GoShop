package authusecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"reflect"
	"time"

	"Goshop/config/setupLogging"
	authentity "Goshop/domain/auth_entity"
	"Goshop/domain/entity"
	userentity "Goshop/domain/entity/user_entity"
	"Goshop/domain/repository"
	authrepository "Goshop/domain/repository/auth_repository"
	"Goshop/interfaces/utils"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rs/zerolog"
)
type RefreshUserFinder interface {
	FindUserByID(id string) (*userentity.UserEntity, error)
}


type RefreshUsecase struct {
	repo               authrepository.RefreshSessionRepository
	sessionRepo        repository.UserSessionRepository
	userRepo RefreshUserFinder
	txManager          repository.TxManager
	uow                repository.UnitOfWork
	validateToken      func(string) (jwt.MapClaims, error)
	generateAccess     func(string, string) (string, error)
	generateAccessWithSession func(userID, role, sessionID string) (string, error)
	generateRefresh    func(string, string, string) (string, error)
	now                func() time.Time
	newJTI             func() string
	refreshExpiryDelta time.Duration
	logger             *setupLogging.Logger
}

func hasSessionRepo(r repository.UserSessionRepository) bool {
	if r == nil {
		return false
	}
	v := reflect.ValueOf(r)
	return !(v.Kind() == reflect.Ptr && v.IsNil())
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

func (uc *RefreshUsecase) WithUserRepository(userRepo RefreshUserFinder) *RefreshUsecase {
	uc.userRepo = userRepo
	return uc
}
func (uc *RefreshUsecase) revokeOldUserSession(ctx context.Context, sessionID, userID string) error {
	if atomicRevoker, ok := uc.sessionRepo.(repository.AtomicUserSessionRevoker); ok {
		return atomicRevoker.RevokeActiveSession(ctx, sessionID, userID)
	}
	return uc.sessionRepo.RevokeSession(ctx, sessionID, userID)
}



func (uc *RefreshUsecase) WithAccessTokenGeneratorWithSession(fn func(userID, role, sessionID string) (string, error)) *RefreshUsecase {
	uc.generateAccessWithSession = fn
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

	sessionAware := uc.generateAccessWithSession != nil && hasSessionRepo(uc.sessionRepo)
	var oldUserSession *entity.UserSession
	if sessionAware {
		oldUserSession, err = uc.sessionRepo.FindBySessionID(ctx, jti)
		if err != nil || !oldUserSession.IsActiveSession() {
			return "", "", utils.ErrRefreshTokenRevoked
		}
		if oldUserSession.UserID != "" && oldUserSession.UserID != sub {
			return "", "", errors.New("refresh token subject mismatch")
		}
	}
	if uc.userRepo != nil {
		user, err := uc.userRepo.FindUserByID(sub)
		if err != nil {
			return "", "", fmt.Errorf("refresh user lookup failed: %w", err)
		}
		if user == nil {
			return "", "", errors.New("user not found")
		}
		if err := user.CanLogin(); err != nil {
			return "", "", fmt.Errorf("refresh user not allowed: %w", err)
		}
		if strings.TrimSpace(user.Role) != "" {
			role = user.Role
		}
	}

	
	// 🆕 PR-B : Générer les tokens AVANT la transaction
	newJti := uc.newJTI()
	var access string; if uc.generateAccessWithSession != nil { access, err = uc.generateAccessWithSession(sub, role, newJti) } else { access, err = uc.generateAccess(sub, role) }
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

	var newUserSession *entity.UserSession
	if sessionAware {
		ipAddress, userAgent := "", ""
		if oldUserSession != nil {
			ipAddress = oldUserSession.IPAddress
			userAgent = oldUserSession.DeviceInfo.UserAgent
		}
		newUserSession, err = entity.NewUserSession(sub, newJti, access, ipAddress, userAgent, entity.DefaultSessionDuration)
		if err != nil {
			logger.Error().Err(err).Msg("Failed to create new user session entity")
			return "", "", utils.ErrInternalServer
		}
	}

	if uc.uow != nil {
		if ctxRepo, ok := uc.repo.(authrepository.RefreshSessionContextRepository); ok {
			if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
				if revokeErr := ctxRepo.RevokeContext(txCtx, jti); revokeErr != nil {
					return revokeErr
				}
				if createErr := ctxRepo.CreateContext(txCtx, newSession); createErr != nil { return createErr }; if sessionAware { if revokeErr := uc.revokeOldUserSession(txCtx, jti, sub); revokeErr != nil { return revokeErr }; if createErr := uc.sessionRepo.Create(txCtx, newUserSession); createErr != nil { return createErr } }; return nil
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

	if sessionAware {
		if err = uc.revokeOldUserSession(ctx, jti, sub); err != nil {
			txErr = err
			logger.Error().Err(err).Msg("Failed to revoke old user session")
			return "", "", utils.ErrInternalServer
		}
		if err = uc.sessionRepo.Create(ctx, newUserSession); err != nil {
			txErr = err
			logger.Error().Err(err).Msg("Failed to create new user session")
			return "", "", utils.ErrInternalServer
		}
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
