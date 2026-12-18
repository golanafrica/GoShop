# Refund principal reservation — internal only

This PR builds on the owner-only intent and escrow fence (#166–168).

- An explicit internal operation verifies the current active owner, locks the
  payment, order, refund, escrow and merchant wallet, and recomputes the funding
  split. Only the first refund of one matched ordinary-order payment and one
  held (not released or disputed) escrow is eligible.
- It records the complete principal allocation, immutable original gross,
  original fees, original commission and proportional commission reversal.
  The original escrow remains fenced by its refund marker.
- Any necessary merchant contribution is reserved in a separate wallet pool
  (refund_reserved_cents). It is neither an ordinary tontine hold nor a wallet
  balance debit. PostgreSQL rejects a balance decrease that would consume
  either pool while a refund reservation is active. The refund quote subtracts
  both pools from available merchant funds; the owner view exposes reserved
  principal separately and never claims it is dispatchable.
- One refund has at most one reservation; the row and wallet counter are
  transactionally coupled. An insert conflict cannot increment the counter.
  Idempotent retry returns the existing immutable principal allocation.
- The only release path is cancellation of the unsent requested refund. Its
  reservation release, status and order marker are committed atomically.
  Cancellation is idempotent. A standalone release cannot commit.

No payment is submitted, no refund amount is finalized, no commission ledger
entry is booked, no PSP fee is guessed, and no public reservation endpoint or
scheduler is exposed. Outgoing payout fee ownership still needs confirmation;
after-release principal requires a separate verified platform commission
funding path. Before exposing this operation, wire the separate pool into
all displayed availability and debit/clawback calculations (the DB constraint
already fails closed), confirm provider/project liquidity and immutable outbound
identity. A future settlement path must explicitly evolve the status fence
and record the accounting/financial outcome atomically.
