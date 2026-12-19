package paymenthandler

import (
	"encoding/json"
	"encoding/hex"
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
	r.Post("/refund-review-step-up/{shop_id}",h.issueStepUp)
	r.Get("/refund-review-grants/{shop_id}/{user_id}",h.getGrant)
	r.Put("/refund-review-grants/{shop_id}/{user_id}",h.changeGrant)
	r.Route("/refund-reviews/{shop_id}/{payment_id}/{refund_id}/{claim_id}",func(r chi.Router){
		r.Use(func(next http.Handler) http.Handler { return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request) {
			w.Header().Set("Cache-Control","no-store")
			next.ServeHTTP(w,r)
		}) })
		r.Get("/",h.inspect)
		r.Get("/evidence",h.list)
		r.Post("/evidence",h.collect)
		r.Post("/evidence/{evidence_id}/decision",h.decide)
		r.Post("/evidence/{evidence_id}/archive-provenance",h.verifyArchive)
		r.Get("/evidence/{evidence_id}/archive-provenance/{attestation_id}",h.archiveProvenance)
	})
}

func refundReviewActor(r *http.Request,requireStepUp bool) (entity.RefundFinancialReviewActor,error) {
	var actor entity.RefundFinancialReviewActor
	user,ok:=utils.UserIDFromContext(r.Context())
	session,hasSession:=utils.SessionIDFromContext(r.Context())
	role,hasRole:=utils.UserRoleFromContext(r.Context())
	token,hasBearer:=strings.CutPrefix(r.Header.Get("Authorization"),"Bearer ")
	denied:=repository.ErrRefundFinancialReviewForbidden
	if !ok || !hasSession || !hasRole || (role!="admin" && role!="super_admin") || !hasBearer || token=="" { return actor,denied }
	id,err:=uuid.Parse(user)
	if err!=nil { return actor,denied }
	actor=entity.RefundFinancialReviewActor{UserID:id,SessionID:session,TokenDigest:entity.HashToken(token)}
	if !actor.Valid() { return actor,denied }
	if requireStepUp {
		proof:=r.Header.Get("X-Financial-Step-Up")
		decoded,e:=hex.DecodeString(proof)
		if e!=nil || len(decoded)!=32 || proof!=hex.EncodeToString(decoded) { return actor,denied }
		actor.StepUpDigest=entity.HashToken(proof)
	}
	return actor,nil
}

func refundReviewScopeActor(r *http.Request) (entity.RefundFinancialReviewScope,entity.RefundFinancialReviewActor,error) {
	var scope entity.RefundFinancialReviewScope
	actor,err:=refundReviewActor(r,true)
	if err!=nil { return scope,actor,err }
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

func (h *AdminRefundFinancialReviewHandler) issueStepUp(w http.ResponseWriter,r *http.Request) {
	w.Header().Set("Cache-Control","no-store")
	actor,err:=refundReviewActor(r,false)
	if err!=nil { refundReviewHTTPError(w,err); return }
	shop,err:=uuid.Parse(chi.URLParam(r,"shop_id"))
	var input struct { Purpose string `json:"purpose"` }
	if err!=nil || shop==uuid.Nil || !decodeRefundReview(w,r,&input) || !entity.ValidRefundFinancialStepUpPurpose(input.Purpose) {
		refundReviewHTTPError(w,repository.ErrRefundFinancialReviewConflict); return
	}
	proof,err:=h.uc.IssueStepUp(r.Context(),shop,actor,input.Purpose,r.Header.Get("X-2FA-Token"))
	if err!=nil { refundReviewHTTPError(w,err); return }
	utils.WriteJSON(w,http.StatusCreated,proof)
}

func refundGrantScopeActor(r *http.Request) (uuid.UUID,uuid.UUID,entity.RefundFinancialReviewActor,error) {
	actor,err:=refundReviewActor(r,true)
	if err!=nil { return uuid.Nil,uuid.Nil,actor,err }
	shop,e1:=uuid.Parse(chi.URLParam(r,"shop_id"))
	target,e2:=uuid.Parse(chi.URLParam(r,"user_id"))
	if e1!=nil || e2!=nil || shop==uuid.Nil || target==uuid.Nil { return uuid.Nil,uuid.Nil,actor,repository.ErrRefundFinancialReviewConflict }
	return shop,target,actor,nil
}

func (h *AdminRefundFinancialReviewHandler) getGrant(w http.ResponseWriter,r *http.Request) {
	w.Header().Set("Cache-Control","no-store")
	shop,target,actor,err:=refundGrantScopeActor(r)
	if err!=nil { refundReviewHTTPError(w,err); return }
	grant,err:=h.uc.Grant(r.Context(),shop,target,actor)
	if err!=nil { refundReviewHTTPError(w,err); return }
	utils.WriteJSON(w,http.StatusOK,grant)
}

func (h *AdminRefundFinancialReviewHandler) changeGrant(w http.ResponseWriter,r *http.Request) {
	w.Header().Set("Cache-Control","no-store")
	shop,target,actor,err:=refundGrantScopeActor(r)
	if err!=nil { refundReviewHTTPError(w,err); return }
	var input entity.RefundFinancialGrantInput
	if !decodeRefundReview(w,r,&input) || !input.Valid() { refundReviewHTTPError(w,repository.ErrRefundFinancialReviewConflict); return }
	revision,err:=h.uc.ChangeGrant(r.Context(),shop,target,actor,input)
	if err!=nil { refundReviewHTTPError(w,err); return }
	utils.WriteJSON(w,http.StatusOK,entity.RefundFinancialGrantStatus{ShopID:shop,UserID:target,Capability:input.Capability,Enabled:*input.Enabled,Revision:revision})
}

func (h *AdminRefundFinancialReviewHandler) verifyArchive(w http.ResponseWriter,r *http.Request) {
	scope,actor,err:=refundReviewScopeActor(r)
	if err!=nil { refundReviewHTTPError(w,err); return }
	id,err:=uuid.Parse(chi.URLParam(r,"evidence_id"))
	if err!=nil || id==uuid.Nil { refundReviewHTTPError(w,repository.ErrRefundFinancialReviewConflict); return }
	var input entity.RefundArchiveSubmission
	// Base64 expansion plus small metadata allowance. No multipart or
	// archive decompression, file writes, remote URLs or arbitrary paths.
	r.Body=http.MaxBytesReader(w,r.Body,((entity.RefundArchiveMaxBytes+2)/3)*4+4096)
	decoder:=json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var trailing interface{}
	if decoder.Decode(&input)!=nil || !errors.Is(decoder.Decode(&trailing),io.EOF) || !input.Valid() {
		utils.WriteJSON(w,http.StatusBadRequest,map[string]string{"error":"invalid archive attestation"})
		return
	}
	proof,err:=h.uc.VerifyArchive(r.Context(),scope,actor,id,input)
	if err!=nil { refundReviewHTTPError(w,err); return }
	utils.WriteJSON(w,http.StatusCreated,proof)
}

func (h *AdminRefundFinancialReviewHandler) archiveProvenance(w http.ResponseWriter,r *http.Request) {
	scope,actor,err:=refundReviewScopeActor(r)
	if err!=nil { refundReviewHTTPError(w,err); return }
	id,e1:=uuid.Parse(chi.URLParam(r,"evidence_id"))
	attestationID,e2:=uuid.Parse(chi.URLParam(r,"attestation_id"))
	if e1!=nil || e2!=nil || id==uuid.Nil || attestationID==uuid.Nil {
		refundReviewHTTPError(w,repository.ErrRefundFinancialReviewConflict); return
	}
	proof,err:=h.uc.ArchiveProvenance(r.Context(),scope,actor,id,attestationID)
	if err!=nil { refundReviewHTTPError(w,err); return }
	utils.WriteJSON(w,http.StatusOK,proof)
}
