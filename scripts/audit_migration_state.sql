-- Read-only: run against a verified backup or intended database.
-- Never changes migration history, account balances or ledger transactions.
BEGIN READ ONLY;
SELECT to_regclass('public.schema_migrations') AS history_table,
       to_regclass('public.platform_revenue_accounts') AS revenue_accounts,
       to_regclass('public.platform_guarantee_funds') AS guarantee_funds;
-- These statements intentionally fail rather than infer unavailable tables.
SELECT version, applied_at FROM public.schema_migrations ORDER BY version;
SELECT count(*) AS revenue_account_count FROM public.platform_revenue_accounts;
SELECT id, balance_cents, total_collected_cents, updated_at
FROM public.platform_revenue_accounts ORDER BY updated_at, id;
SELECT count(*) AS guarantee_account_count FROM public.platform_guarantee_funds;
SELECT id, balance_cents, total_deposited_cents, total_withdrawn_cents, updated_at
FROM public.platform_guarantee_funds ORDER BY updated_at, id;
COMMIT;
