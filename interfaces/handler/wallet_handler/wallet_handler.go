package wallet_handler

import (
	"errors"
	"fmt"
	"net/http"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/interfaces/utils"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"
)

// ============================================================
// WALLET HANDLER
// ============================================================

// WalletHandler gère les endpoints liés au wallet marchand
type WalletHandler struct {
	debitUC *walletusecase.DebitWalletUsecase
}

// NewWalletHandler crée un handler de consultation du wallet marchand.
// Les anciennes mutations directes restent enregistrées, mais refusent toute écriture.
func NewWalletHandler(debitUC *walletusecase.DebitWalletUsecase) *WalletHandler {
	return &WalletHandler{debitUC: debitUC}
}

// ============================================================
// REQUEST/RESPONSE TYPES
// ============================================================

// WalletResponse représente la réponse standard pour le wallet
type WalletResponse struct {
	ShopID                  string `json:"shop_id"`
	BalanceCents            int64  `json:"balance_cents"`
	BalanceFormatted        string `json:"balance_formatted"`
	HeldCents               int64  `json:"held_cents"`
	HeldFormatted           string `json:"held_formatted"`
	RefundReservedCents     int64  `json:"refund_reserved_cents"`
	RefundReservedFormatted string `json:"refund_reserved_formatted"`
	AvailableCents          int64  `json:"available_cents"`
	AvailableFormatted      string `json:"available_formatted"`
	// Dette résiduelle post-clawback (modèle debt_cents, pas solde négatif)
	DebtCents        int64  `json:"debt_cents"`
	DebtFormatted    string `json:"debt_formatted"`
	IsFrozen         bool   `json:"is_frozen"`
	FrozenReason     string `json:"frozen_reason,omitempty"`
	FrozenUntil      string `json:"frozen_until,omitempty"`
	MaxNegativeCents int64  `json:"max_negative_cents"`
	TotalSalesCents  int64  `json:"total_sales_cents"`
	TotalCommissions int64  `json:"total_commissions_cents"`
	TotalPayouts     int64  `json:"total_payouts_cents"`
	// true si un retrait est bloqué (dette > 0 ou frozen ou available <= 0)
	WithdrawalBlocked bool `json:"withdrawal_blocked"`
}

// FreezeStatusResponse représente le statut de gel
type FreezeStatusResponse struct {
	IsFrozen        bool   `json:"is_frozen"`
	FrozenAt        string `json:"frozen_at,omitempty"`
	FrozenReason    string `json:"frozen_reason,omitempty"`
	FrozenUntil     string `json:"frozen_until,omitempty"`
	DaysRemaining   int    `json:"days_remaining,omitempty"`
	AmountDueCents  int64  `json:"amount_due_cents,omitempty"`
	DebtCents       int64  `json:"debt_cents,omitempty"`
	GracePeriodDays int    `json:"grace_period_days,omitempty"`
}

// ============================================================
// HANDLERS : WALLET INFO
// ============================================================

// @Summary Obtenir les informations du wallet
// @Description Retourne solde, held, disponible, dette résiduelle (debt_cents).
// @Tags Merchant Wallet
// @Accept json
// @Produce json
// @Success 200 {object} wallet_handler.WalletResponse
// @Failure 401 {object} utils.AppError "Contexte multi-tenant requis"
// @Failure 500 {object} utils.AppError "Erreur interne du serveur"
// @Security ApiKeyAuth
// @Router /api/wallet [get]
func (h *WalletHandler) GetWallet(w http.ResponseWriter, r *http.Request) {
	logger := zerolog.Ctx(r.Context())

	shop, err := tenant.FromContext(r.Context())
	if err != nil {
		logger.Error().Err(err).Msg("Multi-tenant error")
		utils.WriteError(w, http.StatusUnauthorized, "Multi-tenant context required")
		return
	}
	shopID := shop.ID.String()

	wallet, err := h.debitUC.GetWallet(r.Context(), shopID)
	if err != nil {
		if !errors.Is(err, repository.ErrWalletNotFound) {
			logger.Error().Err(err).Msg("Failed to read wallet")
			utils.WriteError(w, http.StatusInternalServerError, "Failed to read wallet")
			return
		}
		logger.Info().
			Str("shop_id", shopID).
			Msg("Wallet not found, returning empty wallet")

		utils.WriteJSON(w, http.StatusOK, WalletResponse{
			ShopID:                  shopID,
			BalanceCents:            0,
			BalanceFormatted:        "0 FCFA",
			HeldCents:               0,
			HeldFormatted:           "0 FCFA",
			RefundReservedFormatted: "0 FCFA",
			AvailableCents:          0,
			AvailableFormatted:      "0 FCFA",
			DebtCents:               0,
			DebtFormatted:           "0 FCFA",
			IsFrozen:                false,
			MaxNegativeCents:        entity.DefaultMaxNegativeBalanceCents,
			WithdrawalBlocked:       true,
		})
		return
	}

	availableCents := wallet.AvailableCents()
	debtCents := wallet.DebtCents
	if debtCents < 0 {
		debtCents = 0
	}

	response := WalletResponse{
		ShopID:                  wallet.ShopID.String(),
		BalanceCents:            wallet.BalanceCents,
		BalanceFormatted:        formatMoney(wallet.BalanceCents),
		HeldCents:               wallet.HeldCents,
		HeldFormatted:           formatMoney(wallet.HeldCents),
		RefundReservedCents:     wallet.RefundReservedCents,
		RefundReservedFormatted: formatMoney(wallet.RefundReservedCents),
		AvailableCents:          availableCents,
		AvailableFormatted:      formatMoney(availableCents),
		DebtCents:               debtCents,
		DebtFormatted:           formatMoney(debtCents),
		IsFrozen:                wallet.IsFrozen,
		MaxNegativeCents:        wallet.MaxNegativeBalanceCents,
		TotalSalesCents:         wallet.TotalSalesCents,
		TotalCommissions:        wallet.TotalCommissionsCents,
		TotalPayouts:            wallet.TotalPayoutsCents,
		WithdrawalBlocked:       wallet.IsFrozen || debtCents > 0 || availableCents <= 0,
	}

	if wallet.IsFrozen && wallet.FrozenReason != nil {
		response.FrozenReason = *wallet.FrozenReason
	}
	if wallet.IsFrozen && wallet.FrozenUntil != nil {
		response.FrozenUntil = wallet.FrozenUntil.Format("2006-01-02T15:04:05Z")
	}

	logger.Debug().
		Str("shop_id", shopID).
		Int64("balance_cents", wallet.BalanceCents).
		Int64("held_cents", wallet.HeldCents).
		Int64("refund_reserved_cents", wallet.RefundReservedCents).
		Int64("available_cents", availableCents).
		Int64("debt_cents", debtCents).
		Bool("is_frozen", wallet.IsFrozen).
		Bool("withdrawal_blocked", response.WithdrawalBlocked).
		Msg("Wallet retrieved")

	utils.WriteJSON(w, http.StatusOK, response)
}

// @Summary Obtenir le statut de gel du compte
// @Description Vérifie si le wallet est gelé ; amount_due priorise debt_cents (modèle dette explicite).
// @Tags Merchant Wallet
// @Accept json
// @Produce json
// @Success 200 {object} wallet_handler.FreezeStatusResponse
// @Failure 401 {object} utils.AppError "Contexte multi-tenant requis"
// @Failure 500 {object} utils.AppError "Erreur interne du serveur"
// @Security ApiKeyAuth
// @Router /api/wallet/freeze-status [get]
func (h *WalletHandler) GetFreezeStatus(w http.ResponseWriter, r *http.Request) {
	logger := zerolog.Ctx(r.Context())

	shop, err := tenant.FromContext(r.Context())
	if err != nil {
		utils.WriteError(w, http.StatusUnauthorized, "Multi-tenant context required")
		return
	}
	shopID := shop.ID.String()

	wallet, err := h.debitUC.GetWallet(r.Context(), shopID)
	if err != nil {
		utils.WriteJSON(w, http.StatusOK, FreezeStatusResponse{
			IsFrozen: false,
		})
		return
	}

	response := FreezeStatusResponse{
		IsFrozen:        wallet.IsFrozen,
		GracePeriodDays: entity.DefaultGracePeriodDays,
		DebtCents:       wallet.DebtCents,
	}

	// Montant dû : dette explicite d'abord, sinon legacy solde négatif
	if wallet.DebtCents > 0 {
		response.AmountDueCents = wallet.DebtCents
	} else if wallet.BalanceCents < 0 {
		response.AmountDueCents = -wallet.BalanceCents
	}

	if wallet.IsFrozen {
		if wallet.FrozenAt != nil {
			response.FrozenAt = wallet.FrozenAt.Format("2006-01-02T15:04:05Z")
		}
		if wallet.FrozenReason != nil {
			response.FrozenReason = *wallet.FrozenReason
		}
		if wallet.FrozenUntil != nil {
			response.FrozenUntil = wallet.FrozenUntil.Format("2006-01-02T15:04:05Z")
			response.DaysRemaining = wallet.DaysUntilSuspension()
		}
	}

	logger.Debug().
		Str("shop_id", shopID).
		Bool("is_frozen", wallet.IsFrozen).
		Int64("debt_cents", wallet.DebtCents).
		Int64("amount_due_cents", response.AmountDueCents).
		Msg("Freeze status retrieved")

	utils.WriteJSON(w, http.StatusOK, response)
}

// ============================================================
// HANDLERS : LEGACY MUTATIONS (FAIL CLOSED)
// ============================================================

// rejectLegacyMutation ne contacte aucun usecase financier. Les entrées client
// ne constituent ni une preuve de paiement ni une autorisation de régularisation.
func rejectLegacyMutation(w http.ResponseWriter, r *http.Request, code, message string) {
	if _, err := tenant.FromContext(r.Context()); err != nil {
		utils.WriteAppError(w, utils.NewAppError("TENANT_REQUIRED", "Multi-tenant context required", http.StatusUnauthorized))
		return
	}
	utils.WriteAppError(w, utils.NewAppError(code, message, http.StatusForbidden))
}

// @Summary Dépôt manuel désactivé
// @Description Un dépôt doit provenir d'un paiement vérifié. Cette route ne crédite jamais le portefeuille.
// @Tags Merchant Wallet
// @Produce json
// @Failure 401 {object} utils.AppError "Contexte multi-tenant requis"
// @Failure 403 {object} utils.AppError "Opération directe désactivée"
// @Security ApiKeyAuth
// @Router /api/wallet/deposit [post]
// @Deprecated
func (h *WalletHandler) Deposit(w http.ResponseWriter, r *http.Request) {
	rejectLegacyMutation(w, r, "WALLET_DEPOSIT_REQUIRES_VERIFICATION", "Manual wallet deposits require verified payment; this endpoint is disabled")
}

// @Summary Retrait wallet direct désactivé
// @Description Utiliser POST /api/withdrawals pour un retrait Mobile Money.
// @Tags Merchant Wallet
// @Produce json
// @Failure 401 {object} utils.AppError "Contexte multi-tenant requis"
// @Failure 403 {object} utils.AppError "Opération directe désactivée"
// @Security ApiKeyAuth
// @Router /api/wallet/withdraw [post]
// @Deprecated
func (h *WalletHandler) Withdraw(w http.ResponseWriter, r *http.Request) {
	rejectLegacyMutation(w, r, "WALLET_WITHDRAWAL_LEGACY_DISABLED", "Direct wallet withdrawals are disabled; use POST /api/withdrawals")
}

// @Summary Dégel marchand direct désactivé
// @Description La régularisation nécessite un paiement vérifié ou une décision administrative autorisée.
// @Tags Merchant Wallet
// @Produce json
// @Failure 401 {object} utils.AppError "Contexte multi-tenant requis"
// @Failure 403 {object} utils.AppError "Opération directe désactivée"
// @Security ApiKeyAuth
// @Router /api/wallet/unfreeze [post]
// @Deprecated
func (h *WalletHandler) Unfreeze(w http.ResponseWriter, r *http.Request) {
	rejectLegacyMutation(w, r, "WALLET_UNFREEZE_REQUIRES_REVIEW", "Direct wallet unfreeze is disabled; verified payment or authorized review is required")
}

// ============================================================
// HELPERS
// ============================================================

func formatMoney(cents int64) string {
	if cents < 0 {
		return "-" + formatMoney(-cents)
	}
	fcfa := cents / 100
	return formatNumber(fcfa) + " FCFA"
}

func formatNumber(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}

	str := fmt.Sprintf("%d", n)
	result := ""
	count := 0

	for i := len(str) - 1; i >= 0; i-- {
		if count > 0 && count%3 == 0 {
			result = " " + result
		}
		result = string(str[i]) + result
		count++
	}

	return result
}

// ============================================================
// ROUTER SETUP
// ============================================================

func (h *WalletHandler) RegisterRoutes(r chi.Router) {
	r.Get("/", h.GetWallet)
	r.Get("/freeze-status", h.GetFreezeStatus)
	r.Post("/deposit", h.Deposit)
	r.Post("/withdraw", h.Withdraw)
	r.Post("/unfreeze", h.Unfreeze)
}
