// Command yengapay-refund-qualification checks existing sandbox records.
// It is deliberately not wired into the API, workers or CI/live secrets.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"Goshop/infrastructure/payment"
)

func run(ctx context.Context, args []string, input io.Reader, output, diagnostic io.Writer, getenv func(string) string) int {
	if len(args) != 0 {
		_, _ = fmt.Fprintln(diagnostic, "Expected sandbox qualification JSON on stdin; no arguments accepted.")
		return 2
	}
	in, err := payment.DecodeSandboxRefundQualificationInput(input)
	if err != nil {
		_, _ = fmt.Fprintln(diagnostic, "Invalid sandbox qualification JSON.")
		return 2
	}
	keyName := "GOSHOP_YENGA_SANDBOX_PAYOUT_READ_KEY"
	if in.Payin != nil {
		keyName = "GOSHOP_YENGA_SANDBOX_PAYIN_READ_KEY"
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	report, err := payment.RunSandboxRefundQualification(ctx, in, getenv(keyName))
	if err != nil {
		_, _ = fmt.Fprintln(diagnostic, "Cannot start sandbox qualification; check dedicated read credential and input.")
		return 2
	}
	enc := json.NewEncoder(output)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		_, _ = fmt.Fprintln(diagnostic, "Cannot write qualification report.")
		return 2
	}
	if !report.AllChecksMatched() {
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}
