package paymenthandler

import (
	"context"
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
