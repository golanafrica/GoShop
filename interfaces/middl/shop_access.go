package middl

import (
	"net/http"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/interfaces/utils"

	"github.com/rs/zerolog"
)

// ShopPermission names a shop-scoped capability. Financial endpoints require
// the stored permission even for shop_admin collaborators; owners retain access.
type ShopPermission string

const (
	ShopPermissionViewPayments   ShopPermission = "can_view_payments"
	ShopPermissionWithdraw       ShopPermission = "can_withdraw"
	ShopPermissionManageOrders   ShopPermission = "can_manage_orders"
	ShopPermissionViewReports    ShopPermission = "can_view_reports"
	ShopPermissionManageProducts ShopPermission = "can_manage_products"
)

// RequireShopAccess requires a shop owner or an active, non-deleted collaborator.
func RequireShopAccess(collabRepo repository.ShopCollaboratorRepository) func(http.Handler) http.Handler {
	return requireShopActor(collabRepo, nil, false)
}

// RequireShopPermission requires an owner or an active collaborator with the
// explicitly granted permission. A role name alone cannot authorize a mutation.
func RequireShopPermission(collabRepo repository.ShopCollaboratorRepository, permission ShopPermission) func(http.Handler) http.Handler {
	return requireShopActor(collabRepo, func(c *entity.ShopCollaborator) bool {
		switch permission {
		case ShopPermissionViewPayments:
			return c.Permissions.CanViewPayments
		case ShopPermissionWithdraw:
			return c.Permissions.CanWithdraw
		case ShopPermissionManageOrders:
			return c.Permissions.CanManageOrders
		case ShopPermissionViewReports:
			return c.Permissions.CanViewReports
		case ShopPermissionManageProducts:
			return c.Permissions.CanManageProducts
		default:
			return false
		}
	}, false)
}

// RequireShopOwner protects sensitive operations without a dedicated
// collaborator permission (e.g. initiating a refund).
func RequireShopOwner() func(http.Handler) http.Handler {
	return requireShopActor(nil, nil, true)
}

func requireShopActor(collabRepo repository.ShopCollaboratorRepository, allowed func(*entity.ShopCollaborator) bool, ownerOnly bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			shop, err := tenant.FromContext(ctx)
			if err != nil || shop == nil {
				utils.WriteAppError(w, utils.NewAppError("SHOP_REQUIRED", "Shop context required", http.StatusForbidden))
				return
			}
			userID, ok := utils.GetUserID(ctx)
			if !ok || userID == "" {
				utils.WriteAppError(w, utils.NewAppError("UNAUTHENTICATED", "Authentication required", http.StatusUnauthorized))
				return
			}
			if shop.OwnerID == userID {
				next.ServeHTTP(w, r)
				return
			}
			if ownerOnly {
				utils.WriteAppError(w, utils.NewAppError("SHOP_OWNER_REQUIRED", "Shop owner permission required", http.StatusForbidden))
				return
			}
			if collabRepo == nil {
				utils.WriteAppError(w, utils.NewAppError("SHOP_ACCESS_UNAVAILABLE", "Shop authorization unavailable", http.StatusServiceUnavailable))
				return
			}

			collab, err := collabRepo.FindByShopIDAndUserID(ctx, shop.ID, userID)
			if err != nil {
				zerolog.Ctx(ctx).Error().Err(err).Msg("Shop authorization lookup failed")
				utils.WriteAppError(w, utils.NewAppError("SHOP_ACCESS_UNAVAILABLE", "Shop authorization unavailable", http.StatusServiceUnavailable))
				return
			}
			if collab == nil || !collab.IsActive || collab.DeletedAt != nil || collab.ShopID != shop.ID || collab.UserID != userID {
				utils.WriteAppError(w, utils.NewAppError("SHOP_ACCESS_DENIED", "Shop access denied", http.StatusForbidden))
				return
			}
			if allowed != nil && !allowed(collab) {
				utils.WriteAppError(w, utils.NewAppError("SHOP_PERMISSION_DENIED", "Required shop permission not granted", http.StatusForbidden))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
