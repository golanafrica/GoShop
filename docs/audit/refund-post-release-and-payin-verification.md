# PR175: Post-release funding and original YengaPay pay-in verification

Stacks on #174. Migration 084 extends the reservation identity with an immutable
funding-source snapshot. Every earlier reservation was prepared against held/disputed
escrow; existing rows keep that meaning. A fully released, uniquely matched
ordinary order must show released_amount = total - original commission and the
review_required intent must own the order marker. Partial/inconsistent release,
nonordinary references and historic partial refunds remain review-only.

With full release, reserve the entire adjudicated principal plus the separate
outgoing fee ceiling from available merchant wallet funds; escrow contribution
is zero. The same wallet counter, immutability and cancellation guards apply.
Neither a ledger debit nor an escrow settlement is performed. The reservation
does not prove that the historical release was correctly accounted for: verify
ledger and commission evidence during settlement reconciliation.

## PSP evidence (strict read-only subset)

Source: [Kreezus YengaPay API documentation](https://kreezus.notion.site/DOCUMENTATION-API-YENGAPAY-KREEZUS-e9de95e48d504110aa048261a200292a).
The documented GET merchant-payment endpoint is used, not the payment-intent
status fallback. A separately configured read key with "Lire les paiements"
permission is required. The response must contain the explicit pay-in fields
documented in the incoming notification (the GET response schema itself is
not shown in the public documentation). A different or incomplete shape stays
under review until confirmed in sandbox. No permissive parsing or alternate
endpoint is assumed. The request does not use a payout project as pay-in project.

Compare net paymentAmount and paymentFees (integer XOF converted once into
GoShop cents), requiring their sum to equal stored gross and fee to match the
stored original fee. An optional totalAmount must equal the computed gross.
Zero fee must be explicitly present. Mismatch, missing fields, overflow,
wrong payer, project, environment, reference, unsupported payout operator or
non-DONE status all stop. No raw response, token, or recipient enters logs.
A single read-only GET uses bounded response size and timeout, rejects
redirects and duplicate top-level keys. No retry or live call is introduced
in existing routes. The internal usecase rechecks its local snapshot after
the network read to catch cancellation/change, without holding locks across
the network. The returned observation remains ephemeral, not durable evidence
and not dispatch permission. It must be persisted/revalidated atomically in a
future dispatch-claim PR; successful readback alone does not prove beneficiary
ownership or project liquidity.

The public documentation provides payout POST net amount and return fields
amount, fees, totalDebited and status, plus final webhook and possible later
status correction. It does not document a pre-submission fee quote, guaranteed
fee ceiling, liquidity read endpoint, or POST idempotency guarantee. Do not
infer tariff or use payout POST as a quote. The old YengaPay customer_wins path
now fails closed before provider lookup; a future authenticated admin route
must create an adjudicated request, not mark it resolved until settlement.
Other legacy/mock dispute behavior is not rewritten here.
