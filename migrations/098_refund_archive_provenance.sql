-- PR192: authenticated archive custody, NOT native PSP evidence or settlement.
-- Offline trust bootstrap. No default keys, no API to register or replace keys.
CREATE TABLE refund_archive_trusted_keys (
    id uuid PRIMARY KEY CHECK(id <> '00000000-0000-0000-0000-000000000000'),
    shop_id uuid NOT NULL REFERENCES shops(id),
    kind text NOT NULL CHECK(kind IN ('movement_statement','actual_fees','customer_credit',
        'exclusive_liquidity','finality_policy','submission_identity')),
    custodian_ref uuid NOT NULL CHECK(custodian_ref <> '00000000-0000-0000-0000-000000000000'),
    public_key bytea NOT NULL UNIQUE CHECK(octet_length(public_key)=32 AND public_key<>decode(repeat('00',32),'hex')),
    valid_from timestamptz NOT NULL,
    valid_until timestamptz NOT NULL,
    registered_at timestamptz NOT NULL,
    registered_by_db_role text NOT NULL,
    revoked_at timestamptz,
    revoked_by_db_role text,
    CHECK(valid_until>valid_from),
    CHECK((revoked_at IS NULL)=(revoked_by_db_role IS NULL))
);
CREATE FUNCTION protect_refund_archive_key()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='INSERT' THEN
        IF NEW.revoked_at IS NOT NULL OR NEW.revoked_by_db_role IS NOT NULL
           OR NEW.valid_until<=clock_timestamp() THEN
            RAISE EXCEPTION 'invalid archive trust key' USING ERRCODE='23514';
        END IF;
        NEW.registered_at:=clock_timestamp();
        NEW.registered_by_db_role:=session_user;
        RETURN NEW;
    END IF;
    IF TG_OP='UPDATE' THEN
        IF OLD.revoked_at IS NOT NULL OR NEW.revoked_at IS NULL
           OR (NEW.id,NEW.shop_id,NEW.kind,NEW.custodian_ref,NEW.public_key,NEW.valid_from,NEW.valid_until,
               NEW.registered_at,NEW.registered_by_db_role)
              IS DISTINCT FROM
              (OLD.id,OLD.shop_id,OLD.kind,OLD.custodian_ref,OLD.public_key,OLD.valid_from,OLD.valid_until,
               OLD.registered_at,OLD.registered_by_db_role) THEN
            RAISE EXCEPTION 'archive trust key is immutable except one-way revocation' USING ERRCODE='23514';
        END IF;
        NEW.revoked_at:=clock_timestamp();
        NEW.revoked_by_db_role:=session_user;
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'archive trust key is immutable; revoke instead' USING ERRCODE='23514';
END
$$;
CREATE TRIGGER trg_refund_archive_key_guard BEFORE INSERT OR UPDATE OR DELETE ON refund_archive_trusted_keys
 FOR EACH ROW EXECUTE FUNCTION protect_refund_archive_key();
CREATE TRIGGER trg_refund_archive_key_no_truncate BEFORE TRUNCATE ON refund_archive_trusted_keys
 FOR EACH STATEMENT EXECUTE FUNCTION protect_refund_archive_key();

-- Only the Go verifier checks Ed25519 and hashes presented bytes. This
-- journal stores bounded signature/metadata, never artifact bytes or secrets.
CREATE TABLE refund_archive_attestations (
    id uuid PRIMARY KEY CHECK(id <> '00000000-0000-0000-0000-000000000000'),
    evidence_id uuid NOT NULL REFERENCES refund_external_review_evidence(id),
    key_id uuid NOT NULL REFERENCES refund_archive_trusted_keys(id),
    artifact_sha256 text NOT NULL CHECK(artifact_sha256 ~ '^[0-9a-f]{64}$'),
    snapshot_sha256 text NOT NULL CHECK(snapshot_sha256 ~ '^[0-9a-f]{64}$'),
    issued_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    signature bytea NOT NULL CHECK(octet_length(signature)=64),
    reviewer_id varchar(36) NOT NULL REFERENCES users(id),
    stepup_id uuid NOT NULL REFERENCES refund_financial_stepups(id),
    verified_at timestamptz NOT NULL,
    CHECK(issued_at=date_trunc('second',issued_at) AND expires_at=date_trunc('second',expires_at)),
    CHECK(expires_at>issued_at AND expires_at<=issued_at+interval '24 hours'),
    CHECK(issued_at<=verified_at AND verified_at<expires_at AND verified_at<=issued_at+interval '10 minutes')
);
CREATE INDEX refund_archive_attestations_evidence_idx ON refund_archive_attestations(evidence_id,verified_at DESC);
CREATE FUNCTION protect_refund_archive_attestation()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    e refund_external_review_evidence%ROWTYPE;
    k refund_archive_trusted_keys%ROWTYPE;
BEGIN
    IF TG_OP<>'INSERT' THEN RAISE EXCEPTION 'archive attestation is immutable' USING ERRCODE='23514'; END IF;
    SELECT * INTO e FROM refund_external_review_evidence WHERE id=NEW.evidence_id;
    IF NOT FOUND THEN RAISE EXCEPTION 'archive evidence unavailable' USING ERRCODE='23514'; END IF;
    PERFORM 1 FROM payment_refunds WHERE id=e.refund_id AND payment_id=e.payment_id AND shop_id=e.shop_id
       AND status='requested' FOR UPDATE NOWAIT;
    IF NOT FOUND THEN RAISE EXCEPTION 'archive evidence unavailable' USING ERRCODE='23514'; END IF;
    SELECT * INTO k FROM refund_archive_trusted_keys WHERE id=NEW.key_id AND shop_id=e.shop_id AND kind=e.kind FOR SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'archive key scope mismatch' USING ERRCODE='23514'; END IF;
    NEW.verified_at:=clock_timestamp();
    IF k.revoked_at IS NOT NULL OR NEW.issued_at<k.valid_from OR NEW.issued_at<date_trunc('second',k.registered_at)
       OR NEW.expires_at>k.valid_until OR NEW.verified_at>=k.valid_until
       OR NEW.issued_at<date_trunc('second',e.collected_at)
       OR NEW.artifact_sha256<>e.artifact_sha256 OR NEW.snapshot_sha256<>e.local_snapshot_sha256
       OR NOT EXISTS(SELECT 1 FROM refund_financial_review_documents d WHERE d.evidence_id=e.id AND d.current_snapshot)
       OR NOT EXISTS(SELECT 1 FROM refund_financial_review_events a WHERE a.evidence_id=e.id AND a.action='collected'
            AND a.actor_id=e.declared_collector_id::text AND a.snapshot_sha256=e.local_snapshot_sha256 AND a.stepup_id IS NOT NULL)
       OR NEW.reviewer_id=e.declared_collector_id::text THEN
        RAISE EXCEPTION 'archive attestation requires current strongly authenticated intake and matching trust scope' USING ERRCODE='23514';
    END IF;
    -- Defense in depth: same live reviewer/session/factor/scope as PR191.
    IF NOT EXISTS(
        SELECT 1 FROM refund_financial_stepups a JOIN refund_financial_review_grants g ON g.shop_id=a.shop_id AND g.user_id=a.actor_id
        JOIN users u ON u.id=a.actor_id JOIN user_sessions s ON s.id=a.session_record_id AND s.user_id=u.id
        JOIN user_2fa f ON f.user_id=u.id JOIN refund_financial_totp_state t ON t.user_id=u.id
        WHERE a.id=NEW.stepup_id AND a.shop_id=e.shop_id AND a.actor_id=NEW.reviewer_id
          AND a.purpose='review' AND a.capability='reviewer' AND a.issued_at<=NEW.verified_at AND a.expires_at>NEW.verified_at
          AND g.enabled AND g.capability='reviewer' AND g.revision=a.grant_revision
          AND u.role IN ('admin','super_admin') AND u.is_active AND u.status='active'
          AND (u.locked_until IS NULL OR u.locked_until<=NEW.verified_at)
          AND s.is_active AND s.revoked_at IS NULL AND s.expires_at>NEW.verified_at
          AND f.is_enabled AND f.id=a.factor_id AND f.enabled_at=a.factor_enabled_at
          AND encode(sha256(convert_to(f.secret_encrypted,'UTF8')),'hex')=a.factor_fingerprint
          AND (f.locked_until IS NULL OR f.locked_until<=NEW.verified_at)
          AND (t.locked_until IS NULL OR t.locked_until<=NEW.verified_at) AND t.last_step=a.totp_step
    ) THEN RAISE EXCEPTION 'archive reviewer step-up required' USING ERRCODE='42501'; END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER trg_refund_archive_attestation_guard BEFORE INSERT OR UPDATE OR DELETE ON refund_archive_attestations
 FOR EACH ROW EXECUTE FUNCTION protect_refund_archive_attestation();
CREATE TRIGGER trg_refund_archive_attestation_no_truncate BEFORE TRUNCATE ON refund_archive_attestations
 FOR EACH STATEMENT EXECUTE FUNCTION protect_refund_archive_attestation();

COMMENT ON TABLE refund_archive_trusted_keys IS 'Offline provisioned per-shop per-kind Ed25519 archive custodian keys; not a native PSP signing contract.';
COMMENT ON TABLE refund_archive_attestations IS 'Immutable archive provenance journal. Cryptography checked by the Go service; no provider assertion, finality or payout authorization.';
