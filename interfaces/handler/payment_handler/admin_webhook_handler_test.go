package paymenthandler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"Goshop/interfaces/utils"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const requeueUpdateSQLForTest = `
	UPDATE payment_webhooks
	SET dead_lettered = false, dead_lettered_at = NULL, retry_count = 0,
	    claimed_at = NULL, claim_id = NULL, processing_error = NULL, last_error = NULL
	WHERE provider = $1 AND external_id = $2
	  AND dead_lettered = true AND processed = false AND signature_validated = true
`

const requeueAuditSQLForTest = `
	INSERT INTO webhook_requeue_audit (provider, external_id, admin_user_id, reason)
	VALUES ($1, $2, $3, $4)
`

const validRequeueBody = `{"provider":"yenga_pay","external_id":"ext-123","reason":"manual retry"}`

func newRequeueRequest(body string, authorized bool) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/admin/webhooks/requeue", strings.NewReader(body))
	if authorized {
		req = req.WithContext(utils.WithUserID(context.Background(), "admin-123"))
	}
	return req
}

func TestAdminWebhookHandler_RequeueDeadLetterWebhook_AtomicAudit(t *testing.T) {
	for _, tc := range []struct {
		name       string
		updateRows int64
		updateErr  error
		rowsErr    error
		auditErr   error
		wantErr    error
	}{
		{name: "success", updateRows: 1},
		{name: "audit insert fails", updateRows: 1, auditErr: errors.New("audit unavailable"), wantErr: utils.ErrInternalServer},
		{name: "update fails", updateErr: errors.New("database unavailable"), wantErr: utils.ErrInternalServer},
		{name: "rows affected fails", rowsErr: errors.New("rows unavailable"), wantErr: utils.ErrInternalServer},
		{name: "not dead-lettered or already processed", updateRows: 0, wantErr: utils.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()
			handler := NewAdminWebhookHandler(nil, db)
			mock.ExpectBegin()
			update := mock.ExpectExec(requeueUpdateSQLForTest).WithArgs("yenga_pay", "ext-123")
			switch {
			case tc.updateErr != nil:
				update.WillReturnError(tc.updateErr)
			case tc.rowsErr != nil:
				update.WillReturnResult(sqlmock.NewErrorResult(tc.rowsErr))
			default:
				update.WillReturnResult(sqlmock.NewResult(0, tc.updateRows))
			}
			if tc.updateErr == nil && tc.rowsErr == nil && tc.updateRows == 1 {
				audit := mock.ExpectExec(requeueAuditSQLForTest).
					WithArgs("yenga_pay", "ext-123", "admin-123", "manual retry")
				if tc.auditErr != nil {
					audit.WillReturnError(tc.auditErr)
				} else {
					audit.WillReturnResult(sqlmock.NewResult(0, 1))
				}
			}
			if tc.wantErr != nil {
				mock.ExpectRollback()
			} else {
				mock.ExpectCommit()
			}

			w := httptest.NewRecorder()
			err = handler.RequeueDeadLetterWebhook(w, newRequeueRequest(validRequeueBody, true))
			if tc.wantErr != nil {
				require.Equal(t, tc.wantErr, err)
				require.Empty(t, w.Body.String(), "no success response before a committed audit")
			} else {
				require.NoError(t, err)
				assert.Equal(t, http.StatusOK, w.Code)
				var resp map[string]string
				require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
				assert.Equal(t, "requeued", resp["status"])
				assert.Equal(t, "yenga_pay", resp["provider"])
				assert.Equal(t, "ext-123", resp["external_id"])
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestAdminWebhookHandler_RequeueDeadLetterWebhook_RejectsInvalidRequests(t *testing.T) {
	handler := NewAdminWebhookHandler(nil, nil)
	for _, tc := range []struct {
		name       string
		body       string
		authorized bool
		wantErr    error
	}{
		{name: "invalid payload", body: "invalid", authorized: true, wantErr: utils.ErrInvalidPayload},
		{name: "missing fields", body: `{"provider":"yenga_pay"}`, authorized: true, wantErr: utils.ErrInvalidPayload},
		{name: "unauthorized", body: validRequeueBody, wantErr: utils.ErrUnauthorized},
		{name: "missing audit reason", body: `{"provider":"yenga_pay","external_id":"ext-123","reason":"   "}`, authorized: true, wantErr: utils.ErrInvalidPayload},
		{name: "missing audit database", body: validRequeueBody, authorized: true, wantErr: utils.ErrInternalServer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			require.Equal(t, tc.wantErr, handler.RequeueDeadLetterWebhook(w, newRequeueRequest(tc.body, tc.authorized)))
			require.Empty(t, w.Body.String())
		})
	}
}
