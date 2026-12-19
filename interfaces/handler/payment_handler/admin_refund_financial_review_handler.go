package paymenthandler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	paymentusecase "Goshop/application/usecase/payment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/interfaces/utils"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type AdminRefundFinancialReviewHandler struct { uc *paymentusecase.RefundFinancialReviewUsecase }

func NewAdminRefundFinancialReviewHandler(uc *paymentusecase.RefundFinancialReviewUsecase) *AdminRefundFinancialReviewHandler {
	return &AdminRefundFinancialReviewHandler{uc:uc}
}

// Register only inside the JWT-authenticated admin route group. Actor and
// session are from auth middleware; the bearer digest is checked in SQL.
func (h *AdminRefundFinancialReviewHandler) RegisterRoutes(r chi.Router) {
	r.Route("/refund-reviews/{shop_id}/{payment_id}/{refund_id}/{claim_id}",func(r chi.Router){
		r.Use(func(next http.Handler) http.Handler { return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request) {
			w.Header().Set("Cache-Control","no-store")
			next.ServeHTTP(w,r)
		}) })
		r.Get("/",h.inspect)
		r.Get("/evidence",h.list)
		r.Post("/evidence",h.collect)
		r.Post("/evidence/{evidence_id}/decision",h.decide)
	})
}

func refundReviewScopeActor(r *http.Request) (entity.RefundFinancialReviewScope,entity.RefundFinancialReviewActor,error) {
	var scope entity.RefundFinancialReviewScope
	var actor entity.RefundFinancialReviewActor
	user,ok:=utils.UserIDFromContext(r.Context())
	session,hasSession:=utils.SessionIDFromContext(r.Context())
	role,hasRole:=utils.UserRoleFromContext(r.Context())
	header:=r.Header.Get("Authorization")
	token,hasBearer:=strings.CutPrefix(header,"Bearer ")
	if !ok || !hasSession || !hasRole || (role!="admin" && role!="super_admin") || !hasBearer || token=="" {
		return scope,actor,repository.ErrRefundFinancialReviewForbidden
	}
	id,err:=uuid.Parse(user)
	if err!=nil { return scope,actor,repository.ErrRefundFinancialReviewForbidden }
	actor=entity.RefundFinancialReviewActor{UserID:id,SessionID:session,TokenDigest:entity.HashToken(token)}
	if !actor.Valid() { return scope,actor,repository.ErrRefundFinancialReviewForbidden }
	for _,v:=range []struct{name string; dst *uuid.UUID}{
		{"shop_id",&scope.ShopID},{"payment_id",&scope.PaymentID},{"refund_id",&scope.RefundID},{"claim_id",&scope.ClaimID},
	} {
		*v.dst,err=uuid.Parse(chi.URLParam(r,v.name))
		if err!=nil { return scope,actor,repository.ErrRefundFinancialReviewConflict }
	}
	if !scope.Valid() { return scope,actor,repository.ErrRefundFinancialReviewConflict }
	return scope,actor,nil
}

func refundReviewHTTPError(w http.ResponseWriter,err error) {
	switch {
	case errors.Is(err,repository.ErrRefundFinancialReviewForbidden):
		utils.WriteJSON(w,http.StatusForbidden,map[string]string{"error":"financial review access denied"})
	case errors.Is(err,repository.ErrRefundFinancialReviewConflict):
		utils.WriteJSON(w,http.StatusConflict,map[string]string{"error":"refund financial review requires fresh evidence or independent review"})
	default:
		utils.WriteJSON(w,http.StatusInternalServerError,map[string]string{"error":"refund financial review unavailable"})
	}
}

func decodeRefundReview(w http.ResponseWriter,r *http.Request,dst interface{}) bool {
	r.Body=http.MaxBytesReader(w,r.Body,4096)
	decoder:=json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err:=decoder.Decode(dst);err!=nil { return false }
	var trailing interface{}
	return errors.Is(decoder.Decode(&trailing),io.EOF)
}

func (h *AdminRefundFinancialReviewHandler) inspect(w http.ResponseWriter,r *http.Request) {
	scope,actor,err:=refundReviewScopeActor(r)
	if err!=nil { refundReviewHTTPError(w,err); return }
	x,err:=h.uc.Inspect(r.Context(),scope,actor)
	if err!=nil { refundReviewHTTPError(w,err); return }
	utils.WriteJSON(w,http.StatusOK,x)
}

func (h *AdminRefundFinancialReviewHandler) list(w http.ResponseWriter,r *http.Request) {
	scope,actor,err:=refundReviewScopeActor(r)
	if err!=nil { refundReviewHTTPError(w,err); return }
	limit,offset:=50,0
	if v:=r.URL.Query().Get("limit");v!="" {
		limit,err=strconv.Atoi(v)
		if err!=nil { refundReviewHTTPError(w,repository.ErrRefundFinancialReviewConflict); return }
	}
	if v:=r.URL.Query().Get("offset");v!="" {
		offset,err=strconv.Atoi(v)
		if err!=nil { refundReviewHTTPError(w,repository.ErrRefundFinancialReviewConflict); return }
	}
	docs,err:=h.uc.ListDocuments(r.Context(),scope,actor,limit,offset)
	if err!=nil { refundReviewHTTPError(w,err); return }
	utils.WriteJSON(w,http.StatusOK,docs)
}

func (h *AdminRefundFinancialReviewHandler) collect(w http.ResponseWriter,r *http.Request) {
	scope,actor,err:=refundReviewScopeActor(r)
	if err!=nil { refundReviewHTTPError(w,err); return }
	var input entity.RefundFinancialEvidenceInput
	if !decodeRefundReview(w,r,&input) || !input.Valid() {
		utils.WriteJSON(w,http.StatusBadRequest,map[string]string{"error":"invalid documentary evidence metadata"})
		return
	}
	id,err:=h.uc.Collect(r.Context(),scope,actor,input)
	if err!=nil { refundReviewHTTPError(w,err); return }
	utils.WriteJSON(w,http.StatusCreated,map[string]interface{}{"evidence_id":id,"external_evidence_verified":false,"settlement_allowed":false})
}

func (h *AdminRefundFinancialReviewHandler) decide(w http.ResponseWriter,r *http.Request) {
	scope,actor,err:=refundReviewScopeActor(r)
	if err!=nil { refundReviewHTTPError(w,err); return }
	evidenceID,err:=uuid.Parse(chi.URLParam(r,"evidence_id"))
	var decision entity.RefundFinancialReviewDecision
	if err!=nil || evidenceID==uuid.Nil || !decodeRefundReview(w,r,&decision) || !decision.Valid() {
		utils.WriteJSON(w,http.StatusBadRequest,map[string]string{"error":"invalid documentary decision"})
		return
	}
	id,err:=h.uc.Decide(r.Context(),scope,actor,evidenceID,decision)
	if err!=nil { refundReviewHTTPError(w,err); return }
	utils.WriteJSON(w,http.StatusCreated,map[string]interface{}{"event_id":id,"external_evidence_verified":false,"settlement_allowed":false})
}
