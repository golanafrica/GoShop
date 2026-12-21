package integration

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"Goshop/infrastructure/postgres"
	"Goshop/tests/testutils"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/require"
)

// Disposable test-only real LOGIN, not SET ROLE over a superuser session.
// CI's owner connection creates fixtures and removes the login after use.
func newRefundRestrictedDB(t *testing.T,group string) (*sql.DB,string) {
	t.Helper()
	name:="goshop_priv_test_"+strings.ReplaceAll(uuid.NewString(),"-","")
	password:=uuid.NewString()+uuid.NewString()
	_,err:=sharedDB.Exec("CREATE ROLE "+pq.QuoteIdentifier(name)+" LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD "+pq.QuoteLiteral(password))
	require.NoError(t,err)
	t.Cleanup(func(){
		_,e:=sharedDB.Exec("DROP ROLE "+pq.QuoteIdentifier(name))
		require.NoError(t,e)
	})
	if group!="" {
		_,err=sharedDB.Exec("GRANT "+pq.QuoteIdentifier(group)+" TO "+pq.QuoteIdentifier(name))
		require.NoError(t,err)
	}
	db,err:=sql.Open("postgres",testutils.GetTestDBConnString()+" user="+name+" password="+password)
	require.NoError(t,err)
	t.Cleanup(func(){ require.NoError(t,db.Close()) })
	require.NoError(t,db.Ping())
	var current,session string
	require.NoError(t,db.QueryRow("SELECT current_user,session_user").Scan(&current,&session))
	require.Equal(t,name,current)
	require.Equal(t,name,session)
	return db,name
}

func requireRefundPermissionDenied(t *testing.T,db *sql.DB,query string) {
	t.Helper()
	_,err:=db.Exec(query)
	require.Error(t,err,query)
	var pe *pq.Error
	require.ErrorAs(t,err,&pe)
	require.Equal(t,pqerror.Code("42501"),pe.Code,query)
}

func TestRefundDatabasePrivilegeBoundary(t *testing.T) {
	ctx:=context.Background()
	// Apply the operational baseline exactly as documented, including replay.
	baseline,err:=os.ReadFile("../../scripts/provision_app_runtime.sql")
	require.NoError(t,err)
	for i:=0;i<2;i++ { _,err=sharedDB.Exec(string(baseline)); require.NoError(t,err) }
	api,login:=newRefundRestrictedDB(t,"goshop_refund_runtime")
	operator,_:=newRefundRestrictedDB(t,"goshop_refund_trust_operator")
	auditor,_:=newRefundRestrictedDB(t,"goshop_refund_auditor")
	unrelated,_:=newRefundRestrictedDB(t,"")
	require.NoError(t,postgres.ValidateRefundRuntimePrivileges(ctx,api))
	require.Error(t,postgres.ValidateRefundRuntimePrivileges(ctx,sharedDB))
	require.Error(t,postgres.ValidateRefundRuntimePrivileges(ctx,operator))
	require.Error(t,postgres.ValidateRefundRuntimePrivileges(ctx,auditor))
	for _,tc:=range []struct{table,column string}{
		{"refund_external_review_evidence","id"},
		{"refund_financial_review_events","id"},
		{"refund_financial_review_grants","user_id"},
		{"refund_financial_totp_state","user_id"},
		{"refund_financial_stepups","id"},
		{"refund_financial_grant_history","id"},
		{"refund_archive_trusted_keys","id"},
		{"refund_archive_attestations","id"},
	} {
		for _,q:=range []string{
			"INSERT INTO public."+tc.table+" DEFAULT VALUES",
			"UPDATE public."+tc.table+" SET "+tc.column+"="+tc.column+" WHERE false",
			"DELETE FROM public."+tc.table+" WHERE false",
			"TRUNCATE public."+tc.table,
		} {
			requireRefundPermissionDenied(t,api,q)
			requireRefundPermissionDenied(t,auditor,q)
		}
	}
	requireRefundPermissionDenied(t,api,"SELECT proof_sha256 FROM public.refund_financial_stepups LIMIT 0")
	requireRefundPermissionDenied(t,api,"SELECT last_step FROM public.refund_financial_totp_state LIMIT 0")
	requireRefundPermissionDenied(t,api,"SET ROLE goshop_refund_executor")
	requireRefundPermissionDenied(t,api,"SET ROLE goshop_refund_trust_operator")
	requireRefundPermissionDenied(t,api,"CREATE TABLE public.refund_role_shadow(id int)")
	requireRefundPermissionDenied(t,api,"SELECT public.provision_refund_grant_manager(gen_random_uuid(),'unknown',true,0)")
	requireRefundPermissionDenied(t,operator,"INSERT INTO public.refund_financial_review_grants DEFAULT VALUES")
	requireRefundPermissionDenied(t,operator,"UPDATE public.refund_archive_trusted_keys SET public_key=public_key WHERE false")
	requireRefundPermissionDenied(t,operator,"SELECT proof_sha256 FROM public.refund_financial_stepups LIMIT 0")
	requireRefundPermissionDenied(t,auditor,"SELECT secret_encrypted FROM public.user_2fa LIMIT 0")
	requireRefundPermissionDenied(t,auditor,"SELECT proof_sha256 FROM public.refund_financial_stepups LIMIT 0")
	requireRefundPermissionDenied(t,unrelated,"SELECT public.prepare_refund_financial_totp(gen_random_uuid(),'unknown','unknown',repeat('a',64),'review')")
	requireRefundPermissionDenied(t,api,"SELECT public.authorize_refund_financial_review(gen_random_uuid(),'unknown','unknown',repeat('a',64),'read')")
	var count int
	require.NoError(t,auditor.QueryRow("SELECT count(*) FROM public.refund_financial_stepup_audit").Scan(&count))
	// Explicit ACL drift, including COLUMN rights and indirectly reachable
	// trust-operator privileges, must fail the production preflight.
	_,err=sharedDB.Exec("GRANT UPDATE(revoked_at) ON refund_archive_trusted_keys TO "+pq.QuoteIdentifier(login))
	require.NoError(t,err)
	t.Cleanup(func(){ _,_ = sharedDB.Exec("REVOKE UPDATE(revoked_at) ON refund_archive_trusted_keys FROM "+pq.QuoteIdentifier(login)) })
	require.Error(t,postgres.ValidateRefundRuntimePrivileges(ctx,api))
	_,err=sharedDB.Exec("REVOKE UPDATE(revoked_at) ON refund_archive_trusted_keys FROM "+pq.QuoteIdentifier(login))
	require.NoError(t,err)
	require.NoError(t,postgres.ValidateRefundRuntimePrivileges(ctx,api))
	_,err=sharedDB.Exec("GRANT goshop_refund_trust_operator TO "+pq.QuoteIdentifier(login))
	require.NoError(t,err)
	require.Error(t,postgres.ValidateRefundRuntimePrivileges(ctx,api))
	_,err=sharedDB.Exec("REVOKE goshop_refund_trust_operator FROM "+pq.QuoteIdentifier(login))
	require.NoError(t,err)
	require.NoError(t,postgres.ValidateRefundRuntimePrivileges(ctx,api))
}
