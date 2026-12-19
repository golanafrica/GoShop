package payment

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func qualificationPayinInput() SandboxRefundQualificationInput {
	x := refundPayinTestExpectation()
	i := x.Identity
	return SandboxRefundQualificationInput{
		Environment: "sandbox",
		Payin: &SandboxPayinQualification{
			OrganizationID: i.Scope.OrganizationID, PayinProjectID: "test-payin", PayoutProjectID: i.Scope.ProjectID,
			ShopID: i.ShopID, PaymentID: i.PaymentID, RefundID: i.RefundID, OriginalPayinRef: i.OriginalPayinRef,
			PayinSource: i.PayinSource, DestNumber: i.DestNumber, GrossCents: x.GrossCents, OriginalFeesCents: &x.OriginalFeesCents,
		},
	}
}

func qualificationPayoutInput() SandboxRefundQualificationInput {
	x := readerExpectation()
	fee := int64(300)
	return SandboxRefundQualificationInput{
		Environment: "sandbox",
		Payout: &SandboxPayoutQualification{
			OrganizationID: x.OrganizationID, ProjectID: x.ProjectID, PayoutID: x.PayoutID,
			PaymentMethod: x.PaymentMethod, DestNumber: "+22671234567", PrincipalCents: x.AmountCents, FeeCapCents: &fee,
		},
	}
}

func assertQualificationNoPermissions(t *testing.T, r *SandboxRefundQualificationReport) {
	t.Helper()
	require.True(t, r.DiagnosticOnly)
	require.False(t, r.ProviderEvidenceAuthenticated)
	require.False(t, r.ProviderGuaranteesVerified)
	require.False(t, r.ProviderFinalityVerified)
	require.False(t, r.DispatchAllowed)
	require.False(t, r.SettlementAllowed)
	require.False(t, r.RetryAllowed)
	require.False(t, r.ReleaseAllowed)
}

func TestSandboxRefundQualificationRejectsInvalidInputBeforeNetwork(t *testing.T) {
	for _, tc := range []struct {
		name string
		change func(*SandboxRefundQualificationInput)
	}{
		{"production", func(in *SandboxRefundQualificationInput) { in.Environment = "production" }},
		{"implicit sandbox", func(in *SandboxRefundQualificationInput) { in.Environment = "" }},
		{"no mode", func(in *SandboxRefundQualificationInput) { in.Payout = nil }},
		{"both modes", func(in *SandboxRefundQualificationInput) { in.Payin = qualificationPayinInput().Payin }},
		{"payout reference path", func(in *SandboxRefundQualificationInput) { in.Payout.PayoutID = "../configs" }},
		{"cashout reference", func(in *SandboxRefundQualificationInput) { in.Payout.PayoutID = "YPCO-other" }},
		{"missing fee cap", func(in *SandboxRefundQualificationInput) { in.Payout.FeeCapCents = nil }},
		{"noncanonical phone", func(in *SandboxRefundQualificationInput) { in.Payout.DestNumber = "71234567" }},
		{"placeholder phone", func(in *SandboxRefundQualificationInput) { in.Payout.DestNumber = "+22670000000" }},
		{"unsafe scope", func(in *SandboxRefundQualificationInput) { in.Payout.OrganizationID = "../other" }},
		{"fractional XOF", func(in *SandboxRefundQualificationInput) { in.Payout.PrincipalCents++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := qualificationPayoutInput()
			tc.change(&in)
			raw, err := json.Marshal(in)
			require.NoError(t, err)
			_, err = DecodeSandboxRefundQualificationInput(strings.NewReader(string(raw)))
			require.Error(t, err)
			out, err := RunSandboxRefundQualification(context.Background(), in, "synthetic-key")
			require.ErrorIs(t, err, errInvalidQualification)
			require.Nil(t, out)
		})
	}
	payin := qualificationPayinInput()
	payin.Payin.PayoutProjectID = payin.Payin.PayinProjectID
	require.Error(t, payin.validate())
	payin = qualificationPayinInput()
	payin.Payin.OriginalFeesCents = nil
	require.Error(t, payin.validate())

	raw, err := json.Marshal(qualificationPayoutInput())
	require.NoError(t, err)
	_, err = DecodeSandboxRefundQualificationInput(strings.NewReader(string(raw)))
	require.NoError(t, err)
	for _, body := range []string{
		string(raw[:len(raw)-1])+`,"url":"https://example.org"}`,
		string(raw[:len(raw)-1])+`,"Environment":"sandbox"}`,
		strings.Replace(string(raw), `"fee_cap_cents":300`, `"fee_cap_cents":300,"FEE_CAP_CENTS":0`, 1),
		string(raw)+"{}",
		strings.Repeat(" ", 17*1024),
	} {
		_, err := DecodeSandboxRefundQualificationInput(strings.NewReader(body))
		require.Error(t, err)
	}
}

func TestSandboxRefundQualificationPayinUsesExistingStrictReader(t *testing.T) {
	in := qualificationPayinInput()
	x := in.Payin.expectation()
	for _, valid := range []bool{true, false} {
		fields := refundPayinTestFields(x)
		if !valid {
			fields["paymentFees"] = 11
		}
		reader := newRefundPayinTestReader(t, func(w http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodGet || req.URL.Path != "/groups/test-org/merchant-payment/project/test-payin/payment/intent-test-1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(fields)
		})
		report := qualifySandboxPayin(context.Background(), reader, in.Payin)
		require.Equal(t, valid, report.AllChecksMatched())
		assertQualificationNoPermissions(t, report)
		raw, err := json.Marshal(report)
		require.NoError(t, err)
		require.NotContains(t, string(raw), x.Identity.DestNumber)
		require.NotContains(t, string(raw), x.Identity.PaymentID.String())
	}
}

func TestSandboxRefundQualificationPayoutOnlyThreeScopedReads(t *testing.T) {
	base := strings.Replace(payoutReaderFixture, "+22670000000", "+22671234567", 1)
	base = strings.Replace(base, `"fees":3,`, `"fees":3,"operatorWithdrawalFees":0,`, 1)
	for _, tc := range []struct {
		name, detail, stats, configs string
		match bool
	}{
		{"all matched", base, indicativeStatsFixture, indicativeConfigFixture, true},
		{"late failure", strings.Replace(base, "SUCCESS", "FAILED", 1), indicativeStatsFixture, indicativeConfigFixture, false},
		{"pending", strings.Replace(base, "SUCCESS", "PENDING", 1), indicativeStatsFixture, indicativeConfigFixture, false},
		{"missing operator fee", strings.Replace(base, `"operatorWithdrawalFees":0,`, "", 1), indicativeStatsFixture, indicativeConfigFixture, false},
		{"wrong payout identity", strings.Replace(base, "+22671234567", "+22671234568", 1), indicativeStatsFixture, indicativeConfigFixture, false},
		{"extra debit", strings.Replace(base, `"totalDebited":203`, `"totalDebited":204`, 1), indicativeStatsFixture, indicativeConfigFixture, false},
		{"insufficient balance", base, `{"currentBalance":202}`, indicativeConfigFixture, false},
		{"foreign configs", base, indicativeStatsFixture, strings.Replace(indicativeConfigFixture, "project_42", "elsewhere", 1), false},
		{"invalid provider JSON", `{"private":"synthetic-private-response"}`, indicativeStatsFixture, indicativeConfigFixture, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := qualificationPayoutInput()
			reader := newPayoutReaderForTest(t)
			x := in.Payout.expectation()
			prefix := "/groups/group_42/project/project_42/payout/"
			var mu sync.Mutex
			var paths []string
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				mu.Lock()
				paths = append(paths, req.URL.Path)
				mu.Unlock()
				if req.Method != http.MethodGet || req.Header.Get("x-api-key") != "test-fixture-key" || req.URL.RawQuery != "" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				switch req.URL.Path {
				case prefix+x.PayoutID:
					_, _ = w.Write([]byte(tc.detail))
				case prefix+"configs":
					_, _ = w.Write([]byte(tc.configs))
				case prefix+"stats":
					_, _ = w.Write([]byte(tc.stats))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer s.Close()
			reader.baseURL = s.URL
			report := qualifySandboxPayout(context.Background(), reader, in.Payout)
			require.Equal(t, tc.match, report.AllChecksMatched())
			assertQualificationNoPermissions(t, report)
			mu.Lock()
			gotPaths := append([]string(nil), paths...)
			mu.Unlock()
			require.Equal(t, []string{prefix+x.PayoutID, prefix+"configs", prefix+"stats"}, gotPaths)
			raw, err := json.Marshal(report)
			require.NoError(t, err)
			for _, secret := range []string{x.PayoutID, x.DestNumber, x.ProjectID, x.OrganizationID, "test-fixture-key", "synthetic-private-response"} {
				require.NotContains(t, string(raw), secret)
			}
		})
	}
}
