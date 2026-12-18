package middl

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	"Goshop/interfaces/utils"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"
)

func TestRequireShopAccessFailsClosed(t *testing.T) {
	now := time.Now()
	shop := &entity.Shop{ID: uuid.New(), OwnerID: uuid.NewString(), IsActive: true}
	userID := uuid.NewString()
	active := entity.ShopCollaborator{ShopID: shop.ID, UserID: userID, IsActive: true}
	inactive := active
	inactive.IsActive = false
	deleted := active
	deleted.DeletedAt = &now
	otherShop := active
	otherShop.ShopID = uuid.New()
	otherUser := active
	otherUser.UserID = uuid.NewString()

	tests := []struct {
		name   string
		collab *entity.ShopCollaborator
		err    error
		want   int
	}{
		{"active", &active, nil, http.StatusNoContent},
		{"missing", nil, nil, http.StatusForbidden},
		{"inactive", &inactive, nil, http.StatusForbidden},
		{"deleted", &deleted, nil, http.StatusForbidden},
		{"cross_shop", &otherShop, nil, http.StatusForbidden},
		{"wrong_user", &otherUser, nil, http.StatusForbidden},
		{"database_error", nil, errors.New("db unavailable"), http.StatusServiceUnavailable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := mockrepo.NewMockShopCollaboratorRepository(gomock.NewController(t))
			repo.EXPECT().FindByShopIDAndUserID(gomock.Any(), shop.ID, userID).Return(tc.collab, tc.err)
			assertShopGuard(t, RequireShopAccess(repo), shop, userID, tc.want)
		})
	}
}

func TestRequireShopPermission(t *testing.T) {
	shop := &entity.Shop{ID: uuid.New(), OwnerID: uuid.NewString(), IsActive: true}
	userID := uuid.NewString()
	tests := []struct {
		name       string
		role       entity.ShopRole
		permission ShopPermission
		grant      bool
		want       int
	}{
		{"seller_cannot_withdraw", entity.ShopRoleSeller, ShopPermissionWithdraw, false, http.StatusForbidden},
		{"support_cannot_withdraw", entity.ShopRoleSupport, ShopPermissionWithdraw, false, http.StatusForbidden},
		{"accountant_can_withdraw", entity.ShopRoleAccountant, ShopPermissionWithdraw, true, http.StatusNoContent},
		{"admin_without_explicit_grant", entity.ShopRoleShopAdmin, ShopPermissionWithdraw, false, http.StatusForbidden},
		{"admin_with_explicit_grant", entity.ShopRoleShopAdmin, ShopPermissionWithdraw, true, http.StatusNoContent},
		{"payments_read_denied", entity.ShopRoleSeller, ShopPermissionViewPayments, false, http.StatusForbidden},
		{"payments_read_granted", entity.ShopRoleSeller, ShopPermissionViewPayments, true, http.StatusNoContent},
		{"manage_orders_denied", entity.ShopRoleSupport, ShopPermissionManageOrders, false, http.StatusForbidden},
		{"manage_orders_granted", entity.ShopRoleSeller, ShopPermissionManageOrders, true, http.StatusNoContent},
		{"reports_denied", entity.ShopRoleSupport, ShopPermissionViewReports, false, http.StatusForbidden},
		{"reports_granted", entity.ShopRoleAccountant, ShopPermissionViewReports, true, http.StatusNoContent},
		{"products_denied", entity.ShopRoleSupport, ShopPermissionManageProducts, false, http.StatusForbidden},
		{"products_granted", entity.ShopRoleSeller, ShopPermissionManageProducts, true, http.StatusNoContent},
		{"unknown_permission", entity.ShopRoleShopAdmin, ShopPermission("unknown"), true, http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := mockrepo.NewMockShopCollaboratorRepository(gomock.NewController(t))
			permissions := entity.ShopPermissions{}
			switch tc.permission {
			case ShopPermissionWithdraw:
				permissions.CanWithdraw = tc.grant
			case ShopPermissionViewPayments:
				permissions.CanViewPayments = tc.grant
			case ShopPermissionManageOrders:
				permissions.CanManageOrders = tc.grant
			case ShopPermissionViewReports:
				permissions.CanViewReports = tc.grant
			case ShopPermissionManageProducts:
				permissions.CanManageProducts = tc.grant
			}
			collab := &entity.ShopCollaborator{
				ShopID: shop.ID, UserID: userID, Role: tc.role, IsActive: true, Permissions: permissions,
			}
			repo.EXPECT().FindByShopIDAndUserID(gomock.Any(), shop.ID, userID).Return(collab, nil)
			assertShopGuard(t, RequireShopPermission(repo, tc.permission), shop, userID, tc.want)
		})
	}
}

func TestShopOwnerAndMissingContexts(t *testing.T) {
	shop := &entity.Shop{ID: uuid.New(), OwnerID: uuid.NewString(), IsActive: true}
	assertShopGuard(t, RequireShopAccess(nil), shop, shop.OwnerID, http.StatusNoContent)
	assertShopGuard(t, RequireShopPermission(nil, ShopPermissionWithdraw), shop, shop.OwnerID, http.StatusNoContent)
	assertShopGuard(t, RequireShopOwner(), shop, shop.OwnerID, http.StatusNoContent)
	assertShopGuard(t, RequireShopOwner(), shop, uuid.NewString(), http.StatusForbidden)
	assertShopGuard(t, RequireShopPermission(nil, ShopPermissionWithdraw), shop, uuid.NewString(), http.StatusServiceUnavailable)
	assertShopGuard(t, RequireShopPermission(nil, ShopPermissionWithdraw), nil, shop.OwnerID, http.StatusForbidden)
	assertShopGuard(t, RequireShopPermission(nil, ShopPermissionWithdraw), shop, "", http.StatusUnauthorized)
}

func assertShopGuard(t *testing.T, middleware func(http.Handler) http.Handler, shop *entity.Shop, userID string, want int) {
	t.Helper()
	called := false
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	if shop != nil {
		req = req.WithContext(tenant.WithTenant(req.Context(), shop))
	}
	if userID != "" {
		req = req.WithContext(utils.WithUserID(req.Context(), userID))
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != want || called != (want == http.StatusNoContent) {
		t.Fatalf("status=%d called=%v, want status=%d; body=%s", rec.Code, called, want, rec.Body.String())
	}
}
