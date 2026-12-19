-- PR193: separate documentary API, trust administration, audit and SQL
-- execution. No login or password created, no grant to existing login.
-- Apply as privileged migration operator; roles are cluster-wide.
DO $$
DECLARE n text;
BEGIN
 FOREACH n IN ARRAY ARRAY['goshop_refund_runtime','goshop_refund_trust_operator','goshop_refund_auditor','goshop_refund_executor'] LOOP
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname=n) THEN
   EXECUTE format('CREATE ROLE %I NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS',n);
  END IF;
  IF EXISTS(SELECT 1 FROM pg_roles WHERE rolname=n AND
      (rolcanlogin OR rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls))
      OR EXISTS(SELECT 1 FROM pg_auth_members m JOIN pg_roles r ON r.oid=m.member WHERE r.rolname=n) THEN
   RAISE EXCEPTION 'unsafe existing refund database group: %',n;
  END IF;
 END LOOP;
 -- The executor must never be a login or granted to any role. Its only
 -- entry points are the fixed SECURITY DEFINER routines below.
 IF EXISTS(SELECT 1 FROM pg_auth_members m JOIN pg_roles r ON r.oid=m.roleid WHERE r.rolname='goshop_refund_executor') THEN
  RAISE EXCEPTION 'refund function executor must not have members';
 END IF;
END
$$;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor,goshop_refund_executor;

-- Locking SELECTs need UPDATE on at least one column. Only the NOLOGIN
-- executor receives that privilege for protected/identity rows.
GRANT SELECT ON users,user_sessions,user_2fa,payment_refunds TO goshop_refund_executor;
GRANT UPDATE(id) ON users,user_sessions,user_2fa,payment_refunds TO goshop_refund_executor;
GRANT SELECT,INSERT,UPDATE ON refund_financial_review_grants,refund_financial_totp_state TO goshop_refund_executor;
GRANT SELECT,INSERT ON refund_external_review_evidence,refund_financial_review_events,refund_financial_stepups,
 refund_financial_grant_history,refund_archive_attestations TO goshop_refund_executor;
GRANT UPDATE(id) ON refund_financial_stepups TO goshop_refund_executor;
GRANT SELECT ON refund_archive_trusted_keys TO goshop_refund_executor;
GRANT UPDATE(id) ON refund_archive_trusted_keys TO goshop_refund_executor;
GRANT SELECT ON refund_settlement_readiness,refund_financial_review_documents TO goshop_refund_executor;

-- The Go service authenticates TOTP (encrypted secret never returned by the
-- HTTP API). SQL binds issuance to the active bearer/session and locks the
-- factor and counter. No direct writes to counter or step-up journal.
CREATE FUNCTION prepare_refund_financial_totp(p_shop uuid,p_actor varchar,p_session varchar,p_digest text,p_purpose text)
RETURNS TABLE(session_record_id uuid,factor_id uuid,secret_encrypted text,factor_enabled_at timestamptz,
 factor_locked_until timestamptz,last_used_code text,last_used_at timestamptz,capability text,grant_revision bigint,
 last_step bigint,failed_attempts integer,locked_until timestamptz,observed_at timestamptz)
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,public,pg_temp AS $$
DECLARE required text;
BEGIN
 IF p_purpose IS NULL OR p_purpose NOT IN ('review','manage_grants') THEN
  RAISE EXCEPTION 'financial review forbidden' USING ERRCODE='42501';
 END IF;
 required:=CASE WHEN p_purpose='manage_grants' THEN 'grant_manager' ELSE 'read' END;
 session_record_id:=refund_financial_live_actor(p_shop,p_actor,p_session,p_digest,required);
 SELECT f.id,f.secret_encrypted,f.enabled_at,f.locked_until,f.last_used_code,f.last_used_at,g.capability,g.revision
 INTO factor_id,secret_encrypted,factor_enabled_at,factor_locked_until,last_used_code,last_used_at,capability,grant_revision
 FROM user_2fa f JOIN refund_financial_review_grants g ON g.user_id=f.user_id AND g.shop_id=p_shop
 WHERE f.user_id=p_actor AND f.is_enabled AND f.enabled_at IS NOT NULL AND f.secret_encrypted<>'' FOR UPDATE OF f;
 IF NOT FOUND THEN RAISE EXCEPTION 'financial factor unavailable' USING ERRCODE='42501'; END IF;
 INSERT INTO refund_financial_totp_state(user_id) VALUES(p_actor) ON CONFLICT DO NOTHING;
 SELECT t.last_step,t.failed_attempts,t.locked_until INTO last_step,failed_attempts,locked_until
 FROM refund_financial_totp_state t WHERE t.user_id=p_actor FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'financial factor unavailable' USING ERRCODE='42501'; END IF;
 observed_at:=clock_timestamp();
 IF factor_locked_until>observed_at OR locked_until>observed_at THEN
  RAISE EXCEPTION 'financial factor locked' USING ERRCODE='42501';
 END IF;
 RETURN NEXT;
END
$$;

CREATE FUNCTION record_refund_financial_totp_failure(p_shop uuid,p_actor varchar,p_session varchar,p_digest text,p_purpose text)
RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,public,pg_temp AS $$
DECLARE v record; attempts integer;
BEGIN
 SELECT * INTO STRICT v FROM prepare_refund_financial_totp(p_shop,p_actor,p_session,p_digest,p_purpose);
 attempts:=CASE WHEN v.locked_until IS NOT NULL THEN 1 ELSE least(v.failed_attempts+1,5) END;
 UPDATE refund_financial_totp_state SET failed_attempts=attempts,
  locked_until=CASE WHEN attempts=5 THEN v.observed_at+interval '15 minutes' ELSE NULL END WHERE user_id=p_actor;
END
$$;

-- A trusted Go verifier supplies the verified counter and digest; SQL
-- derives all other proof attributes and imposes monotonic DB-clock bounds.
-- This is not a second TOTP cryptographic implementation.
CREATE FUNCTION record_refund_financial_totp_success(p_shop uuid,p_actor varchar,p_session varchar,p_digest text,p_purpose text,
 p_step bigint,p_proof_digest text)
RETURNS timestamptz LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,public,pg_temp AS $$
DECLARE v record; current_step bigint; expiry timestamptz;
BEGIN
 SELECT * INTO STRICT v FROM prepare_refund_financial_totp(p_shop,p_actor,p_session,p_digest,p_purpose);
 current_step:=floor(extract(epoch FROM v.observed_at)/30)::bigint;
 IF p_step IS NULL OR p_step<=v.last_step OR p_step NOT IN (current_step,current_step-1)
    OR p_proof_digest IS NULL OR p_proof_digest !~ '^[0-9a-f]{64}$' OR p_proof_digest=repeat('0',64) THEN
  RAISE EXCEPTION 'financial factor replay or invalid proof' USING ERRCODE='42501';
 END IF;
 expiry:=v.observed_at+interval '2 minutes';
 UPDATE refund_financial_totp_state SET last_step=p_step,failed_attempts=0,locked_until=NULL WHERE user_id=p_actor;
 INSERT INTO refund_financial_stepups(shop_id,actor_id,session_record_id,purpose,capability,grant_revision,
  factor_id,factor_enabled_at,factor_fingerprint,totp_step,proof_sha256,issued_at,expires_at)
 VALUES(p_shop,p_actor,v.session_record_id,p_purpose,v.capability,v.grant_revision,v.factor_id,v.factor_enabled_at,
  encode(sha256(convert_to(v.secret_encrypted,'UTF8')),'hex'),p_step,p_proof_digest,v.observed_at,expiry);
 RETURN expiry;
END
$$;

CREATE FUNCTION lock_refund_archive_context(p_shop uuid,p_payment uuid,p_refund uuid,p_claim uuid,p_evidence uuid,p_key uuid,
 p_actor varchar,p_session varchar,p_digest text,p_proof text,p_write boolean)
RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,public,pg_temp AS $$
BEGIN
 IF p_write IS NULL THEN RAISE EXCEPTION 'invalid archive scope' USING ERRCODE='23514'; END IF;
 PERFORM authorize_refund_financial_review(p_shop,p_actor,p_session,p_digest,p_proof,CASE WHEN p_write THEN 'reviewer' ELSE 'read' END);
 IF p_write THEN
  PERFORM 1 FROM payment_refunds WHERE id=p_refund AND payment_id=p_payment AND shop_id=p_shop AND status='requested' FOR UPDATE NOWAIT;
  IF NOT FOUND THEN RAISE EXCEPTION 'archive refund unavailable' USING ERRCODE='23514'; END IF;
 END IF;
 PERFORM 1 FROM refund_archive_trusted_keys k JOIN refund_external_review_evidence e
  ON e.shop_id=k.shop_id AND e.kind=k.kind
 WHERE e.id=p_evidence AND e.shop_id=p_shop AND e.payment_id=p_payment AND e.refund_id=p_refund
  AND e.claim_id=p_claim AND k.id=p_key FOR SHARE OF k;
 IF NOT FOUND THEN RAISE EXCEPTION 'archive key scope mismatch' USING ERRCODE='23514'; END IF;
 RETURN true;
END
$$;

CREATE FUNCTION record_refund_archive_attestation(p_shop uuid,p_payment uuid,p_refund uuid,p_claim uuid,p_evidence uuid,p_key uuid,
 p_actor varchar,p_session varchar,p_digest text,p_proof text,p_attestation uuid,p_artifact text,p_snapshot text,
 p_issued timestamptz,p_expires timestamptz,p_signature bytea)
RETURNS timestamptz LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,public,pg_temp AS $$
DECLARE proof_id uuid; recorded timestamptz;
BEGIN
 proof_id:=authorize_refund_financial_review(p_shop,p_actor,p_session,p_digest,p_proof,'reviewer');
 PERFORM lock_refund_archive_context(p_shop,p_payment,p_refund,p_claim,p_evidence,p_key,p_actor,p_session,p_digest,p_proof,true);
 INSERT INTO refund_archive_attestations(id,evidence_id,key_id,artifact_sha256,snapshot_sha256,
   issued_at,expires_at,signature,reviewer_id,stepup_id)
 VALUES(p_attestation,p_evidence,p_key,p_artifact,p_snapshot,p_issued,p_expires,p_signature,p_actor,proof_id)
 RETURNING verified_at INTO recorded;
 RETURN recorded;
END
$$;

-- Offline provisioning only, with a real active super_admin and 2FA when
-- enabling, expected revision and no conversion from collector/reviewer.
CREATE FUNCTION provision_refund_grant_manager(p_shop uuid,p_target varchar,p_enabled boolean,p_expected bigint)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,public,pg_temp AS $$
DECLARE prior refund_financial_review_grants%ROWTYPE; result_revision bigint;
BEGIN
 IF p_enabled IS NULL OR p_expected IS NULL OR p_expected<0 THEN
  RAISE EXCEPTION 'invalid grant manager revision' USING ERRCODE='23514';
 END IF;
 PERFORM 1 FROM users WHERE id=p_target FOR UPDATE NOWAIT;
 IF NOT FOUND THEN RAISE EXCEPTION 'manager target unavailable' USING ERRCODE='23514'; END IF;
 IF p_enabled AND NOT EXISTS(SELECT 1 FROM users u JOIN user_2fa f ON f.user_id=u.id
  WHERE u.id=p_target AND u.role='super_admin' AND u.is_active AND u.status='active'
   AND (u.locked_until IS NULL OR u.locked_until<=clock_timestamp()) AND f.is_enabled AND f.enabled_at IS NOT NULL
   AND (f.locked_until IS NULL OR f.locked_until<=clock_timestamp()) FOR SHARE OF f) THEN
  RAISE EXCEPTION 'manager requires active super_admin and 2FA' USING ERRCODE='23514';
 END IF;
 SELECT * INTO prior FROM refund_financial_review_grants WHERE shop_id=p_shop AND user_id=p_target FOR UPDATE NOWAIT;
 IF NOT FOUND THEN
  IF p_expected<>0 OR NOT p_enabled THEN RAISE EXCEPTION 'manager revision mismatch' USING ERRCODE='23514'; END IF;
  INSERT INTO refund_financial_review_grants(shop_id,user_id,capability,enabled)
   VALUES(p_shop,p_target,'grant_manager',true) RETURNING revision INTO result_revision;
 ELSE
  IF prior.capability<>'grant_manager' OR prior.revision<>p_expected OR prior.enabled=p_enabled THEN
   RAISE EXCEPTION 'manager revision mismatch' USING ERRCODE='23514';
  END IF;
  UPDATE refund_financial_review_grants SET enabled=p_enabled,change_stepup_id=NULL
   WHERE shop_id=p_shop AND user_id=p_target RETURNING revision INTO result_revision;
 END IF;
 RETURN result_revision;
END
$$;

-- Harden only the selected entry points. Historical single-factor overloads remain
-- fail-closed and inaccessible to the runtime. The executor does not own tables.
GRANT CREATE ON SCHEMA public TO goshop_refund_executor;
ALTER FUNCTION refund_financial_live_actor(uuid,varchar,varchar,text,text) SECURITY DEFINER;
ALTER FUNCTION refund_financial_live_actor(uuid,varchar,varchar,text,text) SET search_path=pg_catalog,public,pg_temp;
ALTER FUNCTION authorize_refund_financial_review(uuid,varchar,varchar,text,text,text) SECURITY DEFINER;
ALTER FUNCTION authorize_refund_financial_review(uuid,varchar,varchar,text,text,text) SET search_path=pg_catalog,public,pg_temp;
ALTER FUNCTION collect_refund_financial_evidence(uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,uuid,text,text,timestamptz) SECURITY DEFINER;
ALTER FUNCTION collect_refund_financial_evidence(uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,uuid,text,text,timestamptz) SET search_path=pg_catalog,public,pg_temp;
ALTER FUNCTION decide_refund_financial_evidence(uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,text,text) SECURITY DEFINER;
ALTER FUNCTION decide_refund_financial_evidence(uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,text,text) SET search_path=pg_catalog,public,pg_temp;
ALTER FUNCTION change_refund_financial_grant(uuid,varchar,varchar,text,text,varchar,text,boolean,bigint) SECURITY DEFINER;
ALTER FUNCTION change_refund_financial_grant(uuid,varchar,varchar,text,text,varchar,text,boolean,bigint) SET search_path=pg_catalog,public,pg_temp;
ALTER FUNCTION refund_financial_live_actor(uuid,varchar,varchar,text,text) OWNER TO goshop_refund_executor;
REVOKE ALL ON FUNCTION refund_financial_live_actor(uuid,varchar,varchar,text,text) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
ALTER FUNCTION authorize_refund_financial_review(uuid,varchar,varchar,text,text,text) OWNER TO goshop_refund_executor;
REVOKE ALL ON FUNCTION authorize_refund_financial_review(uuid,varchar,varchar,text,text,text) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
ALTER FUNCTION collect_refund_financial_evidence(uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,uuid,text,text,timestamptz) OWNER TO goshop_refund_executor;
REVOKE ALL ON FUNCTION collect_refund_financial_evidence(uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,uuid,text,text,timestamptz) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
ALTER FUNCTION decide_refund_financial_evidence(uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,text,text) OWNER TO goshop_refund_executor;
REVOKE ALL ON FUNCTION decide_refund_financial_evidence(uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,text,text) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
ALTER FUNCTION change_refund_financial_grant(uuid,varchar,varchar,text,text,varchar,text,boolean,bigint) OWNER TO goshop_refund_executor;
REVOKE ALL ON FUNCTION change_refund_financial_grant(uuid,varchar,varchar,text,text,varchar,text,boolean,bigint) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
ALTER FUNCTION prepare_refund_financial_totp(uuid,varchar,varchar,text,text) OWNER TO goshop_refund_executor;
REVOKE ALL ON FUNCTION prepare_refund_financial_totp(uuid,varchar,varchar,text,text) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
ALTER FUNCTION record_refund_financial_totp_failure(uuid,varchar,varchar,text,text) OWNER TO goshop_refund_executor;
REVOKE ALL ON FUNCTION record_refund_financial_totp_failure(uuid,varchar,varchar,text,text) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
ALTER FUNCTION record_refund_financial_totp_success(uuid,varchar,varchar,text,text,bigint,text) OWNER TO goshop_refund_executor;
REVOKE ALL ON FUNCTION record_refund_financial_totp_success(uuid,varchar,varchar,text,text,bigint,text) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
ALTER FUNCTION lock_refund_archive_context(uuid,uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,boolean) OWNER TO goshop_refund_executor;
REVOKE ALL ON FUNCTION lock_refund_archive_context(uuid,uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,boolean) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
ALTER FUNCTION record_refund_archive_attestation(uuid,uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,uuid,text,text,timestamptz,timestamptz,bytea) OWNER TO goshop_refund_executor;
REVOKE ALL ON FUNCTION record_refund_archive_attestation(uuid,uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,uuid,text,text,timestamptz,timestamptz,bytea) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
ALTER FUNCTION provision_refund_grant_manager(uuid,varchar,boolean,bigint) OWNER TO goshop_refund_executor;
REVOKE ALL ON FUNCTION provision_refund_grant_manager(uuid,varchar,boolean,bigint) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
REVOKE CREATE ON SCHEMA public FROM goshop_refund_executor;
REVOKE ALL ON FUNCTION authorize_refund_financial_review(uuid,varchar,varchar,text,text) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
REVOKE ALL ON FUNCTION collect_refund_financial_evidence(uuid,uuid,uuid,uuid,varchar,varchar,text,text,uuid,text,text,timestamptz) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
REVOKE ALL ON FUNCTION decide_refund_financial_evidence(uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,text) FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
GRANT EXECUTE ON FUNCTION authorize_refund_financial_review(uuid,varchar,varchar,text,text,text) TO goshop_refund_runtime;
GRANT EXECUTE ON FUNCTION collect_refund_financial_evidence(uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,uuid,text,text,timestamptz) TO goshop_refund_runtime;
GRANT EXECUTE ON FUNCTION decide_refund_financial_evidence(uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,text,text) TO goshop_refund_runtime;
GRANT EXECUTE ON FUNCTION change_refund_financial_grant(uuid,varchar,varchar,text,text,varchar,text,boolean,bigint) TO goshop_refund_runtime;
GRANT EXECUTE ON FUNCTION prepare_refund_financial_totp(uuid,varchar,varchar,text,text) TO goshop_refund_runtime;
GRANT EXECUTE ON FUNCTION record_refund_financial_totp_failure(uuid,varchar,varchar,text,text) TO goshop_refund_runtime;
GRANT EXECUTE ON FUNCTION record_refund_financial_totp_success(uuid,varchar,varchar,text,text,bigint,text) TO goshop_refund_runtime;
GRANT EXECUTE ON FUNCTION lock_refund_archive_context(uuid,uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,boolean) TO goshop_refund_runtime;
GRANT EXECUTE ON FUNCTION record_refund_archive_attestation(uuid,uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,uuid,text,text,timestamptz,timestamptz,bytea) TO goshop_refund_runtime;
GRANT EXECUTE ON FUNCTION provision_refund_grant_manager(uuid,varchar,boolean,bigint) TO goshop_refund_trust_operator;
REVOKE ALL ON TABLE refund_external_review_evidence,
 refund_financial_review_events,
 refund_financial_review_grants,
 refund_financial_totp_state,
 refund_financial_stepups,
 refund_financial_grant_history,
 refund_archive_trusted_keys,
 refund_archive_attestations FROM PUBLIC,goshop_refund_runtime,goshop_refund_trust_operator,goshop_refund_auditor;
GRANT SELECT ON refund_external_review_evidence,refund_financial_review_events,refund_archive_attestations,
 refund_archive_trusted_keys,refund_financial_review_status,refund_financial_review_documents,refund_external_review_inventory TO goshop_refund_runtime;
GRANT SELECT(shop_id,user_id,capability,enabled,revision) ON refund_financial_review_grants TO goshop_refund_runtime;

-- Trust operator cannot write grants except through the offline manager
-- function. Key changes are one-way and their trigger records session_user.
GRANT SELECT ON refund_archive_trusted_keys TO goshop_refund_trust_operator;
GRANT INSERT(id,shop_id,kind,custodian_ref,public_key,valid_from,valid_until),UPDATE(revoked_at)
 ON refund_archive_trusted_keys TO goshop_refund_trust_operator;

CREATE VIEW refund_financial_stepup_audit AS
 SELECT id,shop_id,actor_id,session_record_id,purpose,capability,grant_revision,factor_id,factor_enabled_at,issued_at,expires_at
 FROM refund_financial_stepups;
GRANT SELECT ON refund_financial_stepup_audit,refund_external_review_evidence,refund_financial_review_events,
 refund_financial_grant_history,refund_archive_trusted_keys,refund_archive_attestations,refund_financial_review_status,
 refund_financial_review_documents TO goshop_refund_auditor;

-- Check the actual LOGIN and every conservatively reachable role. A SET ROLE
-- from a privileged session is not a substitute for separate credentials.
CREATE FUNCTION refund_runtime_privileges_safe()
RETURNS boolean LANGUAGE sql STABLE SECURITY INVOKER SET search_path=pg_catalog,public,pg_temp AS $$
 SELECT current_user=session_user
  AND pg_has_role(session_user,'goshop_refund_runtime','USAGE')
  AND NOT EXISTS(
   SELECT 1 FROM pg_roles r
   WHERE (r.rolname=session_user OR pg_has_role(session_user,r.oid,'MEMBER'))
   AND (r.rolsuper OR r.rolcreaterole OR r.rolcreatedb OR r.rolreplication OR r.rolbypassrls
        OR r.rolname IN ('goshop_refund_executor','goshop_refund_trust_operator','goshop_refund_auditor',
          'pg_read_all_data','pg_write_all_data','pg_execute_server_program','pg_read_server_files','pg_write_server_files')
        OR has_schema_privilege(r.oid,'public','CREATE')
        OR EXISTS(SELECT 1 FROM pg_database d WHERE d.datname=current_database() AND d.datdba=r.oid)
        OR EXISTS(SELECT 1 FROM pg_namespace n WHERE n.nspname='public' AND n.nspowner=r.oid)
        OR EXISTS(SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relowner=r.oid)
        OR EXISTS(SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='public' AND p.proowner=r.oid)
        OR EXISTS(SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
              WHERE n.nspname='public' AND c.relname IN ('refund_external_review_evidence','refund_financial_review_events','refund_financial_review_grants','refund_financial_totp_state','refund_financial_stepups','refund_financial_grant_history','refund_archive_trusted_keys','refund_archive_attestations','schema_migrations')
               AND (has_table_privilege(r.oid,c.oid,'INSERT,UPDATE,DELETE,TRUNCATE,TRIGGER') OR
                    has_any_column_privilege(r.oid,c.oid,'INSERT,UPDATE')))
        OR has_function_privilege(r.oid,'public.provision_refund_grant_manager(uuid,character varying,boolean,bigint)','EXECUTE')
        OR has_table_privilege(r.oid,'public.refund_financial_stepups','SELECT')
        OR has_any_column_privilege(r.oid,'public.refund_financial_stepups','SELECT')
        OR has_table_privilege(r.oid,'public.refund_financial_totp_state','SELECT')
        OR has_any_column_privilege(r.oid,'public.refund_financial_totp_state','SELECT'))
  )
  AND NOT EXISTS(
   SELECT 1 FROM pg_proc p JOIN pg_roles owner ON owner.oid=p.proowner
   WHERE p.oid IN ('public.refund_financial_live_actor(uuid,varchar,varchar,text,text)'::regprocedure,
        'public.authorize_refund_financial_review(uuid,varchar,varchar,text,text,text)'::regprocedure,
        'public.collect_refund_financial_evidence(uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,uuid,text,text,timestamptz)'::regprocedure,
        'public.decide_refund_financial_evidence(uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,text,text)'::regprocedure,
        'public.change_refund_financial_grant(uuid,varchar,varchar,text,text,varchar,text,boolean,bigint)'::regprocedure,
        'public.prepare_refund_financial_totp(uuid,varchar,varchar,text,text)'::regprocedure,
        'public.record_refund_financial_totp_failure(uuid,varchar,varchar,text,text)'::regprocedure,
        'public.record_refund_financial_totp_success(uuid,varchar,varchar,text,text,bigint,text)'::regprocedure,
        'public.lock_refund_archive_context(uuid,uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,boolean)'::regprocedure,
        'public.record_refund_archive_attestation(uuid,uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,uuid,text,text,timestamptz,timestamptz,bytea)'::regprocedure,
        'public.provision_refund_grant_manager(uuid,varchar,boolean,bigint)'::regprocedure)
    AND (NOT p.prosecdef OR owner.rolname<>'goshop_refund_executor'
         OR NOT EXISTS(SELECT 1 FROM unnest(p.proconfig) opt WHERE replace(opt,' ','')='search_path=pg_catalog,public,pg_temp')
         OR EXISTS(SELECT 1 FROM aclexplode(COALESCE(p.proacl,acldefault('f',p.proowner))) a
            WHERE a.grantee=0 AND a.privilege_type='EXECUTE'))
  )
  AND NOT EXISTS(SELECT 1 FROM pg_auth_members m JOIN pg_roles r ON r.oid=m.roleid WHERE r.rolname='goshop_refund_executor')
  AND EXISTS(SELECT 1 FROM pg_roles r WHERE r.rolname='goshop_refund_executor'
    AND NOT (r.rolcanlogin OR r.rolsuper OR r.rolcreaterole OR r.rolcreatedb OR r.rolreplication OR r.rolbypassrls))
  AND has_function_privilege(session_user,'public.authorize_refund_financial_review(uuid,varchar,varchar,text,text,text)','EXECUTE')
  AND has_function_privilege(session_user,'public.collect_refund_financial_evidence(uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,uuid,text,text,timestamptz)','EXECUTE')
  AND has_function_privilege(session_user,'public.decide_refund_financial_evidence(uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,text,text,text)','EXECUTE')
  AND has_function_privilege(session_user,'public.change_refund_financial_grant(uuid,varchar,varchar,text,text,varchar,text,boolean,bigint)','EXECUTE')
  AND has_function_privilege(session_user,'public.prepare_refund_financial_totp(uuid,varchar,varchar,text,text)','EXECUTE')
  AND has_function_privilege(session_user,'public.record_refund_financial_totp_failure(uuid,varchar,varchar,text,text)','EXECUTE')
  AND has_function_privilege(session_user,'public.record_refund_financial_totp_success(uuid,varchar,varchar,text,text,bigint,text)','EXECUTE')
  AND has_function_privilege(session_user,'public.lock_refund_archive_context(uuid,uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,boolean)','EXECUTE')
  AND has_function_privilege(session_user,'public.record_refund_archive_attestation(uuid,uuid,uuid,uuid,uuid,uuid,varchar,varchar,text,text,uuid,text,text,timestamptz,timestamptz,bytea)','EXECUTE')
$$;
REVOKE ALL ON FUNCTION refund_runtime_privileges_safe() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION refund_runtime_privileges_safe() TO goshop_refund_runtime;
COMMENT ON FUNCTION refund_runtime_privileges_safe() IS 'Fail-closed production login guard for documentary trust boundary, not a proof against a DB owner or compromised verifier process.';
