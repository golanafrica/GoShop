# Refund merchant-fault funding (PR174)

## Confirmed business rules

For an explicitly adjudicated merchant-at-fault refund:
- Pay the customer the entire approved refund principal (gross for a full refund).
- Do not reverse the original GoShop commission or advance platform funds.
- The merchant bears non-returned incoming provider fees and all outgoing refund fees.
- Without a recorded, matching platform-admin finding, including amicable cancellation, GoShop error, or contested responsibility, stop for manual review.
- If merchant funds are insufficient, do not submit.

Example (amounts illustrative, not YengaPay fee rates): original payment 50,000, original fee 1,000, commission 1,000, outgoing fee ceiling 500. Customer receives 50,000; held escrow contributes its merchant net portion 48,000; merchant wallet must cover 2,000 principal plus 500 fee ceiling. GoShop keeps its 1,000 commission. With already-released escrow, the merchant wallet would need 50,500, not another separate original fee debit. Post-release reservations remain review-only in this PR.

## Implementation boundaries

Migration 083 records an immutable admin finding bound to refund, approved amount, payment, shop and matching open dispute. The outgoing fee ceiling and its approval basis are required explicitly, not inferred or a guarantee of the real provider fee. The wallet reservation contains separate principal and fee ceiling components. Existing provisional holds from migration 081 are not rewritten; review/cancel them before opening a new adjudicated request. Owner cancellation is blocked after adjudication. The existing internal cancellation capability is for administrative review of unsent requests only; public administrative routes are not added here.

The fee budget is neither a ledger debit nor provider cash availability. Pending a new authenticated administrative handling path, tariff evidence, beneficiary verification, payout project liquidity, verified dispatch and settlement, and durable handling of success/failure and corrections, the actual refund remains unsubmitted. Do not enable the legacy dispute refund path or mark an order refunded on local reservation. This PR does not automate refunds and does not use the former proportional commission policy for new requests.
