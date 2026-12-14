ALTER TABLE wallet_freeze_job_runs
ADD COLUMN IF NOT EXISTS wallets_failed integer NOT NULL DEFAULT 0;