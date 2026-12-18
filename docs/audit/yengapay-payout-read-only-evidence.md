# YengaPay PAYOUT: evidence reader (no dispatch)

## Confirmed contract

The provider's full Notion integration document distinguishes PAYOUT
(YPPO... identifiers) from merchant cash-out (YPCO... identifiers). The
PAYOUT webhook examples contain projectId, amount, fees, currency,
paymentMethod, destNumber and status. The API reference documents a GET
for one payout, under the organization and PAYOUT project.

Sources:
- https://kreezus.notion.site/DOCUMENTATION-API-YENGAPAY-KREEZUS-e9de95e48d504110aa048261a200292a
- https://docs.yengapay.com/docs/api-reference/get-payout-by-id/
- https://docs.yengapay.com/docs/guides/payouts/

Do not use any example credential from documentation. Use a dedicated,
least-privilege read credential for the intended PAYOUT project and
environment. This is infrastructure only; no caller, public endpoint,
refund dispatch or scheduler is activated.

## Fail-closed policy

The local expectation (not webhook data) must include the environment,
organization ID, PAYOUT project ID, PAYOUT ID, amount, recipient number,
payment method and currency. A successful GET is accepted as an observation
only when the response correlates with these values. Monetary values use
the existing GoShop hundredths-of-XOF representation; never floats.

Missing, malformed, duplicate or inconsistent fields, HTTP failures (even
404), timeout, redirect or cancellation yield unknown evidence. An unknown
outcome NEVER permits a new payout or financial reversal. The actual GET
payload must still be verified against authenticated sandbox fixtures:
the published webhook example is not by itself proof of every GET field.
Total debit, if absent, remains unknown. FAILED does not prove a specific
net project balance movement; SUCCESS can be corrected later.

## Remaining work before enabling refunds

1. Persist immutable outbound identity, project, environment, recipient and
   permitted fee budget; keep it distinct from the original incoming payment.
2. Reserve funding and the applicable fee ceiling atomically in the ledger;
   confirm the business rule for outgoing fees.
3. Implement a durable unique dispatch claim and fail-closed ambiguous
   execution handling; no automatic retry of POST.
4. Correlate signed payout notifications and read back via this reader;
   store each observation and quarantine conflicting outcomes.
5. Finalize refund, escrow and commission accounting atomically only after
   verified evidence; reconcile later corrections without double credit.
6. Verify actual sandbox response shape, fee semantics, project-scoped
   signature secret, and run failure-injection and concurrency tests.

The webhook documented for the PAYOUT project is not evidence that
the existing merchant cash-out endpoint delivers identical notifications.
