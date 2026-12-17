package payment

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestYengaRefund_NoCashOutBeforeVerifiedSettlement(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	p := &YengaPayProvider{
		baseURL: server.URL, httpClient: server.Client(),
		apiKey: "test", organizationID: "group", projectID: "project",
	}

	err := p.Refund(context.Background(), "pay-in", 50000, "+22670000000", "ORANGE")
	var rejection *ErrRefundDefinitive
	if !errors.As(err, &rejection) {
		t.Fatalf("expected definite pre-dispatch rejection, got %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("refund dispatched %d cash-outs", calls.Load())
	}
}
