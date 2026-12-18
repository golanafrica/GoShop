package payment

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"Goshop/domain/entity"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const indicativeConfigFixture = `{"projectId":"project_42","configs":[{"method":"ORANGE","isActive":true,"fees":{"percentage":1.5},"limits":{"min":200,"max":2000000}}]}`
const indicativeStatsFixture = `{"currentBalance":502}`

func refundFundingSnapshot() entity.RefundPayoutPreflightSnapshot {
	now := time.Now().UTC()
	rid := uuid.New()
	return entity.RefundPayoutPreflightSnapshot{
		Identity: entity.RefundPayoutIdentity{
			RefundID: rid, PaymentID: uuid.New(), ShopID: uuid.New(), PreparedBy: uuid.New(),
			LocalReference: entity.RefundPayoutLocalReference(rid), Currency: entity.CurrencyXOF,
			AmountCents: 50000, OriginalPayinRef: "intent-1", PayinSource: "OrangeMoneyAPI",
			DestNumber: "+22671234567", PreparedAt: now.Add(-time.Minute),
			Scope: entity.RefundPayoutScope{Environment: "sandbox", OrganizationID: "group_42", ProjectID: "project_42", PaymentMethod: "ORANGE_MONEY"},
		},
		FeeCapCents: 200, MaxDebitCents: 50200, ReservedAt: now.Add(-time.Minute),
		PayinTransactionID: "YP-example", PayinPaymentIntentID: "intent-1", PayinProjectID: "payin",
		PayinObservedAt: now.Add(-time.Second), PayinRecordedAt: now.Add(-time.Second),
	}
}

func TestYengaRefundIndicativeFundingOnlyScopedGETs(t *testing.T) {
	r := newPayoutReaderForTest(t)
	s := refundFundingSnapshot()
	var paths []string
	var pathsMu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.Header.Get("x-api-key") != "test-fixture-key" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		pathsMu.Lock()
		paths = append(paths, req.URL.Path)
		pathsMu.Unlock()
		switch req.URL.Path {
		case "/groups/group_42/project/project_42/payout/configs":
			_, _ = w.Write([]byte(indicativeConfigFixture))
		case "/groups/group_42/project/project_42/payout/stats":
			_, _ = w.Write([]byte(indicativeStatsFixture))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	r.baseURL = server.URL
	got, err := r.ReadRefundPayoutIndicativeFunding(context.Background(), s)
	require.NoError(t, err)
	pathsMu.Lock()
	gotPaths := append([]string(nil), paths...)
	paths = nil
	pathsMu.Unlock()
	require.Equal(t, []string{"/groups/group_42/project/project_42/payout/configs", "/groups/group_42/project/project_42/payout/stats"}, gotPaths)
	require.EqualValues(t, 150, got.PublishedFeeBasisPoints)
	require.EqualValues(t, 50200, got.ProjectBalanceCents)
	diagnostic, ok := s.InspectIndicativeFunding(got, time.Now().UTC())
	require.True(t, ok)
	require.True(t, diagnostic.BalanceCoversApprovedMaximum)
	require.False(t, diagnostic.ProviderGuaranteesVerified)
	require.False(t, diagnostic.DispatchAllowed)
	require.False(t, diagnostic.SettlementAllowed)

	s.Identity.Scope.Environment = "production"
	_, err = r.ReadRefundPayoutIndicativeFunding(context.Background(), s)
	require.ErrorIs(t, err, ErrPayoutEvidenceUnavailable)
	pathsMu.Lock()
	gotPaths = append([]string(nil), paths...)
	pathsMu.Unlock()
	require.Empty(t, gotPaths)
}

func TestYengaRefundIndicativeFundingRejectsAmbiguity(t *testing.T) {
	s := refundFundingSnapshot()
	for _, tc := range []struct{ name, body string }{
		{"wrong project", strings.Replace(indicativeConfigFixture, "project_42", "elsewhere", 1)},
		{"missing active", strings.Replace(indicativeConfigFixture, `"isActive":true,`, "", 1)},
		{"null active", strings.Replace(indicativeConfigFixture, `"isActive":true`, `"isActive":null`, 1)},
		{"unknown operator alias", strings.Replace(indicativeConfigFixture, "ORANGE", "ORANGE_UNKNOWN", 1)},
		{"duplicate operator alias", strings.Replace(indicativeConfigFixture, `}]}`, `},{"method":"ORANGE_MONEY","isActive":true,"fees":{"percentage":1},"limits":{"min":200,"max":2000000}}]}`, 1)},
		{"duplicate nested fee", strings.Replace(indicativeConfigFixture, `"percentage":1.5`, `"Percentage":0,"percentage":1.5`, 1)},
		{"rate without exact precision", strings.Replace(indicativeConfigFixture, "1.5", "1.001", 1)},
		{"invalid min", strings.Replace(indicativeConfigFixture, `"min":200`, `"min":0`, 1)},
		{"invalid max", strings.Replace(indicativeConfigFixture, `"max":2000000`, `"max":100`, 1)},
		{"trailing object", indicativeConfigFixture+"{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := parseRefundPayoutConfigs([]byte(tc.body), s)
			require.ErrorIs(t, err, ErrPayoutEvidenceUnavailable)
			require.Nil(t, out)
		})
	}
	for _, body := range []string{`{}`, `{"currentBalance":null}`, `{"currentBalance":-1}`, `{"currentBalance":"502"}`, `{"CurrentBalance":0,"currentBalance":502}`, `{"projectId":"other","currentBalance":502}`, `{"currency":"EUR","currentBalance":502}`} {
		_, err := parseRefundPayoutBalance([]byte(body), s.Identity.Scope)
		require.ErrorIs(t, err, ErrPayoutEvidenceUnavailable)
	}
}

func TestYengaRefundReportedCostRequiresExplicitExactBreakdown(t *testing.T) {
	body := strings.Replace(payoutReaderFixture, `"fees":3,`, `"fees":3,"operatorWithdrawalFees":0,`, 1)
	cases := []struct {
		name, body string
		cap int64
		ok bool
	}{
		{"exact", body, 300, true},
		{"explicit zero fee", strings.Replace(strings.Replace(body, `"fees":3`, `"fees":0`, 1), `"totalDebited":203`, `"totalDebited":200`, 1), 0, true},
		{"absent operator fees", payoutReaderFixture, 300, false},
		{"null operator fees", strings.Replace(body, `"operatorWithdrawalFees":0`, `"operatorWithdrawalFees":null`, 1), 300, false},
		{"positive operator fees", strings.Replace(body, `"operatorWithdrawalFees":0`, `"operatorWithdrawalFees":1`, 1), 400, false},
		{"absent total", strings.Replace(body, `"totalDebited":203,`, "", 1), 300, false},
		{"unexplained debit", strings.Replace(body, `"totalDebited":203`, `"totalDebited":204`, 1), 400, false},
		{"above cap", body, 200, false},
		{"pending", strings.Replace(body, "SUCCESS", "PENDING", 1), 300, false},
		{"late failure", strings.Replace(body, "SUCCESS", "FAILED", 1), 300, false},
		{"foreign currency", strings.Replace(body, "XOF", "EUR", 1), 300, false},
		{"duplicate fees", strings.Replace(body, `"operatorWithdrawalFees":0`, `"OperatorWithdrawalFees":1,"operatorWithdrawalFees":0`, 1), 300, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newPayoutReaderForTest(t)
			exp := readerExpectation()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || req.URL.Path != "/groups/group_42/project/project_42/payout/"+exp.PayoutID {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			r.baseURL = server.URL
			result, err := r.VerifyRefundReportedCost(context.Background(), exp, tc.cap)
			if !tc.ok {
				require.ErrorIs(t, err, ErrPayoutEvidenceUnavailable)
				require.Nil(t, result)
				return
			}
			require.NoError(t, err)
			require.Equal(t, exp.AmountCents, result.PrincipalCents)
			require.Equal(t, result.PrincipalCents+result.ReportedFeeCents, result.ReportedTotalDebitCents)
			require.False(t, result.SettlementAllowed)
			require.False(t, result.RetryAllowed)
		})
	}
}
