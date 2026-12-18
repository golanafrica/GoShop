# Refund PAYOUT preparation — no dispatch

Depends on #171 (principal reserve) and #172 (wallet availability). The
separate read-only PAYOUT evidence client in #170 is a future consumer;
no provider code is invoked here.

- One immutable local reference per refund, derived from its UUID. It is
  a GoShop correlation key, NOT a guarantee that a provider POST is idempotent.
- A new record requires an existing active principal reservation and
  revalidates its accounting, tenant and current owner under the existing
  lock order. No hold is made implicitly. The record snapshots the amount,
  XOF, environment, organization, project, proposed payment method and
  original pay-in reference, separately from the outbound provider ID.
- The candidate recipient is limited to matching persisted Burkina Faso
  pay-in metadata and customer phone. No user-supplied destination or
  seed fallback. These local records DO NOT establish payer ownership;
  the project, beneficiary, method mapping and provider response must be
  independently checked before enabling a transfer. Other countries,
  unsupported or ambiguous beneficiary records require review.
- A nullable provider_payout_id column and scoped unique index distinguish
  PAYOUT (YPPO...) from the original pay-in and merchant cash-out (YPCO...).
  A DB CHECK requires the field to remain NULL until a later migration
  implements a safe, one-time binding to an actual durable dispatch claim.
  Do not backfill from provider_ref (legacy refund rows may contain pay-in IDs).
- Replays reuse the same identity only with matching immutable metadata.
  A changed scope, recipient, amount or recorded payment is a conflict or
  review case, not a second transfer. Cancellation retains the identity
  while releasing principal; the cancelled refund is no longer eligible.
- The owner view exposes only the local reference and a funding blocker.
  No phone, project secrets, payout ID, send permission, refund completion or
  actual money movement is returned. No API, worker or scheduler calls this
  internal operation. PostgreSQL forbids external ID assignment and identity
  mutation. No fake external ID or outgoing fee budget is invented.

Next: verified project liquidity and fee funding, independent payer
verification, explicit durable dispatch claim, safe one-time PAYOUT ID
binding and read-back settlement. No automatic POST retry.
