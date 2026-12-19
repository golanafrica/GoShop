-- Financial documentary step-up only. No real settlement or automatic grant.
ALTER TABLE refund_financial_review_grants DROP CONSTRAINT refund_financial_review_grants_capability_check;
ALTER TABLE refund_financial_review_grants ADD CONSTRAINT refund_financial_review_grants_capability_check
 CHECK (capability IN ('collector','reviewer','grant_manager'));
ALTER TABLE refund_financial_review_grants ADD COLUMN revision bigint NOT NULL DEFAULT 1 CHECK (revision>0);
ALTER TABLE refund_financial_review_grants ADD COLUMN change_id uuid NOT NULL DEFAULT gen_random_uuid();

CREATE TABLE refund_financial_totp_state (
 user_id varchar(36) PRIMARY KEY REFERENCES users(id),
 last_step bigint NOT NULL DEFAULT -1 CHECK (last_step>=-1),
 failed_attempts integer NOT NULL DEFAULT 0 CHECK (failed_attempts BETWEEN 0 AND 5),
 locked_until timestamptz
);

-- The opaque proof is returned once and only its SHA-256 digest persists.
-- It is scoped to the bearer session, shop, grant revision, enrollment and
-- exact TOTP step. New successful steps also invalidate older proofs.
CREATE TABLE refund_financial_stepups (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 shop_id uuid NOT NULL REFERENCES shops(id),
 actor_id varchar(36) NOT NULL REFERENCES users(id),
 session_record_id uuid NOT NULL,
 purpose text NOT NULL CHECK (purpose IN ('review','manage_grants')),
 capability text NOT NULL CHECK (capability IN ('collector','reviewer','grant_manager')),
 grant_revision bigint NOT NULL CHECK (grant_revision>0),
 factor_id uuid NOT NULL,
 factor_enabled_at timestamptz NOT NULL,
 factor_fingerprint text NOT NULL CHECK (factor_fingerprint ~ '^[0-9a-f]{64}$'),
 totp_step bigint NOT NULL CHECK (totp_step>=0),
 proof_sha256 text NOT NULL UNIQUE CHECK (proof_sha256 ~ '^[0-9a-f]{64}$'),
 issued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 expires_at timestamptz NOT NULL,
 UNIQUE(actor_id,totp_step),
 CHECK (expires_at>issued_at AND expires_at<=issued_at+interval '2 minutes'),
 CHECK ((purpose='manage_grants' AND capability='grant_manager') OR
        (purpose='review' AND capability IN ('collector','reviewer')))
);
CREATE FUNCTION protect_refund_financial_security_history()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 RAISE EXCEPTION 'refund financial security history is immutable' USING ERRCODE='23514';
END
$$;
CREATE TRIGGER trg_refund_financial_stepups_immutable BEFORE UPDATE OR DELETE ON refund_financial_stepups
 FOR EACH ROW EXECUTE FUNCTION protect_refund_financial_security_history();
CREATE TRIGGER trg_refund_financial_stepups_no_truncate BEFORE TRUNCATE ON refund_financial_stepups
 FOR EACH STATEMENT EXECUTE FUNCTION protect_refund_financial_security_history();

-- Recheck the live session and per-shop grant. Used only as the first
-- factor when issuing a step-up, or inside the two-factor authorizer.
CREATE FUNCTION refund_financial_live_actor(p_shop uuid,p_actor varchar,p_session varchar,p_digest text,p_capability text)
RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE sid uuid;
BEGIN
 IF p_capability IS NULL OR p_capability NOT IN ('read','collector','reviewer','grant_manager')
    OR p_digest IS NULL OR p_digest !~ '^[0-9a-f]{64}$' OR p_session IS NULL OR btrim(p_session)='' THEN
  RAISE EXCEPTION 'refund financial review forbidden' USING ERRCODE='42501';
 END IF;
 SELECT s.id INTO sid FROM users u JOIN user_sessions s ON s.user_id=u.id
 JOIN refund_financial_review_grants g ON g.user_id=u.id AND g.shop_id=p_shop
 WHERE u.id=p_actor AND u.role IN ('admin','super_admin') AND u.is_active AND u.status='active'
   AND (u.locked_until IS NULL OR u.locked_until<=clock_timestamp())
   AND s.session_id=p_session AND s.session_token_hash=p_digest AND s.is_active
   AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp() AND g.enabled
   AND ((p_capability='read' AND g.capability IN ('collector','reviewer')) OR
        (p_capability IN ('collector','reviewer') AND g.capability=p_capability) OR
        (p_capability='grant_manager' AND g.capability='grant_manager' AND u.role='super_admin'))
 FOR SHARE OF u,s,g;
 IF NOT FOUND THEN RAISE EXCEPTION 'refund financial review forbidden' USING ERRCODE='42501'; END IF;
 RETURN sid;
END
$$;

-- Retire the legacy single-factor function. The old 096 write functions
-- call it and therefore fail closed rather than allowing an old binary
-- to bypass step-up. Do not edit historical SQL files.
CREATE OR REPLACE FUNCTION authorize_refund_financial_review(p_shop uuid,p_actor varchar,p_session varchar,p_digest text,p_capability text)
RETURNS uuid LANGUAGE plpgsql AS $$
BEGIN
 RAISE EXCEPTION 'refund financial step-up required' USING ERRCODE='42501';
END
$$;

-- Return the proof ID (not the session ID). Locks config/state/proof until
-- the caller commits. The presented bearer and proof digests are separate.
CREATE FUNCTION authorize_refund_financial_review(p_shop uuid,p_actor varchar,p_session varchar,p_digest text,p_stepup text,p_capability text)
RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE
 sid uuid;
 proof_id uuid;
BEGIN
 sid:=refund_financial_live_actor(p_shop,p_actor,p_session,p_digest,p_capability);
 IF p_stepup IS NULL OR p_stepup !~ '^[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'refund financial step-up required' USING ERRCODE='42501';
 END IF;
 SELECT a.id INTO proof_id FROM refund_financial_stepups a
 JOIN user_2fa f ON f.user_id=a.actor_id
 JOIN refund_financial_totp_state t ON t.user_id=a.actor_id
 JOIN refund_financial_review_grants g ON g.shop_id=a.shop_id AND g.user_id=a.actor_id
 WHERE a.shop_id=p_shop AND a.actor_id=p_actor AND a.session_record_id=sid AND a.proof_sha256=p_stepup
   AND a.issued_at<=clock_timestamp() AND a.expires_at>clock_timestamp()
   AND g.enabled AND a.grant_revision=g.revision AND a.capability=g.capability
   AND ((p_capability='grant_manager' AND a.purpose='manage_grants') OR
        (p_capability IN ('read','collector','reviewer') AND a.purpose='review'))
   AND f.is_enabled AND f.id=a.factor_id AND f.enabled_at=a.factor_enabled_at
   AND encode(sha256(convert_to(f.secret_encrypted,'UTF8')),'hex')=a.factor_fingerprint
   AND (f.locked_until IS NULL OR f.locked_until<=clock_timestamp())
   AND (t.locked_until IS NULL OR t.locked_until<=clock_timestamp()) AND t.last_step=a.totp_step
 FOR SHARE OF a,f,t,g;
 IF NOT FOUND THEN RAISE EXCEPTION 'refund financial step-up required' USING ERRCODE='42501'; END IF;
 RETURN proof_id;
END
$$;

ALTER TABLE refund_financial_review_events ADD COLUMN stepup_id uuid REFERENCES refund_financial_stepups(id);
CREATE FUNCTION require_refund_financial_event_stepup()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.stepup_id IS NULL OR NOT EXISTS (
  SELECT 1 FROM refund_financial_stepups a JOIN refund_external_review_evidence e ON e.id=NEW.evidence_id
  JOIN refund_financial_review_grants g ON g.shop_id=e.shop_id AND g.user_id=NEW.actor_id
  JOIN refund_financial_totp_state t ON t.user_id=a.actor_id
  JOIN user_2fa f ON f.user_id=a.actor_id
  WHERE a.id=NEW.stepup_id AND a.actor_id=NEW.actor_id AND a.shop_id=e.shop_id
    AND a.session_record_id=NEW.session_record_id AND a.purpose='review' AND a.capability=NEW.capability
    AND a.expires_at>clock_timestamp() AND a.issued_at<=clock_timestamp()
    AND g.enabled AND g.revision=a.grant_revision AND t.last_step=a.totp_step
    AND f.id=a.factor_id AND f.is_enabled AND f.enabled_at=a.factor_enabled_at
    AND encode(sha256(convert_to(f.secret_encrypted,'UTF8')),'hex')=a.factor_fingerprint
    AND (f.locked_until IS NULL OR f.locked_until<=clock_timestamp())
    AND (t.locked_until IS NULL OR t.locked_until<=clock_timestamp())
 ) THEN RAISE EXCEPTION 'refund financial step-up required' USING ERRCODE='42501'; END IF;
 RETURN NEW;
END
$$;
CREATE TRIGGER trg_refund_financial_review_stepup_event BEFORE INSERT ON refund_financial_review_events
 FOR EACH ROW EXECUTE FUNCTION require_refund_financial_event_stepup();

CREATE FUNCTION collect_refund_financial_evidence(p_shop uuid,p_payment uuid,p_refund uuid,p_claim uuid,
 p_actor varchar,p_session varchar,p_digest text,p_stepup text,p_kind text,p_archive uuid,p_artifact text,p_snapshot text,p_collected timestamptz)
RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE
 proof_id uuid;
 sid uuid;
 eid uuid:=gen_random_uuid();
BEGIN
 proof_id:=authorize_refund_financial_review(p_shop,p_actor,p_session,p_digest,p_stepup,'collector');
 SELECT session_record_id INTO sid FROM refund_financial_stepups WHERE id=proof_id;
 INSERT INTO refund_external_review_evidence(id,refund_id,payment_id,shop_id,claim_id,kind,archive_ref,declared_collector_id,
        artifact_sha256,local_snapshot_sha256,collected_at)
 VALUES(eid,p_refund,p_payment,p_shop,p_claim,p_kind,p_archive,p_actor::uuid,p_artifact,p_snapshot,p_collected);
 INSERT INTO refund_financial_review_events(evidence_id,actor_id,session_record_id,capability,action,reason_code,snapshot_sha256,stepup_id)
 VALUES(eid,p_actor,sid,'collector','collected','archive_registered',p_snapshot,proof_id);
 RETURN eid;
END
$$;

CREATE FUNCTION decide_refund_financial_evidence(p_shop uuid,p_payment uuid,p_refund uuid,p_claim uuid,p_evidence uuid,
 p_actor varchar,p_session varchar,p_digest text,p_stepup text,p_snapshot text,p_action text,p_reason text)
RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE
 proof_id uuid;
 sid uuid;
 event_id uuid;
BEGIN
 proof_id:=authorize_refund_financial_review(p_shop,p_actor,p_session,p_digest,p_stepup,'reviewer');
 SELECT session_record_id INTO sid FROM refund_financial_stepups WHERE id=proof_id;
 IF p_action IS NULL OR p_action NOT IN ('document_accepted','document_rejected') OR NOT EXISTS (
    SELECT 1 FROM refund_external_review_evidence e WHERE e.id=p_evidence AND e.refund_id=p_refund
      AND e.payment_id=p_payment AND e.shop_id=p_shop AND e.claim_id=p_claim) THEN
  RAISE EXCEPTION 'refund review evidence unavailable' USING ERRCODE='23514';
 END IF;
 INSERT INTO refund_financial_review_events(evidence_id,actor_id,session_record_id,capability,action,reason_code,snapshot_sha256,stepup_id)
 VALUES(p_evidence,p_actor,sid,'reviewer',p_action,p_reason,p_snapshot,proof_id) RETURNING id INTO event_id;
 RETURN event_id;
END
$$;

-- Every grant mutation has a monotonic revision and append-only change
-- record, including historical baseline and explicitly offline DBA writes.
ALTER TABLE refund_financial_review_grants ADD COLUMN change_stepup_id uuid REFERENCES refund_financial_stepups(id);
CREATE TABLE refund_financial_grant_history (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 shop_id uuid NOT NULL REFERENCES shops(id),
 target_user_id varchar(36) NOT NULL REFERENCES users(id),
 old_capability text,
 old_enabled boolean,
 old_revision bigint,
 new_capability text NOT NULL,
 new_enabled boolean NOT NULL,
 new_revision bigint NOT NULL,
 source text NOT NULL CHECK (source IN ('migration_baseline','offline_db','authenticated_manager')),
 actor_id varchar(36) REFERENCES users(id),
 stepup_id uuid REFERENCES refund_financial_stepups(id),
 db_role text NOT NULL,
 recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(shop_id,target_user_id,new_revision),
 CHECK ((source='authenticated_manager' AND actor_id IS NOT NULL AND stepup_id IS NOT NULL) OR
        (source<>'authenticated_manager' AND actor_id IS NULL AND stepup_id IS NULL))
);
INSERT INTO refund_financial_grant_history(shop_id,target_user_id,new_capability,new_enabled,new_revision,source,db_role)
 SELECT shop_id,user_id,capability,enabled,revision,'migration_baseline',session_user FROM refund_financial_review_grants;
CREATE TRIGGER trg_refund_financial_grant_history_immutable BEFORE UPDATE OR DELETE ON refund_financial_grant_history
 FOR EACH ROW EXECUTE FUNCTION protect_refund_financial_security_history();
CREATE TRIGGER trg_refund_financial_grant_history_no_truncate BEFORE TRUNCATE ON refund_financial_grant_history
 FOR EACH STATEMENT EXECUTE FUNCTION protect_refund_financial_security_history();

CREATE FUNCTION protect_refund_financial_grant_change()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE manager_id varchar(36);
BEGIN
 IF TG_OP NOT IN ('INSERT','UPDATE') THEN
  RAISE EXCEPTION 'refund financial grants must be revoked, not deleted' USING ERRCODE='23514';
 END IF;
 IF TG_OP='UPDATE' THEN
  IF NEW.shop_id<>OLD.shop_id OR NEW.user_id<>OLD.user_id OR
     (NEW.capability=OLD.capability AND NEW.enabled=OLD.enabled) THEN
   RAISE EXCEPTION 'refund financial grant change invalid' USING ERRCODE='23514';
  END IF;
  NEW.revision:=OLD.revision+1;
  -- Direct DB changes with no new change marker are explicitly offline.
  IF NEW.change_id IS NOT DISTINCT FROM OLD.change_id THEN NEW.change_stepup_id:=NULL; END IF;
 ELSE
  NEW.revision:=1;
 END IF;
 NEW.change_id:=gen_random_uuid();
 IF NEW.change_stepup_id IS NOT NULL THEN
  SELECT a.actor_id INTO manager_id FROM refund_financial_stepups a
  JOIN refund_financial_review_grants g ON g.shop_id=a.shop_id AND g.user_id=a.actor_id
  JOIN users u ON u.id=a.actor_id JOIN user_sessions s ON s.id=a.session_record_id AND s.user_id=a.actor_id
  JOIN user_2fa f ON f.user_id=a.actor_id JOIN refund_financial_totp_state t ON t.user_id=a.actor_id
  WHERE a.id=NEW.change_stepup_id AND a.shop_id=NEW.shop_id AND a.purpose='manage_grants'
    AND a.issued_at<=clock_timestamp() AND a.expires_at>clock_timestamp() AND g.enabled AND g.capability='grant_manager'
    AND a.grant_revision=g.revision AND u.role='super_admin' AND u.is_active AND u.status='active'
    AND (u.locked_until IS NULL OR u.locked_until<=clock_timestamp()) AND s.is_active AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp()
    AND f.is_enabled AND f.id=a.factor_id AND f.enabled_at=a.factor_enabled_at
    AND encode(sha256(convert_to(f.secret_encrypted,'UTF8')),'hex')=a.factor_fingerprint
    AND (f.locked_until IS NULL OR f.locked_until<=clock_timestamp()) AND (t.locked_until IS NULL OR t.locked_until<=clock_timestamp())
    AND t.last_step=a.totp_step;
  IF NOT FOUND OR manager_id=NEW.user_id OR NEW.capability='grant_manager'
      OR (TG_OP='UPDATE' AND OLD.capability='grant_manager') THEN
   RAISE EXCEPTION 'refund financial grant change forbidden' USING ERRCODE='42501';
  END IF;
 END IF;
 RETURN NEW;
END
$$;
CREATE TRIGGER trg_refund_financial_grant_guard BEFORE INSERT OR UPDATE OR DELETE ON refund_financial_review_grants
 FOR EACH ROW EXECUTE FUNCTION protect_refund_financial_grant_change();
CREATE TRIGGER trg_refund_financial_grant_no_truncate BEFORE TRUNCATE ON refund_financial_review_grants
 FOR EACH STATEMENT EXECUTE FUNCTION protect_refund_financial_grant_change();

CREATE FUNCTION audit_refund_financial_grant_change()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
 prior_cap text;
 prior_enabled boolean;
 prior_rev bigint;
 manager_id varchar(36);
BEGIN
 IF TG_OP='UPDATE' THEN prior_cap:=OLD.capability; prior_enabled:=OLD.enabled; prior_rev:=OLD.revision; END IF;
 IF NEW.change_stepup_id IS NOT NULL THEN SELECT actor_id INTO manager_id FROM refund_financial_stepups WHERE id=NEW.change_stepup_id; END IF;
 INSERT INTO refund_financial_grant_history(shop_id,target_user_id,old_capability,old_enabled,old_revision,new_capability,new_enabled,new_revision,
    source,actor_id,stepup_id,db_role)
 VALUES(NEW.shop_id,NEW.user_id,prior_cap,prior_enabled,prior_rev,NEW.capability,NEW.enabled,NEW.revision,
    CASE WHEN NEW.change_stepup_id IS NULL THEN 'offline_db' ELSE 'authenticated_manager' END,manager_id,NEW.change_stepup_id,session_user);
 RETURN NEW;
END
$$;
CREATE TRIGGER trg_refund_financial_grant_audit AFTER INSERT OR UPDATE ON refund_financial_review_grants
 FOR EACH ROW EXECUTE FUNCTION audit_refund_financial_grant_change();

CREATE FUNCTION change_refund_financial_grant(p_shop uuid,p_actor varchar,p_session varchar,p_digest text,p_stepup text,
 p_target varchar,p_capability text,p_enabled boolean,p_expected_revision bigint)
RETURNS bigint LANGUAGE plpgsql AS $$
DECLARE
 proof_id uuid;
 prior refund_financial_review_grants%ROWTYPE;
 result_revision bigint;
BEGIN
 proof_id:=authorize_refund_financial_review(p_shop,p_actor,p_session,p_digest,p_stepup,'grant_manager');
 IF p_actor=p_target OR p_capability IS NULL OR p_capability NOT IN ('collector','reviewer') OR p_enabled IS NULL
    OR p_expected_revision IS NULL OR p_expected_revision<0 THEN
  RAISE EXCEPTION 'refund financial grant change forbidden' USING ERRCODE='42501';
 END IF;
 -- Serialize creation even when the target grant does not exist.
 PERFORM 1 FROM users WHERE id=p_target FOR UPDATE NOWAIT;
 IF NOT FOUND THEN RAISE EXCEPTION 'refund financial grant target unavailable' USING ERRCODE='23514'; END IF;
 IF p_enabled AND NOT EXISTS (SELECT 1 FROM users u JOIN user_2fa f ON f.user_id=u.id
       WHERE u.id=p_target AND u.role IN ('admin','super_admin') AND u.is_active AND u.status='active'
        AND (u.locked_until IS NULL OR u.locked_until<=clock_timestamp()) AND f.is_enabled AND f.enabled_at IS NOT NULL
        AND (f.locked_until IS NULL OR f.locked_until<=clock_timestamp()) FOR SHARE OF f) THEN
  RAISE EXCEPTION 'refund financial grant target must be active administrator with 2FA' USING ERRCODE='23514';
 END IF;
 SELECT * INTO prior FROM refund_financial_review_grants WHERE shop_id=p_shop AND user_id=p_target FOR UPDATE NOWAIT;
 IF NOT FOUND THEN
  IF p_expected_revision<>0 OR NOT p_enabled THEN RAISE EXCEPTION 'refund financial grant revision mismatch' USING ERRCODE='23514'; END IF;
  INSERT INTO refund_financial_review_grants(shop_id,user_id,capability,enabled,change_stepup_id)
   VALUES(p_shop,p_target,p_capability,p_enabled,proof_id) RETURNING revision INTO result_revision;
 ELSE
  IF prior.revision<>p_expected_revision OR prior.capability='grant_manager' OR
    (NOT p_enabled AND prior.capability<>p_capability) THEN
   RAISE EXCEPTION 'refund financial grant revision mismatch' USING ERRCODE='23514';
  END IF;
  UPDATE refund_financial_review_grants SET capability=p_capability,enabled=p_enabled,
    change_id=gen_random_uuid(),change_stepup_id=proof_id
   WHERE shop_id=p_shop AND user_id=p_target RETURNING revision INTO result_revision;
 END IF;
 RETURN result_revision;
END
$$;
COMMENT ON TABLE refund_financial_grant_history IS 'Every change retained; offline database bootstrap is distinguished from authenticated manager changes.';
COMMENT ON TABLE refund_financial_stepups IS 'Short-lived scoped documentary authorization; no provider evidence or settlement permission.';
