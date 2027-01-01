package entity

import "testing"

func TestValidatePaymentCurrency(t *testing.T) {
tests := []struct {
name     string
currency Currency
wantErr  bool
}{
{name: "XOF accepted", currency: CurrencyXOF, wantErr: false},
{name: "XAF accepted", currency: CurrencyXAF, wantErr: false},
{name: "empty rejected", currency: "", wantErr: true},
{name: "USD rejected", currency: Currency("USD"), wantErr: true},
}

for _, tc := range tests {
t.Run(tc.name, func(t *testing.T) {
err := ValidatePaymentCurrency(tc.currency)
if (err != nil) != tc.wantErr {
t.Errorf("ValidatePaymentCurrency(%q) error = %v, wantErr %v", tc.currency, err, tc.wantErr)
}
})
}
}

func TestValidateFCFAEncashableAmount(t *testing.T) {
tests := []struct {
name        string
amountCents int64
minCents    int64
wantErr     bool
}{
{name: "10000 with min 10000 accepted", amountCents: 10000, minCents: 10000, wantErr: false},
{name: "5000 with min 10000 rejected", amountCents: 5000, minCents: 10000, wantErr: true},
{name: "33333 non-multiple of 100 rejected", amountCents: 33333, minCents: 0, wantErr: true},
{name: "zero rejected", amountCents: 0, minCents: 0, wantErr: true},
{name: "negative rejected", amountCents: -1000, minCents: 0, wantErr: true},
{name: "5000 with min 0 accepted", amountCents: 5000, minCents: 0, wantErr: false},
}

for _, tc := range tests {
t.Run(tc.name, func(t *testing.T) {
err := ValidateFCFAEncashableAmount(tc.amountCents, tc.minCents)
if (err != nil) != tc.wantErr {
t.Errorf("ValidateFCFAEncashableAmount(%d, %d) error = %v, wantErr %v", tc.amountCents, tc.minCents, err, tc.wantErr)
}
})
}
}

func TestSanitizePersistedClientMetadata(t *testing.T) {
input := map[string]interface{}{
"escrow_pending":          true,
"ESCROW_PENDING":          true,
"reconciliation_required": true,
"reference_type":          "installment",
"tranche_num":             2,
"otp":                     "123456",
"pin":                     "9999",
"operator":                "orange_money",
"flow":                    "checkout",
}

got := SanitizePersistedClientMetadata(input)

blocked := []string{
"escrow_pending",
"ESCROW_PENDING",
"reconciliation_required",
"reference_type",
"tranche_num",
"otp",
"pin",
}
for _, key := range blocked {
if _, exists := got[key]; exists {
t.Errorf("expected key %q to be filtered out, but it was preserved", key)
}
}

if got["operator"] != "orange_money" {
t.Errorf("expected operator = %q, got %v", "orange_money", got["operator"])
}
if got["flow"] != "checkout" {
t.Errorf("expected flow = %q, got %v", "checkout", got["flow"])
}
}

func TestMergeClientMetadataForProvider(t *testing.T) {
serverMeta := map[string]interface{}{
"order_id":                "srv-order-1",
"shop_id":                 "srv-shop-1",
"escrow_pending":          true,
"reconciliation_required": false,
"reference_type":          "order",
"tranche_num":             1,
}

clientMeta := map[string]interface{}{
"order_id":                "evil-order",
"shop_id":                 "evil-shop",
"escrow_pending":          false,
"reconciliation_required": true,
"reference_type":          "spoofed",
"tranche_num":             99,
"otp":                     "654321",
"pin":                     "1111",
"operator":                "moov",
"flow":                    "direct",
}

got := MergeClientMetadataForProvider(serverMeta, clientMeta)

protected := map[string]interface{}{
"order_id":                "srv-order-1",
"shop_id":                 "srv-shop-1",
"escrow_pending":          true,
"reconciliation_required": false,
"reference_type":          "order",
"tranche_num":             1,
}
for k, want := range protected {
if got[k] != want {
t.Errorf("protected key %q = %v, want %v", k, got[k], want)
}
}

allowed := map[string]interface{}{
"otp":      "654321",
"pin":      "1111",
"operator": "moov",
"flow":     "direct",
}
for k, want := range allowed {
if got[k] != want {
t.Errorf("allowed client key %q = %v, want %v", k, got[k], want)
}
}
}
