-- Read-only audit: historical escrow auto-releases with a net credit and
-- a separate negative sweep sharing the same proof reference.
-- Candidates require review against the wallet, original escrow and payment.
-- Never automatically modify or delete old financial entries based on this report.
BEGIN READ ONLY;

SELECT
    credit.shop_id,
    credit.reference_id AS proof_id,
    credit.id AS credit_transaction_id,
    sweep.id AS sweep_transaction_id,
    credit.gross_amount_cents,
    credit.amount_cents AS net_credit_cents,
    sweep.amount_cents AS separate_sweep_cents,
    credit.balance_after_cents,
    credit.created_at
FROM wallet_transactions credit
JOIN wallet_transactions sweep
  ON sweep.shop_id = credit.shop_id
 AND sweep.reference_id = credit.reference_id
 AND sweep.reference_type = 'debt_sweep'
 AND sweep.transaction_type = 'debt_sweep'
 AND sweep.status = 'completed'
WHERE credit.status = 'completed'
  AND credit.transaction_type = 'sale_credit'
  AND credit.reference_type = 'escrow_auto_release'
  AND credit.gross_amount_cents IS NOT NULL
  AND credit.gross_amount_cents > credit.amount_cents
  AND sweep.amount_cents = -(credit.gross_amount_cents - credit.amount_cents)
  AND sweep.balance_after_cents = credit.balance_after_cents
ORDER BY credit.created_at, credit.id, sweep.id;

COMMIT;
