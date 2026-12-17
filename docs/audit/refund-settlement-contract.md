# Refund accounting policy and operational guard (audit PR-05C)

## Validated by GoShop owner

- Customer refund is the requested gross amount; the merchant bears original YengaPay fees that are not returned.
- Reverse the GoShop commission proportionally to the refunded amount, using cumulative integer floor rounding.
- Do not advance money on behalf of a merchant with insufficient available funds; wait for funding.
- Outgoing payout fees and terminal provider confirmation still require an authoritative PSP contract.

## Owner management
- POST /api/payments/{id}/refund: owner only, records intent.
- GET /api/payments/{id}/refunds/{refund_id}: owner only, retrieves status and provisional funding quote when the original ordinary order/payment/escrow values match.
- POST /api/payments/{id}/refunds/{refund_id}/cancel: owner only, idempotently cancels an unsubmitted intent and clears its matching hold. HTTP 204. The cancellation actor and time are persisted; ambiguous provider outcomes are not cancellable.

## Funding estimates (no money moved)

Original gross G, stored original PSP fees F, original commission C, refund R, commission reversal CR = floor(C*(prior+R)/G)-floor(C*prior/G).

Before release, escrow contributes min(R, G-F-(C-CR)); merchant wallet covers the remainder. After release, merchant contributes R-CR and platform contributes CR. No double charging original fees. Available merchant wallet excludes held funds, existing debt and frozen balances. Outstanding merchant contribution produces merchant_funds_required. Quotes are available for first requests on uniquely matched ordinary-order escrows only; historical partial refunds and credit/tontine remain review-only.

A quote is not a reserved balance, evidence of provider fees, commission collection, external liquidity, or authorization to dispatch. No outgoing transfer fee is assumed. dispatch_allowed is always false until the funding reservation and verified provider settlement path exist. Do not enable a real refund sender without an authoritative payout response and status-correlation contract.
