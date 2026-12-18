package paymenthandler

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseSignedPayoutPayload(t *testing.T) {
	tests := []struct {
		name    string
		event   string
		payload string
		wantID  string
	}{
		{"success", "payout.success", `{"id":"cash-out-id","status":"SUCCESS","operatorTransId":"operator-id"}`, "cash-out-id"},
		{"failure", "payout.failed", `{"id":"cash-out-id","status":"FAILED","transId":"other-id"}`, "cash-out-id"},
		{"tampered failure header", "payout.failed", `{"id":"cash-out-id","status":"SUCCESS"}`, ""},
		{"tampered success header", "payout.success", `{"id":"cash-out-id","status":"FAILED"}`, ""},
		{"missing signed status", "payout.failed", `{"id":"cash-out-id"}`, ""},
		{"pending", "payout.success", `{"id":"cash-out-id","status":"PENDING"}`, ""},
		{"missing cash-out id", "payout.failed", `{"transId":"incoming-id","status":"FAILED"}`, ""},
		{"incoming payload", "payout.success", `{"id":"x","paymentIntentId":"incoming-id","status":"SUCCESS"}`, ""},
		{"incoming status", "payout.failed", `{"id":"x","paymentStatus":"DONE","status":"FAILED"}`, ""},
		{"malformed incoming field", "payout.failed", `{"id":"x","paymentIntentId":{},"status":"FAILED"}`, ""},
		{"unknown event", "payout.other", `{"id":"cash-out-id","status":"SUCCESS"}`, ""},
		{"malformed JSON", "payout.failed", `{`, ""},
		{"invalid id", "payout.failed", `{"id":" ","status":"FAILED"}`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, body, err := parseSignedPayoutPayload([]byte(tc.payload), tc.event)
			if tc.wantID == "" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantID, id)
			require.NotNil(t, body)
		})
	}
}
