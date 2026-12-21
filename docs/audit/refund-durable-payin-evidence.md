# PR177: durable original YengaPay pay-in evidence

Depends on #176 and prior refund funding/identity migrations. The existing
internal VerifyRefundPayinByOwner now returns only after committing normalized
proof and a timestamped successful observation. It never creates a hold or
payout identity, sends cash out, changes refund/dispute state, or debits funds.
No HTTP route, live key or automated provider invocation is introduced.

- The reader is the existing strict, trusted read-only YengaPay adapter.
  The capture verifies the same scope, pay-in reference, currency/method and
  gross/net/fee identities; no raw response, key or duplicate phone is stored.
- DB eligibility requires a matching active owner (including the owner who
  prepared the identity and reservation), open adjudicated dispute for a first full refund, immutable
  reservation, unique order payment and escrow, matching payout candidate,
  no previous payout, and sufficient local wallet coverage. A wallet counter
  must equal the aggregate of active refund reservations, and the unfrozen
  balance must cover existing holds, debt and reservations.
- Migration 086 stores canonical facts once, uniquely binds scoped transaction
  and intent IDs to one refund, and appends successful observations keyed by
  refund and observation time. Exact timestamp replays are idempotent. A
  conflicting proof or reuse after cancellation requires manual review.
  Observations may be at most 2 minutes old (5 seconds future clock tolerance)
  when written. Database timestamps are distinct from reader timestamps.
- Local eligibility is rechecked after the network call and under short
  transaction locks by both insertion triggers; NOWAIT conflicts fail closed.
  The fact and observation commit together or neither is returned. A cancelled
  refund retains its proof as historical data, not eligibility. No ordinary
  delete path exists; cancelled never-submitted records allow retention/test
  cleanup consistent with earlier reservation/identity migrations.
- This is proof of an observed pay-in, not external payout liquidity, guaranteed
  outgoing fee ceiling, beneficiary ownership beyond the observed original
  number, or a crash-safe dispatch claim. A future claim must obtain a fresh
  read and verify current funding again; historical observations cannot authorize
  a payout. The documented GET response contract still requires sandbox
  confirmation. Production payouts remain disabled.
