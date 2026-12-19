-- Run AFTER all migrations, as the database migration owner/operator.
-- Explicit baseline grants for a fresh restricted GoShop runtime LOGIN
-- that inherits goshop_refund_runtime. No login/password is created here.
-- Review operational rights for your installation; rerun after new migrations.
BEGIN;
DO $$
DECLARE r record;
BEGIN
 FOR r IN SELECT c.relname,c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
    WHERE n.nspname='public' AND c.relkind IN ('r','p','v','m','S')
      AND c.relname NOT IN ('refund_external_review_evidence','refund_financial_review_events','refund_financial_review_grants','refund_financial_totp_state','refund_financial_stepups','refund_financial_grant_history','refund_archive_trusted_keys','refund_archive_attestations','schema_migrations','refund_financial_stepup_audit','refund_financial_review_status','refund_financial_review_documents','refund_external_review_inventory')
 LOOP
  IF r.relkind='S' THEN
   EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE public.%I TO goshop_refund_runtime',r.relname);
  ELSIF r.relkind IN ('v','m') THEN
   EXECUTE format('GRANT SELECT ON TABLE public.%I TO goshop_refund_runtime',r.relname);
  ELSE
   EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE public.%I TO goshop_refund_runtime',r.relname);
  END IF;
 END LOOP;
END
$$;
COMMIT;
