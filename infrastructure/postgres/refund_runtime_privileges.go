package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ValidateRefundRuntimePrivileges must run with the actual API login, not
// a migration/owner session that merely changed its current role.
func ValidateRefundRuntimePrivileges(ctx context.Context,db *sql.DB) error {
	if db==nil { return errors.New("missing database connection") }
	var safe bool
	if err:=db.QueryRowContext(ctx,`SELECT public.refund_runtime_privileges_safe()`).Scan(&safe);err!=nil {
		return fmt.Errorf("refund database privilege preflight unavailable: %w",err)
	}
	if !safe { return errors.New("refund database privilege preflight refused unsafe runtime login") }
	return nil
}
