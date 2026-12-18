# YengaPay outbound payout outcome conflicts

## Provider contract and scope

The supplied YengaPay documentation says that payout project notifications use
`payout.success` or `payout.failed` with signed body status `SUCCESS` or
`FAILED`. It describes a possible late SUCCESS → FAILED correction and an
automatic refund of the provider project's amount and fees on FAILED.

This is not proof that a merchant cash-out or a customer refund has the same
settlement contract. GoShop's withdrawal path currently stores the ID returned
by the merchant cash-out API. The webhook must contain that exact signed
`id`. Do not infer it from a payment intent or operator transaction reference.
The exact payout/cash-out request and response examples, webhook fields,
project scope and status lookup still need provider confirmation.

## Operational response

Contradictory terminal evidence is saved under the withdrawal row lock using
the existing `reconciliation_required` status and a
`payout_outcome_conflict: previous=... reported=...` failure reason.
Prior amounts, settlement timestamp and operator transaction ID are preserved.
Replays do not clear the quarantine. The automatic compensation scheduler
does not select reconciliation-required withdrawals.

Read-only triage query for operators:

```sql
SELECT id, shop_id, provider_ref, amount, fees, net_amount,
       status, failure_reason, processed_at, updated_at
FROM withdrawals
WHERE status = 'reconciliation_required'
  AND failure_reason LIKE 'payout_outcome_conflict: %'
ORDER BY updated_at DESC;
```

Compare the exact outbound transaction, project, recipient, amount, provider
fees, provider balance movements and GoShop debit/reversal ledger before any
authorized accounting adjustment. Provider-side recredit is not itself a
GoShop wallet credit. Never re-dispatch a refund or withdrawal on this evidence
alone.

If database persistence or commit fails, the endpoint reports an error rather
than falsely acknowledging reconciliation. Delivery retry behavior must still
be confirmed with the provider and the operations team must monitor failures.
This change does not implement a payout inbox, an automatic reconciliation
engine, a new admin notification or an executable refund.
