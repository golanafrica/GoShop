-- Sandbox documentary workflow only. Default-deny scoped assignments.
CREATE TABLE refund_financial_review_grants (
    shop_id uuid NOT NULL REFERENCES shops(id),
    user_id varchar(36) NOT NULL REFERENCES users(id),
    capability text NOT NULL CHECK (capability IN ('collector','reviewer')),
    enabled boolean NOT NULL DEFAULT false,
    PRIMARY KEY (shop_id,user_id)
);
COMMENT ON TABLE refund_financial_review_grants IS
 'Explicit per-shop administrative documentary grants; no automatic grants or public grant-management endpoint.';

-- Require a current administrator, exact active session and token digest,
-- and a scoped explicit grant. Lock rows against concurrent revocation.
-- The digest is a parameter, never written to the audit trail.
CREATE FUNCTION authorize_refund_financial_review(p_shop uuid,p_actor varchar,p_session varchar,p_digest text,p_capability text)
RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE sid uuid;
BEGIN
    IF p_capability IS NULL OR p_capability NOT IN ('read','collector','reviewer') OR p_digest IS NULL
       OR p_digest !~ '^[0-9a-f]{64}$' OR p_session IS NULL OR btrim(p_session)='' THEN
        RAISE EXCEPTION 'refund financial review forbidden' USING ERRCODE='42501';
    END IF;
    SELECT s.id INTO sid FROM users u
    JOIN user_sessions s ON s.user_id=u.id
    JOIN refund_financial_review_grants g ON g.user_id=u.id AND g.shop_id=p_shop
    WHERE u.id=p_actor AND u.role IN ('admin','super_admin') AND u.is_active AND u.status='active'
      AND (u.locked_until IS NULL OR u.locked_until<=clock_timestamp())
      AND s.session_id=p_session AND s.session_token_hash=p_digest AND s.is_active
      AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp()
      AND g.enabled AND (p_capability='read' OR g.capability=p_capability)
    FOR SHARE OF u,s,g;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'refund financial review forbidden' USING ERRCODE='42501';
    END IF;
    RETURN sid;
END
$$;

CREATE TABLE refund_financial_review_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    evidence_id uuid NOT NULL REFERENCES refund_external_review_evidence(id),
    actor_id varchar(36) NOT NULL REFERENCES users(id),
    session_record_id uuid NOT NULL, -- historical reference, not bearer token/JTI
    capability text NOT NULL CHECK (capability IN ('collector','reviewer')),
    actor_role text NOT NULL CHECK (actor_role IN ('admin','super_admin')),
    action text NOT NULL CHECK (action IN ('collected','document_accepted','document_rejected')),
    reason_code text NOT NULL,
    snapshot_sha256 text NOT NULL CHECK (snapshot_sha256 ~ '^[0-9a-f]{64}$'),
    recorded_at timestamptz NOT NULL,
    UNIQUE (evidence_id,actor_id),
    CHECK ((action='collected' AND capability='collector' AND reason_code='archive_registered')
        OR (action='document_accepted' AND capability='reviewer' AND reason_code='document_reviewed')
        OR (action='document_rejected' AND capability='reviewer' AND reason_code IN
            ('scope_mismatch','amount_mismatch','insufficient_evidence','policy_conflict','customer_credit_unproven','other_conflict')))
);
CREATE UNIQUE INDEX refund_financial_one_intake ON refund_financial_review_events(evidence_id) WHERE action='collected';

CREATE FUNCTION protect_refund_financial_review_event()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    e refund_external_review_evidence%ROWTYPE;
    current_hash text;
    current_role text;
BEGIN
    IF TG_OP <> 'INSERT' THEN
        RAISE EXCEPTION 'refund financial review events are immutable' USING ERRCODE='23514';
    END IF;
    SELECT * INTO e FROM refund_external_review_evidence WHERE id=NEW.evidence_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'refund review evidence unavailable' USING ERRCODE='23514';
    END IF;
    PERFORM 1 FROM payment_refunds WHERE id=e.refund_id AND payment_id=e.payment_id
      AND shop_id=e.shop_id AND status='requested' FOR UPDATE NOWAIT;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'refund review unavailable' USING ERRCODE='23514';
    END IF;
    SELECT refund_external_review_snapshot_hash(refund_external_review_snapshot(v)) INTO current_hash
      FROM refund_settlement_readiness v WHERE v.refund_id=e.refund_id AND v.payment_id=e.payment_id
      AND v.shop_id=e.shop_id AND v.claim_id=e.claim_id AND v.sandbox_only AND v.manual_review_required
      AND e.local_snapshot=refund_external_review_snapshot(v);
    IF NOT FOUND OR current_hash IS DISTINCT FROM NEW.snapshot_sha256
        OR current_hash IS DISTINCT FROM e.local_snapshot_sha256 THEN
        RAISE EXCEPTION 'refund review snapshot changed' USING ERRCODE='23514';
    END IF;
    -- Defense in depth: check grant, current role and session again in
    -- the append guard. Only the authenticated SQL functions are used
    -- by the application; privileged direct SQL is outside this boundary.
    SELECT u.role INTO current_role FROM users u
      JOIN user_sessions s ON s.user_id=u.id
      JOIN refund_financial_review_grants g ON g.user_id=u.id AND g.shop_id=e.shop_id
      WHERE u.id=NEW.actor_id AND u.role IN ('admin','super_admin') AND u.is_active AND u.status='active'
        AND (u.locked_until IS NULL OR u.locked_until<=clock_timestamp())
        AND s.id=NEW.session_record_id AND s.is_active AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp()
        AND g.enabled AND g.capability=NEW.capability FOR SHARE OF u,s,g;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'refund financial review forbidden' USING ERRCODE='42501';
    END IF;
    IF NEW.action='collected' THEN
        IF NEW.actor_id<>e.declared_collector_id::text OR NEW.capability<>'collector'
           OR e.recorded_at<transaction_timestamp() THEN
            RAISE EXCEPTION 'authenticated intake must accompany new evidence' USING ERRCODE='23514';
        END IF;
    ELSE
        IF NEW.capability<>'reviewer' OR NEW.actor_id=e.declared_collector_id::text
           OR NOT EXISTS (SELECT 1 FROM refund_financial_review_events a
              WHERE a.evidence_id=e.id AND a.action='collected' AND a.actor_id=e.declared_collector_id::text) THEN
            RAISE EXCEPTION 'refund evidence requires independent reviewer and authenticated intake' USING ERRCODE='23514';
        END IF;
    END IF;
    NEW.actor_role := current_role;
    NEW.recorded_at := clock_timestamp();
    RETURN NEW;
END
$$;
CREATE TRIGGER trg_refund_financial_review_event
 BEFORE INSERT OR UPDATE OR DELETE ON refund_financial_review_events
 FOR EACH ROW EXECUTE FUNCTION protect_refund_financial_review_event();
CREATE TRIGGER trg_refund_financial_review_event_no_truncate
 BEFORE TRUNCATE ON refund_financial_review_events
 FOR EACH STATEMENT EXECUTE FUNCTION protect_refund_financial_review_event();

-- Insert the archive record and authenticated intake in one transaction.
-- The 095 trigger rechecks the full exact snapshot; no rebinding legacy rows.
CREATE FUNCTION collect_refund_financial_evidence(p_shop uuid,p_payment uuid,p_refund uuid,p_claim uuid,
    p_actor varchar,p_session varchar,p_digest text,p_kind text,p_archive uuid,p_artifact text,p_snapshot text,p_collected timestamptz)
RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE
    sid uuid;
    eid uuid := gen_random_uuid();
BEGIN
    sid := authorize_refund_financial_review(p_shop,p_actor,p_session,p_digest,'collector');
    INSERT INTO refund_external_review_evidence
       (id,refund_id,payment_id,shop_id,claim_id,kind,archive_ref,declared_collector_id,
        artifact_sha256,local_snapshot_sha256,collected_at)
    VALUES (eid,p_refund,p_payment,p_shop,p_claim,p_kind,p_archive,p_actor::uuid,p_artifact,p_snapshot,p_collected);
    INSERT INTO refund_financial_review_events
       (evidence_id,actor_id,session_record_id,capability,action,reason_code,snapshot_sha256)
    VALUES (eid,p_actor,sid,'collector','collected','archive_registered',p_snapshot);
    RETURN eid;
END
$$;

CREATE FUNCTION decide_refund_financial_evidence(p_shop uuid,p_payment uuid,p_refund uuid,p_claim uuid,p_evidence uuid,
    p_actor varchar,p_session varchar,p_digest text,p_snapshot text,p_action text,p_reason text)
RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE
    sid uuid;
    event_id uuid;
BEGIN
    sid := authorize_refund_financial_review(p_shop,p_actor,p_session,p_digest,'reviewer');
    IF p_action NOT IN ('document_accepted','document_rejected') OR p_action IS NULL
       OR NOT EXISTS (SELECT 1 FROM refund_external_review_evidence e
           WHERE e.id=p_evidence AND e.refund_id=p_refund AND e.payment_id=p_payment AND e.shop_id=p_shop AND e.claim_id=p_claim) THEN
        RAISE EXCEPTION 'refund review evidence unavailable' USING ERRCODE='23514';
    END IF;
    INSERT INTO refund_financial_review_events
       (evidence_id,actor_id,session_record_id,capability,action,reason_code,snapshot_sha256)
    VALUES (p_evidence,p_actor,sid,'reviewer',p_action,p_reason,p_snapshot) RETURNING id INTO event_id;
    RETURN event_id;
END
$$;

CREATE VIEW refund_financial_review_documents AS
SELECT e.id AS evidence_id,e.shop_id,e.payment_id,e.refund_id,e.claim_id,e.kind,e.archive_ref,e.artifact_sha256,
       e.declared_collector_id,e.collected_at,e.recorded_at,e.local_snapshot_sha256,
       (v.refund_id IS NOT NULL AND e.local_snapshot=refund_external_review_snapshot(v)) IS TRUE AS current_snapshot,
       a.intakes=1 AS authenticated_intake,a.acceptances,a.rejections,
       (a.intakes=1 AND a.acceptances>=2 AND a.rejections=0) AS document_reviewed,
       FALSE AS external_evidence_verified,FALSE AS settlement_allowed
FROM refund_external_review_evidence e
LEFT JOIN refund_settlement_readiness v ON v.refund_id=e.refund_id AND v.payment_id=e.payment_id
    AND v.shop_id=e.shop_id AND v.claim_id=e.claim_id
CROSS JOIN LATERAL (
    SELECT count(*) FILTER (WHERE action='collected') AS intakes,
           count(*) FILTER (WHERE action='document_accepted') AS acceptances,
           count(*) FILTER (WHERE action='document_rejected') AS rejections
    FROM refund_financial_review_events a WHERE a.evidence_id=e.id AND a.snapshot_sha256=e.local_snapshot_sha256
) a;

CREATE VIEW refund_financial_review_status AS
SELECT i.refund_id,i.payment_id,i.shop_id,i.claim_id,i.snapshot_sha256,i.current_records,i.historical_records,
       d.authenticated_records,d.reviewed_records,d.rejected_records,
       (cardinality(i.current_kinds)=6 AND i.current_records>0 AND i.current_records=d.reviewed_records
        AND d.rejected_records=0) AS documentary_review_complete,
       TRUE AS sandbox_only,TRUE AS manual_review_required,FALSE AS evidence_authenticated,
       FALSE AS provider_treasury_verified,FALSE AS provider_finality_verified,FALSE AS actual_fees_verified,
       FALSE AS customer_credit_verified,FALSE AS exclusive_liquidity_verified,FALSE AS dispatch_allowed,
       FALSE AS settlement_allowed,FALSE AS retry_allowed,FALSE AS release_allowed,FALSE AS commission_credit_allowed
FROM refund_external_review_inventory i
CROSS JOIN LATERAL (
    SELECT count(*) FILTER (WHERE authenticated_intake) AS authenticated_records,
           count(*) FILTER (WHERE document_reviewed) AS reviewed_records,
           count(*) FILTER (WHERE rejections>0) AS rejected_records
    FROM refund_financial_review_documents d
    WHERE d.refund_id=i.refund_id AND d.payment_id=i.payment_id AND d.shop_id=i.shop_id AND d.claim_id=i.claim_id
      AND d.current_snapshot
) d;
COMMENT ON VIEW refund_financial_review_status IS
 'Two distinct reviewers per current artifact; rejection is not overridden. Documentary completion is not provider proof or settlement authorization.';
