# Refund principal reservation: wallet availability (P0)

Depends on PR #171 and migration 081. The dedicated refund counter is not an ordinary
hold or a debit and does not change ledger balance.

- Every merchant-wallet read (including admin and paginated grace-period queries)
  loads the dedicated counter. Generic writes do not set it, and fail if their
  reservation snapshot is stale. Only the reservation lifecycle owns the counter.
- Available = max(0, balance - ordinary held - refund reserved - debt). Calculation
  uses checked comparisons rather than a potentially wrapping signed subtraction.
- Payout, generic debit, commission and clawback cannot consume either hold pool.
  Partial clawback records the unfunded part as debt. Ordinary release changes
  only ordinary held funds. Existing debt sweep policy remains conservative;
  no new debt policy is introduced in this PR.
- Wallet GET exposes the separate reserve; database read errors are not reported
  as an empty wallet. Reconciliation exposes the counter separately from ledger
  and ordinary held. Reserve alone is not a ledger discrepancy.
- No provider dispatch, payout fee policy, commission reversal posting or
  release-on-settlement is introduced. Keep refund execution disabled.
