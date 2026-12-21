package paymenthandler

import (
	"context"
	"encoding/json"
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/interfaces/utils"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type refundFinanceHTTPRepo struct {
	repository.RefundFinancialReviewRepository
	calls int
	archiveCalls int
	actor entity.RefundFinancialReviewActor
	scope entity.RefundFinancialReviewScope
}

func (m *refundFinanceHTTPRepo) CollectRefundFinancialEvidence(_ context.Context,s entity.RefundFinancialReviewScope,a entity.RefundFinancialReviewActor,_ entity.RefundFinancialEvidenceInput)(uuid.UUID,error){
	m.calls++
	m.actor=a
	m.scope=s
	return uuid.New(),nil
}

func TestRefundFinancialReviewHTTPActorIsFromAuthenticatedContext(t *testing.T) {
	repo:=&refundFinanceHTTPRepo{}
	h:=NewAdminRefundFinancialReviewHandler(paymentusecase.NewRefundFinancialReviewUsecase(repo))
	r:=chi.NewRouter()
	h.RegisterRoutes(r)
	actor,session:=uuid.New(),uuid.NewString()
	shop,paymentID,refundID,claimID:=uuid.New(),uuid.New(),uuid.New(),uuid.New()
	path:="/refund-reviews/"+shop.String()+"/"+paymentID.String()+"/"+refundID.String()+"/"+claimID.String()+"/evidence"
	body:=`{"kind":"actual_fees","archive_ref":"`+uuid.NewString()+`","artifact_sha256":"`+strings.Repeat("a",64)+`","expected_snapshot_sha256":"`+strings.Repeat("b",64)+`","collected_at":"`+time.Now().UTC().Format(time.RFC3339Nano)+`"}`
	for _,tc:=range []struct{name,role,jti,authorization,body string;expected int}{
		{"no stepup","admin",session,"Bearer token",body,http.StatusForbidden},
		{"no session","admin","","Bearer token",body,http.StatusForbidden},
		{"merchant","merchant",session,"Bearer token",body,http.StatusForbidden},
		{"no bearer","admin",session,"",body,http.StatusForbidden},
		{"injected collector","admin",session,"Bearer token",strings.TrimSuffix(body,"}")+`,"declared_collector_id":"`+uuid.NewString()+`"}`,http.StatusBadRequest},
		{"valid context","admin",session,"Bearer token",body,http.StatusCreated},
	} {
		t.Run(tc.name,func(t *testing.T){
			req:=httptest.NewRequest(http.MethodPost,path,strings.NewReader(tc.body))
			req.Header.Set("Authorization",tc.authorization)
			if tc.name!="no stepup" { req.Header.Set("X-Financial-Step-Up",strings.Repeat("c",64)) }
			req=req.WithContext(utils.WithFullUser(req.Context(),actor.String(),tc.role,"",tc.jti))
			w:=httptest.NewRecorder()
			r.ServeHTTP(w,req)
			require.Equal(t,tc.expected,w.Code,"%s",w.Body.String())
		})
	}
	require.Equal(t,1,repo.calls)
	require.Equal(t,actor,repo.actor.UserID)
	require.Equal(t,session,repo.actor.SessionID)
	require.Equal(t,entity.HashToken("token"),repo.actor.TokenDigest)
	require.Equal(t,entity.HashToken(strings.Repeat("c",64)),repo.actor.StepUpDigest)
	require.Equal(t,shop,repo.scope.ShopID)
	require.Equal(t,claimID,repo.scope.ClaimID)
}

func (m *refundFinanceHTTPRepo) RecordRefundArchiveProvenance(_ context.Context,_ entity.RefundFinancialReviewScope,_ entity.RefundFinancialReviewActor,evidenceID uuid.UUID,i entity.RefundArchiveSubmission)(*entity.RefundArchiveProvenance,error) {
	m.archiveCalls++
	return &entity.RefundArchiveProvenance{AttestationID:i.AttestationID,EvidenceID:evidenceID,KeyID:i.KeyID,CustodianRef:uuid.New(),
		VerifiedAt:i.IssuedAt,ExpiresAt:i.ExpiresAt,SignatureValid:true,CurrentSnapshot:true,CustodianTrustCurrent:true,
		ArchiveProvenanceCurrent:true,Source:"archive_custodian"},nil
}

func TestRefundArchiveHTTPBoundedAndStepUpRequired(t *testing.T) {
	repo:=&refundFinanceHTTPRepo{}
	h:=NewAdminRefundFinancialReviewHandler(paymentusecase.NewRefundFinancialReviewUsecase(repo))
	router:=chi.NewRouter()
	h.RegisterRoutes(router)
	now:=time.Now().UTC().Truncate(time.Second)
	input:=entity.RefundArchiveSubmission{AttestationID:uuid.New(),KeyID:uuid.New(),ExpectedSnapshotSHA256:strings.Repeat("b",64),
		IssuedAt:now,ExpiresAt:now.Add(time.Hour),Signature:make([]byte,64),Artifact:[]byte("synthetic private document")}
	valid,err:=json.Marshal(input)
	require.NoError(t,err)
	input.Artifact=make([]byte,entity.RefundArchiveMaxBytes+1)
	large,err:=json.Marshal(input)
	require.NoError(t,err)
	path:="/refund-reviews/"+uuid.NewString()+"/"+uuid.NewString()+"/"+uuid.NewString()+"/"+uuid.NewString()+"/evidence/"+uuid.NewString()+"/archive-provenance"
	unknown:=append(append([]byte{},valid[:len(valid)-1]...),[]byte(`,"public_key":"untrusted"}`)...)
	for _,tc:=range []struct{name string; body []byte; stepup bool;status int}{
		{"missing step-up",valid,false,http.StatusForbidden},
		{"unknown key field",unknown,true,http.StatusBadRequest},
		{"oversized document",large,true,http.StatusBadRequest},
		{"bounded input",valid,true,http.StatusCreated},
	} {
		t.Run(tc.name,func(t *testing.T){
			req:=httptest.NewRequest(http.MethodPost,path,bytes.NewReader(tc.body))
			req.Header.Set("Authorization","Bearer token")
			if tc.stepup { req.Header.Set("X-Financial-Step-Up",strings.Repeat("c",64)) }
			req=req.WithContext(utils.WithFullUser(req.Context(),uuid.NewString(),"admin","",uuid.NewString()))
			w:=httptest.NewRecorder()
			router.ServeHTTP(w,req)
			require.Equal(t,tc.status,w.Code,w.Body.String())
			require.Equal(t,"no-store",w.Header().Get("Cache-Control"))
			require.NotContains(t,w.Body.String(),"synthetic private document")
		})
	}
	require.Equal(t,1,repo.archiveCalls)
}
