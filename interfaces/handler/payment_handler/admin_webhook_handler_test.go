package paymenthandler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"Goshop/domain/entity"
	"Goshop/interfaces/utils"
	mockrepo "Goshop/mocks/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestAdminWebhookHandler_RequeueDeadLetterWebhook_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mockrepo.NewMockPaymentRepository(ctrl)
	handler := NewAdminWebhookHandler(mockRepo, nil) // nil db = skip audit (test mode)

	ctx := utils.WithUserID(context.Background(), "admin-123")

	body := map[string]string{
		"provider":    "yengapay",
		"external_id": "ext-123",
		"reason":      "manual retry after provider outage",
	}
	raw, _ := json.Marshal(body)

	req := httptest.NewRequest(http.MethodPost, "/api/admin/webhooks/requeue", bytes.NewReader(raw))
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()

	mockRepo.EXPECT().
		RequeueDeadLetterWebhook(gomock.Any(), entity.PaymentProvider("yengapay"), "ext-123").
		Return(nil)

	err := handler.RequeueDeadLetterWebhook(w, req)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "requeued", resp["status"])
	assert.Equal(t, "yengapay", resp["provider"])
	assert.Equal(t, "ext-123", resp["external_id"])
}

func TestAdminWebhookHandler_RequeueDeadLetterWebhook_InvalidPayload(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mockrepo.NewMockPaymentRepository(ctrl)
	handler := NewAdminWebhookHandler(mockRepo, nil)

	// ✅ FIX : Correction de la syntaxe []byte("invalid")
	req := httptest.NewRequest(http.MethodPost, "/api/admin/webhooks/requeue", bytes.NewReader([]byte("invalid")))
	req = req.WithContext(context.Background())
	w := httptest.NewRecorder()

	err := handler.RequeueDeadLetterWebhook(w, req)
	require.Error(t, err)
}

func TestAdminWebhookHandler_RequeueDeadLetterWebhook_MissingFields(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mockrepo.NewMockPaymentRepository(ctrl)
	handler := NewAdminWebhookHandler(mockRepo, nil)

	body := map[string]string{"provider": "yengapay"}
	raw, _ := json.Marshal(body)

	req := httptest.NewRequest(http.MethodPost, "/api/admin/webhooks/requeue", bytes.NewReader(raw))
	req = req.WithContext(context.Background())
	w := httptest.NewRecorder()

	err := handler.RequeueDeadLetterWebhook(w, req)
	require.Error(t, err)
}

func TestAdminWebhookHandler_RequeueDeadLetterWebhook_Unauthorized(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mockrepo.NewMockPaymentRepository(ctrl)
	handler := NewAdminWebhookHandler(mockRepo, nil)

	body := map[string]string{
		"provider":    "yengapay",
		"external_id": "ext-123",
	}
	raw, _ := json.Marshal(body)

	req := httptest.NewRequest(http.MethodPost, "/api/admin/webhooks/requeue", bytes.NewReader(raw))
	req = req.WithContext(context.Background())
	w := httptest.NewRecorder()

	err := handler.RequeueDeadLetterWebhook(w, req)
	require.Error(t, err)
	assert.Equal(t, utils.ErrUnauthorized, err)
}

func TestAdminWebhookHandler_RequeueDeadLetterWebhook_RepoError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockRepo := mockrepo.NewMockPaymentRepository(ctrl)
	handler := NewAdminWebhookHandler(mockRepo, nil)

	ctx := utils.WithUserID(context.Background(), "admin-123")

	body := map[string]string{
		"provider":    "yengapay",
		"external_id": "ext-123",
	}
	raw, _ := json.Marshal(body)

	req := httptest.NewRequest(http.MethodPost, "/api/admin/webhooks/requeue", bytes.NewReader(raw))
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()

	mockRepo.EXPECT().
		RequeueDeadLetterWebhook(gomock.Any(), entity.PaymentProvider("yengapay"), "ext-123").
		Return(errors.New("not found"))

	err := handler.RequeueDeadLetterWebhook(w, req)
	require.Error(t, err)
}
