package entity

import (
"fmt"
"strings"
)

const DefaultMinProviderAmountCents int64 = 10000

func ValidatePaymentCurrency(currency Currency) error {
if currency != CurrencyXOF && currency != CurrencyXAF {
return fmt.Errorf("unsupported payment currency: %s", currency)
}
return nil
}

func ValidateFCFAEncashableAmount(amountCents int64, minCents int64) error {
if amountCents <= 0 {
return fmt.Errorf("amount must be positive")
}
if amountCents%100 != 0 {
return fmt.Errorf("amount must be a whole FCFA multiple of 100 cents")
}
if minCents > 0 && amountCents < minCents {
return fmt.Errorf("amount %d cents is below minimum encashable amount %d cents", amountCents, minCents)
}
return nil
}

func isBlockedInternalMetadataKey(key string) bool {
switch key {
case "escrow_pending", "escrow_created", "escrow_id", "provider_intent_id", "provider_transaction_id", "pay_in_channel", "commission_status", "commission_cents", "refunded_amount_cents", "webhook_external_id", "reference_type", "reference_id", "tranche_num", "installment_id", "reconciliation_required", "last_init_error":
return true
default:
return false
}
}

func SanitizePersistedClientMetadata(clientMeta map[string]interface{}) map[string]interface{} {
sanitized := make(map[string]interface{})
if clientMeta == nil {
return sanitized
}
for k, v := range clientMeta {
normalized := strings.ToLower(strings.TrimSpace(k))
if normalized == "otp" || normalized == "pin" || isBlockedInternalMetadataKey(normalized) {
continue
}
sanitized[k] = v
}
return sanitized
}

func MergeClientMetadataForProvider(serverMeta, clientMeta map[string]interface{}) map[string]interface{} {
merged := make(map[string]interface{}, len(serverMeta))
for k, v := range serverMeta {
merged[k] = v
}
for k, v := range clientMeta {
normalized := strings.ToLower(strings.TrimSpace(k))
if normalized == "order_id" || normalized == "shop_id" || isBlockedInternalMetadataKey(normalized) {
continue
}
merged[k] = v
}
return merged
}
