// Package dbutil standardizes database error logging and wrapping into Spec 0011 APIErrors.
package dbutil

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
)

// Wrap logs err if non-nil and returns errs.ErrDatabase.
func Wrap(ctx context.Context, operation string, err error) error {
	if err == nil {
		return nil
	}
	logger.CtxErrorf(ctx, "[%s] database error: %v", operation, err)
	return errs.ErrDatabase
}

// WrapWithResult returns (result, nil) on success, or logs err and returns (zero, errs.ErrDatabase).
func WrapWithResult[T any](ctx context.Context, operation string, result T, err error) (T, error) {
	if err == nil {
		return result, nil
	}
	logger.CtxErrorf(ctx, "[%s] database error: %v", operation, err)
	var zero T
	return zero, errs.ErrDatabase
}

// WrapNotFound distinguishes pgx.ErrNoRows / sql.ErrNoRows (returning found=false, err=nil)
// from unexpected database errors (logged and returned as errs.ErrDatabase).
func WrapNotFound[T any](ctx context.Context, operation string, result T, err error) (T, bool, error) {
	if err == nil {
		return result, true, nil
	}
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		var zero T
		return zero, false, nil
	}
	logger.CtxErrorf(ctx, "[%s] database error: %v", operation, err)
	var zero T
	return zero, false, errs.ErrDatabase
}

// WrapWithNotFoundError maps pgx.ErrNoRows / sql.ErrNoRows to a typed not_found APIError
// for resourceName, and logs/wraps all other errors as errs.ErrDatabase.
func WrapWithNotFoundError[T any](
	ctx context.Context,
	operation string,
	resourceName string,
	result T,
	err error,
) (T, error) {
	if err == nil {
		return result, nil
	}
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		var zero T
		return zero, errs.NewNotFoundError(resourceName)
	}
	logger.CtxErrorf(ctx, "[%s] database error: %v", operation, err)
	var zero T
	return zero, errs.ErrDatabase
}
