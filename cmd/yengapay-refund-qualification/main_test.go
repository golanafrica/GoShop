package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestQualificationCommandRefusesInvalidInputsAndArgs(t *testing.T) {
	for _, tc := range []struct{
		name string
		args []string
		body string
	}{
		{"no input", nil, ""},
		{"production", nil, `{"environment":"production"}`},
		{"overridden URL", nil, `{"environment":"sandbox","url":"https://example.org"}`},
		{"command argument", []string{"--send"}, "{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, diagnostic bytes.Buffer
			calls := 0
			code := run(context.Background(), tc.args, strings.NewReader(tc.body), &out, &diagnostic, func(string) string {
				calls++
				return "synthetic-secret"
			})
			if code != 2 || calls != 0 || out.Len() != 0 || strings.Contains(diagnostic.String(), "synthetic-secret") {
				t.Fatalf("invalid input was not rejected before reading credentials: code=%d calls=%d", code, calls)
			}
		})
	}
}

func TestQualificationCommandNeverFallsBackToGenericKeys(t *testing.T) {
	var out, diagnostic bytes.Buffer
	body := `{"environment":"sandbox","payout":{"organization_id":"org","project_id":"payout","payout_id":"YPPO-synthetic","payment_method":"ORANGE_MONEY","dest_number":"+22671234567","principal_cents":50000,"fee_cap_cents":0}}`
	var names []string
	code := run(context.Background(), nil, strings.NewReader(body), &out, &diagnostic, func(name string) string {
		names = append(names, name)
		return ""
	})
	if code != 2 || len(names) != 1 || names[0] != "GOSHOP_YENGA_SANDBOX_PAYOUT_READ_KEY" || out.Len() != 0 {
		t.Fatalf("missing dedicated key was not rejected: code=%d queried=%v", code, names)
	}
}
