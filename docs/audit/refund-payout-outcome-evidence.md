# Sandbox payout outcome reconciliation evidence

The committed 088 uncertainty fence is intentionally irreversible using normal
refund cancellation. Migration 089 adds independent immutable payout-ID binding
and terminal observations. It does **not** settle the ledger, retry a transfer,
bind the legacy payout identity field, release escrow, or enable real payouts.

The internal reader contract is hypothetical: independent authenticated provider
read, same scope, local reference, PAYOUT ID, original beneficiary, currency,
principal and actual outgoing fee. A FAILED observation is not proof of the
project recredit; independent treasury evidence is required for any reported
recredit amount. Nothing accepts merchant input or a raw webhook as evidence.
There is no deployed YengaPay reader. Database triggers enforce local consistency,
freshness, one scoped identity, atomic binding/observation, and immutability;
they cannot authenticate an external service. Trusted code and DB write
privileges are a security boundary.

An exact repeat of a status/fee/recredit tuple is idempotent; distinct terminal
statuses or inconsistent amounts are retained, not overwritten. The review
is monotonic with respect to SUCCESS/FAILED evidence. Observed full recredit
is historical evidence, not permission to use funds, especially if the
same payout also has SUCCESS or recredit anomalies. No terminal status alone
authorizes accounting or release. Outgoing fee overruns remain visible and
do not reduce the promised customer principal. GoShop commission stays intact.

The public owner GET exposes only the safe diagnostic; no PSP ID, destination,
credentials or raw provider body. Reconciliation is internal and bound to the
tenant and immutable claim, independent of current owner, wallet freeze, fee
guarantee expiration or preflight freshness.

The integration test commits a real sandbox fence, instantiates a fresh
repository, reads with a frozen wallet, checks duplicate and late-correction
observations, rejects identity mismatch and direct mutations, confirms no
ledger or commission mutation, and leaves the deliberately irrevocable unique
fixture in the test database (as with other isolated test-shop fixtures).
No live payout or actual provider proof is tested. The subsequent accounting
design must establish independently verified cash movement, an atomic ledger
model and a safe compensating procedure for late corrections before release.

## Suite : journal miroir 090

Voir [journal miroir sandbox](refund-payout-shadow-journal.md). Aucune écriture réelle ni libération de fonds.
