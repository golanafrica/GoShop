-- Inventory of UNVERIFIED archived evidence, not a settlement or approval.
-- Only sandbox uncertain claims can acquire documentary records.
CREATE TABLE refund_external_review_evidence (
    id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
    refund_id uuid NOT NULL REFERENCES payment_refunds(id),
    payment_id uuid NOT NULL REFERENCES payments(id),
    shop_id uuid NOT NULL REFERENCES shops(id),
    claim_id uuid NOT NULL REFERENCES refund_payout_dispatch_claims(claim_id),
    kind text NOT NULL CHECK (kind IN ('movement_statement','actual_fees','customer_credit',
        'exclusive_liquidity','finality_policy','submission_identity')),
    archive_ref uuid NOT NULL CHECK (archive_ref <> '00000000-0000-0000-0000-000000000000'),
    declared_collector_id uuid NOT NULL CHECK (declared_collector_id <> '00000000-0000-0000-0000-000000000000'),
    artifact_sha256 text NOT NULL CHECK (artifact_sha256 ~ '^[0-9a-f]{64}$' AND artifact_sha256 <> repeat('0',64)),
    local_snapshot_sha256 text NOT NULL CHECK (local_snapshot_sha256 ~ '^[0-9a-f]{64}$'),
    local_snapshot jsonb NOT NULL,
    collected_at timestamptz NOT NULL,
    recorded_at timestamptz NOT NULL,
    UNIQUE (claim_id, artifact_sha256),
    UNIQUE (claim_id, archive_ref),
    CHECK (collected_at <= recorded_at)
);

-- Canonicalize timestamps regardless of the session TimeZone. Digest binds
-- the full diagnostic snapshot, not just net cash, status or fact count.
-- This is a change detector, not a signature or external proof.
CREATE FUNCTION refund_external_review_snapshot(v refund_settlement_readiness)
RETURNS jsonb LANGUAGE sql STABLE SET TimeZone = 'UTC' AS $$
    SELECT to_jsonb(v)
$$;

CREATE FUNCTION refund_external_review_snapshot_hash(v jsonb)
RETURNS text LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT encode(sha256(convert_to(v::text,'UTF8')),'hex')
$$;

CREATE FUNCTION protect_refund_external_review_evidence()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    current_snapshot jsonb;
    cutoff timestamptz;
BEGIN
    IF TG_OP <> 'INSERT' THEN
        RAISE EXCEPTION 'refund review evidence is immutable' USING ERRCODE='23514';
    END IF;
    -- Serialize with the existing refund evidence/fence writes. Never hold
    -- this lock during collection of external material.
    PERFORM 1 FROM payment_refunds
      WHERE id=NEW.refund_id AND payment_id=NEW.payment_id AND shop_id=NEW.shop_id
        AND status='requested' FOR UPDATE NOWAIT;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'refund review requires unresolved matching refund' USING ERRCODE='23514';
    END IF;
    SELECT refund_external_review_snapshot(v), v.evidence_cutoff
      INTO current_snapshot, cutoff
      FROM refund_settlement_readiness v
      WHERE v.refund_id=NEW.refund_id AND v.payment_id=NEW.payment_id
        AND v.shop_id=NEW.shop_id AND v.claim_id=NEW.claim_id
        AND v.sandbox_only AND v.manual_review_required;
    IF NOT FOUND OR current_snapshot IS NULL
      OR NEW.local_snapshot_sha256 IS DISTINCT FROM refund_external_review_snapshot_hash(current_snapshot) THEN
        RAISE EXCEPTION 'refund review snapshot unavailable or changed' USING ERRCODE='23514';
    END IF;
    NEW.recorded_at := clock_timestamp();
    IF NEW.collected_at IS NULL OR NEW.collected_at < cutoff OR NEW.collected_at > NEW.recorded_at THEN
        RAISE EXCEPTION 'refund evidence collection time outside current review' USING ERRCODE='23514';
    END IF;
    -- No client-supplied snapshot or approval fields are trusted.
    NEW.local_snapshot := current_snapshot;
    RETURN NEW;
END
$$;
CREATE TRIGGER trg_refund_external_review_evidence
    BEFORE INSERT OR UPDATE OR DELETE ON refund_external_review_evidence
    FOR EACH ROW EXECUTE FUNCTION protect_refund_external_review_evidence();
CREATE TRIGGER trg_refund_external_review_evidence_no_truncate
    BEFORE TRUNCATE ON refund_external_review_evidence
    FOR EACH STATEMENT EXECUTE FUNCTION protect_refund_external_review_evidence();

-- Inventory counts distinguish currently matching local snapshots from old
-- historical records. Even all six kinds present cannot change any permission.
CREATE VIEW refund_external_review_inventory AS
SELECT v.refund_id,v.payment_id,v.shop_id,v.claim_id,v.evidence_cutoff,h.snapshot_sha256,
    COALESCE(a.current_kinds,ARRAY[]::text[]) AS current_kinds,
    a.total_records,a.current_records,a.total_records-a.current_records AS historical_records,
    v.outcome_status,TRUE AS manual_review_required,TRUE AS sandbox_only,
    FALSE AS evidence_authenticated,FALSE AS provider_treasury_verified,
    FALSE AS provider_finality_verified,FALSE AS actual_fees_verified,
    FALSE AS customer_credit_verified,FALSE AS exclusive_liquidity_verified,
    FALSE AS dispatch_allowed,FALSE AS settlement_allowed,FALSE AS retry_allowed,
    FALSE AS release_allowed,FALSE AS commission_credit_allowed
FROM refund_settlement_readiness v
CROSS JOIN LATERAL (SELECT refund_external_review_snapshot(v) AS snapshot) s
CROSS JOIN LATERAL (SELECT refund_external_review_snapshot_hash(s.snapshot) AS snapshot_sha256) h
CROSS JOIN LATERAL (
    SELECT count(*) AS total_records,
        count(*) FILTER (WHERE e.local_snapshot=s.snapshot) AS current_records,
        array_agg(DISTINCT e.kind ORDER BY e.kind) FILTER (WHERE e.local_snapshot=s.snapshot) AS current_kinds
    FROM refund_external_review_evidence e
    WHERE e.refund_id=v.refund_id AND e.payment_id=v.payment_id AND e.shop_id=v.shop_id AND e.claim_id=v.claim_id
) a;
COMMENT ON TABLE refund_external_review_evidence IS
    'Unverified references to evidence archived externally; SHA-256 is identification only. Not authenticated proof, reviewer approval, or financial posting.';
COMMENT ON VIEW refund_external_review_inventory IS
    'Sandbox documentary checklist, stale records retained; current means local snapshot match only. No real financial permission.';
