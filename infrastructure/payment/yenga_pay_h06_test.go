package payment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestYengaPayValidateWebhook_H06_RejectsProjectIDMismatch(t *testing.T) {
	const secret = "test-webhook-secret"

	provider, err := NewYengaPayProvider(YengaPayConfig{
		APIKey:         "test-api-key",
		OrganizationID: "test-org-id",
		ProjectID:      "expected-project",
		WebhookSecret:  secret,
	})
	if err != nil {
		t.Fatalf("NewYengaPayProvider failed: %v", err)
	}

	payload := []byte(`{"projectId":"wrong-project","paymentStatus":"SUCCESS","transId":"tx-123","paymentAmount":1000}`)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	signature := hex.EncodeToString(mac.Sum(nil))

	_, err = provider.ValidateWebhook(context.Background(), payload, signature)
	if err == nil {
		t.Fatalf("expected error for project_id mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "project_id mismatch") {
		t.Fatalf("expected error containing %q, got %q", "project_id mismatch", err.Error())
	}
}
