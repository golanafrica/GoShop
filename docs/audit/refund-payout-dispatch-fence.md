# Refund payout one-shot fence (sandbox rehearsal)

This extends the read-only preflight. It does not enable payout dispatch and
does not implement a YengaPay guarantee reader. The provider guarantee interface
is a hypothetical contract, not a claim about documented YengaPay behavior.
Production scope is rejected by the use case, repository and SQL constraint.

## State and invariants

- A freshly verified full refund with established merchant fault, protected
  principal, preserved GoShop commission, and reserved outgoing fees is required.
- A trusted reader must prove a matching fee ceiling and exclusive remote debit
  reservation. Local state and owner are rechecked under short database locks
  after the reader returns. The claim consumes its refund reference and scoped
  guarantee IDs once; duplicates never return success to execute again.
- `prepared`: no submission could have started. Only the internal unsent
  cancellation operation can atomically cancel the claim and release the hold.
- `submission_uncertain`: committed before any future network submission.
  No retry, automatic compensation, cancellation, hold release or reset even
  after guarantee expiry. A missing commit acknowledgement does not authorize
  any submission. A distinct future verified reconciliation path is needed.
- `cancelled_unsubmitted`: terminal, with refund cancelled and hold released.

The claim stores amounts, scope and observation references, not credentials,
raw provider responses or the customer's phone number. The owner GET exposes
the claim status and blocker; dispatch remains false. Neither internal
operation is wired to a public route or scheduler, nor can it send funds.

## Verification

The PostgreSQL test races two claims against one refund, validates a missing
or excessive guarantee, checks the public read, rejects direct hold release
and claim-only cancellation, tests an uncertainty marker and duplicate/cancel
rejection within a transaction, rolls back, and tests safe unsent cancellation.
A real committed uncertain payout recovery, signed outcome settlement, and
late SUCCESS-to-FAILED correction require a separate reconciliation design.
No migration backfill or production execution is part of this change.

## Follow-up

[Migration 089 outcome evidence](refund-payout-outcome-evidence.md) rehearses committed uncertainty and records immutable terminal observations without settling funds.
