package apikeyusecase_test

import (
	"context"
	"testing"

	apikeyusecase "Goshop/application/usecase/apikey_usecase"
	"Goshop/domain/entity"

	"github.com/stretchr/testify/assert"
)

func TestCreateAPIKey_RejectsScopeAdminForNonAdmin(t *testing.T) {
	uc := apikeyusecase.NewCreateAPIKeyUsecase(nil)

	admin := &apikeyusecase.AdminContext{
		AdminID:   "merchant-user-1",
		AdminRole: "merchant",
	}
	req := &apikeyusecase.CreateAPIKeyRequest{
		Name:   "escalated-key",
		Scopes: []entity.APIKeyScope{entity.ScopeAdmin},
	}

	resp, err := uc.Execute(context.Background(), admin, req)
	assert.Nil(t, resp)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "admin scope requires admin role")
}
